// Copyright (c) 2025 Uber Technologies, Inc.
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in
// all copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
// THE SOFTWARE.

package cassandra

import (
	"context"

	gogocql "github.com/gocql/gocql"

	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/persistence/nosql/nosqlplugin"
	"github.com/uber/cadence/common/persistence/nosql/nosqlplugin/cassandra/gocql"
	"github.com/uber/cadence/common/types"
)

// Placeholders for key columns that do not apply to a given row type. Non-key columns
// that do not apply are bound to gogocql.UnsetValue instead.
//
// Both text values are owner_ids, sharing columns with live ones, so neither may ever equal a
// real hold. Two things prevent it: the frontend rejects an empty workflow id, and emptyRunID
// has 'f' in its version and variant nibbles, which uuid.New() cannot produce. The -1 and -2
// only keep the two sentinels apart.
//
// They are literals rather than computed from the encoder because they are bytes already in
// the database, and ownerNoneSentinel is part of a token row's primary key. Deriving them
// would let a change to the encoding silently re-point this code at rows that do not exist.
const (
	emptyTokenID = -1 // token_id on owner rows (key); negative, never a real slot id

	ownerNoneSentinel = "0::30000000-0000-f000-f000-000000000000:-1" // owner_id on token rows (key)
	freeSentinel      = "0::30000000-0000-f000-f000-000000000000:-2" // holder of an unheld token row (LWT-compared)
)

// GrantSemaphoreToken marks a token as held by an owner with one atomic batch of two guarded writes:
//   - set the token row's holder to the owner, only if the token is FREE or has no row yet
//     (IF holder IN (FREE, null))
//   - insert the owner row, only if it does not exist (IF NOT EXISTS)
//
// The token id is not checked against the bucket's range; the caller must pass one the bucket owns.
func (db *CDB) GrantSemaphoreToken(ctx context.Context, row *nosqlplugin.SemaphoreOwnershipRow) (nosqlplugin.SemaphoreGrantResult, error) {
	batch := db.session.NewBatch(gocql.LoggedBatch).WithContext(ctx)
	batch.Query(templateGrantSemaphoreTokenUpdateQuery,
		row.OwnerID,     // SET holder = owner_id
		row.UpdatedTime, // SET updated_time
		row.DomainID,
		row.SemaphoreName,
		row.Bucket,
		persistence.SemaphoreRowTypeToken,
		row.TokenID,
		ownerNoneSentinel, // token row's owner_id key
		freeSentinel,      // the ? in IF holder IN (?, null); null is in the query and matches a token with no row
	)
	batch.Query(templateGrantSemaphoreOwnerInsertQuery,
		row.DomainID,
		row.SemaphoreName,
		row.Bucket,
		persistence.SemaphoreRowTypeOwner,
		emptyTokenID,
		row.OwnerID,
		gogocql.UnsetValue, // holder does not apply to an owner row
		row.TokenID,        // held_token
		row.UpdatedTime,
	)
	previous := make(map[string]interface{})
	applied, iter, err := db.session.MapExecuteBatchCAS(batch, previous)
	if err != nil {
		if iter != nil {
			_ = iter.Close()
		}
		return nosqlplugin.SemaphoreGrantResult{}, err
	}
	if applied {
		if iter != nil {
			_ = iter.Close()
		}
		return nosqlplugin.SemaphoreGrantResult{Outcome: persistence.SemaphoreGrantApplied}, nil
	}
	// Not applied: walk the returned rows (first in `previous`, the rest via the
	// iterator) to find the owner row and read the token it already holds.
	heldToken := parseAlreadyHeldTokenFromCAS(previous, iter)
	if iter != nil {
		_ = iter.Close()
	}
	if heldToken > 0 {
		return nosqlplugin.SemaphoreGrantResult{
			Outcome:   persistence.SemaphoreGrantAlreadyHeld,
			HeldToken: heldToken,
		}, nil
	}
	return nosqlplugin.SemaphoreGrantResult{Outcome: persistence.SemaphoreGrantSlotTaken}, nil
}

