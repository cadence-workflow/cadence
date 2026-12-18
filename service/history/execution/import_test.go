package execution

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/cache"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/events"
)

func TestIsImportedRun(t *testing.T) {
	source := &types.WorkflowExecution{WorkflowID: "source-workflow-id", RunID: "source-run-id"}
	tests := map[string]struct {
		startAttributes *types.WorkflowExecutionStartedEventAttributes
		runID           string
		want            bool
	}{
		"imported run": {
			startAttributes: &types.WorkflowExecutionStartedEventAttributes{ImportSourceExecution: source, OriginalExecutionRunID: "run-id"},
			runID:           "run-id",
			want:            true,
		},
		"reset run of an imported run": {
			startAttributes: &types.WorkflowExecutionStartedEventAttributes{ImportSourceExecution: source, OriginalExecutionRunID: "run-id"},
			runID:           "reset-run-id",
			want:            false,
		},
		"run that is not imported": {
			startAttributes: &types.WorkflowExecutionStartedEventAttributes{OriginalExecutionRunID: "run-id"},
			runID:           "run-id",
			want:            false,
		},
		"no start attributes": {
			startAttributes: nil,
			runID:           "run-id",
			want:            false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, IsImportedRun(tc.startAttributes, tc.runID))
		})
	}
}

func TestSetImportInProgress(t *testing.T) {
	controller := gomock.NewController(t)
	mutableState := NewMockMutableState(controller)
	executionInfo := &persistence.WorkflowExecutionInfo{State: persistence.WorkflowStateRunning}
	mutableState.EXPECT().GetExecutionInfo().Return(executionInfo).AnyTimes()
	source := &types.WorkflowExecution{WorkflowID: "source-workflow-id", RunID: "source-run-id"}

	SetImportInProgress(mutableState, &types.WorkflowExecutionStartedEventAttributes{
		ImportSourceExecution: source,
		ImportTimestamp:       common.Int64Ptr(1000),
	})

	assert.Equal(t, &persistence.WorkflowExecutionInfo{
		State:                 persistence.WorkflowStatePreparing,
		ImportSourceExecution: source,
		ImportTimestamp:       time.Unix(0, 1000),
		ImportInProgress:      true,
	}, executionInfo)
}

func TestIsRunningOrImporting(t *testing.T) {
	tests := map[string]struct {
		running bool
		state   int
		want    bool
	}{
		"running":            {running: true, state: persistence.WorkflowStateRunning, want: true},
		"import in progress": {running: false, state: persistence.WorkflowStatePreparing, want: true},
		"completed":          {running: false, state: persistence.WorkflowStateCompleted, want: false},
		"zombie":             {running: false, state: persistence.WorkflowStateZombie, want: false},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			controller := gomock.NewController(t)
			mutableState := NewMockMutableState(controller)
			mutableState.EXPECT().IsWorkflowExecutionRunning().Return(tc.running).AnyTimes()
			mutableState.EXPECT().GetExecutionInfo().Return(&persistence.WorkflowExecutionInfo{State: tc.state}).AnyTimes()
			assert.Equal(t, tc.want, IsRunningOrImporting(mutableState))
		})
	}
}

