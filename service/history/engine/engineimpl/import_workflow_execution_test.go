package engineimpl

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/cluster"
	commonconstants "github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/constants"
	"github.com/uber/cadence/service/history/engine/testdata"
)

const (
	testImportSourceTaskList = "source-task-list"
	testImportLastEventID    = int64(3)
	testImportOtherRequestID = "5ab1f5a8-9fdc-4b48-aa52-6c8c3a3c7e0b"
)

var testImportSource = &types.WorkflowExecution{WorkflowID: "source-workflow-id", RunID: "source-run-id"}

func TestImportWorkflowExecution_FirstPage(t *testing.T) {
	tests := map[string]struct {
		parameters    *types.ImportWorkflowStartParameters
		batches       [][]*types.HistoryEvent
		workflowID    string
		activeCluster string
		setupMocks    func(*testing.T, *testdata.EngineForTest)
		wantNextID    int64
		wantWrite     string
		// wantUpdates and wantAppends are checked when they are set
		wantUpdates int
		wantAppends int
		wantErr     error
		wantErrType error
	}{
		"success: retry of the first page finds its own run": {
			parameters: testImportStartParameters(),
			batches:    [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				testImportCurrentRun(eft, testImportExecution(persistence.WorkflowStatePreparing, true, 3), func(a *types.WorkflowExecutionStartedEventAttributes) {
					a.OriginalExecutionRunID = constants.TestRunID
				})
			},
			wantNextID: 3,
		},
		"success: new attempt of the same source run continues the import": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := testImportStartParameters()
				p.RequestID = testImportOtherRequestID
				return p
			}(),
			batches: [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				testImportCurrentRun(eft, testImportExecution(persistence.WorkflowStatePreparing, true, 3), nil)
			},
			wantNextID: 3,
		},
		"error: import in progress of a history with another last event": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := testImportStartParameters()
				p.ImportLastEventID = 5
				return p
			}(),
			batches: [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				testImportCurrentRun(eft, testImportExecution(persistence.WorkflowStatePreparing, true, 3), nil)
			},
			wantErr: errImportOtherLastEventInProgress,
		},
		"success: force restart aborts the import in progress": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := testImportStartParameters()
				p.ForceRestart = true
				return p
			}(),
			batches: [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				testImportCurrentRun(eft, testImportExecution(persistence.WorkflowStatePreparing, true, 3), nil)
				eft.ShardCtx.Resource.HistoryMgr.On("AppendHistoryNodes", mock.Anything, mock.Anything).
					Return(&persistence.AppendHistoryNodesResponse{}, nil).Twice()
				eft.ShardCtx.Resource.ExecutionMgr.On("UpdateWorkflowExecution", mock.Anything, mock.MatchedBy(func(req *persistence.UpdateWorkflowExecutionRequest) bool {
					current := req.UpdateWorkflowMutation.ExecutionInfo
					newRun := req.NewWorkflowSnapshot.ExecutionInfo
					return req.Mode == persistence.UpdateWorkflowModeUpdateCurrent &&
						current.CloseStatus == persistence.WorkflowCloseStatusTerminated &&
						!current.ImportInProgress &&
						newRun.State == persistence.WorkflowStatePreparing &&
						newRun.ImportInProgress
				})).Return(&persistence.UpdateWorkflowExecutionResponse{MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{}}, nil).Once()
			},
			wantNextID: 3,
			wantWrite:  "UpdateWorkflowExecution",
		},
		"success: allow duplicate policy replaces the completed current run": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := testImportStartParameters()
				p.WorkflowIDReusePolicy = types.WorkflowIDReusePolicyAllowDuplicate.Ptr()
				return p
			}(),
			batches: [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				current := testImportExecution(persistence.WorkflowStateCompleted, false, 3)
				current.State.ExecutionInfo.CloseStatus = persistence.WorkflowCloseStatusCompleted
				testImportCurrentRun(eft, current, nil)
				testImportCreateRun(eft, persistence.CreateWorkflowModeWorkflowIDReuse)
			},
			wantNextID: 3,
			wantWrite:  "CreateWorkflowExecution",
		},
		"success: allow duplicate policy replaces the corrupted current run": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := testImportStartParameters()
				p.WorkflowIDReusePolicy = types.WorkflowIDReusePolicyAllowDuplicate.Ptr()
				return p
			}(),
			batches: [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				testImportCurrentRun(eft, testImportExecution(persistence.WorkflowStateCorrupted, false, 3), nil)
				testImportCreateRun(eft, persistence.CreateWorkflowModeContinueAsNew)
			},
			wantNextID: 3,
			wantWrite:  "CreateWorkflowExecution",
		},
		"error: reject duplicate policy rejects the completed current run": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := testImportStartParameters()
				p.WorkflowIDReusePolicy = types.WorkflowIDReusePolicyRejectDuplicate.Ptr()
				return p
			}(),
			batches: [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				current := testImportExecution(persistence.WorkflowStateCompleted, false, 3)
				current.State.ExecutionInfo.CloseStatus = persistence.WorkflowCloseStatusCompleted
				testImportCurrentRun(eft, current, nil)
			},
			wantErrType: &types.WorkflowExecutionAlreadyStartedError{},
		},
		"error: workflow ID that is too long": {
			parameters:  testImportStartParameters(),
			batches:     [][]*types.HistoryEvent{testImportFirstBatch()},
			workflowID:  strings.Repeat("a", 1001),
			wantErrType: &types.BadRequestError{},
		},
		"error: domain that is not active in this cluster": {
			parameters:    testImportStartParameters(),
			batches:       [][]*types.HistoryEvent{testImportFirstBatch()},
			activeCluster: cluster.TestAlternativeClusterName,
			wantErrType:   &types.DomainNotActiveError{},
		},
		"success: no current run creates the run": {
			parameters: testImportStartParameters(),
			batches:    [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				eft.ShardCtx.Resource.ExecutionMgr.On("GetCurrentExecution", mock.Anything, mock.Anything).
					Return(nil, &types.EntityNotExistsError{}).Once()
				eft.ShardCtx.Resource.HistoryMgr.On("AppendHistoryNodes", mock.Anything, mock.Anything).
					Return(&persistence.AppendHistoryNodesResponse{}, nil).Once()
				eft.ShardCtx.Resource.ExecutionMgr.On("CreateWorkflowExecution", mock.Anything, mock.MatchedBy(func(req *persistence.CreateWorkflowExecutionRequest) bool {
					info := req.NewWorkflowSnapshot.ExecutionInfo
					return req.Mode == persistence.CreateWorkflowModeBrandNew &&
						info.State == persistence.WorkflowStatePreparing &&
						info.ImportInProgress &&
						info.CreateRequestID == testImportRequestID &&
						info.TaskList == testImportSourceTaskList &&
						len(req.NewWorkflowSnapshot.TasksByCategory[persistence.HistoryTaskCategoryTimer]) == 0
				})).Return(&persistence.CreateWorkflowExecutionResponse{MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{}}, nil).Once()
			},
			wantNextID: 3,
			wantWrite:  "CreateWorkflowExecution",
		},
		"success: first page with two batches creates the run and applies the second batch": {
			parameters: testImportStartParameters(),
			batches:    [][]*types.HistoryEvent{testImportFirstBatch(), {testImportDecisionStartedEvent()}},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				eft.ShardCtx.Resource.ExecutionMgr.On("GetCurrentExecution", mock.Anything, mock.Anything).
					Return(nil, &types.EntityNotExistsError{}).Once()
				eft.ShardCtx.Resource.HistoryMgr.On("AppendHistoryNodes", mock.Anything, mock.Anything).
					Return(&persistence.AppendHistoryNodesResponse{}, nil).Twice()
				eft.ShardCtx.Resource.ExecutionMgr.On("CreateWorkflowExecution", mock.Anything, mock.MatchedBy(func(req *persistence.CreateWorkflowExecutionRequest) bool {
					info := req.NewWorkflowSnapshot.ExecutionInfo
					return req.Mode == persistence.CreateWorkflowModeBrandNew &&
						info.State == persistence.WorkflowStatePreparing &&
						info.ImportInProgress &&
						info.NextEventID == 3
				})).Return(&persistence.CreateWorkflowExecutionResponse{MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{}}, nil).Once()
				eft.ShardCtx.Resource.ExecutionMgr.On("UpdateWorkflowExecution", mock.Anything, mock.MatchedBy(func(req *persistence.UpdateWorkflowExecutionRequest) bool {
					info := req.UpdateWorkflowMutation.ExecutionInfo
					return info.State == persistence.WorkflowStatePreparing &&
						info.ImportInProgress &&
						info.NextEventID == 4
				})).Return(&persistence.UpdateWorkflowExecutionResponse{MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{}}, nil).Once()
			},
			wantNextID:  4,
			wantWrite:   "CreateWorkflowExecution",
			wantUpdates: 1,
			wantAppends: 2,
		},
		"success: default allow duplicate failed only policy replaces the failed current run": {
			parameters: testImportStartParameters(),
			batches:    [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				current := testImportExecution(persistence.WorkflowStateCompleted, false, 3)
				current.State.ExecutionInfo.CloseStatus = persistence.WorkflowCloseStatusFailed
				testImportCurrentRun(eft, current, nil)
				testImportCreateRun(eft, persistence.CreateWorkflowModeWorkflowIDReuse)
			},
			wantNextID: 3,
			wantWrite:  "CreateWorkflowExecution",
		},
		"error: default allow duplicate failed only policy rejects the completed current run": {
			parameters: testImportStartParameters(),
			batches:    [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				current := testImportExecution(persistence.WorkflowStateCompleted, false, 3)
				current.State.ExecutionInfo.CloseStatus = persistence.WorkflowCloseStatusCompleted
				testImportCurrentRun(eft, current, nil)
			},
			wantErrType: &types.WorkflowExecutionAlreadyStartedError{},
		},
		"error: default allow duplicate failed only policy rejects the running current run": {
			parameters: testImportStartParameters(),
			batches:    [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				eft.ShardCtx.Resource.ExecutionMgr.On("GetCurrentExecution", mock.Anything, mock.Anything).
					Return(&persistence.GetCurrentExecutionResponse{RunID: constants.TestRunID}, nil).Once()
				eft.ShardCtx.Resource.ExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).
					Return(testImportExecution(persistence.WorkflowStateRunning, false, 3), nil).Once()
				eft.ShardCtx.Resource.HistoryMgr.On("ReadHistoryBranch", mock.Anything, mock.Anything).
					Return(testImportStartEventBranch(&types.WorkflowExecutionStartedEventAttributes{}), nil).Once()
			},
			wantErrType: &types.WorkflowExecutionAlreadyStartedError{},
		},
		"error: force restart with the default allow duplicate failed only policy does not replace the running current run": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := testImportStartParameters()
				p.ForceRestart = true
				return p
			}(),
			batches: [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				testImportCurrentRun(eft, testImportExecution(persistence.WorkflowStateRunning, false, 3), nil)
			},
			wantErrType: &types.WorkflowExecutionAlreadyStartedError{},
		},
		"success: terminate if running policy terminates the running current run": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := testImportStartParameters()
				p.WorkflowIDReusePolicy = types.WorkflowIDReusePolicyTerminateIfRunning.Ptr()
				return p
			}(),
			batches: [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				eft.ShardCtx.Resource.ExecutionMgr.On("GetCurrentExecution", mock.Anything, mock.Anything).
					Return(&persistence.GetCurrentExecutionResponse{RunID: constants.TestRunID}, nil).Once()
				eft.ShardCtx.Resource.ExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).
					Return(testImportExecution(persistence.WorkflowStateRunning, false, 3), nil).Once()
				eft.ShardCtx.Resource.HistoryMgr.On("ReadHistoryBranch", mock.Anything, mock.Anything).
					Return(testImportStartEventBranch(&types.WorkflowExecutionStartedEventAttributes{}), nil).Maybe()
				eft.ShardCtx.Resource.HistoryMgr.On("AppendHistoryNodes", mock.Anything, mock.Anything).
					Return(&persistence.AppendHistoryNodesResponse{}, nil).Twice()
				eft.ShardCtx.Resource.ExecutionMgr.On("UpdateWorkflowExecution", mock.Anything, mock.MatchedBy(func(req *persistence.UpdateWorkflowExecutionRequest) bool {
					current := req.UpdateWorkflowMutation.ExecutionInfo
					newRun := req.NewWorkflowSnapshot.ExecutionInfo
					return req.Mode == persistence.UpdateWorkflowModeUpdateCurrent &&
						current.CloseStatus == persistence.WorkflowCloseStatusTerminated &&
						newRun.State == persistence.WorkflowStatePreparing &&
						newRun.ImportInProgress
				})).Return(&persistence.UpdateWorkflowExecutionResponse{MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{}}, nil).Once()
			},
			wantNextID: 3,
			wantWrite:  "UpdateWorkflowExecution",
		},
		"error: import in progress of another source run": {
			parameters: testImportStartParameters(),
			batches:    [][]*types.HistoryEvent{testImportFirstBatch()},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				eft.ShardCtx.Resource.ExecutionMgr.On("GetCurrentExecution", mock.Anything, mock.Anything).
					Return(&persistence.GetCurrentExecutionResponse{RunID: constants.TestRunID}, nil).Once()
				eft.ShardCtx.Resource.ExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).
					Return(testImportExecution(persistence.WorkflowStatePreparing, true, 3), nil).Once()
				attributes := testImportStartAttributes()
				attributes.ImportSourceExecution = &types.WorkflowExecution{WorkflowID: "other", RunID: "other"}
				attributes.RequestID = "other-request-id"
				eft.ShardCtx.Resource.HistoryMgr.On("ReadHistoryBranch", mock.Anything, mock.Anything).
					Return(testImportStartEventBranch(attributes), nil).Once()
			},
			wantErr: errImportOtherSourceInProgress,
		},
		"error: request ID that is not a UUID": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := testImportStartParameters()
				p.RequestID = "request-id"
				return p
			}(),
			batches:     [][]*types.HistoryEvent{testImportFirstBatch()},
			wantErrType: &types.BadRequestError{},
		},
		"error: history that does not start with the started event": {
			parameters:  testImportStartParameters(),
			batches:     [][]*types.HistoryEvent{{importEvent(1, types.EventTypeDecisionTaskScheduled)}},
			wantErrType: &types.BadRequestError{},
		},
		"error: no history batches": {
			parameters:  testImportStartParameters(),
			wantErrType: &types.BadRequestError{},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			eft := testdata.NewEngineForTest(t, NewEngineWithShardContext)
			eft.Engine.Start()
			defer eft.Engine.Stop()
			activeCluster := cluster.TestCurrentClusterName
			if tc.activeCluster != "" {
				activeCluster = tc.activeCluster
			}
			eft.ShardCtx.Resource.ActiveClusterMgr.EXPECT().GetActiveClusterInfoByClusterAttribute(gomock.Any(), constants.TestDomainID, nil).
				Return(&types.ActiveClusterInfo{ActiveClusterName: activeCluster}, nil).AnyTimes()
			eft.ShardCtx.Resource.ActiveClusterMgr.EXPECT().GetActiveClusterInfoByWorkflow(gomock.Any(), constants.TestDomainID, constants.TestWorkflowID, gomock.Any()).
				Return(&types.ActiveClusterInfo{ActiveClusterName: cluster.TestCurrentClusterName}, nil).AnyTimes()
			eft.ShardCtx.Resource.ShardMgr.On("UpdateShard", mock.Anything, mock.Anything).Return(nil).Maybe()
			if tc.setupMocks != nil {
				tc.setupMocks(t, eft)
			}
			if tc.wantWrite != "" {
				// the first page loads the new run again to apply the other batches of the page
				eft.ShardCtx.Resource.ExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).
					Return(testImportExecution(persistence.WorkflowStatePreparing, true, 3), nil).Once()
				eft.ShardCtx.Resource.HistoryMgr.On("ReadHistoryBranch", mock.Anything, mock.Anything).
					Return(testImportStartEventBranch(testImportStartAttributes()), nil).Maybe()
			}

			blobs := make([]*types.DataBlob, 0, len(tc.batches))
			for _, batch := range tc.batches {
				blobs = append(blobs, serializeImportBatch(t, batch))
			}
			workflowID := constants.TestWorkflowID
			if tc.workflowID != "" {
				workflowID = tc.workflowID
			}
			engine := eft.Engine.(*historyEngineImpl)
			resp, err := engine.ImportWorkflowExecution(context.Background(), &types.HistoryImportWorkflowExecutionRequest{
				DomainUUID: constants.TestDomainID,
				Request: &types.ImportWorkflowExecutionRequest{
					Domain:          constants.TestDomainName,
					WorkflowID:      workflowID,
					HistoryBatches:  blobs,
					StartParameters: tc.parameters,
				},
			})
			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, err)
				return
			}
			if tc.wantErrType != nil {
				assert.IsType(t, tc.wantErrType, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantNextID, resp.GetNextEventID())
			token, err := deserializeImportPageToken(resp.GetPageToken(), constants.TestDomainID, constants.TestWorkflowID)
			require.NoError(t, err)
			assert.Equal(t, resp.GetExecution().GetRunID(), token.RunID)
			assert.Equal(t, tc.wantNextID, token.NextExpectedEventID)
			assert.Equal(t, testImportSourceTaskList, token.SourceTaskList)
			if tc.wantUpdates > 0 {
				eft.ShardCtx.Resource.ExecutionMgr.AssertNumberOfCalls(t, "UpdateWorkflowExecution", tc.wantUpdates)
			}
			if tc.wantAppends > 0 {
				eft.ShardCtx.Resource.HistoryMgr.AssertNumberOfCalls(t, "AppendHistoryNodes", tc.wantAppends)
			}
			if tc.wantWrite != "" {
				eft.ShardCtx.Resource.ExecutionMgr.AssertNumberOfCalls(t, tc.wantWrite, 1)
			} else {
				eft.ShardCtx.Resource.ExecutionMgr.AssertNotCalled(t, "CreateWorkflowExecution", mock.Anything, mock.Anything)
				eft.ShardCtx.Resource.ExecutionMgr.AssertNotCalled(t, "UpdateWorkflowExecution", mock.Anything, mock.Anything)
			}
		})
	}
}

