// Copyright (c) 2020 Uber Technologies, Inc.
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

package task

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/uber/cadence/client/history"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/ndc"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/execution"
	"github.com/uber/cadence/service/history/shard"
	"github.com/uber/cadence/service/history/simulation"
	"github.com/uber/cadence/service/worker/archiver"
)

type (
	transferStandbyTaskExecutor struct {
		*transferTaskExecutorBase

		clusterName            string
		historyClient          history.Client
		historyResender        ndc.HistoryResender
		getRemoteClusterNameFn func(context.Context, persistence.Task) (string, error)
		dlqWriter              TaskDLQWriter
	}

	// childCompletionInfo has the data that the close task of a child uses to check if the parent has the child
	// completion event
	childCompletionInfo struct {
		parentDomainID   string
		parentWorkflowID string
		parentRunID      string
		initiatedID      int64
		childWorkflowID  string
		childRunID       string
		childFirstRunID  string
		childDomainID    string
		childDomainName  string
		childStartTime   time.Time
		childRetention   time.Duration
		parentRetention  time.Duration
	}
)

// NewTransferStandbyTaskExecutor creates a new task executor for standby transfer task
func NewTransferStandbyTaskExecutor(
	shard shard.Context,
	archiverClient archiver.Client,
	executionCache execution.Cache,
	historyResender ndc.HistoryResender,
	logger log.Logger,
	clusterName string,
	config *config.Config,
	dlqWriter TaskDLQWriter,
) Executor {
	return &transferStandbyTaskExecutor{
		transferTaskExecutorBase: newTransferTaskExecutorBase(
			shard,
			archiverClient,
			executionCache,
			logger,
			config,
			dlqWriter,
		),
		clusterName:     clusterName,
		historyClient:   shard.GetService().GetHistoryClient(),
		historyResender: historyResender,
		getRemoteClusterNameFn: func(ctx context.Context, taskInfo persistence.Task) (string, error) {
			if shard.GetConfig().EnableTransferQueueV2(shard.GetShardID()) {
				return getRemoteClusterName(ctx, shard.GetClusterMetadata().GetCurrentClusterName(), shard.GetActiveClusterManager(), taskInfo)
			}
			return clusterName, nil
		},
		dlqWriter: dlqWriter,
	}
}

func (t *transferStandbyTaskExecutor) Execute(task Task) (ExecuteResponse, error) {
	simulation.LogEvents(simulation.E{
		EventName:  simulation.EventNameExecuteHistoryTask,
		Host:       t.shard.GetConfig().HostName,
		ShardID:    t.shard.GetShardID(),
		DomainID:   task.GetDomainID(),
		WorkflowID: task.GetWorkflowID(),
		RunID:      task.GetRunID(),
		Payload: map[string]any{
			"task_category": persistence.HistoryTaskCategoryTransfer.Name(),
			"task_type":     task.GetTaskType(),
			"task_key":      task.GetTaskKey(),
		},
	})
	scope := getOrCreateDomainTaggedScope(t.shard, GetTransferTaskMetricsScope(task.GetTaskType(), false), task.GetDomainID(), t.logger)
	executeResponse := ExecuteResponse{
		Scope:        scope,
		IsActiveTask: false,
	}
	ctx, cancel := context.WithTimeout(context.Background(), taskDefaultTimeout)
	defer cancel()

	switch transferTask := task.GetInfo().(type) {
	case *persistence.ActivityTask:
		return executeResponse, t.processActivityTask(ctx, transferTask)
	case *persistence.DecisionTask:
		return executeResponse, t.processDecisionTask(ctx, transferTask)
	case *persistence.CloseExecutionTask:
		return executeResponse, t.processCloseExecution(ctx, transferTask, true)
	case *persistence.RecordWorkflowClosedTask:
		// the active task only records the visibility, it does not reply to the parent
		return executeResponse, t.processCloseExecution(ctx, &persistence.CloseExecutionTask{
			WorkflowIdentifier: transferTask.WorkflowIdentifier,
			TaskData:           transferTask.TaskData,
		}, false)
	case *persistence.RecordChildExecutionCompletedTask:
		// no action needed for standby
		// check the comment in t.processCloseExecution()
		return executeResponse, nil
	case *persistence.CancelExecutionTask:
		return executeResponse, t.processCancelExecution(ctx, transferTask)
	case *persistence.SignalExecutionTask:
		return executeResponse, t.processSignalExecution(ctx, transferTask)
	case *persistence.StartChildExecutionTask:
		return executeResponse, t.processStartChildExecution(ctx, transferTask)
	case *persistence.RecordWorkflowStartedTask:
		return executeResponse, t.processRecordWorkflowStarted(ctx, transferTask)
	case *persistence.ResetWorkflowTask:
		// no reset needed for standby
		// TODO: add error logs
		return executeResponse, nil
	case *persistence.UpsertWorkflowSearchAttributesTask:
		return executeResponse, t.processUpsertWorkflowSearchAttributes(ctx, transferTask)
	case *persistence.AcquireSemaphoreTask:
		return executeResponse, t.processAcquireSemaphore(ctx, transferTask)
	case *persistence.ReleaseSemaphoreTask:
		// no action needed for standby: tokens are regional, and a standby acquired none here.
		// A token left in this region by a run that was active here before a failover is freed
		// by reconciliation.
		return executeResponse, nil
	default:
		return executeResponse, errUnknownTransferTask
	}
}

