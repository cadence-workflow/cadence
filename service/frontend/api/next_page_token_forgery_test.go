package api

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/yarpc/yarpctest"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/mocks"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
)

const (
	forgeryDomain        = "caller-domain"
	forgeryDomainID      = "caller-domain-id"
	forgeryWorkflow      = "caller-wf"
	forgeryRunID         = "6f1c9a52-3b1e-4f55-9d0a-7a8d2c1e4b10"
	forgeryForeignTreeID = "0b5e2c0e-7f0a-4a39-8a55-2f1f3c9d7e42"
)

// forgeryTestTokens returns the branch token of the workflow that the caller asks for, and the
// branch token of a workflow that the caller has no access to.
func forgeryTestTokens(t *testing.T) (ownBranchToken, foreignBranchToken []byte) {
	ownBranchToken, err := persistence.NewHistoryBranchToken(forgeryRunID)
	require.NoError(t, err)
	foreignBranchToken, err = persistence.NewHistoryBranchToken(forgeryForeignTreeID)
	require.NoError(t, err)
	return ownBranchToken, foreignBranchToken
}

// expectForgeryMutableState lets the handler look up the workflow that the caller asks for. The
// history service knows this workflow, and its only branch is ownBranchToken.
func expectForgeryMutableState(deps *mockDeps, ownBranchToken []byte) {
	execution := &types.WorkflowExecution{WorkflowID: forgeryWorkflow, RunID: forgeryRunID}
	versionHistories := &types.VersionHistories{
		Histories: []*types.VersionHistory{{
			BranchToken: ownBranchToken,
			Items:       []*types.VersionHistoryItem{{EventID: 3, Version: 1}},
		}},
	}
	closed := int32(persistence.WorkflowCloseStatusCompleted)
	deps.mockHistoryClient.EXPECT().GetMutableState(gomock.Any(), gomock.Any()).Return(&types.GetMutableStateResponse{
		Execution:          execution,
		NextEventID:        4,
		LastFirstEventID:   3,
		CurrentBranchToken: ownBranchToken,
		WorkflowCloseState: &closed,
		VersionHistories:   versionHistories,
	}, nil).AnyTimes()
	deps.mockHistoryClient.EXPECT().PollMutableState(gomock.Any(), gomock.Any()).Return(&types.PollMutableStateResponse{
		Execution:          execution,
		NextEventID:        4,
		LastFirstEventID:   3,
		CurrentBranchToken: ownBranchToken,
		WorkflowCloseState: &closed,
		VersionHistories:   versionHistories,
	}, nil).AnyTimes()
}

// assertBranchNotRead fails when the handler read the history of the given branch.
func assertBranchNotRead(t *testing.T, historyMgr *mocks.HistoryV2Manager, branchToken []byte) {
	t.Helper()
	for _, call := range historyMgr.Calls {
		for _, arg := range call.Arguments {
			if req, ok := arg.(*persistence.ReadHistoryBranchRequest); ok && bytes.Equal(req.BranchToken, branchToken) {
				t.Errorf("%s read the history of a branch that does not belong to the requested workflow", call.Method)
			}
		}
	}
}

