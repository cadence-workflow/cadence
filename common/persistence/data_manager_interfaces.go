// Copyright (c) 2017-2020 Uber Technologies, Inc.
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

// Generate rate limiter wrappers.
//go:generate mockgen -package $GOPACKAGE -destination data_manager_interfaces_mock.go github.com/uber/cadence/common/persistence Task,ShardManager,ExecutionManager,TaskManager,HistoryManager,DomainManager,DomainAuditManager,SemaphoreMetadataManager,SemaphoreTaskManager,SemaphoreTokenManager,HistoryTaskDLQManager,QueueManager,ConfigStoreManager,AsyncWorkflowQueueManager
//go:generate gowrap gen -g -p . -i ConfigStoreManager -t ./wrappers/templates/ratelimited.tmpl -o wrappers/ratelimited/configstore_generated.go
//go:generate gowrap gen -g -p . -i DomainManager -t ./wrappers/templates/ratelimited.tmpl -o wrappers/ratelimited/domain_generated.go
//go:generate gowrap gen -g -p . -i HistoryManager -t ./wrappers/templates/ratelimited.tmpl -o wrappers/ratelimited/history_generated.go
//go:generate gowrap gen -g -p . -i ExecutionManager -t ./wrappers/templates/ratelimited.tmpl -o wrappers/ratelimited/execution_generated.go
//go:generate gowrap gen -g -p . -i QueueManager -t ./wrappers/templates/ratelimited.tmpl -o wrappers/ratelimited/queue_generated.go
//go:generate gowrap gen -g -p . -i TaskManager -t ./wrappers/templates/ratelimited.tmpl -o wrappers/ratelimited/task_generated.go
//go:generate gowrap gen -g -p . -i ShardManager -t ./wrappers/templates/ratelimited.tmpl -o wrappers/ratelimited/shard_generated.go
//go:generate gowrap gen -g -p . -i HistoryTaskDLQManager -t ./wrappers/templates/ratelimited.tmpl -o wrappers/ratelimited/historytaskdlq_generated.go
//go:generate gowrap gen -g -p . -i AsyncWorkflowQueueManager -t ./wrappers/templates/ratelimited.tmpl -o wrappers/ratelimited/asyncworkflowqueue_generated.go

// Generate error injector wrappers.
//go:generate gowrap gen -g -p . -i ConfigStoreManager -t ./wrappers/templates/errorinjector.tmpl -o wrappers/errorinjectors/configstore_generated.go
//go:generate gowrap gen -g -p . -i ShardManager -t ./wrappers/templates/errorinjector.tmpl -o wrappers/errorinjectors/shard_generated.go
//go:generate gowrap gen -g -p . -i ExecutionManager -t ./wrappers/templates/errorinjector.tmpl -o wrappers/errorinjectors/execution_generated.go
//go:generate gowrap gen -g -p . -i TaskManager -t ./wrappers/templates/errorinjector.tmpl -o wrappers/errorinjectors/task_generated.go
//go:generate gowrap gen -g -p . -i HistoryManager -t ./wrappers/templates/errorinjector.tmpl -o wrappers/errorinjectors/history_generated.go
//go:generate gowrap gen -g -p . -i DomainManager -t ./wrappers/templates/errorinjector.tmpl -o wrappers/errorinjectors/domain_generated.go
//go:generate gowrap gen -g -p . -i QueueManager -t ./wrappers/templates/errorinjector.tmpl -o wrappers/errorinjectors/queue_generated.go
//go:generate gowrap gen -g -p . -i HistoryTaskDLQManager -t ./wrappers/templates/errorinjector.tmpl -o wrappers/errorinjectors/historytaskdlq_generated.go
//go:generate gowrap gen -g -p . -i AsyncWorkflowQueueManager -t ./wrappers/templates/errorinjector.tmpl -o wrappers/errorinjectors/asyncworkflowqueue_generated.go

// Generate metered wrappers.
//go:generate gowrap gen -g -p . -i ConfigStoreManager -t ./wrappers/templates/metered.tmpl -o wrappers/metered/configstore_generated.go
//go:generate gowrap gen -g -p . -i ShardManager -t ./wrappers/templates/metered.tmpl -o wrappers/metered/shard_generated.go
//go:generate gowrap gen -g -p . -i TaskManager -t ./wrappers/templates/metered.tmpl -o wrappers/metered/task_generated.go
//go:generate gowrap gen -g -p . -i HistoryManager -t ./wrappers/templates/metered.tmpl -o wrappers/metered/history_generated.go
//go:generate gowrap gen -g -p . -i DomainManager -t ./wrappers/templates/metered.tmpl -o wrappers/metered/domain_generated.go
//go:generate gowrap gen -g -p . -i HistoryTaskDLQManager -t ./wrappers/templates/metered.tmpl -o wrappers/metered/historytaskdlq_generated.go
//go:generate gowrap gen -g -p . -i AsyncWorkflowQueueManager -t ./wrappers/templates/metered.tmpl -o wrappers/metered/asyncworkflowqueue_generated.go
//go:generate gowrap gen -g -p . -i QueueManager -t ./wrappers/templates/metered.tmpl -o wrappers/metered/queue_generated.go

// execution metered wrapper is special
//go:generate gowrap gen -g -p . -i ExecutionManager -t ./wrappers/templates/metered_execution.tmpl -o wrappers/metered/execution_generated.go

package persistence

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pborman/uuid"

	workflow "github.com/uber/cadence/.gen/go/shared"
	"github.com/uber/cadence/common/checksum"
	"github.com/uber/cadence/common/codec"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/types"
)

const DBTimestampMinPrecision = time.Millisecond

// Domain status
const (
	DomainStatusRegistered = iota
	DomainStatusDeprecated
	DomainStatusDeleted
)

const (
	// EventStoreVersion is already deprecated, this is used for forward
	// compatibility (so that rollback is possible).
	// TODO we can remove it after fixing all the query templates and when
	// we decide the compatibility is no longer needed.
	EventStoreVersion = 2
)

// CreateWorkflowMode workflow creation mode
type CreateWorkflowMode int

// QueueType is an enum that represents various queue types in persistence
type QueueType int

// ShardID is an optional shard identifier used in ExecutionManager and ExecutionStore request structs.
// A nil value indicates the caller has not yet been updated to pass the shard ID.
// Valid shard IDs start from 0 (i.e. 0 is a valid shard).
type ShardID = *int

// DomainReplicationQueueType queue types used in queue table
// Use positive numbers for queue type
// Negative numbers are reserved for DLQ
const (
	DomainReplicationQueueType QueueType = iota + 1
)

// Create Workflow Execution Mode
const (
	// CreateWorkflowModeBrandNew Fail if current record exists
	// Only applicable for CreateWorkflowExecution
	CreateWorkflowModeBrandNew CreateWorkflowMode = iota
	// CreateWorkflowModeWorkflowIDReuse Update current record only if workflow is closed
	// Only applicable for CreateWorkflowExecution
	CreateWorkflowModeWorkflowIDReuse
	// CreateWorkflowModeContinueAsNew Update current record only if workflow is open
	// Only applicable for UpdateWorkflowExecution
	CreateWorkflowModeContinueAsNew
	// CreateWorkflowModeZombie Do not update current record since workflow to
	// applicable for CreateWorkflowExecution, UpdateWorkflowExecution
	CreateWorkflowModeZombie
)

// UpdateWorkflowMode update mode
type UpdateWorkflowMode int

// Update Workflow Execution Mode
const (
	// UpdateWorkflowModeUpdateCurrent Update workflow, including current record
	// NOTE: update on current record is a condition update
	UpdateWorkflowModeUpdateCurrent UpdateWorkflowMode = iota
	// UpdateWorkflowModeBypassCurrent Update workflow, without current record
	// NOTE: current record CANNOT point to the workflow to be updated
	UpdateWorkflowModeBypassCurrent
	// UpdateWorkflowModeIgnoreCurrent Update workflow, ignoring current record
	// NOTE: current record may or may not point to the workflow
	// this mode should only be used for (re-)generating workflow tasks
	// and there's no other changes to the workflow
	UpdateWorkflowModeIgnoreCurrent
)

// ConflictResolveWorkflowMode conflict resolve mode
type ConflictResolveWorkflowMode int

// Conflict Resolve Workflow Mode
const (
	// ConflictResolveWorkflowModeUpdateCurrent Conflict resolve workflow, including current record
	// NOTE: update on current record is a condition update
	ConflictResolveWorkflowModeUpdateCurrent ConflictResolveWorkflowMode = iota
	// ConflictResolveWorkflowModeBypassCurrent Conflict resolve workflow, without current record
	// NOTE: current record CANNOT point to the workflow to be updated
	ConflictResolveWorkflowModeBypassCurrent
)

// SemaphoreGrantOutcome says whether a conditional semaphore grant applied, and if not, why
type SemaphoreGrantOutcome int

// Semaphore Grant Outcome
const (
	// SemaphoreGrantUnknown is the zero value and is never returned. It exists so an
	// uninitialized response cannot read as a successful grant.
	SemaphoreGrantUnknown SemaphoreGrantOutcome = iota
	// SemaphoreGrantApplied the slot was claimed
	SemaphoreGrantApplied
	// SemaphoreGrantAlreadyHeld this owner already holds HeldToken; reuse it instead of retrying
	SemaphoreGrantAlreadyHeld
	// SemaphoreGrantSlotTaken another owner holds the slot; retry a different one
	SemaphoreGrantSlotTaken
)

// SemaphoreRowType is the `type` clustering column of semaphore_tokens: a forward token row
// or a reverse owner row.
type SemaphoreRowType int

// Semaphore Row Type
const (
	// SemaphoreRowTypeToken the forward row for a slot: TokenID -> Holder, Holder empty when free
	SemaphoreRowTypeToken SemaphoreRowType = iota + 1
	// SemaphoreRowTypeOwner the reverse row for a hold: OwnerID -> HeldToken
	SemaphoreRowTypeOwner
)

// AsyncWorkflowRequestType is the `request_type` of an async workflow queue message.
type AsyncWorkflowRequestType int

// Async workflow request types
const (
	// AsyncWorkflowRequestTypeStartWorkflow is a StartWorkflowExecutionAsync request
	AsyncWorkflowRequestTypeStartWorkflow AsyncWorkflowRequestType = 0
	// AsyncWorkflowRequestTypeSignalWithStartWorkflow is a SignalWithStartWorkflowExecutionAsync request
	AsyncWorkflowRequestTypeSignalWithStartWorkflow AsyncWorkflowRequestType = 1
)

// Workflow execution states
const (
	WorkflowStateCreated = iota
	WorkflowStateRunning
	WorkflowStateCompleted
	WorkflowStateZombie
	WorkflowStateVoid
	WorkflowStateCorrupted
	WorkflowStatePreparing
)

// Workflow execution close status
const (
	WorkflowCloseStatusNone = iota
	WorkflowCloseStatusCompleted
	WorkflowCloseStatusFailed
	WorkflowCloseStatusCanceled
	WorkflowCloseStatusTerminated
	WorkflowCloseStatusContinuedAsNew
	WorkflowCloseStatusTimedOut
)

// Types of task lists
const (
	TaskListTypeDecision = iota
	TaskListTypeActivity
)

// Kinds of task lists
const (
	TaskListKindNormal = iota
	TaskListKindSticky
	TaskListKindEphemeral
)

// HistoryTaskCategory represents various categories of history tasks
type HistoryTaskCategory struct {
	categoryType int
	categoryID   int
	categoryName string
}

func (c HistoryTaskCategory) Type() int {
	return c.categoryType
}

func (c HistoryTaskCategory) ID() int {
	return c.categoryID
}

func (c HistoryTaskCategory) Name() string {
	return c.categoryName
}

const (
	HistoryTaskCategoryTypeImmediate = iota + 1
	HistoryTaskCategoryTypeScheduled
)

const (
	HistoryTaskCategoryIDTransfer    = 1
	HistoryTaskCategoryIDTimer       = 2
	HistoryTaskCategoryIDReplication = 3
	HistoryTaskCategoryIDVisibility  = 4
)

var (
	HistoryTaskCategoryTransfer = HistoryTaskCategory{
		categoryType: HistoryTaskCategoryTypeImmediate,
		categoryID:   HistoryTaskCategoryIDTransfer,
		categoryName: "transfer",
	}
	HistoryTaskCategoryTimer = HistoryTaskCategory{
		categoryType: HistoryTaskCategoryTypeScheduled,
		categoryID:   HistoryTaskCategoryIDTimer,
		categoryName: "timer",
	}
	HistoryTaskCategoryReplication = HistoryTaskCategory{
		categoryType: HistoryTaskCategoryTypeImmediate,
		categoryID:   HistoryTaskCategoryIDReplication,
		categoryName: "replication",
	}
	HistoryTaskCategoryVisibility = HistoryTaskCategory{
		categoryType: HistoryTaskCategoryTypeImmediate,
		categoryID:   HistoryTaskCategoryIDVisibility,
		categoryName: "visibility",
	}
)

// HistoryTaskCategoryFromID converts a stored category ID back to the corresponding HistoryTaskCategory.
func HistoryTaskCategoryFromID(id int) (HistoryTaskCategory, error) {
	switch id {
	case HistoryTaskCategoryIDTransfer:
		return HistoryTaskCategoryTransfer, nil
	case HistoryTaskCategoryIDTimer:
		return HistoryTaskCategoryTimer, nil
	case HistoryTaskCategoryIDReplication:
		return HistoryTaskCategoryReplication, nil
	case HistoryTaskCategoryIDVisibility:
		return HistoryTaskCategoryVisibility, nil
	default:
		return HistoryTaskCategory{}, fmt.Errorf("unknown task category ID: %d", id)
	}
}

// Transfer task types
const (
	TransferTaskTypeDecisionTask = iota
	TransferTaskTypeActivityTask
	TransferTaskTypeCloseExecution
	TransferTaskTypeCancelExecution
	TransferTaskTypeStartChildExecution
	TransferTaskTypeSignalExecution
	TransferTaskTypeRecordWorkflowStarted
	TransferTaskTypeResetWorkflow
	TransferTaskTypeUpsertWorkflowSearchAttributes
	TransferTaskTypeRecordWorkflowClosed
	TransferTaskTypeRecordChildExecutionCompleted
	TransferTaskTypeApplyParentClosePolicy // Deprecated: this is related to cross-cluster tasks
	TransferTaskTypeAcquireSemaphore
	TransferTaskTypeReleaseSemaphore
	// TransferTaskTypeDeleteWorkflowVisibility deletes the visibility record when the workflow's retention expires.
	// It is only used in the visibility queue, which shares the transfer task types.
	TransferTaskTypeDeleteWorkflowVisibility
)

// Types of replication tasks
const (
	ReplicationTaskTypeHistory = iota
	ReplicationTaskTypeSyncActivity
	ReplicationTaskTypeFailoverMarker
	ReplicationTaskTypeWorkflowPreparingEnded
)

// Types of timers
const (
	TaskTypeDecisionTimeout = iota
	TaskTypeActivityTimeout
	TaskTypeUserTimer
	TaskTypeWorkflowTimeout
	TaskTypeDeleteHistoryEvent
	TaskTypeActivityRetryTimer
	TaskTypeWorkflowBackoffTimer
	TaskTypeSemaphoreAcquireTimeout
)

// WorkflowRequestType is the type of workflow request
type WorkflowRequestType int

// Types of workflow requests
const (
	WorkflowRequestTypeStart WorkflowRequestType = iota
	WorkflowRequestTypeSignal
	WorkflowRequestTypeCancel
	WorkflowRequestTypeReset
)

const (
	DomainAuditOperationTypeInvalid DomainAuditOperationType = iota
	DomainAuditOperationTypeCreate
	DomainAuditOperationTypeUpdate
	DomainAuditOperationTypeDeprecate
	DomainAuditOperationTypeDelete
	DomainAuditOperationTypeFailover
)