// Empty func for now
func (t *transferStandbyTaskExecutor) Stop() {}

func (t *transferStandbyTaskExecutor) processActivityTask(
	ctx context.Context,
	transferTask *persistence.ActivityTask,
) error {

	processTaskIfClosed := false
	actionFn := func(ctx context.Context, wfContext execution.Context, mutableState execution.MutableState) (interface{}, error) {

		activityInfo, ok := mutableState.GetActivityInfo(transferTask.ScheduleID)
		if !ok {
			return nil, nil
		}

		ok, err := verifyTaskVersion(t.shard, t.logger, transferTask.DomainID, activityInfo.Version, transferTask.Version, transferTask)
		if err != nil || !ok {
			return nil, err
		}

		taskList := types.TaskList{
			Name: activityInfo.TaskList,
			Kind: activityInfo.TaskListKind.Ptr(),
		}
		if taskList.Name == "" {
			taskList.Name = transferTask.TaskList
		}

		if activityInfo.StartedID == constants.EmptyEventID {
			for _, semaphoreInfo := range mutableState.GetPendingSemaphoreInfos() {
				// The active cluster holds the activity back until the semaphore gets a new token. Pushing it
				// here would let it start without a token after a failover. When the grant event replicates,
				// applying it adds a new task here.
				if semaphoreInfo.InitiatedID <= activityInfo.ScheduleID && !semaphoreInfo.HasToken() {
					return nil, nil
				}
			}
			return newPushActivityToMatchingInfo(
				activityInfo.ScheduleToStartTimeout,
				taskList,
				mutableState.GetExecutionInfo().PartitionConfig,
			), nil
		}

		return nil, nil
	}

	return t.processTransfer(
		ctx,
		processTaskIfClosed,
		transferTask,
		transferTask.ScheduleID,
		actionFn,
		getStandbyPostActionFn(
			t.logger,
			transferTask,
			t.getCurrentTime,
			t.config.StandbyTaskMissingEventsResendDelay(),
			t.config.StandbyTaskMissingEventsDiscardDelay(),
			t.pushActivity,
			t.pushActivity,
		),
	)
}

