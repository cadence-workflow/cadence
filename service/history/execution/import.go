package execution

import (
	"context"
	"time"

	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
)

const (
	// ImportAbortedReason is the reason of the terminate event that aborts an import
	ImportAbortedReason = "Import aborted"
	// ImportIdentity is the identity of the events that the import adds
	ImportIdentity = "cadence-import"
)

// IsImportedRun returns true when the run is the imported run.
func IsImportedRun(
	startAttributes *types.WorkflowExecutionStartedEventAttributes,
	runID string,
) bool {
	// a reset run copies the start event, but its run ID is not the original execution run ID
	return startAttributes.GetImportSourceExecution() != nil &&
		startAttributes.OriginalExecutionRunID == runID
}

// SetImportInProgress marks the mutable state of an imported run as an import in progress.
// The caller marks the run when it creates the imported run.
func SetImportInProgress(
	mutableState MutableState,
	startAttributes *types.WorkflowExecutionStartedEventAttributes,
) {
	// The state builder cannot mark it, because the end of an import is not an event. An import in
	// progress and a finished import have the same history.
	executionInfo := mutableState.GetExecutionInfo()
	executionInfo.State = persistence.WorkflowStatePreparing
	executionInfo.ImportSourceExecution = startAttributes.GetImportSourceExecution()
	executionInfo.ImportTimestamp = time.Unix(0, startAttributes.GetImportTimestamp())
	executionInfo.ImportInProgress = true
}

// IsRunningOrImporting returns true when the workflow is running or is an import in progress.
func IsRunningOrImporting(mutableState MutableState) bool {
	// an import in progress is the current run of its workflow ID and its history is not complete,
	// so it is handled like a running workflow
	return mutableState.IsWorkflowExecutionRunning() ||
		mutableState.GetExecutionInfo().State == persistence.WorkflowStatePreparing
}

// IsImportAbortEvent returns true when the event is the terminate event that aborts an import.
func IsImportAbortEvent(event *types.HistoryEvent) bool {
	// the import writes no other terminate event with the import identity
	return event.GetEventType() == types.EventTypeWorkflowExecutionTerminated &&
		event.GetWorkflowExecutionTerminatedEventAttributes().GetIdentity() == ImportIdentity
}

// IsClosedAtImport returns true when the run was already closed when the import ended.
// The result comes only from the history, so it is the same on every cluster.
func IsClosedAtImport(
	startEvent *types.HistoryEvent,
	closeEvent *types.HistoryEvent,
	runID string,
) bool {
	startAttributes := startEvent.GetWorkflowExecutionStartedEventAttributes()
	if !IsImportedRun(startAttributes, runID) {
		return false
	}

	lastImportedEventID := startAttributes.GetImportLastEventID()

	// the import was not aborted, so the run closed at import only when the close event is the last imported event
	if !IsImportAbortEvent(closeEvent) {
		return closeEvent.ID == lastImportedEventID
	}

	// The import was aborted. The abort comes right after the last written event, and the import can stop
	// before all the events are written, so the abort event is at most right after the last imported event.
	// A client can send the import identity, thus the event ID also limits this check.
	return closeEvent.ID <= lastImportedEventID+1
}

// PreparingEndedUpdateMode returns the update mode of the write that ends an import.
// Call it before EndPreparing changes the state.
func PreparingEndedUpdateMode(mutableState MutableState) persistence.UpdateWorkflowMode {
	// a zombie is not the current run, so the write must not update the current run row
	if state, _ := mutableState.GetWorkflowStateCloseStatus(); state == persistence.WorkflowStateZombie {
		return persistence.UpdateWorkflowModeBypassCurrent
	}
	// the run is the current run, so the write also updates the current run row
	return persistence.UpdateWorkflowModeUpdateCurrent
}