// testImportCurrentRun sets up the current run of the workflow ID. The modify function changes the start
// event attributes of the current run.
func testImportCurrentRun(
	eft *testdata.EngineForTest,
	current *persistence.GetWorkflowExecutionResponse,
	modify func(*types.WorkflowExecutionStartedEventAttributes),
) {
	attributes := testImportStartAttributes()
	if modify != nil {
		modify(attributes)
	}
	eft.ShardCtx.Resource.ExecutionMgr.On("GetCurrentExecution", mock.Anything, mock.Anything).
		Return(&persistence.GetCurrentExecutionResponse{RunID: constants.TestRunID}, nil).Once()
	eft.ShardCtx.Resource.ExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).
		Return(current, nil).Once()
	eft.ShardCtx.Resource.HistoryMgr.On("ReadHistoryBranch", mock.Anything, mock.Anything).
		Return(testImportStartEventBranch(attributes), nil).Maybe()
}

// testImportCreateRun expects the create of the new run in place of the closed current run.
func testImportCreateRun(eft *testdata.EngineForTest, mode persistence.CreateWorkflowMode) {
	eft.ShardCtx.Resource.HistoryMgr.On("AppendHistoryNodes", mock.Anything, mock.Anything).
		Return(&persistence.AppendHistoryNodesResponse{}, nil).Once()
	eft.ShardCtx.Resource.ExecutionMgr.On("CreateWorkflowExecution", mock.Anything, mock.MatchedBy(func(req *persistence.CreateWorkflowExecutionRequest) bool {
		info := req.NewWorkflowSnapshot.ExecutionInfo
		return req.Mode == mode &&
			req.PreviousRunID == constants.TestRunID &&
			info.State == persistence.WorkflowStatePreparing &&
			info.ImportInProgress
	})).Return(&persistence.CreateWorkflowExecutionResponse{MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{}}, nil).Once()
}