func (t *transferStandbyTaskExecutor) processDecisionTask(
	ctx context.Context,
	transferTask *persistence.DecisionTask,
) error {

	processTaskIfClosed := false
	actionFn := func(ctx context.Context, wfContext execution.Context, mutableState execution.MutableState) (interface{}, error) {

		decisionInfo, ok := mutableState.GetDecisionInfo(transferTask.ScheduleID)
		if !ok {
			return nil, nil
		}

		executionInfo := mutableState.GetExecutionInfo()
		workflowTimeout := executionInfo.WorkflowTimeout
		decisionTimeout := min(workflowTimeout, constants.MaxTaskTimeout)
		if executionInfo.TaskList != transferTask.TaskList {
			// Experimental: try to push sticky task as regular task with sticky timeout as TTL.
			// workflow might be sticky before namespace become standby
			// there shall already be a schedule_to_start timer created
			decisionTimeout = executionInfo.StickyScheduleToStartTimeout
		}

		ok, err := verifyTaskVersion(t.shard, t.logger, transferTask.DomainID, decisionInfo.Version, transferTask.Version, transferTask)
		if err != nil || !ok {
			return nil, err
		}

		if decisionInfo.StartedID == constants.EmptyEventID {
			return newPushDecisionToMatchingInfo(
				decisionTimeout,
				types.TaskList{Name: executionInfo.TaskList, Kind: executionInfo.TaskListKind.Ptr()}, // at standby, always use non-sticky tasklist
				mutableState.GetExecutionInfo().PartitionConfig,
			), nil
		}

		return nil, nil
	}

	return t.processTransfer(
		ctx,
		processTaskIfClosed,
		transferTask,
		transferTask.ScheduleID,
		actionFn,
		getStandbyPostActionFn(
			t.logger,
			transferTask,
			t.getCurrentTime,
			t.config.StandbyTaskMissingEventsResendDelay(),
			t.config.StandbyTaskMissingEventsDiscardDelay(),
			t.pushDecision,
			t.pushDecision,
		),
	)
}

func (t *transferStandbyTaskExecutor) processCloseExecution(
	ctx context.Context,
	transferTask *persistence.CloseExecutionTask,
	repliesToParent bool,
) error {

	if transferTask.SkipVisibility {
		domainName, err := t.shard.GetDomainCache().GetDomainName(transferTask.DomainID)
		if err != nil {
			return err
		}
		canWaitForParent := repliesToParent && t.config.EnableStandbyChildCompletionWait(domainName)
		if !canWaitForParent {
			// the visibility queue records the workflow close, and the task does not wait for the parent, so the task has
			// no work
			return nil
		}
	}

	processTaskIfClosed := true
	actionFn := func(ctx context.Context, wfContext execution.Context, mutableState execution.MutableState) (interface{}, error) {

		if mutableState.IsWorkflowExecutionRunning() {
			// this can happen if workflow is reset.
			return nil, nil
		}

		completionEvent, err := mutableState.GetCompletionEvent(ctx)
		if err != nil {
			return nil, err
		}

		lastWriteVersion, err := mutableState.GetLastWriteVersion()
		if err != nil {
			return nil, err
		}
		ok, err := verifyTaskVersion(t.shard, t.logger, transferTask.DomainID, lastWriteVersion, transferTask.Version, transferTask)
		if err != nil || !ok {
			return nil, err
		}

		domainEntry, err := t.shard.GetDomainCache().GetDomainByID(transferTask.DomainID)
		if err != nil {
			return nil, err
		}

		// with SkipVisibility, the visibility queue records the workflow close
		if !transferTask.SkipVisibility {
			record, err := t.newClosedVisibilityRecord(ctx, mutableState, domainEntry, completionEvent)
			if err != nil {
				return nil, err
			}
			// DO NOT REPLY TO PARENT
			// since event replication should be done by active cluster
			if err := t.recordWorkflowClosed(ctx, transferTask, record); err != nil {
				return nil, err
			}
		}

		executionInfo := mutableState.GetExecutionInfo()
		if !repliesToParent ||
			!t.config.EnableStandbyChildCompletionWait(domainEntry.GetInfo().Name) ||
			!mutableState.HasParentExecution() ||
			executionInfo.CloseStatus == persistence.WorkflowCloseStatusContinuedAsNew {
			return nil, nil
		}
		parentRetention, parentCanExistInCluster, err := t.getParentRetention(executionInfo)
		if err != nil || !parentCanExistInCluster {
			return nil, err
		}
		// the task waits until the parent has the completion, so it runs as active after a failover that comes before
		return &childCompletionInfo{
			parentDomainID:   executionInfo.ParentDomainID,
			parentWorkflowID: executionInfo.ParentWorkflowID,
			parentRunID:      executionInfo.ParentRunID,
			initiatedID:      executionInfo.InitiatedID,
			childWorkflowID:  executionInfo.WorkflowID,
			childRunID:       executionInfo.RunID,
			childFirstRunID:  executionInfo.FirstExecutionRunID,
			childDomainID:    transferTask.DomainID,
			childDomainName:  domainEntry.GetInfo().Name,
			childStartTime:   executionInfo.StartTimestamp,
			childRetention:   time.Duration(domainEntry.GetRetentionDays(executionInfo.WorkflowID)) * 24 * time.Hour,
			parentRetention:  parentRetention,
		}, nil
	}

	return t.processTransfer(
		ctx,
		processTaskIfClosed,
		transferTask,
		0,
		actionFn,
		t.waitForChildCompletion(
			getStandbyPostActionFn(
				t.logger,
				transferTask,
				t.getCurrentTime,
				t.config.StandbyTaskMissingEventsResendDelay(),
				t.config.StandbyTaskMissingEventsDiscardDelay(),
				standbyTaskPostActionNoOp,
				standbyTaskPostActionWriteToDLQ(t.dlqWriter, t.shard, t.config.HistoryTaskDLQMode),
			),
		),
	)
}

