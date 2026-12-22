package api

import (
	"context"

	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/frontend/validate"
)

// ImportWorkflowExecution writes one page of an exported history into a new run of the domain. The history
// service checks the history batches, the page token and the start parameters.
func (wh *WorkflowHandler) ImportWorkflowExecution(
	ctx context.Context,
	request *types.ImportWorkflowExecutionRequest,
) (*types.ImportWorkflowExecutionResponse, error) {
	if wh.isShuttingDown() {
		return nil, validate.ErrShuttingDown
	}
	if request == nil {
		return nil, validate.ErrRequestNotSet
	}
	if request.GetDomain() == "" {
		return nil, validate.ErrDomainNotSet
	}
	// the history service routes the request to a shard by the workflow ID
	if request.GetWorkflowID() == "" {
		return nil, validate.ErrWorkflowIDNotSet
	}

	domainID, err := wh.GetDomainCache().GetDomainID(request.GetDomain())
	if err != nil {
		return nil, err
	}

	resp, err := wh.GetHistoryClient().ImportWorkflowExecution(ctx, &types.HistoryImportWorkflowExecutionRequest{
		DomainUUID: domainID,
		Request:    request,
	})
	if err != nil {
		return nil, wh.normalizeVersionedErrors(ctx, err)
	}
	return resp, nil
}

// CompleteImportWorkflowExecution ends the import of the run in the page token, after the run has all the
// events of the exported history.
func (wh *WorkflowHandler) CompleteImportWorkflowExecution(
	ctx context.Context,
	request *types.CompleteImportWorkflowExecutionRequest,
) (*types.CompleteImportWorkflowExecutionResponse, error) {
	if wh.isShuttingDown() {
		return nil, validate.ErrShuttingDown
	}
	if request == nil {
		return nil, validate.ErrRequestNotSet
	}
	if request.GetDomain() == "" {
		return nil, validate.ErrDomainNotSet
	}
	// the history service routes the request to a shard by the workflow ID
	if request.GetWorkflowID() == "" {
		return nil, validate.ErrWorkflowIDNotSet
	}

	domainID, err := wh.GetDomainCache().GetDomainID(request.GetDomain())
	if err != nil {
		return nil, err
	}

	resp, err := wh.GetHistoryClient().CompleteImportWorkflowExecution(ctx, &types.HistoryCompleteImportWorkflowExecutionRequest{
		DomainUUID: domainID,
		Request:    request,
	})
	if err != nil {
		return nil, wh.normalizeVersionedErrors(ctx, err)
	}
	return resp, nil
}
