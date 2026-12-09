// Copyright (c) 2017-2021 Uber Technologies, Inc.
// Portions of the Software are attributed to Copyright (c) 2020 Temporal Technologies Inc.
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

package nosql

import (
	"context"
	"fmt"
	"time"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/checksum"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/persistence/nosql/nosqlplugin"
	"github.com/uber/cadence/common/types"
)

func (d *nosqlExecutionStore) prepareCreateWorkflowExecutionRequestWithMaps(newWorkflow *persistence.InternalWorkflowSnapshot, currentTimeStamp time.Time) (*nosqlplugin.WorkflowExecutionRequest, error) {
	executionInfo := newWorkflow.ExecutionInfo
	lastWriteVersion := newWorkflow.LastWriteVersion
	checkSum := newWorkflow.Checksum
	versionHistories := newWorkflow.VersionHistories

	executionRequest, err := d.prepareCreateWorkflowExecutionTxn(
		executionInfo, versionHistories, checkSum,
		currentTimeStamp, lastWriteVersion,
	)
	if err != nil {
		return nil, err
	}

	executionRequest.ActivityInfos, err = d.prepareActivityInfosForWorkflowTxn(newWorkflow.ActivityInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.TimerInfos, err = d.prepareTimerInfosForWorkflowTxn(newWorkflow.TimerInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.WorkflowTimerTasks = newWorkflow.WorkflowTimerTasks
	executionRequest.ChildWorkflowInfos, err = d.prepareChildWFInfosForWorkflowTxn(newWorkflow.ChildExecutionInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.RequestCancelInfos, err = d.prepareRequestCancelsForWorkflowTxn(newWorkflow.RequestCancelInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.SignalInfos, err = d.prepareSignalInfosForWorkflowTxn(newWorkflow.SignalInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.SemaphoreInfos, err = d.prepareSemaphoreInfosForWorkflowTxn(newWorkflow.SemaphoreInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.SignalRequestedIDs = newWorkflow.SignalRequestedIDs
	executionRequest.MapsWriteMode = nosqlplugin.WorkflowExecutionMapsWriteModeCreate
	executionRequest.CurrentTimeStamp = currentTimeStamp
	return executionRequest, nil
}

func (d *nosqlExecutionStore) prepareWorkflowRequestRows(
	domainID, workflowID, runID string,
	requests []*persistence.WorkflowRequest,
	requestRowsToAppend []*nosqlplugin.WorkflowRequestRow,
	shardID int,
) []*nosqlplugin.WorkflowRequestRow {
	for _, req := range requests {
		requestRowsToAppend = append(requestRowsToAppend, &nosqlplugin.WorkflowRequestRow{
			ShardID:     shardID,
			DomainID:    domainID,
			WorkflowID:  workflowID,
			RequestType: req.RequestType,
			RequestID:   req.RequestID,
			Version:     req.Version,
			RunID:       runID,
		})
	}
	return requestRowsToAppend
}

func (d *nosqlExecutionStore) prepareActiveClusterSelectionPolicyRow(domainID, workflowID, runID string, activeClusterSelectionPolicy *persistence.DataBlob, shardID int) *nosqlplugin.ActiveClusterSelectionPolicyRow {
	if activeClusterSelectionPolicy == nil {
		return nil
	}

	return &nosqlplugin.ActiveClusterSelectionPolicyRow{
		ShardID:    shardID,
		DomainID:   domainID,
		WorkflowID: workflowID,
		RunID:      runID,
		Policy:     activeClusterSelectionPolicy,
	}
}

func (d *nosqlExecutionStore) prepareResetWorkflowExecutionRequestWithMapsAndEventBuffer(resetWorkflow *persistence.InternalWorkflowSnapshot, currentTimeStamp time.Time) (*nosqlplugin.WorkflowExecutionRequest, error) {
	executionInfo := resetWorkflow.ExecutionInfo
	lastWriteVersion := resetWorkflow.LastWriteVersion
	checkSum := resetWorkflow.Checksum
	versionHistories := resetWorkflow.VersionHistories
	nowTimestamp := currentTimeStamp

	executionRequest, err := d.prepareUpdateWorkflowExecutionTxn(
		executionInfo, versionHistories, checkSum,
		nowTimestamp, lastWriteVersion,
	)
	if err != nil {
		return nil, err
	}
	// reset maps
	executionRequest.ActivityInfos, err = d.prepareActivityInfosForWorkflowTxn(resetWorkflow.ActivityInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.TimerInfos, err = d.prepareTimerInfosForWorkflowTxn(resetWorkflow.TimerInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.WorkflowTimerTasks = resetWorkflow.WorkflowTimerTasks
	executionRequest.ChildWorkflowInfos, err = d.prepareChildWFInfosForWorkflowTxn(resetWorkflow.ChildExecutionInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.RequestCancelInfos, err = d.prepareRequestCancelsForWorkflowTxn(resetWorkflow.RequestCancelInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.SignalInfos, err = d.prepareSignalInfosForWorkflowTxn(resetWorkflow.SignalInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.SemaphoreInfos, err = d.prepareSemaphoreInfosForWorkflowTxn(resetWorkflow.SemaphoreInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.SignalRequestedIDs = resetWorkflow.SignalRequestedIDs
	executionRequest.MapsWriteMode = nosqlplugin.WorkflowExecutionMapsWriteModeReset
	// delete buffered events
	executionRequest.EventBufferWriteMode = nosqlplugin.EventBufferWriteModeClear
	// condition
	executionRequest.PreviousNextEventIDCondition = &resetWorkflow.Condition
	return executionRequest, nil
}

func (d *nosqlExecutionStore) prepareUpdateWorkflowExecutionRequestWithMapsAndEventBuffer(workflowMutation *persistence.InternalWorkflowMutation, currentTimeStamp time.Time) (*nosqlplugin.WorkflowExecutionRequest, error) {
	executionInfo := workflowMutation.ExecutionInfo
	lastWriteVersion := workflowMutation.LastWriteVersion
	checkSum := workflowMutation.Checksum
	versionHistories := workflowMutation.VersionHistories
	nowTimestamp := currentTimeStamp

	executionRequest, err := d.prepareUpdateWorkflowExecutionTxn(
		executionInfo, versionHistories, checkSum,
		nowTimestamp, lastWriteVersion,
	)
	if err != nil {
		return nil, err
	}

	// merge maps
	executionRequest.ActivityInfos, err = d.prepareActivityInfosForWorkflowTxn(workflowMutation.UpsertActivityInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.TimerInfos, err = d.prepareTimerInfosForWorkflowTxn(workflowMutation.UpsertTimerInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.WorkflowTimerTasks = workflowMutation.WorkflowTimerTasks
	executionRequest.ChildWorkflowInfos, err = d.prepareChildWFInfosForWorkflowTxn(workflowMutation.UpsertChildExecutionInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.RequestCancelInfos, err = d.prepareRequestCancelsForWorkflowTxn(workflowMutation.UpsertRequestCancelInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.SignalInfos, err = d.prepareSignalInfosForWorkflowTxn(workflowMutation.UpsertSignalInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.SemaphoreInfos, err = d.prepareSemaphoreInfosForWorkflowTxn(workflowMutation.UpsertSemaphoreInfos)
	if err != nil {
		return nil, err
	}
	executionRequest.SignalRequestedIDs = workflowMutation.UpsertSignalRequestedIDs

	// delete from maps
	executionRequest.ActivityInfoKeysToDelete = workflowMutation.DeleteActivityInfos
	executionRequest.TimerInfoKeysToDelete = workflowMutation.DeleteTimerInfos
	if workflowMutation.RewriteActivityInfos != nil {
		executionRequest.RewriteActivityInfos, err = d.prepareActivityInfosForWorkflowTxn(workflowMutation.RewriteActivityInfos)
		if err != nil {
			return nil, err
		}
	}
	executionRequest.SentinelWriteEnabled = workflowMutation.SentinelWriteEnabled
	if workflowMutation.RewriteTimerInfos != nil {
		executionRequest.RewriteTimerInfos, err = d.prepareTimerInfosForWorkflowTxn(workflowMutation.RewriteTimerInfos)
		if err != nil {
			return nil, err
		}
	}
	executionRequest.ChildWorkflowInfoKeysToDelete = workflowMutation.DeleteChildExecutionInfos
	executionRequest.RequestCancelInfoKeysToDelete = workflowMutation.DeleteRequestCancelInfos
	executionRequest.SignalInfoKeysToDelete = workflowMutation.DeleteSignalInfos
	executionRequest.SemaphoreInfoKeysToDelete = workflowMutation.DeleteSemaphoreInfos
	executionRequest.SignalRequestedIDsKeysToDelete = workflowMutation.DeleteSignalRequestedIDs

	// map write mode
	executionRequest.MapsWriteMode = nosqlplugin.WorkflowExecutionMapsWriteModeUpdate

	// prepare to write buffer event
	executionRequest.EventBufferWriteMode = nosqlplugin.EventBufferWriteModeNone
	if workflowMutation.ClearBufferedEvents {
		executionRequest.EventBufferWriteMode = nosqlplugin.EventBufferWriteModeClear
	} else if workflowMutation.NewBufferedEvents != nil {
		executionRequest.EventBufferWriteMode = nosqlplugin.EventBufferWriteModeAppend
		executionRequest.NewBufferedEventBatch = workflowMutation.NewBufferedEvents
	}

	// condition
	executionRequest.PreviousNextEventIDCondition = &workflowMutation.Condition
	return executionRequest, nil
}

func (d *nosqlExecutionStore) prepareTimerTasksForWorkflowTxn(_, _, _ string, timerTasks []persistence.Task) ([]*nosqlplugin.HistoryMigrationTask, error) {
	var tasks []*nosqlplugin.HistoryMigrationTask

	for _, task := range timerTasks {
		nt, err := task.ToTimerTaskInfo()
		if err != nil {
			return nil, err
		}
		var blob *persistence.DataBlob
		if d.GetDefaultShard().dc.EnableHistoryTaskDualWriteMode() {
			data, err := d.taskSerializer.SerializeTask(persistence.HistoryTaskCategoryTimer, task)
			if err != nil {
				return nil, err
			}
			blob = &data
		}
		tasks = append(tasks, &nosqlplugin.HistoryMigrationTask{
			Timer: nt,
			Task:  blob,
		})
	}

	return tasks, nil
}

func (d *nosqlExecutionStore) prepareReplicationTasksForWorkflowTxn(domainID, workflowID, runID string, replicationTasks []persistence.Task) ([]*nosqlplugin.HistoryMigrationTask, error) {
	var tasks []*nosqlplugin.HistoryMigrationTask

	for _, task := range replicationTasks {
		// Replication task specific information
		firstEventID := constants.EmptyEventID
		nextEventID := constants.EmptyEventID
		version := constants.EmptyVersion //nolint:ineffassign
		activityScheduleID := constants.EmptyEventID
		var branchToken, newRunBranchToken []byte

		switch task.GetTaskType() {
		case persistence.ReplicationTaskTypeHistory:
			histTask := task.(*persistence.HistoryReplicationTask)
			branchToken = histTask.BranchToken
			newRunBranchToken = histTask.NewRunBranchToken
			firstEventID = histTask.FirstEventID
			nextEventID = histTask.NextEventID
			version = task.GetVersion()

		case persistence.ReplicationTaskTypeSyncActivity:
			version = task.GetVersion()
			activityScheduleID = task.(*persistence.SyncActivityTask).ScheduledID

		case persistence.ReplicationTaskTypeFailoverMarker:
			version = task.GetVersion()

		case persistence.ReplicationTaskTypeWorkflowPreparingEnded:
			version = task.GetVersion()

		default:
			return nil, &types.InternalServiceError{
				Message: fmt.Sprintf("Unknown replication type: %v", task.GetTaskType()),
			}
		}

		nt := &nosqlplugin.ReplicationTask{
			TaskType:          task.GetTaskType(),
			DomainID:          domainID,
			WorkflowID:        workflowID,
			RunID:             runID,
			CreationTime:      task.GetVisibilityTimestamp(),
			TaskID:            task.GetTaskID(),
			FirstEventID:      firstEventID,
			NextEventID:       nextEventID,
			Version:           version,
			ScheduledID:       activityScheduleID,
			BranchToken:       branchToken,
			NewRunBranchToken: newRunBranchToken,
		}
		var blob *persistence.DataBlob
		if d.GetDefaultShard().dc.EnableHistoryTaskDualWriteMode() {
			data, err := d.taskSerializer.SerializeTask(persistence.HistoryTaskCategoryReplication, task)
			if err != nil {
				return nil, err
			}
			blob = &data
		}
		tasks = append(tasks, &nosqlplugin.HistoryMigrationTask{
			Replication: nt,
			Task:        blob,
		})
	}

	return tasks, nil
}

func (d *nosqlExecutionStore) prepareNoSQLTasksForWorkflowTxn(
	domainID, workflowID, runID string,
	tasksByCategory map[persistence.HistoryTaskCategory][]persistence.Task,
	outputTasks map[persistence.HistoryTaskCategory][]*nosqlplugin.HistoryMigrationTask,
) error {
	for c, tasks := range tasksByCategory {
		switch c.ID() {
		case persistence.HistoryTaskCategoryIDTransfer:
			transferTasks, err := d.prepareTransferTasksForWorkflowTxn(domainID, workflowID, runID, tasks)
			if err != nil {
				return err
			}
			outputTasks[c] = append(outputTasks[c], transferTasks...)
		case persistence.HistoryTaskCategoryIDTimer:
			timerTasks, err := d.prepareTimerTasksForWorkflowTxn(domainID, workflowID, runID, tasks)
			if err != nil {
				return err
			}
			outputTasks[c] = append(outputTasks[c], timerTasks...)
		case persistence.HistoryTaskCategoryIDReplication:
			replicationTasks, err := d.prepareReplicationTasksForWorkflowTxn(domainID, workflowID, runID, tasks)
			if err != nil {
				return err
			}
			outputTasks[c] = append(outputTasks[c], replicationTasks...)
		case persistence.HistoryTaskCategoryIDVisibility:
			visibilityTasks, err := d.prepareVisibilityTasksForWorkflowTxn(tasks)
			if err != nil {
				return err
			}
			outputTasks[c] = append(outputTasks[c], visibilityTasks...)
		}
	}
	// TODO: implementing logic for other categories
	return nil
}

func (d *nosqlExecutionStore) prepareTransferTasksForWorkflowTxn(_, _, _ string, transferTasks []persistence.Task) ([]*nosqlplugin.HistoryMigrationTask, error) {
	var tasks []*nosqlplugin.HistoryMigrationTask

	for _, task := range transferTasks {
		t, err := task.ToTransferTaskInfo()
		if err != nil {
			return nil, err
		}
		var blob *persistence.DataBlob
		if d.GetDefaultShard().dc.EnableHistoryTaskDualWriteMode() {
			data, err := d.taskSerializer.SerializeTask(persistence.HistoryTaskCategoryTransfer, task)
			if err != nil {
				return nil, err
			}
			blob = &data
		}
		tasks = append(tasks, &nosqlplugin.HistoryMigrationTask{
			Transfer: t,
			Task:     blob,
		})
	}
	return tasks, nil
}

// prepareVisibilityTasksForWorkflowTxn always serializes visibility tasks into a blob, regardless of
// EnableHistoryTaskDualWriteMode, because visibility task rows have no typed columns.
func (d *nosqlExecutionStore) prepareVisibilityTasksForWorkflowTxn(visibilityTasks []persistence.Task) ([]*nosqlplugin.HistoryMigrationTask, error) {
	var tasks []*nosqlplugin.HistoryMigrationTask
	for _, task := range visibilityTasks {
		data, err := d.taskSerializer.SerializeTask(persistence.HistoryTaskCategoryVisibility, task)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, &nosqlplugin.HistoryMigrationTask{
			Task:   &data,
			TaskID: task.GetTaskID(),
		})
	}
	return tasks, nil
}

func (d *nosqlExecutionStore) prepareActivityInfosForWorkflowTxn(activityInfos []*persistence.InternalActivityInfo) (map[int64]*persistence.InternalActivityInfo, error) {
	m := map[int64]*persistence.InternalActivityInfo{}
	for _, a := range activityInfos {
		_, scheduleEncoding := persistence.FromDataBlob(a.ScheduledEvent)
		_, startEncoding := persistence.FromDataBlob(a.StartedEvent)
		if a.StartedEvent != nil && scheduleEncoding != startEncoding {
			return nil, persistence.NewCadenceSerializationError(fmt.Sprintf("expect to have the same encoding, but %v != %v", scheduleEncoding, startEncoding))
		}
		a.ScheduledEvent = a.ScheduledEvent.ToNilSafeDataBlob()
		a.StartedEvent = a.StartedEvent.ToNilSafeDataBlob()
		m[a.ScheduleID] = a
	}
	return m, nil
}

func (d *nosqlExecutionStore) prepareTimerInfosForWorkflowTxn(timerInfo []*persistence.TimerInfo) (map[string]*persistence.TimerInfo, error) {
	m := map[string]*persistence.TimerInfo{}
	for _, a := range timerInfo {
		m[a.TimerID] = a
	}
	return m, nil
}

func (d *nosqlExecutionStore) prepareChildWFInfosForWorkflowTxn(childWFInfos []*persistence.InternalChildExecutionInfo) (map[int64]*persistence.InternalChildExecutionInfo, error) {
	m := map[int64]*persistence.InternalChildExecutionInfo{}
	for _, c := range childWFInfos {
		_, initiatedEncoding := persistence.FromDataBlob(c.InitiatedEvent)
		_, startEncoding := persistence.FromDataBlob(c.StartedEvent)
		if c.StartedEvent != nil && initiatedEncoding != startEncoding {
			return nil, persistence.NewCadenceSerializationError(fmt.Sprintf("expect to have the same encoding, but %v != %v", initiatedEncoding, startEncoding))
		}

		if c.StartedRunID == "" {
			c.StartedRunID = emptyRunID
		}

		c.InitiatedEvent = c.InitiatedEvent.ToNilSafeDataBlob()
		c.StartedEvent = c.StartedEvent.ToNilSafeDataBlob()
		m[c.InitiatedID] = c
	}
	return m, nil
}

func (d *nosqlExecutionStore) prepareRequestCancelsForWorkflowTxn(requestCancels []*persistence.RequestCancelInfo) (map[int64]*persistence.RequestCancelInfo, error) {
	m := map[int64]*persistence.RequestCancelInfo{}
	for _, c := range requestCancels {
		m[c.InitiatedID] = c
	}
	return m, nil
}

func (d *nosqlExecutionStore) prepareSignalInfosForWorkflowTxn(signalInfos []*persistence.SignalInfo) (map[int64]*persistence.SignalInfo, error) {
	m := map[int64]*persistence.SignalInfo{}
	for _, c := range signalInfos {
		m[c.InitiatedID] = c
	}
	return m, nil
}

func (d *nosqlExecutionStore) prepareSemaphoreInfosForWorkflowTxn(semaphoreInfos []*persistence.SemaphoreInfo) (map[int64]*persistence.SemaphoreInfo, error) {
	m := map[int64]*persistence.SemaphoreInfo{}
	for _, c := range semaphoreInfos {
		m[c.InitiatedID] = c
	}
	return m, nil
}

func (d *nosqlExecutionStore) prepareUpdateWorkflowExecutionTxn(
	executionInfo *persistence.InternalWorkflowExecutionInfo,
	versionHistories *persistence.DataBlob,
	checksum checksum.Checksum,
	nowTimestamp time.Time,
	lastWriteVersion int64,
) (*nosqlplugin.WorkflowExecutionRequest, error) {
	// validate workflow state & close status
	if err := persistence.ValidateUpdateWorkflowStateCloseStatus(
		executionInfo.State,
		executionInfo.CloseStatus,
		executionInfo.ImportInProgress); err != nil {
		return nil, err
	}

	if executionInfo.ParentDomainID == "" {
		executionInfo.ParentDomainID = emptyDomainID
		executionInfo.ParentWorkflowID = ""
		executionInfo.ParentRunID = emptyRunID
		executionInfo.InitiatedID = emptyInitiatedID
	}

	// TODO: remove this logic once all workflows before 0.26.x are completed
	if executionInfo.FirstExecutionRunID == "" {
		executionInfo.FirstExecutionRunID = emptyRunID
	}

	executionInfo.CompletionEvent = executionInfo.CompletionEvent.ToNilSafeDataBlob()
	executionInfo.AutoResetPoints = executionInfo.AutoResetPoints.ToNilSafeDataBlob()
	// TODO also need to set the start / current / last write version
	versionHistories = versionHistories.ToNilSafeDataBlob()
	return &nosqlplugin.WorkflowExecutionRequest{
		InternalWorkflowExecutionInfo: *executionInfo,
		VersionHistories:              versionHistories,
		Checksums:                     &checksum,
		LastWriteVersion:              lastWriteVersion,
		CurrentTimeStamp:              nowTimestamp,
	}, nil
}

func (d *nosqlExecutionStore) prepareCreateWorkflowExecutionTxn(
	executionInfo *persistence.InternalWorkflowExecutionInfo,
	versionHistories *persistence.DataBlob,
	checksum checksum.Checksum,
	nowTimestamp time.Time,
	lastWriteVersion int64,
) (*nosqlplugin.WorkflowExecutionRequest, error) {
	// validate workflow state & close status
	if err := persistence.ValidateCreateWorkflowStateCloseStatus(
		executionInfo.State,
		executionInfo.CloseStatus); err != nil {
		return nil, err
	}

	if executionInfo.ParentDomainID == "" {
		executionInfo.ParentDomainID = emptyDomainID
		executionInfo.ParentWorkflowID = ""
		executionInfo.ParentRunID = emptyRunID
		executionInfo.InitiatedID = emptyInitiatedID
	}

	// TODO: remove this logic once all workflows before 0.26.x are completed
	if executionInfo.FirstExecutionRunID == "" {
		executionInfo.FirstExecutionRunID = emptyRunID
	}

	if executionInfo.StartTimestamp.IsZero() {
		executionInfo.StartTimestamp = nowTimestamp
		d.GetLogger().Error("Workflow startTimestamp not set, fallback to now",
			tag.WorkflowDomainID(executionInfo.DomainID),
			tag.WorkflowID(executionInfo.WorkflowID),
			tag.WorkflowRunID(executionInfo.RunID),
		)
	}
	executionInfo.CompletionEvent = executionInfo.CompletionEvent.ToNilSafeDataBlob()
	executionInfo.AutoResetPoints = executionInfo.AutoResetPoints.ToNilSafeDataBlob()
	if versionHistories == nil {
		return nil, &types.InternalServiceError{Message: "encounter empty version histories in createExecution"}
	}
	versionHistories = versionHistories.ToNilSafeDataBlob()
	return &nosqlplugin.WorkflowExecutionRequest{
		InternalWorkflowExecutionInfo: *executionInfo,
		VersionHistories:              versionHistories,
		Checksums:                     &checksum,
		LastWriteVersion:              lastWriteVersion,
	}, nil
}

func (d *nosqlExecutionStore) prepareCurrentWorkflowRequestForCreateWorkflowTxn(
	domainID, workflowID, runID string,
	executionInfo *persistence.InternalWorkflowExecutionInfo,
	lastWriteVersion int64,
	request *persistence.InternalCreateWorkflowExecutionRequest,
	shardID int,
) (*nosqlplugin.CurrentWorkflowWriteRequest, error) {
	currentWorkflowWriteReq := &nosqlplugin.CurrentWorkflowWriteRequest{
		Row: nosqlplugin.CurrentWorkflowRow{
			ShardID:          shardID,
			DomainID:         domainID,
			WorkflowID:       workflowID,
			RunID:            runID,
			State:            executionInfo.State,
			CloseStatus:      executionInfo.CloseStatus,
			CreateRequestID:  executionInfo.CreateRequestID,
			LastWriteVersion: lastWriteVersion,
		},
	}
	switch request.Mode {
	case persistence.CreateWorkflowModeZombie:
		// noop
		currentWorkflowWriteReq.WriteMode = nosqlplugin.CurrentWorkflowWriteModeNoop
	case persistence.CreateWorkflowModeContinueAsNew:
		currentWorkflowWriteReq.WriteMode = nosqlplugin.CurrentWorkflowWriteModeUpdate
		currentWorkflowWriteReq.Condition = &nosqlplugin.CurrentWorkflowWriteCondition{
			CurrentRunID: common.StringPtr(request.PreviousRunID),
		}
	case persistence.CreateWorkflowModeWorkflowIDReuse:
		currentWorkflowWriteReq.WriteMode = nosqlplugin.CurrentWorkflowWriteModeUpdate
		currentWorkflowWriteReq.Condition = &nosqlplugin.CurrentWorkflowWriteCondition{
			CurrentRunID:     common.StringPtr(request.PreviousRunID),
			State:            common.IntPtr(persistence.WorkflowStateCompleted),
			LastWriteVersion: common.Int64Ptr(request.PreviousLastWriteVersion),
		}
	case persistence.CreateWorkflowModeBrandNew:
		currentWorkflowWriteReq.WriteMode = nosqlplugin.CurrentWorkflowWriteModeInsert
	default:
		return nil, &types.InternalServiceError{
			Message: fmt.Sprintf("unknown mode: %v", request.Mode),
		}
	}
	return currentWorkflowWriteReq, nil
}

func (d *nosqlExecutionStore) processUpdateWorkflowResult(err error, rangeID int64, shardID int) error {
	if err != nil {
		if conditionFailureErr, ok := err.(*nosqlplugin.WorkflowOperationConditionFailure); ok {
			return d.convertWorkflowConditionFailure("update", shardID, rangeID, conditionFailureErr)
		}
		return convertCommonErrors(d.GetDefaultShard().db, "UpdateWorkflowExecution", err)
	}

	return nil
}

// convertWorkflowConditionFailure maps a nosqlplugin condition failure of a workflow write to a persistence error.
// Only ShardRangeIDNotMatch means the shard ownership is lost; every other failure must leave the shard untouched.
func (d *nosqlExecutionStore) convertWorkflowConditionFailure(
	operation string,
	shardID int,
	requestRangeID int64,
	failure *nosqlplugin.WorkflowOperationConditionFailure,
) error {
	switch {
	case failure.UnknownConditionFailureDetails != nil:
		return &persistence.ConditionFailedError{
			Msg: *failure.UnknownConditionFailureDetails,
		}
	case failure.ShardRangeIDNotMatch != nil:
		return &persistence.ShardOwnershipLostError{
			ShardID: shardID,
			Msg: fmt.Sprintf("Failed to %s workflow execution. Request RangeID: %v, Actual RangeID: %v",
				operation, requestRangeID, *failure.ShardRangeIDNotMatch),
		}
	case failure.CurrentWorkflowConditionFailInfo != nil:
		return &persistence.CurrentWorkflowConditionFailedError{
			Msg: *failure.CurrentWorkflowConditionFailInfo,
		}
	case failure.WorkflowExecutionAlreadyExists != nil:
		return &persistence.WorkflowExecutionAlreadyStartedError{
			Msg:              failure.WorkflowExecutionAlreadyExists.OtherInfo,
			StartRequestID:   failure.WorkflowExecutionAlreadyExists.CreateRequestID,
			RunID:            failure.WorkflowExecutionAlreadyExists.RunID,
			State:            failure.WorkflowExecutionAlreadyExists.State,
			CloseStatus:      failure.WorkflowExecutionAlreadyExists.CloseStatus,
			LastWriteVersion: failure.WorkflowExecutionAlreadyExists.LastWriteVersion,
		}
	case failure.DuplicateRequest != nil:
		return &persistence.DuplicateRequestError{
			RequestType: failure.DuplicateRequest.RequestType,
			RunID:       failure.DuplicateRequest.RunID,
		}
	default:
		// If ever runs into this branch, there is bug in the code either in here, or in the implementation of nosql plugin
		err := fmt.Errorf("unsupported conditionFailureReason error")
		d.GetLogger().Error("A code bug exists in persistence layer, please investigate ASAP", tag.Error(err))
		return err
	}
}

func (d *nosqlExecutionStore) assertNotCurrentExecution(
	ctx context.Context,
	shardID int,
	domainID string,
	workflowID string,
	runID string,
) error {

	if resp, err := d.GetCurrentExecution(ctx, &persistence.GetCurrentExecutionRequest{
		ShardID:    common.IntPtr(shardID),
		DomainID:   domainID,
		WorkflowID: workflowID,
	}); err != nil {
		if _, ok := err.(*types.EntityNotExistsError); ok {
			// allow bypassing no current record
			return nil
		}
		return err
	} else if resp.RunID == runID {
		return &persistence.ConditionFailedError{
			Msg: fmt.Sprintf("Assertion on current record failed. Current run ID is not expected: %v", resp.RunID),
		}
	}

	return nil
}

func getWorkflowRequestWriteMode(mode persistence.CreateWorkflowRequestMode) (nosqlplugin.WorkflowRequestWriteMode, error) {
	switch mode {
	case persistence.CreateWorkflowRequestModeNew:
		return nosqlplugin.WorkflowRequestWriteModeInsert, nil
	case persistence.CreateWorkflowRequestModeReplicated:
		return nosqlplugin.WorkflowRequestWriteModeUpsert, nil
	default:
		return nosqlplugin.WorkflowRequestWriteMode(-1), fmt.Errorf("unknown create workflow request mode: %v", mode)
	}
}