// TestCloseEvents_ImportInProgress checks every close event handler: an import in progress, current
// or a zombie, keeps its state with the close status and gets no close tasks. Other workflows,
// zombies included, become Completed and get the close tasks.
func TestCloseEvents_ImportInProgress(t *testing.T) {
	handlers := map[string]struct {
		closeStatus int
		replicate   func(msb *mutableStateBuilder, event *types.HistoryEvent) error
	}{
		"completed": {
			closeStatus: persistence.WorkflowCloseStatusCompleted,
			replicate: func(msb *mutableStateBuilder, event *types.HistoryEvent) error {
				return msb.ReplicateWorkflowExecutionCompletedEvent(10, event)
			},
		},
		"failed": {
			closeStatus: persistence.WorkflowCloseStatusFailed,
			replicate: func(msb *mutableStateBuilder, event *types.HistoryEvent) error {
				return msb.ReplicateWorkflowExecutionFailedEvent(10, event)
			},
		},
		"canceled": {
			closeStatus: persistence.WorkflowCloseStatusCanceled,
			replicate: func(msb *mutableStateBuilder, event *types.HistoryEvent) error {
				return msb.ReplicateWorkflowExecutionCanceledEvent(10, event)
			},
		},
		"terminated": {
			closeStatus: persistence.WorkflowCloseStatusTerminated,
			replicate: func(msb *mutableStateBuilder, event *types.HistoryEvent) error {
				return msb.ReplicateWorkflowExecutionTerminatedEvent(10, event)
			},
		},
		"continued as new": {
			closeStatus: persistence.WorkflowCloseStatusContinuedAsNew,
			replicate: func(msb *mutableStateBuilder, event *types.HistoryEvent) error {
				return msb.ReplicateWorkflowExecutionContinuedAsNewEvent(10, "domain-id", event)
			},
		},
		"timed out": {
			closeStatus: persistence.WorkflowCloseStatusTimedOut,
			replicate: func(msb *mutableStateBuilder, event *types.HistoryEvent) error {
				return msb.ReplicateWorkflowExecutionTimedoutEvent(10, event)
			},
		},
	}
	states := map[string]struct {
		state            int
		importInProgress bool
		wantState        int
		wantCloseTasks   bool
	}{
		"running workflow": {
			state:          persistence.WorkflowStateRunning,
			wantState:      persistence.WorkflowStateCompleted,
			wantCloseTasks: true,
		},
		"zombie that is not an import": {
			state:          persistence.WorkflowStateZombie,
			wantState:      persistence.WorkflowStateCompleted,
			wantCloseTasks: true,
		},
		"import in progress": {
			state:            persistence.WorkflowStatePreparing,
			importInProgress: true,
			wantState:        persistence.WorkflowStatePreparing,
			wantCloseTasks:   false,
		},
		"zombie import": {
			state:            persistence.WorkflowStateZombie,
			importInProgress: true,
			wantState:        persistence.WorkflowStateZombie,
			wantCloseTasks:   false,
		},
	}

	for handlerName, handler := range handlers {
		for stateName, state := range states {
			t.Run(handlerName+" on "+stateName, func(t *testing.T) {
				controller := gomock.NewController(t)
				taskGenerator := NewMockMutableStateTaskGenerator(controller)
				eventsCache := events.NewMockCache(controller)
				eventsCache.EXPECT().PutEvent(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
				event := &types.HistoryEvent{ID: 11}
				if state.wantCloseTasks {
					taskGenerator.EXPECT().GenerateWorkflowCloseTasks(event, gomock.Any()).Return(nil).Times(1)
				}
				msb := &mutableStateBuilder{
					executionInfo: &persistence.WorkflowExecutionInfo{
						State:            state.state,
						CloseStatus:      persistence.WorkflowCloseStatusNone,
						ImportInProgress: state.importInProgress,
					},
					taskGenerator: taskGenerator,
					eventsCache:   eventsCache,
					config:        config.NewForTest(),
					domainEntry:   cache.NewLocalDomainCacheEntryForTest(&persistence.DomainInfo{ID: "domain-id", Name: "domain"}, &persistence.DomainConfig{}, "cluster"),
				}

				require.NoError(t, handler.replicate(msb, event))
				assert.Equal(t, state.wantState, msb.executionInfo.State)
				assert.Equal(t, handler.closeStatus, msb.executionInfo.CloseStatus)
				assert.Equal(t, int64(10), msb.executionInfo.CompletionEventBatchID)
			})
		}
	}
}

func TestRefersToWorkflowsOnSourceCluster(t *testing.T) {
	tests := map[string]struct {
		hasParent  bool
		children   map[int64]*persistence.ChildExecutionInfo
		signals    map[int64]*persistence.SignalInfo
		cancels    map[int64]*persistence.RequestCancelInfo
		semaphores map[int64]*persistence.SemaphoreInfo
		wantRefers bool
		wantReason ImportReferenceReason
	}{
		"does not refer: no parent and no pending work": {},
		"refers: parent": {
			hasParent:  true,
			wantRefers: true,
			wantReason: ImportReferenceParent,
		},
		"refers: pending child from an imported event": {
			children:   map[int64]*persistence.ChildExecutionInfo{5: {InitiatedID: 5}},
			wantRefers: true,
			wantReason: ImportReferencePendingChild,
		},
		"refers: pending signal from an imported event": {
			signals:    map[int64]*persistence.SignalInfo{5: {InitiatedID: 5}},
			wantRefers: true,
			wantReason: ImportReferencePendingSignal,
		},
		"refers: pending cancel from an imported event": {
			cancels:    map[int64]*persistence.RequestCancelInfo{5: {InitiatedID: 5}},
			wantRefers: true,
			wantReason: ImportReferencePendingCancelRequest,
		},
		"refers: semaphore token from an imported event": {
			semaphores: map[int64]*persistence.SemaphoreInfo{5: {InitiatedID: 5, TokenID: 1}},
			wantRefers: true,
			wantReason: ImportReferenceSemaphoreToken,
		},
		"does not refer: semaphore hold that waits for a token": {
			semaphores: map[int64]*persistence.SemaphoreInfo{5: {InitiatedID: 5}},
		},
		"does not refer: pending work from events after the import": {
			children:   map[int64]*persistence.ChildExecutionInfo{11: {InitiatedID: 11}},
			signals:    map[int64]*persistence.SignalInfo{12: {InitiatedID: 12}},
			cancels:    map[int64]*persistence.RequestCancelInfo{13: {InitiatedID: 13}},
			semaphores: map[int64]*persistence.SemaphoreInfo{14: {InitiatedID: 14, TokenID: 1}},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			controller := gomock.NewController(t)
			mutableState := NewMockMutableState(controller)
			mutableState.EXPECT().HasParentExecution().Return(tc.hasParent)
			mutableState.EXPECT().GetPendingChildExecutionInfos().Return(tc.children).AnyTimes()
			mutableState.EXPECT().GetPendingSignalExternalInfos().Return(tc.signals).AnyTimes()
			mutableState.EXPECT().GetPendingRequestCancelExternalInfos().Return(tc.cancels).AnyTimes()
			mutableState.EXPECT().GetPendingSemaphoreInfos().Return(tc.semaphores).AnyTimes()

			refers, reason := RefersToWorkflowsOnSourceCluster(mutableState, 10)
			assert.Equal(t, tc.wantRefers, refers)
			assert.Equal(t, tc.wantReason, reason)
		})
	}
}

