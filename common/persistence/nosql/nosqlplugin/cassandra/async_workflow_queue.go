package cassandra

import (
	"context"
	"fmt"
	"time"

	"github.com/uber/cadence/common/persistence/nosql/nosqlplugin"
	"github.com/uber/cadence/common/persistence/nosql/nosqlplugin/cassandra/gocql"
	"github.com/uber/cadence/common/types"
)

const (
	asyncWorkflowRowTypeMessage = 0
	asyncWorkflowRowTypeControl = 1

	// asyncWorkflowControlMessageID is negative so it cannot collide with real,
	// monotonically increasing message ids.
	asyncWorkflowControlMessageID = -12345
)

// asyncWorkflowCASMaxAttempts bounds how many times a conditional write is retried with a
// different claim statement before giving up.
const asyncWorkflowCASMaxAttempts = 3

// InsertAsyncWorkflowMessage inserts a message row (IF NOT EXISTS) and claims the queue for rangeID
// in one logged batch. A queue claimed by a higher range id is reported as a
// ShardOperationConditionFailure and nothing is written. A row that already exists under the same
// (shard, source cluster, message id) is left untouched and reported as a ConditionFailure.
func (db *CDB) InsertAsyncWorkflowMessage(ctx context.Context, row *nosqlplugin.AsyncWorkflowMessageRow, rangeID int64) error {
	firstClaim := false
	for attempt := 0; attempt < asyncWorkflowCASMaxAttempts; attempt++ {
		batch := db.session.NewBatch(gocql.LoggedBatch).WithContext(ctx)
		batch.Query(templateInsertAsyncWorkflowMessageQuery,
			row.ShardID,
			asyncWorkflowRowTypeMessage,
			row.SourceCluster,
			row.MessageID,
			row.Payload,
			row.PayloadEncoding,
			row.DomainName,
			row.WorkflowID,
			row.RequestID,
			row.RequestType,
			row.CreatedTime,
		)
		addAsyncWorkflowClaimToBatch(batch, row.ShardID, row.SourceCluster, rangeID, firstClaim)

		applied, retryFirstClaim, err := db.executeAsyncWorkflowBatch(batch, row.ShardID, row.SourceCluster, rangeID)
		if err != nil {
			return err
		}
		if applied {
			return nil
		}
		firstClaim = retryFirstClaim
	}
	return asyncWorkflowCASNotApplied(row.ShardID, row.SourceCluster)
}

// ClaimAsyncWorkflowQueue raises the queue's range id to rangeID without writing a message.
func (db *CDB) ClaimAsyncWorkflowQueue(ctx context.Context, shardID int, sourceCluster string, rangeID int64) error {
	firstClaim := false
	for attempt := 0; attempt < asyncWorkflowCASMaxAttempts; attempt++ {
		var query gocql.Query
		if firstClaim {
			query = db.session.Query(templateFirstClaimAsyncWorkflowQueueQuery,
				rangeID, shardID, asyncWorkflowRowTypeControl, sourceCluster, asyncWorkflowControlMessageID)
		} else {
			query = db.session.Query(templateClaimAsyncWorkflowQueueQuery,
				rangeID, shardID, asyncWorkflowRowTypeControl, sourceCluster, asyncWorkflowControlMessageID, rangeID)
		}
		previous := make(map[string]interface{})
		applied, err := query.WithContext(ctx).MapScanCAS(previous)
		if err != nil {
			return err
		}
		if applied {
			return nil
		}
		retryFirstClaim, err := inspectAsyncWorkflowCASResult(previous, nil, shardID, sourceCluster, rangeID)
		if err != nil {
			return err
		}
		firstClaim = retryFirstClaim
	}
	return asyncWorkflowCASNotApplied(shardID, sourceCluster)
}

func addAsyncWorkflowClaimToBatch(batch gocql.Batch, shardID int, sourceCluster string, rangeID int64, firstClaim bool) {
	if firstClaim {
		batch.Query(templateFirstClaimAsyncWorkflowQueueQuery,
			rangeID, shardID, asyncWorkflowRowTypeControl, sourceCluster, asyncWorkflowControlMessageID)
		return
	}
	batch.Query(templateClaimAsyncWorkflowQueueQuery,
		rangeID, shardID, asyncWorkflowRowTypeControl, sourceCluster, asyncWorkflowControlMessageID, rangeID)
}

// executeAsyncWorkflowBatch runs the batch and, when it is not applied, decides what to do next.
// It returns applied=true on success, or the claim statement to retry with.
func (db *CDB) executeAsyncWorkflowBatch(
	batch gocql.Batch,
	shardID int,
	sourceCluster string,
	rangeID int64,
) (bool, bool, error) {
	previous := make(map[string]interface{})
	applied, iter, err := db.session.MapExecuteBatchCAS(batch, previous)
	defer func() {
		if iter != nil {
			_ = iter.Close()
		}
	}()
	if err != nil {
		return false, false, err
	}
	if applied {
		return true, false, nil
	}
	retryFirstClaim, err := inspectAsyncWorkflowCASResult(previous, iter, shardID, sourceCluster, rangeID)
	return false, retryFirstClaim, err
}

