package history

import (
	"context"
	"fmt"

	"github.com/uber/cadence/.gen/go/sqlblobs"
	historyclient "github.com/uber/cadence/client/history"
	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/codec"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/types"
)

type producerImpl struct {
	historyClient    historyclient.Client
	numHistoryShards int
	encoder          *codec.ThriftRWEncoder
	logger           log.Logger
}

func newProducer(historyClient historyclient.Client, numHistoryShards int, logger log.Logger) *producerImpl {
	return &producerImpl{
		historyClient:    historyClient,
		numHistoryShards: numHistoryShards,
		encoder:          codec.NewThriftRWEncoder(),
		logger:           logger,
	}
}

func (p *producerImpl) Publish(ctx context.Context, message interface{}) error {
	msg, ok := message.(*sqlblobs.AsyncRequestMessage)
	if !ok {
		return fmt.Errorf("unexpected message type %T, expected *sqlblobs.AsyncRequestMessage", message)
	}

	// The frontend sets the partition key to the workflow ID. It picks the history shard, so the
	// message is queued on the shard that owns the workflow.
	workflowID := msg.GetPartitionKey()
	if msg.GetDomainName() == "" {
		return &types.BadRequestError{Message: "Domain is required for async requests on a history-backed queue."}
	}
	if msg.GetRequestID() == "" {
		return &types.BadRequestError{Message: "RequestID is required for async requests on a history-backed queue."}
	}

	requestType, err := asyncRequestType(msg.GetType())
	if err != nil {
		return err
	}
	payload, err := p.encoder.Encode(msg)
	if err != nil {
		return err
	}

	shardID := common.WorkflowIDToHistoryShard(workflowID, p.numHistoryShards)
	_, err = p.historyClient.EnqueueAsyncWorkflowMessage(ctx, &types.EnqueueAsyncWorkflowMessageRequest{
		ShardID:     int32(shardID),
		DomainName:  msg.GetDomainName(),
		WorkflowID:  workflowID,
		RequestID:   msg.GetRequestID(),
		RequestType: requestType.Ptr(),
		Payload: &types.DataBlob{
			EncodingType: types.EncodingTypeThriftRW.Ptr(),
			Data:         payload,
		},
	})
	if err != nil {
		p.logger.Debug(
			"Failed to enqueue async workflow message",
			tag.ShardID(shardID),
			tag.WorkflowID(workflowID),
			tag.Error(err),
		)
		return err
	}
	return nil
}

func asyncRequestType(t sqlblobs.AsyncRequestType) (types.AsyncWorkflowRequestType, error) {
	switch t {
	case sqlblobs.AsyncRequestTypeStartWorkflowExecutionAsyncRequest:
		return types.AsyncWorkflowRequestTypeStartWorkflowExecution, nil
	case sqlblobs.AsyncRequestTypeSignalWithStartWorkflowExecutionAsyncRequest:
		return types.AsyncWorkflowRequestTypeSignalWithStartWorkflowExecution, nil
	default:
		return 0, &types.BadRequestError{Message: fmt.Sprintf("unsupported async request type %v", t)}
	}
}