// waitForChildCompletion returns a post action that runs postActionFn while the parent on this cluster does not have the
// completion of the child
func (t *transferStandbyTaskExecutor) waitForChildCompletion(postActionFn standbyPostActionFn) standbyPostActionFn {
	return func(ctx context.Context, task persistence.Task, postActionInfo interface{}, logger log.Logger) error {
		if postActionInfo == nil {
			return nil
		}
		hasCompletion, err := t.parentHasChildCompletion(ctx, postActionInfo.(*childCompletionInfo))
		if err != nil {
			// run the post action as if the parent does not have the completion, so that a persistent error does not stop
			// the task from going to the DLQ or being discarded after the discard delay
			logger.Warn("Standby close task of a child can not check the parent for the child completion", tag.Error(err))
			return postActionFn(ctx, task, postActionInfo, logger)
		}
		if hasCompletion {
			return nil
		}
		return postActionFn(ctx, task, postActionInfo, logger)
	}
}

// getParentRetention returns the retention of the parent of the child. It returns false when the parent can not be on
// this cluster, because the domain of the parent is not replicated to it.
func (t *transferStandbyTaskExecutor) getParentRetention(executionInfo *persistence.WorkflowExecutionInfo) (time.Duration, bool, error) {
	parentDomainEntry, err := t.shard.GetDomainCache().GetDomainByID(executionInfo.ParentDomainID)
	var notExistsErr *types.EntityNotExistsError
	if errors.As(err, &notExistsErr) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	if !parentDomainEntry.IsGlobalDomain() || !parentDomainEntry.HasReplicationCluster(t.shard.GetClusterMetadata().GetCurrentClusterName()) {
		return 0, false, nil
	}
	return time.Duration(parentDomainEntry.GetRetentionDays(executionInfo.ParentWorkflowID)) * 24 * time.Hour, true, nil
}

// parentMayAlreadyBeDeleted returns true when retention could have already deleted the parent. The parent closes after
// the first run of the child chain starts, so retention can not delete the parent before that start time plus the
// retention of the parent domain.
func (t *transferStandbyTaskExecutor) parentMayAlreadyBeDeleted(ctx context.Context, info *childCompletionInfo) (bool, error) {
	now := t.shard.GetTimeSource().Now()
	// a run created before the first run ID was stored uses its own start time
	chainStartTime := info.childStartTime
	if info.childFirstRunID != "" && info.childFirstRunID != info.childRunID {
		// the start time of a run does not change, so the first run is read from the database without its lock
		resp, err := t.shard.GetWorkflowExecution(ctx, &persistence.GetWorkflowExecutionRequest{
			DomainID: info.childDomainID,
			Execution: types.WorkflowExecution{
				WorkflowID: info.childWorkflowID,
				RunID:      info.childFirstRunID,
			},
			DomainName: info.childDomainName,
		})
		var notExistsErr *types.EntityNotExistsError
		switch {
		case errors.As(err, &notExistsErr):
			// retention of the child domain deleted the first run, so the chain started at least one child retention
			// period ago. The chain also started before this run, so the earlier of the two times is used.
			if childRetentionStart := now.Add(-info.childRetention); childRetentionStart.Before(chainStartTime) {
				chainStartTime = childRetentionStart
			}
		case err != nil:
			return false, err
		default:
			chainStartTime = resp.State.ExecutionInfo.StartTimestamp
		}
	}
	return !now.Before(chainStartTime.Add(info.parentRetention)), nil
}

