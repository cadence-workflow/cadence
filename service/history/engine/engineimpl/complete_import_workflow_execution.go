package engineimpl

import (
	"context"
	"fmt"

	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/execution"
)

// CompleteImportWorkflowExecution ends an import after the client wrote all the pages. The run becomes a
// normal run with the state of its history. An open run is terminated and the request fails when the run has
// a parent, pending child workflows, pending signals or cancel requests to external workflows, or a history
// over the count or size limit of the domain.
func (e *historyEngineImpl) CompleteImportWorkflowExecution(
	ctx context.Context,
	request *types.HistoryCompleteImportWorkflowExecutionRequest,
) (_ *types.CompleteImportWorkflowExecutionResponse, retError error) {
	completeRequest := request.GetRequest()
	if completeRequest.GetWorkflowID() == "" {
		return nil, errImportWorkflowIDNotSet
	}
	token, err := deserializeImportPageToken(completeRequest.GetPageToken(), request.GetDomainUUID(), completeRequest.GetWorkflowID())
	if err != nil {
		return nil, err
	}

	importExecution := types.WorkflowExecution{
		WorkflowID: completeRequest.GetWorkflowID(),
		RunID:      token.RunID,
	}
	domainEntry, err := e.getActiveDomainByWorkflow(ctx, token.DomainID, importExecution.GetWorkflowID(), importExecution.GetRunID())
	if err != nil {
		return nil, err
	}

	wfContext, release, err := e.executionCache.GetOrCreateWorkflowExecution(ctx, token.DomainID, importExecution)
	if err != nil {
		return nil, err
	}
	defer func() { release(retError) }()

	mutableState, err := wfContext.LoadWorkflowExecution(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateImportRun(mutableState, token.SourceExecution); err != nil {
		return nil, err
	}

	response := &types.CompleteImportWorkflowExecutionResponse{
		Execution: &importExecution,
	}
	if mutableState.GetExecutionInfo().State != persistence.WorkflowStatePreparing {
		aborted, err := isImportAborted(ctx, mutableState, token.NextExpectedEventID, nil)
		if err != nil {
			return nil, err
		}
		if aborted {
			return nil, errImportAborted
		}
		// the import is complete, and the client sent the request again
		return response, nil
	}

	startEvent, err := mutableState.GetStartEvent(ctx)
	if err != nil {
		return nil, err
	}
	importLastEventID := startEvent.GetWorkflowExecutionStartedEventAttributes().GetImportLastEventID()
	if mutableState.GetNextEventID() != importLastEventID+1 {
		return nil, errImportNotComplete
	}

	var updateMode persistence.UpdateWorkflowMode
	canContinue := true
	var refusalReason string
	if mutableState.GetExecutionInfo().CloseStatus == persistence.WorkflowCloseStatusNone {
		canContinue, refusalReason = e.canContinueImportedRun(wfContext, mutableState, importLastEventID, domainEntry.GetInfo().Name)
	}
	var resultErr error
	if !canContinue {
		updateMode, err = execution.AbortImport(ctx, mutableState, e.newTaskRefresher(), []byte(refusalReason))
		// the abort is written, and the client gets the reason as an error
		response = nil
		resultErr = &types.BadRequestError{Message: "The import is aborted, because " + refusalReason + "."}
	} else {
		updateMode, err = execution.EndImport(ctx, mutableState, e.newTaskRefresher())
	}
	if err != nil {
		return nil, err
	}

	if err := wfContext.UpdateWorkflowExecutionWithNew(
		ctx,
		e.timeSource.Now(),
		updateMode,
		nil,
		nil,
		execution.TransactionPolicyActive,
		nil,
		persistence.CreateWorkflowRequestModeNew,
	); err != nil {
		return nil, err
	}
	return response, resultErr
}

// canContinueImportedRun returns true when the open imported run can continue in this domain. When it returns
// false, it also returns the reason. The run must not refer to workflows on the source cluster, and it must be
// in the history limits of the domain, else its next decision fails.
func (e *historyEngineImpl) canContinueImportedRun(
	wfContext execution.Context,
	mutableState execution.MutableState,
	importLastEventID int64,
	domainName string,
) (bool, string) {
	if refers, reason := execution.RefersToWorkflowsOnSourceCluster(mutableState, importLastEventID); refers {
		return false, string(reason)
	}

	historyCount := mutableState.GetNextEventID() - 1
	if limit := int64(e.config.HistoryCountLimitError(domainName)); historyCount > limit {
		return false, fmt.Sprintf("the history has %v events and the limit of the domain is %v", historyCount, limit)
	}
	historySize := wfContext.GetHistorySize()
	if limit := int64(e.config.HistorySizeLimitError(domainName)); historySize > limit {
		return false, fmt.Sprintf("the history has %v bytes and the limit of the domain is %v", historySize, limit)
	}
	return true, ""
}