func (d DomainAuditOperationType) String() string {
	switch d {
	case DomainAuditOperationTypeCreate:
		return "Create"
	case DomainAuditOperationTypeUpdate:
		return "Update"
	case DomainAuditOperationTypeFailover:
		return "Failover"
	case DomainAuditOperationTypeDeprecate:
		return "Deprecate"
	case DomainAuditOperationTypeDelete:
		return "Delete"
	default:
		return "Invalid"
	}
}

// CreateWorkflowRequestMode is the mode of create workflow request
type CreateWorkflowRequestMode int

// Modes of create workflow request
const (
	// CreateWorkflowRequestModeNew Fail if data with the same domain_id, workflow_id, request_id exists
	// It is used for transactions started by external API requests
	// to allow us detecting duplicate requests
	CreateWorkflowRequestModeNew CreateWorkflowRequestMode = iota
	// CreateWorkflowRequestModeReplicated Upsert the data without checking duplication
	// It is used for transactions started by replication stack to achieve
	// eventual consistency
	CreateWorkflowRequestModeReplicated
)

// UnknownNumRowsAffected is returned when the number of rows that an API affected cannot be determined
const UnknownNumRowsAffected = -1

// Types of workflow backoff timeout
const (
	WorkflowBackoffTimeoutTypeRetry = iota
	WorkflowBackoffTimeoutTypeCron
)

const (
	// InitialFailoverNotificationVersion is the initial failover version for a domain
	InitialFailoverNotificationVersion int64 = 0

	// TransferTaskTransferTargetWorkflowID is the dummy workflow ID for transfer tasks of types
	// that do not have a target workflow
	TransferTaskTransferTargetWorkflowID = "20000000-0000-f000-f000-000000000001"
	// TransferTaskTransferTargetRunID is the dummy run ID for transfer tasks of types
	// that do not have a target workflow
	TransferTaskTransferTargetRunID = "30000000-0000-f000-f000-000000000002"

	// indicate invalid workflow state transition
	invalidStateTransitionMsg = "unable to change workflow state from %v to %v, close status %v"
)

const numItemsInGarbageInfo = 3

type ConfigType int

const (
	DynamicConfig ConfigType = iota
	GlobalIsolationGroupConfig
	OperationalDynamicConfig
)

