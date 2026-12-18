package engineimpl

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common/cluster"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/constants"
	"github.com/uber/cadence/service/history/engine/testdata"
)

func TestCompleteImportWorkflowExecution(t *testing.T) {
	tests := map[string]struct {
		state         int
		nextEventID   int64
		parent        bool
		notImported   bool
		historyLimit  int
		setupMocks    func(*testing.T, *testdata.EngineForTest)
		wantErr       error
		wantErrType   error
		wantNoPersist bool
	}{
		"success: complete import ends the import": {
			state:       persistence.WorkflowStatePreparing,
			nextEventID: testImportLastEventID + 1,
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				eft.ShardCtx.Resource.ExecutionMgr.On("UpdateWorkflowExecution", mock.Anything, mock.MatchedBy(func(req *persistence.UpdateWorkflowExecutionRequest) bool {
					info := req.UpdateWorkflowMutation.ExecutionInfo
					return req.Mode == persistence.UpdateWorkflowModeUpdateCurrent &&
						info.State == persistence.WorkflowStateRunning &&
						!info.ImportInProgress
				})).Return(&persistence.UpdateWorkflowExecutionResponse{MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{}}, nil).Once()
			},
		},
		"error: run with a parent aborts the import": {
			state:       persistence.WorkflowStatePreparing,
			nextEventID: testImportLastEventID + 1,
			parent:      true,
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				eft.ShardCtx.Resource.HistoryMgr.On("AppendHistoryNodes", mock.Anything, mock.Anything).
					Return(&persistence.AppendHistoryNodesResponse{}, nil).Once()
				eft.ShardCtx.Resource.ExecutionMgr.On("UpdateWorkflowExecution", mock.Anything, mock.MatchedBy(func(req *persistence.UpdateWorkflowExecutionRequest) bool {
					info := req.UpdateWorkflowMutation.ExecutionInfo
					return req.Mode == persistence.UpdateWorkflowModeUpdateCurrent &&
						info.State == persistence.WorkflowStateCompleted &&
						info.CloseStatus == persistence.WorkflowCloseStatusTerminated &&
						!info.ImportInProgress
				})).Return(&persistence.UpdateWorkflowExecutionResponse{MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{}}, nil).Once()
			},
			wantErrType: &types.BadRequestError{},
		},
		"error: history over the count limit aborts the import": {
			state:        persistence.WorkflowStatePreparing,
			nextEventID:  testImportLastEventID + 1,
			historyLimit: 1,
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				eft.ShardCtx.Resource.HistoryMgr.On("AppendHistoryNodes", mock.Anything, mock.Anything).
					Return(&persistence.AppendHistoryNodesResponse{}, nil).Once()
				eft.ShardCtx.Resource.ExecutionMgr.On("UpdateWorkflowExecution", mock.Anything, mock.MatchedBy(func(req *persistence.UpdateWorkflowExecutionRequest) bool {
					info := req.UpdateWorkflowMutation.ExecutionInfo
					return info.CloseStatus == persistence.WorkflowCloseStatusTerminated && !info.ImportInProgress
				})).Return(&persistence.UpdateWorkflowExecutionResponse{MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{}}, nil).Once()
			},
			wantErrType: &types.BadRequestError{},
		},
		"error: import that is not complete": {
			state:         persistence.WorkflowStatePreparing,
			nextEventID:   testImportLastEventID,
			wantErr:       errImportNotComplete,
			wantNoPersist: true,
		},
		"success: request after the import is complete": {
			state:         persistence.WorkflowStateRunning,
			nextEventID:   testImportLastEventID + 2,
			wantNoPersist: true,
		},
		"error: request for a zombie": {
			state:         persistence.WorkflowStateZombie,
			nextEventID:   testImportLastEventID + 1,
			wantErr:       errImportAborted,
			wantNoPersist: true,
		},
		"error: token for a run that is not imported": {
			state:         persistence.WorkflowStateRunning,
			nextEventID:   testImportLastEventID + 1,
			notImported:   true,
			wantErr:       errImportSourceMismatch,
			wantNoPersist: true,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			eft := testdata.NewEngineForTest(t, NewEngineWithShardContext)
			eft.Engine.Start()
			defer eft.Engine.Stop()
			eft.ShardCtx.Resource.ActiveClusterMgr.EXPECT().GetActiveClusterInfoByWorkflow(gomock.Any(), constants.TestDomainID, constants.TestWorkflowID, constants.TestRunID).
				Return(&types.ActiveClusterInfo{ActiveClusterName: cluster.TestCurrentClusterName}, nil).AnyTimes()
			eft.ShardCtx.Resource.ShardMgr.On("UpdateShard", mock.Anything, mock.Anything).Return(nil).Maybe()
			importExecution := testImportExecution(tc.state, tc.state == persistence.WorkflowStatePreparing || tc.state == persistence.WorkflowStateZombie, tc.nextEventID)
			if tc.parent {
				importExecution.State.ExecutionInfo.ParentDomainID = constants.TestDomainID
				importExecution.State.ExecutionInfo.ParentWorkflowID = "parent-workflow-id"
				importExecution.State.ExecutionInfo.ParentRunID = "parent-run-id"
			}
			if tc.notImported {
				importExecution.State.ExecutionInfo.ImportSourceExecution = nil
			}
			eft.ShardCtx.Resource.ExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).
				Return(importExecution, nil).Once()
			eft.ShardCtx.Resource.HistoryMgr.On("ReadHistoryBranch", mock.Anything, mock.Anything).
				Return(testImportStartEventBranch(testImportStartAttributes()), nil).Maybe()
			if tc.setupMocks != nil {
				tc.setupMocks(t, eft)
			}

			engine := eft.Engine.(*historyEngineImpl)
			if tc.historyLimit > 0 {
				engine.config.HistoryCountLimitError = dynamicproperties.GetIntPropertyFilteredByDomain(tc.historyLimit)
			}
			resp, err := engine.CompleteImportWorkflowExecution(context.Background(), &types.HistoryCompleteImportWorkflowExecutionRequest{
				DomainUUID: constants.TestDomainID,
				Request: &types.CompleteImportWorkflowExecutionRequest{
					Domain:     constants.TestDomainName,
					WorkflowID: constants.TestWorkflowID,
					PageToken:  testImportPageToken(t, tc.nextEventID),
				},
			})
			switch {
			case tc.wantErr != nil:
				assert.Equal(t, tc.wantErr, err)
			case tc.wantErrType != nil:
				assert.IsType(t, tc.wantErrType, err)
			default:
				require.NoError(t, err)
				assert.Equal(t, constants.TestRunID, resp.GetExecution().GetRunID())
			}
			if tc.wantNoPersist {
				eft.ShardCtx.Resource.ExecutionMgr.AssertNotCalled(t, "UpdateWorkflowExecution", mock.Anything, mock.Anything)
			} else {
				eft.ShardCtx.Resource.ExecutionMgr.AssertNumberOfCalls(t, "UpdateWorkflowExecution", 1)
			}
		})
	}
}