// inspectAsyncWorkflowCASResult interprets the rows Cassandra returns for a not-applied conditional
// write on the queue. It returns an error when the write must not be retried (the queue is claimed by
// a higher range id, or the message id already exists). Otherwise it reports whether the queue is
// still unclaimed (no control row), in which case the retry must use the first-claim statement; if
// not, another writer created the control row in between and the retry uses the regular claim
// statement. The fence takes precedence over a duplicate message id.
//
// gocql scans a null bigint as 0, so a null range_id cannot be told apart from 0 here. Every write
// that creates a control row therefore sets range_id, and only a missing row counts as unclaimed.
func inspectAsyncWorkflowCASResult(
	first map[string]interface{},
	iter gocql.Iter,
	shardID int,
	sourceCluster string,
	rangeID int64,
) (bool, error) {
	unclaimed := true
	messageExists := false
	row := first
	for len(row) > 0 {
		// A single conditional update returns only its condition column, without the key, so a row
		// with no type is the control row.
		rowType, ok := row["type"].(int)
		if !ok {
			rowType = asyncWorkflowRowTypeControl
		}
		switch rowType {
		case asyncWorkflowRowTypeMessage:
			messageExists = true
		case asyncWorkflowRowTypeControl:
			unclaimed = false
			if stored, _ := row["range_id"].(int64); stored > rangeID {
				return false, &nosqlplugin.ShardOperationConditionFailure{
					RangeID: stored,
					Details: fmt.Sprintf("async workflow queue for shard %d, source cluster %q is claimed by range id %d, request range id %d",
						shardID, sourceCluster, stored, rangeID),
				}
			}
		}
		if iter == nil {
			break
		}
		row = make(map[string]interface{})
		if !iter.MapScan(row) {
			break
		}
	}
	if messageExists {
		return false, nosqlplugin.NewConditionFailure("asyncWorkflowQueue")
	}
	return unclaimed, nil
}

func asyncWorkflowCASNotApplied(shardID int, sourceCluster string) error {
	return fmt.Errorf("async workflow queue conditional write for shard %d, source cluster %q could not be applied after %d attempts",
		shardID, sourceCluster, asyncWorkflowCASMaxAttempts)
}

// SelectAsyncWorkflowMessages returns message rows after the exclusive lower bound.
func (db *CDB) SelectAsyncWorkflowMessages(
	ctx context.Context,
	shardID int,
	sourceCluster string,
	exclusiveMinMessageID int64,
	pageSize int,
) ([]*nosqlplugin.AsyncWorkflowMessageRow, error) {
	query := db.session.Query(templateSelectAsyncWorkflowMessagesQuery,
		shardID,
		asyncWorkflowRowTypeMessage,
		sourceCluster,
		exclusiveMinMessageID,
	).PageSize(pageSize).WithContext(ctx)

	iter := query.Iter()
	if iter == nil {
		return nil, &types.InternalServiceError{Message: "SelectAsyncWorkflowMessages operation failed. Not able to create query iterator."}
	}

	var rows []*nosqlplugin.AsyncWorkflowMessageRow
	for len(rows) < pageSize {
		row := &nosqlplugin.AsyncWorkflowMessageRow{
			ShardID:       shardID,
			SourceCluster: sourceCluster,
		}
		if !iter.Scan(
			&row.MessageID,
			&row.Payload,
			&row.PayloadEncoding,
			&row.DomainName,
			&row.WorkflowID,
			&row.RequestID,
			&row.RequestType,
			&row.CreatedTime,
		) {
			break
		}
		rows = append(rows, row)
	}

	if err := iter.Close(); err != nil {
		return nil, err
	}
	return rows, nil
}

// SelectAsyncWorkflowAckLevels returns every source cluster's control-row ack level for a shard.
func (db *CDB) SelectAsyncWorkflowAckLevels(ctx context.Context, shardID int) (map[string]int64, error) {
	query := db.session.Query(templateSelectAsyncWorkflowAckLevelsQuery,
		shardID,
		asyncWorkflowRowTypeControl,
	).WithContext(ctx)

	iter := query.Iter()
	if iter == nil {
		return nil, &types.InternalServiceError{Message: "SelectAsyncWorkflowAckLevels operation failed. Not able to create query iterator."}
	}

	levels := make(map[string]int64)
	var sourceCluster string
	var ackLevel int64
	for iter.Scan(&sourceCluster, &ackLevel) {
		levels[sourceCluster] = ackLevel
	}
	if err := iter.Close(); err != nil {
		return nil, err
	}
	return levels, nil
}

// UpsertAsyncWorkflowAckLevel creates a control row or monotonically advances its ack level.
func (db *CDB) UpsertAsyncWorkflowAckLevel(
	ctx context.Context,
	shardID int,
	sourceCluster string,
	ackLevel int64,
	now time.Time,
) error {
	insert := db.session.Query(templateInsertAsyncWorkflowAckLevelQuery,
		shardID,
		asyncWorkflowRowTypeControl,
		sourceCluster,
		asyncWorkflowControlMessageID,
		ackLevel,
		now,
		now,
	).WithContext(ctx)
	applied, err := insert.MapScanCAS(make(map[string]interface{}))
	if err != nil {
		return err
	}
	if applied {
		return nil
	}

	update := db.session.Query(templateUpdateAsyncWorkflowAckLevelQuery,
		ackLevel,
		now,
		shardID,
		asyncWorkflowRowTypeControl,
		sourceCluster,
		asyncWorkflowControlMessageID,
		ackLevel,
	).WithContext(ctx)
	_, err = update.MapScanCAS(make(map[string]interface{}))
	return err
}

// RangeDeleteAsyncWorkflowMessages deletes message rows through the inclusive bound.
// It is scoped to type=0 so the control row is never deleted. Like the base tasks table,
// the range delete is deliberately unfenced.
func (db *CDB) RangeDeleteAsyncWorkflowMessages(ctx context.Context, shardID int, sourceCluster string, inclusiveMaxMessageID int64) error {
	query := db.session.Query(templateRangeDeleteAsyncWorkflowMessagesQuery,
		shardID,
		asyncWorkflowRowTypeMessage,
		sourceCluster,
		inclusiveMaxMessageID,
	).WithContext(ctx)
	return db.executeWithConsistencyAll(query)
}