type (
	// ShardInfo describes a shard
	ShardInfo struct {
		ShardID                       int                               `json:"shard_id"`
		Owner                         string                            `json:"owner"`
		RangeID                       int64                             `json:"range_id"`
		StolenSinceRenew              int                               `json:"stolen_since_renew"`
		UpdatedAt                     time.Time                         `json:"updated_at"`
		ReplicationAckLevel           int64                             `json:"replication_ack_level"`
		ReplicationDLQAckLevel        map[string]int64                  `json:"replication_dlq_ack_level"`
		TransferAckLevel              int64                             `json:"transfer_ack_level"`
		TimerAckLevel                 time.Time                         `json:"timer_ack_level"`
		ClusterTransferAckLevel       map[string]int64                  `json:"cluster_transfer_ack_level"`
		ClusterTimerAckLevel          map[string]time.Time              `json:"cluster_timer_ack_level"`
		TransferProcessingQueueStates *types.ProcessingQueueStates      `json:"transfer_processing_queue_states"`
		TimerProcessingQueueStates    *types.ProcessingQueueStates      `json:"timer_processing_queue_states"`
		ClusterReplicationLevel       map[string]int64                  `json:"cluster_replication_level"`
		DomainNotificationVersion     int64                             `json:"domain_notification_version"`
		PendingFailoverMarkers        []*types.FailoverMarkerAttributes `json:"pending_failover_markers"`
		QueueStates                   map[int32]*types.QueueState       `json:"queue_states"`
	}

	// WorkflowExecutionInfo describes a workflow execution
	WorkflowExecutionInfo struct {
		DomainID                           string
		WorkflowID                         string
		RunID                              string
		FirstExecutionRunID                string
		ParentDomainID                     string
		ParentWorkflowID                   string
		ParentRunID                        string
		InitiatedID                        int64
		CompletionEventBatchID             int64
		CompletionEvent                    *types.HistoryEvent
		TaskList                           string
		TaskListKind                       types.TaskListKind
		WorkflowTypeName                   string
		WorkflowTimeout                    int32
		DecisionStartToCloseTimeout        int32
		ExecutionContext                   []byte
		State                              int
		CloseStatus                        int
		LastFirstEventID                   int64
		LastEventTaskID                    int64
		NextEventID                        int64
		LastProcessedEvent                 int64
		StartTimestamp                     time.Time
		LastUpdatedTimestamp               time.Time
		CreateRequestID                    string
		SignalCount                        int32
		DecisionVersion                    int64
		DecisionScheduleID                 int64
		DecisionStartedID                  int64
		DecisionRequestID                  string
		DecisionTimeout                    int32
		DecisionAttempt                    int64
		DecisionStartedTimestamp           int64
		DecisionScheduledTimestamp         int64
		DecisionOriginalScheduledTimestamp int64
		CancelRequested                    bool
		CancelRequestID                    string
		StickyTaskList                     string
		StickyScheduleToStartTimeout       int32
		ClientLibraryVersion               string
		ClientFeatureVersion               string
		ClientImpl                         string
		AutoResetPoints                    *types.ResetPoints
		Memo                               map[string][]byte
		SearchAttributes                   map[string][]byte
		PartitionConfig                    map[string]string
		ExecutionStatus                    types.WorkflowExecutionStatus
		ScheduledExecutionTimestamp        int64 // unit is unix nano, used to record the actual execution timestamp if it's a cron workflow
		// for retry
		Attempt            int32
		HasRetryPolicy     bool
		InitialInterval    int32
		BackoffCoefficient float64
		JitterCoefficient  float64
		MaximumInterval    int32
		ExpirationTime     time.Time
		MaximumAttempts    int32
		NonRetriableErrors []string
		BranchToken        []byte
		// Cron
		IsCron            bool
		CronOverlapPolicy types.CronOverlapPolicy
		ExpirationSeconds int32 // TODO: is this field useful?
		CronSchedule      string

		ActiveClusterSelectionPolicy *types.ActiveClusterSelectionPolicy

		// Import
		ImportSourceExecution *types.WorkflowExecution
		ImportTimestamp       time.Time
		ImportInProgress      bool
	}

	// ExecutionStats is the statistics about workflow execution
	ExecutionStats struct {
		HistorySize int64
	}

	// ReplicationState represents mutable state information for global domains.
	// This information is used by replication protocol when applying events from remote clusters
	// TODO: remove this struct after all 2DC workflows complete
	ReplicationState struct {
		CurrentVersion      int64
		StartVersion        int64
		LastWriteVersion    int64
		LastWriteEventID    int64
		LastReplicationInfo map[string]*ReplicationInfo
	}

	// CurrentWorkflowExecution describes a current execution record
	CurrentWorkflowExecution struct {
		DomainID     string
		WorkflowID   string
		RunID        string
		State        int
		CurrentRunID string
	}

	// FailoverLevel contains corresponding start / end level
	FailoverLevel struct {
		StartTime    time.Time
		MinLevel     HistoryTaskKey
		CurrentLevel HistoryTaskKey
		MaxLevel     HistoryTaskKey
		DomainIDs    map[string]struct{}
	}

	// TransferTaskInfo describes a transfer task
	TransferTaskInfo struct {
		DomainID                string
		WorkflowID              string
		RunID                   string
		VisibilityTimestamp     time.Time
		TaskID                  int64
		TargetDomainID          string
		TargetDomainIDs         map[string]struct{} // used for ApplyParentPolicy request
		TargetWorkflowID        string
		TargetRunID             string
		TargetChildWorkflowOnly bool
		TaskList                string
		TaskType                int
		ScheduleID              int64
		Version                 int64
		RecordVisibility        bool
		OriginalTaskList        string
		OriginalTaskListKind    types.TaskListKind
		SemaphoreName           string
		SkipVisibility          bool
	}

	// CrossClusterTaskInfo describes a cross-cluster task
	// Cross cluster tasks are exactly like transfer tasks so
	// instead of creating another struct and duplicating the same
	// logic everywhere. We reuse TransferTaskInfo
	// This is a deprecated feature as of May 24
	CrossClusterTaskInfo = TransferTaskInfo

	// ReplicationTaskInfo describes the replication task created for replication of history events
	ReplicationTaskInfo struct {
		DomainID          string
		WorkflowID        string
		RunID             string
		TaskID            int64
		TaskType          int
		FirstEventID      int64
		NextEventID       int64
		Version           int64
		ScheduledID       int64
		BranchToken       []byte
		NewRunBranchToken []byte
		CreationTime      int64
	}

	// TimerTaskInfo describes a timer task.
	TimerTaskInfo struct {
		DomainID            string
		WorkflowID          string
		RunID               string
		VisibilityTimestamp time.Time
		TaskID              int64
		TaskType            int
		TimeoutType         int
		EventID             int64
		ScheduleAttempt     int64
		Version             int64
		TaskList            string
	}

	// TaskListInfo describes a state of a task list implementation.
	TaskListInfo struct {
		DomainID                string
		Name                    string
		TaskType                int
		RangeID                 int64
		AckLevel                int64
		Kind                    int
		Expiry                  time.Time
		LastUpdated             time.Time
		AdaptivePartitionConfig *TaskListPartitionConfig
	}

	TaskListPartition struct {
		IsolationGroups []string
	}

	// TaskListPartitionConfig represents the configuration for task list partitions.
	TaskListPartitionConfig struct {
		Version         int64
		ReadPartitions  map[int]*TaskListPartition
		WritePartitions map[int]*TaskListPartition
	}

	// TaskInfo describes either activity or decision task
	TaskInfo struct {
		DomainID                      string
		WorkflowID                    string
		RunID                         string
		TaskID                        int64
		ScheduleID                    int64
		ScheduleToStartTimeoutSeconds int32
		Expiry                        time.Time
		CreatedTime                   time.Time
		PartitionConfig               map[string]string
	}

	// TaskKey gives primary key info for a specific task
	TaskKey struct {
		DomainID     string
		TaskListName string
		TaskType     int
		TaskID       int64
	}

	// ReplicationInfo represents the information stored for last replication event details per cluster
	ReplicationInfo struct {
		Version     int64
		LastEventID int64
	}

	// VersionHistoryItem contains the event id and the associated version
	VersionHistoryItem struct {
		EventID int64
		Version int64
	}

	// VersionHistory provides operations on version history
	VersionHistory struct {
		BranchToken []byte
		Items       []*VersionHistoryItem
	}

	// VersionHistories contains a set of VersionHistory
	VersionHistories struct {
		CurrentVersionHistoryIndex int
		Histories                  []*VersionHistory
	}

	// WorkflowMutableState indicates workflow related state
	WorkflowMutableState struct {
		ActivityInfos       map[int64]*ActivityInfo
		TimerInfos          map[string]*TimerInfo
		ChildExecutionInfos map[int64]*ChildExecutionInfo
		RequestCancelInfos  map[int64]*RequestCancelInfo
		SignalInfos         map[int64]*SignalInfo
		SemaphoreInfos      map[int64]*SemaphoreInfo
		SignalRequestedIDs  map[string]struct{}
		ExecutionInfo       *WorkflowExecutionInfo
		ExecutionStats      *ExecutionStats
		BufferedEvents      []*types.HistoryEvent
		VersionHistories    *VersionHistories
		ReplicationState    *ReplicationState // TODO: remove this after all 2DC workflows complete
		Checksum            checksum.Checksum
	}

	// ActivityInfo details.
	ActivityInfo struct {
		Version                  int64
		ScheduleID               int64
		ScheduledEventBatchID    int64
		ScheduledEvent           *types.HistoryEvent
		ScheduledTime            time.Time
		StartedID                int64
		StartedEvent             *types.HistoryEvent
		StartedTime              time.Time
		DomainID                 string
		ActivityID               string
		RequestID                string
		Details                  []byte
		ScheduleToStartTimeout   int32
		ScheduleToCloseTimeout   int32
		StartToCloseTimeout      int32
		HeartbeatTimeout         int32
		CancelRequested          bool
		CancelRequestID          int64
		LastHeartBeatUpdatedTime time.Time
		TimerTaskStatus          int32
		// For retry
		Attempt                  int32
		StartedIdentity          string
		TaskList                 string
		TaskListKind             types.TaskListKind
		HasRetryPolicy           bool
		InitialInterval          int32
		BackoffCoefficient       float64
		JitterCoefficient        float64
		MaximumInterval          int32
		ExpirationTime           time.Time
		MaximumAttempts          int32
		NonRetriableErrors       []string
		LastFailureReason        string
		LastWorkerIdentity       string
		LastFailureDetails       []byte
		LastFailureCategory      types.FailureCategory
		LastRetryIntervalSeconds int32
		// Not written to database - This is used only for deduping heartbeat timer creation
		LastHeartbeatTimeoutVisibilityInSeconds int64
	}

	// TimerInfo details - metadata about user timer info.
	TimerInfo struct {
		Version    int64
		TimerID    string
		StartedID  int64
		ExpiryTime time.Time
		TaskStatus int64
	}

	// ChildExecutionInfo has details for pending child executions.
	ChildExecutionInfo struct {
		Version               int64
		InitiatedID           int64
		InitiatedEventBatchID int64
		InitiatedEvent        *types.HistoryEvent
		StartedID             int64
		StartedWorkflowID     string
		StartedRunID          string
		StartedEvent          *types.HistoryEvent
		CreateRequestID       string
		DomainID              string
		DomainNameDEPRECATED  string // deprecated: please use DomainID field instead
		WorkflowTypeName      string
		ParentClosePolicy     types.ParentClosePolicy
	}

	// RequestCancelInfo has details for pending external workflow cancellations
	RequestCancelInfo struct {
		Version               int64
		InitiatedEventBatchID int64
		InitiatedID           int64
		CancelRequestID       string
	}

	// SignalInfo has details for pending external workflow signal
	SignalInfo struct {
		Version               int64
		InitiatedEventBatchID int64
		InitiatedID           int64
		SignalRequestID       string
		SignalName            string
		Input                 []byte
		Control               []byte
	}

	// SemaphoreInfo is one hold a run has on a semaphore: a token it asked for, or holds.
	SemaphoreInfo struct {
		Version       int64
		InitiatedID   int64
		SemaphoreName string
		OwnerID       string
		// TokenID is the granted slot. Token ids start at 1, so a non-positive
		// value means no token yet: the acquire is still waiting.
		TokenID int
		// AcquireDeadline is when a waiting acquire gives up.
		AcquireDeadline time.Time
	}

	// CreateShardRequest is used to create a shard in executions table
	CreateShardRequest struct {
		ShardInfo *ShardInfo
	}

	// GetShardRequest is used to get shard information
	GetShardRequest struct {
		ShardID int
	}

	// GetShardResponse is the response to GetShard
	GetShardResponse struct {
		ShardInfo *ShardInfo
	}

	// UpdateShardRequest is used to update shard information
	UpdateShardRequest struct {
		ShardInfo       *ShardInfo
		PreviousRangeID int64
	}

	// AcquireShardRequest is used to take ownership of a shard
	AcquireShardRequest struct {
		ShardID int
		// PreviousRangeID is the range ID the caller read from the shard row.
		// The shard is acquired with range ID PreviousRangeID+1.
		PreviousRangeID int64
	}

	// AcquireShardResponse is the response to AcquireShard
	AcquireShardResponse struct {
		// ShardInfo is the shard row read after the range ID was fenced.
		// ShardInfo.RangeID is PreviousRangeID+1.
		ShardInfo *ShardInfo
	}

	// CreateWorkflowExecutionRequest is used to write a new workflow execution
	CreateWorkflowExecutionRequest struct {
		ShardID ShardID
		RangeID int64

		Mode CreateWorkflowMode

		PreviousRunID            string
		PreviousLastWriteVersion int64

		NewWorkflowSnapshot WorkflowSnapshot

		WorkflowRequestMode CreateWorkflowRequestMode
		DomainName          string
	}

	// CreateWorkflowExecutionResponse is the response to CreateWorkflowExecutionRequest
	CreateWorkflowExecutionResponse struct {
		MutableStateUpdateSessionStats *MutableStateUpdateSessionStats
	}

	// GetWorkflowExecutionRequest is used to retrieve the info of a workflow execution
	GetWorkflowExecutionRequest struct {
		ShardID    ShardID
		DomainID   string
		Execution  types.WorkflowExecution
		DomainName string
		RangeID    int64
	}

	// GetWorkflowExecutionResponse is the response to GetWorkflowExecutionRequest
	GetWorkflowExecutionResponse struct {
		State             *WorkflowMutableState
		MutableStateStats *MutableStateStats
	}

	// GetCurrentExecutionRequest is used to retrieve the current RunId for an execution
	GetCurrentExecutionRequest struct {
		ShardID    ShardID
		DomainID   string
		WorkflowID string
		DomainName string
	}

	// ListCurrentExecutionsRequest is request to ListCurrentExecutions
	ListCurrentExecutionsRequest struct {
		ShardID   ShardID
		PageSize  int
		PageToken []byte
	}

	// ListCurrentExecutionsResponse is the response to ListCurrentExecutionsRequest
	ListCurrentExecutionsResponse struct {
		Executions []*CurrentWorkflowExecution
		PageToken  []byte
	}

	// IsWorkflowExecutionExistsRequest is used to check if the concrete execution exists
	IsWorkflowExecutionExistsRequest struct {
		ShardID    ShardID
		DomainID   string
		DomainName string
		WorkflowID string
		RunID      string
	}

	// ListConcreteExecutionsRequest is request to ListConcreteExecutions
	ListConcreteExecutionsRequest struct {
		ShardID   ShardID
		PageSize  int
		PageToken []byte
	}

	// ListConcreteExecutionsResponse is response to ListConcreteExecutions
	ListConcreteExecutionsResponse struct {
		Executions []*ListConcreteExecutionsEntity
		PageToken  []byte
	}

	// ListConcreteExecutionsEntity is a single entity in ListConcreteExecutionsResponse
	ListConcreteExecutionsEntity struct {
		ExecutionInfo    *WorkflowExecutionInfo
		VersionHistories *VersionHistories
	}

	// GetCurrentExecutionResponse is the response to GetCurrentExecution
	GetCurrentExecutionResponse struct {
		StartRequestID   string
		RunID            string
		State            int
		CloseStatus      int
		LastWriteVersion int64
	}

	// IsWorkflowExecutionExistsResponse is the response to IsWorkflowExecutionExists
	IsWorkflowExecutionExistsResponse struct {
		Exists bool
	}

	// UpdateWorkflowExecutionRequest is used to update a workflow execution
	UpdateWorkflowExecutionRequest struct {
		ShardID ShardID
		RangeID int64

		Mode UpdateWorkflowMode

		UpdateWorkflowMutation WorkflowMutation

		NewWorkflowSnapshot *WorkflowSnapshot

		WorkflowRequestMode CreateWorkflowRequestMode

		Encoding constants.EncodingType // optional binary encoding type

		DomainName string
	}

	// ConflictResolveWorkflowExecutionRequest is used to reset workflow execution state for a single run
	ConflictResolveWorkflowExecutionRequest struct {
		ShardID ShardID
		RangeID int64

		Mode ConflictResolveWorkflowMode

		// workflow to be reset
		ResetWorkflowSnapshot WorkflowSnapshot

		// maybe new workflow
		NewWorkflowSnapshot *WorkflowSnapshot

		// current workflow
		CurrentWorkflowMutation *WorkflowMutation

		WorkflowRequestMode CreateWorkflowRequestMode

		Encoding constants.EncodingType // optional binary encoding type

		DomainName string
	}

	// WorkflowEvents is used as generic workflow history events transaction container
	WorkflowEvents struct {
		DomainID    string
		WorkflowID  string
		RunID       string
		BranchToken []byte
		Events      []*types.HistoryEvent
	}

	// WorkflowRequest is used as requestID and it's corresponding failover version container
	WorkflowRequest struct {
		RequestID   string
		Version     int64
		RequestType WorkflowRequestType
	}

	// WorkflowMutation is used as generic workflow execution state mutation
	WorkflowMutation struct {
		ExecutionInfo    *WorkflowExecutionInfo
		ExecutionStats   *ExecutionStats
		VersionHistories *VersionHistories

		UpsertActivityInfos       []*ActivityInfo
		DeleteActivityInfos       []int64
		RewriteActivityInfos      []*ActivityInfo
		UpsertTimerInfos          []*TimerInfo
		DeleteTimerInfos          []string
		RewriteTimerInfos         []*TimerInfo
		UpsertChildExecutionInfos []*ChildExecutionInfo
		DeleteChildExecutionInfos []int64
		UpsertRequestCancelInfos  []*RequestCancelInfo
		DeleteRequestCancelInfos  []int64
		UpsertSignalInfos         []*SignalInfo
		DeleteSignalInfos         []int64
		UpsertSemaphoreInfos      []*SemaphoreInfo
		DeleteSemaphoreInfos      []int64
		UpsertSignalRequestedIDs  []string
		DeleteSignalRequestedIDs  []string
		NewBufferedEvents         []*types.HistoryEvent
		ClearBufferedEvents       bool

		TasksByCategory map[HistoryTaskCategory][]Task

		WorkflowRequests []*WorkflowRequest

		Condition int64
		Checksum  checksum.Checksum
	}

	// WorkflowSnapshot is used as generic workflow execution state snapshot
	WorkflowSnapshot struct {
		ExecutionInfo    *WorkflowExecutionInfo
		ExecutionStats   *ExecutionStats
		VersionHistories *VersionHistories

		ActivityInfos       []*ActivityInfo
		TimerInfos          []*TimerInfo
		ChildExecutionInfos []*ChildExecutionInfo
		RequestCancelInfos  []*RequestCancelInfo
		SignalInfos         []*SignalInfo
		SemaphoreInfos      []*SemaphoreInfo
		SignalRequestedIDs  []string

		TasksByCategory map[HistoryTaskCategory][]Task

		WorkflowRequests []*WorkflowRequest

		Condition int64
		Checksum  checksum.Checksum
	}

	// DeleteWorkflowExecutionRequest is used to delete a workflow execution
	DeleteWorkflowExecutionRequest struct {
		ShardID    ShardID
		DomainID   string
		WorkflowID string
		RunID      string
		DomainName string
	}

	// DeleteCurrentWorkflowExecutionRequest is used to delete the current workflow execution
	DeleteCurrentWorkflowExecutionRequest struct {
		ShardID    ShardID
		DomainID   string
		WorkflowID string
		RunID      string
		DomainName string
	}

	// GetActiveClusterSelectionPolicyRequest is used to get the active cluster selection policy
	GetActiveClusterSelectionPolicyRequest struct {
		ShardID    ShardID
		DomainID   string
		WorkflowID string
		RunID      string
	}

	// DeleteActiveClusterSelectionPolicyRequest is used to delete the active cluster selection policy
	DeleteActiveClusterSelectionPolicyRequest struct {
		ShardID    ShardID
		DomainID   string
		WorkflowID string
		RunID      string
	}

	// PutReplicationTaskToDLQRequest is used to put a replication task to dlq
	PutReplicationTaskToDLQRequest struct {
		ShardID           ShardID
		SourceClusterName string
		TaskInfo          *ReplicationTaskInfo
		DomainName        string
		Task              *types.ReplicationTask
	}

	// GetReplicationTasksFromDLQRequest is used to get replication tasks from dlq
	GetReplicationTasksFromDLQRequest struct {
		ShardID           ShardID
		SourceClusterName string
		ReadLevel         int64
		MaxReadLevel      int64
		BatchSize         int
		NextPageToken     []byte
	}

	// ReplicationDLQTask pairs DLQ task metadata with its hydrated full task payload.
	// Task may be nil for entries with no stored payload or whose payload could not be hydrated.
	ReplicationDLQTask struct {
		Info *ReplicationTaskInfo
		Task *types.ReplicationTask
	}

	// GetReplicationDLQTasksResponse is returned by GetReplicationDLQTasks.
	GetReplicationDLQTasksResponse struct {
		Tasks         []*ReplicationDLQTask
		NextPageToken []byte
	}

	// GetReplicationDLQSizeRequest is used to get one replication task from dlq
	GetReplicationDLQSizeRequest struct {
		ShardID           ShardID
		SourceClusterName string
	}

	// DeleteReplicationTaskFromDLQRequest is used to delete replication task from DLQ
	DeleteReplicationTaskFromDLQRequest struct {
		ShardID           ShardID
		SourceClusterName string
		TaskID            int64
	}

	// RangeDeleteReplicationTaskFromDLQRequest is used to delete replication tasks from DLQ
	RangeDeleteReplicationTaskFromDLQRequest struct {
		ShardID              ShardID
		SourceClusterName    string
		InclusiveBeginTaskID int64
		ExclusiveEndTaskID   int64
		PageSize             int
	}

	// RangeDeleteReplicationTaskFromDLQResponse is the response of RangeDeleteReplicationTaskFromDLQ
	RangeDeleteReplicationTaskFromDLQResponse struct {
		TasksCompleted int
	}

	// GetReplicationDLQSizeResponse is the response for GetReplicationDLQSize
	GetReplicationDLQSizeResponse struct {
		Size int64
	}

	// GetHistoryTasksRequest is used to get history tasks
	GetHistoryTasksRequest struct {
		ShardID             ShardID
		TaskCategory        HistoryTaskCategory
		InclusiveMinTaskKey HistoryTaskKey
		ExclusiveMaxTaskKey HistoryTaskKey
		PageSize            int
		NextPageToken       []byte
	}

	// GetHistoryTasksResponse is the response for GetHistoryTasks
	GetHistoryTasksResponse struct {
		Tasks         []Task
		NextPageToken []byte
	}

	// CompleteHistoryTaskRequest is used to complete one or more history tasks of the same category.
	// Cassandra batches multi-key requests into a single LoggedBatch.
	CompleteHistoryTaskRequest struct {
		ShardID      ShardID
		TaskCategory HistoryTaskCategory
		TaskKeys     []HistoryTaskKey
	}

	// FetchWorkflowTimerTasksForCleanupRequest identifies the workflow whose timer tracking
	// column should be read to find tasks eligible for cleanup.
	FetchWorkflowTimerTasksForCleanupRequest struct {
		ShardID    ShardID
		DomainID   string
		WorkflowID string
		RunID      string
	}

	// RangeCompleteHistoryTaskRequest is used to complete a range of history tasks
	RangeCompleteHistoryTaskRequest struct {
		ShardID             ShardID
		TaskCategory        HistoryTaskCategory
		InclusiveMinTaskKey HistoryTaskKey
		ExclusiveMaxTaskKey HistoryTaskKey
		PageSize            int
	}

	RangeCompleteHistoryTaskResponse struct {
		TasksCompleted int
	}

	// LeaseTaskListRequest is used to request lease of a task list
	LeaseTaskListRequest struct {
		DomainID         string
		DomainName       string
		TaskList         string
		TaskType         int
		TaskListKind     int
		RangeID          int64
		CurrentTimeStamp time.Time
	}

	// LeaseTaskListResponse is response to LeaseTaskListRequest
	LeaseTaskListResponse struct {
		TaskListInfo *TaskListInfo
	}

	GetTaskListRequest struct {
		DomainID   string
		DomainName string
		TaskList   string
		TaskType   int
	}

	GetTaskListResponse struct {
		TaskListInfo *TaskListInfo
	}

	// UpdateTaskListRequest is used to update task list implementation information
	UpdateTaskListRequest struct {
		TaskListInfo     *TaskListInfo
		DomainName       string
		CurrentTimeStamp time.Time
	}

	// UpdateTaskListResponse is the response to UpdateTaskList
	UpdateTaskListResponse struct {
	}

	// ListTaskListRequest contains the request params needed to invoke ListTaskList API
	ListTaskListRequest struct {
		PageSize  int
		PageToken []byte
	}

	// ListTaskListResponse is the response from ListTaskList API
	ListTaskListResponse struct {
		Items         []TaskListInfo
		NextPageToken []byte
	}

	// DeleteTaskListRequest contains the request params needed to invoke DeleteTaskList API
	DeleteTaskListRequest struct {
		DomainID     string
		DomainName   string
		TaskListName string
		TaskListType int
		RangeID      int64
	}

	GetTaskListSizeRequest struct {
		DomainID     string
		DomainName   string
		TaskListName string
		TaskListType int
		AckLevel     int64
	}

	GetTaskListSizeResponse struct {
		Size int64
	}

	// CreateTasksRequest is used to create a new task for a workflow execution
	CreateTasksRequest struct {
		TaskListInfo     *TaskListInfo
		Tasks            []*CreateTaskInfo
		DomainName       string
		CurrentTimeStamp time.Time
	}

	// CreateTaskInfo describes a task to be created in CreateTasksRequest
	CreateTaskInfo struct {
		Data   *TaskInfo
		TaskID int64
	}

	// CreateTasksResponse is the response to CreateTasksRequest
	CreateTasksResponse struct {
	}

	// GetTasksRequest is used to retrieve tasks of a task list
	GetTasksRequest struct {
		DomainID     string
		TaskList     string
		TaskType     int
		ReadLevel    int64  // range exclusive
		MaxReadLevel *int64 // optional: range inclusive when specified
		BatchSize    int
		DomainName   string
	}

	// GetTasksResponse is the response to GetTasksRequests
	GetTasksResponse struct {
		Tasks []*TaskInfo
	}

	// CompleteTaskRequest is used to complete a task
	CompleteTaskRequest struct {
		TaskList   *TaskListInfo
		TaskID     int64
		DomainName string
	}

	// CompleteTasksLessThanRequest contains the request params needed to invoke CompleteTasksLessThan API
	CompleteTasksLessThanRequest struct {
		DomainID     string
		TaskListName string
		TaskType     int
		TaskID       int64 // Tasks less than or equal to this ID will be completed
		Limit        int   // Limit on the max number of tasks that can be completed. Required param
		DomainName   string
	}

	// CompleteTasksLessThanResponse is the response of CompleteTasksLessThan
	CompleteTasksLessThanResponse struct {
		TasksCompleted int
	}

	// GetOrphanTasksRequest contains the request params need to invoke the GetOrphanTasks API
	GetOrphanTasksRequest struct {
		Limit int
	}

	// GetOrphanTasksResponse is the response to GetOrphanTasksRequests
	GetOrphanTasksResponse struct {
		Tasks []*TaskKey
	}

	// DomainInfo describes the domain entity
	DomainInfo struct {
		ID          string
		Name        string
		Status      int
		Description string
		OwnerEmail  string
		Data        map[string]string
	}

	// DomainConfig describes the domain configuration
	DomainConfig struct {
		// NOTE: this retention is in days, not in seconds
		Retention                int32
		EmitMetric               bool
		HistoryArchivalStatus    types.ArchivalStatus
		HistoryArchivalURI       string
		VisibilityArchivalStatus types.ArchivalStatus
		VisibilityArchivalURI    string
		BadBinaries              types.BadBinaries
		IsolationGroups          types.IsolationGroupConfiguration
		AsyncWorkflowConfig      types.AsyncWorkflowConfiguration
	}

	// DomainReplicationConfig describes the cross DC domain replication configuration
	DomainReplicationConfig struct {
		Clusters []*ClusterReplicationConfig

		// ActiveClusterName is the name of the cluster that the domain is active in.
		// Required for all global domains (both active-passive and active-active).
		// For active-passive domains, this is the single active cluster.
		// For active-active domains this is the default cluster whenever a ClusterAttribute is not provided
		ActiveClusterName string

		// ActiveClusters is only applicable for active-active domains.
		// When this is set, the domain is considered active-active and workflows are routed
		// based on their ClusterAttributes.
		ActiveClusters *types.ActiveClusters
	}

	// ClusterReplicationConfig describes the cross DC cluster replication configuration
	ClusterReplicationConfig struct {
		ClusterName string
		// Note: if adding new properties of non-primitive types, remember to update GetCopy()
	}

	// CreateDomainRequest is used to create the domain
	CreateDomainRequest struct {
		Info              *DomainInfo
		Config            *DomainConfig
		ReplicationConfig *DomainReplicationConfig
		IsGlobalDomain    bool
		ConfigVersion     int64
		FailoverVersion   int64
		LastUpdatedTime   int64
		CurrentTimeStamp  time.Time
	}

	// CreateDomainResponse is the response for CreateDomain
	CreateDomainResponse struct {
		ID string
	}

	// GetDomainRequest is used to read domain
	GetDomainRequest struct {
		ID   string
		Name string
	}

	// GetDomainResponse is the response for GetDomain
	GetDomainResponse struct {
		Info                        *DomainInfo
		Config                      *DomainConfig
		ReplicationConfig           *DomainReplicationConfig
		IsGlobalDomain              bool
		ConfigVersion               int64
		FailoverVersion             int64
		FailoverNotificationVersion int64
		PreviousFailoverVersion     int64
		FailoverEndTime             *int64
		LastUpdatedTime             int64
		NotificationVersion         int64
	}

	// UpdateDomainRequest is used to update domain
	UpdateDomainRequest struct {
		Info                        *DomainInfo
		Config                      *DomainConfig
		ReplicationConfig           *DomainReplicationConfig
		ConfigVersion               int64
		FailoverVersion             int64
		FailoverNotificationVersion int64
		PreviousFailoverVersion     int64
		FailoverEndTime             *int64
		LastUpdatedTime             int64
		NotificationVersion         int64
	}

	// DeleteDomainRequest is used to delete domain entry from domains table
	DeleteDomainRequest struct {
		ID string
	}

	// DeleteDomainByNameRequest is used to delete domain entry from domains_by_name table
	DeleteDomainByNameRequest struct {
		Name string
	}

	// ListDomainsRequest is used to list domains
	ListDomainsRequest struct {
		PageSize      int
		NextPageToken []byte
	}

	// ListDomainsResponse is the response for GetDomain
	ListDomainsResponse struct {
		Domains       []*GetDomainResponse
		NextPageToken []byte
	}

	// GetMetadataResponse is the response for GetMetadata
	GetMetadataResponse struct {
		NotificationVersion int64
	}

	// CreateDomainAuditLogRequest is used to create a domain audit log entry
	CreateDomainAuditLogRequest struct {
		DomainID      string
		EventID       string // must be a UUID v7
		StateBefore   *GetDomainResponse
		StateAfter    *GetDomainResponse
		OperationType DomainAuditOperationType
		CreatedTime   time.Time
		Identity      string
		IdentityType  string
		Comment       string
	}

	// CreateDomainAuditLogResponse is the response for CreateDomainAuditLog
	CreateDomainAuditLogResponse struct {
		EventID string
	}

	// GetDomainAuditLogsRequest is used to get domain audit logs
	GetDomainAuditLogsRequest struct {
		DomainID       string
		OperationType  DomainAuditOperationType
		MinCreatedTime *time.Time
		MaxCreatedTime *time.Time
		PageSize       int
		NextPageToken  []byte
	}

	// GetDomainAuditLogsResponse is the response for GetDomainAuditLogs
	GetDomainAuditLogsResponse struct {
		AuditLogs     []*DomainAuditLog
		NextPageToken []byte
	}

	// DomainAuditLog represents a single domain audit log entry
	DomainAuditLog struct {
		EventID         string
		DomainID        string
		StateBefore     *GetDomainResponse
		StateAfter      *GetDomainResponse
		OperationType   DomainAuditOperationType
		CreatedTime     time.Time
		LastUpdatedTime time.Time
		Identity        string
		IdentityType    string
		Comment         string
	}

	// SemaphoreMetadata is the identity and configuration of a distributed semaphore
	SemaphoreMetadata struct {
		DomainID      string
		SemaphoreName string
		Size          int
		BucketSize    int
		CreatedTime   time.Time
	}

	// CreateSemaphoreRequest is used to create a semaphore's metadata
	CreateSemaphoreRequest struct {
		DomainID      string
		SemaphoreName string
		Size          int
		BucketSize    int
	}

	// CreateSemaphoreResponse is the response for CreateSemaphore
	CreateSemaphoreResponse struct {
		Semaphore *SemaphoreMetadata
	}

	// GetSemaphoreRequest is used to read a semaphore's metadata
	GetSemaphoreRequest struct {
		DomainID      string
		SemaphoreName string
	}

	// GetSemaphoreResponse is the response for GetSemaphore
	GetSemaphoreResponse struct {
		Semaphore *SemaphoreMetadata
	}

	// ListSemaphoresRequest lists the semaphores in a domain
	ListSemaphoresRequest struct {
		DomainID      string
		PageSize      int
		NextPageToken []byte
	}

	// ListSemaphoresResponse is the response for ListSemaphores
	ListSemaphoresResponse struct {
		Semaphores    []*SemaphoreMetadata
		NextPageToken []byte
	}

	// SemaphoreOwnership is one ownership record of the semaphore_tokens table,
	// in either of its two forms: a forward "token" row per slot
	// (TokenID -> Holder, empty when the slot is free) or a reverse "owner" row
	// per hold (OwnerID -> HeldToken).
	SemaphoreOwnership struct {
		// RowType says which of the two row shapes this is, so a reader doesn't have to tell
		// them apart by which fields happen to be zero. Set on every read.
		RowType       SemaphoreRowType
		DomainID      string
		SemaphoreName string
		Bucket        int
		TokenID       int
		OwnerID       string
		Holder        string
		HeldToken     int
		UpdatedTime   time.Time
	}

	// GrantSemaphoreTokenRequest claims a slot for an owner via a conditional
	// batch (grant only if the slot is free or has never been granted).
	GrantSemaphoreTokenRequest struct {
		DomainID      string
		SemaphoreName string
		Bucket        int
		TokenID       int
		OwnerID       string
	}

	// GrantSemaphoreTokenResponse reports the outcome of a conditional grant. A
	// grant that does not apply is not an error; Outcome says why.
	GrantSemaphoreTokenResponse struct {
		Outcome SemaphoreGrantOutcome
		// HeldToken is set only when Outcome is SemaphoreGrantAlreadyHeld.
		HeldToken int
	}

	// ReleaseSemaphoreTokenRequest frees a slot via a guarded batch (clear only
	// if the slot is still held by this owner).
	ReleaseSemaphoreTokenRequest struct {
		DomainID      string
		SemaphoreName string
		Bucket        int
		TokenID       int
		OwnerID       string
	}

	// ReleaseSemaphoreTokenResponse reports whether the guarded release applied.
	// Applied == false is a best-effort no-op (something else already touched
	// the slot); it is not an error.
	ReleaseSemaphoreTokenResponse struct {
		Applied bool
	}

	// GetSemaphoreOwnershipByTokenRequest reads a slot's forward row by token id.
	GetSemaphoreOwnershipByTokenRequest struct {
		DomainID      string
		SemaphoreName string
		Bucket        int
		TokenID       int
	}

	// GetSemaphoreOwnershipByTokenResponse is the response for GetSemaphoreOwnershipByToken.
	GetSemaphoreOwnershipByTokenResponse struct {
		Ownership *SemaphoreOwnership
	}

	// GetSemaphoreOwnershipByOwnerRequest reads a hold's reverse row by owner id.
	GetSemaphoreOwnershipByOwnerRequest struct {
		DomainID      string
		SemaphoreName string
		Bucket        int
		OwnerID       string
	}

	// GetSemaphoreOwnershipByOwnerResponse is the response for GetSemaphoreOwnershipByOwner.
	GetSemaphoreOwnershipByOwnerResponse struct {
		Ownership *SemaphoreOwnership
	}

	// ScanSemaphoreBucketRequest scans a bucket's token rows, paginated, so a bucket owner can
	// rebuild its in-memory state.
	ScanSemaphoreBucketRequest struct {
		DomainID      string
		SemaphoreName string
		Bucket        int
		PageSize      int
		NextPageToken []byte
	}

	// ScanSemaphoreBucketResponse is the response for ScanSemaphoreBucket. Ownerships holds token
	// rows only, in token id order.
	ScanSemaphoreBucketResponse struct {
		Ownerships    []*SemaphoreOwnership
		NextPageToken []byte
	}

	// SemaphoreTask is one queued acquire waiting for a token, in a semaphore bucket's FIFO queue.
	SemaphoreTask struct {
		TaskID     int64
		WorkflowID string
		RunID      string
		HoldID     int64
		// AcquireDeadline is nil when the task has no deadline (never skipped, no expiry).
		AcquireDeadline *time.Time
		CreatedTime     time.Time
	}

	// ClaimSemaphoreTaskBucketRequest claims (or renews) single-writer ownership of a bucket by
	// bumping the control row's range_id. It creates the control row if the bucket is new.
	ClaimSemaphoreTaskBucketRequest struct {
		DomainID      string
		SemaphoreName string
		Bucket        int
		// RangeID is the range_id the caller believes it currently holds. Zero means the caller
		// holds nothing and is taking the bucket from whoever has it. A non-zero value that no
		// longer matches the control row returns ConditionFailedError instead of taking it back,
		// which is how an owner that has already lost the bucket finds out.
		RangeID int64
	}

	// ClaimSemaphoreTaskBucketResponse returns the bucket's fence and cursor after the claim.
	ClaimSemaphoreTaskBucketResponse struct {
		RangeID  int64
		AckLevel int64
	}

	// GetSemaphoreTaskBucketStateRequest reads a bucket's control row.
	GetSemaphoreTaskBucketStateRequest struct {
		DomainID      string
		SemaphoreName string
		Bucket        int
	}

	// GetSemaphoreTaskBucketStateResponse is the response for GetSemaphoreTaskBucketState.
	GetSemaphoreTaskBucketStateResponse struct {
		RangeID  int64
		AckLevel int64
	}

	// UpdateSemaphoreTaskBucketStateRequest advances the ack_level cursor, fenced by the current RangeID.
	UpdateSemaphoreTaskBucketStateRequest struct {
		DomainID      string
		SemaphoreName string
		Bucket        int
		RangeID       int64
		AckLevel      int64
	}

	// UpdateSemaphoreTaskBucketStateResponse is the response for UpdateSemaphoreTaskBucketState.
	UpdateSemaphoreTaskBucketStateResponse struct{}

	// CreateSemaphoreTasksRequest enqueues task rows, fenced by the bucket's RangeID.
	CreateSemaphoreTasksRequest struct {
		DomainID      string
		SemaphoreName string
		Bucket        int
		RangeID       int64
		Tasks         []*SemaphoreTask
	}

	// CreateSemaphoreTasksResponse is the response for CreateSemaphoreTasks.
	CreateSemaphoreTasksResponse struct{}

	// GetSemaphoreTasksRequest reads task rows in (ReadLevel, MaxReadLevel].
	GetSemaphoreTasksRequest struct {
		DomainID      string
		SemaphoreName string
		Bucket        int
		// ReadLevel is the exclusive lower bound (typically the ack_level).
		ReadLevel int64
		// MaxReadLevel is the inclusive upper bound.
		MaxReadLevel int64
		BatchSize    int
	}

	// GetSemaphoreTasksResponse is the response for GetSemaphoreTasks.
	GetSemaphoreTasksResponse struct {
		Tasks []*SemaphoreTask
	}

	// RangeCompleteSemaphoreTasksRequest range-deletes granted/expired tasks in (ReadLevel, AckLevel].
	RangeCompleteSemaphoreTasksRequest struct {
		DomainID      string
		SemaphoreName string
		Bucket        int
		// ReadLevel is the exclusive lower bound of the delete range.
		ReadLevel int64
		// AckLevel is the inclusive upper bound of the delete range.
		AckLevel int64
	}

	// RangeCompleteSemaphoreTasksResponse reports how many rows were deleted, or
	// UnknownNumRowsAffected when the backend cannot report it.
	RangeCompleteSemaphoreTasksResponse struct {
		RowsDeleted int
	}

	// GetSemaphoreTasksCountRequest counts task rows with task_id > ReadLevel.
	GetSemaphoreTasksCountRequest struct {
		DomainID      string
		SemaphoreName string
		Bucket        int
		ReadLevel     int64
	}

	// GetSemaphoreTasksCountResponse is the response for GetSemaphoreTasksCount.
	GetSemaphoreTasksCountResponse struct {
		Count int64
	}

	// MutableStateStats is the size stats for MutableState
	MutableStateStats struct {
		// Total size of mutable state
		MutableStateSize int

		// Breakdown of size into more granular stats
		ExecutionInfoSize  int
		ActivityInfoSize   int
		TimerInfoSize      int
		ChildInfoSize      int
		SignalInfoSize     int
		BufferedEventsSize int

		// Item count for various information captured within mutable state
		ActivityInfoCount      int
		TimerInfoCount         int
		ChildInfoCount         int
		SignalInfoCount        int
		RequestCancelInfoCount int
		BufferedEventsCount    int
	}

	// MutableStateUpdateSessionStats is size stats for mutableState updating session
	MutableStateUpdateSessionStats struct {
		MutableStateSize int // Total size of mutable state update

		// Breakdown of mutable state size update for more granular stats
		ExecutionInfoSize  int
		ActivityInfoSize   int
		TimerInfoSize      int
		ChildInfoSize      int
		SignalInfoSize     int
		BufferedEventsSize int

		// Item counts in this session update
		ActivityInfoCount      int
		TimerInfoCount         int
		ChildInfoCount         int
		SignalInfoCount        int
		RequestCancelInfoCount int

		// Deleted item counts in this session update
		DeleteActivityInfoCount      int
		DeleteTimerInfoCount         int
		DeleteChildInfoCount         int
		DeleteSignalInfoCount        int
		DeleteRequestCancelInfoCount int

		TaskCountByCategory map[HistoryTaskCategory]int
	}

	// UpdateWorkflowExecutionResponse is response for UpdateWorkflowExecutionRequest
	UpdateWorkflowExecutionResponse struct {
		MutableStateUpdateSessionStats *MutableStateUpdateSessionStats
	}

	// ConflictResolveWorkflowExecutionResponse is response for ConflictResolveWorkflowExecutionRequest
	ConflictResolveWorkflowExecutionResponse struct {
		MutableStateUpdateSessionStats *MutableStateUpdateSessionStats
	}

	// AppendHistoryNodesRequest is used to append a batch of history nodes
	AppendHistoryNodesRequest struct {
		// true if this is the first append request to the branch
		IsNewBranch bool
		// the info for clean up data in background
		Info string
		// The branch to be appended
		BranchToken []byte
		// The batch of events to be appended. The first eventID will become the nodeID of this batch
		Events []*types.HistoryEvent
		// requested TransactionID for this write operation. For the same eventID, the node with larger TransactionID always wins
		TransactionID int64
		// optional binary encoding type
		Encoding constants.EncodingType
		// The shard to get history node data
		ShardID *int

		// DomainName to get metrics created with the domain
		DomainName string
	}

	// AppendHistoryNodesResponse is a response to AppendHistoryNodesRequest
	AppendHistoryNodesResponse struct {
		// The data blob that was persisted to database
		DataBlob DataBlob
	}

	// ReadHistoryBranchRequest is used to read a history branch
	ReadHistoryBranchRequest struct {
		// The branch to be read
		BranchToken []byte
		// Get the history nodes from MinEventID. Inclusive.
		MinEventID int64
		// Get the history nodes upto MaxEventID.  Exclusive.
		MaxEventID int64
		// Maximum number of batches of events per page. Not that number of events in a batch >=1, it is not number of events per page.
		// However for a single page, it is also possible that the returned events is less than PageSize (event zero events) due to stale events.
		PageSize int
		// Token to continue reading next page of history append transactions.  Pass in empty slice for first page
		NextPageToken []byte
		// The shard to get history branch data
		ShardID *int

		DomainName string
	}

	// ReadHistoryBranchResponse is the response to ReadHistoryBranchRequest
	ReadHistoryBranchResponse struct {
		// History events
		HistoryEvents []*types.HistoryEvent
		// Token to read next page if there are more events beyond page size.
		// Use this to set NextPageToken on ReadHistoryBranchRequest to read the next page.
		// Empty means we have reached the last page, not need to continue
		NextPageToken []byte
		// Size of history read from store
		Size int
		// the first_event_id of last loaded batch
		LastFirstEventID int64
	}

	// ReadHistoryBranchByBatchResponse is the response to ReadHistoryBranchRequest
	ReadHistoryBranchByBatchResponse struct {
		// History events by batch
		History []*types.History
		// Token to read next page if there are more events beyond page size.
		// Use this to set NextPageToken on ReadHistoryBranchRequest to read the next page.
		// Empty means we have reached the last page, not need to continue
		NextPageToken []byte
		// Size of history read from store
		Size int
		// the first_event_id of last loaded batch
		LastFirstEventID int64
	}

	// ReadRawHistoryBranchResponse is the response to ReadHistoryBranchRequest
	ReadRawHistoryBranchResponse struct {
		// HistoryEventBlobs history event blobs
		HistoryEventBlobs []*DataBlob
		// Token to read next page if there are more events beyond page size.
		// Use this to set NextPageToken on ReadHistoryBranchRequest to read the next page.
		// Empty means we have reached the last page, not need to continue
		NextPageToken []byte
		// Size of history read from store
		Size int
	}

	// ForkHistoryBranchRequest is used to fork a history branch
	ForkHistoryBranchRequest struct {
		// The base branch to fork from
		ForkBranchToken []byte
		// The nodeID to fork from, the new branch will start from ( inclusive ), the base branch will stop at(exclusive)
		// Application must provide a void forking nodeID, it must be a valid nodeID in that branch. A valid nodeID is the firstEventID of a valid batch of events.
		// And ForkNodeID > 1 because forking from 1 doesn't make any sense.
		ForkNodeID int64
		// the info for clean up data in background
		Info string
		// The shard to get history branch data
		ShardID *int
		// DomainName to create metrics for Domain Cost Attribution
		DomainName string
	}

	// ForkHistoryBranchResponse is the response to ForkHistoryBranchRequest
	ForkHistoryBranchResponse struct {
		// branchToken to represent the new branch
		NewBranchToken []byte
	}

	// CompleteForkBranchRequest is used to complete forking
	CompleteForkBranchRequest struct {
		// the new branch returned from ForkHistoryBranchRequest
		BranchToken []byte
		// true means the fork is success, will update the flag, otherwise will delete the new branch
		Success bool
		// The shard to update history branch data
		ShardID *int
	}

	// DeleteHistoryBranchRequest is used to remove a history branch
	DeleteHistoryBranchRequest struct {
		// branch to be deleted
		BranchToken []byte
		// The shard to delete history branch data
		ShardID *int
		// DomainName to generate metrics for Domain Cost Attribution
		DomainName string
	}

	// GetHistoryTreeRequest is used to retrieve branch info of a history tree
	GetHistoryTreeRequest struct {
		// A UUID of a tree
		TreeID string
		// Get data from this shard
		ShardID *int
		// optional: can provide treeID via branchToken if treeID is empty
		BranchToken []byte
		// DomainName to create metrics
		DomainName string
	}

	// HistoryBranchDetail contains detailed information of a branch
	HistoryBranchDetail struct {
		TreeID   string
		BranchID string
		ForkTime time.Time
		Info     string
	}

	// GetHistoryTreeResponse is a response to GetHistoryTreeRequest
	GetHistoryTreeResponse struct {
		// all branches of a tree
		Branches []*workflow.HistoryBranch
	}

	// GetAllHistoryTreeBranchesRequest is a request of GetAllHistoryTreeBranches
	GetAllHistoryTreeBranchesRequest struct {
		// pagination token
		NextPageToken []byte
		// maximum number of branches returned per page
		PageSize int
	}

	// GetAllHistoryTreeBranchesResponse is a response to GetAllHistoryTreeBranches
	GetAllHistoryTreeBranchesResponse struct {
		// pagination token
		NextPageToken []byte
		// all branches of all trees
		Branches []HistoryBranchDetail
	}

	// CreateFailoverMarkersRequest is request to create failover markers
	CreateFailoverMarkersRequest struct {
		ShardID          ShardID
		RangeID          int64
		Markers          []*FailoverMarkerTask
		CurrentTimeStamp time.Time
	}

	// CreateHistoryTasksRequest is a request to create history tasks directly in the
	// executions table, grouped by category. It is used to (re)inject tasks such as
	// transfer and timer tasks so the standard queue infrastructure processes them.
	CreateHistoryTasksRequest struct {
		ShardID          ShardID
		RangeID          int64
		TasksByCategory  map[HistoryTaskCategory][]Task
		CurrentTimeStamp time.Time
	}

	// FetchDynamicConfigResponse is a response to FetchDynamicConfigResponse
	FetchDynamicConfigResponse struct {
		Snapshot *DynamicConfigSnapshot
	}

	// UpdateDynamicConfigRequest is a request to update dynamic config with snapshot
	UpdateDynamicConfigRequest struct {
		Snapshot *DynamicConfigSnapshot
	}

	DynamicConfigSnapshot struct {
		Version int64
		Values  *types.DynamicConfigBlob
	}

	// Closeable is an interface for any entity that supports a close operation to release resources
	Closeable interface {
		Close()
	}

	// ShardManager is used to manage all shards
	ShardManager interface {
		Closeable
		GetName() string
		CreateShard(ctx context.Context, request *CreateShardRequest) error
		GetShard(ctx context.Context, request *GetShardRequest) (*GetShardResponse, error)
		UpdateShard(ctx context.Context, request *UpdateShardRequest) error
		// AcquireShard changes only the range ID of the shard from PreviousRangeID to PreviousRangeID+1,
		// and then returns the shard info read after that change. Every write conditioned on
		// PreviousRangeID fails after the range ID changes, so the returned shard info contains the last
		// state persisted by the previous owner, and that state can no longer change.
		// It returns ShardOwnershipLostError if the range ID is not PreviousRangeID, or if another host
		// acquires the shard before the shard info is read.
		AcquireShard(ctx context.Context, request *AcquireShardRequest) (*AcquireShardResponse, error)
	}

	// ExecutionManager is used to manage workflow executions
	ExecutionManager interface {
		Closeable
		GetName() string

		CreateWorkflowExecution(ctx context.Context, request *CreateWorkflowExecutionRequest) (*CreateWorkflowExecutionResponse, error)
		GetWorkflowExecution(ctx context.Context, request *GetWorkflowExecutionRequest) (*GetWorkflowExecutionResponse, error)
		UpdateWorkflowExecution(ctx context.Context, request *UpdateWorkflowExecutionRequest) (*UpdateWorkflowExecutionResponse, error)
		ConflictResolveWorkflowExecution(ctx context.Context, request *ConflictResolveWorkflowExecutionRequest) (*ConflictResolveWorkflowExecutionResponse, error)
		DeleteWorkflowExecution(ctx context.Context, request *DeleteWorkflowExecutionRequest) error
		DeleteCurrentWorkflowExecution(ctx context.Context, request *DeleteCurrentWorkflowExecutionRequest) error
		GetCurrentExecution(ctx context.Context, request *GetCurrentExecutionRequest) (*GetCurrentExecutionResponse, error)
		IsWorkflowExecutionExists(ctx context.Context, request *IsWorkflowExecutionExistsRequest) (*IsWorkflowExecutionExistsResponse, error)

		// Replication task related methods

		PutReplicationTaskToDLQ(ctx context.Context, request *PutReplicationTaskToDLQRequest) error
		GetReplicationTasksFromDLQ(ctx context.Context, request *GetReplicationTasksFromDLQRequest) (*GetReplicationDLQTasksResponse, error)
		GetReplicationDLQSize(ctx context.Context, request *GetReplicationDLQSizeRequest) (*GetReplicationDLQSizeResponse, error)
		DeleteReplicationTaskFromDLQ(ctx context.Context, request *DeleteReplicationTaskFromDLQRequest) error
		RangeDeleteReplicationTaskFromDLQ(ctx context.Context, request *RangeDeleteReplicationTaskFromDLQRequest) (*RangeDeleteReplicationTaskFromDLQResponse, error)
		CreateFailoverMarkerTasks(ctx context.Context, request *CreateFailoverMarkersRequest) error

		CreateHistoryTasks(ctx context.Context, request *CreateHistoryTasksRequest) error

		GetHistoryTasks(ctx context.Context, request *GetHistoryTasksRequest) (*GetHistoryTasksResponse, error)
		CompleteHistoryTask(ctx context.Context, request *CompleteHistoryTaskRequest) error
		RangeCompleteHistoryTask(ctx context.Context, request *RangeCompleteHistoryTaskRequest) (*RangeCompleteHistoryTaskResponse, error)
		FetchWorkflowTimerTasksForCleanup(ctx context.Context, request *FetchWorkflowTimerTasksForCleanupRequest) ([]HistoryTaskKey, error)

		// Scan operations

		ListConcreteExecutions(ctx context.Context, request *ListConcreteExecutionsRequest) (*ListConcreteExecutionsResponse, error)
		ListCurrentExecutions(ctx context.Context, request *ListCurrentExecutionsRequest) (*ListCurrentExecutionsResponse, error)

		GetActiveClusterSelectionPolicy(ctx context.Context, request *GetActiveClusterSelectionPolicyRequest) (*types.ActiveClusterSelectionPolicy, error)
		DeleteActiveClusterSelectionPolicy(ctx context.Context, request *DeleteActiveClusterSelectionPolicyRequest) error
	}

	// TaskManager is used to manage tasks
	TaskManager interface {
		Closeable
		GetName() string
		LeaseTaskList(ctx context.Context, request *LeaseTaskListRequest) (*LeaseTaskListResponse, error)
		UpdateTaskList(ctx context.Context, request *UpdateTaskListRequest) (*UpdateTaskListResponse, error)
		GetTaskList(ctx context.Context, request *GetTaskListRequest) (*GetTaskListResponse, error)
		ListTaskList(ctx context.Context, request *ListTaskListRequest) (*ListTaskListResponse, error)
		DeleteTaskList(ctx context.Context, request *DeleteTaskListRequest) error
		GetTaskListSize(ctx context.Context, request *GetTaskListSizeRequest) (*GetTaskListSizeResponse, error)
		CreateTasks(ctx context.Context, request *CreateTasksRequest) (*CreateTasksResponse, error)
		GetTasks(ctx context.Context, request *GetTasksRequest) (*GetTasksResponse, error)
		CompleteTask(ctx context.Context, request *CompleteTaskRequest) error
		CompleteTasksLessThan(ctx context.Context, request *CompleteTasksLessThanRequest) (*CompleteTasksLessThanResponse, error)
		GetOrphanTasks(ctx context.Context, request *GetOrphanTasksRequest) (*GetOrphanTasksResponse, error)
	}

	// HistoryManager is used to manager workflow history events
	HistoryManager interface {
		Closeable
		GetName() string

		// The below are history V2 APIs
		// V2 regards history events growing as a tree, decoupled from workflow concepts
		// For Cadence, treeID is new runID, except for fork(reset), treeID will be the runID that it forks from.

		// AppendHistoryNodes add(or override) a batch of nodes to a history branch
		AppendHistoryNodes(ctx context.Context, request *AppendHistoryNodesRequest) (*AppendHistoryNodesResponse, error)
		// ReadHistoryBranch returns history node data for a branch
		ReadHistoryBranch(ctx context.Context, request *ReadHistoryBranchRequest) (*ReadHistoryBranchResponse, error)
		// ReadHistoryBranchByBatch returns history node data for a branch ByBatch
		ReadHistoryBranchByBatch(ctx context.Context, request *ReadHistoryBranchRequest) (*ReadHistoryBranchByBatchResponse, error)
		// ReadRawHistoryBranch returns history node raw data for a branch ByBatch
		// NOTE: this API should only be used by 3+DC
		ReadRawHistoryBranch(ctx context.Context, request *ReadHistoryBranchRequest) (*ReadRawHistoryBranchResponse, error)
		// ForkHistoryBranch forks a new branch from an old branch
		ForkHistoryBranch(ctx context.Context, request *ForkHistoryBranchRequest) (*ForkHistoryBranchResponse, error)
		// DeleteHistoryBranch removes a branch
		// If this is the last branch to delete, it will also remove the root node
		DeleteHistoryBranch(ctx context.Context, request *DeleteHistoryBranchRequest) error
		// GetHistoryTree returns all branch information of a tree
		GetHistoryTree(ctx context.Context, request *GetHistoryTreeRequest) (*GetHistoryTreeResponse, error)
		// GetAllHistoryTreeBranches returns all branches of all trees
		GetAllHistoryTreeBranches(ctx context.Context, request *GetAllHistoryTreeBranchesRequest) (*GetAllHistoryTreeBranchesResponse, error)
	}

	// DomainManager is used to manage metadata CRUD for domain entities
	DomainManager interface {
		Closeable
		GetName() string
		CreateDomain(ctx context.Context, request *CreateDomainRequest) (*CreateDomainResponse, error)
		GetDomain(ctx context.Context, request *GetDomainRequest) (*GetDomainResponse, error)
		UpdateDomain(ctx context.Context, request *UpdateDomainRequest) error
		DeleteDomain(ctx context.Context, request *DeleteDomainRequest) error
		DeleteDomainByName(ctx context.Context, request *DeleteDomainByNameRequest) error
		ListDomains(ctx context.Context, request *ListDomainsRequest) (*ListDomainsResponse, error)
		GetMetadata(ctx context.Context) (*GetMetadataResponse, error)
	}

	// DomainAuditManager is used to manage domain audit logs
	DomainAuditManager interface {
		Closeable
		GetName() string
		CreateDomainAuditLog(ctx context.Context, request *CreateDomainAuditLogRequest) (*CreateDomainAuditLogResponse, error)
		GetDomainAuditLogs(ctx context.Context, request *GetDomainAuditLogsRequest) (*GetDomainAuditLogsResponse, error)
	}

	// SemaphoreMetadataManager is used to manage distributed semaphore metadata (config)
	SemaphoreMetadataManager interface {
		Closeable
		GetName() string
		CreateSemaphore(ctx context.Context, request *CreateSemaphoreRequest) (*CreateSemaphoreResponse, error)
		GetSemaphore(ctx context.Context, request *GetSemaphoreRequest) (*GetSemaphoreResponse, error)
		ListSemaphores(ctx context.Context, request *ListSemaphoresRequest) (*ListSemaphoresResponse, error)
	}

	// SemaphoreTokenManager is used to manage distributed semaphore token ownership
	SemaphoreTokenManager interface {
		Closeable
		GetName() string
		// GrantSemaphoreToken gives a token to an owner with one atomic write that:
		//   - sets the token row's holder to the owner, only if the token is free or has no row yet
		//     (a token's first grant creates its row)
		//   - adds the owner row, only if the owner holds no token yet
		//
		// A refused grant is not an error. The returned Outcome is one of:
		//   - SemaphoreGrantApplied: the owner now holds the token
		//   - SemaphoreGrantAlreadyHeld: the owner already holds a token, named by HeldToken
		//   - SemaphoreGrantSlotTaken: another owner holds the token
		//
		// The caller must pass a token id the bucket owns. A missing row is created, not refused,
		// so a token id outside the bucket's range is not caught here.
		GrantSemaphoreToken(ctx context.Context, request *GrantSemaphoreTokenRequest) (*GrantSemaphoreTokenResponse, error)
		// ReleaseSemaphoreToken frees a slot if it is still held by the owner.
		ReleaseSemaphoreToken(ctx context.Context, request *ReleaseSemaphoreTokenRequest) (*ReleaseSemaphoreTokenResponse, error)
		// GetSemaphoreOwnershipByToken reads a slot's forward row (holder) by token id. A
		// slot that has never been granted has no row, and returns EntityNotExistsError.
		GetSemaphoreOwnershipByToken(ctx context.Context, request *GetSemaphoreOwnershipByTokenRequest) (*GetSemaphoreOwnershipByTokenResponse, error)
		// GetSemaphoreOwnershipByOwner reads a hold's reverse row (held token) by owner id.
		GetSemaphoreOwnershipByOwner(ctx context.Context, request *GetSemaphoreOwnershipByOwnerRequest) (*GetSemaphoreOwnershipByOwnerResponse, error)
		// ScanSemaphoreBucket scans a bucket's token rows, paginated. Owner rows are not read: a
		// release deletes one, so they leave tombstones a scan would have to read past.
		ScanSemaphoreBucket(ctx context.Context, request *ScanSemaphoreBucketRequest) (*ScanSemaphoreBucketResponse, error)
	}

	// SemaphoreTaskManager manages a distributed semaphore's per-bucket FIFO task queue.
	SemaphoreTaskManager interface {
		Closeable
		GetName() string
		ClaimSemaphoreTaskBucket(ctx context.Context, request *ClaimSemaphoreTaskBucketRequest) (*ClaimSemaphoreTaskBucketResponse, error)
		GetSemaphoreTaskBucketState(ctx context.Context, request *GetSemaphoreTaskBucketStateRequest) (*GetSemaphoreTaskBucketStateResponse, error)
		UpdateSemaphoreTaskBucketState(ctx context.Context, request *UpdateSemaphoreTaskBucketStateRequest) (*UpdateSemaphoreTaskBucketStateResponse, error)
		CreateSemaphoreTasks(ctx context.Context, request *CreateSemaphoreTasksRequest) (*CreateSemaphoreTasksResponse, error)
		GetSemaphoreTasks(ctx context.Context, request *GetSemaphoreTasksRequest) (*GetSemaphoreTasksResponse, error)
		RangeCompleteSemaphoreTasks(ctx context.Context, request *RangeCompleteSemaphoreTasksRequest) (*RangeCompleteSemaphoreTasksResponse, error)
		GetSemaphoreTasksCount(ctx context.Context, request *GetSemaphoreTasksCountRequest) (*GetSemaphoreTasksCountResponse, error)
	}

	// HistoryTaskDLQManager is the manager-level interface for the history task DLQ.
	HistoryTaskDLQManager interface {
		Closeable
		GetName() string
		CreateHistoryDLQTask(ctx context.Context, request CreateHistoryDLQTaskRequest) error
		// CreateHistoryDLQAckLevelIfNotExists creates the sentinel ack-level row for a DLQ partition/task
		// category only when one does not already exist. It is a no-op (successful) when the row is present.
		CreateHistoryDLQAckLevelIfNotExists(ctx context.Context, request CreateHistoryDLQAckLevelRequest) error
		// GetHistoryDLQAckLevels returns DLQ partitions for a shard and task category with their current ack levels.
		// Optionally filter to a specific partition by setting DomainID/ClusterAttributeScope/ClusterAttributeName.
		GetHistoryDLQAckLevels(ctx context.Context, request HistoryDLQGetAckLevelsRequest) ([]HistoryDLQAckLevel, error)
		// GetHistoryDLQTasks returns deserialized tasks from a DLQ partition.
		GetHistoryDLQTasks(ctx context.Context, request HistoryDLQGetTasksRequest) (HistoryDLQGetTasksResponse, error)
		// UpdateHistoryDLQAckLevel persists the new ack level for a partition.
		UpdateHistoryDLQAckLevel(ctx context.Context, request HistoryDLQUpdateAckLevelRequest) error
		// DeleteHistoryDLQTasks removes tasks up to and including the given key from a DLQ partition.
		DeleteHistoryDLQTasks(ctx context.Context, request HistoryDLQDeleteTasksRequest) error
	}

	// AsyncWorkflowQueueManager manages the per-history-shard FIFO queue of async workflow requests
	// (StartWorkflowExecutionAsync / SignalWithStartWorkflowExecutionAsync). Message ids are minted by the
	// caller. Each (shard, source cluster) queue keeps the highest range id that has claimed it. An enqueue
	// claims the queue for its RangeID, and ClaimAsyncWorkflowQueue claims it without writing a message. An
	// enqueue or claim with a lower range id returns ShardOwnershipLostError and writes nothing. Ack-level
	// updates and range deletes are not fenced.
	AsyncWorkflowQueueManager interface {
		Closeable
		GetName() string
		EnqueueAsyncWorkflowMessage(ctx context.Context, request *EnqueueAsyncWorkflowMessageRequest) error
		ClaimAsyncWorkflowQueue(ctx context.Context, request *ClaimAsyncWorkflowQueueRequest) error
		ReadAsyncWorkflowMessages(ctx context.Context, request *ReadAsyncWorkflowMessagesRequest) (*ReadAsyncWorkflowMessagesResponse, error)
		GetAsyncWorkflowAckLevels(ctx context.Context, request *GetAsyncWorkflowAckLevelsRequest) (*GetAsyncWorkflowAckLevelsResponse, error)
		UpdateAsyncWorkflowAckLevel(ctx context.Context, request *UpdateAsyncWorkflowAckLevelRequest) error
		RangeDeleteAsyncWorkflowMessages(ctx context.Context, request *RangeDeleteAsyncWorkflowMessagesRequest) error
		EnqueueAsyncWorkflowMessageToDLQ(ctx context.Context, request *EnqueueAsyncWorkflowMessageToDLQRequest) error
		ReadAsyncWorkflowMessagesFromDLQ(ctx context.Context, request *ReadAsyncWorkflowMessagesFromDLQRequest) (*ReadAsyncWorkflowMessagesFromDLQResponse, error)
		RangeDeleteAsyncWorkflowMessagesFromDLQ(ctx context.Context, request *RangeDeleteAsyncWorkflowMessagesFromDLQRequest) error
	}

	// CreateHistoryDLQTaskRequest adds a task to the History Task Dead Letter Queue.
	CreateHistoryDLQTaskRequest struct {
		ShardID               int
		DomainID              string
		DomainName            string
		ClusterAttributeScope string
		ClusterAttributeName  string
		Task                  Task
	}

	// CreateHistoryDLQAckLevelRequest creates the sentinel ack-level row for a DLQ partition/task
	// category when one does not already exist.
	CreateHistoryDLQAckLevelRequest struct {
		ShardID               int
		DomainID              string
		ClusterAttributeScope string
		ClusterAttributeName  string
		TaskCategory          HistoryTaskCategory
	}

	// HistoryDLQAckLevel identifies one DLQ partition and its current processing watermark.
	HistoryDLQAckLevel struct {
		ShardID               int
		DomainID              string
		ClusterAttributeScope string
		ClusterAttributeName  string
		TaskCategory          HistoryTaskCategory
		AckLevelVisibilityTS  time.Time
		AckLevelTaskID        int64
	}

	// HistoryDLQGetTasksRequest specifies what tasks to fetch from a DLQ partition.
	HistoryDLQGetTasksRequest struct {
		ShardID               int
		DomainID              string
		ClusterAttributeScope string
		ClusterAttributeName  string
		TaskCategory          HistoryTaskCategory
		InclusiveMinTaskKey   HistoryTaskKey
		ExclusiveMaxTaskKey   HistoryTaskKey
		PageSize              int
		NextPageToken         []byte
	}

	// HistoryDLQGetTasksResponse carries tasks returned from the DLQ store.
	HistoryDLQGetTasksResponse struct {
		Tasks         []Task
		NextPageToken []byte
		// PageSizeBytes is the summed serialized byte size of the raw task payloads in
		// this page, before deserialization. Callers can use it to track
		// batch size relative to the underlying store's batch threshold.
		PageSizeBytes int
	}

	// HistoryDLQGetAckLevelsRequest specifies the shard and task category to query ack levels for.
	// Optionally filter to a specific partition by setting DomainID/ClusterAttributeScope/ClusterAttributeName.
	HistoryDLQGetAckLevelsRequest struct {
		ShardID               int
		TaskCategory          HistoryTaskCategory
		DomainID              string
		ClusterAttributeScope string
		ClusterAttributeName  string
	}

	// HistoryDLQUpdateAckLevelRequest specifies the new ack watermark for a partition.
	HistoryDLQUpdateAckLevelRequest struct {
		ShardID                   int
		DomainID                  string
		ClusterAttributeScope     string
		ClusterAttributeName      string
		TaskCategory              HistoryTaskCategory
		UpdatedInclusiveReadLevel HistoryTaskKey
	}

	// HistoryDLQDeleteTasksRequest asks the store to remove tasks up to and including the given key from a DLQ partition.
	HistoryDLQDeleteTasksRequest struct {
		ShardID               int
		DomainID              string
		ClusterAttributeScope string
		ClusterAttributeName  string
		TaskCategory          HistoryTaskCategory
		ExclusiveMaxTaskKey   HistoryTaskKey
	}

	// AsyncWorkflowMessage is one row of async_workflow_queue (type=0).
	AsyncWorkflowMessage struct {
		ShardID         int
		SourceCluster   string
		MessageID       int64
		DomainName      string
		WorkflowID      string
		RequestID       string
		RequestType     AsyncWorkflowRequestType
		Payload         []byte
		PayloadEncoding constants.EncodingType
		CreatedTime     time.Time
	}

	// AsyncWorkflowDLQMessage is one row of async_workflow_queue_dlq; the key is the source message's.
	AsyncWorkflowDLQMessage struct {
		AsyncWorkflowMessage
		Reason string
	}

	// EnqueueAsyncWorkflowMessageRequest appends a message to the (shard, source cluster) queue.
	EnqueueAsyncWorkflowMessageRequest struct {
		ShardID         int
		SourceCluster   string
		MessageID       int64 // minted by the caller (shard task id); strictly increasing per (shard, source_cluster) for one owner
		RangeID         int64 // shard range id held when MessageID was minted; the store rejects the write once a higher range id has claimed the queue
		DomainName      string
		WorkflowID      string
		RequestID       string
		RequestType     AsyncWorkflowRequestType
		Payload         []byte
		PayloadEncoding constants.EncodingType
	}

	// ClaimAsyncWorkflowQueueRequest raises the range id of the (shard, source_cluster) queue to RangeID
	// without writing a message. A queue that already holds a higher range id returns ShardOwnershipLostError.
	ClaimAsyncWorkflowQueueRequest struct {
		ShardID       int
		SourceCluster string
		RangeID       int64
	}

	// ReadAsyncWorkflowMessagesRequest reads up to PageSize rows with MessageID > ExclusiveMinMessageID, ascending.
	ReadAsyncWorkflowMessagesRequest struct {
		ShardID               int
		SourceCluster         string
		ExclusiveMinMessageID int64
		PageSize              int
	}

	// ReadAsyncWorkflowMessagesResponse is the result of ReadAsyncWorkflowMessages.
	ReadAsyncWorkflowMessagesResponse struct {
		Messages []*AsyncWorkflowMessage
	}

	// GetAsyncWorkflowAckLevelsRequest asks for every source cluster's ack level on a shard.
	GetAsyncWorkflowAckLevelsRequest struct {
		ShardID int
	}

	// GetAsyncWorkflowAckLevelsResponse is the result of GetAsyncWorkflowAckLevels.
	// AckLevels: source cluster -> highest acked message id (inclusive). Absent key = nothing acked yet.
	GetAsyncWorkflowAckLevelsResponse struct {
		AckLevels map[string]int64
	}

	// UpdateAsyncWorkflowAckLevelRequest is an unconditional upsert of the (shard, source_cluster) control row.
	UpdateAsyncWorkflowAckLevelRequest struct {
		ShardID       int
		SourceCluster string
		AckLevel      int64
	}

	// RangeDeleteAsyncWorkflowMessagesRequest deletes rows with MessageID <= InclusiveMaxMessageID.
	RangeDeleteAsyncWorkflowMessagesRequest struct {
		ShardID               int
		SourceCluster         string
		InclusiveMaxMessageID int64
	}

	// EnqueueAsyncWorkflowMessageToDLQRequest moves a message that cannot be processed to the DLQ.
	EnqueueAsyncWorkflowMessageToDLQRequest struct {
		Message *AsyncWorkflowMessage // ShardID/SourceCluster/MessageID are the source message's key; a retry overwrites
		Reason  string
	}

	// ReadAsyncWorkflowMessagesFromDLQRequest reads up to PageSize DLQ rows with MessageID > ExclusiveMinMessageID, ascending.
	ReadAsyncWorkflowMessagesFromDLQRequest struct {
		ShardID               int
		SourceCluster         string
		ExclusiveMinMessageID int64
		PageSize              int
	}

	// ReadAsyncWorkflowMessagesFromDLQResponse is the result of ReadAsyncWorkflowMessagesFromDLQ.
	ReadAsyncWorkflowMessagesFromDLQResponse struct {
		Messages []*AsyncWorkflowDLQMessage
	}

	// RangeDeleteAsyncWorkflowMessagesFromDLQRequest deletes DLQ rows with MessageID <= InclusiveMaxMessageID.
	RangeDeleteAsyncWorkflowMessagesFromDLQRequest struct {
		ShardID               int
		SourceCluster         string
		InclusiveMaxMessageID int64
	}

	EnqueueMessageRequest struct {
		MessagePayload []byte
	}

	ReadMessagesRequest struct {
		LastMessageID int64
		MaxCount      int
	}

	ReadMessagesResponse struct {
		Messages QueueMessageList
	}

	DeleteMessagesBeforeRequest struct {
		MessageID int64
	}

	UpdateAckLevelRequest struct {
		MessageID   int64
		ClusterName string
	}

	GetAckLevelsRequest struct{}

	GetAckLevelsResponse struct {
		AckLevels map[string]int64
	}

	EnqueueMessageToDLQRequest struct {
		MessagePayload []byte
	}

	ReadMessagesFromDLQRequest struct {
		FirstMessageID int64
		LastMessageID  int64
		PageSize       int
		PageToken      []byte
	}

	ReadMessagesFromDLQResponse struct {
		Messages      []*QueueMessage
		NextPageToken []byte
	}

	DeleteMessageFromDLQRequest struct {
		MessageID int64
	}

	RangeDeleteMessagesFromDLQRequest struct {
		FirstMessageID int64
		LastMessageID  int64
	}

	UpdateDLQAckLevelRequest struct {
		MessageID   int64
		ClusterName string
	}

	GetDLQAckLevelsRequest struct{}

	GetDLQAckLevelsResponse struct {
		AckLevels map[string]int64
	}

	GetDLQSizeRequest struct{}

	GetDLQSizeResponse struct {
		Size int64
	}

	// QueueManager is used to manage queue store
	QueueManager interface {
		Closeable
		EnqueueMessage(ctx context.Context, request *EnqueueMessageRequest) error
		ReadMessages(ctx context.Context, request *ReadMessagesRequest) (*ReadMessagesResponse, error)
		DeleteMessagesBefore(ctx context.Context, request *DeleteMessagesBeforeRequest) error
		UpdateAckLevel(ctx context.Context, request *UpdateAckLevelRequest) error
		GetAckLevels(ctx context.Context, request *GetAckLevelsRequest) (*GetAckLevelsResponse, error)
		EnqueueMessageToDLQ(ctx context.Context, request *EnqueueMessageToDLQRequest) error
		ReadMessagesFromDLQ(ctx context.Context, request *ReadMessagesFromDLQRequest) (*ReadMessagesFromDLQResponse, error)
		DeleteMessageFromDLQ(ctx context.Context, request *DeleteMessageFromDLQRequest) error
		RangeDeleteMessagesFromDLQ(ctx context.Context, request *RangeDeleteMessagesFromDLQRequest) error
		UpdateDLQAckLevel(ctx context.Context, request *UpdateDLQAckLevelRequest) error
		GetDLQAckLevels(ctx context.Context, request *GetDLQAckLevelsRequest) (*GetDLQAckLevelsResponse, error)
		GetDLQSize(ctx context.Context, request *GetDLQSizeRequest) (*GetDLQSizeResponse, error)
	}

	// QueueMessage is the message that stores in the queue
	QueueMessage struct {
		ID        int64     `json:"message_id"`
		QueueType QueueType `json:"queue_type"`
		Payload   []byte    `json:"message_payload"`
	}

	QueueMessageList []*QueueMessage

	ConfigStoreManager interface {
		Closeable
		FetchDynamicConfig(ctx context.Context, cfgType ConfigType) (*FetchDynamicConfigResponse, error)
		UpdateDynamicConfig(ctx context.Context, request *UpdateDynamicConfigRequest, cfgType ConfigType) error
		// can add functions for config types other than dynamic config
	}
)