// parseAlreadyHeldTokenFromCAS inspects the CAS result of a not-applied grant
// batch and returns the token this owner already holds, or 0 if the only conflict
// was the slot already being taken. MapExecuteBatchCAS returns the first
// conflicting row in `previous` and the remaining rows through the iterator;
// either may be the owner row, so we check both.
func parseAlreadyHeldTokenFromCAS(previous map[string]interface{}, iter gocql.Iter) int {
	if heldToken, ok := parseHeldTokenIfOwnerRow(previous); ok {
		return heldToken
	}
	if iter == nil {
		return 0
	}
	row := make(map[string]interface{})
	for iter.MapScan(row) {
		if heldToken, ok := parseHeldTokenIfOwnerRow(row); ok {
			return heldToken
		}
		row = make(map[string]interface{})
	}
	return 0
}

// parseHeldTokenIfOwnerRow returns the held_token of an owner (reverse-index) CAS row.
// ok is false for any other row type, and for an owner row whose held_token is absent or
// not positive: that owner holds no valid token.
func parseHeldTokenIfOwnerRow(row map[string]interface{}) (int, bool) {
	rowType, ok := row["type"].(int)
	if !ok || rowType != int(persistence.SemaphoreRowTypeOwner) {
		return 0, false
	}
	heldToken, ok := row["held_token"].(int)
	if !ok || heldToken <= 0 {
		return 0, false
	}
	return heldToken, true
}

// ReleaseSemaphoreToken frees row.TokenID via one atomic batch: the token row's
// holder is reset to free only if it is still held by row.OwnerID, and the
// matching owner row is deleted. Returns applied == false (not an error) for a
// best-effort no-op (something else already touched the slot).
func (db *CDB) ReleaseSemaphoreToken(ctx context.Context, row *nosqlplugin.SemaphoreOwnershipRow) (bool, error) {
	batch := db.session.NewBatch(gocql.LoggedBatch).WithContext(ctx)
	batch.Query(templateReleaseSemaphoreTokenUpdateQuery,
		freeSentinel,    // SET holder = FREE
		row.UpdatedTime, // SET updated_time
		row.DomainID,
		row.SemaphoreName,
		row.Bucket,
		persistence.SemaphoreRowTypeToken,
		row.TokenID,
		ownerNoneSentinel,
		row.OwnerID, // IF holder = owner_id
	)
	batch.Query(templateReleaseSemaphoreOwnerDeleteQuery,
		row.DomainID,
		row.SemaphoreName,
		row.Bucket,
		persistence.SemaphoreRowTypeOwner,
		emptyTokenID,
		row.OwnerID,
	)
	applied, iter, err := db.session.MapExecuteBatchCAS(batch, make(map[string]interface{}))
	if iter != nil {
		_ = iter.Close()
	}
	if err != nil {
		return false, err
	}
	return applied, nil
}

// SelectSemaphoreOwnershipByToken reads a slot's forward (token) row by token id.
func (db *CDB) SelectSemaphoreOwnershipByToken(ctx context.Context, domainID, semaphoreName string, bucket, tokenID int) (*nosqlplugin.SemaphoreOwnershipRow, error) {
	row := &nosqlplugin.SemaphoreOwnershipRow{}
	query := db.session.Query(templateSelectSemaphoreOwnershipByTokenQuery,
		domainID, semaphoreName, bucket, persistence.SemaphoreRowTypeToken, tokenID,
	).WithContext(ctx)
	if err := scanSemaphoreOwnershipRow(query, row); err != nil {
		return nil, err
	}
	return row, nil
}

