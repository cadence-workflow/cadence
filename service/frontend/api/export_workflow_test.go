package api

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"hash/crc32"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/frontend/validate"
)

const (
	exportTestDomain   = "test-domain"
	exportTestDomainID = "domain-id"
)

func TestExportWorkflowExecution_Validation(t *testing.T) {
	tests := map[string]struct {
		req     *types.ExportWorkflowExecutionRequest
		wantErr string
	}{
		"nil request": {
			wantErr: "Request is nil",
		},
		"empty domain": {
			req:     &types.ExportWorkflowExecutionRequest{},
			wantErr: "Domain not set",
		},
		"missing workflow ID": {
			req: &types.ExportWorkflowExecutionRequest{
				Domain:    exportTestDomain,
				Execution: &types.WorkflowExecution{},
			},
			wantErr: "WorkflowId is not set",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			wh, _ := setupMocksForWorkflowHandler(t)
			_, err := wh.ExportWorkflowExecution(context.Background(), tc.req)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestExportWorkflowExecution_FirstPage(t *testing.T) {
	execution := &types.WorkflowExecution{WorkflowID: "wf-1", RunID: uuid.NewString()}
	branchToken := []byte("branch-token")
	firstBatch := []*types.HistoryEvent{
		{ID: 1, EventType: types.EventTypeWorkflowExecutionStarted.Ptr()},
		{ID: 2, EventType: types.EventTypeDecisionTaskScheduled.Ptr()},
	}
	lastBatch := []*types.HistoryEvent{
		{ID: 3, EventType: types.EventTypeDecisionTaskStarted.Ptr()},
		{ID: 4, EventType: types.EventTypeDecisionTaskCompleted.Ptr()},
		{ID: 5, EventType: types.EventTypeWorkflowExecutionCompleted.Ptr()},
	}

	tests := map[string]struct {
		state             int
		lastEventID       *int64
		batches           [][]*types.HistoryEvent
		noRead            bool
		persistenceToken  []byte
		wantMaxEventID    int64
		wantBatchIDs      [][]int64
		wantNextPageToken bool
		wantErr           string
	}{
		"whole history in one page": {
			wantMaxEventID: 6,
			wantBatchIDs:   [][]int64{{1, 2}, {3, 4, 5}},
		},
		"history with more pages returns a next page token": {
			batches:           [][]*types.HistoryEvent{firstBatch},
			persistenceToken:  []byte("persistence-token"),
			wantMaxEventID:    6,
			wantBatchIDs:      [][]int64{{1, 2}},
			wantNextPageToken: true,
		},
		"page that reaches the last event ends the export": {
			persistenceToken: []byte("persistence-token"),
			wantMaxEventID:   6,
			wantBatchIDs:     [][]int64{{1, 2}, {3, 4, 5}},
		},
		"history cut at the last event of a batch": {
			lastEventID:    common.Int64Ptr(5),
			wantMaxEventID: 6,
			wantBatchIDs:   [][]int64{{1, 2}, {3, 4, 5}},
		},
		"cut at an event in the middle of a batch is refused": {
			lastEventID:    common.Int64Ptr(3),
			wantMaxEventID: 4,
			wantErr:        "LastEventID 3 must be the last event of a history batch, its batch ends at event 5",
		},
		"last event on a later page is checked on that page": {
			lastEventID:       common.Int64Ptr(5),
			batches:           [][]*types.HistoryEvent{firstBatch},
			persistenceToken:  []byte("persistence-token"),
			wantMaxEventID:    6,
			wantBatchIDs:      [][]int64{{1, 2}},
			wantNextPageToken: true,
		},
		"zombie run is refused": {
			state:   persistence.WorkflowStateZombie,
			noRead:  true,
			wantErr: "Cannot export a zombie workflow run.",
		},
		"last event ID of zero is refused": {
			lastEventID: common.Int64Ptr(0),
			noRead:      true,
			wantErr:     "LastEventID is out of range",
		},
		"last event ID after the last event is refused": {
			lastEventID: common.Int64Ptr(6),
			noRead:      true,
			wantErr:     "LastEventID is out of range",
		},
		"cut at an event that does not end a decision task is refused": {
			lastEventID:    common.Int64Ptr(2),
			batches:        [][]*types.HistoryEvent{firstBatch},
			wantMaxEventID: 3,
			wantErr:        "LastEventID 2 must be a DecisionTaskStarted, DecisionTaskTimedOut, DecisionTaskFailed or workflow close event",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			wh, deps := setupMocksForWorkflowHandler(t)
			shardID := common.WorkflowIDToHistoryShard(execution.WorkflowID, wh.config.NumHistoryShards)
			deps.mockDomainCache.EXPECT().GetDomainID(exportTestDomain).Return(exportTestDomainID, nil)
			state := int32(persistence.WorkflowStateCompleted)
			if tc.state != 0 {
				state = int32(tc.state)
			}
			deps.mockHistoryClient.EXPECT().GetMutableState(gomock.Any(), &types.GetMutableStateRequest{
				DomainUUID: exportTestDomainID,
				Execution:  execution,
			}).Return(&types.GetMutableStateResponse{
				Execution:     execution,
				WorkflowState: &state,
				VersionHistories: &types.VersionHistories{
					Histories: []*types.VersionHistory{{
						BranchToken: branchToken,
						Items:       []*types.VersionHistoryItem{{EventID: 5, Version: 1}},
					}},
				},
			}, nil)
			if !tc.noRead {
				batches := tc.batches
				if batches == nil {
					batches = [][]*types.HistoryEvent{firstBatch, lastBatch}
				}
				blobs := make([]*persistence.DataBlob, 0, len(batches))
				for _, batch := range batches {
					blobs = append(blobs, serializeExportTestBatch(t, batch))
				}
				deps.mockHistoryV2Mgr.On("ReadRawHistoryBranch", mock.Anything, &persistence.ReadHistoryBranchRequest{
					BranchToken: branchToken,
					MinEventID:  constants.FirstEventID,
					MaxEventID:  tc.wantMaxEventID,
					PageSize:    constants.GetHistoryMaxPageSize,
					ShardID:     common.IntPtr(shardID),
					DomainName:  exportTestDomain,
				}).Return(&persistence.ReadRawHistoryBranchResponse{
					HistoryEventBlobs: blobs,
					NextPageToken:     tc.persistenceToken,
				}, nil).Once()
			}

			resp, err := wh.ExportWorkflowExecution(context.Background(), &types.ExportWorkflowExecutionRequest{
				Domain:      exportTestDomain,
				Execution:   execution,
				LastEventID: tc.lastEventID,
			})
			if tc.wantErr != "" {
				var badRequestErr *types.BadRequestError
				require.ErrorAs(t, err, &badRequestErr)
				assert.Contains(t, badRequestErr.Message, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, execution, resp.Execution)
			assert.Equal(t, constants.ExportVersion, resp.Version)
			require.Len(t, resp.HistoryBatches, len(tc.wantBatchIDs))
			for i, blob := range resp.HistoryBatches {
				assert.Equal(t, tc.wantBatchIDs[i], exportTestBatchIDs(t, blob))
				assert.Equal(t, crc32.ChecksumIEEE(blob.Data), binary.LittleEndian.Uint32(blob.Checksum))
			}

			if !tc.wantNextPageToken {
				assert.Empty(t, resp.NextPageToken)
				return
			}
			var token exportContinuationToken
			require.NoError(t, json.Unmarshal(resp.NextPageToken, &token))
			assert.Equal(t, exportContinuationToken{
				BranchToken:      branchToken,
				MaxEventID:       tc.wantMaxEventID,
				ShardID:          shardID,
				Execution:        execution,
				DomainID:         exportTestDomainID,
				DomainName:       exportTestDomain,
				ClusterName:      wh.GetClusterMetadata().GetCurrentClusterName(),
				PersistenceToken: tc.persistenceToken,
			}, token)
		})
	}
}

func TestExportWorkflowExecution_RunningWorkflow(t *testing.T) {
	execution := &types.WorkflowExecution{WorkflowID: "wf-1", RunID: uuid.NewString()}
	branchToken := []byte("branch-token")
	firstBatches := [][]*types.HistoryEvent{
		{{ID: 1, EventType: types.EventTypeWorkflowExecutionStarted.Ptr()}, {ID: 2, EventType: types.EventTypeDecisionTaskScheduled.Ptr()}},
		{{ID: 3, EventType: types.EventTypeDecisionTaskStarted.Ptr()}},
		{{ID: 4, EventType: types.EventTypeDecisionTaskCompleted.Ptr()}, {ID: 5, EventType: types.EventTypeTimerStarted.Ptr()}},
		{{ID: 6, EventType: types.EventTypeTimerFired.Ptr()}},
	}
	// event 8 is a DecisionTaskStarted event that ends its batch
	event8EndsBatch := append(slices.Clone(firstBatches),
		[]*types.HistoryEvent{{ID: 7, EventType: types.EventTypeDecisionTaskScheduled.Ptr()}},
		[]*types.HistoryEvent{{ID: 8, EventType: types.EventTypeDecisionTaskStarted.Ptr()}},
		[]*types.HistoryEvent{{ID: 9, EventType: types.EventTypeDecisionTaskCompleted.Ptr()}, {ID: 10, EventType: types.EventTypeActivityTaskScheduled.Ptr()}},
	)
	// event 8 is a DecisionTaskStarted event in the middle of its batch, so the last event that the export can stop at
	// is event 3
	event8InBatch := append(slices.Clone(firstBatches),
		[]*types.HistoryEvent{
			{ID: 7, EventType: types.EventTypeDecisionTaskScheduled.Ptr()},
			{ID: 8, EventType: types.EventTypeDecisionTaskStarted.Ptr()},
			{ID: 9, EventType: types.EventTypeDecisionTaskCompleted.Ptr()},
			{ID: 10, EventType: types.EventTypeActivityTaskScheduled.Ptr()},
		},
	)
	event8InBatchThenMore := append(slices.Clone(event8InBatch),
		[]*types.HistoryEvent{{ID: 11, EventType: types.EventTypeActivityTaskStarted.Ptr()}},
	)

	// these cases have no LastEventID in the request, so the export ends at the last event that IsExportStopEvent
	// accepts and that ends its batch. wantLastEventID is that event.
	// To find it, the server first does a tail read: it reads only the batches from PreviousStartedEventID, the
	// started event of the last completed decision, to the end of the history, so a long history is not read in full.
	// When the tail read finds no such event, or there is no PreviousStartedEventID, the server does a full read of
	// the history from the first event.
	tests := map[string]struct {
		history                [][]*types.HistoryEvent
		previousStartedEventID int64
		// tailBatches are the batches that the tail read returns
		tailBatches     [][]*types.HistoryEvent
		tailErr         error
		fullRead        bool
		wantLastEventID int64
		wantErr         string
	}{
		"tail read: event 8 is a DecisionTaskStarted event that ends its batch, so the export ends at event 8": {
			history:                event8EndsBatch,
			previousStartedEventID: 8,
			tailBatches:            event8EndsBatch[5:],
			wantLastEventID:        8,
		},
		"tail read error is returned": {
			history:                event8EndsBatch,
			previousStartedEventID: 8,
			tailErr:                &types.BadRequestError{Message: "tail read failed"},
			wantErr:                "tail read failed",
		},
		"empty tail read, full read: event 8 is a DecisionTaskStarted event in the middle of its batch, so the export ends at event 3, a DecisionTaskStarted event that ends its batch": {
			history:                event8InBatch,
			previousStartedEventID: 8,
			// the store returns no batch, because no batch starts at or after event 8
			tailErr:         &types.EntityNotExistsError{Message: "Workflow execution history not found."},
			fullRead:        true,
			wantLastEventID: 3,
		},
		"tail read with no stop event that ends its batch, full read: the export ends at event 3, a DecisionTaskStarted event that ends its batch": {
			history:                event8InBatchThenMore,
			previousStartedEventID: 8,
			// the store skips the batch of event 8, because the batch starts before event 8
			tailBatches:     event8InBatchThenMore[5:],
			fullRead:        true,
			wantLastEventID: 3,
		},
		"full read without a tail read (no completed decision): event 8 is a DecisionTaskStarted event that ends its batch, so the export ends at event 8": {
			history:         event8EndsBatch,
			fullRead:        true,
			wantLastEventID: 8,
		},
		"no stop event that ends its batch is refused": {
			history:  firstBatches[:1],
			fullRead: true,
			wantErr:  "The running workflow has no event that the export can stop at.",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			wh, deps := setupMocksForWorkflowHandler(t)
			shardID := common.WorkflowIDToHistoryShard(execution.WorkflowID, wh.config.NumHistoryShards)
			deps.mockDomainCache.EXPECT().GetDomainID(exportTestDomain).Return(exportTestDomainID, nil)
			state := int32(persistence.WorkflowStateRunning)
			lastBatch := tc.history[len(tc.history)-1]
			lastEventID := lastBatch[len(lastBatch)-1].ID
			var previousStartedEventID *int64
			if tc.previousStartedEventID != 0 {
				previousStartedEventID = common.Int64Ptr(tc.previousStartedEventID)
			}
			deps.mockHistoryClient.EXPECT().GetMutableState(gomock.Any(), &types.GetMutableStateRequest{
				DomainUUID: exportTestDomainID,
				Execution:  execution,
			}).Return(&types.GetMutableStateResponse{
				Execution:              execution,
				WorkflowState:          &state,
				IsWorkflowRunning:      true,
				PreviousStartedEventID: previousStartedEventID,
				VersionHistories: &types.VersionHistories{
					Histories: []*types.VersionHistory{{
						BranchToken: branchToken,
						Items:       []*types.VersionHistoryItem{{EventID: lastEventID, Version: 1}},
					}},
				},
			}, nil)
			expectRead := func(minEventID, maxEventID int64, readBatches [][]*types.HistoryEvent) {
				blobs := make([]*persistence.DataBlob, 0, len(readBatches))
				for _, batch := range readBatches {
					blobs = append(blobs, serializeExportTestBatch(t, batch))
				}
				deps.mockHistoryV2Mgr.On("ReadRawHistoryBranch", mock.Anything, &persistence.ReadHistoryBranchRequest{
					BranchToken: branchToken,
					MinEventID:  minEventID,
					MaxEventID:  maxEventID,
					PageSize:    constants.GetHistoryMaxPageSize,
					ShardID:     common.IntPtr(shardID),
					DomainName:  exportTestDomain,
				}).Return(&persistence.ReadRawHistoryBranchResponse{HistoryEventBlobs: blobs}, nil).Once()
			}
			if tc.tailErr != nil {
				deps.mockHistoryV2Mgr.On("ReadRawHistoryBranch", mock.Anything, &persistence.ReadHistoryBranchRequest{
					BranchToken: branchToken,
					MinEventID:  tc.previousStartedEventID,
					MaxEventID:  lastEventID + 1,
					PageSize:    constants.GetHistoryMaxPageSize,
					ShardID:     common.IntPtr(shardID),
					DomainName:  exportTestDomain,
				}).Return(nil, tc.tailErr).Once()
			}
			if tc.tailBatches != nil {
				expectRead(tc.previousStartedEventID, lastEventID+1, tc.tailBatches)
			}
			if tc.fullRead {
				expectRead(constants.FirstEventID, lastEventID+1, tc.history)
			}
			// the export reads the batches up to the batch that ends at the last event of the export
			var wantBatches [][]*types.HistoryEvent
			var wantIDs []int64
			for _, batch := range tc.history {
				if batch[len(batch)-1].ID > tc.wantLastEventID {
					break
				}
				wantBatches = append(wantBatches, batch)
				for _, event := range batch {
					wantIDs = append(wantIDs, event.ID)
				}
			}
			if tc.wantErr == "" {
				expectRead(constants.FirstEventID, tc.wantLastEventID+1, wantBatches)
			}

			resp, err := wh.ExportWorkflowExecution(context.Background(), &types.ExportWorkflowExecutionRequest{
				Domain:    exportTestDomain,
				Execution: execution,
			})
			if tc.wantErr != "" {
				var badRequestErr *types.BadRequestError
				require.ErrorAs(t, err, &badRequestErr)
				assert.Equal(t, tc.wantErr, badRequestErr.Message)
				// every expected read must happen, so a case can not skip the tail read or the full read
				deps.mockHistoryV2Mgr.AssertExpectations(t)
				return
			}
			require.NoError(t, err)
			var ids []int64
			for _, blob := range resp.HistoryBatches {
				ids = append(ids, exportTestBatchIDs(t, blob)...)
			}
			assert.Equal(t, wantIDs, ids)
			assert.Equal(t, tc.wantLastEventID, ids[len(ids)-1])
			assert.Empty(t, resp.NextPageToken)
			deps.mockHistoryV2Mgr.AssertExpectations(t)
		})
	}
}

func TestExportWorkflowExecution_NextPage(t *testing.T) {
	execution := &types.WorkflowExecution{WorkflowID: "wf-1", RunID: uuid.NewString()}
	batch := []*types.HistoryEvent{
		{ID: 6, EventType: types.EventTypeDecisionTaskScheduled.Ptr()},
		{ID: 7, EventType: types.EventTypeDecisionTaskStarted.Ptr()},
	}

	tests := map[string]struct {
		domainID          string
		otherCluster      bool
		invalid           bool
		requestWorkflowID string
		requestRunID      string
		maxEventID        int64
		emptyPage         bool
		morePages         bool
		noRead            bool
		wantIDs           []int64
		wantNextPageToken bool
		wantErr           string
	}{
		"next page is read with the token": {
			domainID: exportTestDomainID,
			wantIDs:  []int64{6, 7},
		},
		"next page is read when the request has the run ID of the token": {
			domainID:     exportTestDomainID,
			requestRunID: execution.RunID,
			wantIDs:      []int64{6, 7},
		},
		"page that reaches the last event ends the export": {
			domainID:  exportTestDomainID,
			morePages: true,
			wantIDs:   []int64{6, 7},
		},
		"page before the last event returns a next page token": {
			domainID:          exportTestDomainID,
			maxEventID:        10,
			morePages:         true,
			wantIDs:           []int64{6, 7},
			wantNextPageToken: true,
		},
		"last event in the middle of a batch is refused on the page that has it": {
			domainID:   exportTestDomainID,
			maxEventID: 7,
			wantErr:    "LastEventID 6 must be the last event of a history batch, its batch ends at event 7",
		},
		"last event not found by the last page is refused": {
			domainID:   exportTestDomainID,
			maxEventID: 10,
			wantErr:    "LastEventID 9 not found in the history",
		},
		"empty last page is refused": {
			domainID:  exportTestDomainID,
			emptyPage: true,
			wantErr:   "LastEventID 7 not found in the history",
		},
		"token for another workflow is refused": {
			domainID:          exportTestDomainID,
			requestWorkflowID: "wf-2",
			noRead:            true,
			wantErr:           validate.ErrNextPageTokenWorkflowIDMismatch.Message,
		},
		"token for another run is refused": {
			domainID:     exportTestDomainID,
			requestRunID: uuid.NewString(),
			noRead:       true,
			wantErr:      validate.ErrNextPageTokenRunIDMismatch.Message,
		},
		"invalid token is refused": {
			invalid: true,
			noRead:  true,
			wantErr: validate.ErrInvalidNextPageToken.Message,
		},
		"token from another domain is refused": {
			domainID: "other-domain-id",
			noRead:   true,
			wantErr:  validate.ErrNextPageTokenDomainMismatch.Message,
		},
		"token from another cluster is refused": {
			domainID:     exportTestDomainID,
			otherCluster: true,
			noRead:       true,
			wantErr:      errExportTokenFromOtherCluster.Message,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			wh, deps := setupMocksForWorkflowHandler(t)
			deps.mockDomainCache.EXPECT().GetDomainID(exportTestDomain).Return(exportTestDomainID, nil)

			clusterName := wh.GetClusterMetadata().GetCurrentClusterName()
			if tc.otherCluster {
				clusterName = "other-cluster"
			}
			maxEventID := int64(8)
			if tc.maxEventID != 0 {
				maxEventID = tc.maxEventID
			}
			token := exportContinuationToken{
				BranchToken:      []byte("branch-token"),
				MaxEventID:       maxEventID,
				ShardID:          common.WorkflowIDToHistoryShard(execution.WorkflowID, wh.config.NumHistoryShards),
				Execution:        execution,
				DomainID:         tc.domainID,
				DomainName:       exportTestDomain,
				ClusterName:      clusterName,
				PersistenceToken: []byte("persistence-token"),
			}
			nextPageToken, err := json.Marshal(token)
			require.NoError(t, err)
			// The branch token of the next page token is checked with the branches of the execution.
			deps.mockHistoryClient.EXPECT().GetMutableState(gomock.Any(), &types.GetMutableStateRequest{
				DomainUUID: exportTestDomainID,
				Execution:  execution,
			}).Return(&types.GetMutableStateResponse{
				Execution: execution,
				VersionHistories: &types.VersionHistories{
					Histories: []*types.VersionHistory{{BranchToken: token.BranchToken}},
				},
			}, nil).AnyTimes()
			if tc.invalid {
				nextPageToken = []byte("not json")
			}
			if !tc.noRead {
				var blobs []*persistence.DataBlob
				if !tc.emptyPage {
					blobs = []*persistence.DataBlob{serializeExportTestBatch(t, batch)}
				}
				var persistenceNextPageToken []byte
				if tc.morePages {
					persistenceNextPageToken = []byte("next-persistence-token")
				}
				deps.mockHistoryV2Mgr.On("ReadRawHistoryBranch", mock.Anything, &persistence.ReadHistoryBranchRequest{
					BranchToken:   token.BranchToken,
					MinEventID:    constants.FirstEventID,
					MaxEventID:    token.MaxEventID,
					PageSize:      10,
					NextPageToken: token.PersistenceToken,
					ShardID:       common.IntPtr(token.ShardID),
					DomainName:    exportTestDomain,
				}).Return(&persistence.ReadRawHistoryBranchResponse{
					HistoryEventBlobs: blobs,
					NextPageToken:     persistenceNextPageToken,
				}, nil).Once()
			}

			requestWorkflowID := execution.WorkflowID
			if tc.requestWorkflowID != "" {
				requestWorkflowID = tc.requestWorkflowID
			}
			resp, err := wh.ExportWorkflowExecution(context.Background(), &types.ExportWorkflowExecutionRequest{
				Domain:        exportTestDomain,
				Execution:     &types.WorkflowExecution{WorkflowID: requestWorkflowID, RunID: tc.requestRunID},
				PageSize:      10,
				NextPageToken: nextPageToken,
			})
			if tc.wantErr != "" {
				var badRequestErr *types.BadRequestError
				require.ErrorAs(t, err, &badRequestErr)
				assert.Equal(t, tc.wantErr, badRequestErr.Message)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, execution, resp.Execution)
			var ids []int64
			for _, blob := range resp.HistoryBatches {
				ids = append(ids, exportTestBatchIDs(t, blob)...)
			}
			assert.Equal(t, tc.wantIDs, ids)
			if tc.wantNextPageToken {
				assert.NotEmpty(t, resp.NextPageToken)
			} else {
				assert.Empty(t, resp.NextPageToken)
			}
		})
	}
}

func TestCheckExportLastEvent(t *testing.T) {
	tests := map[string]struct {
		event   *types.HistoryEvent
		wantErr string
	}{
		"DecisionTaskStarted":  {event: &types.HistoryEvent{ID: 3, EventType: types.EventTypeDecisionTaskStarted.Ptr()}},
		"DecisionTaskTimedOut": {event: &types.HistoryEvent{ID: 4, EventType: types.EventTypeDecisionTaskTimedOut.Ptr()}},
		"DecisionTaskFailed":   {event: &types.HistoryEvent{ID: 5, EventType: types.EventTypeDecisionTaskFailed.Ptr()}},
		"WorkflowExecutionCompleted": {
			event: &types.HistoryEvent{ID: 8, EventType: types.EventTypeWorkflowExecutionCompleted.Ptr()},
		},
		"WorkflowExecutionFailed": {
			event: &types.HistoryEvent{ID: 8, EventType: types.EventTypeWorkflowExecutionFailed.Ptr()},
		},
		"WorkflowExecutionTimedOut": {
			event: &types.HistoryEvent{ID: 8, EventType: types.EventTypeWorkflowExecutionTimedOut.Ptr()},
		},
		"WorkflowExecutionCanceled": {
			event: &types.HistoryEvent{ID: 8, EventType: types.EventTypeWorkflowExecutionCanceled.Ptr()},
		},
		"WorkflowExecutionTerminated": {
			event: &types.HistoryEvent{ID: 8, EventType: types.EventTypeWorkflowExecutionTerminated.Ptr()},
		},
		"WorkflowExecutionContinuedAsNew": {
			event: &types.HistoryEvent{ID: 8, EventType: types.EventTypeWorkflowExecutionContinuedAsNew.Ptr()},
		},
		"DecisionTaskCompleted": {
			event:   &types.HistoryEvent{ID: 6, EventType: types.EventTypeDecisionTaskCompleted.Ptr()},
			wantErr: "LastEventID cannot be a DecisionTaskCompleted event: use the DecisionTaskStarted event ID 5",
		},
		"other event": {
			event:   &types.HistoryEvent{ID: 7, EventType: types.EventTypeTimerStarted.Ptr()},
			wantErr: "LastEventID 7 must be a DecisionTaskStarted, DecisionTaskTimedOut, DecisionTaskFailed or workflow close event, got: TimerStarted",
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := checkExportLastEvent(tc.event)
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			var badRequestErr *types.BadRequestError
			require.ErrorAs(t, err, &badRequestErr)
			assert.Equal(t, tc.wantErr, badRequestErr.Message)
		})
	}
}