// IsTimeoutError check whether error is TimeoutError
func IsTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var timeoutError *TimeoutError
	ok := errors.As(err, &timeoutError)
	return ok
}

// GetTaskID returns the task ID for transfer task
func (t *TransferTaskInfo) GetTaskID() int64 {
	return t.TaskID
}

// GetVersion returns the task version for transfer task
func (t *TransferTaskInfo) GetVersion() int64 {
	return t.Version
}

// GetTaskType returns the task type for transfer task
func (t *TransferTaskInfo) GetTaskType() int {
	return t.TaskType
}

// GetVisibilityTimestamp returns the task type for transfer task
func (t *TransferTaskInfo) GetVisibilityTimestamp() time.Time {
	return t.VisibilityTimestamp
}

// GetWorkflowID returns the workflow ID for transfer task
func (t *TransferTaskInfo) GetWorkflowID() string {
	return t.WorkflowID
}

// GetRunID returns the run ID for transfer task
func (t *TransferTaskInfo) GetRunID() string {
	return t.RunID
}

// GetTargetDomainIDs returns the targetDomainIDs for applyParentPolicy
func (t *TransferTaskInfo) GetTargetDomainIDs() map[string]struct{} {
	return t.TargetDomainIDs
}

// GetDomainID returns the domain ID for transfer task
func (t *TransferTaskInfo) GetDomainID() string {
	return t.DomainID
}