// parentHasChildCompletion returns true when the close task of the child can stop waiting. This is when the parent on
// this cluster has the child completion event, the parent is closed, the parent is treated as deleted, or the pending
// child of the parent is of another chain.
func (t *transferStandbyTaskExecutor) parentHasChildCompletion(ctx context.Context, info *childCompletionInfo) (bool, error) {
	parentDomainName, err := t.shard.GetDomainCache().GetDomainName(info.parentDomainID)
	if err != nil {
		return false, err
	}
	resp, err := t.historyClient.DescribeWorkflowExecution(ctx, &types.HistoryDescribeWorkflowExecutionRequest{
		DomainUUID: info.parentDomainID,
		Request: &types.DescribeWorkflowExecutionRequest{
			Domain: parentDomainName,
			Execution: &types.WorkflowExecution{
				WorkflowID: info.parentWorkflowID,
				RunID:      info.parentRunID,
			},
		},
	})
	var notExistsErr *types.EntityNotExistsError
	if errors.As(err, &notExistsErr) {
		parentMayAlreadyBeDeleted, err := t.parentMayAlreadyBeDeleted(ctx, info)
		if err != nil || !parentMayAlreadyBeDeleted {
			// retention can not have deleted the parent, so the parent is not on this cluster yet and gets the
			// completion later
			return false, err
		}
		// guard so that the task does not wait forever for a parent that is gone. With the history DLQ, the task goes
		// back to the queue again and again, so it never stops without this.
		t.logger.Warn("Standby CloseExecutionTask stops waiting for the parent because the parent is not found after its retention expired",
			tag.WorkflowDomainID(info.parentDomainID),
			tag.WorkflowID(info.parentWorkflowID),
			tag.WorkflowRunID(info.parentRunID),
			tag.WorkflowInitiatedID(info.initiatedID))
		return true, nil
	}
	if err != nil {
		return false, err
	}

	parentInfo := resp.GetWorkflowExecutionInfo()
	if parentInfo.CloseStatus != nil {
		return true, nil
	}
	// the parent does not have the initiated event yet, so it gets the completion later
	if parentInfo.HistoryLength < info.initiatedID {
		return false, nil
	}
	for _, child := range resp.PendingChildren {
		if child.InitiatedID != info.initiatedID || child.GetWorkflowID() != info.childWorkflowID {
			continue
		}
		// the task waits when the run ID is empty (the parent has the initiated event but not the started event yet), this
		// run, or the first run of this chain (the started event has the first run ID, and the last run of the chain sends
		// the completion). A run ID of another chain never gets the completion of this run, so the task does not wait.
		runID := child.GetRunID()
		if runID == "" || runID == info.childRunID || runID == info.childFirstRunID {
			return false, nil
		}
	}
	return true, nil
}

func (t *transferStandbyTaskExecutor) processCancelExecution(
	ctx context.Context,
	transferTask *persistence.CancelExecutionTask,
) error {

	processTaskIfClosed := false
	actionFn := func(ctx context.Context, wfContext execution.Context, mutableState execution.MutableState) (interface{}, error) {

		requestCancelInfo, ok := mutableState.GetRequestCancelInfo(transferTask.InitiatedID)
		if !ok {
			return nil, nil
		}

		ok, err := verifyTaskVersion(t.shard, t.logger, transferTask.DomainID, requestCancelInfo.Version, transferTask.Version, transferTask)
		if err != nil || !ok {
			return nil, err
		}

		return getHistoryResendInfo(mutableState)
	}

	return t.processTransfer(
		ctx,
		processTaskIfClosed,
		transferTask,
		transferTask.InitiatedID,
		actionFn,
		getStandbyPostActionFn(
			t.logger,
			transferTask,
			t.getCurrentTime,
			t.config.StandbyTaskMissingEventsResendDelay(),
			t.config.StandbyTaskMissingEventsDiscardDelay(),
			t.fetchHistoryFromRemote,
			standbyTaskPostActionWriteToDLQ(t.dlqWriter, t.shard, t.config.HistoryTaskDLQMode),
		),
	)
}

