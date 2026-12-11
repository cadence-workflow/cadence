package api

import (
	"bytes"
	"context"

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