// GetTaskList returns the task list for transfer task
func (t *TransferTaskInfo) GetTaskList() string {
	return t.TaskList
}

// GetOriginalTaskList returns the original task list for transfer task
func (t *TransferTaskInfo) GetOriginalTaskList() string {
	return t.OriginalTaskList
}

// GetOriginalTaskListKind returns the original task list kind for transfer task
func (t *TransferTaskInfo) GetOriginalTaskListKind() types.TaskListKind {
	return t.OriginalTaskListKind
}

// String returns a string representation for transfer task
func (t *TransferTaskInfo) String() string {
	return fmt.Sprintf("%#v", t)
}

func (t *TransferTaskInfo) ToTask() (Task, error) {
	workflowIdentifier := WorkflowIdentifier{
		DomainID:   t.DomainID,
		WorkflowID: t.WorkflowID,
		RunID:      t.RunID,
	}
	taskData := TaskData{
		Version:             t.Version,
		TaskID:              t.TaskID,
		VisibilityTimestamp: t.VisibilityTimestamp,
	}
	switch t.TaskType {
	case TransferTaskTypeActivityTask:
		return &ActivityTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			TargetDomainID:     t.TargetDomainID,
			TaskList:           t.TaskList,
			ScheduleID:         t.ScheduleID,
		}, nil
	case TransferTaskTypeDecisionTask:
		return &DecisionTask{
			WorkflowIdentifier:   workflowIdentifier,
			TaskData:             taskData,
			TargetDomainID:       t.TargetDomainID,
			TaskList:             t.TaskList,
			ScheduleID:           t.ScheduleID,
			OriginalTaskList:     t.OriginalTaskList,
			OriginalTaskListKind: t.OriginalTaskListKind,
		}, nil
	case TransferTaskTypeCloseExecution:
		return &CloseExecutionTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			TaskList:           t.TaskList,
			SkipVisibility:     t.SkipVisibility,
		}, nil
	case TransferTaskTypeRecordWorkflowStarted:
		return &RecordWorkflowStartedTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			TaskList:           t.TaskList,
		}, nil
	case TransferTaskTypeResetWorkflow:
		return &ResetWorkflowTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			TaskList:           t.TaskList,
		}, nil
	case TransferTaskTypeRecordWorkflowClosed:
		return &RecordWorkflowClosedTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			TaskList:           t.TaskList,
		}, nil
	case TransferTaskTypeRecordChildExecutionCompleted:
		targetRunID := t.TargetRunID
		if t.TargetRunID == TransferTaskTransferTargetRunID {
			targetRunID = ""
		}
		return &RecordChildExecutionCompletedTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			TargetDomainID:     t.TargetDomainID,
			TargetWorkflowID:   t.TargetWorkflowID,
			TargetRunID:        targetRunID,
			TaskList:           t.TaskList,
		}, nil
	case TransferTaskTypeUpsertWorkflowSearchAttributes:
		return &UpsertWorkflowSearchAttributesTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			TaskList:           t.TaskList,
		}, nil
	case TransferTaskTypeStartChildExecution:
		return &StartChildExecutionTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			TargetDomainID:     t.TargetDomainID,
			TargetWorkflowID:   t.TargetWorkflowID,
			InitiatedID:        t.ScheduleID,
			TaskList:           t.TaskList,
		}, nil
	case TransferTaskTypeCancelExecution:
		targetRunID := t.TargetRunID
		if t.TargetRunID == TransferTaskTransferTargetRunID {
			targetRunID = ""
		}
		return &CancelExecutionTask{
			WorkflowIdentifier:      workflowIdentifier,
			TaskData:                taskData,
			TargetDomainID:          t.TargetDomainID,
			TargetWorkflowID:        t.TargetWorkflowID,
			TargetRunID:             targetRunID,
			InitiatedID:             t.ScheduleID,
			TargetChildWorkflowOnly: t.TargetChildWorkflowOnly,
			TaskList:                t.TaskList,
		}, nil
	case TransferTaskTypeSignalExecution:
		targetRunID := t.TargetRunID
		if t.TargetRunID == TransferTaskTransferTargetRunID {
			targetRunID = ""
		}
		return &SignalExecutionTask{
			WorkflowIdentifier:      workflowIdentifier,
			TaskData:                taskData,
			TargetDomainID:          t.TargetDomainID,
			TargetWorkflowID:        t.TargetWorkflowID,
			TargetRunID:             targetRunID,
			InitiatedID:             t.ScheduleID,
			TargetChildWorkflowOnly: t.TargetChildWorkflowOnly,
			TaskList:                t.TaskList,
		}, nil
	case TransferTaskTypeAcquireSemaphore:
		return &AcquireSemaphoreTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			InitiatedID:        t.ScheduleID,
			TaskList:           t.TaskList,
		}, nil
	case TransferTaskTypeReleaseSemaphore:
		return &ReleaseSemaphoreTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			InitiatedID:        t.ScheduleID,
			SemaphoreName:      t.SemaphoreName,
			TaskList:           t.TaskList,
		}, nil
	case TransferTaskTypeDeleteWorkflowVisibility:
		return &DeleteWorkflowVisibilityTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
		}, nil
	default:
		return nil, fmt.Errorf("unknown task type: %d", t.TaskType)
	}
}