func (t *transferStandbyTaskExecutor) processSignalExecution(
	ctx context.Context,
	transferTask *persistence.SignalExecutionTask,
) error {

	processTaskIfClosed := false
	actionFn := func(ctx context.Context, wfContext execution.Context, mutableState execution.MutableState) (interface{}, error) {

		signalInfo, ok := mutableState.GetSignalInfo(transferTask.InitiatedID)
		if !ok {
			return nil, nil
		}

		ok, err := verifyTaskVersion(t.shard, t.logger, transferTask.DomainID, signalInfo.Version, transferTask.Version, transferTask)
		if err != nil || !ok {
			return nil, err
		}

		return getHistoryResendInfo(mutableState)
	}

	return t.processTransfer(
		ctx,
		processTaskIfClosed,
		transferTask,
		transferTask.InitiatedID,
		actionFn,
		getStandbyPostActionFn(
			t.logger,
			transferTask,
			t.getCurrentTime,
			t.config.StandbyTaskMissingEventsResendDelay(),
			t.config.StandbyTaskMissingEventsDiscardDelay(),
			t.fetchHistoryFromRemote,
			standbyTaskPostActionWriteToDLQ(t.dlqWriter, t.shard, t.config.HistoryTaskDLQMode),
		),
	)
}

func (t *transferStandbyTaskExecutor) processStartChildExecution(
	ctx context.Context,
	transferTask *persistence.StartChildExecutionTask,
) error {

	processTaskIfClosed := false
	actionFn := func(ctx context.Context, wfContext execution.Context, mutableState execution.MutableState) (interface{}, error) {

		childWorkflowInfo, ok := mutableState.GetChildExecutionInfo(transferTask.InitiatedID)
		if !ok {
			return nil, nil
		}

		ok, err := verifyTaskVersion(t.shard, t.logger, transferTask.DomainID, childWorkflowInfo.Version, transferTask.Version, transferTask)
		if err != nil || !ok {
			return nil, err
		}

		if childWorkflowInfo.StartedID != constants.EmptyEventID {
			return nil, nil
		}

		return getHistoryResendInfo(mutableState)
	}

	return t.processTransfer(
		ctx,
		processTaskIfClosed,
		transferTask,
		transferTask.InitiatedID,
		actionFn,
		getStandbyPostActionFn(
			t.logger,
			transferTask,
			t.getCurrentTime,
			t.config.StandbyTaskMissingEventsResendDelay(),
			t.config.StandbyTaskMissingEventsDiscardDelay(),
			t.fetchHistoryFromRemote,
			standbyTaskPostActionWriteToDLQ(t.dlqWriter, t.shard, t.config.HistoryTaskDLQMode),
		),
	)
}

// processAcquireSemaphore waits until replication shows the hold granted or gone. It gives up after
// the standby discard delay, so after a failover the acquire runs only if HistoryTaskDLQMode is enabled.
func (t *transferStandbyTaskExecutor) processAcquireSemaphore(
	ctx context.Context,
	transferTask *persistence.AcquireSemaphoreTask,
) error {

	processTaskIfClosed := false
	actionFn := func(ctx context.Context, wfContext execution.Context, mutableState execution.MutableState) (interface{}, error) {

		semaphoreInfo, ok := mutableState.GetSemaphoreInfo(transferTask.InitiatedID)
		if !ok {
			return nil, nil
		}

		ok, err := verifyTaskVersion(t.shard, t.logger, transferTask.DomainID, semaphoreInfo.Version, transferTask.Version, transferTask)
		if err != nil || !ok {
			return nil, err
		}

		if semaphoreInfo.HasToken() {
			return nil, nil
		}

		return getHistoryResendInfo(mutableState)
	}

	return t.processTransfer(
		ctx,
		processTaskIfClosed,
		transferTask,
		transferTask.InitiatedID,
		actionFn,
		getStandbyPostActionFn(
			t.logger,
			transferTask,
			t.getCurrentTime,
			t.config.StandbyTaskMissingEventsResendDelay(),
			t.config.StandbyTaskMissingEventsDiscardDelay(),
			t.fetchHistoryFromRemote,
			standbyTaskPostActionWriteToDLQ(t.dlqWriter, t.shard, t.config.HistoryTaskDLQMode),
		),
	)
}