func TestIsImportAbortEvent(t *testing.T) {
	tests := map[string]struct {
		event *types.HistoryEvent
		want  bool
	}{
		"Valid: abort event": {
			event: terminateEvent(5, ImportAbortedReason, ImportIdentity),
			want:  true,
		},
		"Valid: terminate event with the import identity and another reason": {
			event: terminateEvent(5, "other reason", ImportIdentity),
			want:  true,
		},
		"Valid: terminate event with another identity": {
			event: terminateEvent(5, ImportAbortedReason, "other identity"),
			want:  false,
		},
		"Valid: event that is not a terminate event": {
			event: &types.HistoryEvent{ID: 5, EventType: types.EventTypeWorkflowExecutionCompleted.Ptr()},
			want:  false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, IsImportAbortEvent(tc.event))
		})
	}
}

func TestImportHasCloseEvent(t *testing.T) {
	importedStartEvent := &types.HistoryEvent{
		ID: 1,
		WorkflowExecutionStartedEventAttributes: &types.WorkflowExecutionStartedEventAttributes{
			ImportSourceExecution:  &types.WorkflowExecution{WorkflowID: "source-workflow-id", RunID: "source-run-id"},
			ImportLastEventID:      common.Int64Ptr(10),
			OriginalExecutionRunID: "run-id",
		},
	}
	completedEvent := func(id int64) *types.HistoryEvent {
		return &types.HistoryEvent{ID: id, EventType: types.EventTypeWorkflowExecutionCompleted.Ptr()}
	}

	tests := map[string]struct {
		startEvent *types.HistoryEvent
		closeEvent *types.HistoryEvent
		runID      string
		want       bool
	}{
		"Valid: close event is the last imported event": {
			startEvent: importedStartEvent,
			closeEvent: completedEvent(10),
			runID:      "run-id",
			want:       true,
		},
		"Valid: close event before the last imported event": {
			startEvent: importedStartEvent,
			closeEvent: completedEvent(9),
			runID:      "run-id",
			want:       false,
		},
		"Valid: abort event in the imported events": {
			startEvent: importedStartEvent,
			closeEvent: terminateEvent(7, ImportAbortedReason, ImportIdentity),
			runID:      "run-id",
			want:       true,
		},
		"Valid: abort event right after the imported events": {
			startEvent: importedStartEvent,
			closeEvent: terminateEvent(11, ImportAbortedReason, ImportIdentity),
			runID:      "run-id",
			want:       true,
		},
		"Valid: abort event after the failed decision that follows the imported events": {
			startEvent: importedStartEvent,
			closeEvent: terminateEvent(12, ImportAbortedReason, ImportIdentity),
			runID:      "run-id",
			want:       true,
		},
		"Valid: abort event later than the failed decision that follows the imported events": {
			startEvent: importedStartEvent,
			closeEvent: terminateEvent(13, ImportAbortedReason, ImportIdentity),
			runID:      "run-id",
			want:       false,
		},
		"Valid: terminate with another identity after the failed decision that follows the imported events": {
			startEvent: importedStartEvent,
			closeEvent: terminateEvent(12, "client reason", "client identity"),
			runID:      "run-id",
			want:       false,
		},
		"Valid: terminate with another identity right after the imported events": {
			startEvent: importedStartEvent,
			closeEvent: terminateEvent(11, ImportAbortedReason, "other identity"),
			runID:      "run-id",
			want:       false,
		},
		"Valid: close event after the import": {
			startEvent: importedStartEvent,
			closeEvent: completedEvent(11),
			runID:      "run-id",
			want:       false,
		},
		"Valid: reset run of an imported run": {
			startEvent: importedStartEvent,
			closeEvent: completedEvent(10),
			runID:      "reset-run-id",
			want:       false,
		},
		"Valid: run that is not imported": {
			startEvent: &types.HistoryEvent{ID: 1, WorkflowExecutionStartedEventAttributes: &types.WorkflowExecutionStartedEventAttributes{OriginalExecutionRunID: "run-id"}},
			closeEvent: completedEvent(10),
			runID:      "run-id",
			want:       false,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, ImportHasCloseEvent(tc.startEvent, tc.closeEvent, tc.runID))
		})
	}
}