func (r *GetDomainResponse) GetFailoverVersion() int64 {
	if r == nil {
		return types.UndefinedFailoverVersion
	}
	return r.FailoverVersion
}

// GetTaskID returns the task ID for replication task
func (t *ReplicationTaskInfo) GetTaskID() int64 {
	return t.TaskID
}

// GetVersion returns the task version for replication task
func (t *ReplicationTaskInfo) GetVersion() int64 {
	return t.Version
}

// GetTaskType returns the task type for replication task
func (t *ReplicationTaskInfo) GetTaskType() int {
	return t.TaskType
}

// GetVisibilityTimestamp returns the task type for replication task
func (t *ReplicationTaskInfo) GetVisibilityTimestamp() time.Time {
	return time.Time{}
}

// GetWorkflowID returns the workflow ID for replication task
func (t *ReplicationTaskInfo) GetWorkflowID() string {
	return t.WorkflowID
}

// GetRunID returns the run ID for replication task
func (t *ReplicationTaskInfo) GetRunID() string {
	return t.RunID
}

// GetDomainID returns the domain ID for replication task
func (t *ReplicationTaskInfo) GetDomainID() string {
	return t.DomainID
}

// GetTaskID returns the task ID for timer task
func (t *TimerTaskInfo) GetTaskID() int64 {
	return t.TaskID
}

