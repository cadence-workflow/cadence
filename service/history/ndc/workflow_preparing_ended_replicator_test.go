package ndc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/log/testlogger"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/constants"
	"github.com/uber/cadence/service/history/execution"
)

func TestReplicateWorkflowPreparingEnded(t *testing.T) {
	now := time.Unix(0, 1234)
	startTime := time.Unix(0, 100)
	errLoad := errors.New("load error")
	errRefresh := errors.New("refresh error")

	versionHistory := func(items ...*persistence.VersionHistoryItem) *persistence.VersionHistory {
		return persistence.NewVersionHistory([]byte("branch-token"), items)
	}
	item := persistence.NewVersionHistoryItem

	testCases := []struct {
		name                string
		loadErr             error
		state               int
		closeStatus         int
		importInProgress    bool
		hasDecision         bool
		localVersionHistory *persistence.VersionHistory
		taskVersionHistory  *persistence.VersionHistory
		refreshErr          error
		wantErr             error
		wantUpdateMode      *persistence.UpdateWorkflowMode
		wantState           int
		wantCloseStatus     int
	}{
		{
			name:                "Valid: case 1-1, preparing run without the close event and with a decision becomes running",
			state:               persistence.WorkflowStatePreparing,
			closeStatus:         persistence.WorkflowCloseStatusNone,
			importInProgress:    true,
			hasDecision:         true,
			localVersionHistory: versionHistory(item(10, 1)),
			taskVersionHistory:  versionHistory(item(10, 1)),
			wantUpdateMode:      common.Ptr(persistence.UpdateWorkflowModeUpdateCurrent),
			wantState:           persistence.WorkflowStateRunning,
			wantCloseStatus:     persistence.WorkflowCloseStatusNone,
		},
		{
			name:                "Valid: case 1-1, preparing run without the close event and without a decision becomes created",
			state:               persistence.WorkflowStatePreparing,
			closeStatus:         persistence.WorkflowCloseStatusNone,
			importInProgress:    true,
			localVersionHistory: versionHistory(item(10, 1)),
			taskVersionHistory:  versionHistory(item(10, 1)),
			wantUpdateMode:      common.Ptr(persistence.UpdateWorkflowModeUpdateCurrent),
			wantState:           persistence.WorkflowStateCreated,
			wantCloseStatus:     persistence.WorkflowCloseStatusNone,
		},
		{
			name:                "Valid: case 1-1, preparing run with the close event becomes completed",
			state:               persistence.WorkflowStatePreparing,
			closeStatus:         persistence.WorkflowCloseStatusContinuedAsNew,
			importInProgress:    true,
			localVersionHistory: versionHistory(item(10, 1)),
			taskVersionHistory:  versionHistory(item(10, 1)),
			wantUpdateMode:      common.Ptr(persistence.UpdateWorkflowModeUpdateCurrent),
			wantState:           persistence.WorkflowStateCompleted,
			wantCloseStatus:     persistence.WorkflowCloseStatusContinuedAsNew,
		},
		{
			name:                "Valid: case 1-1, zombie without the close event stays a zombie",
			state:               persistence.WorkflowStateZombie,
			closeStatus:         persistence.WorkflowCloseStatusNone,
			importInProgress:    true,
			localVersionHistory: versionHistory(item(10, 1)),
			taskVersionHistory:  versionHistory(item(10, 1)),
			wantUpdateMode:      common.Ptr(persistence.UpdateWorkflowModeBypassCurrent),
			wantState:           persistence.WorkflowStateZombie,
			wantCloseStatus:     persistence.WorkflowCloseStatusNone,
		},
		{
			name:                "Valid: case 1-1, zombie with the close event becomes completed and does not update the current run",
			state:               persistence.WorkflowStateZombie,
			closeStatus:         persistence.WorkflowCloseStatusCompleted,
			importInProgress:    true,
			localVersionHistory: versionHistory(item(10, 1)),
			taskVersionHistory:  versionHistory(item(10, 1)),
			wantUpdateMode:      common.Ptr(persistence.UpdateWorkflowModeBypassCurrent),
			wantState:           persistence.WorkflowStateCompleted,
			wantCloseStatus:     persistence.WorkflowCloseStatusCompleted,
		},
		{
			name:                "Valid: case 1-1, local history has more events than the task",
			state:               persistence.WorkflowStatePreparing,
			closeStatus:         persistence.WorkflowCloseStatusNone,
			importInProgress:    true,
			hasDecision:         true,
			localVersionHistory: versionHistory(item(20, 1)),
			taskVersionHistory:  versionHistory(item(10, 1)),
			wantUpdateMode:      common.Ptr(persistence.UpdateWorkflowModeUpdateCurrent),
			wantState:           persistence.WorkflowStateRunning,
			wantCloseStatus:     persistence.WorkflowCloseStatusNone,
		},
		{
			name:    "Valid: run not found resends the history from the start",
			loadErr: &types.EntityNotExistsError{},
			wantErr: &types.RetryTaskV2Error{
				Message:    resendPreparingEndedMissingEventMessage,
				DomainID:   constants.TestDomainID,
				WorkflowID: constants.TestWorkflowID,
				RunID:      constants.TestRunID,
			},
		},
		{
			name:             "Valid: run that is not an import in progress is ignored",
			state:            persistence.WorkflowStateRunning,
			closeStatus:      persistence.WorkflowCloseStatusNone,
			importInProgress: false,
		},
		{
			name:                "Valid: case 1-2, local history behind resends the missing events",
			state:               persistence.WorkflowStatePreparing,
			closeStatus:         persistence.WorkflowCloseStatusNone,
			importInProgress:    true,
			localVersionHistory: versionHistory(item(10, 1)),
			taskVersionHistory:  versionHistory(item(20, 1)),
			wantErr: &types.RetryTaskV2Error{
				Message:           resendPreparingEndedMissingEventMessage,
				DomainID:          constants.TestDomainID,
				WorkflowID:        constants.TestWorkflowID,
				RunID:             constants.TestRunID,
				StartEventID:      common.Int64Ptr(10),
				StartEventVersion: common.Int64Ptr(1),
			},
		},
		{
			name:                "Valid: case 2-2, diverged task branch with a higher version resends the incoming events",
			state:               persistence.WorkflowStatePreparing,
			closeStatus:         persistence.WorkflowCloseStatusNone,
			importInProgress:    true,
			localVersionHistory: versionHistory(item(5, 1), item(10, 2)),
			taskVersionHistory:  versionHistory(item(5, 1), item(8, 3)),
			wantErr: &types.RetryTaskV2Error{
				Message:           resendPreparingEndedHigherVersionMessage,
				DomainID:          constants.TestDomainID,
				WorkflowID:        constants.TestWorkflowID,
				RunID:             constants.TestRunID,
				StartEventID:      common.Int64Ptr(5),
				StartEventVersion: common.Int64Ptr(1),
			},
		},
		{
			name:                "Valid: case 2-1, diverged task branch with a lower version is ignored",
			state:               persistence.WorkflowStatePreparing,
			closeStatus:         persistence.WorkflowCloseStatusNone,
			importInProgress:    true,
			localVersionHistory: versionHistory(item(5, 1), item(10, 3)),
			taskVersionHistory:  versionHistory(item(5, 1), item(8, 2)),
		},
		{
			name:                "Invalid: task without a version history",
			state:               persistence.WorkflowStatePreparing,
			closeStatus:         persistence.WorkflowCloseStatusNone,
			importInProgress:    true,
			localVersionHistory: versionHistory(item(10, 1)),
			wantErr:             errPreparingEndedMissingVersionHistory,
		},
		{
			name:    "Invalid: load error is returned",
			loadErr: errLoad,
			wantErr: errLoad,
		},
		{
			name:                "Invalid: refresh error is returned and nothing is written",
			state:               persistence.WorkflowStatePreparing,
			closeStatus:         persistence.WorkflowCloseStatusNone,
			importInProgress:    true,
			hasDecision:         true,
			localVersionHistory: versionHistory(item(10, 1)),
			taskVersionHistory:  versionHistory(item(10, 1)),
			refreshErr:          errRefresh,
			wantErr:             errRefresh,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockCache := execution.NewMockCache(ctrl)
			mockContext := execution.NewMockContext(ctrl)
			mockMutableState := execution.NewMockMutableState(ctrl)
			mockRefresher := execution.NewMockMutableStateTaskRefresher(ctrl)

			var releaseErr error
			releaseCalled := false
			release := func(err error) {
				releaseCalled = true
				releaseErr = err
			}
			mockCache.EXPECT().GetOrCreateWorkflowExecution(gomock.Any(), constants.TestDomainID, types.WorkflowExecution{
				WorkflowID: constants.TestWorkflowID,
				RunID:      constants.TestRunID,
			}).Return(mockContext, release, nil)

			executionInfo := &persistence.WorkflowExecutionInfo{
				State:            tc.state,
				CloseStatus:      tc.closeStatus,
				ImportInProgress: tc.importInProgress,
				StartTimestamp:   startTime,
			}
			if tc.loadErr != nil {
				mockContext.EXPECT().LoadWorkflowExecution(gomock.Any()).Return(nil, tc.loadErr)
			} else {
				mockContext.EXPECT().LoadWorkflowExecution(gomock.Any()).Return(mockMutableState, nil)
			}
			mockMutableState.EXPECT().GetExecutionInfo().Return(executionInfo).AnyTimes()
			mockMutableState.EXPECT().GetWorkflowStateCloseStatus().DoAndReturn(func() (int, int) {
				return executionInfo.State, executionInfo.CloseStatus
			}).AnyTimes()
			mockMutableState.EXPECT().UpdateWorkflowStateCloseStatus(gomock.Any(), gomock.Any()).DoAndReturn(executionInfo.UpdateWorkflowStateCloseStatus).AnyTimes()
			mockMutableState.EXPECT().HasProcessedOrPendingDecision().Return(tc.hasDecision).AnyTimes()
			if tc.localVersionHistory != nil {
				mockMutableState.EXPECT().GetVersionHistories().Return(persistence.NewVersionHistories(tc.localVersionHistory)).AnyTimes()
			}

			if tc.wantUpdateMode != nil || tc.refreshErr != nil {
				mockRefresher.EXPECT().RefreshTasks(gomock.Any(), startTime, mockMutableState).Return(tc.refreshErr)
			}
			if tc.wantUpdateMode != nil {
				mockContext.EXPECT().UpdateWorkflowExecutionWithNew(
					gomock.Any(),
					now,
					*tc.wantUpdateMode,
					nil,
					nil,
					execution.TransactionPolicyPassive,
					nil,
					persistence.CreateWorkflowRequestModeReplicated,
				).Return(nil)
			}

			replicator := &workflowPreparingEndedReplicatorImpl{
				executionCache: mockCache,
				taskRefresher:  mockRefresher,
				timeSource:     func() time.Time { return now },
				logger:         testlogger.New(t),
			}
			request := &types.ReplicateWorkflowPreparingEndedRequest{
				DomainID:   constants.TestDomainID,
				WorkflowID: constants.TestWorkflowID,
				RunID:      constants.TestRunID,
			}
			if tc.taskVersionHistory != nil {
				request.VersionHistory = tc.taskVersionHistory.ToInternalType()
			}

			err := replicator.ReplicateWorkflowPreparingEnded(context.Background(), request)
			assert.Equal(t, tc.wantErr, err)
			require.True(t, releaseCalled)
			assert.Equal(t, err, releaseErr)

			if tc.wantUpdateMode != nil {
				assert.False(t, executionInfo.ImportInProgress)
				assert.Equal(t, tc.wantState, executionInfo.State)
				assert.Equal(t, tc.wantCloseStatus, executionInfo.CloseStatus)
			}
		})
	}
}