func TestImportWorkflowExecution_NextPage(t *testing.T) {
	tests := map[string]struct {
		state        int
		nextEventID  int64
		batches      [][]*types.HistoryEvent
		closeStatus  int
		notImported  bool
		importSource *types.WorkflowExecution
		// importLastEventID replaces the last event of the import when it is set
		importLastEventID int64
		setupMocks        func(*testing.T, *testdata.EngineForTest)
		wantNextID        int64
		wantUpdates       int
		wantErrType       error
	}{
		"success: page applies the next batch": {
			state:       persistence.WorkflowStatePreparing,
			nextEventID: 3,
			batches:     [][]*types.HistoryEvent{{testImportDecisionStartedEvent()}},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				eft.ShardCtx.Resource.HistoryMgr.On("AppendHistoryNodes", mock.Anything, mock.Anything).
					Return(&persistence.AppendHistoryNodesResponse{}, nil).Once()
				eft.ShardCtx.Resource.ExecutionMgr.On("UpdateWorkflowExecution", mock.Anything, mock.MatchedBy(func(req *persistence.UpdateWorkflowExecutionRequest) bool {
					info := req.UpdateWorkflowMutation.ExecutionInfo
					return req.Mode == persistence.UpdateWorkflowModeUpdateCurrent &&
						info.State == persistence.WorkflowStatePreparing &&
						info.ImportInProgress &&
						info.NextEventID == 4
				})).Return(&persistence.UpdateWorkflowExecutionResponse{MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{}}, nil).Once()
			},
			wantNextID:  4,
			wantUpdates: 1,
		},
		"success: page with two batches applies both batches": {
			state:             persistence.WorkflowStatePreparing,
			nextEventID:       3,
			importLastEventID: 6,
			batches: [][]*types.HistoryEvent{
				{testImportDecisionStartedEvent()},
				{
					{
						ID:        4,
						Timestamp: common.Int64Ptr(4),
						EventType: types.EventTypeDecisionTaskCompleted.Ptr(),
						DecisionTaskCompletedEventAttributes: &types.DecisionTaskCompletedEventAttributes{
							ScheduledEventID: 2,
							StartedEventID:   3,
						},
					},
					{
						ID:        5,
						Timestamp: common.Int64Ptr(4),
						EventType: types.EventTypeMarkerRecorded.Ptr(),
						MarkerRecordedEventAttributes: &types.MarkerRecordedEventAttributes{
							MarkerName:                   "marker",
							DecisionTaskCompletedEventID: 4,
						},
					},
				},
			},
			setupMocks: func(t *testing.T, eft *testdata.EngineForTest) {
				eft.ShardCtx.Resource.HistoryMgr.On("AppendHistoryNodes", mock.Anything, mock.Anything).
					Return(&persistence.AppendHistoryNodesResponse{}, nil).Twice()
				eft.ShardCtx.Resource.ExecutionMgr.On("UpdateWorkflowExecution", mock.Anything, mock.MatchedBy(func(req *persistence.UpdateWorkflowExecutionRequest) bool {
					info := req.UpdateWorkflowMutation.ExecutionInfo
					return info.State == persistence.WorkflowStatePreparing &&
						info.ImportInProgress &&
						info.NextEventID == 4
				})).Return(&persistence.UpdateWorkflowExecutionResponse{MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{}}, nil).Once()
				eft.ShardCtx.Resource.ExecutionMgr.On("UpdateWorkflowExecution", mock.Anything, mock.MatchedBy(func(req *persistence.UpdateWorkflowExecutionRequest) bool {
					info := req.UpdateWorkflowMutation.ExecutionInfo
					return info.State == persistence.WorkflowStatePreparing &&
						info.ImportInProgress &&
						info.NextEventID == 6
				})).Return(&persistence.UpdateWorkflowExecutionResponse{MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{}}, nil).Once()
			},
			wantNextID:  6,
			wantUpdates: 2,
		},
		"success: page that the run already has": {
			state:       persistence.WorkflowStatePreparing,
			nextEventID: 3,
			batches:     [][]*types.HistoryEvent{testImportFirstBatch()},
			wantNextID:  3,
		},
		"success: page after a gap": {
			state:       persistence.WorkflowStatePreparing,
			nextEventID: 2,
			batches:     [][]*types.HistoryEvent{{testImportDecisionStartedEvent()}},
			wantNextID:  2,
		},
		"success: page after the import is complete": {
			state:       persistence.WorkflowStateRunning,
			nextEventID: 4,
			batches:     [][]*types.HistoryEvent{{testImportDecisionStartedEvent()}},
			wantNextID:  4,
		},
		"error: page for a zombie": {
			state:       persistence.WorkflowStateZombie,
			nextEventID: 3,
			batches:     [][]*types.HistoryEvent{{testImportDecisionStartedEvent()}},
			wantErrType: errImportAborted,
		},
		"error: page with a batch that does not start at the next event": {
			state:       persistence.WorkflowStatePreparing,
			nextEventID: 3,
			batches:     [][]*types.HistoryEvent{{testImportFirstBatch()[1], testImportDecisionStartedEvent()}},
			wantErrType: errImportBatchMismatch,
		},
		"error: page with a batch after the close event": {
			state:       persistence.WorkflowStatePreparing,
			nextEventID: 3,
			closeStatus: persistence.WorkflowCloseStatusCompleted,
			batches:     [][]*types.HistoryEvent{{testImportDecisionStartedEvent()}},
			wantErrType: errImportBatchAfterClose,
		},
		"error: token for a run that is not imported": {
			state:       persistence.WorkflowStateRunning,
			nextEventID: 4,
			notImported: true,
			batches:     [][]*types.HistoryEvent{{testImportDecisionStartedEvent()}},
			wantErrType: errImportSourceMismatch,
		},
		"error: token for an import of another source run": {
			state:        persistence.WorkflowStatePreparing,
			nextEventID:  3,
			importSource: &types.WorkflowExecution{WorkflowID: "other", RunID: "other"},
			batches:      [][]*types.HistoryEvent{{testImportDecisionStartedEvent()}},
			wantErrType:  errImportSourceMismatch,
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
			importExecution.State.ExecutionInfo.CloseStatus = tc.closeStatus
			if tc.importSource != nil {
				importExecution.State.ExecutionInfo.ImportSourceExecution = tc.importSource
			}
			if tc.notImported {
				importExecution.State.ExecutionInfo.ImportSourceExecution = nil
			}
			eft.ShardCtx.Resource.ExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).
				Return(importExecution, nil).Once()
			startAttributes := testImportStartAttributes()
			if tc.importLastEventID != 0 {
				startAttributes.ImportLastEventID = common.Int64Ptr(tc.importLastEventID)
			}
			eft.ShardCtx.Resource.HistoryMgr.On("ReadHistoryBranch", mock.Anything, mock.Anything).
				Return(testImportStartEventBranch(startAttributes), nil).Maybe()
			if tc.setupMocks != nil {
				tc.setupMocks(t, eft)
			}

			blobs := make([]*types.DataBlob, 0, len(tc.batches))
			for _, batch := range tc.batches {
				blobs = append(blobs, serializeImportBatch(t, batch))
			}
			engine := eft.Engine.(*historyEngineImpl)
			resp, err := engine.ImportWorkflowExecution(context.Background(), &types.HistoryImportWorkflowExecutionRequest{
				DomainUUID: constants.TestDomainID,
				Request: &types.ImportWorkflowExecutionRequest{
					Domain:         constants.TestDomainName,
					WorkflowID:     constants.TestWorkflowID,
					HistoryBatches: blobs,
					PageToken:      testImportPageToken(t, tc.nextEventID),
				},
			})
			if tc.wantErrType != nil {
				assert.Equal(t, tc.wantErrType, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantNextID, resp.GetNextEventID())
			assert.Equal(t, constants.TestRunID, resp.GetExecution().GetRunID())
			if tc.wantUpdates > 0 {
				eft.ShardCtx.Resource.ExecutionMgr.AssertNumberOfCalls(t, "UpdateWorkflowExecution", tc.wantUpdates)
				eft.ShardCtx.Resource.HistoryMgr.AssertNumberOfCalls(t, "AppendHistoryNodes", tc.wantUpdates)
			} else {
				eft.ShardCtx.Resource.ExecutionMgr.AssertNotCalled(t, "UpdateWorkflowExecution", mock.Anything, mock.Anything)
			}
		})
	}
}