func (t *transferStandbyTaskExecutor) processRecordWorkflowStarted(
	ctx context.Context,
	transferTask *persistence.RecordWorkflowStartedTask,
) error {

	processTaskIfClosed := false
	return t.processTransfer(
		ctx,
		processTaskIfClosed,
		transferTask,
		0,
		func(ctx context.Context, wfContext execution.Context, mutableState execution.MutableState) (interface{}, error) {
			return nil, t.processRecordWorkflowStartedOrUpsertHelper(ctx, transferTask, mutableState, true)
		},
		standbyTaskPostActionNoOp,
	)
}

func (t *transferStandbyTaskExecutor) processUpsertWorkflowSearchAttributes(
	ctx context.Context,
	transferTask *persistence.UpsertWorkflowSearchAttributesTask,
) error {

	processTaskIfClosed := false
	return t.processTransfer(
		ctx,
		processTaskIfClosed,
		transferTask,
		0,
		func(ctx context.Context, wfContext execution.Context, mutableState execution.MutableState) (interface{}, error) {
			return nil, t.processRecordWorkflowStartedOrUpsertHelper(ctx, transferTask, mutableState, false)
		},
		standbyTaskPostActionNoOp,
	)
}

func (t *transferStandbyTaskExecutor) processRecordWorkflowStartedOrUpsertHelper(
	ctx context.Context,
	transferTask persistence.Task,
	mutableState execution.MutableState,
	isRecordStart bool,
) error {

	workflowStartedScope := getOrCreateDomainTaggedScope(t.shard, metrics.TransferStandbyTaskRecordWorkflowStartedScope, transferTask.GetDomainID(), t.logger)

	// verify task version for RecordWorkflowStarted.
	// upsert doesn't require verifyTask, because it is just a sync of mutableState.
	if isRecordStart {
		startVersion, err := mutableState.GetStartVersion()
		if err != nil {
			return err
		}
		ok, err := verifyTaskVersion(t.shard, t.logger, transferTask.GetDomainID(), startVersion, transferTask.GetVersion(), transferTask)
		if err != nil || !ok {
			return err
		}
	}

	domainEntry, err := t.shard.GetDomainCache().GetDomainByID(transferTask.GetDomainID())
	if err != nil {
		return err
	}

	record, err := t.newStartedVisibilityRecord(ctx, mutableState, domainEntry)
	if err != nil {
		return err
	}

	if isRecordStart {
		workflowStartedScope.IncCounter(metrics.WorkflowStartedCount)
		return t.recordWorkflowStarted(ctx, transferTask, record)
	}
	return t.upsertWorkflowExecution(ctx, transferTask, record)
}

func (t *transferStandbyTaskExecutor) processTransfer(
	ctx context.Context,
	processTaskIfClosed bool,
	transferTask persistence.Task,
	eventID int64,
	actionFn standbyActionFn,
	postActionFn standbyPostActionFn,
) (retError error) {
	wfContext, release, err := t.executionCache.GetOrCreateWorkflowExecutionWithTimeout(
		transferTask.GetDomainID(),
		getWorkflowExecution(transferTask),
		taskGetExecutionContextTimeout,
	)
	if err != nil {
		if err == context.DeadlineExceeded {
			return errWorkflowBusy
		}
		return err
	}
	defer func() {
		if isRedispatchErr(err) {
			release(nil)
		} else {
			release(retError)
		}
	}()

	mutableState, err := loadMutableState(ctx, wfContext, transferTask, t.metricsClient.Scope(metrics.TransferQueueProcessorScope), t.logger, eventID)
	if err != nil || mutableState == nil {
		return err
	}

	if !mutableState.IsWorkflowExecutionRunning() && !processTaskIfClosed {
		// workflow already finished, no need to process the timer
		return nil
	}

	historyResendInfo, err := actionFn(ctx, wfContext, mutableState)
	if err != nil {
		return err
	}

	release(nil)
	return postActionFn(ctx, transferTask, historyResendInfo, t.logger)
}