// A caller with read access to a domain must not read the history of a workflow outside it. The
// NextPageToken comes from the client, so the caller can put the branch token of any workflow in
// it. The handler must reject a token whose branch is not a branch of the requested workflow, and
// must not read that branch.
func TestExportWorkflowExecution_ForgedBranchToken(t *testing.T) {
	tests := map[string]struct {
		requestRunID     string
		persistenceToken []byte
	}{
		"request without run ID": {},
		"request with the run ID of the token": {
			requestRunID: forgeryRunID,
		},
		"token with a persistence token": {
			persistenceToken: []byte("forged-persistence-token"),
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ownBranchToken, foreignBranchToken := forgeryTestTokens(t)
			wh, deps := setupMocksForWorkflowHandler(t)
			deps.mockDomainCache.EXPECT().GetDomainID(forgeryDomain).Return(forgeryDomainID, nil).AnyTimes()
			expectForgeryMutableState(deps, ownBranchToken)

			foreignBlob := serializeExportTestBatch(t, []*types.HistoryEvent{
				{ID: 1, EventType: types.EventTypeWorkflowExecutionStarted.Ptr()},
				{ID: 2, EventType: types.EventTypeDecisionTaskStarted.Ptr()},
			})
			deps.mockHistoryV2Mgr.On("ReadRawHistoryBranch", mock.Anything, mock.Anything).Return(
				&persistence.ReadRawHistoryBranchResponse{HistoryEventBlobs: []*persistence.DataBlob{foreignBlob}}, nil,
			).Maybe()

			nextPageToken, err := json.Marshal(exportContinuationToken{
				BranchToken:      foreignBranchToken,
				MaxEventID:       3,
				ShardID:          common.WorkflowIDToHistoryShard(forgeryWorkflow, wh.config.NumHistoryShards),
				Execution:        &types.WorkflowExecution{WorkflowID: forgeryWorkflow, RunID: forgeryRunID},
				DomainID:         forgeryDomainID,
				DomainName:       forgeryDomain,
				ClusterName:      wh.GetClusterMetadata().GetCurrentClusterName(),
				PersistenceToken: tc.persistenceToken,
			})
			require.NoError(t, err)

			resp, err := wh.ExportWorkflowExecution(context.Background(), &types.ExportWorkflowExecutionRequest{
				Domain:        forgeryDomain,
				Execution:     &types.WorkflowExecution{WorkflowID: forgeryWorkflow, RunID: tc.requestRunID},
				PageSize:      10,
				NextPageToken: nextPageToken,
			})

			assert.Error(t, err)
			assert.Nil(t, resp)
			assertBranchNotRead(t, deps.mockHistoryV2Mgr, foreignBranchToken)
		})
	}
}

// See TestExportWorkflowExecution_ForgedBranchToken. GetWorkflowExecutionHistory has the same rule.
func TestGetWorkflowExecutionHistory_ForgedBranchToken(t *testing.T) {
	tests := map[string]struct {
		rawHistory bool
	}{
		"history events":    {rawHistory: false},
		"raw history blobs": {rawHistory: true},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ownBranchToken, foreignBranchToken := forgeryTestTokens(t)
			wh, deps := setupMocksForWorkflowHandler(t)
			deps.mockDomainCache.EXPECT().GetDomainID(forgeryDomain).Return(forgeryDomainID, nil).AnyTimes()
			deps.mockVersionChecker.EXPECT().SupportsRawHistoryQuery(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
			require.NoError(t, deps.dynamicClient.UpdateValue(dynamicproperties.SendRawWorkflowHistory, tc.rawHistory))
			expectForgeryMutableState(deps, ownBranchToken)

			deps.mockHistoryV2Mgr.On("ReadRawHistoryBranch", mock.Anything, mock.Anything).Return(
				&persistence.ReadRawHistoryBranchResponse{HistoryEventBlobs: []*persistence.DataBlob{
					{Encoding: constants.EncodingTypeThriftRW, Data: []byte("foreign-raw-history")},
				}}, nil,
			).Maybe()
			deps.mockHistoryV2Mgr.On("ReadHistoryBranch", mock.Anything, mock.Anything).Return(
				&persistence.ReadHistoryBranchResponse{HistoryEvents: []*types.HistoryEvent{
					{ID: 1, EventType: types.EventTypeWorkflowExecutionStarted.Ptr()},
					{ID: 2, EventType: types.EventTypeDecisionTaskScheduled.Ptr()},
					{ID: 3, EventType: types.EventTypeDecisionTaskStarted.Ptr()},
				}, Size: 100}, nil,
			).Maybe()

			nextPageToken, err := serializeHistoryToken(&getHistoryContinuationToken{
				RunID:        forgeryRunID,
				FirstEventID: 1,
				NextEventID:  4,
				BranchToken:  foreignBranchToken,
			})
			require.NoError(t, err)

			ctx := yarpctest.ContextWithCall(context.Background(), &yarpctest.Call{Headers: map[string]string{}})
			resp, err := wh.GetWorkflowExecutionHistory(ctx, &types.GetWorkflowExecutionHistoryRequest{
				Domain:          forgeryDomain,
				Execution:       &types.WorkflowExecution{WorkflowID: forgeryWorkflow},
				MaximumPageSize: 10,
				NextPageToken:   nextPageToken,
				SkipArchival:    true,
			})

			assert.Error(t, err)
			assert.Nil(t, resp)
			assertBranchNotRead(t, deps.mockHistoryV2Mgr, foreignBranchToken)
		})
	}
}