func TestImportWorkflowExecution_InvalidPageToken(t *testing.T) {
	engine := &historyEngineImpl{}
	_, err := engine.ImportWorkflowExecution(context.Background(), &types.HistoryImportWorkflowExecutionRequest{
		DomainUUID: constants.TestDomainID,
		Request: &types.ImportWorkflowExecutionRequest{
			WorkflowID: constants.TestWorkflowID,
			PageToken:  []byte("not a token"),
		},
	})
	assert.Equal(t, errImportInvalidPageToken, err)

	_, err = engine.ImportWorkflowExecution(context.Background(), &types.HistoryImportWorkflowExecutionRequest{
		DomainUUID: constants.TestDomainID,
		Request:    &types.ImportWorkflowExecutionRequest{},
	})
	assert.Equal(t, errImportWorkflowIDNotSet, err)
}

func testImportStartParameters() *types.ImportWorkflowStartParameters {
	return &types.ImportWorkflowStartParameters{
		SourceExecution:   testImportSource,
		ImportLastEventID: testImportLastEventID,
		RequestID:         testImportRequestID,
		ExportVersion:     commonconstants.ExportVersion,
	}
}

func testImportStartAttributes() *types.WorkflowExecutionStartedEventAttributes {
	return &types.WorkflowExecutionStartedEventAttributes{
		WorkflowType:                        &types.WorkflowType{Name: "workflow-type"},
		TaskList:                            &types.TaskList{Name: testImportSourceTaskList},
		ExecutionStartToCloseTimeoutSeconds: common.Int32Ptr(3600),
		TaskStartToCloseTimeoutSeconds:      common.Int32Ptr(10),
		ImportSourceExecution:               testImportSource,
		ImportLastEventID:                   common.Int64Ptr(testImportLastEventID),
		RequestID:                           testImportRequestID,
	}
}