func TestPreparingEndedUpdateMode(t *testing.T) {
	tests := map[string]struct {
		state int
		want  persistence.UpdateWorkflowMode
	}{
		"Valid: preparing run updates the current run":  {state: persistence.WorkflowStatePreparing, want: persistence.UpdateWorkflowModeUpdateCurrent},
		"Valid: zombie does not update the current run": {state: persistence.WorkflowStateZombie, want: persistence.UpdateWorkflowModeBypassCurrent},
		"Valid: completed run updates the current run":  {state: persistence.WorkflowStateCompleted, want: persistence.UpdateWorkflowModeUpdateCurrent},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			controller := gomock.NewController(t)
			mutableState := NewMockMutableState(controller)
			mutableState.EXPECT().GetWorkflowStateCloseStatus().Return(tc.state, persistence.WorkflowCloseStatusNone)
			assert.Equal(t, tc.want, PreparingEndedUpdateMode(mutableState))
		})
	}
}

func TestEndPreparing(t *testing.T) {
	tests := map[string]struct {
		state           int
		closeStatus     int
		hasDecision     bool
		wantUpdate      bool
		wantState       int
		wantCloseStatus int
		wantErr         bool
	}{
		"Valid: open preparing run with a decision becomes running": {
			state:           persistence.WorkflowStatePreparing,
			closeStatus:     persistence.WorkflowCloseStatusNone,
			hasDecision:     true,
			wantUpdate:      true,
			wantState:       persistence.WorkflowStateRunning,
			wantCloseStatus: persistence.WorkflowCloseStatusNone,
		},
		"Valid: open preparing run without a decision becomes created": {
			state:           persistence.WorkflowStatePreparing,
			closeStatus:     persistence.WorkflowCloseStatusNone,
			wantUpdate:      true,
			wantState:       persistence.WorkflowStateCreated,
			wantCloseStatus: persistence.WorkflowCloseStatusNone,
		},
		"Valid: closed preparing run becomes completed": {
			state:           persistence.WorkflowStatePreparing,
			closeStatus:     persistence.WorkflowCloseStatusFailed,
			wantUpdate:      true,
			wantState:       persistence.WorkflowStateCompleted,
			wantCloseStatus: persistence.WorkflowCloseStatusFailed,
		},
		"Valid: open zombie run stays a zombie": {
			state:       persistence.WorkflowStateZombie,
			closeStatus: persistence.WorkflowCloseStatusNone,
		},
		"Valid: closed zombie run becomes completed": {
			state:           persistence.WorkflowStateZombie,
			closeStatus:     persistence.WorkflowCloseStatusCompleted,
			wantUpdate:      true,
			wantState:       persistence.WorkflowStateCompleted,
			wantCloseStatus: persistence.WorkflowCloseStatusCompleted,
		},
		"Invalid: run that is not preparing or a zombie": {
			state:       persistence.WorkflowStateRunning,
			closeStatus: persistence.WorkflowCloseStatusNone,
			wantErr:     true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			controller := gomock.NewController(t)
			mutableState := NewMockMutableState(controller)
			executionInfo := &persistence.WorkflowExecutionInfo{ImportInProgress: true}
			mutableState.EXPECT().GetExecutionInfo().Return(executionInfo).AnyTimes()
			mutableState.EXPECT().GetWorkflowStateCloseStatus().Return(tc.state, tc.closeStatus)
			mutableState.EXPECT().HasProcessedOrPendingDecision().Return(tc.hasDecision).AnyTimes()
			if tc.wantUpdate {
				mutableState.EXPECT().UpdateWorkflowStateCloseStatus(tc.wantState, tc.wantCloseStatus).Return(nil)
			}

			err := EndPreparing(mutableState)
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
			assert.False(t, executionInfo.ImportInProgress)
		})
	}
}