// SelectSemaphoreOwnershipByOwner reads a hold's reverse (owner) row by owner id.
func (db *CDB) SelectSemaphoreOwnershipByOwner(ctx context.Context, domainID, semaphoreName string, bucket int, ownerID string) (*nosqlplugin.SemaphoreOwnershipRow, error) {
	row := &nosqlplugin.SemaphoreOwnershipRow{}
	query := db.session.Query(templateSelectSemaphoreOwnershipByOwnerQuery,
		domainID, semaphoreName, bucket, persistence.SemaphoreRowTypeOwner, emptyTokenID, ownerID,
	).WithContext(ctx)
	if err := scanSemaphoreOwnershipRow(query, row); err != nil {
		return nil, err
	}
	return row, nil
}

// SelectSemaphoreTokenRowsByBucket scans a bucket's token rows, paginated.
func (db *CDB) SelectSemaphoreTokenRowsByBucket(ctx context.Context, filter *nosqlplugin.SemaphoreOwnershipFilter) ([]*nosqlplugin.SemaphoreOwnershipRow, []byte, error) {
	query := db.session.Query(templateSelectSemaphoreTokenRowsByBucketQuery,
		filter.DomainID, filter.SemaphoreName, filter.Bucket, persistence.SemaphoreRowTypeToken,
	).WithContext(ctx)

	if filter.PageSize > 0 {
		query = query.PageSize(filter.PageSize)
	}
	if len(filter.NextPageToken) > 0 {
		query = query.PageState(filter.NextPageToken)
	}

	iter := query.Iter()
	if iter == nil {
		return nil, nil, &types.InternalServiceError{
			Message: "SelectSemaphoreTokenRowsByBucket operation failed. Not able to create query iterator.",
		}
	}

	var rows []*nosqlplugin.SemaphoreOwnershipRow
	row := &nosqlplugin.SemaphoreOwnershipRow{}
	for iter.Scan(
		&row.DomainID,
		&row.SemaphoreName,
		&row.Bucket,
		&row.RowType,
		&row.TokenID,
		&row.OwnerID,
		&row.Holder,
		&row.HeldToken,
		&row.UpdatedTime,
	) {
		normalizeSemaphoreOwnershipRow(row)
		rows = append(rows, row)
		row = &nosqlplugin.SemaphoreOwnershipRow{}

		// Must match query.PageSize above: the token below points past the driver's whole
		// page, so breaking earlier would skip rows.
		if filter.PageSize > 0 && len(rows) >= filter.PageSize {
			break
		}
	}

	nextPageToken := iter.PageState()
	if err := iter.Close(); err != nil {
		return nil, nil, err
	}

	return rows, nextPageToken, nil
}

// scanSemaphoreOwnershipRow scans a single-row read (forward or reverse) into row and
// normalizes the sentinel columns to zero values.
func scanSemaphoreOwnershipRow(query gocql.Query, row *nosqlplugin.SemaphoreOwnershipRow) error {
	if err := query.Scan(
		&row.DomainID,
		&row.SemaphoreName,
		&row.Bucket,
		&row.RowType,
		&row.TokenID,
		&row.OwnerID,
		&row.Holder,
		&row.HeldToken,
		&row.UpdatedTime,
	); err != nil {
		return err
	}
	normalizeSemaphoreOwnershipRow(row)
	return nil
}

// normalizeSemaphoreOwnershipRow maps the plugin's internal sentinels back to zero
// values so they never leak past this package: an absent owner_id becomes "",
// an unheld holder becomes "", and a not-applicable token id becomes 0.
//
// Columns no write sets (held_token on token rows, holder on owner rows) already
// read back as the zero value, so they need no mapping.
func normalizeSemaphoreOwnershipRow(row *nosqlplugin.SemaphoreOwnershipRow) {
	if row.OwnerID == ownerNoneSentinel {
		row.OwnerID = ""
	}
	if row.Holder == freeSentinel {
		row.Holder = ""
	}
	if row.TokenID == emptyTokenID {
		row.TokenID = 0
	}
}