// testImportFirstBatch returns the started event and the first decision schedule of the source history.
func testImportFirstBatch() []*types.HistoryEvent {
	return []*types.HistoryEvent{
		{
			ID:        1,
			Timestamp: common.Int64Ptr(1),
			EventType: types.EventTypeWorkflowExecutionStarted.Ptr(),
			WorkflowExecutionStartedEventAttributes: &types.WorkflowExecutionStartedEventAttributes{
				WorkflowType:                        &types.WorkflowType{Name: "workflow-type"},
				TaskList:                            &types.TaskList{Name: testImportSourceTaskList},
				ExecutionStartToCloseTimeoutSeconds: common.Int32Ptr(3600),
				TaskStartToCloseTimeoutSeconds:      common.Int32Ptr(10),
			},
		},
		{
			ID:        2,
			Timestamp: common.Int64Ptr(2),
			EventType: types.EventTypeDecisionTaskScheduled.Ptr(),
			DecisionTaskScheduledEventAttributes: &types.DecisionTaskScheduledEventAttributes{
				TaskList:                   &types.TaskList{Name: testImportSourceTaskList},
				StartToCloseTimeoutSeconds: common.Int32Ptr(10),
			},
		},
	}
}

func testImportDecisionStartedEvent() *types.HistoryEvent {
	return &types.HistoryEvent{
		ID:        3,
		Timestamp: common.Int64Ptr(3),
		EventType: types.EventTypeDecisionTaskStarted.Ptr(),
		DecisionTaskStartedEventAttributes: &types.DecisionTaskStartedEventAttributes{
			ScheduledEventID: 2,
			RequestID:        "decision-request-id",
		},
	}
}