// GetVersion returns the task version for timer task
func (t *TimerTaskInfo) GetVersion() int64 {
	return t.Version
}

// GetTaskType returns the task type for timer task
func (t *TimerTaskInfo) GetTaskType() int {
	return t.TaskType
}

// GetVisibilityTimestamp returns the task type for timer task
func (t *TimerTaskInfo) GetVisibilityTimestamp() time.Time {
	return t.VisibilityTimestamp
}

// GetWorkflowID returns the workflow ID for timer task
func (t *TimerTaskInfo) GetWorkflowID() string {
	return t.WorkflowID
}

// GetRunID returns the run ID for timer task
func (t *TimerTaskInfo) GetRunID() string {
	return t.RunID
}

// GetDomainID returns the domain ID for timer task
func (t *TimerTaskInfo) GetDomainID() string {
	return t.DomainID
}

// GetTaskList returns the task list for timer task
func (t *TimerTaskInfo) GetTaskList() string {
	return t.TaskList
}

// String returns a string representation for timer task
func (t *TimerTaskInfo) String() string {
	return fmt.Sprintf(
		"{DomainID: %v, WorkflowID: %v, RunID: %v, VisibilityTimestamp: %v, TaskID: %v, TaskType: %v, TimeoutType: %v, EventID: %v, ScheduleAttempt: %v, Version: %v.}",
		t.DomainID, t.WorkflowID, t.RunID, t.VisibilityTimestamp, t.TaskID, t.TaskType, t.TimeoutType, t.EventID, t.ScheduleAttempt, t.Version,
	)
}

func (t *TimerTaskInfo) ToTask() (Task, error) {
	workflowIdentifier := WorkflowIdentifier{
		DomainID:   t.DomainID,
		WorkflowID: t.WorkflowID,
		RunID:      t.RunID,
	}
	taskData := TaskData{
		Version:             t.Version,
		TaskID:              t.TaskID,
		VisibilityTimestamp: t.VisibilityTimestamp,
	}
	switch t.TaskType {
	case TaskTypeDecisionTimeout:
		return &DecisionTimeoutTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			EventID:            t.EventID,
			ScheduleAttempt:    t.ScheduleAttempt,
			TimeoutType:        t.TimeoutType,
			TaskList:           t.TaskList,
		}, nil
	case TaskTypeActivityTimeout:
		return &ActivityTimeoutTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			TimeoutType:        t.TimeoutType,
			EventID:            t.EventID,
			Attempt:            t.ScheduleAttempt,
			TaskList:           t.TaskList,
		}, nil
	case TaskTypeDeleteHistoryEvent:
		return &DeleteHistoryEventTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			TaskList:           t.TaskList,
		}, nil
	case TaskTypeWorkflowTimeout:
		return &WorkflowTimeoutTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			TaskList:           t.TaskList,
		}, nil
	case TaskTypeUserTimer:
		return &UserTimerTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			EventID:            t.EventID,
			TaskList:           t.TaskList,
		}, nil
	case TaskTypeActivityRetryTimer:
		return &ActivityRetryTimerTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			EventID:            t.EventID,
			Attempt:            t.ScheduleAttempt,
			TaskList:           t.TaskList,
		}, nil
	case TaskTypeWorkflowBackoffTimer:
		return &WorkflowBackoffTimerTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			TimeoutType:        t.TimeoutType,
			TaskList:           t.TaskList,
		}, nil
	case TaskTypeSemaphoreAcquireTimeout:
		return &SemaphoreAcquireTimeoutTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskData:           taskData,
			EventID:            t.EventID,
			TaskList:           t.TaskList,
		}, nil
	default:
		return nil, fmt.Errorf("unknown task type: %d", t.TaskType)
	}
}

func (c *DomainReplicationConfig) GetActiveClusters() *types.ActiveClusters {
	if c != nil && c.ActiveClusters != nil {
		return c.ActiveClusters
	}
	return nil
}

func (c *DomainReplicationConfig) GetActiveClusterName() string {
	if c == nil {
		return ""
	}
	return c.ActiveClusterName
}

func (c *DomainReplicationConfig) GetClusterAttributeScopes() map[string]types.ClusterAttributeScope {
	if c == nil || c.ActiveClusters == nil {
		return nil
	}
	return c.ActiveClusters.AttributeScopes
}

// GetID returns the ID from DomainInfo
func (d *DomainInfo) GetID() string {
	if d == nil {
		return ""
	}
	return d.ID
}

// ToNilSafeCopy
// TODO: it seems that we just need a nil safe shardInfo, deep copy is not necessary
func (s *ShardInfo) ToNilSafeCopy() *ShardInfo {
	if s == nil {
		s = &ShardInfo{}
	}
	shardInfo := s.copy()
	if shardInfo.ClusterTransferAckLevel == nil {
		shardInfo.ClusterTransferAckLevel = make(map[string]int64)
	}
	if shardInfo.ClusterTimerAckLevel == nil {
		shardInfo.ClusterTimerAckLevel = make(map[string]time.Time)
	}
	if shardInfo.ClusterReplicationLevel == nil {
		shardInfo.ClusterReplicationLevel = make(map[string]int64)
	}
	if shardInfo.ReplicationDLQAckLevel == nil {
		shardInfo.ReplicationDLQAckLevel = make(map[string]int64)
	}
	if shardInfo.TransferProcessingQueueStates == nil {
		shardInfo.TransferProcessingQueueStates = &types.ProcessingQueueStates{
			StatesByCluster: make(map[string][]*types.ProcessingQueueState),
		}
	}
	if shardInfo.TimerProcessingQueueStates == nil {
		shardInfo.TimerProcessingQueueStates = &types.ProcessingQueueStates{
			StatesByCluster: make(map[string][]*types.ProcessingQueueState),
		}
	}
	if shardInfo.QueueStates == nil {
		shardInfo.QueueStates = make(map[int32]*types.QueueState)
	}
	return shardInfo
}