func TestFindExportLastEventInPage(t *testing.T) {
	events := []*types.HistoryEvent{
		{ID: 5, EventType: types.EventTypeDecisionTaskScheduled.Ptr()},
		{ID: 6, EventType: types.EventTypeDecisionTaskStarted.Ptr()},
	}

	tests := map[string]struct {
		emptyPage         bool
		exportLastEventID int64
		wantFound         bool
		wantErr           string
	}{
		"the last batch of the page ends at event 6, before last event 7: not found": {
			exportLastEventID: 7,
		},
		"last event 6 is a DecisionTaskStarted event that ends the last batch of the page: found": {
			exportLastEventID: 6,
			wantFound:         true,
		},
		"last event 5 is in the middle of the last batch of the page: refused": {
			exportLastEventID: 5,
			wantErr:           "LastEventID 5 must be the last event of a history batch, its batch ends at event 6",
		},
		"empty page: not found": {
			emptyPage:         true,
			exportLastEventID: 6,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			var blobs []*persistence.DataBlob
			if !tc.emptyPage {
				blobs = []*persistence.DataBlob{serializeExportTestBatch(t, events)}
			}
			found, err := findExportLastEventInPage(blobs, tc.exportLastEventID)
			if tc.wantErr != "" {
				var badRequestErr *types.BadRequestError
				require.ErrorAs(t, err, &badRequestErr)
				assert.Equal(t, tc.wantErr, badRequestErr.Message)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantFound, found)
		})
	}
}

func serializeExportTestBatch(t *testing.T, events []*types.HistoryEvent) *persistence.DataBlob {
	blob, err := persistence.NewPayloadSerializer().SerializeBatchEvents(events, constants.EncodingTypeThriftRW)
	require.NoError(t, err)
	return blob
}

func exportTestBatchIDs(t *testing.T, blob *types.DataBlob) []int64 {
	events, err := persistence.NewPayloadSerializer().DeserializeBatchEvents(persistence.NewDataBlobFromInternal(blob))
	require.NoError(t, err)
	ids := make([]int64, 0, len(events))
	for _, event := range events {
		ids = append(ids, event.ID)
	}
	return ids
}