func (t *transferStandbyTaskExecutor) pushActivity(
	ctx context.Context,
	task persistence.Task,
	postActionInfo interface{},
	logger log.Logger,
) error {

	if postActionInfo == nil {
		return nil
	}

	return t.transferTaskExecutorBase.pushActivity(
		ctx,
		task.(*persistence.ActivityTask),
		postActionInfo.(*pushActivityToMatchingInfo),
	)
}

func (t *transferStandbyTaskExecutor) pushDecision(
	ctx context.Context,
	task persistence.Task,
	postActionInfo interface{},
	logger log.Logger,
) error {

	if postActionInfo == nil {
		return nil
	}

	return t.transferTaskExecutorBase.pushDecision(
		ctx,
		task.(*persistence.DecisionTask),
		postActionInfo.(*pushDecisionToMatchingInfo),
	)
}

func (t *transferStandbyTaskExecutor) fetchHistoryFromRemote(
	ctx context.Context,
	taskInfo persistence.Task,
	postActionInfo interface{},
	_ log.Logger,
) error {

	if postActionInfo == nil {
		return nil
	}

	resendInfo := postActionInfo.(*historyResendInfo)

	t.metricsClient.IncCounter(metrics.HistoryRereplicationByTransferTaskScope, metrics.CadenceClientRequests)
	rereplicationLatencyStart := time.Now()
	stopwatch := t.metricsClient.StartTimer(metrics.HistoryRereplicationByTransferTaskScope, metrics.CadenceClientLatency)
	defer func() {
		stopwatch.Stop()
		t.metricsClient.Scope(metrics.HistoryRereplicationByTransferTaskScope).ExponentialHistogram(metrics.CadenceClientLatencyHistogram, time.Since(rereplicationLatencyStart))
	}()

	remoteClusterName, err := t.getRemoteClusterNameFn(ctx, taskInfo)
	if err != nil {
		return err
	}
	if resendInfo.lastEventID != nil && resendInfo.lastEventVersion != nil {
		// note history resender doesn't take in a context parameter, there's a separate dynamicconfig for
		// controlling the timeout for resending history.
		err = t.historyResender.SendSingleWorkflowHistory(
			remoteClusterName,
			taskInfo.GetDomainID(),
			taskInfo.GetWorkflowID(),
			taskInfo.GetRunID(),
			resendInfo.lastEventID,
			resendInfo.lastEventVersion,
			nil,
			nil,
		)
	} else {
		err = &types.InternalServiceError{
			Message: fmt.Sprintf("incomplete historyResendInfo: %v", resendInfo),
		}
	}

	if err != nil {
		t.logger.Error("Error re-replicating history from remote.",
			tag.ShardID(t.shard.GetShardID()),
			tag.WorkflowDomainID(taskInfo.GetDomainID()),
			tag.WorkflowID(taskInfo.GetWorkflowID()),
			tag.WorkflowRunID(taskInfo.GetRunID()),
			tag.SourceCluster(remoteClusterName),
			tag.Error(err),
		)
	}

	// return error so task processing logic will retry
	return &redispatchError{Reason: "fetchHistoryFromRemote"}
}

func (t *transferStandbyTaskExecutor) getCurrentTime(taskInfo persistence.Task) (time.Time, error) {
	// for standby task, we can always use timesource.Now, because they're supposed to be processed immediately after creation,
	// this is what're doing for queue v2, for queue v1, I just don't bother to change the behavior
	return t.shard.GetCurrentTime(t.clusterName), nil
}