func testImportStartEventBranch(attributes *types.WorkflowExecutionStartedEventAttributes) *persistence.ReadHistoryBranchResponse {
	return &persistence.ReadHistoryBranchResponse{
		HistoryEvents: []*types.HistoryEvent{{
			ID:                                      1,
			EventType:                               types.EventTypeWorkflowExecutionStarted.Ptr(),
			WorkflowExecutionStartedEventAttributes: attributes,
		}},
	}
}

// testImportExecution returns the persisted run of an import with the first two events, the started event and
// the decision schedule, and with the decision start when the next event ID is after it.
func testImportExecution(state int, importInProgress bool, nextEventID int64) *persistence.GetWorkflowExecutionResponse {
	info := &persistence.WorkflowExecutionInfo{
		DomainID:                           constants.TestDomainID,
		WorkflowID:                         constants.TestWorkflowID,
		RunID:                              constants.TestRunID,
		TaskList:                           testImportSourceTaskList,
		WorkflowTypeName:                   "workflow-type",
		WorkflowTimeout:                    3600,
		DecisionStartToCloseTimeout:        10,
		State:                              state,
		ImportSourceExecution:              testImportSource,
		ImportInProgress:                   importInProgress,
		NextEventID:                        nextEventID,
		LastProcessedEvent:                 -23,
		BranchToken:                        []byte("branch-token"),
		DecisionScheduleID:                 -23,
		DecisionStartedID:                  -23,
		DecisionVersion:                    -24,
		DecisionTimeout:                    10,
		CreateRequestID:                    testImportRequestID,
		LastFirstEventID:                   1,
		CompletionEventBatchID:             -23,
		DecisionOriginalScheduledTimestamp: 2,
	}
	if nextEventID > 2 {
		info.DecisionScheduleID = 2
		info.DecisionScheduledTimestamp = 2
	}
	if nextEventID > 3 {
		info.DecisionStartedID = 3
		info.DecisionRequestID = "decision-request-id"
		info.DecisionStartedTimestamp = 3
	}
	versionHistory := persistence.NewVersionHistory(info.BranchToken, []*persistence.VersionHistoryItem{
		persistence.NewVersionHistoryItem(nextEventID-1, 0),
	})
	return &persistence.GetWorkflowExecutionResponse{
		State: &persistence.WorkflowMutableState{
			ExecutionInfo:    info,
			ExecutionStats:   &persistence.ExecutionStats{},
			VersionHistories: persistence.NewVersionHistories(versionHistory),
		},
		MutableStateStats: &persistence.MutableStateStats{},
	}
}

func testImportPageToken(t *testing.T, nextEventID int64) []byte {
	token, err := serializeImportPageToken(&importPageToken{
		DomainID:            constants.TestDomainID,
		WorkflowID:          constants.TestWorkflowID,
		RunID:               constants.TestRunID,
		NextExpectedEventID: nextEventID,
		SourceTaskList:      testImportSourceTaskList,
		SourceExecution:     testImportSource,
	})
	require.NoError(t, err)
	return token
}