func TestEndImport(t *testing.T) {
	startTime := time.Unix(0, 100)
	tests := map[string]struct {
		importInProgress bool
		state            int
		closeStatus      int
		// the state of the run after EndPreparing
		hasDecision        bool
		runningAfterEnd    bool
		hasPendingDecision bool
		firstDecisionDelay int32
		wantUpdate         bool
		wantState          int
		wantCloseStatus    int
		wantRefresh        bool
		wantDecision       bool
		wantMode           persistence.UpdateWorkflowMode
		wantErr            bool
	}{
		"Valid: open preparing run with a pending decision becomes running and gets no new decision": {
			importInProgress:   true,
			state:              persistence.WorkflowStatePreparing,
			closeStatus:        persistence.WorkflowCloseStatusNone,
			hasDecision:        true,
			runningAfterEnd:    true,
			hasPendingDecision: true,
			wantUpdate:         true,
			wantState:          persistence.WorkflowStateRunning,
			wantCloseStatus:    persistence.WorkflowCloseStatusNone,
			wantRefresh:        true,
			wantMode:           persistence.UpdateWorkflowModeUpdateCurrent,
		},
		"Valid: open preparing run with a processed decision becomes running and gets a new decision": {
			importInProgress: true,
			state:            persistence.WorkflowStatePreparing,
			closeStatus:      persistence.WorkflowCloseStatusNone,
			hasDecision:      true,
			runningAfterEnd:  true,
			wantUpdate:       true,
			wantState:        persistence.WorkflowStateRunning,
			wantCloseStatus:  persistence.WorkflowCloseStatusNone,
			wantRefresh:      true,
			wantDecision:     true,
			wantMode:         persistence.UpdateWorkflowModeUpdateCurrent,
		},
		"Valid: open preparing run without a decision becomes created and gets a new decision": {
			importInProgress: true,
			state:            persistence.WorkflowStatePreparing,
			closeStatus:      persistence.WorkflowCloseStatusNone,
			runningAfterEnd:  true,
			wantUpdate:       true,
			wantState:        persistence.WorkflowStateCreated,
			wantCloseStatus:  persistence.WorkflowCloseStatusNone,
			wantRefresh:      true,
			wantDecision:     true,
			wantMode:         persistence.UpdateWorkflowModeUpdateCurrent,
		},
		"Valid: open preparing run without a decision and with a first decision delay becomes created and gets no new decision": {
			importInProgress:   true,
			state:              persistence.WorkflowStatePreparing,
			closeStatus:        persistence.WorkflowCloseStatusNone,
			runningAfterEnd:    true,
			firstDecisionDelay: 10,
			wantUpdate:         true,
			wantState:          persistence.WorkflowStateCreated,
			wantCloseStatus:    persistence.WorkflowCloseStatusNone,
			wantRefresh:        true,
			wantMode:           persistence.UpdateWorkflowModeUpdateCurrent,
		},
		"Valid: closed preparing run becomes completed": {
			importInProgress: true,
			state:            persistence.WorkflowStatePreparing,
			closeStatus:      persistence.WorkflowCloseStatusContinuedAsNew,
			wantUpdate:       true,
			wantState:        persistence.WorkflowStateCompleted,
			wantCloseStatus:  persistence.WorkflowCloseStatusContinuedAsNew,
			wantRefresh:      true,
			wantMode:         persistence.UpdateWorkflowModeUpdateCurrent,
		},
		"Valid: open zombie run stays a zombie and does not update the current run": {
			importInProgress: true,
			state:            persistence.WorkflowStateZombie,
			closeStatus:      persistence.WorkflowCloseStatusNone,
			wantRefresh:      true,
			wantMode:         persistence.UpdateWorkflowModeBypassCurrent,
		},
		"Valid: closed zombie run becomes completed and does not update the current run": {
			importInProgress: true,
			state:            persistence.WorkflowStateZombie,
			closeStatus:      persistence.WorkflowCloseStatusCompleted,
			wantUpdate:       true,
			wantState:        persistence.WorkflowStateCompleted,
			wantCloseStatus:  persistence.WorkflowCloseStatusCompleted,
			wantRefresh:      true,
			wantMode:         persistence.UpdateWorkflowModeBypassCurrent,
		},
		"Invalid: run that is not an import in progress": {
			state:       persistence.WorkflowStateRunning,
			closeStatus: persistence.WorkflowCloseStatusNone,
			wantErr:     true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			controller := gomock.NewController(t)
			mutableState := NewMockMutableState(controller)
			taskRefresher := NewMockMutableStateTaskRefresher(controller)
			executionInfo := &persistence.WorkflowExecutionInfo{ImportInProgress: tc.importInProgress, StartTimestamp: startTime}
			mutableState.EXPECT().GetExecutionInfo().Return(executionInfo).AnyTimes()
			mutableState.EXPECT().GetWorkflowStateCloseStatus().Return(tc.state, tc.closeStatus).AnyTimes()
			mutableState.EXPECT().HasProcessedOrPendingDecision().Return(tc.hasDecision).AnyTimes()
			mutableState.EXPECT().IsWorkflowExecutionRunning().Return(tc.runningAfterEnd).AnyTimes()
			mutableState.EXPECT().HasPendingDecision().Return(tc.hasPendingDecision).AnyTimes()
			mutableState.EXPECT().GetStartEvent(gomock.Any()).Return(&types.HistoryEvent{
				WorkflowExecutionStartedEventAttributes: &types.WorkflowExecutionStartedEventAttributes{
					FirstDecisionTaskBackoffSeconds: common.Int32Ptr(tc.firstDecisionDelay),
				},
			}, nil).AnyTimes()

			var calls []any
			if tc.wantUpdate {
				calls = append(calls, mutableState.EXPECT().UpdateWorkflowStateCloseStatus(tc.wantState, tc.wantCloseStatus).Return(nil))
			}
			if tc.wantRefresh {
				calls = append(calls, taskRefresher.EXPECT().RefreshTasks(gomock.Any(), startTime, mutableState).Return(nil))
			}
			if tc.wantDecision {
				calls = append(calls, mutableState.EXPECT().AddDecisionTaskScheduledEvent(false).Return(&DecisionInfo{}, nil))
			}
			if !tc.wantErr {
				calls = append(calls, mutableState.EXPECT().AddWorkflowPreparingEndedReplicationTask())
			}
			gomock.InOrder(calls...)

			mode, err := EndImport(context.Background(), mutableState, taskRefresher)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantMode, mode)
			assert.False(t, executionInfo.ImportInProgress)
		})
	}
}

