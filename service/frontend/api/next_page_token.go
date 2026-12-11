package api

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/frontend/validate"
)

// checkNextPageTokenBranch checks that the branch token of a NextPageToken is a branch of the
// workflow execution in the domain. The NextPageToken comes from the client, and history is read
// by branch only, so a branch token that is not checked lets a caller read the history of any
// workflow.
func (wh *WorkflowHandler) checkNextPageTokenBranch(
	ctx context.Context,
	domainID string,
	execution *types.WorkflowExecution,
	branchToken []byte,
) error {
	if len(branchToken) == 0 {
		return validate.ErrInvalidNextPageToken
	}
	resp, err := wh.GetHistoryClient().GetMutableState(ctx, &types.GetMutableStateRequest{
		DomainUUID: domainID,
		Execution:  execution,
	})
	if err != nil {
		return err
	}
	// The current branch can change between two pages, so the token can have any branch of the
	// execution.
	var versionHistories []*types.VersionHistory
	if resp.GetVersionHistories() != nil {
		versionHistories = resp.GetVersionHistories().Histories
	}
	for _, versionHistory := range versionHistories {
		if versionHistory != nil && bytes.Equal(versionHistory.BranchToken, branchToken) {
			return nil
		}
	}
	return validate.ErrNextPageTokenBranchMismatch
}

// validateExportNextPageToken reads the NextPageToken of an ExportWorkflowExecution request and
// checks that it belongs to the request. The shard and the domain name of the returned token are
// from the request, not from the client.
func (wh *WorkflowHandler) validateExportNextPageToken(
	ctx context.Context,
	request *types.ExportWorkflowExecutionRequest,
	domainID string,
) (*exportContinuationToken, error) {
	token := &exportContinuationToken{}
	if err := json.Unmarshal(request.GetNextPageToken(), token); err != nil {
		return nil, validate.ErrInvalidNextPageToken
	}
	if token.DomainID != domainID {
		return nil, validate.ErrNextPageTokenDomainMismatch
	}
	if token.ClusterName != wh.GetClusterMetadata().GetCurrentClusterName() {
		return nil, errExportTokenFromOtherCluster
	}
	if token.Execution.GetWorkflowID() != request.GetWorkflowExecution().GetWorkflowID() {
		return nil, validate.ErrNextPageTokenWorkflowIDMismatch
	}
	if request.GetWorkflowExecution().GetRunID() != "" && request.GetWorkflowExecution().GetRunID() != token.Execution.GetRunID() {
		return nil, validate.ErrNextPageTokenRunIDMismatch
	}
	if err := wh.checkNextPageTokenBranch(ctx, domainID, token.Execution, token.BranchToken); err != nil {
		return nil, err
	}
	token.ShardID = common.WorkflowIDToHistoryShard(token.Execution.GetWorkflowID(), wh.config.NumHistoryShards)
	token.DomainName = request.GetDomain()
	return token, nil
}

// validateHistoryNextPageToken reads the NextPageToken of a GetWorkflowExecutionHistory request
// and checks that it belongs to the request.
func (wh *WorkflowHandler) validateHistoryNextPageToken(
	ctx context.Context,
	request *types.GetWorkflowExecutionHistoryRequest,
	domainID string,
) (*getHistoryContinuationToken, error) {
	token, err := deserializeHistoryToken(request.NextPageToken)
	if err != nil {
		return nil, validate.ErrInvalidNextPageToken
	}
	execution := request.GetWorkflowExecution()
	if execution.GetRunID() != "" && execution.GetRunID() != token.RunID {
		return nil, validate.ErrNextPageTokenRunIDMismatch
	}
	if token.isWaitingForNewEvents(request.GetWaitForNewEvent()) {
		// The handler asks the history service for the new events, and the history service gives
		// the branch token for the page, so the branch token of the client is not read.
		return token, nil
	}
	tokenExecution := &types.WorkflowExecution{WorkflowID: execution.GetWorkflowID(), RunID: token.RunID}
	if err := wh.checkNextPageTokenBranch(ctx, domainID, tokenExecution, token.BranchToken); err != nil {
		return nil, err
	}
	return token, nil
}

// isWaitingForNewEvents returns true when the token is at the end of the history of a running workflow
// and the request is a long poll. The handler then asks the history service for the new events.
func (t *getHistoryContinuationToken) isWaitingForNewEvents(isLongPoll bool) bool {
	return len(t.PersistenceToken) == 0 && isLongPoll && t.IsWorkflowRunning
}
