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
	return mutableState.IsWorkflowExecutionRunning() ||
		mutableState.GetExecutionInfo().State == persistence.WorkflowStatePreparing
}

// ImportReferenceReason tells why the imported run cannot continue without the source cluster.
type ImportReferenceReason string

const (
	ImportReferenceParent               ImportReferenceReason = "the workflow has a parent workflow"
	ImportReferencePendingChild         ImportReferenceReason = "the workflow has pending child workflows"
	ImportReferencePendingSignal        ImportReferenceReason = "the workflow has pending signals to external workflows"
	ImportReferencePendingCancelRequest ImportReferenceReason = "the workflow has pending cancel requests to external workflows"
	ImportReferenceSemaphoreToken       ImportReferenceReason = "the workflow holds semaphore tokens"
)

// RefersToWorkflowsOnSourceCluster returns true, and the reason, when the imported run has a parent, or has
// pending child workflows, signals or cancel requests that the source run started. These workflows are on the
// source cluster, so the imported run cannot wait for them or send results to them. A semaphore token that the
// source run holds is also refused, because Matching on the source cluster granted it.
//
// TODO: write SemaphoreTokenLost for each held token, as reset does, so that the imported run can acquire a token
// again in this cluster. It needs a new import cause in the IDL.
func RefersToWorkflowsOnSourceCluster(mutableState MutableState, importLastEventID int64) (bool, ImportReferenceReason) {
	if mutableState.HasParentExecution() {
		return true, ImportReferenceParent
	}
	for _, child := range mutableState.GetPendingChildExecutionInfos() {
		if child.InitiatedID <= importLastEventID {
			return true, ImportReferencePendingChild
		}
	}
	for _, signal := range mutableState.GetPendingSignalExternalInfos() {
		if signal.InitiatedID <= importLastEventID {
			return true, ImportReferencePendingSignal
		}
	}
	for _, cancel := range mutableState.GetPendingRequestCancelExternalInfos() {
		if cancel.InitiatedID <= importLastEventID {
			return true, ImportReferencePendingCancelRequest
		}
	}
	for _, semaphore := range mutableState.GetPendingSemaphoreInfos() {
		if semaphore.HasToken() && semaphore.InitiatedID <= importLastEventID {
			return true, ImportReferenceSemaphoreToken
		}
	}
	return false, ""
}

// IsImportAbortEvent returns true when the event is the terminate event that aborts an import.
func IsImportAbortEvent(event *types.HistoryEvent) bool {
	// a client can also send the import identity, so ImportHasCloseEvent also checks the event ID
	return event.GetEventType() == types.EventTypeWorkflowExecutionTerminated &&
		event.GetWorkflowExecutionTerminatedEventAttributes().GetIdentity() == ImportIdentity
}

// ImportHasCloseEvent returns true when the close event is part of the import, either as the last
// imported event or as the abort event. The result comes only from the history, so it is the same on
// every cluster.
func ImportHasCloseEvent(
	startEvent *types.HistoryEvent,
	closeEvent *types.HistoryEvent,
	runID string,
) bool {
	startAttributes := startEvent.GetWorkflowExecutionStartedEventAttributes()
	if !IsImportedRun(startAttributes, runID) {
		return false
	}

	// the ID of the last event in the source history, which the import plans to write
	plannedLastEventID := startAttributes.GetImportLastEventID()

	if !IsImportAbortEvent(closeEvent) {
		// the import was not aborted, so a close event in the import must be the last planned event
		return closeEvent.ID == plannedLastEventID
	}

	// The import was aborted. It can stop before it writes all the planned events. The abort event comes right
	// after the last written event, or after the DecisionTaskFailed event when the terminate fails a started
	// decision. So the abort event ID is at most plannedLastEventID + 2.
	// A client terminate cannot use the import identity, so it is never taken as the abort.
	return closeEvent.ID <= plannedLastEventID+2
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
		if closeStatus != persistence.WorkflowCloseStatusNone {
			return mutableState.UpdateWorkflowStateCloseStatus(persistence.WorkflowStateCompleted, closeStatus)
		}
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

	// while the import is in progress, it generates only visibility and replication tasks,
	// so generate all the other tasks of the run now
	if err := taskRefresher.RefreshTasks(ctx, mutableState.GetExecutionInfo().StartTimestamp, mutableState); err != nil {
		return 0, err
	}

	if err := scheduleDecisionAfterImport(ctx, mutableState); err != nil {
		return 0, err
	}

	mutableState.AddWorkflowPreparingEndedReplicationTask()
	return updateMode, nil
}

// AbortImport ends an import in progress on the active cluster before the import is complete, and
// returns the update mode of the write.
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

	// The history has no close event, so close the run with a terminate event. EndPreparing must come first
	// for two reasons. It sets an open state, Created or Running, which the terminate event needs. It also clears
	// ImportInProgress, so the terminate event generates the close tasks.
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

	mutableState.AddWorkflowPreparingEndedReplicationTask()
	return persistence.UpdateWorkflowModeUpdateCurrent, nil
}

// scheduleDecisionAfterImport schedules a decision for a run that is open after the import, so that the
// workflow can continue its progress.
func scheduleDecisionAfterImport(ctx context.Context, mutableState MutableState) error {
	if !mutableState.IsWorkflowExecutionRunning() || mutableState.HasPendingDecision() {
		return nil
	}
	if !mutableState.HasProcessedOrPendingDecision() {
		startEvent, err := mutableState.GetStartEvent(ctx)
		if err != nil {
			return err
		}
		if startEvent.GetWorkflowExecutionStartedEventAttributes().GetFirstDecisionTaskBackoffSeconds() > 0 {
			// the first decision has a backoff, so the task refresh already created the backoff timer
			return nil
		}
	}
	return ScheduleDecision(mutableState)
}