func TestAbortImport(t *testing.T) {
	tests := map[string]struct {
		importInProgress bool
		state            int
		closeStatus      int
		wantTerminate    bool
		wantEndImport    bool
		wantErr          bool
	}{
		"Valid: import without the close event is terminated": {
			importInProgress: true,
			state:            persistence.WorkflowStatePreparing,
			closeStatus:      persistence.WorkflowCloseStatusNone,
			wantTerminate:    true,
		},
		"Valid: import with the close event ends with the imported close status": {
			importInProgress: true,
			state:            persistence.WorkflowStatePreparing,
			closeStatus:      persistence.WorkflowCloseStatusCompleted,
			wantEndImport:    true,
		},
		"Invalid: zombie import": {
			importInProgress: true,
			state:            persistence.WorkflowStateZombie,
			closeStatus:      persistence.WorkflowCloseStatusNone,
			wantErr:          true,
		},
		"Invalid: run that is not an import in progress": {
			state:       persistence.WorkflowStatePreparing,
			closeStatus: persistence.WorkflowCloseStatusNone,
			wantErr:     true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			controller := gomock.NewController(t)
			mutableState := NewMockMutableState(controller)
			taskRefresher := NewMockMutableStateTaskRefresher(controller)
			executionInfo := &persistence.WorkflowExecutionInfo{ImportInProgress: tc.importInProgress}
			mutableState.EXPECT().GetExecutionInfo().Return(executionInfo).AnyTimes()
			mutableState.EXPECT().GetWorkflowStateCloseStatus().Return(tc.state, tc.closeStatus).AnyTimes()
			mutableState.EXPECT().HasProcessedOrPendingDecision().Return(true).AnyTimes()

			if tc.wantTerminate {
				gomock.InOrder(
					mutableState.EXPECT().UpdateWorkflowStateCloseStatus(persistence.WorkflowStateRunning, persistence.WorkflowCloseStatusNone).Return(nil),
					mutableState.EXPECT().GetNextEventID().Return(int64(8)),
					mutableState.EXPECT().GetInFlightDecision().Return(nil, false),
					mutableState.EXPECT().AddWorkflowExecutionTerminatedEvent(int64(8), ImportAbortedReason, []byte("details"), ImportIdentity).Return(&types.HistoryEvent{}, nil),
					mutableState.EXPECT().AddWorkflowPreparingEndedReplicationTask(),
				)
			}
			if tc.wantEndImport {
				gomock.InOrder(
					mutableState.EXPECT().UpdateWorkflowStateCloseStatus(persistence.WorkflowStateCompleted, tc.closeStatus).Return(nil),
					taskRefresher.EXPECT().RefreshTasks(gomock.Any(), gomock.Any(), mutableState).Return(nil),
					mutableState.EXPECT().AddWorkflowPreparingEndedReplicationTask(),
				)
				mutableState.EXPECT().IsWorkflowExecutionRunning().Return(false).AnyTimes()
			}

			mode, err := AbortImport(context.Background(), mutableState, taskRefresher, []byte("details"))
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, persistence.UpdateWorkflowModeUpdateCurrent, mode)
			assert.False(t, executionInfo.ImportInProgress)
		})
	}
}

func terminateEvent(id int64, reason, identity string) *types.HistoryEvent {
	return &types.HistoryEvent{
		ID:        id,
		EventType: types.EventTypeWorkflowExecutionTerminated.Ptr(),
		WorkflowExecutionTerminatedEventAttributes: &types.WorkflowExecutionTerminatedEventAttributes{
			Reason:   reason,
			Identity: identity,
		},
	}
}