// EndPreparing clears the import in progress flag and sets the state from the history of the run.
func EndPreparing(mutableState MutableState) error {
	executionInfo := mutableState.GetExecutionInfo()
	executionInfo.ImportInProgress = false

	state, closeStatus := mutableState.GetWorkflowStateCloseStatus()
	switch state {
	case persistence.WorkflowStatePreparing:
		// the close event of an import sets only the close status, so the run is not completed yet
		if closeStatus != persistence.WorkflowCloseStatusNone {
			return mutableState.UpdateWorkflowStateCloseStatus(persistence.WorkflowStateCompleted, closeStatus)
		}
		// an open run without a decision is created, and with a decision it is running
		newState := persistence.WorkflowStateCreated
		if mutableState.HasProcessedOrPendingDecision() {
			newState = persistence.WorkflowStateRunning
		}
		return mutableState.UpdateWorkflowStateCloseStatus(newState, persistence.WorkflowCloseStatusNone)

	case persistence.WorkflowStateZombie:
		// a closed zombie is completed, and an open zombie stays a zombie because it is not the current run
		if closeStatus != persistence.WorkflowCloseStatusNone {
			return mutableState.UpdateWorkflowStateCloseStatus(persistence.WorkflowStateCompleted, closeStatus)
		}
		return nil

	default:
		return &types.InternalServiceError{Message: "workflow import in progress is not preparing or a zombie"}
	}
}

// EndImport ends an import in progress on the active cluster and returns the update mode of the write.
// The caller starts the transaction before, and writes the run with the active transaction policy after.
func EndImport(
	ctx context.Context,
	mutableState MutableState,
	taskRefresher MutableStateTaskRefresher,
) (persistence.UpdateWorkflowMode, error) {
	if !mutableState.GetExecutionInfo().ImportInProgress {
		return 0, &types.InternalServiceError{Message: "workflow is not an import in progress"}
	}

	// get the mode before EndPreparing changes the state
	updateMode := PreparingEndedUpdateMode(mutableState)
	if err := EndPreparing(mutableState); err != nil {
		return 0, err
	}

	// The import generates no tasks while it is in progress, except visibility and replication
	// tasks, so generate the tasks of the run now
	if err := taskRefresher.RefreshTasks(ctx, mutableState.GetExecutionInfo().StartTimestamp, mutableState); err != nil {
		return 0, err
	}

	if err := scheduleDecisionAfterImport(ctx, mutableState); err != nil {
		return 0, err
	}

	// the standby clusters end the import when they apply this task
	mutableState.AddWorkflowPreparingEndedTask()
	return updateMode, nil
}

// AbortImport ends an import in progress on the active cluster before the import is complete, and
// returns the update mode of the write. The caller starts the transaction before, and writes the run
// with the active transaction policy after.
func AbortImport(
	ctx context.Context,
	mutableState MutableState,
	taskRefresher MutableStateTaskRefresher,
	details []byte,
) (persistence.UpdateWorkflowMode, error) {
	executionInfo := mutableState.GetExecutionInfo()
	state, closeStatus := mutableState.GetWorkflowStateCloseStatus()
	if !executionInfo.ImportInProgress || state != persistence.WorkflowStatePreparing {
		return 0, &types.InternalServiceError{Message: "workflow is not the current run of an import in progress"}
	}

	// the history has the close event, so the import ends with the imported close status
	if closeStatus != persistence.WorkflowCloseStatusNone {
		return EndImport(ctx, mutableState, taskRefresher)
	}

	// The history has no close event, so close the run with a terminate event. The terminate event needs
	// a running workflow. The flag is clear after EndPreparing, so the terminate event generates the close tasks.
	if err := EndPreparing(mutableState); err != nil {
		return 0, err
	}
	if err := TerminateWorkflow(
		mutableState,
		mutableState.GetNextEventID(),
		ImportAbortedReason,
		details,
		ImportIdentity,
	); err != nil {
		return 0, err
	}

	mutableState.AddWorkflowPreparingEndedTask()
	return persistence.UpdateWorkflowModeUpdateCurrent, nil
}

// scheduleDecisionAfterImport schedules a decision for a run that is open after the import, so that a
// worker of this cluster continues the workflow.
func scheduleDecisionAfterImport(ctx context.Context, mutableState MutableState) error {
	if !mutableState.IsWorkflowExecutionRunning() || mutableState.HasPendingDecision() {
		return nil
	}
	// the first decision has a backoff, so the task refresh already created the backoff timer
	if !mutableState.HasProcessedOrPendingDecision() {
		startEvent, err := mutableState.GetStartEvent(ctx)
		if err != nil {
			return err
		}
		if startEvent.GetWorkflowExecutionStartedEventAttributes().GetFirstDecisionTaskBackoffSeconds() > 0 {
			return nil
		}
	}
	return ScheduleDecision(mutableState)
}
