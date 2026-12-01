package execution

import (
	"time"

	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
)

// IsImportedRun returns true when the run is the imported run. A reset run is not an imported run.
// It copies the start event, but its run ID is not the original execution run ID that the import sets.
func IsImportedRun(
	startAttributes *types.WorkflowExecutionStartedEventAttributes,
	runID string,
) bool {
	return startAttributes.GetImportSourceExecution() != nil &&
		startAttributes.OriginalExecutionRunID == runID
}

// SetImportInProgress marks the mutable state of an imported run as an import in progress, and
// copies the import fields from the start event. The state builder cannot mark it, because the end
// of an import is not an event. An import in progress and a finished import have the same history.
// The caller marks the run when it creates the imported run.
func SetImportInProgress(
	mutableState MutableState,
	startAttributes *types.WorkflowExecutionStartedEventAttributes,
) {
	executionInfo := mutableState.GetExecutionInfo()
	executionInfo.State = persistence.WorkflowStatePreparing
	executionInfo.ImportSourceExecution = startAttributes.GetImportSourceExecution()
	executionInfo.ImportTimestamp = time.Unix(0, startAttributes.GetImportTimestamp())
	executionInfo.ImportInProgress = true
}

// IsRunningOrImporting returns true when the workflow is running or is an import in progress.
// Conflict resolution handles an import in progress like a running workflow, because it is the
// current run of its workflow ID and its history is not complete.
func IsRunningOrImporting(mutableState MutableState) bool {
	return mutableState.IsWorkflowExecutionRunning() ||
		mutableState.GetExecutionInfo().State == persistence.WorkflowStatePreparing
}
