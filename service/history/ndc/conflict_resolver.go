// Copyright (c) 2019 Uber Technologies, Inc.
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in
// all copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
// THE SOFTWARE.

//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination conflict_resolver_mock.go

package ndc

import (
	ctx "context"

	"github.com/pborman/uuid"

	"github.com/uber/cadence/common/definition"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/execution"
	"github.com/uber/cadence/service/history/shard"
)

type (
	conflictResolver interface {
		prepareMutableState(
			ctx ctx.Context,
			branchIndex int,
			incomingVersion int64,
		) (execution.MutableState, bool, error)
	}

	conflictResolverImpl struct {
		shard          shard.Context
		stateRebuilder execution.StateRebuilder

		context      execution.Context
		mutableState execution.MutableState
		logger       log.Logger
	}
)

var _ conflictResolver = (*conflictResolverImpl)(nil)

func newConflictResolver(
	shard shard.Context,
	context execution.Context,
	mutableState execution.MutableState,
	logger log.Logger,
) conflictResolver {

	return &conflictResolverImpl{
		shard:          shard,
		stateRebuilder: execution.NewStateRebuilder(shard, logger),

		context:      context,
		mutableState: mutableState,
		logger:       logger,
	}
}

func (r *conflictResolverImpl) prepareMutableState(
	ctx ctx.Context,
	branchIndex int,
	incomingVersion int64,
) (execution.MutableState, bool, error) {

	versionHistories := r.mutableState.GetVersionHistories()
	if versionHistories == nil {
		return nil, false, execution.ErrMissingVersionHistories
	}
	currentVersionHistoryIndex := versionHistories.GetCurrentVersionHistoryIndex()

	// replication task to be applied to current branch
	if branchIndex == currentVersionHistoryIndex {
		return r.mutableState, false, nil
	}

	currentVersionHistory, err := versionHistories.GetVersionHistory(currentVersionHistoryIndex)
	if err != nil {
		return nil, false, err
	}
	currentLastItem, err := currentVersionHistory.GetLastItem()
	if err != nil {
		return nil, false, err
	}

	// mutable state does not need rebuild
	if incomingVersion < currentLastItem.Version {
		return r.mutableState, false, nil
	}

	if incomingVersion == currentLastItem.Version {
		return nil, false, &types.BadRequestError{
			Message: "nDCConflictResolver encounter replication task version == current branch last write version",
		}
	}

	// task.getVersion() > currentLastItem
	// incoming replication task, after application, will become the current branch
	// (because higher version wins), we need to rebuild the mutable state for that
	rebuiltMutableState, err := r.rebuild(ctx, branchIndex, uuid.New())
	if err != nil {
		return nil, false, err
	}
	return rebuiltMutableState, true, nil
}

func (r *conflictResolverImpl) rebuild(
	ctx ctx.Context,
	branchIndex int,
	requestID string,
) (execution.MutableState, error) {

	versionHistories := r.mutableState.GetVersionHistories()
	if versionHistories == nil {
		return nil, execution.ErrMissingVersionHistories
	}
	replayVersionHistory, err := versionHistories.GetVersionHistory(branchIndex)
	if err != nil {
		return nil, err
	}
	lastItem, err := replayVersionHistory.GetLastItem()
	if err != nil {
		return nil, err
	}

	executionInfo := r.mutableState.GetExecutionInfo()
	workflowIdentifier := definition.NewWorkflowIdentifier(
		executionInfo.DomainID,
		executionInfo.WorkflowID,
		executionInfo.RunID,
	)

	rebuildMutableState, rebuiltHistorySize, err := r.stateRebuilder.Rebuild(
		ctx,
		executionInfo.StartTimestamp,
		workflowIdentifier,
		replayVersionHistory.GetBranchToken(),
		lastItem.EventID,
		lastItem.Version,
		workflowIdentifier,
		func() ([]byte, error) { return replayVersionHistory.GetBranchToken(), nil },
		requestID,
	)
	if err != nil {
		return nil, err
	}

	// after rebuilt verification
	rebuildVersionHistories := rebuildMutableState.GetVersionHistories()
	if rebuildVersionHistories == nil {
		return nil, execution.ErrMissingVersionHistories
	}
	rebuildVersionHistory, err := rebuildVersionHistories.GetCurrentVersionHistory()
	if err != nil {
		return nil, err
	}

	if !rebuildVersionHistory.Equals(replayVersionHistory) {
		return nil, &types.InternalServiceError{
			Message: "nDCConflictResolver encounter mismatch version history after rebuild",
		}
	}

	// set the current branch index to target branch index
	// set the version history back
	//
	// caller can use the IsRebuilt function in VersionHistories
	// telling whether mutable state is rebuilt, before apply new history events
	if err := versionHistories.SetCurrentVersionHistoryIndex(branchIndex); err != nil {
		return nil, err
	}
	if err = rebuildMutableState.SetVersionHistories(versionHistories); err != nil {
		return nil, err
	}
	// set the update condition from original mutable state
	rebuildMutableState.SetUpdateCondition(r.mutableState.GetUpdateCondition())

	// The replay does not set the import fields or the import state (Preparing or Zombie), and the
	// rebuild refreshes tasks from the replayed state, which is Running or Completed. An import in
	// progress has no tasks until the import ends, so the refreshed tasks are removed. The close
	// status comes from the replay, because the new current branch may not have the close event.
	if executionInfo.ImportInProgress {
		rebuildMutableState.DeleteTransferTasks()
		rebuildMutableState.DeleteTimerTasks()
		rebuildMutableState.DeleteVisibilityTasks()
		rebuildInfo := rebuildMutableState.GetExecutionInfo()
		rebuildInfo.ImportSourceExecution = executionInfo.ImportSourceExecution
		rebuildInfo.ImportTimestamp = executionInfo.ImportTimestamp
		rebuildInfo.ImportInProgress = executionInfo.ImportInProgress
		rebuildInfo.State = executionInfo.State
	}

	r.context.Clear()
	r.context.SetHistorySize(rebuiltHistorySize)
	return rebuildMutableState, nil
}