// copy returns a deep copy of shardInfo
func (s *ShardInfo) copy() *ShardInfo {
	// TODO: do we really need to deep copy those fields?
	var clusterTransferAckLevel map[string]int64
	if s.ClusterTransferAckLevel != nil {
		clusterTransferAckLevel = make(map[string]int64)
		for k, v := range s.ClusterTransferAckLevel {
			clusterTransferAckLevel[k] = v
		}
	}

	var clusterTimerAckLevel map[string]time.Time
	if s.ClusterTimerAckLevel != nil {
		clusterTimerAckLevel = make(map[string]time.Time)
		for k, v := range s.ClusterTimerAckLevel {
			clusterTimerAckLevel[k] = v
		}
	}

	var clusterReplicationLevel map[string]int64
	if s.ClusterReplicationLevel != nil {
		clusterReplicationLevel = make(map[string]int64)
		for k, v := range s.ClusterReplicationLevel {
			clusterReplicationLevel[k] = v
		}
	}

	var replicationDLQAckLevel map[string]int64
	if s.ReplicationDLQAckLevel != nil {
		replicationDLQAckLevel = make(map[string]int64)
		for k, v := range s.ReplicationDLQAckLevel {
			replicationDLQAckLevel[k] = v
		}
	}

	var queueStates map[int32]*types.QueueState
	if s.QueueStates != nil {
		queueStates = make(map[int32]*types.QueueState)
		for k, v := range s.QueueStates {
			queueStates[k] = v.Copy()
		}
	}

	return &ShardInfo{
		ShardID:                       s.ShardID,
		Owner:                         s.Owner,
		RangeID:                       s.RangeID,
		StolenSinceRenew:              s.StolenSinceRenew,
		ReplicationAckLevel:           s.ReplicationAckLevel,
		TransferAckLevel:              s.TransferAckLevel,
		TimerAckLevel:                 s.TimerAckLevel,
		ClusterTransferAckLevel:       clusterTransferAckLevel,
		ClusterTimerAckLevel:          clusterTimerAckLevel,
		TransferProcessingQueueStates: s.TransferProcessingQueueStates,
		TimerProcessingQueueStates:    s.TimerProcessingQueueStates,
		DomainNotificationVersion:     s.DomainNotificationVersion,
		ClusterReplicationLevel:       clusterReplicationLevel,
		ReplicationDLQAckLevel:        replicationDLQAckLevel,
		PendingFailoverMarkers:        s.PendingFailoverMarkers,
		UpdatedAt:                     s.UpdatedAt,
		QueueStates:                   queueStates,
	}
}

// SerializeClusterConfigs makes an array of *ClusterReplicationConfig serializable
// by flattening them into map[string]interface{}
func SerializeClusterConfigs(replicationConfigs []*ClusterReplicationConfig) []map[string]interface{} {
	var serializedReplicationConfigs []map[string]interface{}
	for index := range replicationConfigs {
		serializedReplicationConfigs = append(serializedReplicationConfigs, replicationConfigs[index].serialize())
	}
	return serializedReplicationConfigs
}

// DeserializeClusterConfigs creates an array of ClusterReplicationConfigs from an array of map representations
func DeserializeClusterConfigs(replicationConfigs []map[string]interface{}) []*ClusterReplicationConfig {
	deserializedReplicationConfigs := []*ClusterReplicationConfig{}
	for index := range replicationConfigs {
		deserializedReplicationConfig := &ClusterReplicationConfig{}
		deserializedReplicationConfig.deserialize(replicationConfigs[index])
		deserializedReplicationConfigs = append(deserializedReplicationConfigs, deserializedReplicationConfig)
	}

	return deserializedReplicationConfigs
}

func (config *ClusterReplicationConfig) serialize() map[string]interface{} {
	output := make(map[string]interface{})
	output["cluster_name"] = config.ClusterName
	return output
}

func (config *ClusterReplicationConfig) deserialize(input map[string]interface{}) {
	config.ClusterName = input["cluster_name"].(string)
}

// GetCopy return a copy of ClusterReplicationConfig
func (config *ClusterReplicationConfig) GetCopy() *ClusterReplicationConfig {
	res := *config
	return &res
}

func (r *GetDomainResponse) GetReplicationConfig() *DomainReplicationConfig {
	if r == nil || r.ReplicationConfig == nil {
		return nil
	}
	return r.ReplicationConfig
}

// DeepCopy returns a deep copy of GetDomainResponse
// todo (david.porter) delete this manual deepcopying since it's annoying to maintain and
// use codegen for generating them instead
func (r *GetDomainResponse) DeepCopy() *GetDomainResponse {
	if r == nil {
		return nil
	}

	result := &GetDomainResponse{
		IsGlobalDomain:              r.IsGlobalDomain,
		ConfigVersion:               r.ConfigVersion,
		FailoverVersion:             r.FailoverVersion,
		FailoverNotificationVersion: r.FailoverNotificationVersion,
		PreviousFailoverVersion:     r.PreviousFailoverVersion,
		LastUpdatedTime:             r.LastUpdatedTime,
		NotificationVersion:         r.NotificationVersion,
	}

	// Deep copy FailoverEndTime
	if r.FailoverEndTime != nil {
		failoverEndTime := *r.FailoverEndTime
		result.FailoverEndTime = &failoverEndTime
	}
	// Deep copy DomainInfo
	if r.Info != nil {
		result.Info = &DomainInfo{
			ID:          r.Info.ID,
			Name:        r.Info.Name,
			Status:      r.Info.Status,
			Description: r.Info.Description,
			OwnerEmail:  r.Info.OwnerEmail,
		}
		if r.Info.Data != nil {
			result.Info.Data = make(map[string]string, len(r.Info.Data))
			for k, v := range r.Info.Data {
				result.Info.Data[k] = v
			}
		}
	}

	// Deep copy DomainConfig
	if r.Config != nil {
		result.Config = &DomainConfig{
			Retention:                r.Config.Retention,
			EmitMetric:               r.Config.EmitMetric,
			HistoryArchivalStatus:    r.Config.HistoryArchivalStatus,
			HistoryArchivalURI:       r.Config.HistoryArchivalURI,
			VisibilityArchivalStatus: r.Config.VisibilityArchivalStatus,
			VisibilityArchivalURI:    r.Config.VisibilityArchivalURI,
		}
		// Deep copy BadBinaries
		result.Config.BadBinaries = r.Config.BadBinaries.DeepCopy()
		// Deep copy IsolationGroups
		result.Config.IsolationGroups = r.Config.IsolationGroups.DeepCopy()
		// Deep copy AsyncWorkflowConfig
		result.Config.AsyncWorkflowConfig = r.Config.AsyncWorkflowConfig.DeepCopy()
	}

	// Deep copy DomainReplicationConfig
	if r.ReplicationConfig != nil {
		result.ReplicationConfig = &DomainReplicationConfig{
			ActiveClusterName: r.ReplicationConfig.ActiveClusterName,
		}
		// Deep copy Clusters
		if r.ReplicationConfig.Clusters != nil {
			result.ReplicationConfig.Clusters = make([]*ClusterReplicationConfig, len(r.ReplicationConfig.Clusters))
			for i, cluster := range r.ReplicationConfig.Clusters {
				if cluster != nil {
					result.ReplicationConfig.Clusters[i] = cluster.GetCopy()
				}
			}
		}
		// Deep copy ActiveClusters
		if r.ReplicationConfig.ActiveClusters != nil {
			result.ReplicationConfig.ActiveClusters = r.ReplicationConfig.ActiveClusters.DeepCopy()
		}
	}

	return result
}

// GetInfo returns the DomainInfo from GetDomainResponse
func (r *GetDomainResponse) GetInfo() *DomainInfo {
	if r == nil {
		return nil
	}
	return r.Info
}

// DBTimestampToUnixNano converts Milliseconds timestamp to UnixNano
func DBTimestampToUnixNano(milliseconds int64) int64 {
	return milliseconds * 1000 * 1000 // Milliseconds are 10⁻³, nanoseconds are 10⁻⁹, (-3) - (-9) = 6, so multiply by 10⁶
}

// UnixNanoToDBTimestamp converts UnixNano to Milliseconds timestamp
func UnixNanoToDBTimestamp(timestamp int64) int64 {
	return timestamp / (1000 * 1000) // Milliseconds are 10⁻³, nanoseconds are 10⁻⁹, (-9) - (-3) = -6, so divide by 10⁶
}

var internalThriftEncoder = codec.NewThriftRWEncoder()

// NewHistoryBranchToken return a new branch token
func NewHistoryBranchToken(treeID string) ([]byte, error) {
	branchID := uuid.New()
	bi := &workflow.HistoryBranch{
		TreeID:    &treeID,
		BranchID:  &branchID,
		Ancestors: []*workflow.HistoryBranchRange{},
	}
	token, err := internalThriftEncoder.Encode(bi)
	if err != nil {
		return nil, err
	}
	return token, nil
}

// NewHistoryBranchTokenByBranchID return a new branch token with treeID/branchID
func NewHistoryBranchTokenByBranchID(treeID, branchID string) ([]byte, error) {
	bi := &workflow.HistoryBranch{
		TreeID:    &treeID,
		BranchID:  &branchID,
		Ancestors: []*workflow.HistoryBranchRange{},
	}
	token, err := internalThriftEncoder.Encode(bi)
	if err != nil {
		return nil, err
	}
	return token, nil
}

// NewHistoryBranchTokenFromAnother make up a branchToken
func NewHistoryBranchTokenFromAnother(branchID string, anotherToken []byte) ([]byte, error) {
	var branch workflow.HistoryBranch
	err := internalThriftEncoder.Decode(anotherToken, &branch)
	if err != nil {
		return nil, err
	}

	bi := &workflow.HistoryBranch{
		TreeID:    branch.TreeID,
		BranchID:  &branchID,
		Ancestors: []*workflow.HistoryBranchRange{},
	}
	token, err := internalThriftEncoder.Encode(bi)
	if err != nil {
		return nil, err
	}
	return token, nil
}

// BuildHistoryGarbageCleanupInfo combine the workflow identity information into a string
func BuildHistoryGarbageCleanupInfo(domainID, workflowID, runID string) string {
	return fmt.Sprintf("%v:%v:%v", domainID, workflowID, runID)
}

// SplitHistoryGarbageCleanupInfo returns workflow identity information
func SplitHistoryGarbageCleanupInfo(info string) (domainID, workflowID, runID string, err error) {
	ss := strings.Split(info, ":")
	// workflowID can contain ":" so len(ss) can be greater than 3
	if len(ss) < numItemsInGarbageInfo {
		return "", "", "", fmt.Errorf("not able to split info for  %s", info)
	}
	domainID = ss[0]
	runID = ss[len(ss)-1]
	workflowEnd := len(info) - len(runID) - 1
	workflowID = info[len(domainID)+1 : workflowEnd]
	return
}

// NewGetReplicationTasksFromDLQRequest creates a new GetReplicationTasksFromDLQRequest
func NewGetReplicationTasksFromDLQRequest(
	sourceClusterName string,
	readLevel int64,
	maxReadLevel int64,
	batchSize int,
	nextPageToken []byte,
) *GetReplicationTasksFromDLQRequest {
	return &GetReplicationTasksFromDLQRequest{
		SourceClusterName: sourceClusterName,
		ReadLevel:         readLevel,
		MaxReadLevel:      maxReadLevel,
		BatchSize:         batchSize,
		NextPageToken:     nextPageToken,
	}
}

// IsTransientError checks if the error is a transient persistence error
func IsTransientError(err error) bool {
	var internalServiceError *types.InternalServiceError
	var serviceBusyError *types.ServiceBusyError
	var timeoutError *TimeoutError
	var dbUnavailableError *DBUnavailableError
	switch {
	case errors.As(err, &internalServiceError), errors.As(err, &serviceBusyError), errors.As(err, &timeoutError), errors.As(err, &dbUnavailableError):
		return true
	}

	return false
}

// IsBackgroundTransientError checks if the error is a transient error on background jobs
func IsBackgroundTransientError(err error) bool {
	var internalServiceError *types.InternalServiceError
	var timeoutError *TimeoutError
	switch {
	case errors.As(err, &internalServiceError), errors.As(err, &timeoutError):
		return true
	}

	return false
}

// HasMoreRowsToDelete checks if there is more data need to be deleted
func HasMoreRowsToDelete(rowsDeleted, batchSize int) bool {
	if rowsDeleted < batchSize || // all target tasks are deleted
		rowsDeleted == UnknownNumRowsAffected || // underlying database does not support rows affected, so pageSize is not honored and all target tasks are deleted
		rowsDeleted > batchSize ||
		batchSize <= 0 { // if batchSize is <= 0 the attempt is for the request to be unbounded and remove all rows from min to max
		return false
	}
	return true
}

func TaskListKindHasTTL(taskListKind int) bool {
	switch taskListKind {
	case TaskListKindEphemeral:
		return true
	case TaskListKindSticky:
		return true
	case TaskListKindNormal:
		return false
	default:
		return false
	}
}

func (e *WorkflowExecutionInfo) CopyMemo() map[string][]byte {
	if e.Memo == nil {
		return nil
	}
	memo := make(map[string][]byte)
	for k, v := range e.Memo {
		val := make([]byte, len(v))
		copy(val, v)
		memo[k] = val
	}
	return memo
}

func (e *WorkflowExecutionInfo) CopySearchAttributes() map[string][]byte {
	if e.SearchAttributes == nil {
		return nil
	}
	searchAttr := make(map[string][]byte)
	for k, v := range e.SearchAttributes {
		val := make([]byte, len(v))
		copy(val, v)
		searchAttr[k] = val
	}
	return searchAttr
}

func (e *WorkflowExecutionInfo) CopyPartitionConfig() map[string]string {
	if e.PartitionConfig == nil {
		return nil
	}
	partitionConfig := make(map[string]string)
	for k, v := range e.PartitionConfig {
		partitionConfig[k] = v
	}
	return partitionConfig
}

// HasToken reports whether the hold has been granted.
func (s *SemaphoreInfo) HasToken() bool {
	return s.TokenID > constants.NoSemaphoreTokenID
}

func (p *TaskListPartitionConfig) ToInternalType() *types.TaskListPartitionConfig {
	if p == nil {
		return nil
	}
	var readPartitions map[int]*types.TaskListPartition
	if p.ReadPartitions != nil {
		readPartitions = make(map[int]*types.TaskListPartition, len(p.ReadPartitions))
		for id, par := range p.ReadPartitions {
			readPartitions[id] = par.ToInternalType()
		}
	}
	var writePartitions map[int]*types.TaskListPartition
	if p.WritePartitions != nil {
		writePartitions = make(map[int]*types.TaskListPartition, len(p.WritePartitions))
		for id, par := range p.WritePartitions {
			writePartitions[id] = par.ToInternalType()
		}
	}

	return &types.TaskListPartitionConfig{
		Version:         p.Version,
		ReadPartitions:  readPartitions,
		WritePartitions: writePartitions,
	}
}

func (p *TaskListPartition) ToInternalType() *types.TaskListPartition {
	if p == nil {
		return nil
	}
	return &types.TaskListPartition{IsolationGroups: p.IsolationGroups}
}

// IsActiveActive returns true if the domain has active-active configuration.
// Returns true if ClusterAttributes (or legacy RegionToClusters) have been configured for this domain.
// TODO(active-active): Update unit tests of all components that use this function to cover active-active case
func (c *DomainReplicationConfig) IsActiveActive() bool {
	if c == nil || c.ActiveClusters == nil {
		return false
	}

	// Check to see if a ClusterAttribute has been configured for this domain.
	if len(c.ActiveClusters.AttributeScopes) > 0 {
		for _, scope := range c.ActiveClusters.AttributeScopes {
			if len(scope.ClusterAttributes) > 0 {
				return true
			}
		}
	}

	return false
}

func IsWorkflowRunning(state int) bool {
	return state == WorkflowStateRunning || state == WorkflowStateCreated
}

// IsWorkflowStateFinal returns true if UpdateWorkflowStateCloseStatus allows no transition out of this state
func IsWorkflowStateFinal(state int) bool {
	return state == WorkflowStateCompleted || state == WorkflowStateCorrupted
}
