// Copyright (c) 2017 Uber Technologies, Inc.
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

package metrics

import (
	"math"
	"time"

	"github.com/uber-go/tally"
)

// types used/defined by the package
type (
	// MetricName is the name of the metric
	MetricName string

	// MetricType is the type of the metric
	MetricType int

	// metricDefinition contains the definition for a metric
	metricDefinition struct {
		metricType            MetricType    // metric type
		metricName            MetricName    // metric name
		metricRollupName      MetricName    // optional. if non-empty, this name must be used for rolled-up version of this metric
		buckets               tally.Buckets // buckets if we are emitting histograms
		exponentialBuckets    histogrammy[SubsettableHistogram]
		intExponentialBuckets histogrammy[IntSubsettableHistogram]
		// intValueBuckets is populated at startup from intExponentialBuckets.buckets()
		// converted to tally.ValueBuckets. This ensures bucket labels emitted to metrics
		// backends render as plain integers ("1024") rather than duration strings
		// ("1.024µs"), which Grafana cannot parse as numeric bucket boundaries.
		// See IntExponentialHistogram for usage.
		intValueBuckets tally.ValueBuckets
	}

	// scopeDefinition holds the tag definitions for a scope
	scopeDefinition struct {
		operation string            // 'operation' tag for scope
		tags      map[string]string // additional tags for scope
	}

	// ServiceIdx is an index that uniquely identifies the service
	ServiceIdx int

	// ScopeIdx is an index that uniquely identifies an operation, which is required to form a new metrics scope
	ScopeIdx int

	// MetricIdx is an index that uniquely identifies the metric definition
	MetricIdx int
)

func (s scopeDefinition) GetOperationString() string {
	return s.operation
}

// MetricTypes which are supported
const (
	Counter MetricType = iota
	Timer
	Gauge
	Histogram
)

// Service names for all services that emit metrics.
const (
	Common ServiceIdx = iota
	Frontend
	History
	Matching
	Worker

	NumServices
)

// This package should hold all the metrics and tags for cadence
// Note that to better support Prometheus, metric name and tag name
// should match the regex [a-zA-Z_][a-zA-Z0-9_]*, tag value can be any Unicode characters.
// See more https://prometheus.io/docs/concepts/data_model/#metric-names-and-labels

// Common tags for all services
const (
	OperationTagName      = "operation"
	CadenceRoleTagName    = "cadence_role"
	CadenceServiceTagName = "cadence_service"
	StatsTypeTagName      = "stats_type"
	CacheTypeTagName      = "cache_type"
)

// Common tag values
const (
	HistoryClientRoleTagValue  = "history_client"
	MatchingClientRoleTagValue = "matching_client"
	FrontendClientRoleTagValue = "frontend_client"
	AdminClientRoleTagValue    = "admin_client"
	DCRedirectionRoleTagValue  = "dc_redirection"
	BlobstoreRoleTagValue      = "blobstore"

	SizeStatsTypeTagValue  = "size"
	CountStatsTypeTagValue = "count"

	MutableStateCacheTypeTagValue = "mutablestate"
	EventsCacheTypeTagValue       = "events"
	LRUCacheTypeTagValue          = "lru"
	ReplicationCacheTypeTagValue  = "replication"
	SourceClusterNoneTagValue     = "none"
)

// Common service base metrics
const (
	RestartCount            = "restarts"
	NumGoRoutinesGauge      = "num_goroutines"
	GoMaxProcsGauge         = "gomaxprocs"
	MemoryAllocatedGauge    = "memory_allocated"
	MemoryTotalAllocGauge   = "memory_total_alloc"
	MemoryHeapGauge         = "memory_heap"
	MemoryHeapIdleGauge     = "memory_heapidle"
	MemoryHeapInuseGauge    = "memory_heapinuse"
	MemoryHeapSysGauge      = "memory_heapsys"
	MemoryHeapReleasedGauge = "memory_heapreleased"
	MemoryHeapObjectsGauge  = "memory_heapobjects"
	MemoryStackGauge        = "memory_stack"
	MemoryStackSysGauge     = "memory_stacksys"
	MemoryMallocsGauge      = "memory_mallocs"
	MemoryFreesGauge        = "memory_frees"
	MemoryNextGCGauge       = "memory_next_gc"
	MemoryGCCPUFracGauge    = "memory_gc_cpu_frac"
	NumGCCounter            = "memory_num_gc"
	GcPauseMsTimer          = "memory_gc_pause_ms"
	GcCPUTotalGauge         = "memory_gc_cpu_total"
	CPUTotalGauge           = "memory_cpu_total"
)

// ServiceMetrics are types for common service base metrics
var ServiceMetrics = map[MetricName]MetricType{
	RestartCount: Counter,
}

// GoRuntimeMetrics represent the runtime stats from go runtime
var GoRuntimeMetrics = map[MetricName]MetricType{
	NumGoRoutinesGauge:      Gauge,
	GoMaxProcsGauge:         Gauge,
	MemoryAllocatedGauge:    Gauge,
	MemoryTotalAllocGauge:   Gauge,
	MemoryHeapGauge:         Gauge,
	MemoryHeapIdleGauge:     Gauge,
	MemoryHeapInuseGauge:    Gauge,
	MemoryHeapSysGauge:      Gauge,
	MemoryHeapReleasedGauge: Gauge,
	MemoryHeapObjectsGauge:  Gauge,
	MemoryStackGauge:        Gauge,
	MemoryStackSysGauge:     Gauge,
	MemoryMallocsGauge:      Gauge,
	MemoryFreesGauge:        Gauge,
	MemoryNextGCGauge:       Gauge,
	MemoryGCCPUFracGauge:    Gauge,
	NumGCCounter:            Counter,
	GcPauseMsTimer:          Timer,
	GcCPUTotalGauge:         Gauge,
	CPUTotalGauge:           Gauge,
}

// Scopes enum
const (
	// -- Common Operation scopes --

	// PersistenceCreateShardScope tracks CreateShard calls made by service to persistence layer
	PersistenceCreateShardScope ScopeIdx = iota
	// PersistenceGetShardScope tracks GetShard calls made by service to persistence layer
	PersistenceGetShardScope
	// PersistenceUpdateShardScope tracks UpdateShard calls made by service to persistence layer
	PersistenceUpdateShardScope
	// PersistenceAcquireShardScope tracks AcquireShard calls made by service to persistence layer
	PersistenceAcquireShardScope
	// PersistenceCreateWorkflowExecutionScope tracks CreateWorkflowExecution calls made by service to persistence layer
	PersistenceCreateWorkflowExecutionScope
	// PersistenceGetWorkflowExecutionScope tracks GetWorkflowExecution calls made by service to persistence layer
	PersistenceGetWorkflowExecutionScope
	// PersistenceUpdateWorkflowExecutionScope tracks UpdateWorkflowExecution calls made by service to persistence layer
	PersistenceUpdateWorkflowExecutionScope
	// PersistenceConflictResolveWorkflowExecutionScope tracks ConflictResolveWorkflowExecution calls made by service to persistence layer
	PersistenceConflictResolveWorkflowExecutionScope
	// PersistenceResetWorkflowExecutionScope tracks ResetWorkflowExecution calls made by service to persistence layer
	PersistenceResetWorkflowExecutionScope
	// PersistenceDeleteWorkflowExecutionScope tracks DeleteWorkflowExecution calls made by service to persistence layer
	PersistenceDeleteWorkflowExecutionScope
	// PersistenceDeleteCurrentWorkflowExecutionScope tracks DeleteCurrentWorkflowExecution calls made by service to persistence layer
	PersistenceDeleteCurrentWorkflowExecutionScope
	// PersistenceGetCurrentExecutionScope tracks GetCurrentExecution calls made by service to persistence layer
	PersistenceGetCurrentExecutionScope
	// PersistenceIsWorkflowExecutionExistsScope tracks IsWorkflowExecutionExists calls made by service to persistence layer
	PersistenceIsWorkflowExecutionExistsScope
	// PersistenceListCurrentExecutionsScope tracks ListCurrentExecutions calls made by service to persistence layer
	PersistenceListCurrentExecutionsScope
	// PersistenceListConcreteExecutionsScope tracks ListConcreteExecutions calls made by service to persistence layer
	PersistenceListConcreteExecutionsScope
	// PersistenceGetTransferTasksScope tracks GetTransferTasks calls made by service to persistence layer
	PersistenceGetTransferTasksScope
	// PersistenceCompleteTransferTaskScope tracks CompleteTransferTasks calls made by service to persistence layer
	PersistenceCompleteTransferTaskScope
	// PersistenceGetCrossClusterTasksScope tracks GetCrossClusterTasks calls made by service to persistence layer
	PersistenceGetCrossClusterTasksScope
	// PersistenceCompleteCrossClusterTaskScope tracks CompleteCrossClusterTasks calls made by service to persistence layer
	PersistenceCompleteCrossClusterTaskScope
	// PersistenceGetReplicationTasksScope tracks GetReplicationTasks calls made by service to persistence layer
	PersistenceGetReplicationTasksScope
	// PersistenceCompleteReplicationTaskScope tracks CompleteReplicationTasks calls made by service to persistence layer
	PersistenceCompleteReplicationTaskScope
	// PersistencePutReplicationTaskToDLQScope tracks PersistencePutReplicationTaskToDLQScope calls made by service to persistence layer
	PersistencePutReplicationTaskToDLQScope
	// PersistenceGetReplicationTasksFromDLQScope tracks PersistenceGetReplicationTasksFromDLQScope calls made by service to persistence layer
	PersistenceGetReplicationTasksFromDLQScope
	// PersistenceGetReplicationDLQSizeScope tracks PersistenceGetReplicationDLQSizeScope calls made by service to persistence layer
	PersistenceGetReplicationDLQSizeScope
	// PersistenceDeleteReplicationTaskFromDLQScope tracks PersistenceDeleteReplicationTaskFromDLQScope calls made by service to persistence layer
	PersistenceDeleteReplicationTaskFromDLQScope
	// PersistenceRangeDeleteReplicationTaskFromDLQScope tracks PersistenceRangeDeleteReplicationTaskFromDLQScope calls made by service to persistence layer
	PersistenceRangeDeleteReplicationTaskFromDLQScope
	// PersistenceCreateFailoverMarkerTasksScope tracks CreateFailoverMarkerTasks calls made by service to persistence layer
	PersistenceCreateFailoverMarkerTasksScope
	// PersistenceCreateHistoryTasksScope tracks CreateHistoryTasks calls made by service to persistence layer
	PersistenceCreateHistoryTasksScope
	// PersistenceGetTimerIndexTasksScope tracks GetTimerIndexTasks calls made by service to persistence layer
	PersistenceGetTimerIndexTasksScope
	// PersistenceCompleteTimerTaskScope tracks CompleteTimerTasks calls made by service to persistence layer
	PersistenceCompleteTimerTaskScope
	// PersistenceGetHistoryTasksScope tracks GetHistoryTasks calls made by service to persistence layer
	PersistenceGetHistoryTasksScope
	// PersistenceCompleteHistoryTaskScope tracks CompleteHistoryTask calls made by service to persistence layer
	PersistenceCompleteHistoryTaskScope
	// PersistenceRangeCompleteHistoryTaskScope tracks RangeCompleteHistoryTask calls made by service to persistence layer
	PersistenceRangeCompleteHistoryTaskScope
	// PersistenceCreateTasksScope tracks CreateTask calls made by service to persistence layer
	PersistenceCreateTasksScope
	// PersistenceGetTasksScope tracks GetTasks calls made by service to persistence layer
	PersistenceGetTasksScope
	// PersistenceCompleteTaskScope tracks CompleteTask calls made by service to persistence layer
	PersistenceCompleteTaskScope
	// PersistenceCompleteTasksLessThanScope is the metric scope for persistence.TaskManager.PersistenceCompleteTasksLessThan API
	PersistenceCompleteTasksLessThanScope
	// PersistenceGetOrphanTasksScope is the metric scope for persistence.TaskManager.GetOrphanTasks API
	PersistenceGetOrphanTasksScope
	// PersistenceLeaseTaskListScope tracks LeaseTaskList calls made by service to persistence layer
	PersistenceLeaseTaskListScope
	// PersistenceGetTaskListScope tracks GetTaskList calls made by service to persistence layer
	PersistenceGetTaskListScope
	// PersistenceUpdateTaskListScope tracks PersistenceUpdateTaskListScope calls made by service to persistence layer
	PersistenceUpdateTaskListScope
	// PersistenceListTaskListScope is the metric scope for persistence.TaskManager.ListTaskList API
	PersistenceListTaskListScope
	// PersistenceDeleteTaskListScope is the metric scope for persistence.TaskManager.DeleteTaskList API
	PersistenceDeleteTaskListScope
	// PersistenceGetTaskListSizeScope is the metric scope for persistence.TaskManager.GetTaskListSize API
	PersistenceGetTaskListSizeScope
	// PersistenceAppendHistoryEventsScope tracks AppendHistoryEvents calls made by service to persistence layer
	PersistenceAppendHistoryEventsScope
	// PersistenceGetWorkflowExecutionHistoryScope tracks GetWorkflowExecutionHistory calls made by service to persistence layer
	PersistenceGetWorkflowExecutionHistoryScope
	// PersistenceDeleteWorkflowExecutionHistoryScope tracks DeleteWorkflowExecutionHistory calls made by service to persistence layer
	PersistenceDeleteWorkflowExecutionHistoryScope
	// PersistenceCreateDomainScope tracks CreateDomain calls made by service to persistence layer
	PersistenceCreateDomainScope
	// PersistenceGetDomainScope tracks GetDomain calls made by service to persistence layer
	PersistenceGetDomainScope
	// PersistenceUpdateDomainScope tracks UpdateDomain calls made by service to persistence layer
	PersistenceUpdateDomainScope
	// PersistenceDeleteDomainScope tracks DeleteDomain calls made by service to persistence layer
	PersistenceDeleteDomainScope
	// PersistenceDeleteDomainByNameScope tracks DeleteDomainByName calls made by service to persistence layer
	PersistenceDeleteDomainByNameScope
	// PersistenceListDomainsScope tracks DeleteDomainByName calls made by service to persistence layer
	PersistenceListDomainsScope
	// PersistenceGetMetadataScope tracks DeleteDomainByName calls made by service to persistence layer
	PersistenceGetMetadataScope
	// PersistenceRecordWorkflowExecutionStartedScope tracks RecordWorkflowExecutionStarted calls made by service to persistence layer
	PersistenceRecordWorkflowExecutionStartedScope
	// PersistenceRecordWorkflowExecutionClosedScope tracks RecordWorkflowExecutionClosed calls made by service to persistence layer
	PersistenceRecordWorkflowExecutionClosedScope
	// PersistenceRecordWorkflowExecutionUninitializedScope tracks RecordWorkflowExecutionUninitialized calls made by service to persistence layer
	PersistenceRecordWorkflowExecutionUninitializedScope
	// PersistenceUpsertWorkflowExecutionScope tracks UpsertWorkflowExecution calls made by service to persistence layer
	PersistenceUpsertWorkflowExecutionScope
	// PersistenceListOpenWorkflowExecutionsScope tracks ListOpenWorkflowExecutions calls made by service to persistence layer
	PersistenceListOpenWorkflowExecutionsScope
	// PersistenceListClosedWorkflowExecutionsScope tracks ListClosedWorkflowExecutions calls made by service to persistence layer
	PersistenceListClosedWorkflowExecutionsScope
	// PersistenceListOpenWorkflowExecutionsByTypeScope tracks ListOpenWorkflowExecutionsByType calls made by service to persistence layer
	PersistenceListOpenWorkflowExecutionsByTypeScope
	// PersistenceListClosedWorkflowExecutionsByTypeScope tracks ListClosedWorkflowExecutionsByType calls made by service to persistence layer
	PersistenceListClosedWorkflowExecutionsByTypeScope
	// PersistenceListOpenWorkflowExecutionsByWorkflowIDScope tracks ListOpenWorkflowExecutionsByWorkflowID calls made by service to persistence layer
	PersistenceListOpenWorkflowExecutionsByWorkflowIDScope
	// PersistenceListClosedWorkflowExecutionsByWorkflowIDScope tracks ListClosedWorkflowExecutionsByWorkflowID calls made by service to persistence layer
	PersistenceListClosedWorkflowExecutionsByWorkflowIDScope
	// PersistenceListClosedWorkflowExecutionsByStatusScope tracks ListClosedWorkflowExecutionsByStatus calls made by service to persistence layer
	PersistenceListClosedWorkflowExecutionsByStatusScope
	// PersistenceGetClosedWorkflowExecutionScope tracks GetClosedWorkflowExecution calls made by service to persistence layer
	PersistenceGetClosedWorkflowExecutionScope
	// PersistenceVisibilityDeleteWorkflowExecutionScope is the metrics scope for persistence.VisibilityManager.DeleteWorkflowExecution
	PersistenceVisibilityDeleteWorkflowExecutionScope
	// PersistenceDeleteUninitializedWorkflowExecutionScope tracks DeleteUninitializedWorkflowExecution calls made by service to persistence layer
	PersistenceDeleteUninitializedWorkflowExecutionScope
	// PersistenceListWorkflowExecutionsScope tracks ListWorkflowExecutions calls made by service to persistence layer
	PersistenceListWorkflowExecutionsScope
	// PersistenceScanWorkflowExecutionsScope tracks ScanWorkflowExecutions calls made by service to persistence layer
	PersistenceScanWorkflowExecutionsScope
	// PersistenceCountWorkflowExecutionsScope tracks CountWorkflowExecutions calls made by service to persistence layer
	PersistenceCountWorkflowExecutionsScope
	// PersistenceEnqueueMessageScope tracks Enqueue calls made by service to persistence layer
	PersistenceEnqueueMessageScope
	// PersistenceEnqueueMessageToDLQScope tracks Enqueue DLQ calls made by service to persistence layer
	PersistenceEnqueueMessageToDLQScope
	// PersistenceReadMessagesScope tracks ReadMessages calls made by service to persistence layer
	PersistenceReadMessagesScope
	// PersistenceReadMessagesFromDLQScope tracks ReadMessagesFromDLQ calls made by service to persistence layer
	PersistenceReadMessagesFromDLQScope
	// PersistenceDeleteMessagesBeforeScope tracks DeleteMessages calls made by service to persistence layer
	PersistenceDeleteMessagesBeforeScope
	// PersistenceDeleteMessageFromDLQScope tracks DeleteMessageFromDLQ calls made by service to persistence layer
	PersistenceDeleteMessageFromDLQScope
	// PersistenceRangeDeleteMessagesFromDLQScope tracks RangeDeleteMessagesFromDLQ calls made by service to persistence layer
	PersistenceRangeDeleteMessagesFromDLQScope
	// PersistenceUpdateAckLevelScope tracks UpdateAckLevel calls made by service to persistence layer
	PersistenceUpdateAckLevelScope
	// PersistenceGetAckLevelsScope tracks GetAckLevel calls made by service to persistence layer
	PersistenceGetAckLevelsScope
	// PersistenceUpdateDLQAckLevelScope tracks UpdateDLQAckLevel calls made by service to persistence layer
	PersistenceUpdateDLQAckLevelScope
	// PersistenceGetDLQAckLevelsScope tracks GetDLQAckLevel calls made by service to persistence layer
	PersistenceGetDLQAckLevelsScope
	// PersistenceGetDLQSizeScope tracks GetDLQSize calls made by service to persistence layer
	PersistenceGetDLQSizeScope
	// PersistenceFetchDynamicConfigScope tracks FetchDynamicConfig calls made by service to persistence layer
	PersistenceFetchDynamicConfigScope
	// PersistenceUpdateDynamicConfigScope tracks UpdateDynamicConfig calls made by service to persistence layer
	PersistenceUpdateDynamicConfigScope
	// PersistenceShardRequestCountScope tracks number of persistence calls made to each shard
	PersistenceShardRequestCountScope
	// PersistencePerHostScope is a constant scope for per-host persistence latency metrics
	PersistencePerHostScope
	// PersistenceGetActiveClusterSelectionPolicyScope tracks GetActiveClusterSelectionPolicy calls made by service to persistence layer
	PersistenceGetActiveClusterSelectionPolicyScope
	// PersistenceDeleteActiveClusterSelectionPolicyScope tracks DeleteActiveClusterSelectionPolicy calls made by service to persistence layer
	PersistenceDeleteActiveClusterSelectionPolicyScope
	// PersistenceFetchWorkflowTimerTasksForCleanupScope tracks FetchWorkflowTimerTasksForCleanup calls
	PersistenceFetchWorkflowTimerTasksForCleanupScope

	// ResolverHostNotFoundScope is a simple low level error indicating a lookup failed in the membership resolver
	ResolverHostNotFoundScope
	// HashringScope is a metrics scope for emitting events for the service hashrhing
	HashringScope
	// ShardManagerOnboardingScope is a metrics scope for the matching → shard-manager onboarding percentage gauge.
	ShardManagerOnboardingScope
	// ShardManagerHistoryOnboardingScope is a metrics scope for the history → shard-manager onboarding percentage gauge.
	ShardManagerHistoryOnboardingScope
	// ShardDistributorResolverScope is a metrics scope for matching routing decisions.
	ShardDistributorResolverScope
	// HistoryClientStartWorkflowExecutionScope tracks RPC calls to history service
	HistoryClientStartWorkflowExecutionScope
	// HistoryClientDescribeHistoryHostScope tracks RPC calls to history service
	HistoryClientDescribeHistoryHostScope
	// HistoryClientRemoveTaskScope tracks RPC calls to history service
	HistoryClientRemoveTaskScope
	// HistoryClientCloseShardScope tracks RPC calls to history service
	HistoryClientCloseShardScope
	// HistoryClientResetQueueScope tracks RPC calls to history service
	HistoryClientResetQueueScope
	// HistoryClientDescribeQueueScope tracks RPC calls to history service
	HistoryClientDescribeQueueScope
	// HistoryClientRecordActivityTaskHeartbeatScope tracks RPC calls to history service
	HistoryClientRecordActivityTaskHeartbeatScope
	// HistoryClientRespondDecisionTaskCompletedScope tracks RPC calls to history service
	HistoryClientRespondDecisionTaskCompletedScope
	// HistoryClientRespondDecisionTaskFailedScope tracks RPC calls to history service
	HistoryClientRespondDecisionTaskFailedScope
	// HistoryClientRespondActivityTaskCompletedScope tracks RPC calls to history service
	HistoryClientRespondActivityTaskCompletedScope
	// HistoryClientRespondActivityTaskFailedScope tracks RPC calls to history service
	HistoryClientRespondActivityTaskFailedScope
	// HistoryClientRespondActivityTaskCanceledScope tracks RPC calls to history service
	HistoryClientRespondActivityTaskCanceledScope
	// HistoryClientDescribeMutableStateScope tracks RPC calls to history service
	HistoryClientDescribeMutableStateScope
	// HistoryClientGetMutableStateScope tracks RPC calls to history service
	HistoryClientGetMutableStateScope
	// HistoryClientPollMutableStateScope tracks RPC calls to history service
	HistoryClientPollMutableStateScope
	// HistoryClientResetStickyTaskListScope tracks RPC calls to history service
	HistoryClientResetStickyTaskListScope
	// HistoryClientDescribeWorkflowExecutionScope tracks RPC calls to history service
	HistoryClientDescribeWorkflowExecutionScope
	// HistoryClientRecordDecisionTaskStartedScope tracks RPC calls to history service
	HistoryClientRecordDecisionTaskStartedScope
	// HistoryClientRecordActivityTaskStartedScope tracks RPC calls to history service
	HistoryClientRecordActivityTaskStartedScope
	// HistoryClientRequestCancelWorkflowExecutionScope tracks RPC calls to history service
	HistoryClientRequestCancelWorkflowExecutionScope
	// HistoryClientSignalWorkflowExecutionScope tracks RPC calls to history service
	HistoryClientSignalWorkflowExecutionScope
	// HistoryClientSignalWithStartWorkflowExecutionScope tracks RPC calls to history service
	HistoryClientSignalWithStartWorkflowExecutionScope
	// HistoryClientRemoveSignalMutableStateScope tracks RPC calls to history service
	HistoryClientRemoveSignalMutableStateScope
	// HistoryClientTerminateWorkflowExecutionScope tracks RPC calls to history service
	HistoryClientTerminateWorkflowExecutionScope
	// HistoryClientResetWorkflowExecutionScope tracks RPC calls to history service
	HistoryClientResetWorkflowExecutionScope
	// HistoryClientScheduleDecisionTaskScope tracks RPC calls to history service
	HistoryClientScheduleDecisionTaskScope
	// HistoryClientRecordChildExecutionCompletedScope tracks RPC calls to history service
	HistoryClientRecordChildExecutionCompletedScope
	// HistoryClientRecordSemaphoreAcquiredScope tracks RPC calls to history service
	HistoryClientRecordSemaphoreAcquiredScope
	// HistoryClientSyncShardStatusScope tracks RPC calls to history service
	HistoryClientReplicateEventsV2Scope
	// HistoryClientReplicateRawEventsV2Scope tracks RPC calls to history service
	HistoryClientSyncShardStatusScope
	// HistoryClientSyncActivityScope tracks RPC calls to history service
	HistoryClientSyncActivityScope
	// HistoryClientReplicateWorkflowPreparingEndedScope tracks RPC calls to history service
	HistoryClientReplicateWorkflowPreparingEndedScope
	// HistoryClientImportWorkflowExecutionScope tracks RPC calls to history service
	HistoryClientImportWorkflowExecutionScope
	// HistoryClientCompleteImportWorkflowExecutionScope tracks RPC calls to history service
	HistoryClientCompleteImportWorkflowExecutionScope
	// HistoryClientGetReplicationTasksScope tracks RPC calls to history service
	HistoryClientGetReplicationTasksScope
	// HistoryClientGetDLQReplicationTasksScope tracks RPC calls to history service
	HistoryClientGetDLQReplicationTasksScope
	// HistoryClientQueryWorkflowScope tracks RPC calls to history service
	HistoryClientQueryWorkflowScope
	// HistoryClientReapplyEventsScope tracks RPC calls to history service
	HistoryClientReapplyEventsScope
	// HistoryClientCountDLQMessagesScope tracks RPC calls to history service
	HistoryClientCountDLQMessagesScope
	// HistoryClientReadDLQMessagesScope tracks RPC calls to history service
	HistoryClientReadDLQMessagesScope
	// HistoryClientPurgeDLQMessagesScope tracks RPC calls to history service
	HistoryClientPurgeDLQMessagesScope
	// HistoryClientMergeDLQMessagesScope tracks RPC calls to history service
	HistoryClientMergeDLQMessagesScope
	// HistoryClientRefreshWorkflowTasksScope tracks RPC calls to history service
	HistoryClientRefreshWorkflowTasksScope
	// HistoryClientNotifyFailoverMarkersScope tracks RPC calls to history service
	HistoryClientNotifyFailoverMarkersScope
	// HistoryClientGetCrossClusterTasksScope tracks RPC calls to history service
	HistoryClientGetCrossClusterTasksScope
	// HistoryClientRespondCrossClusterTasksCompletedScope tracks RPC calls to history service
	HistoryClientRespondCrossClusterTasksCompletedScope
	// HistoryClientGetFailoverInfoScope tracks RPC calls to history service
	HistoryClientGetFailoverInfoScope
	// HistoryClientGetDLQReplicationMessagesScope tracks RPC calls to history service
	HistoryClientGetDLQReplicationMessagesScope
	// HistoryClientGetReplicationMessagesScope tracks RPC calls to history service
	HistoryClientGetReplicationMessagesScope
	// HistoryClientWfIDCacheScope tracks workflow ID cache metrics
	HistoryClientWfIDCacheScope
	// HistoryClientRatelimitUpdateScope tracks global ratelimiter related calls to history service
	HistoryClientRatelimitUpdateScope
	// HistoryClientEnqueueAsyncWorkflowMessageScope tracks EnqueueAsyncWorkflowMessage calls to history service
	HistoryClientEnqueueAsyncWorkflowMessageScope

	// MatchingClientPollForDecisionTaskScope tracks RPC calls to matching service
	MatchingClientPollForDecisionTaskScope
	// MatchingClientPollForActivityTaskScope tracks RPC calls to matching service
	MatchingClientPollForActivityTaskScope
	// MatchingClientAddActivityTaskScope tracks RPC calls to matching service
	MatchingClientAddActivityTaskScope
	// MatchingClientAddDecisionTaskScope tracks RPC calls to matching service
	MatchingClientAddDecisionTaskScope
	// MatchingClientQueryWorkflowScope tracks RPC calls to matching service
	MatchingClientQueryWorkflowScope
	// MatchingClientRespondQueryTaskCompletedScope tracks RPC calls to matching service
	MatchingClientRespondQueryTaskCompletedScope
	// MatchingClientCancelOutstandingPollScope tracks RPC calls to matching service
	MatchingClientCancelOutstandingPollScope
	// MatchingClientDescribeTaskListScope tracks RPC calls to matching service
	MatchingClientDescribeTaskListScope
	// MatchingClientListTaskListPartitionsScope tracks RPC calls to matching service
	MatchingClientListTaskListPartitionsScope
	// MatchingClientGetTaskListsByDomainScope tracks RPC calls to matching service
	MatchingClientGetTaskListsByDomainScope
	// MatchingClientUpdateTaskListPartitionConfigScope tracks RPC calls to matching service
	MatchingClientUpdateTaskListPartitionConfigScope
	// MatchingClientRefreshTaskListPartitionConfigScope tracks RPC calls to matching service
	MatchingClientRefreshTaskListPartitionConfigScope
	// MatchingClientAcquireSemaphoreScope tracks RPC calls to matching service
	MatchingClientAcquireSemaphoreScope
	// MatchingClientReleaseSemaphoreScope tracks RPC calls to matching service
	MatchingClientReleaseSemaphoreScope
	// MatchingClientGetSemaphoreTokenByOwnerScope tracks RPC calls to matching service
	MatchingClientGetSemaphoreTokenByOwnerScope

	// FrontendClientDeleteDomainScope tracks RPC calls to frontend service
	FrontendClientDeleteDomainScope
	// FrontendClientDeprecateDomainScope tracks RPC calls to frontend service
	FrontendClientDeprecateDomainScope
	// FrontendClientDescribeDomainScope tracks RPC calls to frontend service
	FrontendClientDescribeDomainScope
	// FrontendClientDescribeTaskListScope tracks RPC calls to frontend service
	FrontendClientDescribeTaskListScope
	// FrontendClientDescribeWorkflowExecutionScope tracks RPC calls to frontend service
	FrontendClientDescribeWorkflowExecutionScope
	// FrontendClientDiagnoseWorkflowExecutionScope tracks RPC calls to frontend service
	FrontendClientDiagnoseWorkflowExecutionScope
	// FrontendClientGetWorkflowExecutionHistoryScope tracks RPC calls to frontend service
	FrontendClientGetWorkflowExecutionHistoryScope
	// FrontendClientGetWorkflowExecutionRawHistoryScope tracks RPC calls to frontend service
	FrontendClientGetWorkflowExecutionRawHistoryScope
	// FrontendClientPollForWorkflowExecutionRawHistoryScope tracks RPC calls to frontend service
	FrontendClientPollForWorkflowExecutionRawHistoryScope
	// FrontendClientListArchivedWorkflowExecutionsScope tracks RPC calls to frontend service
	FrontendClientListArchivedWorkflowExecutionsScope
	// FrontendClientListClosedWorkflowExecutionsScope tracks RPC calls to frontend service
	FrontendClientListClosedWorkflowExecutionsScope
	// FrontendClientListDomainsScope tracks RPC calls to frontend service
	FrontendClientListDomainsScope
	// FrontendClientListOpenWorkflowExecutionsScope tracks RPC calls to frontend service
	FrontendClientListOpenWorkflowExecutionsScope
	// FrontendClientPollForActivityTaskScope tracks RPC calls to frontend service
	FrontendClientPollForActivityTaskScope
	// FrontendClientPollForDecisionTaskScope tracks RPC calls to frontend service
	FrontendClientPollForDecisionTaskScope
	// FrontendClientQueryWorkflowScope tracks RPC calls to frontend service
	FrontendClientQueryWorkflowScope
	// FrontendClientRecordActivityTaskHeartbeatScope tracks RPC calls to frontend service
	FrontendClientRecordActivityTaskHeartbeatScope
	// FrontendClientRecordActivityTaskHeartbeatByIDScope tracks RPC calls to frontend service
	FrontendClientRecordActivityTaskHeartbeatByIDScope
	// FrontendClientRegisterDomainScope tracks RPC calls to frontend service
	FrontendClientRegisterDomainScope
	// FrontendClientRequestCancelWorkflowExecutionScope tracks RPC calls to frontend service
	FrontendClientRequestCancelWorkflowExecutionScope
	// FrontendClientResetStickyTaskListScope tracks RPC calls to frontend service
	FrontendClientResetStickyTaskListScope
	// FrontendClientRefreshWorkflowTasksScope tracks RPC calls to frontend service
	FrontendClientRefreshWorkflowTasksScope
	// FrontendClientResetWorkflowExecutionScope tracks RPC calls to frontend service
	FrontendClientResetWorkflowExecutionScope
	// FrontendClientRespondActivityTaskCanceledScope tracks RPC calls to frontend service
	FrontendClientRespondActivityTaskCanceledScope
	// FrontendClientRespondActivityTaskCanceledByIDScope tracks RPC calls to frontend service
	FrontendClientRespondActivityTaskCanceledByIDScope
	// FrontendClientRespondActivityTaskCompletedScope tracks RPC calls to frontend service
	FrontendClientRespondActivityTaskCompletedScope
	// FrontendClientRespondActivityTaskCompletedByIDScope tracks RPC calls to frontend service
	FrontendClientRespondActivityTaskCompletedByIDScope
	// FrontendClientRespondActivityTaskFailedScope tracks RPC calls to frontend service
	FrontendClientRespondActivityTaskFailedScope
	// FrontendClientRespondActivityTaskFailedByIDScope tracks RPC calls to frontend service
	FrontendClientRespondActivityTaskFailedByIDScope
	// FrontendClientRespondDecisionTaskCompletedScope tracks RPC calls to frontend service
	FrontendClientRespondDecisionTaskCompletedScope
	// FrontendClientRespondDecisionTaskFailedScope tracks RPC calls to frontend service
	FrontendClientRespondDecisionTaskFailedScope
	// FrontendClientRespondQueryTaskCompletedScope tracks RPC calls to frontend service
	FrontendClientRespondQueryTaskCompletedScope
	// FrontendClientSignalWithStartWorkflowExecutionScope tracks RPC calls to frontend service
	FrontendClientSignalWithStartWorkflowExecutionScope
	// FrontendClientSignalWorkflowExecutionAsyncScope tracks RPC calls to frontend service
	FrontendClientSignalWithStartWorkflowExecutionAsyncScope
	// FrontendClientSignalWorkflowExecutionScope tracks RPC calls to frontend service
	FrontendClientSignalWorkflowExecutionScope
	// FrontendClientStartWorkflowExecutionScope tracks RPC calls to frontend service
	FrontendClientStartWorkflowExecutionScope
	// FrontendClientStartWorkflowExecutionAsyncScope tracks RPC calls to frontend service
	FrontendClientStartWorkflowExecutionAsyncScope
	// FrontendClientRestartWorkflowExecutionScope tracks RPC calls to frontend service
	FrontendClientRestartWorkflowExecutionScope
	// FrontendClientTerminateWorkflowExecutionScope tracks RPC calls to frontend service
	FrontendClientTerminateWorkflowExecutionScope
	// FrontendClientUpdateDomainScope tracks RPC calls to frontend service
	FrontendClientUpdateDomainScope
	// FrontendClientFailoverDomainScope tracks RPC calls to frontend service
	FrontendClientFailoverDomainScope
	// FrontendClientListFailoverHistoryScope tracks RPC calls to frontend service
	FrontendClientListFailoverHistoryScope
	// FrontendClientCreateScheduleScope tracks RPC calls to frontend service
	FrontendClientCreateScheduleScope
	// FrontendClientDescribeScheduleScope tracks RPC calls to frontend service
	FrontendClientDescribeScheduleScope
	// FrontendClientUpdateScheduleScope tracks RPC calls to frontend service
	FrontendClientUpdateScheduleScope
	// FrontendClientDeleteScheduleScope tracks RPC calls to frontend service
	FrontendClientDeleteScheduleScope
	// FrontendClientPauseScheduleScope tracks RPC calls to frontend service
	FrontendClientPauseScheduleScope
	// FrontendClientUnpauseScheduleScope tracks RPC calls to frontend service
	FrontendClientUnpauseScheduleScope
	// FrontendClientBackfillScheduleScope tracks RPC calls to frontend service
	FrontendClientBackfillScheduleScope
	// FrontendClientListSchedulesScope tracks RPC calls to frontend service
	FrontendClientListSchedulesScope
	// FrontendClientExportWorkflowExecutionScope tracks RPC calls to frontend service
	FrontendClientExportWorkflowExecutionScope
	// FrontendClientImportWorkflowExecutionScope tracks RPC calls to frontend service
	FrontendClientImportWorkflowExecutionScope
	// FrontendClientCompleteImportWorkflowExecutionScope tracks RPC calls to frontend service
	FrontendClientCompleteImportWorkflowExecutionScope
	// FrontendClientStartBatchOperationScope tracks RPC calls to frontend service
	FrontendClientStartBatchOperationScope
	// FrontendClientStopBatchOperationScope tracks RPC calls to frontend service
	FrontendClientStopBatchOperationScope
	// FrontendClientDescribeBatchOperationScope tracks RPC calls to frontend service
	FrontendClientDescribeBatchOperationScope
	// FrontendClientListBatchOperationsScope tracks RPC calls to frontend service
	FrontendClientListBatchOperationsScope
	// FrontendClientUpdateBatchOperationScope tracks RPC calls to frontend service
	FrontendClientUpdateBatchOperationScope
	// FrontendClientCreateSemaphoreScope tracks RPC calls to frontend service
	FrontendClientCreateSemaphoreScope
	// FrontendClientListWorkflowExecutionsScope tracks RPC calls to frontend service
	FrontendClientListWorkflowExecutionsScope
	// FrontendClientScanWorkflowExecutionsScope tracks RPC calls to frontend service
	FrontendClientScanWorkflowExecutionsScope
	// FrontendClientCountWorkflowExecutionsScope tracks RPC calls to frontend service
	FrontendClientCountWorkflowExecutionsScope
	// FrontendClientGetSearchAttributesScope tracks RPC calls to frontend service
	FrontendClientGetSearchAttributesScope
	// FrontendClientGetReplicationTasksScope tracks RPC calls to frontend service
	FrontendClientGetReplicationTasksScope
	// FrontendClientGetDomainReplicationTasksScope tracks RPC calls to frontend service
	FrontendClientGetDomainReplicationTasksScope
	// FrontendClientGetDLQReplicationTasksScope tracks RPC calls to frontend service
	FrontendClientGetDLQReplicationTasksScope
	// FrontendClientReapplyEventsScope tracks RPC calls to frontend service
	FrontendClientReapplyEventsScope
	// FrontendClientGetClusterInfoScope tracks RPC calls to frontend
	FrontendClientGetClusterInfoScope
	// FrontendClientListTaskListPartitionsScope tracks RPC calls to frontend service
	FrontendClientListTaskListPartitionsScope
	// FrontendClientGetTaskListsByDomainScope tracks RPC calls to frontend service
	FrontendClientGetTaskListsByDomainScope

	// AdminClientAddSearchAttributeScope tracks RPC calls to admin service
	AdminClientAddSearchAttributeScope
	// AdminClientCloseShardScope tracks RPC calls to admin service
	AdminClientCloseShardScope
	// AdminClientRemoveTaskScope tracks RPC calls to admin service
	AdminClientRemoveTaskScope
	// AdminClientResetQueueScope tracks RPC calls to admin service
	AdminClientResetQueueScope
	// AdminClientDescribeQueueScope tracks RPC calls to admin service
	AdminClientDescribeQueueScope
	// AdminClientDescribeHistoryHostScope tracks RPC calls to admin service
	AdminClientDescribeHistoryHostScope
	// AdminClientDescribeShardDistributionScope tracks RPC calls to admin service
	AdminClientDescribeShardDistributionScope
	// AdminClientDescribeWorkflowExecutionScope tracks RPC calls to admin service
	AdminClientDescribeWorkflowExecutionScope
	// AdminClientGetWorkflowExecutionRawHistoryV2Scope tracks RPC calls to admin service
	AdminClientGetWorkflowExecutionRawHistoryV2Scope
	// AdminClientDescribeClusterScope tracks RPC calls to admin service
	AdminClientDescribeClusterScope
	// AdminClientCountDLQMessagesScope tracks RPC calls to admin service
	AdminClientCountDLQMessagesScope
	// AdminClientReadDLQMessagesScope tracks RPC calls to admin service
	AdminClientReadDLQMessagesScope
	// AdminClientPurgeDLQMessagesScope tracks RPC calls to admin service
	AdminClientPurgeDLQMessagesScope
	// AdminClientMergeDLQMessagesScope tracks RPC calls to admin service
	AdminClientMergeDLQMessagesScope
	// AdminClientRefreshWorkflowTasksScope tracks RPC calls to admin service
	AdminClientRefreshWorkflowTasksScope
	// AdminClientResendReplicationTasksScope tracks RPC calls to admin service
	AdminClientResendReplicationTasksScope
	// AdminClientGetCrossClusterTasksScope tracks RPC calls to Admin service
	AdminClientGetCrossClusterTasksScope
	// AdminClientRespondCrossClusterTasksCompletedScope tracks RPC calls to Admin service
	AdminClientRespondCrossClusterTasksCompletedScope
	// AdminClientGetDynamicConfigScope tracks RPC calls to admin service
	AdminClientGetDynamicConfigScope
	// AdminClientUpdateDynamicConfigScope tracks RPC calls to admin service
	AdminClientUpdateDynamicConfigScope
	// AdminClientRestoreDynamicConfigScope tracks RPC calls to admin service
	AdminClientRestoreDynamicConfigScope
	// AdminClientListDynamicConfigScope tracks RPC calls to admin service
	AdminClientListDynamicConfigScope
	// AdminClientGetOperationalDynamicConfigScope tracks RPC calls to admin service
	AdminClientGetOperationalDynamicConfigScope
	// AdminClientUpdateOperationalDynamicConfigScope tracks RPC calls to admin service
	AdminClientUpdateOperationalDynamicConfigScope
	// AdminClientRestoreOperationalDynamicConfigScope tracks RPC calls to admin service
	AdminClientRestoreOperationalDynamicConfigScope
	// AdminClientListOperationalDynamicConfigScope tracks RPC calls to admin service
	AdminClientListOperationalDynamicConfigScope
	// AdminClientGetGlobalIsolationGroupsScope is a request to get all the global isolation-groups
	AdminClientGetGlobalIsolationGroupsScope
	// AdminClientUpdateGlobalIsolationGroupsScope is a request to update the global isolation-groups
	AdminClientUpdateGlobalIsolationGroupsScope
	// AdminClientGetDomainIsolationGroupsScope is a request to get the domains' isolation groups
	AdminClientGetDomainIsolationGroupsScope
	// AdminClientUpdateDomainIsolationGroupsScope is a request to update the domains isolation-groups
	AdminClientUpdateDomainIsolationGroupsScope
	// AdminClientDeleteWorkflowScope is the metric scope for admin.DeleteWorkflow
	AdminClientDeleteWorkflowScope
	// AdminClientMaintainCorruptWorkflowScope is the metric scope for admin.MaintainCorruptWorkflow
	AdminClientMaintainCorruptWorkflowScope
	// AdminClientGetReplicationTasksScope is the metric scope for admin.GetReplicationTasks
	AdminClientGetReplicationTasksScope
	// AdminClientReapplyEventsScope is the metric scope for admin.ReapplyEvents
	AdminClientReapplyEventsScope
	// AdminClientGetDLQReplicationMessagesScope is the metric scope for admin.GetDLQReplicationMessages
	AdminClientGetDLQReplicationMessagesScope
	// AdminClientGetDomainReplicationMessagesScope is the metric scope for admin.GetDomainReplicationMessages
	AdminClientGetDomainReplicationMessagesScope
	// AdminClientGetReplicationMessagesScope is the metric scope for admin.GetReplicationMessages
	AdminClientGetReplicationMessagesScope
	// AdminClientGetWorkflowExecutionRawHistoryScope is the metric scope for admin.GetDomainAsyncWorkflow
	AdminClientGetDomainAsyncWorkflowConfiguratonScope
	// AdminClientGetWorkflowExecutionRawHistoryScope is the metric scope for admin.UpdateDomainAsyncWorkflowConfiguration
	AdminClientUpdateDomainAsyncWorkflowConfiguratonScope
	// AdminClientUpdateTaskListPartitionConfigScope is the metrics scope for admin.UpdateTaskListPartitionConfig
	AdminClientUpdateTaskListPartitionConfigScope

	// DCRedirectionDeleteDomainScope tracks RPC calls for dc redirection
	DCRedirectionDeleteDomainScope
	// DCRedirectionDeleteDomainScope tracks RPC calls for dc redirection
	DCRedirectionDeprecateDomainScope
	// DCRedirectionFailoverDomainScope tracks RPC calls for dc redirection
	DCRedirectionFailoverDomainScope
	// DCRedirectionListFailoverHistoryScope tracks RPC calls for dc redirection
	DCRedirectionListFailoverHistoryScope
	// DCRedirectionDescribeDomainScope tracks RPC calls for dc redirection
	DCRedirectionDescribeDomainScope
	// DCRedirectionDescribeTaskListScope tracks RPC calls for dc redirection
	DCRedirectionDescribeTaskListScope
	// DCRedirectionDescribeWorkflowExecutionScope tracks RPC calls for dc redirection
	DCRedirectionDescribeWorkflowExecutionScope
	// DCRedirectionDiagnoseWorkflowExecutionScope tracks RPC calls for dc redirection
	DCRedirectionDiagnoseWorkflowExecutionScope
	// DCRedirectionExportWorkflowExecutionScope tracks RPC calls for dc redirection
	DCRedirectionExportWorkflowExecutionScope
	// DCRedirectionImportWorkflowExecutionScope tracks RPC calls for dc redirection
	DCRedirectionImportWorkflowExecutionScope
	// DCRedirectionCompleteImportWorkflowExecutionScope tracks RPC calls for dc redirection
	DCRedirectionCompleteImportWorkflowExecutionScope
	// DCRedirectionGetWorkflowExecutionHistoryScope tracks RPC calls for dc redirection
	DCRedirectionGetWorkflowExecutionHistoryScope
	// DCRedirectionGetWorkflowExecutionRawHistoryScope tracks RPC calls for dc redirection
	DCRedirectionGetWorkflowExecutionRawHistoryScope
	// DCRedirectionPollForWorklfowExecutionRawHistoryScope tracks RPC calls for dc redirection
	DCRedirectionPollForWorklfowExecutionRawHistoryScope
	// DCRedirectionListArchivedWorkflowExecutionsScope tracks RPC calls for dc redirection
	DCRedirectionListArchivedWorkflowExecutionsScope
	// DCRedirectionListClosedWorkflowExecutionsScope tracks RPC calls for dc redirection
	DCRedirectionListClosedWorkflowExecutionsScope
	// DCRedirectionListDomainsScope tracks RPC calls for dc redirection
	DCRedirectionListDomainsScope
	// DCRedirectionListOpenWorkflowExecutionsScope tracks RPC calls for dc redirection
	DCRedirectionListOpenWorkflowExecutionsScope
	// DCRedirectionListWorkflowExecutionsScope tracks RPC calls for dc redirection
	DCRedirectionListWorkflowExecutionsScope
	// DCRedirectionScanWorkflowExecutionsScope tracks RPC calls for dc redirection
	DCRedirectionScanWorkflowExecutionsScope
	// DCRedirectionCountWorkflowExecutionsScope tracks RPC calls for dc redirection
	DCRedirectionCountWorkflowExecutionsScope
	// DCRedirectionGetSearchAttributesScope tracks RPC calls for dc redirection
	DCRedirectionGetSearchAttributesScope
	// DCRedirectionPollForActivityTaskScope tracks RPC calls for dc redirection
	DCRedirectionPollForActivityTaskScope
	// DCRedirectionPollForDecisionTaskScope tracks RPC calls for dc redirection
	DCRedirectionPollForDecisionTaskScope
	// DCRedirectionQueryWorkflowScope tracks RPC calls for dc redirection
	DCRedirectionQueryWorkflowScope
	// DCRedirectionRecordActivityTaskHeartbeatScope tracks RPC calls for dc redirection
	DCRedirectionRecordActivityTaskHeartbeatScope
	// DCRedirectionRecordActivityTaskHeartbeatByIDScope tracks RPC calls for dc redirection
	DCRedirectionRecordActivityTaskHeartbeatByIDScope
	// DCRedirectionRegisterDomainScope tracks RPC calls for dc redirection
	DCRedirectionRegisterDomainScope
	// DCRedirectionRequestCancelWorkflowExecutionScope tracks RPC calls for dc redirection
	DCRedirectionRequestCancelWorkflowExecutionScope
	// DCRedirectionResetStickyTaskListScope tracks RPC calls for dc redirection
	DCRedirectionResetStickyTaskListScope
	// DCRedirectionResetWorkflowExecutionScope tracks RPC calls for dc redirection
	DCRedirectionResetWorkflowExecutionScope
	// DCRedirectionRespondActivityTaskCanceledScope tracks RPC calls for dc redirection
	DCRedirectionRespondActivityTaskCanceledScope
	// DCRedirectionRespondActivityTaskCanceledByIDScope tracks RPC calls for dc redirection
	DCRedirectionRespondActivityTaskCanceledByIDScope
	// DCRedirectionRespondActivityTaskCompletedScope tracks RPC calls for dc redirection
	DCRedirectionRespondActivityTaskCompletedScope
	// DCRedirectionRespondActivityTaskCompletedByIDScope tracks RPC calls for dc redirection
	DCRedirectionRespondActivityTaskCompletedByIDScope
	// DCRedirectionRespondActivityTaskFailedScope tracks RPC calls for dc redirection
	DCRedirectionRespondActivityTaskFailedScope
	// DCRedirectionRespondActivityTaskFailedByIDScope tracks RPC calls for dc redirection
	DCRedirectionRespondActivityTaskFailedByIDScope
	// DCRedirectionRespondDecisionTaskCompletedScope tracks RPC calls for dc redirection
	DCRedirectionRespondDecisionTaskCompletedScope
	// DCRedirectionRespondDecisionTaskFailedScope tracks RPC calls for dc redirection
	DCRedirectionRespondDecisionTaskFailedScope
	// DCRedirectionRespondQueryTaskCompletedScope tracks RPC calls for dc redirection
	DCRedirectionRespondQueryTaskCompletedScope
	// DCRedirectionSignalWithStartWorkflowExecutionScope tracks RPC calls for dc redirection
	DCRedirectionSignalWithStartWorkflowExecutionScope
	// DCRedirectionSignalWithStartWorkflowExecutionAsyncScope tracks RPC calls for dc redirection
	DCRedirectionSignalWithStartWorkflowExecutionAsyncScope
	// DCRedirectionSignalWorkflowExecutionScope tracks RPC calls for dc redirection
	DCRedirectionSignalWorkflowExecutionScope
	// DCRedirectionStartWorkflowExecutionScope tracks RPC calls for dc redirection
	DCRedirectionStartWorkflowExecutionScope
	// DCRedirectionStartWorkflowExecutionAsyncScope tracks RPC calls for dc redirection
	DCRedirectionStartWorkflowExecutionAsyncScope
	// DCRedirectionTerminateWorkflowExecutionScope tracks RPC calls for dc redirection
	DCRedirectionTerminateWorkflowExecutionScope
	// DCRedirectionUpdateDomainScope tracks RPC calls for dc redirection
	DCRedirectionUpdateDomainScope
	// DCRedirectionListTaskListPartitionsScope tracks RPC calls for dc redirection
	DCRedirectionListTaskListPartitionsScope
	// DCRedirectionGetTaskListsByDomainScope tracks RPC calls for dc redirection
	DCRedirectionGetTaskListsByDomainScope
	// DCRedirectionRefreshWorkflowTasksScope tracks RPC calls for dc redirection
	DCRedirectionRefreshWorkflowTasksScope
	// DCRedirectionRestartWorkflowExecutionScope tracks RPC calls for dc redirection
	DCRedirectionRestartWorkflowExecutionScope
	// DCRedirectionCreateScheduleScope tracks RPC calls for dc redirection
	DCRedirectionCreateScheduleScope
	// DCRedirectionDescribeScheduleScope tracks RPC calls for dc redirection
	DCRedirectionDescribeScheduleScope
	// DCRedirectionUpdateScheduleScope tracks RPC calls for dc redirection
	DCRedirectionUpdateScheduleScope
	// DCRedirectionDeleteScheduleScope tracks RPC calls for dc redirection
	DCRedirectionDeleteScheduleScope
	// DCRedirectionPauseScheduleScope tracks RPC calls for dc redirection
	DCRedirectionPauseScheduleScope
	// DCRedirectionUnpauseScheduleScope tracks RPC calls for dc redirection
	DCRedirectionUnpauseScheduleScope
	// DCRedirectionBackfillScheduleScope tracks RPC calls for dc redirection
	DCRedirectionBackfillScheduleScope
	// DCRedirectionListSchedulesScope tracks RPC calls for dc redirection
	DCRedirectionListSchedulesScope
	// DCRedirectionForwardingPolicyScope tracks cluster redirection decisions
	DCRedirectionForwardingPolicyScope

	// MessagingPublishScope tracks Publish calls made by service to messaging layer
	MessagingClientPublishScope
	// MessagingPublishBatchScope tracks Publish calls made by service to messaging layer
	MessagingClientPublishBatchScope
	// MessagingClientConsumerScope tracks the consumer activities
	MessagingClientConsumerScope

	// DomainCacheScope tracks domain cache callbacks
	DomainCacheScope
	// HistoryRereplicationByTransferTaskScope tracks history replication calls made by transfer task
	HistoryRereplicationByTransferTaskScope
	// HistoryRereplicationByTimerTaskScope tracks history replication calls made by timer task
	HistoryRereplicationByTimerTaskScope
	// HistoryRereplicationByHistoryReplicationScope tracks history replication calls made by history replication
	HistoryRereplicationByHistoryReplicationScope
	// HistoryRereplicationByHistoryMetadataReplicationScope tracks history replication calls made by history replication
	HistoryRereplicationByHistoryMetadataReplicationScope
	// HistoryRereplicationByActivityReplicationScope tracks history replication calls made by activity replication
	HistoryRereplicationByActivityReplicationScope
	// HistoryRereplicationByWorkflowPreparingEndedReplicationScope tracks history replication calls made by workflow preparing ended replication
	HistoryRereplicationByWorkflowPreparingEndedReplicationScope

	// PersistenceAppendHistoryNodesScope tracks AppendHistoryNodes calls made by service to persistence layer
	PersistenceAppendHistoryNodesScope
	// PersistenceReadHistoryBranchScope tracks ReadHistoryBranch calls made by service to persistence layer
	PersistenceReadHistoryBranchScope
	// PersistenceReadHistoryBranchByBatchScope tracks ReadHistoryBranch calls made by service to persistence layer
	PersistenceReadHistoryBranchByBatchScope
	// PersistenceReadRawHistoryBranchScope tracks ReadHistoryBranch calls made by service to persistence layer
	PersistenceReadRawHistoryBranchScope
	// PersistenceForkHistoryBranchScope tracks ForkHistoryBranch calls made by service to persistence layer
	PersistenceForkHistoryBranchScope
	// PersistenceDeleteHistoryBranchScope tracks DeleteHistoryBranch calls made by service to persistence layer
	PersistenceDeleteHistoryBranchScope
	// PersistenceCompleteForkBranchScope tracks CompleteForkBranch calls made by service to persistence layer
	PersistenceCompleteForkBranchScope
	// PersistenceGetHistoryTreeScope tracks GetHistoryTree calls made by service to persistence layer
	PersistenceGetHistoryTreeScope
	// PersistenceGetAllHistoryTreeBranchesScope tracks GetHistoryTree calls made by service to persistence layer
	PersistenceGetAllHistoryTreeBranchesScope

	// ClusterMetadataArchivalConfigScope tracks ArchivalConfig calls to ClusterMetadata
	ClusterMetadataArchivalConfigScope

	// ElasticsearchRecordWorkflowExecutionStartedScope tracks RecordWorkflowExecutionStarted calls made by service to persistence layer
	ElasticsearchRecordWorkflowExecutionStartedScope
	// ElasticsearchRecordWorkflowExecutionClosedScope tracks RecordWorkflowExecutionClosed calls made by service to persistence layer
	ElasticsearchRecordWorkflowExecutionClosedScope
	// ElasticsearchRecordWorkflowExecutionUninitializedScope tracks RecordWorkflowExecutionUninitialized calls made by service to persistence layer
	ElasticsearchRecordWorkflowExecutionUninitializedScope
	// ElasticsearchUpsertWorkflowExecutionScope tracks UpsertWorkflowExecution calls made by service to persistence layer
	ElasticsearchUpsertWorkflowExecutionScope
	// ElasticsearchListOpenWorkflowExecutionsScope tracks ListOpenWorkflowExecutions calls made by service to persistence layer
	ElasticsearchListOpenWorkflowExecutionsScope
	// ElasticsearchListClosedWorkflowExecutionsScope tracks ListClosedWorkflowExecutions calls made by service to persistence layer
	ElasticsearchListClosedWorkflowExecutionsScope
	// ElasticsearchListOpenWorkflowExecutionsByTypeScope tracks ListOpenWorkflowExecutionsByType calls made by service to persistence layer
	ElasticsearchListOpenWorkflowExecutionsByTypeScope
	// ElasticsearchListClosedWorkflowExecutionsByTypeScope tracks ListClosedWorkflowExecutionsByType calls made by service to persistence layer
	ElasticsearchListClosedWorkflowExecutionsByTypeScope
	// ElasticsearchListOpenWorkflowExecutionsByWorkflowIDScope tracks ListOpenWorkflowExecutionsByWorkflowID calls made by service to persistence layer
	ElasticsearchListOpenWorkflowExecutionsByWorkflowIDScope
	// ElasticsearchListClosedWorkflowExecutionsByWorkflowIDScope tracks ListClosedWorkflowExecutionsByWorkflowID calls made by service to persistence layer
	ElasticsearchListClosedWorkflowExecutionsByWorkflowIDScope
	// ElasticsearchListClosedWorkflowExecutionsByStatusScope tracks ListClosedWorkflowExecutionsByStatus calls made by service to persistence layer
	ElasticsearchListClosedWorkflowExecutionsByStatusScope
	// ElasticsearchGetClosedWorkflowExecutionScope tracks GetClosedWorkflowExecution calls made by service to persistence layer
	ElasticsearchGetClosedWorkflowExecutionScope
	// ElasticsearchListWorkflowExecutionsScope tracks ListWorkflowExecutions calls made by service to persistence layer
	ElasticsearchListWorkflowExecutionsScope
	// ElasticsearchScanWorkflowExecutionsScope tracks ScanWorkflowExecutions calls made by service to persistence layer
	ElasticsearchScanWorkflowExecutionsScope
	// ElasticsearchCountWorkflowExecutionsScope tracks CountWorkflowExecutions calls made by service to persistence layer
	ElasticsearchCountWorkflowExecutionsScope
	// ElasticsearchDeleteWorkflowExecutionsScope tracks DeleteWorkflowExecution calls made by service to persistence layer
	ElasticsearchDeleteWorkflowExecutionsScope
	// ElasticsearchDeleteUninitializedWorkflowExecutionsScope tracks DeleteUninitializedWorkflowExecution calls made by service to persistence layer
	ElasticsearchDeleteUninitializedWorkflowExecutionsScope

	// PinotRecordWorkflowExecutionStartedScope tracks RecordWorkflowExecutionStarted calls made by service to persistence layer
	PinotRecordWorkflowExecutionStartedScope
	// PinotRecordWorkflowExecutionClosedScope tracks RecordWorkflowExecutionClosed calls made by service to persistence layer
	PinotRecordWorkflowExecutionClosedScope
	// PinotRecordWorkflowExecutionUninitializedScope tracks RecordWorkflowExecutionUninitialized calls made by service to persistence layer
	PinotRecordWorkflowExecutionUninitializedScope
	// PinotUpsertWorkflowExecutionScope tracks UpsertWorkflowExecution calls made by service to persistence layer
	PinotUpsertWorkflowExecutionScope
	// PinotListOpenWorkflowExecutionsScope tracks ListOpenWorkflowExecutions calls made by service to persistence layer
	PinotListOpenWorkflowExecutionsScope
	// PinotListClosedWorkflowExecutionsScope tracks ListClosedWorkflowExecutions calls made by service to persistence layer
	PinotListClosedWorkflowExecutionsScope
	// PinotListOpenWorkflowExecutionsByTypeScope tracks ListOpenWorkflowExecutionsByType calls made by service to persistence layer
	PinotListOpenWorkflowExecutionsByTypeScope
	// PinotListClosedWorkflowExecutionsByTypeScope tracks ListClosedWorkflowExecutionsByType calls made by service to persistence layer
	PinotListClosedWorkflowExecutionsByTypeScope
	// PinotListOpenWorkflowExecutionsByWorkflowIDScope tracks ListOpenWorkflowExecutionsByWorkflowID calls made by service to persistence layer
	PinotListOpenWorkflowExecutionsByWorkflowIDScope
	// PinotListClosedWorkflowExecutionsByWorkflowIDScope tracks ListClosedWorkflowExecutionsByWorkflowID calls made by service to persistence layer
	PinotListClosedWorkflowExecutionsByWorkflowIDScope
	// PinotListClosedWorkflowExecutionsByStatusScope tracks ListClosedWorkflowExecutionsByStatus calls made by service to persistence layer
	PinotListClosedWorkflowExecutionsByStatusScope
	// PinotGetClosedWorkflowExecutionScope tracks GetClosedWorkflowExecution calls made by service to persistence layer
	PinotGetClosedWorkflowExecutionScope
	// PinotListWorkflowExecutionsScope tracks ListWorkflowExecutions calls made by service to persistence layer
	PinotListWorkflowExecutionsScope
	// PinotScanWorkflowExecutionsScope tracks ScanWorkflowExecutions calls made by service to persistence layer
	PinotScanWorkflowExecutionsScope
	// PinotCountWorkflowExecutionsScope tracks CountWorkflowExecutions calls made by service to persistence layer
	PinotCountWorkflowExecutionsScope
	// PinotDeleteWorkflowExecutionsScope tracks DeleteWorkflowExecution calls made by service to persistence layer
	PinotDeleteWorkflowExecutionsScope
	// PinotDeleteUninitializedWorkflowExecutionsScope tracks DeleteUninitializedWorkflowExecution calls made by service to persistence layer
	PinotDeleteUninitializedWorkflowExecutionsScope

	// SequentialTaskProcessingScope is used by sequential task processing logic
	SequentialTaskProcessingScope
	// ParallelTaskProcessingScope is used by parallel task processing logic
	ParallelTaskProcessingScope
	// TaskSchedulerScope is used by task scheduler logic
	TaskSchedulerScope
	// TaskSchedulerRateLimiterScope is used by task scheduler rate limiter logic
	TaskSchedulerRateLimiterScope

	// HistoryEngineScope is used by history engine for areas that aren't covered by other, more specific scopes
	HistoryEngineScope
	// HistoryArchiverScope is used by history archivers
	HistoryArchiverScope
	// VisibilityArchiverScope is used by visibility archivers
	VisibilityArchiverScope

	// The following metrics are only used by internal archiver implemention.
	// TODO: move them to internal repo once cadence plugin model is in place.

	// BlobstoreClientUploadScope tracks Upload calls to blobstore
	BlobstoreClientUploadScope
	// BlobstoreClientDownloadScope tracks Download calls to blobstore
	BlobstoreClientDownloadScope
	// BlobstoreClientGetMetadataScope tracks GetMetadata calls to blobstore
	BlobstoreClientGetMetadataScope
	// BlobstoreClientExistsScope tracks Exists calls to blobstore
	BlobstoreClientExistsScope
	// BlobstoreClientDeleteScope tracks Delete calls to blobstore
	BlobstoreClientDeleteScope
	// BlobstoreClientDirectoryExistsScope tracks DirectoryExists calls to blobstore
	BlobstoreClientDirectoryExistsScope

	// DomainFailoverScope is used in domain failover processor
	DomainFailoverScope
	// DomainReplicationQueueScope is used in domainreplication queue
	DomainReplicationQueueScope
	// ClusterMetadataScope is used for the cluster metadata
	ClusterMetadataScope
	// GetAvailableIsolationGroupsScope is the metric for the default partitioner's getIsolationGroups operation
	GetAvailableIsolationGroupsScope
	// TaskValidatorScope is the metric for the taskvalidator's workflow check operation.
	TaskValidatorScope

	// GlobalRatelimiter is the metrics scope for limiting-side common/quotas/global behavior
	GlobalRatelimiter
	// GlobalRatelimiterAggregator is the metrics scope for aggregator-side common/quotas/global behavior
	GlobalRatelimiterAggregator

	// P2PRPCPeerChooserScope is the metrics scope for P2P RPC peer chooser
	P2PRPCPeerChooserScope

	// PartitionConfigProviderScope is the metrics scope for Partition Config Provider
	PartitionConfigProviderScope

	// LoadBalancerScope is the metrics scope for Round Robin load balancer
	LoadBalancerScope

	// ActiveClusterManager is the scope used by active cluster manager
	ActiveClusterManager

	// ActiveClusterManagerWorkflowCacheScope is the scope used by active cluster manager's workflow cache
	ActiveClusterManagerWorkflowCacheScope

	// PersistenceCreateHistoryDLQTaskScope tracks CreateHistoryDLQTask calls to the persistence layer
	PersistenceCreateHistoryDLQTaskScope
	// PersistenceCreateHistoryDLQAckLevelIfNotExistsScope tracks CreateHistoryDLQAckLevelIfNotExists calls to the persistence layer
	PersistenceCreateHistoryDLQAckLevelIfNotExistsScope
	// PersistenceGetHistoryDLQAckLevelsScope tracks GetAckLevels calls to the persistence layer
	PersistenceGetHistoryDLQAckLevelsScope
	// PersistenceGetHistoryDLQTasksScope tracks GetTasks calls to the persistence layer
	PersistenceGetHistoryDLQTasksScope
	// PersistenceUpdateHistoryDLQAckLevelScope tracks UpdateAckLevel calls to the persistence layer
	PersistenceUpdateHistoryDLQAckLevelScope
	// PersistenceDeleteHistoryDLQTasksScope tracks DeleteTasks calls to the persistence layer
	PersistenceDeleteHistoryDLQTasksScope
	// PersistenceEnqueueAsyncWorkflowMessageScope tracks EnqueueAsyncWorkflowMessage calls to the persistence layer
	PersistenceEnqueueAsyncWorkflowMessageScope
	// PersistenceClaimAsyncWorkflowQueueScope tracks ClaimAsyncWorkflowQueue calls to the persistence layer
	PersistenceClaimAsyncWorkflowQueueScope
	// PersistenceReadAsyncWorkflowMessagesScope tracks ReadAsyncWorkflowMessages calls to the persistence layer
	PersistenceReadAsyncWorkflowMessagesScope
	// PersistenceGetAsyncWorkflowAckLevelsScope tracks GetAsyncWorkflowAckLevels calls to the persistence layer
	PersistenceGetAsyncWorkflowAckLevelsScope
	// PersistenceUpdateAsyncWorkflowAckLevelScope tracks UpdateAsyncWorkflowAckLevel calls to the persistence layer
	PersistenceUpdateAsyncWorkflowAckLevelScope
	// PersistenceRangeDeleteAsyncWorkflowMessagesScope tracks RangeDeleteAsyncWorkflowMessages calls to the persistence layer
	PersistenceRangeDeleteAsyncWorkflowMessagesScope
	// PersistenceEnqueueAsyncWorkflowMessageToDLQScope tracks EnqueueAsyncWorkflowMessageToDLQ calls to the persistence layer
	PersistenceEnqueueAsyncWorkflowMessageToDLQScope
	// PersistenceReadAsyncWorkflowMessagesFromDLQScope tracks ReadAsyncWorkflowMessagesFromDLQ calls to the persistence layer
	PersistenceReadAsyncWorkflowMessagesFromDLQScope
	// PersistenceRangeDeleteAsyncWorkflowMessagesFromDLQScope tracks RangeDeleteAsyncWorkflowMessagesFromDLQ calls to the persistence layer
	PersistenceRangeDeleteAsyncWorkflowMessagesFromDLQScope

	NumCommonScopes
)

// -- Operation scopes for Admin service --
const (
	// AdminDescribeHistoryHostScope is the metric scope for admin.AdminDescribeHistoryHostScope
	AdminDescribeHistoryHostScope = iota + NumCommonScopes
	// AdminDescribeClusterScope is the metric scope for admin.AdminDescribeClusterScope
	AdminDescribeClusterScope
	// AdminAddSearchAttributeScope is the metric scope for admin.AdminAddSearchAttributeScope
	AdminAddSearchAttributeScope
	// AdminDescribeWorkflowExecutionScope is the metric scope for admin.AdminDescribeWorkflowExecutionScope
	AdminDescribeWorkflowExecutionScope
	// AdminGetWorkflowExecutionRawHistoryScope is the metric scope for admin.GetWorkflowExecutionRawHistoryScope
	AdminGetWorkflowExecutionRawHistoryScope
	// AdminGetWorkflowExecutionRawHistoryV2Scope is the metric scope for admin.GetWorkflowExecutionRawHistoryScope
	AdminGetWorkflowExecutionRawHistoryV2Scope
	// AdminGetReplicationMessagesScope is the metric scope for admin.GetReplicationMessages
	AdminGetReplicationMessagesScope
	// AdminGetDomainReplicationMessagesScope is the metric scope for admin.GetDomainReplicationMessages
	AdminGetDomainReplicationMessagesScope
	// AdminGetDLQReplicationMessagesScope is the metric scope for admin.GetDLQReplicationMessages
	AdminGetDLQReplicationMessagesScope
	// AdminReapplyEventsScope is the metric scope for admin.ReapplyEvents
	AdminReapplyEventsScope
	// AdminRefreshWorkflowTasksScope is the metric scope for admin.RefreshWorkflowTasks
	AdminRefreshWorkflowTasksScope
	// AdminResendReplicationTasksScope is the metric scope for admin.ResendReplicationTasks
	AdminResendReplicationTasksScope
	// AdminRemoveTaskScope is the metric scope for admin.AdminRemoveTaskScope
	AdminRemoveTaskScope
	// AdminCloseShardScope is the metric scope for admin.AdminCloseShardScope
	AdminCloseShardScope
	// AdminResetQueueScope is the metric scope for admin.AdminResetQueueScope
	AdminResetQueueScope
	// AdminDescribeQueueScope is the metrics scope for admin.AdminDescribeQueueScope
	AdminDescribeQueueScope
	// AdminCountDLQMessagesScope is the metric scope for admin.AdminCountDLQMessagesScope
	AdminCountDLQMessagesScope
	// AdminReadDLQMessagesScope is the metric scope for admin.AdminReadDLQMessagesScope
	AdminReadDLQMessagesScope
	// AdminPurgeDLQMessagesScope is the metric scope for admin.AdminPurgeDLQMessagesScope
	AdminPurgeDLQMessagesScope
	// AdminMergeDLQMessagesScope is the metric scope for admin.AdminMergeDLQMessagesScope
	AdminMergeDLQMessagesScope
	// AdminDescribeShardDistributionScope is the metric scope for admin.DescribeShardDistribution
	AdminDescribeShardDistributionScope
	// AdminGetCrossClusterTasksScope is the metric scope for admin.GetCrossClusterTasks
	AdminGetCrossClusterTasksScope
	// AdminRespondCrossClusterTasksCompletedScope is the metric scope for admin.AdminRespondCrossClusterTasksCompleted
	AdminRespondCrossClusterTasksCompletedScope
	// AdminGetDynamicConfigScope is the metric scope for admin.GetDynamicConfig
	AdminGetDynamicConfigScope
	// AdminUpdateDynamicConfigScope is the metric scope for admin.UpdateDynamicConfig
	AdminUpdateDynamicConfigScope
	// AdminRestoreDynamicConfigScope is the metric scope for admin.RestoreDynamicConfig
	AdminRestoreDynamicConfigScope
	// AdminListDynamicConfigScope is the metric scope for admin.ListDynamicConfig
	AdminListDynamicConfigScope
	// AdminGetOperationalDynamicConfigScope is the metric scope for admin.GetOperationalDynamicConfig
	AdminGetOperationalDynamicConfigScope
	// AdminUpdateOperationalDynamicConfigScope is the metric scope for admin.UpdateOperationalDynamicConfig
	AdminUpdateOperationalDynamicConfigScope
	// AdminRestoreOperationalDynamicConfigScope is the metric scope for admin.RestoreOperationalDynamicConfig
	AdminRestoreOperationalDynamicConfigScope
	// AdminListOperationalDynamicConfigScope is the metric scope for admin.ListOperationalDynamicConfig
	AdminListOperationalDynamicConfigScope
	// AdminDeleteWorkflowScope is the metric scope for admin.DeleteWorkflow
	AdminDeleteWorkflowScope
	// GetGlobalIsolationGroups is the scope for getting global isolation groups
	GetGlobalIsolationGroups
	// UpdateGlobalIsolationGroups is the scope for getting global isolation groups
	UpdateGlobalIsolationGroups
	// GetDomainIsolationGroups is the scope for getting domain isolation groups
	GetDomainIsolationGroups
	// UpdateDomainIsolationGroups is the scope for getting domain isolation groups
	UpdateDomainIsolationGroups
	// GetDomainAsyncWorkflowConfiguraton is the scope for getting domain async workflow configuration
	GetDomainAsyncWorkflowConfiguraton
	// UpdateDomainAsyncWorkflowConfiguraton is the scope for updating domain async workflow configuration
	UpdateDomainAsyncWorkflowConfiguraton
	// UpdateTaskListPartitionConfig is the scope for update task list partition config
	UpdateTaskListPartitionConfig

	NumAdminScopes
)

// -- Operation scopes for Frontend service --
const (
	// FrontendRestartWorkflowExecutionScope is the metric for frontend.RestartWorkflowExecution
	FrontendRestartWorkflowExecutionScope = iota + NumAdminScopes
	// FrontendStartWorkflowExecutionScope is the metric scope for frontend.StartWorkflowExecution
	FrontendStartWorkflowExecutionScope
	// FrontendStartWorkflowExecutionAsyncScope is the metric scope for frontend.StartWorkflowExecutionAsync
	FrontendStartWorkflowExecutionAsyncScope
	// PollForDecisionTaskScope is the metric scope for frontend.PollForDecisionTask
	FrontendPollForDecisionTaskScope
	// FrontendPollForActivityTaskScope is the metric scope for frontend.PollForActivityTask
	FrontendPollForActivityTaskScope
	// FrontendRecordActivityTaskHeartbeatScope is the metric scope for frontend.RecordActivityTaskHeartbeat
	FrontendRecordActivityTaskHeartbeatScope
	// FrontendRecordActivityTaskHeartbeatByIDScope is the metric scope for frontend.RespondDecisionTaskCompleted
	FrontendRecordActivityTaskHeartbeatByIDScope
	// FrontendRespondDecisionTaskCompletedScope is the metric scope for frontend.RespondDecisionTaskCompleted
	FrontendRespondDecisionTaskCompletedScope
	// FrontendRespondDecisionTaskFailedScope is the metric scope for frontend.RespondDecisionTaskFailed
	FrontendRespondDecisionTaskFailedScope
	// FrontendRespondQueryTaskCompletedScope is the metric scope for frontend.RespondQueryTaskCompleted
	FrontendRespondQueryTaskCompletedScope
	// FrontendRespondActivityTaskCompletedScope is the metric scope for frontend.RespondActivityTaskCompleted
	FrontendRespondActivityTaskCompletedScope
	// FrontendRespondActivityTaskFailedScope is the metric scope for frontend.RespondActivityTaskFailed
	FrontendRespondActivityTaskFailedScope
	// FrontendRespondActivityTaskCanceledScope is the metric scope for frontend.RespondActivityTaskCanceled
	FrontendRespondActivityTaskCanceledScope
	// FrontendRespondActivityTaskCompletedScope is the metric scope for frontend.RespondActivityTaskCompletedByID
	FrontendRespondActivityTaskCompletedByIDScope
	// FrontendRespondActivityTaskFailedScope is the metric scope for frontend.RespondActivityTaskFailedByID
	FrontendRespondActivityTaskFailedByIDScope
	// FrontendRespondActivityTaskCanceledScope is the metric scope for frontend.RespondActivityTaskCanceledByID
	FrontendRespondActivityTaskCanceledByIDScope
	// FrontendGetWorkflowExecutionHistoryScope is the metric scope for frontend.GetWorkflowExecutionHistory
	FrontendGetWorkflowExecutionHistoryScope
	// FrontendGetWorkflowExecutionRawHistoryScope is the metric scope for frontend.GetWorkflowExecutionRawHistory
	FrontendGetWorkflowExecutionRawHistoryScope
	// FrontendPollForWorklfowExecutionRawHistoryScope is the metric scope for frontend.GetWorkflowExecutionRawHistory
	FrontendPollForWorklfowExecutionRawHistoryScope
	// FrontendSignalWorkflowExecutionScope is the metric scope for frontend.SignalWorkflowExecution
	FrontendSignalWorkflowExecutionScope
	// FrontendSignalWithStartWorkflowExecutionScope is the metric scope for frontend.SignalWithStartWorkflowExecution
	FrontendSignalWithStartWorkflowExecutionScope
	// FrontendSignalWithStartWorkflowExecutionAsyncScope is the metric scope for frontend.SignalWithStartWorkflowExecutionAsync
	FrontendSignalWithStartWorkflowExecutionAsyncScope
	// FrontendTerminateWorkflowExecutionScope is the metric scope for frontend.TerminateWorkflowExecution
	FrontendTerminateWorkflowExecutionScope
	// FrontendRequestCancelWorkflowExecutionScope is the metric scope for frontend.RequestCancelWorkflowExecution
	FrontendRequestCancelWorkflowExecutionScope
	// FrontendListArchivedWorkflowExecutionsScope is the metric scope for frontend.ListArchivedWorkflowExecutions
	FrontendListArchivedWorkflowExecutionsScope
	// FrontendListOpenWorkflowExecutionsScope is the metric scope for frontend.ListOpenWorkflowExecutions
	FrontendListOpenWorkflowExecutionsScope
	// FrontendListClosedWorkflowExecutionsScope is the metric scope for frontend.ListClosedWorkflowExecutions
	FrontendListClosedWorkflowExecutionsScope
	// FrontendListWorkflowExecutionsScope is the metric scope for frontend.ListWorkflowExecutions
	FrontendListWorkflowExecutionsScope
	// FrontendScanWorkflowExecutionsScope is the metric scope for frontend.ListWorkflowExecutions
	FrontendScanWorkflowExecutionsScope
	// FrontendCountWorkflowExecutionsScope is the metric scope for frontend.CountWorkflowExecutions
	FrontendCountWorkflowExecutionsScope
	// FrontendRegisterDomainScope is the metric scope for frontend.RegisterDomain
	FrontendRegisterDomainScope
	// FrontendDescribeDomainScope is the metric scope for frontend.DescribeDomain
	FrontendDescribeDomainScope
	// FrontendUpdateDomainScope is the metric scope for frontend.DescribeDomain
	FrontendUpdateDomainScope
	// FrontendDeleteDomainScope is the metric scope for frontend.DeleteDomain
	FrontendDeleteDomainScope
	// FrontendDeprecateDomainScope is the metric scope for frontend.DeprecateDomain
	FrontendDeprecateDomainScope
	// FrontendFailoverDomainScope is the metric scope for frontend.FailoverDomain
	FrontendFailoverDomainScope
	// FrontendListFailoverHistoryScope is the metric scope for frontend.ListFailoverHistory
	FrontendListFailoverHistoryScope
	// FrontendQueryWorkflowScope is the metric scope for frontend.QueryWorkflow
	FrontendQueryWorkflowScope
	// FrontendDescribeWorkflowExecutionScope is the metric scope for frontend.DescribeWorkflowExecution
	FrontendDescribeWorkflowExecutionScope
	// FrontendDiagnoseWorkflowExecutionScope is the metric scope for frontend.DescribeWorkflowExecution
	FrontendDiagnoseWorkflowExecutionScope
	// FrontendDescribeWorkflowExecutionStatusScope is a custom metric for more
	// rich details about workflow description calls, including workflow open/closed status
	FrontendDescribeWorkflowExecutionStatusScope
	// FrontendDescribeTaskListScope is the metric scope for frontend.DescribeTaskList
	FrontendDescribeTaskListScope
	// FrontendResetStickyTaskListScope is the metric scope for frontend.ResetStickyTaskList
	FrontendListTaskListPartitionsScope
	// FrontendGetTaskListsByDomainScope is the metric scope for frontend.ResetStickyTaskList
	FrontendGetTaskListsByDomainScope
	// FrontendRefreshWorkflowTasksScope is the metric scope for frontend.RefreshWorkflowTasks
	FrontendRefreshWorkflowTasksScope
	// FrontendResetStickyTaskListScope is the metric scope for frontend.ResetStickyTaskList
	FrontendResetStickyTaskListScope
	// FrontendListDomainsScope is the metric scope for frontend.ListDomain
	FrontendListDomainsScope
	// FrontendResetWorkflowExecutionScope is the metric scope for frontend.ResetWorkflowExecution
	FrontendResetWorkflowExecutionScope
	// FrontendGetSearchAttributesScope is the metric scope for frontend.GetSearchAttributes
	FrontendGetSearchAttributesScope
	// FrontendGetClusterInfoScope is the metric scope for frontend.GetClusterInfo
	FrontendGetClusterInfoScope
	// FrontendCreateScheduleScope is the metric scope for frontend.CreateSchedule
	FrontendCreateScheduleScope
	// FrontendDescribeScheduleScope is the metric scope for frontend.DescribeSchedule
	FrontendDescribeScheduleScope
	// FrontendUpdateScheduleScope is the metric scope for frontend.UpdateSchedule
	FrontendUpdateScheduleScope
	// FrontendDeleteScheduleScope is the metric scope for frontend.DeleteSchedule
	FrontendDeleteScheduleScope
	// FrontendPauseScheduleScope is the metric scope for frontend.PauseSchedule
	FrontendPauseScheduleScope
	// FrontendUnpauseScheduleScope is the metric scope for frontend.UnpauseSchedule
	FrontendUnpauseScheduleScope
	// FrontendBackfillScheduleScope is the metric scope for frontend.BackfillSchedule
	FrontendBackfillScheduleScope
	// FrontendListSchedulesScope is the metric scope for frontend.ListSchedules
	FrontendListSchedulesScope
	// FrontendCreateSemaphoreScope is the metric scope for frontend.CreateSemaphore
	FrontendCreateSemaphoreScope
	// FrontendStartBatchOperationScope is the metric scope for frontend.StartBatchOperation
	FrontendStartBatchOperationScope
	// FrontendDescribeBatchOperationScope is the metric scope for frontend.DescribeBatchOperation
	FrontendDescribeBatchOperationScope
	// FrontendListBatchOperationsScope is the metric scope for frontend.ListBatchOperations
	FrontendListBatchOperationsScope
	// FrontendStopBatchOperationScope is the metric scope for frontend.StopBatchOperation
	FrontendStopBatchOperationScope
	// FrontendUpdateBatchOperationScope is the metric scope for frontend.UpdateBatchOperation
	FrontendUpdateBatchOperationScope
	// FrontendExportWorkflowExecutionScope is the metric scope for frontend.ExportWorkflowExecution
	FrontendExportWorkflowExecutionScope
	// FrontendImportWorkflowExecutionScope is the metric scope for frontend.ImportWorkflowExecution
	FrontendImportWorkflowExecutionScope
	// FrontendCompleteImportWorkflowExecutionScope is the metric scope for frontend.CompleteImportWorkflowExecution
	FrontendCompleteImportWorkflowExecutionScope

	NumFrontendScopes
)

// -- Operation scopes for History service --
const (
	// HistoryStartWorkflowExecutionScope tracks StartWorkflowExecution API calls received by service
	HistoryStartWorkflowExecutionScope = iota + NumFrontendScopes
	// HistoryRecordActivityTaskHeartbeatScope tracks RecordActivityTaskHeartbeat API calls received by service
	HistoryRecordActivityTaskHeartbeatScope
	// HistoryRespondDecisionTaskCompletedScope tracks RespondDecisionTaskCompleted API calls received by service
	HistoryRespondDecisionTaskCompletedScope
	// HistoryRespondDecisionTaskFailedScope tracks RespondDecisionTaskFailed API calls received by service
	HistoryRespondDecisionTaskFailedScope
	// HistoryRespondActivityTaskCompletedScope tracks RespondActivityTaskCompleted API calls received by service
	HistoryRespondActivityTaskCompletedScope
	// HistoryRespondActivityTaskFailedScope tracks RespondActivityTaskFailed API calls received by service
	HistoryRespondActivityTaskFailedScope
	// HistoryRespondActivityTaskCanceledScope tracks RespondActivityTaskCanceled API calls received by service
	HistoryRespondActivityTaskCanceledScope
	// HistoryResetQueueScope tracks ResetQueue API calls received by service
	HistoryResetQueueScope
	// HistoryDescribeQueueScope tracks DescribeQueue API calls received by service
	HistoryDescribeQueueScope
	// HistoryDescribeMutabelStateScope tracks DescribeMutableState API calls received by service
	HistoryDescribeMutabelStateScope
	// HistoryGetMutableStateScope tracks GetMutableState API calls received by service
	HistoryGetMutableStateScope
	// HistoryPollMutableStateScope tracks PollMutableState API calls received by service
	HistoryPollMutableStateScope
	// HistoryResetStickyTaskListScope tracks ResetStickyTaskList API calls received by service
	HistoryResetStickyTaskListScope
	// HistoryDescribeWorkflowExecutionScope tracks DescribeWorkflowExecution API calls received by service
	HistoryDescribeWorkflowExecutionScope
	// HistoryRecordDecisionTaskStartedScope tracks RecordDecisionTaskStarted API calls received by service
	HistoryRecordDecisionTaskStartedScope
	// HistoryRecordActivityTaskStartedScope tracks RecordActivityTaskStarted API calls received by service
	HistoryRecordActivityTaskStartedScope
	// HistorySignalWorkflowExecutionScope tracks SignalWorkflowExecution API calls received by service
	HistorySignalWorkflowExecutionScope
	// HistorySignalWithStartWorkflowExecutionScope tracks SignalWithStartWorkflowExecution API calls received by service
	HistorySignalWithStartWorkflowExecutionScope
	// HistoryRemoveSignalMutableStateScope tracks RemoveSignalMutableState API calls received by service
	HistoryRemoveSignalMutableStateScope
	// HistoryTerminateWorkflowExecutionScope tracks TerminateWorkflowExecution API calls received by service
	HistoryTerminateWorkflowExecutionScope
	// HistoryImportWorkflowExecutionScope tracks ImportWorkflowExecution API calls received by service
	HistoryImportWorkflowExecutionScope
	// HistoryScheduleDecisionTaskScope tracks ScheduleDecisionTask API calls received by service
	HistoryScheduleDecisionTaskScope
	// HistoryRecordChildExecutionCompletedScope tracks CompleteChildExecution API calls received by service
	HistoryRecordChildExecutionCompletedScope
	// HistoryRecordSemaphoreAcquiredScope tracks RecordSemaphoreAcquired API calls received by service
	HistoryRecordSemaphoreAcquiredScope
	// HistoryRequestCancelWorkflowExecutionScope tracks RequestCancelWorkflowExecution API calls received by service
	HistoryRequestCancelWorkflowExecutionScope
	// HistoryReplicateEventsScope tracks ReplicateEvents API calls received by service
	HistoryReplicateEventsScope
	// HistoryReplicateRawEventsScope tracks ReplicateEvents API calls received by service
	HistoryReplicateRawEventsScope
	// HistoryReplicateEventsV2Scope tracks ReplicateEvents API calls received by service
	HistoryReplicateEventsV2Scope
	// HistorySyncShardStatusScope tracks HistorySyncShardStatus API calls received by service
	HistorySyncShardStatusScope
	// HistorySyncActivityScope tracks HistoryActivity API calls received by service
	HistorySyncActivityScope
	// HistoryReplicateWorkflowPreparingEndedScope tracks ReplicateWorkflowPreparingEnded API calls received by service
	HistoryReplicateWorkflowPreparingEndedScope
	// HistoryCompleteImportWorkflowExecutionScope tracks CompleteImportWorkflowExecution API calls received by service
	HistoryCompleteImportWorkflowExecutionScope
	// HistoryDescribeMutableStateScope tracks HistoryActivity API calls received by service
	HistoryDescribeMutableStateScope
	// GetReplicationMessages tracks GetReplicationMessages API calls received by service
	HistoryGetReplicationMessagesScope
	// HistoryGetDLQReplicationMessagesScope tracks GetReplicationMessages API calls received by service
	HistoryGetDLQReplicationMessagesScope
	// HistoryCountDLQMessagesScope tracks CountDLQMessages API calls received by service
	HistoryCountDLQMessagesScope
	// HistoryReadDLQMessagesScope tracks ReadDLQMessages API calls received by service
	HistoryReadDLQMessagesScope
	// HistoryPurgeDLQMessagesScope tracks PurgeDLQMessages API calls received by service
	HistoryPurgeDLQMessagesScope
	// HistoryMergeDLQMessagesScope tracks MergeDLQMessages API calls received by service
	HistoryMergeDLQMessagesScope
	// HistoryShardControllerScope is the scope used by shard controller
	HistoryShardControllerScope
	// HistoryReapplyEventsScope tracks ReapplyEvents API calls received by service
	HistoryReapplyEventsScope
	// HistoryRefreshWorkflowTasksScope tracks RefreshWorkflowTasks API calls received by service
	HistoryRefreshWorkflowTasksScope
	// HistoryNotifyFailoverMarkersScope is the scope used by notify failover marker API
	HistoryNotifyFailoverMarkersScope
	// HistoryGetCrossClusterTasksScope tracks GetCrossClusterTasks API calls received by service
	HistoryGetCrossClusterTasksScope
	// HistoryRespondCrossClusterTasksCompletedScope tracks RespondCrossClusterTasksCompleted API calls received by service
	HistoryRespondCrossClusterTasksCompletedScope
	// HistoryGetFailoverInfoScope tracks HistoryGetFailoverInfo API calls received by service
	HistoryGetFailoverInfoScope
	// HistoryRatelimitUpdateScope tracks RatelimitUpdate API calls received by the history service
	HistoryRatelimitUpdateScope
	// HistoryEnqueueAsyncWorkflowMessageScope tracks EnqueueAsyncWorkflowMessage API calls received by the history service
	HistoryEnqueueAsyncWorkflowMessageScope
	// TaskPriorityAssignerScope is the scope used by all metric emitted by task priority assigner
	TaskPriorityAssignerScope
	// TransferQueueProcessorScope is the scope used by all metric emitted by transfer queue processor
	TransferQueueProcessorScope
	// TransferQueueProcessorV2Scope is the scope used by all metric emitted by transfer queue processor
	TransferQueueProcessorV2Scope
	// TransferActiveQueueProcessorScope is the scope used by all metric emitted by transfer queue processor
	TransferActiveQueueProcessorScope
	// TransferStandbyQueueProcessorScope is the scope used by all metric emitted by transfer queue processor
	TransferStandbyQueueProcessorScope
	// TransferActiveTaskActivityScope is the scope used for activity task processing by transfer queue processor
	TransferActiveTaskActivityScope
	// TransferActiveTaskDecisionScope is the scope used for decision task processing by transfer queue processor
	TransferActiveTaskDecisionScope
	// TransferActiveTaskCloseExecutionScope is the scope used for close execution task processing by transfer queue processor
	TransferActiveTaskCloseExecutionScope
	// TransferActiveTaskCancelExecutionScope is the scope used for cancel execution task processing by transfer queue processor
	TransferActiveTaskCancelExecutionScope
	// TransferActiveTaskSignalExecutionScope is the scope used for signal execution task processing by transfer queue processor
	TransferActiveTaskSignalExecutionScope
	// TransferActiveTaskStartChildExecutionScope is the scope used for start child execution task processing by transfer queue processor
	TransferActiveTaskStartChildExecutionScope
	// TransferActiveTaskRecordWorkflowStartedScope is the scope used for record workflow started task processing by transfer queue processor
	TransferActiveTaskRecordWorkflowStartedScope
	// TransferActiveTaskResetWorkflowScope is the scope used for record workflow started task processing by transfer queue processor
	TransferActiveTaskResetWorkflowScope
	// TransferActiveTaskUpsertWorkflowSearchAttributesScope is the scope used for upsert search attributes processing by transfer queue processor
	TransferActiveTaskUpsertWorkflowSearchAttributesScope
	// TransferActiveTaskRecordWorkflowClosedScope is the scope used for record workflow closed task processing by transfer queue processor
	TransferActiveTaskRecordWorkflowClosedScope
	// TransferActiveTaskRecordChildExecutionCompletedScope is the scope used for record child execution completed task processing by transfer queue processor
	TransferActiveTaskRecordChildExecutionCompletedScope
	// TransferActiveTaskApplyParentClosePolicyScope is the scope used for apply parent close policy task processing by transfer queue processor
	TransferActiveTaskApplyParentClosePolicyScope
	// TransferActiveTaskAcquireSemaphoreScope is the scope used for acquire semaphore task processing by transfer queue processor
	TransferActiveTaskAcquireSemaphoreScope
	// TransferActiveTaskReleaseSemaphoreScope is the scope used for release semaphore task processing by transfer queue processor
	TransferActiveTaskReleaseSemaphoreScope
	// TransferStandbyTaskResetWorkflowScope is the scope used for record workflow started task processing by transfer queue processor
	TransferStandbyTaskResetWorkflowScope
	// TransferStandbyTaskActivityScope is the scope used for activity task processing by transfer queue processor
	TransferStandbyTaskActivityScope
	// TransferStandbyTaskDecisionScope is the scope used for decision task processing by transfer queue processor
	TransferStandbyTaskDecisionScope
	// TransferStandbyTaskCloseExecutionScope is the scope used for close execution task processing by transfer queue processor
	TransferStandbyTaskCloseExecutionScope
	// TransferStandbyTaskCancelExecutionScope is the scope used for cancel execution task processing by transfer queue processor
	TransferStandbyTaskCancelExecutionScope
	// TransferStandbyTaskSignalExecutionScope is the scope used for signal execution task processing by transfer queue processor
	TransferStandbyTaskSignalExecutionScope
	// TransferStandbyTaskStartChildExecutionScope is the scope used for start child execution task processing by transfer queue processor
	TransferStandbyTaskStartChildExecutionScope
	// TransferStandbyTaskRecordWorkflowStartedScope is the scope used for record workflow started task processing by transfer queue processor
	TransferStandbyTaskRecordWorkflowStartedScope
	// TransferStandbyTaskUpsertWorkflowSearchAttributesScope is the scope used for upsert search attributes processing by transfer queue processor
	TransferStandbyTaskUpsertWorkflowSearchAttributesScope
	// TransferActiveTaskRecordWorkflowClosedScope is the scope used for record workflow closed task processing by transfer queue processor
	TransferStandbyTaskRecordWorkflowClosedScope
	// TransferActiveTaskRecordChildExecutionCompletedScope is the scope used for record child execution completed task processing by transfer queue processor
	TransferStandbyTaskRecordChildExecutionCompletedScope
	// TransferActiveTaskApplyParentClosePolicyScope is the scope used for apply parent close policy task processing by transfer queue processor
	TransferStandbyTaskApplyParentClosePolicyScope
	// TransferStandbyTaskAcquireSemaphoreScope is the scope used for acquire semaphore task processing by transfer queue processor
	TransferStandbyTaskAcquireSemaphoreScope
	// TransferStandbyTaskReleaseSemaphoreScope is the scope used for release semaphore task processing by transfer queue processor
	TransferStandbyTaskReleaseSemaphoreScope
	// TimerQueueProcessorScope is the scope used by all metric emitted by timer queue processor
	TimerQueueProcessorScope
	// TimerQueueProcessorV2Scope is the scope used by all metric emitted by timer queue processor
	TimerQueueProcessorV2Scope
	// TimerActiveQueueProcessorScope is the scope used by all metric emitted by timer queue processor
	TimerActiveQueueProcessorScope
	// TimerQueueProcessorScope is the scope used by all metric emitted by timer queue processor
	TimerStandbyQueueProcessorScope
	// TimerActiveTaskActivityTimeoutScope is the scope used by metric emitted by timer queue processor for processing activity timeouts
	TimerActiveTaskActivityTimeoutScope
	// TimerActiveTaskDecisionTimeoutScope is the scope used by metric emitted by timer queue processor for processing decision timeouts
	TimerActiveTaskDecisionTimeoutScope
	// TimerActiveTaskUserTimerScope is the scope used by metric emitted by timer queue processor for processing user timers
	TimerActiveTaskUserTimerScope
	// TimerActiveTaskWorkflowTimeoutScope is the scope used by metric emitted by timer queue processor for processing workflow timeouts.
	TimerActiveTaskWorkflowTimeoutScope
	// TimerActiveTaskActivityRetryTimerScope is the scope used by metric emitted by timer queue processor for processing retry task.
	TimerActiveTaskActivityRetryTimerScope
	// TimerActiveTaskWorkflowBackoffTimerScope is the scope used by metric emitted by timer queue processor for processing retry task.
	TimerActiveTaskWorkflowBackoffTimerScope
	// TimerActiveTaskSemaphoreAcquireTimeoutScope is the scope used by metric emitted by timer queue processor for processing semaphore acquire timeouts
	TimerActiveTaskSemaphoreAcquireTimeoutScope
	// TimerActiveTaskDeleteHistoryEventScope is the scope used by metric emitted by timer queue processor for processing history event cleanup
	TimerActiveTaskDeleteHistoryEventScope
	// TimerStandbyTaskActivityTimeoutScope is the scope used by metric emitted by timer queue processor for processing activity timeouts
	TimerStandbyTaskActivityTimeoutScope
	// TimerStandbyTaskDecisionTimeoutScope is the scope used by metric emitted by timer queue processor for processing decision timeouts
	TimerStandbyTaskDecisionTimeoutScope
	// TimerStandbyTaskUserTimerScope is the scope used by metric emitted by timer queue processor for processing user timers
	TimerStandbyTaskUserTimerScope
	// TimerStandbyTaskWorkflowTimeoutScope is the scope used by metric emitted by timer queue processor for processing workflow timeouts.
	TimerStandbyTaskWorkflowTimeoutScope
	// TimerStandbyTaskActivityRetryTimerScope is the scope used by metric emitted by timer queue processor for processing retry task.
	TimerStandbyTaskActivityRetryTimerScope
	// TimerStandbyTaskDeleteHistoryEventScope is the scope used by metric emitted by timer queue processor for processing history event cleanup
	TimerStandbyTaskDeleteHistoryEventScope
	// TimerStandbyTaskWorkflowBackoffTimerScope is the scope used by metric emitted by timer queue processor for processing retry task.
	TimerStandbyTaskWorkflowBackoffTimerScope
	// TimerStandbyTaskSemaphoreAcquireTimeoutScope is the scope used by metric emitted by timer queue processor for processing semaphore acquire timeouts
	TimerStandbyTaskSemaphoreAcquireTimeoutScope
	// CrossClusterQueueProcessorScope is the scope used by all metric emitted by cross cluster queue processor in the source cluster
	CrossClusterQueueProcessorScope
	// CrossClusterTaskProcessorScope is the scope used by all metric emitted by cross cluster task processor in the target cluster
	CrossClusterTaskProcessorScope
	// CrossClusterTaskFetcherScope is the scope used by all metrics emitted by cross cluster task fetcher in the target cluster
	CrossClusterTaskFetcherScope
	// CrossClusterSourceTaskStartChildExecutionScope is the scope used by metric emitted by cross cluster queue processor for processing start child workflow task.
	CrossClusterSourceTaskStartChildExecutionScope
	// CrossClusterSourceTaskCancelExecutionScope is the scope used by metric emitted by cross cluster queue processor for processing cancel workflow task.
	CrossClusterSourceTaskCancelExecutionScope
	// CrossClusterSourceTaskSignalExecutionScope is the scope used by metric emitted by cross cluster queue processor for processing signal workflow task.
	CrossClusterSourceTaskSignalExecutionScope
	// CrossClusterSourceTaskRecordChildWorkflowExecutionCompleteScope is the scope used by metric emitted by cross cluster queue processor for recording child workflow completion task.
	CrossClusterSourceTaskRecordChildWorkflowExecutionCompleteScope
	// CrossClusterSourceTaskApplyParentClosePolicyScope is the scope used by metric emitted by cross cluster queue processor for processing applying parent close policy
	CrossClusterSourceTaskApplyParentClosePolicyScope
	// CrossClusterTargetTaskStartChildExecutionScope is the scope used by metric emitted by cross cluster queue processor for processing start child workflow task.
	CrossClusterTargetTaskStartChildExecutionScope
	// CrossClusterTargetTaskCancelExecutionScope is the scope used by metric emitted by cross cluster queue processor for processing cancel workflow task.
	CrossClusterTargetTaskCancelExecutionScope
	// CrossClusterTargetTaskSignalExecutionScope is the scope used by metric emitted by cross cluster queue processor for processing signal workflow task.
	CrossClusterTargetTaskSignalExecutionScope
	// CrossClusterTargetTaskRecordChildWorkflowExecutionCompleteScope is the scope used by metric emitted by cross cluster queue processor for recording child workflow completion task.
	CrossClusterTargetTaskRecordChildWorkflowExecutionCompleteScope
	// CrossClusterTargetTaskApplyParentClosePolicyScope is the scope used by metric emitted by cross cluster queue processor for processing applying parent close policy
	CrossClusterTargetTaskApplyParentClosePolicyScope
	// HistoryEventNotificationScope is the scope used by shard history event notification
	HistoryEventNotificationScope
	// ReplicatorQueueProcessorScope is the scope used by all metric emitted by replicator queue processor
	ReplicatorQueueProcessorScope
	// ReplicatorCacheManagerScope is the scope used by all metric emitted by replicator cache manager
	ReplicatorCacheManagerScope
	// ReplicatorTaskHistoryScope is the scope used for history task processing by replicator queue processor
	ReplicatorTaskHistoryScope
	// ReplicatorTaskSyncActivityScope is the scope used for sync activity by replicator queue processor
	ReplicatorTaskSyncActivityScope
	// ReplicateHistoryEventsScope is the scope used by historyReplicator API for applying events
	ReplicateHistoryEventsScope
	// ReplicationMetricEmitterScope is the scope used by all metrics emitted by replication metric emitter
	ReplicationMetricEmitterScope
	// ShardInfoScope is the scope used when updating shard info
	ShardInfoScope
	// WorkflowContextScope is the scope used by WorkflowContext component
	WorkflowContextScope
	// HistoryCacheGetAndCreateScope is the scope used by history cache
	HistoryCacheGetAndCreateScope
	// HistoryCacheGetOrCreateScope is the scope used by history cache
	HistoryCacheGetOrCreateScope
	// HistoryCacheGetOrCreateCurrentScope is the scope used by history cache
	HistoryCacheGetOrCreateCurrentScope
	// HistoryCacheGetCurrentExecutionScope is the scope used by history cache for getting current execution
	HistoryCacheGetCurrentExecutionScope
	// EventsCacheGetEventScope is the scope used by events cache
	EventsCacheGetEventScope
	// EventsCachePutEventScope is the scope used by events cache
	EventsCachePutEventScope
	// EventsCacheGetFromStoreScope is the scope used by events cache
	EventsCacheGetFromStoreScope
	// ExecutionSizeStatsScope is the scope used for emiting workflow execution size related stats
	ExecutionSizeStatsScope
	// ExecutionCountStatsScope is the scope used for emiting workflow execution count related stats
	ExecutionCountStatsScope
	// SessionSizeStatsScope is the scope used for emiting session update size related stats
	SessionSizeStatsScope
	// SessionCountStatsScope is the scope used for emiting session update count related stats
	SessionCountStatsScope
	// HistoryResetWorkflowExecutionScope tracks ResetWorkflowExecution API calls received by service
	HistoryResetWorkflowExecutionScope
	// HistoryQueryWorkflowScope tracks QueryWorkflow API calls received by service
	HistoryQueryWorkflowScope
	// HistoryProcessDeleteHistoryEventScope tracks ProcessDeleteHistoryEvent processing calls
	HistoryProcessDeleteHistoryEventScope
	// WorkflowCompletionStatsScope tracks workflow completion updates
	WorkflowCompletionStatsScope
	// ArchiverClientScope is scope used by all metrics emitted by archiver.Client
	ArchiverClientScope
	// ReplicationTaskFetcherScope is scope used by all metrics emitted by ReplicationTaskFetcher
	ReplicationTaskFetcherScope
	// ReplicationTaskCleanupScope is scope used by all metrics emitted by ReplicationTaskProcessor cleanup
	ReplicationTaskCleanupScope
	// ReplicationDLQStatsScope is scope used by all metrics emitted related to replication DLQ
	ReplicationDLQStatsScope
	// FailoverMarkerScope is scope used by all metrics emitted related to failover marker
	FailoverMarkerScope
	// HistoryReplicationV2TaskScope is the scope used by history task replication processing
	HistoryReplicationV2TaskScope
	// SyncActivityTaskScope is the scope used by sync activity information processing
	SyncActivityTaskScope
	// WorkflowPreparingEndedTaskScope is the scope used by workflow preparing ended replication task processing
	WorkflowPreparingEndedTaskScope
	// LargeExecutionSizeShardScope is the scope to track large history size for hotshard detection
	LargeExecutionSizeShardScope
	// LargeExecutionCountShardScope is the scope to track large history count for hotshard detection
	LargeExecutionCountShardScope
	// LargeExecutionBlobShardScope is the scope to track large blobs for hotshard detection
	LargeExecutionBlobShardScope
	// HistoryExecutionCacheScope is the scope used by history execution cache
	HistoryExecutionCacheScope
	// HistoryWorkflowCacheScope is the scope used by history workflow cache
	HistoryWorkflowCacheScope
	// HistoryFlushBufferedEventsScope is the scope used by history when flushing buffered events
	HistoryFlushBufferedEventsScope
	// HistoryTaskSchedulerMigrationScope is the scope used by history task scheduler migration
	HistoryTaskSchedulerMigrationScope
	// WorkflowCorruptionRepairScope is the scope used for workflow corruption detection and repair operations
	WorkflowCorruptionRepairScope
	// HistoryTaskDLQProcessorScope is the scope used by the history task DLQ re-injection processor
	HistoryTaskDLQProcessorScope
	// AsyncWorkflowQueueConsumerScope is the scope used by the history shard async workflow queue consumer
	AsyncWorkflowQueueConsumerScope
	// AsyncWorkflowQueueGCScope is the scope used by the history shard async workflow queue garbage collector
	AsyncWorkflowQueueGCScope
	// VisibilityQueueProcessorV2Scope is the scope used by all metric emitted by visibility queue processor
	VisibilityQueueProcessorV2Scope
	// VisibilityTaskRecordWorkflowStartedScope is the scope used for record workflow started task processing by visibility queue processor
	VisibilityTaskRecordWorkflowStartedScope
	// VisibilityTaskUpsertWorkflowSearchAttributesScope is the scope used for upsert search attributes task processing by visibility queue processor
	VisibilityTaskUpsertWorkflowSearchAttributesScope
	// VisibilityTaskRecordWorkflowClosedScope is the scope used for record workflow closed task processing by visibility queue processor
	VisibilityTaskRecordWorkflowClosedScope
	NumHistoryScopes
)

// -- Operation scopes for Matching service --
const (
	// PollForDecisionTaskScope tracks PollForDecisionTask API calls received by service
	MatchingPollForDecisionTaskScope = iota + NumHistoryScopes
	// PollForActivityTaskScope tracks PollForActivityTask API calls received by service
	MatchingPollForActivityTaskScope
	// MatchingAddActivityTaskScope tracks AddActivityTask API calls received by service
	MatchingAddActivityTaskScope
	// MatchingAddDecisionTaskScope tracks AddDecisionTask API calls received by service
	MatchingAddDecisionTaskScope
	// MatchingAddTaskScope tracks both AddActivityTask and AddDevisionTask API calls received by service
	MatchingAddTaskScope
	// MatchingTaskListMgrScope is the metrics scope for matching.TaskListManager component
	MatchingTaskListMgrScope
	// MatchingAdaptiveScalerScope is hte metrics scope for matching's Adaptive Scaler component
	MatchingAdaptiveScalerScope
	// MatchingQueryWorkflowScope tracks AddDecisionTask API calls received by service
	MatchingQueryWorkflowScope
	// MatchingRespondQueryTaskCompletedScope tracks AddDecisionTask API calls received by service
	MatchingRespondQueryTaskCompletedScope
	// MatchingCancelOutstandingPollScope tracks CancelOutstandingPoll API calls received by service
	MatchingCancelOutstandingPollScope
	// MatchingDescribeTaskListScope tracks DescribeTaskList API calls received by service
	MatchingDescribeTaskListScope
	// MatchingListTaskListPartitionsScope tracks ListTaskListPartitions API calls received by service
	MatchingListTaskListPartitionsScope
	// MatchingGetTaskListsByDomainScope tracks GetTaskListsByDomain API calls received by service
	MatchingGetTaskListsByDomainScope
	// MatchingUpdateTaskListPartitionConfigScope tracks UpdateTaskListPartitionConfig API calls received by service
	MatchingUpdateTaskListPartitionConfigScope
	// MatchingRefreshTaskListPartitionConfigScope tracks RefreshTaskListPartitionConfig API calls received by service
	MatchingRefreshTaskListPartitionConfigScope
	// MatchingAcquireSemaphoreScope tracks AcquireSemaphore API calls received by service
	MatchingAcquireSemaphoreScope
	// MatchingReleaseSemaphoreScope tracks ReleaseSemaphore API calls received by service
	MatchingReleaseSemaphoreScope
	// MatchingGetSemaphoreTokenByOwnerScope tracks GetSemaphoreTokenByOwner API calls received by service
	MatchingGetSemaphoreTokenByOwnerScope

	NumMatchingScopes
)

// -- Operation scopes for Worker service --
const (
	// ReplicationScope is the scope used by all metric emitted by replicator
	ReplicatorScope = iota + NumMatchingScopes
	// DomainReplicationTaskScope is the scope used by domain task replication processing
	DomainReplicationTaskScope
	// ESProcessorScope is scope used by all metric emitted by esProcessor
	ESProcessorScope
	// IndexProcessorScope is scope used by all metric emitted by index processor
	IndexProcessorScope
	// ArchiverDeleteHistoryActivityScope is scope used by all metrics emitted by archiver.DeleteHistoryActivity
	ArchiverDeleteHistoryActivityScope
	// ArchiverUploadHistoryActivityScope is scope used by all metrics emitted by archiver.UploadHistoryActivity
	ArchiverUploadHistoryActivityScope
	// ArchiverArchiveVisibilityActivityScope is scope used by all metrics emitted by archiver.ArchiveVisibilityActivity
	ArchiverArchiveVisibilityActivityScope
	// ArchiverScope is scope used by all metrics emitted by archiver.Archiver
	ArchiverScope
	// ArchiverPumpScope is scope used by all metrics emitted by archiver.Pump
	ArchiverPumpScope
	// ArchiverArchivalWorkflowScope is scope used by all metrics emitted by archiver.ArchivalWorkflow
	ArchiverArchivalWorkflowScope
	// TaskListScavengerScope is scope used by all metrics emitted by worker.tasklist.Scavenger module
	TaskListScavengerScope
	// ExecutionsScannerScope is scope used by all metrics emitted by worker.executions.Scanner module
	ExecutionsScannerScope
	// ExecutionsFixerScope is the scope used by all metrics emitted by worker.executions.Fixer module
	ExecutionsFixerScope
	// BatcherScope is scope used by all metrics emitted by worker.Batcher module
	BatcherScope
	// HistoryScavengerScope is scope used by all metrics emitted by worker.history.Scavenger module
	HistoryScavengerScope
	// ParentClosePolicyProcessorScope is scope used by all metrics emitted by worker.ParentClosePolicyProcessor
	ParentClosePolicyProcessorScope
	// ShardScannerScope is scope used by all metrics emitted by worker.shardscanner module
	ShardScannerScope
	// CheckDataCorruptionWorkflowScope is scope used by the data corruption workflow
	CheckDataCorruptionWorkflowScope
	// ESAnalyzerScope is scope used by ElasticSearch Analyzer (esanalyzer) workflow
	ESAnalyzerScope
	// AsyncWorkflowConsumerScope is scope used by async workflow consumer
	AsyncWorkflowConsumerScope
	// DiagnosticsWorkflowScope is scope used by diagnostics workflow
	DiagnosticsWorkflowScope
	// SchedulerWorkerScope is scope used by the scheduler worker manager
	SchedulerWorkerScope
	// SchedulerActivityScope is scope used by the scheduler fire activity
	SchedulerActivityScope

	NumWorkerScopes
)

// ScopeDefs record the scopes for all services
var ScopeDefs = map[ServiceIdx]map[ScopeIdx]scopeDefinition{
	// common scope Names
	Common: {
		PersistenceCreateShardScope:                              {operation: "CreateShard"},
		PersistenceGetShardScope:                                 {operation: "GetShard"},
		PersistenceUpdateShardScope:                              {operation: "UpdateShard"},
		PersistenceAcquireShardScope:                             {operation: "AcquireShard"},
		PersistenceCreateWorkflowExecutionScope:                  {operation: "CreateWorkflowExecution"},
		PersistenceGetWorkflowExecutionScope:                     {operation: "GetWorkflowExecution"},
		PersistenceUpdateWorkflowExecutionScope:                  {operation: "UpdateWorkflowExecution"},
		PersistenceConflictResolveWorkflowExecutionScope:         {operation: "ConflictResolveWorkflowExecution"},
		PersistenceResetWorkflowExecutionScope:                   {operation: "ResetWorkflowExecution"},
		PersistenceDeleteWorkflowExecutionScope:                  {operation: "DeleteWorkflowExecution"},
		PersistenceDeleteCurrentWorkflowExecutionScope:           {operation: "DeleteCurrentWorkflowExecution"},
		PersistenceGetCurrentExecutionScope:                      {operation: "GetCurrentExecution"},
		PersistenceIsWorkflowExecutionExistsScope:                {operation: "IsWorkflowExecutionExists"},
		PersistenceListCurrentExecutionsScope:                    {operation: "ListCurrentExecutions"},
		PersistenceListConcreteExecutionsScope:                   {operation: "ListConcreteExecutions"},
		PersistenceGetTransferTasksScope:                         {operation: "GetTransferTasks"},
		PersistenceCompleteTransferTaskScope:                     {operation: "CompleteTransferTask"},
		PersistenceGetCrossClusterTasksScope:                     {operation: "GetCrossClusterTasks"},
		PersistenceCompleteCrossClusterTaskScope:                 {operation: "GetCrossClusterTasks"},
		PersistenceGetReplicationTasksScope:                      {operation: "GetReplicationTasks"},
		PersistenceCompleteReplicationTaskScope:                  {operation: "CompleteReplicationTask"},
		PersistencePutReplicationTaskToDLQScope:                  {operation: "PutReplicationTaskToDLQ"},
		PersistenceGetReplicationTasksFromDLQScope:               {operation: "GetReplicationTasksFromDLQ"},
		PersistenceGetReplicationDLQSizeScope:                    {operation: "GetReplicationDLQSize"},
		PersistenceDeleteReplicationTaskFromDLQScope:             {operation: "DeleteReplicationTaskFromDLQ"},
		PersistenceRangeDeleteReplicationTaskFromDLQScope:        {operation: "RangeDeleteReplicationTaskFromDLQ"},
		PersistenceCreateFailoverMarkerTasksScope:                {operation: "CreateFailoverMarkerTasks"},
		PersistenceCreateHistoryTasksScope:                       {operation: "CreateHistoryTasks"},
		PersistenceGetTimerIndexTasksScope:                       {operation: "GetTimerIndexTasks"},
		PersistenceCompleteTimerTaskScope:                        {operation: "CompleteTimerTask"},
		PersistenceGetHistoryTasksScope:                          {operation: "GetHistoryTasks"},
		PersistenceCompleteHistoryTaskScope:                      {operation: "CompleteHistoryTask"},
		PersistenceRangeCompleteHistoryTaskScope:                 {operation: "RangeCompleteHistoryTask"},
		PersistenceCreateTasksScope:                              {operation: "CreateTask"},
		PersistenceGetTasksScope:                                 {operation: "GetTasks"},
		PersistenceCompleteTaskScope:                             {operation: "CompleteTask"},
		PersistenceCompleteTasksLessThanScope:                    {operation: "CompleteTasksLessThan"},
		PersistenceGetOrphanTasksScope:                           {operation: "GetOrphanTasks"},
		PersistenceLeaseTaskListScope:                            {operation: "LeaseTaskList"},
		PersistenceGetTaskListScope:                              {operation: "GetTaskList"},
		PersistenceUpdateTaskListScope:                           {operation: "UpdateTaskList"},
		PersistenceListTaskListScope:                             {operation: "ListTaskList"},
		PersistenceDeleteTaskListScope:                           {operation: "DeleteTaskList"},
		PersistenceGetTaskListSizeScope:                          {operation: "GetTaskListSize"},
		PersistenceAppendHistoryEventsScope:                      {operation: "AppendHistoryEvents"},
		PersistenceGetWorkflowExecutionHistoryScope:              {operation: "GetWorkflowExecutionHistory"},
		PersistenceDeleteWorkflowExecutionHistoryScope:           {operation: "DeleteWorkflowExecutionHistory"},
		PersistenceCreateDomainScope:                             {operation: "CreateDomain"},
		PersistenceGetDomainScope:                                {operation: "GetDomain"},
		PersistenceUpdateDomainScope:                             {operation: "UpdateDomain"},
		PersistenceDeleteDomainScope:                             {operation: "DeleteDomain"},
		PersistenceDeleteDomainByNameScope:                       {operation: "DeleteDomainByName"},
		PersistenceListDomainsScope:                              {operation: "ListDomain"},
		PersistenceGetMetadataScope:                              {operation: "GetMetadata"},
		PersistenceRecordWorkflowExecutionStartedScope:           {operation: "RecordWorkflowExecutionStarted"},
		PersistenceRecordWorkflowExecutionClosedScope:            {operation: "RecordWorkflowExecutionClosed"},
		PersistenceRecordWorkflowExecutionUninitializedScope:     {operation: "RecordWorkflowExecutionUninitialized"},
		PersistenceUpsertWorkflowExecutionScope:                  {operation: "UpsertWorkflowExecution"},
		PersistenceListOpenWorkflowExecutionsScope:               {operation: "ListOpenWorkflowExecutions"},
		PersistenceListClosedWorkflowExecutionsScope:             {operation: "ListClosedWorkflowExecutions"},
		PersistenceListOpenWorkflowExecutionsByTypeScope:         {operation: "ListOpenWorkflowExecutionsByType"},
		PersistenceListClosedWorkflowExecutionsByTypeScope:       {operation: "ListClosedWorkflowExecutionsByType"},
		PersistenceListOpenWorkflowExecutionsByWorkflowIDScope:   {operation: "ListOpenWorkflowExecutionsByWorkflowID"},
		PersistenceListClosedWorkflowExecutionsByWorkflowIDScope: {operation: "ListClosedWorkflowExecutionsByWorkflowID"},
		PersistenceListClosedWorkflowExecutionsByStatusScope:     {operation: "ListClosedWorkflowExecutionsByStatus"},
		PersistenceGetClosedWorkflowExecutionScope:               {operation: "GetClosedWorkflowExecution"},
		PersistenceVisibilityDeleteWorkflowExecutionScope:        {operation: "VisibilityDeleteWorkflowExecution"},
		PersistenceDeleteUninitializedWorkflowExecutionScope:     {operation: "VisibilityDeleteUninitializedWorkflowExecution"},
		PersistenceListWorkflowExecutionsScope:                   {operation: "ListWorkflowExecutions"},
		PersistenceScanWorkflowExecutionsScope:                   {operation: "ScanWorkflowExecutions"},
		PersistenceCountWorkflowExecutionsScope:                  {operation: "CountWorkflowExecutions"},
		PersistenceAppendHistoryNodesScope:                       {operation: "AppendHistoryNodes"},
		PersistenceReadHistoryBranchScope:                        {operation: "ReadHistoryBranch"},
		PersistenceReadHistoryBranchByBatchScope:                 {operation: "ReadHistoryBranch"},
		PersistenceReadRawHistoryBranchScope:                     {operation: "ReadHistoryBranch"},
		PersistenceForkHistoryBranchScope:                        {operation: "ForkHistoryBranch"},
		PersistenceDeleteHistoryBranchScope:                      {operation: "DeleteHistoryBranch"},
		PersistenceCompleteForkBranchScope:                       {operation: "CompleteForkBranch"},
		PersistenceGetHistoryTreeScope:                           {operation: "GetHistoryTree"},
		PersistenceGetAllHistoryTreeBranchesScope:                {operation: "GetAllHistoryTreeBranches"},
		PersistenceEnqueueMessageScope:                           {operation: "EnqueueMessage"},
		PersistenceEnqueueMessageToDLQScope:                      {operation: "EnqueueMessageToDLQ"},
		PersistenceReadMessagesScope:                             {operation: "ReadQueueMessages"},
		PersistenceReadMessagesFromDLQScope:                      {operation: "ReadQueueMessagesFromDLQ"},
		PersistenceDeleteMessagesBeforeScope:                     {operation: "DeleteQueueMessages"},
		PersistenceDeleteMessageFromDLQScope:                     {operation: "DeleteQueueMessageFromDLQ"},
		PersistenceRangeDeleteMessagesFromDLQScope:               {operation: "RangeDeleteMessagesFromDLQ"},
		PersistenceUpdateAckLevelScope:                           {operation: "UpdateAckLevel"},
		PersistenceGetAckLevelsScope:                             {operation: "GetAckLevel"},
		PersistenceUpdateDLQAckLevelScope:                        {operation: "UpdateDLQAckLevel"},
		PersistenceGetDLQAckLevelsScope:                          {operation: "GetDLQAckLevel"},
		PersistenceGetDLQSizeScope:                               {operation: "GetDLQSize"},
		PersistenceFetchDynamicConfigScope:                       {operation: "FetchDynamicConfig"},
		PersistenceUpdateDynamicConfigScope:                      {operation: "UpdateDynamicConfig"},
		PersistenceShardRequestCountScope:                        {operation: "ShardIdPersistenceRequest"},
		PersistencePerHostScope:                                  {operation: "persistence_operations"},
		PersistenceGetActiveClusterSelectionPolicyScope:          {operation: "GetActiveClusterSelectionPolicy"},
		PersistenceDeleteActiveClusterSelectionPolicyScope:       {operation: "DeleteActiveClusterSelectionPolicy"},
		PersistenceFetchWorkflowTimerTasksForCleanupScope:        {operation: "FetchWorkflowTimerTasksForCleanup"},
		ResolverHostNotFoundScope:                                {operation: "ResolverHostNotFound"},

		ClusterMetadataArchivalConfigScope: {operation: "ArchivalConfig"},

		HistoryClientStartWorkflowExecutionScope:            {operation: "HistoryClientStartWorkflowExecution", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientDescribeHistoryHostScope:               {operation: "HistoryClientDescribeHistoryHost", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRemoveTaskScope:                        {operation: "HistoryClientRemoveTask", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientCloseShardScope:                        {operation: "HistoryClientCloseShard", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientResetQueueScope:                        {operation: "HistoryClientResetQueue", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientDescribeQueueScope:                     {operation: "HistoryClientDescribeQueue", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRecordActivityTaskHeartbeatScope:       {operation: "HistoryClientRecordActivityTaskHeartbeat", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRespondDecisionTaskCompletedScope:      {operation: "HistoryClientRespondDecisionTaskCompleted", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRespondDecisionTaskFailedScope:         {operation: "HistoryClientRespondDecisionTaskFailed", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRespondActivityTaskCompletedScope:      {operation: "HistoryClientRespondActivityTaskCompleted", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRespondActivityTaskFailedScope:         {operation: "HistoryClientRespondActivityTaskFailed", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRespondActivityTaskCanceledScope:       {operation: "HistoryClientRespondActivityTaskCanceled", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientDescribeMutableStateScope:              {operation: "HistoryClientDescribeMutableState", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientGetMutableStateScope:                   {operation: "HistoryClientGetMutableState", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientPollMutableStateScope:                  {operation: "HistoryClientPollMutableState", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientResetStickyTaskListScope:               {operation: "HistoryClientResetStickyTaskList", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientDescribeWorkflowExecutionScope:         {operation: "HistoryClientDescribeWorkflowExecution", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRecordDecisionTaskStartedScope:         {operation: "HistoryClientRecordDecisionTaskStarted", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRecordActivityTaskStartedScope:         {operation: "HistoryClientRecordActivityTaskStarted", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRequestCancelWorkflowExecutionScope:    {operation: "HistoryClientRequestCancelWorkflowExecution", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientSignalWorkflowExecutionScope:           {operation: "HistoryClientSignalWorkflowExecution", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientSignalWithStartWorkflowExecutionScope:  {operation: "HistoryClientSignalWithStartWorkflowExecution", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRemoveSignalMutableStateScope:          {operation: "HistoryClientRemoveSignalMutableState", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientTerminateWorkflowExecutionScope:        {operation: "HistoryClientTerminateWorkflowExecution", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientResetWorkflowExecutionScope:            {operation: "HistoryClientResetWorkflowExecution", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientScheduleDecisionTaskScope:              {operation: "HistoryClientScheduleDecisionTask", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRecordChildExecutionCompletedScope:     {operation: "HistoryClientRecordChildExecutionCompleted", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRecordSemaphoreAcquiredScope:           {operation: "HistoryClientRecordSemaphoreAcquired", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientReplicateEventsV2Scope:                 {operation: "HistoryClientReplicateEventsV2", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientSyncShardStatusScope:                   {operation: "HistoryClientSyncShardStatus", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientSyncActivityScope:                      {operation: "HistoryClientSyncActivity", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientReplicateWorkflowPreparingEndedScope:   {operation: "HistoryClientReplicateWorkflowPreparingEnded", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientImportWorkflowExecutionScope:           {operation: "HistoryClientImportWorkflowExecution", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientCompleteImportWorkflowExecutionScope:   {operation: "HistoryClientCompleteImportWorkflowExecution", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientGetReplicationTasksScope:               {operation: "HistoryClientGetReplicationTasks", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientGetDLQReplicationTasksScope:            {operation: "HistoryClientGetDLQReplicationTasks", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientQueryWorkflowScope:                     {operation: "HistoryClientQueryWorkflow", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientReapplyEventsScope:                     {operation: "HistoryClientReapplyEvents", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientCountDLQMessagesScope:                  {operation: "HistoryClientCountDLQMessages", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientReadDLQMessagesScope:                   {operation: "HistoryClientReadDLQMessages", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientPurgeDLQMessagesScope:                  {operation: "HistoryClientPurgeDLQMessages", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientMergeDLQMessagesScope:                  {operation: "HistoryClientMergeDLQMessages", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRefreshWorkflowTasksScope:              {operation: "HistoryClientRefreshWorkflowTasks", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientNotifyFailoverMarkersScope:             {operation: "HistoryClientNotifyFailoverMarkers", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientGetCrossClusterTasksScope:              {operation: "HistoryClientGetCrossClusterTasks", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRespondCrossClusterTasksCompletedScope: {operation: "HistoryClientRespondCrossClusterTasksCompleted", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientGetFailoverInfoScope:                   {operation: "HistoryClientGetFailoverInfo", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientGetDLQReplicationMessagesScope:         {operation: "HistoryClientGetDLQReplicationMessages", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientGetReplicationMessagesScope:            {operation: "HistoryClientGetReplicationMessages", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientWfIDCacheScope:                         {operation: "HistoryClientWfIDCache", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientRatelimitUpdateScope:                   {operation: "HistoryClientRatelimitUpdate", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},
		HistoryClientEnqueueAsyncWorkflowMessageScope:       {operation: "HistoryClientEnqueueAsyncWorkflowMessage", tags: map[string]string{CadenceRoleTagName: HistoryClientRoleTagValue}},

		MatchingClientPollForDecisionTaskScope:            {operation: "MatchingClientPollForDecisionTask", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientPollForActivityTaskScope:            {operation: "MatchingClientPollForActivityTask", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientAddActivityTaskScope:                {operation: "MatchingClientAddActivityTask", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientAddDecisionTaskScope:                {operation: "MatchingClientAddDecisionTask", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientQueryWorkflowScope:                  {operation: "MatchingClientQueryWorkflow", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientRespondQueryTaskCompletedScope:      {operation: "MatchingClientRespondQueryTaskCompleted", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientCancelOutstandingPollScope:          {operation: "MatchingClientCancelOutstandingPoll", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientDescribeTaskListScope:               {operation: "MatchingClientDescribeTaskList", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientListTaskListPartitionsScope:         {operation: "MatchingClientListTaskListPartitions", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientGetTaskListsByDomainScope:           {operation: "MatchingClientGetTaskListsByDomain", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientUpdateTaskListPartitionConfigScope:  {operation: "MatchingClientUpdateTaskListPartitionConfig", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientRefreshTaskListPartitionConfigScope: {operation: "MatchingClientRefreshTaskListPartitionConfig", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientAcquireSemaphoreScope:               {operation: "MatchingClientAcquireSemaphore", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientReleaseSemaphoreScope:               {operation: "MatchingClientReleaseSemaphore", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},
		MatchingClientGetSemaphoreTokenByOwnerScope:       {operation: "MatchingClientGetSemaphoreTokenByOwner", tags: map[string]string{CadenceRoleTagName: MatchingClientRoleTagValue}},

		FrontendClientDeleteDomainScope:                          {operation: "FrontendClientDeleteDomain", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientDeprecateDomainScope:                       {operation: "FrontendClientDeprecateDomain", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientDescribeDomainScope:                        {operation: "FrontendClientDescribeDomain", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientDescribeTaskListScope:                      {operation: "FrontendClientDescribeTaskList", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientDescribeWorkflowExecutionScope:             {operation: "FrontendClientDescribeWorkflowExecution", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientDiagnoseWorkflowExecutionScope:             {operation: "FrontendClientDiagnoseWorkflowExecution", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientGetWorkflowExecutionHistoryScope:           {operation: "FrontendClientGetWorkflowExecutionHistory", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientGetWorkflowExecutionRawHistoryScope:        {operation: "FrontendClientGetWorkflowExecutionRawHistory", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientPollForWorkflowExecutionRawHistoryScope:    {operation: "FrontendClientPollForWorkflowExecutionRawHistory", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientListArchivedWorkflowExecutionsScope:        {operation: "FrontendClientListArchivedWorkflowExecutions", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientListClosedWorkflowExecutionsScope:          {operation: "FrontendClientListClosedWorkflowExecutions", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientListDomainsScope:                           {operation: "FrontendClientListDomains", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientListOpenWorkflowExecutionsScope:            {operation: "FrontendClientListOpenWorkflowExecutions", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientPollForActivityTaskScope:                   {operation: "FrontendClientPollForActivityTask", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientPollForDecisionTaskScope:                   {operation: "FrontendClientPollForDecisionTask", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientQueryWorkflowScope:                         {operation: "FrontendClientQueryWorkflow", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRecordActivityTaskHeartbeatScope:           {operation: "FrontendClientRecordActivityTaskHeartbeat", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRecordActivityTaskHeartbeatByIDScope:       {operation: "FrontendClientRecordActivityTaskHeartbeatByID", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRegisterDomainScope:                        {operation: "FrontendClientRegisterDomain", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRequestCancelWorkflowExecutionScope:        {operation: "FrontendClientRequestCancelWorkflowExecution", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientResetStickyTaskListScope:                   {operation: "FrontendClientResetStickyTaskList", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRefreshWorkflowTasksScope:                  {operation: "FrontendClientRefreshWorkflowTasks", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientResetWorkflowExecutionScope:                {operation: "FrontendClientResetWorkflowExecution", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRespondActivityTaskCanceledScope:           {operation: "FrontendClientRespondActivityTaskCanceled", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRespondActivityTaskCanceledByIDScope:       {operation: "FrontendClientRespondActivityTaskCanceledByID", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRespondActivityTaskCompletedScope:          {operation: "FrontendClientRespondActivityTaskCompleted", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRespondActivityTaskCompletedByIDScope:      {operation: "FrontendClientRespondActivityTaskCompletedByID", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRespondActivityTaskFailedScope:             {operation: "FrontendClientRespondActivityTaskFailed", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRespondActivityTaskFailedByIDScope:         {operation: "FrontendClientRespondActivityTaskFailedByID", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRespondDecisionTaskCompletedScope:          {operation: "FrontendClientRespondDecisionTaskCompleted", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRespondDecisionTaskFailedScope:             {operation: "FrontendClientRespondDecisionTaskFailed", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRespondQueryTaskCompletedScope:             {operation: "FrontendClientRespondQueryTaskCompleted", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientSignalWithStartWorkflowExecutionScope:      {operation: "FrontendClientSignalWithStartWorkflowExecution", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientSignalWithStartWorkflowExecutionAsyncScope: {operation: "FrontendClientSignalWithStartWorkflowExecutionAsync", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientSignalWorkflowExecutionScope:               {operation: "FrontendClientSignalWorkflowExecution", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientStartWorkflowExecutionScope:                {operation: "FrontendClientStartWorkflowExecution", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientStartWorkflowExecutionAsyncScope:           {operation: "FrontendClientStartWorkflowExecutionAsync", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientTerminateWorkflowExecutionScope:            {operation: "FrontendClientTerminateWorkflowExecution", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientUpdateDomainScope:                          {operation: "FrontendClientUpdateDomain", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientFailoverDomainScope:                        {operation: "FrontendClientFailoverDomain", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientListFailoverHistoryScope:                   {operation: "FrontendClientListFailoverHistory", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientListWorkflowExecutionsScope:                {operation: "FrontendClientListWorkflowExecutions", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientScanWorkflowExecutionsScope:                {operation: "FrontendClientScanWorkflowExecutions", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientCountWorkflowExecutionsScope:               {operation: "FrontendClientCountWorkflowExecutions", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientGetSearchAttributesScope:                   {operation: "FrontendClientGetSearchAttributes", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientGetReplicationTasksScope:                   {operation: "FrontendClientGetReplicationTasks", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientGetDomainReplicationTasksScope:             {operation: "FrontendClientGetDomainReplicationTasks", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientGetDLQReplicationTasksScope:                {operation: "FrontendClientGetDLQReplicationTasks", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientReapplyEventsScope:                         {operation: "FrontendClientReapplyEvents", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientGetClusterInfoScope:                        {operation: "FrontendClientGetClusterInfo", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientListTaskListPartitionsScope:                {operation: "FrontendClientListTaskListPartitions", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientGetTaskListsByDomainScope:                  {operation: "FrontendClientGetTaskListsByDomain", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientRestartWorkflowExecutionScope:              {operation: "FrontendClientRestartWorkflowExecution", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientCreateScheduleScope:                        {operation: "FrontendClientCreateSchedule", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientDescribeScheduleScope:                      {operation: "FrontendClientDescribeSchedule", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientUpdateScheduleScope:                        {operation: "FrontendClientUpdateSchedule", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientDeleteScheduleScope:                        {operation: "FrontendClientDeleteSchedule", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientPauseScheduleScope:                         {operation: "FrontendClientPauseSchedule", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientUnpauseScheduleScope:                       {operation: "FrontendClientUnpauseSchedule", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientBackfillScheduleScope:                      {operation: "FrontendClientBackfillSchedule", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientListSchedulesScope:                         {operation: "FrontendClientListSchedules", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientExportWorkflowExecutionScope:               {operation: "FrontendClientExportWorkflowExecution", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientImportWorkflowExecutionScope:               {operation: "FrontendClientImportWorkflowExecution", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientCompleteImportWorkflowExecutionScope:       {operation: "FrontendClientCompleteImportWorkflowExecution", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientStartBatchOperationScope:                   {operation: "FrontendClientStartBatchOperation", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientStopBatchOperationScope:                    {operation: "FrontendClientStopBatchOperation", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientDescribeBatchOperationScope:                {operation: "FrontendClientDescribeBatchOperation", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientListBatchOperationsScope:                   {operation: "FrontendClientListBatchOperations", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientUpdateBatchOperationScope:                  {operation: "FrontendClientUpdateBatchOperation", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},
		FrontendClientCreateSemaphoreScope:                       {operation: "FrontendClientCreateSemaphore", tags: map[string]string{CadenceRoleTagName: FrontendClientRoleTagValue}},

		AdminClientGetReplicationTasksScope:                   {operation: "AdminClientGetReplicationTasks", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientAddSearchAttributeScope:                    {operation: "AdminClientAddSearchAttribute", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientDescribeHistoryHostScope:                   {operation: "AdminClientDescribeHistoryHost", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientDescribeShardDistributionScope:             {operation: "AdminClientDescribeShardDistribution", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientDescribeWorkflowExecutionScope:             {operation: "AdminClientDescribeWorkflowExecution", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientGetWorkflowExecutionRawHistoryV2Scope:      {operation: "AdminClientGetWorkflowExecutionRawHistoryV2", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientDescribeClusterScope:                       {operation: "AdminClientDescribeCluster", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientRefreshWorkflowTasksScope:                  {operation: "AdminClientRefreshWorkflowTasks", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientResendReplicationTasksScope:                {operation: "AdminClientResendReplicationTasks", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientCloseShardScope:                            {operation: "AdminClientCloseShard", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientRemoveTaskScope:                            {operation: "AdminClientRemoveTask", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientResetQueueScope:                            {operation: "AdminClientResetQueue", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientDescribeQueueScope:                         {operation: "AdminClientDescribeQueue", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientCountDLQMessagesScope:                      {operation: "AdminClientCountDLQMessages", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientReadDLQMessagesScope:                       {operation: "AdminClientReadDLQMessages", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientPurgeDLQMessagesScope:                      {operation: "AdminClientPurgeDLQMessages", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientMergeDLQMessagesScope:                      {operation: "AdminClientMergeDLQMessages", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientGetCrossClusterTasksScope:                  {operation: "AdminClientGetCrossClusterTasks", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientRespondCrossClusterTasksCompletedScope:     {operation: "AdminClientRespondCrossClusterTasksCompleted", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientGetDynamicConfigScope:                      {operation: "AdminClientGetDynamicConfig", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientUpdateDynamicConfigScope:                   {operation: "AdminClientUpdateDynamicConfig", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientRestoreDynamicConfigScope:                  {operation: "AdminClientRestoreDynamicConfig", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientListDynamicConfigScope:                     {operation: "AdminClientListDynamicConfigScope", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientGetOperationalDynamicConfigScope:           {operation: "AdminClientGetOperationalDynamicConfig", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientUpdateOperationalDynamicConfigScope:        {operation: "AdminClientUpdateOperationalDynamicConfig", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientRestoreOperationalDynamicConfigScope:       {operation: "AdminClientRestoreOperationalDynamicConfig", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientListOperationalDynamicConfigScope:          {operation: "AdminClientListOperationalDynamicConfig", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientGetGlobalIsolationGroupsScope:              {operation: "AdminClientGetGlobalIsolationGroups", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientUpdateGlobalIsolationGroupsScope:           {operation: "AdminClientUpdateGlobalIsolationGroups", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientGetDomainIsolationGroupsScope:              {operation: "AdminClientGetDomainIsolationGroups", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientUpdateDomainIsolationGroupsScope:           {operation: "AdminClientUpdateDomainIsolationGroups", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientDeleteWorkflowScope:                        {operation: "AdminClientDeleteWorkflow", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientMaintainCorruptWorkflowScope:               {operation: "AdminClientMaintainCorruptWorkflow", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientReapplyEventsScope:                         {operation: "AdminClientReapplyEvents", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientGetDLQReplicationMessagesScope:             {operation: "AdminClientGetDLQReplicationMessages", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientGetDomainReplicationMessagesScope:          {operation: "AdminClientGetDomainReplicationMessages", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientGetReplicationMessagesScope:                {operation: "AdminClientGetReplicationMessages", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientGetDomainAsyncWorkflowConfiguratonScope:    {operation: "AdminClientGetDomainAsyncWorkflowConfiguraton", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientUpdateDomainAsyncWorkflowConfiguratonScope: {operation: "AdminClientUpdateDomainAsyncWorkflowConfiguraton", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},
		AdminClientUpdateTaskListPartitionConfigScope:         {operation: "AdminClientUpdateTaskListPartitionConfig", tags: map[string]string{CadenceRoleTagName: AdminClientRoleTagValue}},

		DCRedirectionDeleteDomainScope:                          {operation: "DCRedirectionDeleteDomain", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionDeprecateDomainScope:                       {operation: "DCRedirectionDeprecateDomain", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionFailoverDomainScope:                        {operation: "DCRedirectionFailoverDomain", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionListFailoverHistoryScope:                   {operation: "DCRedirectionListFailoverHistory", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionDescribeDomainScope:                        {operation: "DCRedirectionDescribeDomain", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionDescribeTaskListScope:                      {operation: "DCRedirectionDescribeTaskList", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionDescribeWorkflowExecutionScope:             {operation: "DCRedirectionDescribeWorkflowExecution", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionDiagnoseWorkflowExecutionScope:             {operation: "DCRedirectionDiagnoseWorkflowExecution", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionExportWorkflowExecutionScope:               {operation: "DCRedirectionExportWorkflowExecution", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionImportWorkflowExecutionScope:               {operation: "DCRedirectionImportWorkflowExecution", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionCompleteImportWorkflowExecutionScope:       {operation: "DCRedirectionCompleteImportWorkflowExecution", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionGetWorkflowExecutionHistoryScope:           {operation: "DCRedirectionGetWorkflowExecutionHistory", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionGetWorkflowExecutionRawHistoryScope:        {operation: "DCRedirectionGetWorkflowExecutionRawHistoryScope", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionPollForWorklfowExecutionRawHistoryScope:    {operation: "DCRedirectionPollForWorklfowExecutionRawHistory", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionListArchivedWorkflowExecutionsScope:        {operation: "DCRedirectionListArchivedWorkflowExecutions", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionListClosedWorkflowExecutionsScope:          {operation: "DCRedirectionListClosedWorkflowExecutions", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionListDomainsScope:                           {operation: "DCRedirectionListDomains", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionListOpenWorkflowExecutionsScope:            {operation: "DCRedirectionListOpenWorkflowExecutions", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionListWorkflowExecutionsScope:                {operation: "DCRedirectionListWorkflowExecutions", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionScanWorkflowExecutionsScope:                {operation: "DCRedirectionScanWorkflowExecutions", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionCountWorkflowExecutionsScope:               {operation: "DCRedirectionCountWorkflowExecutions", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionGetSearchAttributesScope:                   {operation: "DCRedirectionGetSearchAttributes", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionPollForActivityTaskScope:                   {operation: "DCRedirectionPollForActivityTask", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionPollForDecisionTaskScope:                   {operation: "DCRedirectionPollForDecisionTask", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionQueryWorkflowScope:                         {operation: "DCRedirectionQueryWorkflow", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRecordActivityTaskHeartbeatScope:           {operation: "DCRedirectionRecordActivityTaskHeartbeat", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRecordActivityTaskHeartbeatByIDScope:       {operation: "DCRedirectionRecordActivityTaskHeartbeatByID", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRegisterDomainScope:                        {operation: "DCRedirectionRegisterDomain", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRequestCancelWorkflowExecutionScope:        {operation: "DCRedirectionRequestCancelWorkflowExecution", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionResetStickyTaskListScope:                   {operation: "DCRedirectionResetStickyTaskList", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionResetWorkflowExecutionScope:                {operation: "DCRedirectionResetWorkflowExecution", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRespondActivityTaskCanceledScope:           {operation: "DCRedirectionRespondActivityTaskCanceled", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRespondActivityTaskCanceledByIDScope:       {operation: "DCRedirectionRespondActivityTaskCanceledByID", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRespondActivityTaskCompletedScope:          {operation: "DCRedirectionRespondActivityTaskCompleted", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRespondActivityTaskCompletedByIDScope:      {operation: "DCRedirectionRespondActivityTaskCompletedByID", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRespondActivityTaskFailedScope:             {operation: "DCRedirectionRespondActivityTaskFailed", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRespondActivityTaskFailedByIDScope:         {operation: "DCRedirectionRespondActivityTaskFailedByID", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRespondDecisionTaskCompletedScope:          {operation: "DCRedirectionRespondDecisionTaskCompleted", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRespondDecisionTaskFailedScope:             {operation: "DCRedirectionRespondDecisionTaskFailed", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRespondQueryTaskCompletedScope:             {operation: "DCRedirectionRespondQueryTaskCompleted", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionSignalWithStartWorkflowExecutionScope:      {operation: "DCRedirectionSignalWithStartWorkflowExecution", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionSignalWithStartWorkflowExecutionAsyncScope: {operation: "DCRedirectionSignalWithStartWorkflowExecutionAsync", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionSignalWorkflowExecutionScope:               {operation: "DCRedirectionSignalWorkflowExecution", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionStartWorkflowExecutionScope:                {operation: "DCRedirectionStartWorkflowExecution", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionStartWorkflowExecutionAsyncScope:           {operation: "DCRedirectionStartWorkflowExecutionAsync", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionTerminateWorkflowExecutionScope:            {operation: "DCRedirectionTerminateWorkflowExecution", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionUpdateDomainScope:                          {operation: "DCRedirectionUpdateDomain", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionListTaskListPartitionsScope:                {operation: "DCRedirectionListTaskListPartitions", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionGetTaskListsByDomainScope:                  {operation: "DCRedirectionGetTaskListsByDomain", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRefreshWorkflowTasksScope:                  {operation: "DCRedirectionRefreshWorkflowTasks", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionRestartWorkflowExecutionScope:              {operation: "DCRedirectionRestartWorkflowExecution", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionCreateScheduleScope:                        {operation: "DCRedirectionCreateSchedule", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionDescribeScheduleScope:                      {operation: "DCRedirectionDescribeSchedule", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionUpdateScheduleScope:                        {operation: "DCRedirectionUpdateSchedule", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionDeleteScheduleScope:                        {operation: "DCRedirectionDeleteSchedule", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionPauseScheduleScope:                         {operation: "DCRedirectionPauseSchedule", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionUnpauseScheduleScope:                       {operation: "DCRedirectionUnpauseSchedule", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionBackfillScheduleScope:                      {operation: "DCRedirectionBackfillSchedule", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionListSchedulesScope:                         {operation: "DCRedirectionListSchedules", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},
		DCRedirectionForwardingPolicyScope:                      {operation: "DCRedirectionForwardingPolicy", tags: map[string]string{CadenceRoleTagName: DCRedirectionRoleTagValue}},

		MessagingClientPublishScope:      {operation: "MessagingClientPublish"},
		MessagingClientPublishBatchScope: {operation: "MessagingClientPublishBatch"},
		MessagingClientConsumerScope:     {operation: "MessagingClientConsumerScope"},

		DomainCacheScope:                                             {operation: "DomainCache"},
		HistoryRereplicationByTransferTaskScope:                      {operation: "HistoryRereplicationByTransferTask"},
		HistoryRereplicationByTimerTaskScope:                         {operation: "HistoryRereplicationByTimerTask"},
		HistoryRereplicationByHistoryReplicationScope:                {operation: "HistoryRereplicationByHistoryReplication"},
		HistoryRereplicationByHistoryMetadataReplicationScope:        {operation: "HistoryRereplicationByHistoryMetadataReplication"},
		HistoryRereplicationByActivityReplicationScope:               {operation: "HistoryRereplicationByActivityReplication"},
		HistoryRereplicationByWorkflowPreparingEndedReplicationScope: {operation: "HistoryRereplicationByWorkflowPreparingEndedReplication"},

		ElasticsearchRecordWorkflowExecutionStartedScope:           {operation: "RecordWorkflowExecutionStarted"},
		ElasticsearchRecordWorkflowExecutionClosedScope:            {operation: "RecordWorkflowExecutionClosed"},
		ElasticsearchRecordWorkflowExecutionUninitializedScope:     {operation: "RecordWorkflowExecutionUninitialized"},
		ElasticsearchUpsertWorkflowExecutionScope:                  {operation: "UpsertWorkflowExecution"},
		ElasticsearchListOpenWorkflowExecutionsScope:               {operation: "ListOpenWorkflowExecutions"},
		ElasticsearchListClosedWorkflowExecutionsScope:             {operation: "ListClosedWorkflowExecutions"},
		ElasticsearchListOpenWorkflowExecutionsByTypeScope:         {operation: "ListOpenWorkflowExecutionsByType"},
		ElasticsearchListClosedWorkflowExecutionsByTypeScope:       {operation: "ListClosedWorkflowExecutionsByType"},
		ElasticsearchListOpenWorkflowExecutionsByWorkflowIDScope:   {operation: "ListOpenWorkflowExecutionsByWorkflowID"},
		ElasticsearchListClosedWorkflowExecutionsByWorkflowIDScope: {operation: "ListClosedWorkflowExecutionsByWorkflowID"},
		ElasticsearchListClosedWorkflowExecutionsByStatusScope:     {operation: "ListClosedWorkflowExecutionsByStatus"},
		ElasticsearchGetClosedWorkflowExecutionScope:               {operation: "GetClosedWorkflowExecution"},
		ElasticsearchListWorkflowExecutionsScope:                   {operation: "ListWorkflowExecutions"},
		ElasticsearchScanWorkflowExecutionsScope:                   {operation: "ScanWorkflowExecutions"},
		ElasticsearchCountWorkflowExecutionsScope:                  {operation: "CountWorkflowExecutions"},
		ElasticsearchDeleteWorkflowExecutionsScope:                 {operation: "DeleteWorkflowExecution"},
		ElasticsearchDeleteUninitializedWorkflowExecutionsScope:    {operation: "DeleteUninitializedWorkflowExecution"},
		PinotRecordWorkflowExecutionStartedScope:                   {operation: "RecordWorkflowExecutionStarted"},
		PinotRecordWorkflowExecutionClosedScope:                    {operation: "RecordWorkflowExecutionClosed"},
		PinotRecordWorkflowExecutionUninitializedScope:             {operation: "RecordWorkflowExecutionUninitialized"},
		PinotUpsertWorkflowExecutionScope:                          {operation: "UpsertWorkflowExecution"},
		PinotListOpenWorkflowExecutionsScope:                       {operation: "ListOpenWorkflowExecutions"},
		PinotListClosedWorkflowExecutionsScope:                     {operation: "ListClosedWorkflowExecutions"},
		PinotListOpenWorkflowExecutionsByTypeScope:                 {operation: "ListOpenWorkflowExecutionsByType"},
		PinotListClosedWorkflowExecutionsByTypeScope:               {operation: "ListClosedWorkflowExecutionsByType"},
		PinotListOpenWorkflowExecutionsByWorkflowIDScope:           {operation: "ListOpenWorkflowExecutionsByWorkflowID"},
		PinotListClosedWorkflowExecutionsByWorkflowIDScope:         {operation: "ListClosedWorkflowExecutionsByWorkflowID"},
		PinotListClosedWorkflowExecutionsByStatusScope:             {operation: "ListClosedWorkflowExecutionsByStatus"},
		PinotGetClosedWorkflowExecutionScope:                       {operation: "GetClosedWorkflowExecution"},
		PinotListWorkflowExecutionsScope:                           {operation: "ListWorkflowExecutions"},
		PinotScanWorkflowExecutionsScope:                           {operation: "ScanWorkflowExecutions"},
		PinotCountWorkflowExecutionsScope:                          {operation: "CountWorkflowExecutions"},
		PinotDeleteWorkflowExecutionsScope:                         {operation: "DeleteWorkflowExecution"},
		PinotDeleteUninitializedWorkflowExecutionsScope:            {operation: "DeleteUninitializedWorkflowExecution"},
		SequentialTaskProcessingScope:                              {operation: "SequentialTaskProcessing"},
		ParallelTaskProcessingScope:                                {operation: "ParallelTaskProcessing"},
		TaskSchedulerScope:                                         {operation: "TaskScheduler"},
		TaskSchedulerRateLimiterScope:                              {operation: "TaskSchedulerRateLimiter"},

		HistoryEngineScope:      {operation: "HistoryEngine"},
		HistoryArchiverScope:    {operation: "HistoryArchiver"},
		VisibilityArchiverScope: {operation: "VisibilityArchiver"},

		BlobstoreClientUploadScope:          {operation: "BlobstoreClientUpload", tags: map[string]string{CadenceRoleTagName: BlobstoreRoleTagValue}},
		BlobstoreClientDownloadScope:        {operation: "BlobstoreClientDownload", tags: map[string]string{CadenceRoleTagName: BlobstoreRoleTagValue}},
		BlobstoreClientGetMetadataScope:     {operation: "BlobstoreClientGetMetadata", tags: map[string]string{CadenceRoleTagName: BlobstoreRoleTagValue}},
		BlobstoreClientExistsScope:          {operation: "BlobstoreClientExists", tags: map[string]string{CadenceRoleTagName: BlobstoreRoleTagValue}},
		BlobstoreClientDeleteScope:          {operation: "BlobstoreClientDelete", tags: map[string]string{CadenceRoleTagName: BlobstoreRoleTagValue}},
		BlobstoreClientDirectoryExistsScope: {operation: "BlobstoreClientDirectoryExists", tags: map[string]string{CadenceRoleTagName: BlobstoreRoleTagValue}},

		GetAvailableIsolationGroupsScope: {operation: "GetAvailableIsolationGroups"},

		DomainFailoverScope:                {operation: "DomainFailover"},
		TaskValidatorScope:                 {operation: "TaskValidation"},
		DomainReplicationQueueScope:        {operation: "DomainReplicationQueue"},
		ClusterMetadataScope:               {operation: "ClusterMetadata"},
		HashringScope:                      {operation: "Hashring"},
		ShardManagerOnboardingScope:        {operation: "ShardManagerOnboarding"},
		ShardManagerHistoryOnboardingScope: {operation: "ShardManagerHistoryOnboarding"},
		ShardDistributorResolverScope:      {operation: "ShardDistributorResolver"},

		// currently used by both frontend and history, but may grow to other limiting-host-services.
		GlobalRatelimiter:           {operation: "GlobalRatelimiter"},
		GlobalRatelimiterAggregator: {operation: "GlobalRatelimiterAggregator"},

		P2PRPCPeerChooserScope:       {operation: "P2PRPCPeerChooser"},
		PartitionConfigProviderScope: {operation: "PartitionConfigProvider"},

		LoadBalancerScope: {operation: "RRLoadBalancer"},

		ActiveClusterManager:                   {operation: "ActiveClusterManager"},
		ActiveClusterManagerWorkflowCacheScope: {operation: "ActiveClusterManagerWorkflowCache"},

		PersistenceCreateHistoryDLQTaskScope:                    {operation: "CreateHistoryDLQTask"},
		PersistenceCreateHistoryDLQAckLevelIfNotExistsScope:     {operation: "CreateHistoryDLQAckLevelIfNotExists"},
		PersistenceGetHistoryDLQAckLevelsScope:                  {operation: "GetHistoryDLQAckLevels"},
		PersistenceGetHistoryDLQTasksScope:                      {operation: "GetHistoryDLQTasks"},
		PersistenceUpdateHistoryDLQAckLevelScope:                {operation: "UpdateHistoryDLQAckLevel"},
		PersistenceDeleteHistoryDLQTasksScope:                   {operation: "DeleteHistoryDLQTasks"},
		PersistenceEnqueueAsyncWorkflowMessageScope:             {operation: "EnqueueAsyncWorkflowMessage"},
		PersistenceClaimAsyncWorkflowQueueScope:                 {operation: "ClaimAsyncWorkflowQueue"},
		PersistenceReadAsyncWorkflowMessagesScope:               {operation: "ReadAsyncWorkflowMessages"},
		PersistenceGetAsyncWorkflowAckLevelsScope:               {operation: "GetAsyncWorkflowAckLevels"},
		PersistenceUpdateAsyncWorkflowAckLevelScope:             {operation: "UpdateAsyncWorkflowAckLevel"},
		PersistenceRangeDeleteAsyncWorkflowMessagesScope:        {operation: "RangeDeleteAsyncWorkflowMessages"},
		PersistenceEnqueueAsyncWorkflowMessageToDLQScope:        {operation: "EnqueueAsyncWorkflowMessageToDLQ"},
		PersistenceReadAsyncWorkflowMessagesFromDLQScope:        {operation: "ReadAsyncWorkflowMessagesFromDLQ"},
		PersistenceRangeDeleteAsyncWorkflowMessagesFromDLQScope: {operation: "RangeDeleteAsyncWorkflowMessagesFromDLQ"},
	},
	// Frontend Scope Names
	Frontend: {
		// Admin API scope co-locates with frontend
		AdminRemoveTaskScope:                        {operation: "AdminRemoveTask"},
		AdminCloseShardScope:                        {operation: "AdminCloseShard"},
		AdminResetQueueScope:                        {operation: "AdminResetQueue"},
		AdminDescribeQueueScope:                     {operation: "AdminDescribeQueue"},
		AdminCountDLQMessagesScope:                  {operation: "AdminCountDLQMessages"},
		AdminReadDLQMessagesScope:                   {operation: "AdminReadDLQMessages"},
		AdminPurgeDLQMessagesScope:                  {operation: "AdminPurgeDLQMessages"},
		AdminMergeDLQMessagesScope:                  {operation: "AdminMergeDLQMessages"},
		AdminDescribeHistoryHostScope:               {operation: "DescribeHistoryHost"},
		AdminDescribeShardDistributionScope:         {operation: "AdminShardList"},
		AdminDescribeClusterScope:                   {operation: "DescribeCluster"},
		AdminAddSearchAttributeScope:                {operation: "AddSearchAttribute"},
		AdminDescribeWorkflowExecutionScope:         {operation: "DescribeWorkflowExecution"},
		AdminGetWorkflowExecutionRawHistoryScope:    {operation: "GetWorkflowExecutionRawHistory"},
		AdminGetWorkflowExecutionRawHistoryV2Scope:  {operation: "GetWorkflowExecutionRawHistoryV2"},
		AdminGetReplicationMessagesScope:            {operation: "GetReplicationMessages"},
		AdminGetDomainReplicationMessagesScope:      {operation: "GetDomainReplicationMessages"},
		AdminGetDLQReplicationMessagesScope:         {operation: "AdminGetDLQReplicationMessages"},
		AdminReapplyEventsScope:                     {operation: "ReapplyEvents"},
		AdminRefreshWorkflowTasksScope:              {operation: "RefreshWorkflowTasks"},
		AdminResendReplicationTasksScope:            {operation: "ResendReplicationTasks"},
		AdminGetCrossClusterTasksScope:              {operation: "AdminGetCrossClusterTasks"},
		AdminRespondCrossClusterTasksCompletedScope: {operation: "AdminRespondCrossClusterTasksCompleted"},
		AdminGetDynamicConfigScope:                  {operation: "AdminGetDynamicConfig"},
		AdminUpdateDynamicConfigScope:               {operation: "AdminUpdateDynamicConfig"},
		AdminRestoreDynamicConfigScope:              {operation: "AdminRestoreDynamicConfig"},
		AdminListDynamicConfigScope:                 {operation: "AdminListDynamicConfig"},
		AdminGetOperationalDynamicConfigScope:       {operation: "AdminGetOperationalDynamicConfig"},
		AdminUpdateOperationalDynamicConfigScope:    {operation: "AdminUpdateOperationalDynamicConfig"},
		AdminRestoreOperationalDynamicConfigScope:   {operation: "AdminRestoreOperationalDynamicConfig"},
		AdminListOperationalDynamicConfigScope:      {operation: "AdminListOperationalDynamicConfig"},
		AdminDeleteWorkflowScope:                    {operation: "AdminDeleteWorkflow"},
		GetGlobalIsolationGroups:                    {operation: "GetGlobalIsolationGroups"},
		UpdateGlobalIsolationGroups:                 {operation: "UpdateGlobalIsolationGroups"},
		GetDomainIsolationGroups:                    {operation: "GetDomainIsolationGroups"},
		UpdateDomainIsolationGroups:                 {operation: "UpdateDomainIsolationGroups"},
		GetDomainAsyncWorkflowConfiguraton:          {operation: "GetDomainAsyncWorkflowConfiguraton"},
		UpdateDomainAsyncWorkflowConfiguraton:       {operation: "UpdateDomainAsyncWorkflowConfiguraton"},
		UpdateTaskListPartitionConfig:               {operation: "UpdateTaskListPartitionConfig"},

		FrontendRestartWorkflowExecutionScope:              {operation: "RestartWorkflowExecution"},
		FrontendStartWorkflowExecutionScope:                {operation: "StartWorkflowExecution"},
		FrontendStartWorkflowExecutionAsyncScope:           {operation: "StartWorkflowExecutionAsync"},
		FrontendPollForDecisionTaskScope:                   {operation: "PollForDecisionTask"},
		FrontendPollForActivityTaskScope:                   {operation: "PollForActivityTask"},
		FrontendRecordActivityTaskHeartbeatScope:           {operation: "RecordActivityTaskHeartbeat"},
		FrontendRecordActivityTaskHeartbeatByIDScope:       {operation: "RecordActivityTaskHeartbeatByID"},
		FrontendRespondDecisionTaskCompletedScope:          {operation: "RespondDecisionTaskCompleted"},
		FrontendRespondDecisionTaskFailedScope:             {operation: "RespondDecisionTaskFailed"},
		FrontendRespondQueryTaskCompletedScope:             {operation: "RespondQueryTaskCompleted"},
		FrontendRespondActivityTaskCompletedScope:          {operation: "RespondActivityTaskCompleted"},
		FrontendRespondActivityTaskFailedScope:             {operation: "RespondActivityTaskFailed"},
		FrontendRespondActivityTaskCanceledScope:           {operation: "RespondActivityTaskCanceled"},
		FrontendRespondActivityTaskCompletedByIDScope:      {operation: "RespondActivityTaskCompletedByID"},
		FrontendRespondActivityTaskFailedByIDScope:         {operation: "RespondActivityTaskFailedByID"},
		FrontendRespondActivityTaskCanceledByIDScope:       {operation: "RespondActivityTaskCanceledByID"},
		FrontendGetWorkflowExecutionHistoryScope:           {operation: "GetWorkflowExecutionHistory"},
		FrontendGetWorkflowExecutionRawHistoryScope:        {operation: "GetWorkflowExecutionRawHistory"},
		FrontendPollForWorklfowExecutionRawHistoryScope:    {operation: "PollForWorklfowExecutionRawHistory"},
		FrontendSignalWorkflowExecutionScope:               {operation: "SignalWorkflowExecution"},
		FrontendSignalWithStartWorkflowExecutionScope:      {operation: "SignalWithStartWorkflowExecution"},
		FrontendSignalWithStartWorkflowExecutionAsyncScope: {operation: "SignalWithStartWorkflowExecutionAsync"},
		FrontendTerminateWorkflowExecutionScope:            {operation: "TerminateWorkflowExecution"},
		FrontendResetWorkflowExecutionScope:                {operation: "ResetWorkflowExecution"},
		FrontendRequestCancelWorkflowExecutionScope:        {operation: "RequestCancelWorkflowExecution"},
		FrontendListArchivedWorkflowExecutionsScope:        {operation: "ListArchivedWorkflowExecutions"},
		FrontendListOpenWorkflowExecutionsScope:            {operation: "ListOpenWorkflowExecutions"},
		FrontendListClosedWorkflowExecutionsScope:          {operation: "ListClosedWorkflowExecutions"},
		FrontendListWorkflowExecutionsScope:                {operation: "ListWorkflowExecutions"},
		FrontendScanWorkflowExecutionsScope:                {operation: "ScanWorkflowExecutions"},
		FrontendCountWorkflowExecutionsScope:               {operation: "CountWorkflowExecutions"},
		FrontendRegisterDomainScope:                        {operation: "RegisterDomain"},
		FrontendDescribeDomainScope:                        {operation: "DescribeDomain"},
		FrontendListDomainsScope:                           {operation: "ListDomain"},
		FrontendUpdateDomainScope:                          {operation: "UpdateDomain"},
		FrontendDeleteDomainScope:                          {operation: "DeleteDomain"},
		FrontendDeprecateDomainScope:                       {operation: "DeprecateDomain"},
		FrontendFailoverDomainScope:                        {operation: "FailoverDomain"},
		FrontendListFailoverHistoryScope:                   {operation: "ListFailoverHistory"},
		FrontendQueryWorkflowScope:                         {operation: "QueryWorkflow"},
		FrontendDescribeWorkflowExecutionScope:             {operation: "DescribeWorkflowExecution"},
		FrontendDiagnoseWorkflowExecutionScope:             {operation: "DiagnoseWorkflowExecution"},
		FrontendDescribeWorkflowExecutionStatusScope:       {operation: "DescribeWorkflowExecutionStatus"},
		FrontendListTaskListPartitionsScope:                {operation: "FrontendListTaskListPartitions"},
		FrontendGetTaskListsByDomainScope:                  {operation: "FrontendGetTaskListsByDomain"},
		FrontendRefreshWorkflowTasksScope:                  {operation: "FrontendRefreshWorkflowTasks"},
		FrontendDescribeTaskListScope:                      {operation: "DescribeTaskList"},
		FrontendResetStickyTaskListScope:                   {operation: "ResetStickyTaskList"},
		FrontendCreateScheduleScope:                        {operation: "CreateSchedule"},
		FrontendDescribeScheduleScope:                      {operation: "DescribeSchedule"},
		FrontendUpdateScheduleScope:                        {operation: "UpdateSchedule"},
		FrontendDeleteScheduleScope:                        {operation: "DeleteSchedule"},
		FrontendPauseScheduleScope:                         {operation: "PauseSchedule"},
		FrontendUnpauseScheduleScope:                       {operation: "UnpauseSchedule"},
		FrontendBackfillScheduleScope:                      {operation: "BackfillSchedule"},
		FrontendListSchedulesScope:                         {operation: "ListSchedules"},
		FrontendCreateSemaphoreScope:                       {operation: "CreateSemaphore"},
		FrontendStartBatchOperationScope:                   {operation: "StartBatchOperation"},
		FrontendDescribeBatchOperationScope:                {operation: "DescribeBatchOperation"},
		FrontendListBatchOperationsScope:                   {operation: "ListBatchOperations"},
		FrontendStopBatchOperationScope:                    {operation: "StopBatchOperation"},
		FrontendUpdateBatchOperationScope:                  {operation: "UpdateBatchOperation"},
		FrontendExportWorkflowExecutionScope:               {operation: "ExportWorkflowExecution"},
		FrontendImportWorkflowExecutionScope:               {operation: "ImportWorkflowExecution"},
		FrontendCompleteImportWorkflowExecutionScope:       {operation: "CompleteImportWorkflowExecution"},
		FrontendGetSearchAttributesScope:                   {operation: "GetSearchAttributes"},
		FrontendGetClusterInfoScope:                        {operation: "GetClusterInfo"},
	},
	// History Scope Names
	History: {
		HistoryStartWorkflowExecutionScope:                              {operation: "StartWorkflowExecution"},
		HistoryRecordActivityTaskHeartbeatScope:                         {operation: "RecordActivityTaskHeartbeat"},
		HistoryRespondDecisionTaskCompletedScope:                        {operation: "RespondDecisionTaskCompleted"},
		HistoryRespondDecisionTaskFailedScope:                           {operation: "RespondDecisionTaskFailed"},
		HistoryRespondActivityTaskCompletedScope:                        {operation: "RespondActivityTaskCompleted"},
		HistoryRespondActivityTaskFailedScope:                           {operation: "RespondActivityTaskFailed"},
		HistoryRespondActivityTaskCanceledScope:                         {operation: "RespondActivityTaskCanceled"},
		HistoryResetQueueScope:                                          {operation: "ResetQueue"},
		HistoryDescribeQueueScope:                                       {operation: "DescribeQueue"},
		HistoryDescribeMutabelStateScope:                                {operation: "DescribeMutableState"},
		HistoryGetMutableStateScope:                                     {operation: "GetMutableState"},
		HistoryPollMutableStateScope:                                    {operation: "PollMutableState"},
		HistoryResetStickyTaskListScope:                                 {operation: "ResetStickyTaskListScope"},
		HistoryDescribeWorkflowExecutionScope:                           {operation: "DescribeWorkflowExecution"},
		HistoryRecordDecisionTaskStartedScope:                           {operation: "RecordDecisionTaskStarted"},
		HistoryRecordActivityTaskStartedScope:                           {operation: "RecordActivityTaskStarted"},
		HistorySignalWorkflowExecutionScope:                             {operation: "SignalWorkflowExecution"},
		HistorySignalWithStartWorkflowExecutionScope:                    {operation: "SignalWithStartWorkflowExecution"},
		HistoryRemoveSignalMutableStateScope:                            {operation: "RemoveSignalMutableState"},
		HistoryTerminateWorkflowExecutionScope:                          {operation: "TerminateWorkflowExecution"},
		HistoryImportWorkflowExecutionScope:                             {operation: "ImportWorkflowExecution"},
		HistoryResetWorkflowExecutionScope:                              {operation: "ResetWorkflowExecution"},
		HistoryQueryWorkflowScope:                                       {operation: "QueryWorkflow"},
		HistoryProcessDeleteHistoryEventScope:                           {operation: "ProcessDeleteHistoryEvent"},
		HistoryScheduleDecisionTaskScope:                                {operation: "ScheduleDecisionTask"},
		HistoryRecordChildExecutionCompletedScope:                       {operation: "RecordChildExecutionCompleted"},
		HistoryRecordSemaphoreAcquiredScope:                             {operation: "RecordSemaphoreAcquired"},
		HistoryRequestCancelWorkflowExecutionScope:                      {operation: "RequestCancelWorkflowExecution"},
		HistoryReplicateEventsScope:                                     {operation: "ReplicateEvents"},
		HistoryReplicateRawEventsScope:                                  {operation: "ReplicateRawEvents"},
		HistoryReplicateEventsV2Scope:                                   {operation: "ReplicateEventsV2"},
		HistorySyncShardStatusScope:                                     {operation: "SyncShardStatus"},
		HistorySyncActivityScope:                                        {operation: "SyncActivity"},
		HistoryReplicateWorkflowPreparingEndedScope:                     {operation: "ReplicateWorkflowPreparingEnded"},
		HistoryCompleteImportWorkflowExecutionScope:                     {operation: "CompleteImportWorkflowExecution"},
		HistoryDescribeMutableStateScope:                                {operation: "DescribeMutableState"},
		HistoryGetReplicationMessagesScope:                              {operation: "GetReplicationMessages"},
		HistoryGetDLQReplicationMessagesScope:                           {operation: "GetDLQReplicationMessages"},
		HistoryCountDLQMessagesScope:                                    {operation: "CountDLQMessages"},
		HistoryReadDLQMessagesScope:                                     {operation: "ReadDLQMessages"},
		HistoryPurgeDLQMessagesScope:                                    {operation: "PurgeDLQMessages"},
		HistoryMergeDLQMessagesScope:                                    {operation: "MergeDLQMessages"},
		HistoryShardControllerScope:                                     {operation: "ShardController"},
		HistoryReapplyEventsScope:                                       {operation: "EventReapplication"},
		HistoryRefreshWorkflowTasksScope:                                {operation: "RefreshWorkflowTasks"},
		HistoryNotifyFailoverMarkersScope:                               {operation: "NotifyFailoverMarkers"},
		HistoryGetCrossClusterTasksScope:                                {operation: "GetCrossClusterTasks"},
		HistoryRespondCrossClusterTasksCompletedScope:                   {operation: "RespondCrossClusterTasksCompleted"},
		HistoryGetFailoverInfoScope:                                     {operation: "GetFailoverInfo"},
		HistoryRatelimitUpdateScope:                                     {operation: "RatelimitUpdate"},
		HistoryEnqueueAsyncWorkflowMessageScope:                         {operation: "EnqueueAsyncWorkflowMessage"},
		TaskPriorityAssignerScope:                                       {operation: "TaskPriorityAssigner"},
		TransferQueueProcessorScope:                                     {operation: "TransferQueueProcessor"},
		TransferQueueProcessorV2Scope:                                   {operation: "TransferQueueProcessorV2"},
		TransferActiveQueueProcessorScope:                               {operation: "TransferActiveQueueProcessor"},
		TransferStandbyQueueProcessorScope:                              {operation: "TransferStandbyQueueProcessor"},
		TransferActiveTaskActivityScope:                                 {operation: "TransferActiveTaskActivity"},
		TransferActiveTaskDecisionScope:                                 {operation: "TransferActiveTaskDecision"},
		TransferActiveTaskCloseExecutionScope:                           {operation: "TransferActiveTaskCloseExecution"},
		TransferActiveTaskCancelExecutionScope:                          {operation: "TransferActiveTaskCancelExecution"},
		TransferActiveTaskSignalExecutionScope:                          {operation: "TransferActiveTaskSignalExecution"},
		TransferActiveTaskStartChildExecutionScope:                      {operation: "TransferActiveTaskStartChildExecution"},
		TransferActiveTaskRecordWorkflowStartedScope:                    {operation: "TransferActiveTaskRecordWorkflowStarted"},
		TransferActiveTaskResetWorkflowScope:                            {operation: "TransferActiveTaskResetWorkflow"},
		TransferActiveTaskUpsertWorkflowSearchAttributesScope:           {operation: "TransferActiveTaskUpsertWorkflowSearchAttributes"},
		TransferActiveTaskRecordWorkflowClosedScope:                     {operation: "TransferActiveTaskRecordWorkflowClosed"},
		TransferActiveTaskRecordChildExecutionCompletedScope:            {operation: "TransferActiveTaskRecordChildExecutionCompleted"},
		TransferActiveTaskApplyParentClosePolicyScope:                   {operation: "TransferActiveTaskApplyParentClosePolicy"},
		TransferActiveTaskAcquireSemaphoreScope:                         {operation: "TransferActiveTaskAcquireSemaphore"},
		TransferActiveTaskReleaseSemaphoreScope:                         {operation: "TransferActiveTaskReleaseSemaphore"},
		TransferStandbyTaskActivityScope:                                {operation: "TransferStandbyTaskActivity"},
		TransferStandbyTaskDecisionScope:                                {operation: "TransferStandbyTaskDecision"},
		TransferStandbyTaskCloseExecutionScope:                          {operation: "TransferStandbyTaskCloseExecution"},
		TransferStandbyTaskCancelExecutionScope:                         {operation: "TransferStandbyTaskCancelExecution"},
		TransferStandbyTaskSignalExecutionScope:                         {operation: "TransferStandbyTaskSignalExecution"},
		TransferStandbyTaskStartChildExecutionScope:                     {operation: "TransferStandbyTaskStartChildExecution"},
		TransferStandbyTaskRecordWorkflowStartedScope:                   {operation: "TransferStandbyTaskRecordWorkflowStarted"},
		TransferStandbyTaskResetWorkflowScope:                           {operation: "TransferStandbyTaskResetWorkflow"},
		TransferStandbyTaskUpsertWorkflowSearchAttributesScope:          {operation: "TransferStandbyTaskUpsertWorkflowSearchAttributes"},
		TransferStandbyTaskRecordWorkflowClosedScope:                    {operation: "TransferStandbyTaskRecordWorkflowClosed"},
		TransferStandbyTaskRecordChildExecutionCompletedScope:           {operation: "TransferStandbyTaskRecordChildExecutionCompleted"},
		TransferStandbyTaskApplyParentClosePolicyScope:                  {operation: "TransferStandbyTaskApplyParentClosePolicy"},
		TransferStandbyTaskAcquireSemaphoreScope:                        {operation: "TransferStandbyTaskAcquireSemaphore"},
		TransferStandbyTaskReleaseSemaphoreScope:                        {operation: "TransferStandbyTaskReleaseSemaphore"},
		TimerQueueProcessorScope:                                        {operation: "TimerQueueProcessor"},
		TimerQueueProcessorV2Scope:                                      {operation: "TimerQueueProcessorV2"},
		TimerActiveQueueProcessorScope:                                  {operation: "TimerActiveQueueProcessor"},
		TimerStandbyQueueProcessorScope:                                 {operation: "TimerStandbyQueueProcessor"},
		TimerActiveTaskActivityTimeoutScope:                             {operation: "TimerActiveTaskActivityTimeout"},
		TimerActiveTaskDecisionTimeoutScope:                             {operation: "TimerActiveTaskDecisionTimeout"},
		TimerActiveTaskUserTimerScope:                                   {operation: "TimerActiveTaskUserTimer"},
		TimerActiveTaskWorkflowTimeoutScope:                             {operation: "TimerActiveTaskWorkflowTimeout"},
		TimerActiveTaskActivityRetryTimerScope:                          {operation: "TimerActiveTaskActivityRetryTimer"},
		TimerActiveTaskWorkflowBackoffTimerScope:                        {operation: "TimerActiveTaskWorkflowBackoffTimer"},
		TimerActiveTaskSemaphoreAcquireTimeoutScope:                     {operation: "TimerActiveTaskSemaphoreAcquireTimeout"},
		TimerActiveTaskDeleteHistoryEventScope:                          {operation: "TimerActiveTaskDeleteHistoryEvent"},
		TimerStandbyTaskActivityTimeoutScope:                            {operation: "TimerStandbyTaskActivityTimeout"},
		TimerStandbyTaskDecisionTimeoutScope:                            {operation: "TimerStandbyTaskDecisionTimeout"},
		TimerStandbyTaskUserTimerScope:                                  {operation: "TimerStandbyTaskUserTimer"},
		TimerStandbyTaskWorkflowTimeoutScope:                            {operation: "TimerStandbyTaskWorkflowTimeout"},
		TimerStandbyTaskActivityRetryTimerScope:                         {operation: "TimerStandbyTaskActivityRetryTimer"},
		TimerStandbyTaskWorkflowBackoffTimerScope:                       {operation: "TimerStandbyTaskWorkflowBackoffTimer"},
		TimerStandbyTaskSemaphoreAcquireTimeoutScope:                    {operation: "TimerStandbyTaskSemaphoreAcquireTimeout"},
		TimerStandbyTaskDeleteHistoryEventScope:                         {operation: "TimerStandbyTaskDeleteHistoryEvent"},
		CrossClusterQueueProcessorScope:                                 {operation: "CrossClusterQueueProcessor"},
		CrossClusterTaskProcessorScope:                                  {operation: "CrossClusterTaskProcessor"},
		CrossClusterTaskFetcherScope:                                    {operation: "CrossClusterTaskFetcher"},
		CrossClusterSourceTaskStartChildExecutionScope:                  {operation: "CrossClusterSourceTaskStartChildExecution"},
		CrossClusterSourceTaskCancelExecutionScope:                      {operation: "CrossClusterSourceTaskCancelExecution"},
		CrossClusterSourceTaskSignalExecutionScope:                      {operation: "CrossClusterSourceTaskSignalExecution"},
		CrossClusterSourceTaskRecordChildWorkflowExecutionCompleteScope: {operation: "CrossClusterSourceTaskTypeRecordChildWorkflowExecutionComplete"},
		CrossClusterSourceTaskApplyParentClosePolicyScope:               {operation: "CrossClusterSourceTaskTypeApplyParentClosePolicy"},
		CrossClusterTargetTaskStartChildExecutionScope:                  {operation: "CrossClusterTargetTaskStartChildExecution"},
		CrossClusterTargetTaskCancelExecutionScope:                      {operation: "CrossClusterTargetTaskCancelExecution"},
		CrossClusterTargetTaskSignalExecutionScope:                      {operation: "CrossClusterTargetTaskSignalExecution"},
		CrossClusterTargetTaskRecordChildWorkflowExecutionCompleteScope: {operation: "CrossClusterTargetTaskTypeRecordChildWorkflowExecutionComplete"},
		CrossClusterTargetTaskApplyParentClosePolicyScope:               {operation: "CrossClusterTargetTaskTypeApplyParentClosePolicy"},
		HistoryEventNotificationScope:                                   {operation: "HistoryEventNotification"},
		ReplicatorQueueProcessorScope:                                   {operation: "ReplicatorQueueProcessor"},
		ReplicatorCacheManagerScope:                                     {operation: "ReplicatorCacheManager"},
		ReplicatorTaskHistoryScope:                                      {operation: "ReplicatorTaskHistory"},
		ReplicatorTaskSyncActivityScope:                                 {operation: "ReplicatorTaskSyncActivity"},
		ReplicateHistoryEventsScope:                                     {operation: "ReplicateHistoryEvents"},
		ReplicationMetricEmitterScope:                                   {operation: "ReplicationMetricEmitter"},
		ShardInfoScope:                                                  {operation: "ShardInfo"},
		WorkflowContextScope:                                            {operation: "WorkflowContext"},
		HistoryCacheGetAndCreateScope:                                   {operation: "HistoryCacheGetAndCreate", tags: map[string]string{CacheTypeTagName: MutableStateCacheTypeTagValue}},
		HistoryCacheGetOrCreateScope:                                    {operation: "HistoryCacheGetOrCreate", tags: map[string]string{CacheTypeTagName: MutableStateCacheTypeTagValue}},
		HistoryCacheGetOrCreateCurrentScope:                             {operation: "HistoryCacheGetOrCreateCurrent", tags: map[string]string{CacheTypeTagName: MutableStateCacheTypeTagValue}},
		HistoryCacheGetCurrentExecutionScope:                            {operation: "HistoryCacheGetCurrentExecution", tags: map[string]string{CacheTypeTagName: MutableStateCacheTypeTagValue}},
		EventsCacheGetEventScope:                                        {operation: "EventsCacheGetEvent", tags: map[string]string{CacheTypeTagName: EventsCacheTypeTagValue}},
		EventsCachePutEventScope:                                        {operation: "EventsCachePutEvent", tags: map[string]string{CacheTypeTagName: EventsCacheTypeTagValue}},
		EventsCacheGetFromStoreScope:                                    {operation: "EventsCacheGetFromStore", tags: map[string]string{CacheTypeTagName: EventsCacheTypeTagValue}},
		ExecutionSizeStatsScope:                                         {operation: "ExecutionStats", tags: map[string]string{StatsTypeTagName: SizeStatsTypeTagValue}},
		ExecutionCountStatsScope:                                        {operation: "ExecutionStats", tags: map[string]string{StatsTypeTagName: CountStatsTypeTagValue}},
		SessionSizeStatsScope:                                           {operation: "SessionStats", tags: map[string]string{StatsTypeTagName: SizeStatsTypeTagValue}},
		SessionCountStatsScope:                                          {operation: "SessionStats", tags: map[string]string{StatsTypeTagName: CountStatsTypeTagValue}},
		WorkflowCompletionStatsScope:                                    {operation: "CompletionStats", tags: map[string]string{StatsTypeTagName: CountStatsTypeTagValue}},
		ArchiverClientScope:                                             {operation: "ArchiverClient"},
		ReplicationTaskFetcherScope:                                     {operation: "ReplicationTaskFetcher"},
		ReplicationTaskCleanupScope:                                     {operation: "ReplicationTaskCleanup"},
		ReplicationDLQStatsScope:                                        {operation: "ReplicationDLQStats"},
		FailoverMarkerScope:                                             {operation: "FailoverMarker"},
		HistoryReplicationV2TaskScope:                                   {operation: "HistoryReplicationV2Task"},
		SyncActivityTaskScope:                                           {operation: "SyncActivityTask"},
		WorkflowPreparingEndedTaskScope:                                 {operation: "WorkflowPreparingEndedTask"},
		LargeExecutionSizeShardScope:                                    {operation: "LargeExecutionSizeShard"},
		LargeExecutionCountShardScope:                                   {operation: "LargeExecutionCountShard"},
		LargeExecutionBlobShardScope:                                    {operation: "LargeExecutionBlobShard"},
		HistoryExecutionCacheScope:                                      {operation: "HistoryExecutionCache"},
		HistoryWorkflowCacheScope:                                       {operation: "HistoryWorkflowCache"},
		HistoryFlushBufferedEventsScope:                                 {operation: "HistoryFlushBufferedEvents"},
		HistoryTaskSchedulerMigrationScope:                              {operation: "HistoryTaskSchedulerMigration"},
		WorkflowCorruptionRepairScope:                                   {operation: "WorkflowCorruptionRepair"},
		HistoryTaskDLQProcessorScope:                                    {operation: "HistoryTaskDLQProcessor"},
		AsyncWorkflowQueueConsumerScope:                                 {operation: "AsyncWorkflowQueueConsumer"},
		AsyncWorkflowQueueGCScope:                                       {operation: "AsyncWorkflowQueueGC"},
		VisibilityQueueProcessorV2Scope:                                 {operation: "VisibilityQueueProcessorV2"},
		VisibilityTaskRecordWorkflowStartedScope:                        {operation: "VisibilityTaskRecordWorkflowStarted"},
		VisibilityTaskUpsertWorkflowSearchAttributesScope:               {operation: "VisibilityTaskUpsertWorkflowSearchAttributes"},
		VisibilityTaskRecordWorkflowClosedScope:                         {operation: "VisibilityTaskRecordWorkflowClosed"},
	},
	// Matching Scope Names
	Matching: {
		MatchingPollForDecisionTaskScope:            {operation: "PollForDecisionTask"},
		MatchingPollForActivityTaskScope:            {operation: "PollForActivityTask"},
		MatchingAddActivityTaskScope:                {operation: "AddActivityTask"},
		MatchingAddDecisionTaskScope:                {operation: "AddDecisionTask"},
		MatchingAddTaskScope:                        {operation: "AddTask"},
		MatchingTaskListMgrScope:                    {operation: "TaskListMgr"},
		MatchingAdaptiveScalerScope:                 {operation: "adaptivescaler"},
		MatchingQueryWorkflowScope:                  {operation: "QueryWorkflow"},
		MatchingRespondQueryTaskCompletedScope:      {operation: "RespondQueryTaskCompleted"},
		MatchingCancelOutstandingPollScope:          {operation: "CancelOutstandingPoll"},
		MatchingDescribeTaskListScope:               {operation: "DescribeTaskList"},
		MatchingListTaskListPartitionsScope:         {operation: "ListTaskListPartitions"},
		MatchingGetTaskListsByDomainScope:           {operation: "GetTaskListsByDomain"},
		MatchingUpdateTaskListPartitionConfigScope:  {operation: "UpdateTaskListPartitionConfig"},
		MatchingRefreshTaskListPartitionConfigScope: {operation: "RefreshTaskListPartitionConfig"},
		MatchingAcquireSemaphoreScope:               {operation: "AcquireSemaphore"},
		MatchingReleaseSemaphoreScope:               {operation: "ReleaseSemaphore"},
		MatchingGetSemaphoreTokenByOwnerScope:       {operation: "GetSemaphoreTokenByOwner"},
	},
	// Worker Scope Names
	Worker: {
		ReplicatorScope:                        {operation: "Replicator"},
		DomainReplicationTaskScope:             {operation: "DomainReplicationTask"},
		ESProcessorScope:                       {operation: "ESProcessor"},
		IndexProcessorScope:                    {operation: "IndexProcessor"},
		ArchiverDeleteHistoryActivityScope:     {operation: "ArchiverDeleteHistoryActivity"},
		ArchiverUploadHistoryActivityScope:     {operation: "ArchiverUploadHistoryActivity"},
		ArchiverArchiveVisibilityActivityScope: {operation: "ArchiverArchiveVisibilityActivity"},
		ArchiverScope:                          {operation: "Archiver"},
		ArchiverPumpScope:                      {operation: "ArchiverPump"},
		ArchiverArchivalWorkflowScope:          {operation: "ArchiverArchivalWorkflow"},
		TaskListScavengerScope:                 {operation: "tasklistscavenger"},
		ExecutionsScannerScope:                 {operation: "ExecutionsScanner"},
		ShardScannerScope:                      {operation: "ShardScanner"},
		CheckDataCorruptionWorkflowScope:       {operation: "CheckDataCorruptionWorkflow"},
		ExecutionsFixerScope:                   {operation: "ExecutionsFixer"},
		HistoryScavengerScope:                  {operation: "historyscavenger"},
		BatcherScope:                           {operation: "batcher"},
		ParentClosePolicyProcessorScope:        {operation: "ParentClosePolicyProcessor"},
		ESAnalyzerScope:                        {operation: "ESAnalyzer"},
		AsyncWorkflowConsumerScope:             {operation: "AsyncWorkflowConsumer"},
		DiagnosticsWorkflowScope:               {operation: "DiagnosticsWorkflow"},
		SchedulerWorkerScope:                   {operation: "SchedulerWorker"},
		SchedulerActivityScope:                 {operation: "SchedulerActivity"},
	},
}

// Common Metrics enum
const (
	CadenceRequests MetricIdx = iota
	CadenceFailures
	CadenceLatency
	CadenceLatencyHistogram
	CadenceErrBadRequestCounter
	CadenceErrDomainNotActiveCounter
	CadenceErrServiceBusyCounter
	CadenceErrEntityNotExistsCounter
	CadenceErrWorkflowExecutionAlreadyCompletedCounter
	CadenceErrExecutionAlreadyStartedCounter
	CadenceErrDomainAlreadyExistsCounter
	CadenceErrCancellationAlreadyRequestedCounter
	CadenceErrQueryFailedCounter
	CadenceErrLimitExceededCounter
	CadenceErrContextTimeoutCounter
	CadenceErrGRPCConnectionClosingCounter
	CadenceErrServiceUnavailableCounter
	CadenceErrRetryTaskCounter
	CadenceErrBadBinaryCounter
	CadenceErrClientVersionNotSupportedCounter
	CadenceErrIncompleteHistoryCounter
	CadenceErrNonDeterministicCounter
	CadenceErrUnauthorizedCounter
	CadenceErrAuthorizeFailedCounter
	CadenceRequestsWithoutCallerType
	CadenceErrRemoteSyncMatchFailedCounter
	CadenceErrDomainNameExceededWarnLimit
	CadenceErrIdentityExceededWarnLimit
	CadenceErrWorkflowIDExceededWarnLimit
	CadenceErrSignalNameExceededWarnLimit
	CadenceErrWorkflowTypeExceededWarnLimit
	CadenceErrRequestIDExceededWarnLimit
	CadenceErrTaskListNameExceededWarnLimit
	CadenceErrActivityIDExceededWarnLimit
	CadenceErrActivityTypeExceededWarnLimit
	CadenceErrMarkerNameExceededWarnLimit
	CadenceErrTimerIDExceededWarnLimit
	CadenceErrSemaphoreNameExceededWarnLimit
	PersistenceRequests
	PersistenceFailures
	PersistenceLatency
	PersistenceLatencyHistogram
	// Deprecated: replaced with PersistenceLatencyHistogram, kept for backwards compatibility.
	PersistenceLatencyManualHistogram
	PersistenceLatencyHistogramPerHost
	PersistenceErrShardExistsCounter
	PersistenceErrShardOwnershipLostCounter
	PersistenceErrConditionFailedCounter
	PersistenceErrCurrentWorkflowConditionFailedCounter
	PersistenceErrTimeoutCounter
	PersistenceErrBusyCounter
	PersistenceErrEntityNotExistsCounter
	PersistenceErrExecutionAlreadyStartedCounter
	PersistenceErrDomainAlreadyExistsCounter
	PersistenceErrBadRequestCounter
	PersistenceErrDuplicateRequestCounter
	PersistenceErrDBUnavailableCounter
	PersistenceSampledCounter
	PersistenceEmptyResponseCounter
	PersistenceResponseRowSize
	PersistenceResponsePayloadSize

	PersistenceRequestsPerDomain
	PersistenceRequestsPerShard
	PersistenceFailuresPerDomain
	PersistenceLatencyPerDomain
	PersistenceLatencyPerDomainHistogram
	PersistenceLatencyPerShard
	PersistenceLatencyPerShardHistogram
	PersistenceErrShardExistsCounterPerDomain
	PersistenceErrShardOwnershipLostCounterPerDomain
	PersistenceErrConditionFailedCounterPerDomain
	PersistenceErrCurrentWorkflowConditionFailedCounterPerDomain
	PersistenceErrTimeoutCounterPerDomain
	PersistenceErrBusyCounterPerDomain
	PersistenceErrEntityNotExistsCounterPerDomain
	PersistenceErrExecutionAlreadyStartedCounterPerDomain
	PersistenceErrDomainAlreadyExistsCounterPerDomain
	PersistenceErrBadRequestCounterPerDomain
	PersistenceErrDuplicateRequestCounterPerDomain
	PersistenceErrDBUnavailableCounterPerDomain
	PersistenceSampledCounterPerDomain
	PersistenceEmptyResponseCounterPerDomain

	NoSQLShardStoreReadFromOriginalColumnCounter
	NoSQLShardStoreReadFromDataBlobCounter

	CadenceClientRequests
	CadenceClientFailures
	CadenceClientLatency
	CadenceClientLatencyHistogram

	CadenceTasklistRequests

	CadenceDcRedirectionClientRequests
	CadenceDcRedirectionClientFailures
	CadenceDcRedirectionClientLatency
	CadenceDcRedirectionClientLatencyHistogram

	CadenceAuthorizationLatency
	CadenceAuthorizationLatencyHistogram

	DomainCachePrepareCallbacksLatency
	DomainCachePrepareCallbacksLatencyHistogram
	DomainCacheCallbacksLatency
	DomainCacheCallbacksLatencyHistogram
	DomainCacheCallbacksCount

	HistorySize
	HistorySizeHistogram
	HistoryCount
	HistoryCountHistogram
	EventBlobSize
	EventBlobSizeHistogram

	EventBlobSizeExceedLimit
	HistorySizeExceedLimit

	DecisionResultCount
	DecisionResultCountHistogram

	ArchivalConfigFailures
	ActiveClusterGauge

	ElasticsearchRequests
	ElasticsearchFailures
	ElasticsearchLatency
	ElasticsearchLatencyHistogram
	ElasticsearchErrBadRequestCounter
	ElasticsearchErrBusyCounter
	ElasticsearchRequestsPerDomain
	ElasticsearchFailuresPerDomain
	ElasticsearchLatencyPerDomain
	ElasticsearchLatencyPerDomainHistogram
	ElasticsearchErrBadRequestCounterPerDomain
	ElasticsearchErrBusyCounterPerDomain

	PinotRequests
	PinotFailures
	PinotLatency
	PinotLatencyHistogram
	PinotErrBadRequestCounter
	PinotErrBusyCounter
	PinotRequestsPerDomain
	PinotFailuresPerDomain
	PinotLatencyPerDomain
	PinotLatencyPerDomainHistogram
	PinotErrBadRequestCounterPerDomain
	PinotErrBusyCounterPerDomain

	SequentialTaskSubmitRequest
	SequentialTaskSubmitRequestTaskQueueExist
	SequentialTaskSubmitRequestTaskQueueMissing
	SequentialTaskSubmitLatency
	SequentialTaskSubmitLatencyHistogram
	SequentialTaskQueueSize
	SequentialTaskQueueSizeHistogram
	SequentialTaskQueueProcessingLatency
	SequentialTaskQueueProcessingLatencyHistogram
	SequentialTaskTaskProcessingLatency
	SequentialTaskTaskProcessingLatencyHistogram

	ParallelTaskSubmitRequest
	ParallelTaskSubmitLatency
	ParallelTaskSubmitLatencyHistogram
	ParallelTaskTaskProcessingLatency
	ParallelTaskTaskProcessingLatencyHistogram

	PriorityTaskSubmitRequest
	PriorityTaskSubmitLatency
	PriorityTaskSubmitLatencyHistogram

	KafkaConsumerMessageIn
	KafkaConsumerMessageAck
	KafkaConsumerMessageNack
	KafkaConsumerMessageNackDlqErr
	KafkaConsumerSessionStart

	DescribeWorkflowStatusCount
	DescribeWorkflowStatusError

	GracefulFailoverLatency
	GracefulFailoverLatencyHistogram
	GracefulFailoverFailure
	GracefulFailoverInitiationSuccess
	GracefulFailoverInitiationFailure

	HistoryArchiverArchiveNonRetryableErrorCount
	HistoryArchiverArchiveTransientErrorCount
	HistoryArchiverArchiveSuccessCount
	HistoryArchiverHistoryMutatedCount
	HistoryArchiverTotalUploadSize
	HistoryArchiverTotalUploadSizeHistogram
	HistoryArchiverHistorySize
	HistoryArchiverHistorySizeHistogram
	HistoryArchiverDuplicateArchivalsCount

	// The following metrics are only used by internal history archiver implemention.
	// TODO: move them to internal repo once cadence plugin model is in place.
	HistoryArchiverBlobExistsCount
	HistoryArchiverBlobSize
	HistoryArchiverBlobSizeHistogram
	HistoryArchiverRunningDeterministicConstructionCheckCount
	HistoryArchiverDeterministicConstructionCheckFailedCount
	HistoryArchiverRunningBlobIntegrityCheckCount
	HistoryArchiverBlobIntegrityCheckFailedCount

	VisibilityArchiverArchiveNonRetryableErrorCount
	VisibilityArchiverArchiveTransientErrorCount
	VisibilityArchiveSuccessCount

	MatchingClientForwardedCounter
	MatchingClientInvalidTaskListName

	// common metrics that are emitted per task list
	CadenceRequestsPerTaskList
	CadenceRequestsPerTaskListWithoutRollup
	CadenceFailuresPerTaskList
	CadenceLatencyPerTaskList
	CadenceLatencyPerTaskListHistogram
	CadenceErrBadRequestPerTaskListCounter
	CadenceErrDomainNotActivePerTaskListCounter
	CadenceErrServiceBusyPerTaskListCounter
	CadenceErrEntityNotExistsPerTaskListCounter
	CadenceErrExecutionAlreadyStartedPerTaskListCounter
	CadenceErrDomainAlreadyExistsPerTaskListCounter
	CadenceErrCancellationAlreadyRequestedPerTaskListCounter
	CadenceErrQueryFailedPerTaskListCounter
	CadenceErrLimitExceededPerTaskListCounter
	CadenceErrContextTimeoutPerTaskListCounter
	CadenceErrRetryTaskPerTaskListCounter
	CadenceErrBadBinaryPerTaskListCounter
	CadenceErrClientVersionNotSupportedPerTaskListCounter
	CadenceErrIncompleteHistoryPerTaskListCounter
	CadenceErrNonDeterministicPerTaskListCounter
	CadenceErrUnauthorizedPerTaskListCounter
	CadenceErrAuthorizeFailedPerTaskListCounter
	CadenceErrRemoteSyncMatchFailedPerTaskListCounter
	CadenceErrStickyWorkerUnavailablePerTaskListCounter
	CadenceErrReadOnlyPartitionPerTaskListCounter
	CadenceErrTaskListNotOwnedByHostPerTaskListCounter

	// common metrics that are emitted per semaphore
	CadenceErrSemaphoreNotOwnedByHostCounter
	CadenceErrSemaphoreContextTimeoutCounter

	CadenceShardSuccessGauge
	CadenceShardFailureGauge

	DomainReplicationQueueSizeGauge
	DomainReplicationQueueSizeErrorCount
	DomainCacheUpdateLatency

	ParentClosePolicyProcessorSuccess
	ParentClosePolicyProcessorFailures

	ValidatedWorkflowCount

	HashringViewIdentifier

	AsyncRequestPayloadSize
	AsyncRequestPayloadSizeHistogram
	AsyncRequestMissingRequestID

	// limiter-side metrics
	GlobalRatelimiterStartupUsageHistogram
	GlobalRatelimiterFailingUsageHistogram
	GlobalRatelimiterGlobalUsageHistogram
	GlobalRatelimiterUpdateLatency          // time spent performing all Update requests, per batch attempt. ideally well below update interval.
	GlobalRatelimiterUpdateLatencyHistogram // histogram version
	GlobalRatelimiterAllowedRequestsCount   // per key/type usage
	GlobalRatelimiterRejectedRequestsCount  // per key/type usage
	GlobalRatelimiterQuota                  // per-global-key quota information, emitted when a key is in us

	// aggregator-side metrics
	GlobalRatelimiterInitialized
	GlobalRatelimiterReinitialized
	GlobalRatelimiterUpdated
	GlobalRatelimiterDecayed
	GlobalRatelimiterLimitsQueried
	GlobalRatelimiterHostLimitsQueried
	GlobalRatelimiterRemovedLimits
	GlobalRatelimiterRemovedHostLimits

	// p2p rpc metrics
	P2PPeersCount
	P2PPeerAdded
	P2PPeerRemoved
	// task list partition config metrics
	TaskListPartitionConfigVersionGauge
	TaskListPartitionConfigNumReadGauge
	TaskListPartitionConfigNumWriteGauge

	// shard manager onboarding metrics
	PercentageOnboardedToShardManagerGauge
	ShardDistributorResolverLookups

	// base cache metrics
	BaseCacheByteSize
	BaseCacheByteSizeLimitGauge
	BaseCacheHit
	BaseCacheMiss
	BaseCacheCount
	BaseCacheCountLimitGauge
	BaseCacheFullCounter
	BaseCacheEvictCounter

	// active cluster manager metrics
	ActiveClusterManagerLookupRequestCount
	ActiveClusterManagerLookupSuccessCount
	ActiveClusterManagerLookupFailureCount
	ActiveClusterManagerLookupLatency

	// cluster forwarding policy metrics
	ClusterForwardingPolicyRequests

	// cluster metadata metrics
	ClusterMetadataFailureToResolveCounter
	ClusterMetadataGettingMinFailoverVersionCounter
	ClusterMetadataGettingFailoverVersionCounter
	ClusterMetadataResolvingFailoverVersionCounter
	ClusterMetadataResolvingMinFailoverVersionCounter

	RingResolverError

	// WorkflowQueryAgeDays records the age in days of queried closed workflow executions as a histogram.
	WorkflowQueryAgeDays

	// Budget manager metrics
	BudgetManagerCapacityBytes
	BudgetManagerCapacityCount
	BudgetManagerUsedBytes
	BudgetManagerUsedCount
	BudgetManagerSoftThreshold
	BudgetManagerActiveCacheCount
	BudgetManagerHardCapExceeded
	BudgetManagerSoftCapExceeded

	WeightedChannelPoolSizeGauge

	NumCommonMetrics // Needs to be last on this list for iota numbering
)

// History Metrics enum
const (
	TaskRequests = iota + NumCommonMetrics
	TaskLatency
	TaskLatencyHistogram
	TaskFailures
	TaskDiscarded
	TaskAttemptTimer
	TaskAttemptCountsHistogram
	TaskStandbyRetryCounter
	TaskNotActiveCounter
	TaskLimitExceededCounter
	TaskBatchCompleteCounter
	TaskBatchCompleteFailure
	TaskProcessingLatency
	TaskProcessingLatencyHistogram
	TaskQueueLatency
	TaskQueueLatencyHistogram
	ScheduleToStartHistoryQueueLatencyPerTaskList
	ScheduleToStartHistoryQueueLatencyPerTaskListHistogram
	TaskRequestsOldScheduler
	TaskRequestsNewScheduler
	PendingTaskGauge
	ReschedulerTaskCountGauge
	NewHistoryTaskCounter

	TaskRequestsPerDomain
	TaskLatencyPerDomain
	TaskLatencyPerDomainHistogram
	TaskFailuresPerDomain
	TaskWorkflowBusyPerDomain
	TaskDiscardedPerDomain
	TaskUnsupportedPerDomain
	TaskAttemptTimerPerDomain
	TaskAttemptPerDomainCountsHistogram
	TaskStandbyRetryCounterPerDomain
	TaskListNotOwnedByHostCounterPerDomain
	TaskPendingActiveCounterPerDomain
	TaskNotActiveCounterPerDomain
	TaskTargetNotActiveCounterPerDomain
	TaskLimitExceededCounterPerDomain
	TaskProcessingLatencyPerDomain
	TaskProcessingLatencyPerDomainHistogram
	TaskQueueLatencyPerDomain
	TaskQueueLatencyPerDomainHistogram
	TaskScheduleLatencyPerDomain
	TaskEnqueueToFetchLatency
	TransferTaskMissingEventCounterPerDomain
	ReplicationTasksAppliedPerDomain
	WorkflowTerminateCounterPerDomain
	TaskSchedulerAllowedCounterPerDomain
	TaskSchedulerThrottledCounterPerDomain

	TaskRedispatchQueuePendingTasksTimer
	TaskRedispatchQueuePendingTasksHistogram

	TransferTaskThrottledCounter
	TimerTaskThrottledCounter
	CrossClusterTaskThrottledCounter

	TransferTaskMissingEventCounter

	ProcessingQueueNumTimer
	ProcessingQueueNumHistogram
	ProcessingQueueMaxLevelTimer
	ProcessingQueueMaxLevelHistogram
	ProcessingQueuePendingTaskSplitCounter
	ProcessingQueueStuckTaskSplitCounter
	ProcessingQueueSelectedDomainSplitCounter
	ProcessingQueueRandomSplitCounter
	ProcessingQueueThrottledCounter
	CorruptedHistoryTaskCounter

	QueueValidatorLostTaskCounter
	QueueValidatorDropTaskCounter
	QueueValidatorInvalidLoadCounter
	QueueValidatorValidationCounter
	QueueValidatorValidationFailure

	ActivityE2ELatency
	ActivityE2ELatencyHistogram
	ActivityLostCounter
	AckLevelUpdateCounter
	AckLevelUpdateFailedCounter
	DecisionTypeScheduleActivityCounter
	DecisionTypeCompleteWorkflowCounter
	DecisionTypeFailWorkflowCounter
	DecisionTypeCancelWorkflowCounter
	DecisionTypeStartTimerCounter
	DecisionTypeCancelActivityCounter
	DecisionTypeCancelTimerCounter
	DecisionTypeRecordMarkerCounter
	DecisionTypeCancelExternalWorkflowCounter
	DecisionTypeChildWorkflowCounter
	DecisionTypeContinueAsNewCounter
	DecisionTypeSignalExternalWorkflowCounter
	DecisionTypeUpsertWorkflowSearchAttributesCounter
	DecisionTypeAcquireSemaphoreCounter
	DecisionTypeReleaseSemaphoreCounter
	EmptyCompletionDecisionsCounter
	MultipleCompletionDecisionsCounter
	FailedDecisionsCounter
	DecisionAttemptTimer
	DecisionAttemptHistogram
	DecisionRetriesExceededCounter
	StaleMutableStateCounter
	DataInconsistentCounter
	DuplicateBufferedEventCounter
	TimerResurrectionCounter
	TimerProcessingDeletionTimerNoopDueToMutableStateNotLoading
	TimerProcessingDeletionTimerNoopDueToWFRunning
	ActivityResurrectionCounter
	AutoResetPointsLimitExceededCounter
	AutoResetPointCorruptionCounter
	ConcurrencyUpdateFailureCounter
	ChildWorkflowCompletionOtherBranchCounter
	ChildWorkflowStaleBranchReplacedCounter
	ChildWorkflowStaleBranchNewExecutionCounter
	ChildWorkflowChainAdoptedCounter
	ChildWorkflowCompletionRequestedCounter
	CadenceErrEventAlreadyStartedCounter
	CadenceErrShardOwnershipLostCounter
	HeartbeatTimeoutCounter
	ScheduleToStartTimeoutCounter
	StartToCloseTimeoutCounter
	ScheduleToCloseTimeoutCounter
	NewTimerCounter
	NewTimerNotifyCounter
	AcquireShardsCounter
	AcquireShardsLatency
	AcquireShardsLatencyHistogram
	ShardClosedCounter
	ShardItemCreatedCounter
	ShardItemRemovedCounter
	ShardItemAcquisitionLatency
	ShardItemAcquisitionLatencyHistogram
	ShardInfoReplicationPendingTasksTimer
	ShardInfoReplicationPendingTasksHistogram
	ShardInfoTransferActivePendingTasksTimer
	ShardInfoTransferActivePendingTasksHistogram
	ShardInfoTransferStandbyPendingTasksTimer
	ShardInfoTransferStandbyPendingTasksHistogram
	ShardInfoTimerActivePendingTasksTimer
	ShardInfoTimerActivePendingTasksHistogram
	ShardInfoTimerStandbyPendingTasksTimer
	ShardInfoTimerStandbyPendingTasksHistogram
	ShardInfoCrossClusterPendingTasksTimer
	ShardInfoCrossClusterPendingTasksHistogram
	ShardInfoReplicationLagTimer
	ShardInfoReplicationLagHistogram
	ShardInfoTransferLagTimer
	ShardInfoTransferLagHistogram
	ShardInfoTimerLagTimer
	ShardInfoTimerLagHistogram
	ShardInfoTransferDiffTimer
	ShardInfoTransferDiffHistogram
	ShardInfoTimerDiffTimer
	ShardInfoTimerDiffHistogram
	ShardInfoTransferFailoverInProgressTimer
	ShardInfoTransferFailoverInProgressHistogram
	ShardInfoTimerFailoverInProgressTimer
	ShardInfoTimerFailoverInProgressHistogram
	ShardInfoTransferFailoverLatencyTimer
	ShardInfoTransferFailoverLatencyHistogram
	ShardInfoTimerFailoverLatencyTimer
	ShardInfoTimerFailoverLatencyHistogram
	SyncShardFromRemoteCounter
	SyncShardFromRemoteFailure
	MembershipChangedCounter
	NumShardsGauge
	GetEngineForShardErrorCounter
	GetEngineForShardLatency
	GetEngineForShardLatencyHistogram
	RemoveEngineForShardLatency
	RemoveEngineForShardLatencyHistogram
	CompleteDecisionWithStickyEnabledCounter
	CompleteDecisionWithStickyDisabledCounter
	DecisionHeartbeatTimeoutCounter
	HistoryEventNotificationQueueingLatency
	HistoryEventNotificationQueueingLatencyHistogram
	HistoryEventNotificationFanoutLatency
	HistoryEventNotificationFanoutLatencyHistogram
	HistoryEventNotificationInFlightMessageGauge
	HistoryEventNotificationFailDeliveryCount
	EmptyReplicationEventsCounter
	DuplicateReplicationEventsCounter
	StaleReplicationEventsCounter
	HistoryConflictsCounter
	CompleteTaskFailedCounter
	CacheSize
	CacheSizeHistogram
	CacheSizeGauge
	CacheRequests
	CacheFailures
	CacheLatency
	ExponentialCacheLatency
	CacheHitCounter
	CacheMissCounter
	CacheFullCounter
	AcquireLockFailedCounter
	WorkflowContextCleared
	WorkflowContextLockLatency
	WorkflowContextLockLatencyHistogram
	MutableStateSize
	MutableStateSizeHistogram
	ExecutionInfoSize
	ExecutionInfoSizeHistogram
	ActivityInfoSize
	ActivityInfoSizeHistogram
	TimerInfoSize
	TimerInfoSizeHistogram
	ChildInfoSize
	ChildInfoSizeHistogram
	SignalInfoSize
	SignalInfoSizeHistogram
	BufferedEventsSize
	BufferedEventsSizeHistogram
	ActivityInfoCount
	ActivityInfoCountHistogram
	TimerInfoCount
	TimerInfoCountHistogram
	ChildInfoCount
	ChildInfoCountHistogram
	SignalInfoCount
	SignalInfoCountHistogram
	RequestCancelInfoCount
	RequestCancelInfoCountHistogram
	BufferedEventsCount
	BufferedEventsCountHistogram
	TransferTasksCount
	TransferTasksCountHistogram
	TimerTasksCount
	TimerTasksCountHistogram
	ReplicationTasksCount
	ReplicationTasksCountHistogram
	DeleteActivityInfoCount
	DeleteActivityInfoCountHistogram
	DeleteTimerInfoCount
	DeleteTimerInfoCountHistogram
	DeleteChildInfoCount
	DeleteChildInfoCountHistogram
	DeleteSignalInfoCount
	DeleteSignalInfoCountHistogram
	DeleteRequestCancelInfoCount
	DeleteRequestCancelInfoCountHistogram
	WorkflowRetryBackoffTimerCount
	WorkflowCronBackoffTimerCount
	WorkflowCleanupDeleteCount
	WorkflowCleanupArchiveCount
	WorkflowCleanupNopCount
	WorkflowCleanupDeleteHistoryInlineCount
	WorkflowCleanupTimerTasksSentForDeletionCount
	WorkflowSuccessCount
	WorkflowCancelCount
	WorkflowFailedCount
	WorkflowTimeoutCount
	WorkflowTerminateCount
	WorkflowContinuedAsNew
	WorkflowCompletedUnknownType
	// WorkflowCreationFailedCleanupHaltedTimeoutCount is where the attempt to cleanup after wf start failure was halted due to a timeout making it uncertain if it's safe
	WorkflowCreationFailedCleanupHaltedTimeoutCount
	// WorkflowCreationFailedCleanupUnknownCount is where the attempt to cleanup after wf start failure was halted due to not having enough certainty
	WorkflowCreationFailedCleanupUnknownCount
	// WorkflowCreationFailedCleanupSuccessCount is where the attempt to cleanup after wf start failure was successful
	WorkflowCreationFailedCleanupSuccessCount
	// WorkflowCreationFailedCleanupFailureCount is where the attempt to cleanup after wf start failure also resulted in failure
	WorkflowCreationFailedCleanupFailureCount
	ArchiverClientSendSignalCount
	ArchiverClientSendSignalFailureCount
	ArchiverClientHistoryRequestCount
	ArchiverClientHistoryInlineArchiveAttemptCount
	ArchiverClientHistoryInlineArchiveFailureCount
	ArchiverClientHistoryInlineArchiveThrottledCount
	ArchiverClientVisibilityRequestCount
	ArchiverClientVisibilityInlineArchiveAttemptCount
	ArchiverClientVisibilityInlineArchiveFailureCount
	ArchiverClientVisibilityInlineArchiveThrottledCount
	ArchiverClientSendSignalCountPerDomain
	ArchiverClientSendSignalFailureCountPerDomain
	ArchiverClientHistoryRequestCountPerDomain
	ArchiverClientHistoryInlineArchiveAttemptCountPerDomain
	ArchiverClientHistoryInlineArchiveFailureCountPerDomain
	ArchiverClientHistoryInlineArchiveThrottledCountPerDomain
	ArchiverClientVisibilityRequestCountPerDomain
	ArchiverClientVisibilityInlineArchiveAttemptCountPerDomain
	ArchiverClientVisibilityInlineArchiveFailureCountPerDomain
	ArchiverClientVisibilityInlineArchiveThrottledCountPerDomain
	LastRetrievedMessageID
	LastProcessedMessageID
	ReplicationLatency
	ReplicationTasksApplied
	ReplicationTasksFailed
	ReplicationTasksLag
	ReplicationTasksLagHistogram
	ReplicationTasksLagGauge
	ReplicationTasksLagRaw
	ReplicationTasksLagRawHistogram
	ReplicationTasksLagRawGauge
	ReplicationTasksDelay
	ReplicationTasksFetched
	ReplicationTasksFetchedHistogram
	ReplicationTasksFetchedCounter
	ReplicationTasksReturned
	ReplicationTasksReturnedGauge
	ReplicationTasksReturnedCounter
	ReplicationTasksReturnedDiff
	ReplicationTasksReturnedDiffGauge
	ReplicationTasksReturnedDiffCounter
	ReplicationTasksAppliedLatency
	ReplicationTasksAppliedLatencyHistogram
	ReplicationTasksBatchSize
	ReplicationDynamicTaskBatchSizerDecision
	ReplicationDLQFailed
	ReplicationDLQMaxLevelGauge
	ReplicationDLQAckLevelGauge
	ReplicationDLQProbeFailed
	ReplicationDLQSize
	ReplicationDLQValidationFailed
	ReplicationMessageTooLargePerShard
	GetReplicationMessagesForShardLatency
	GetReplicationMessagesForShardLatencyHistogram
	GetDLQReplicationMessagesLatency
	GetDLQReplicationMessagesLatencyHistogram
	EventReapplySkippedCount
	SignalReapplyDuplicateSkippedCount
	AppliedSignalOriginRecordedCount
	DirectQueryDispatchLatency
	DirectQueryDispatchLatencyHistogram
	DirectQueryDispatchStickyLatency
	DirectQueryDispatchStickyLatencyHistogram
	DirectQueryDispatchNonStickyLatency
	DirectQueryDispatchNonStickyLatencyHistogram
	DirectQueryDispatchStickySuccessCount
	DirectQueryDispatchNonStickySuccessCount
	DirectQueryDispatchClearStickinessLatency
	DirectQueryDispatchClearStickinessLatencyHistogram
	DirectQueryDispatchClearStickinessSuccessCount
	DirectQueryDispatchTimeoutBeforeNonStickyCount
	DecisionTaskQueryLatency
	DecisionTaskQueryLatencyHistogram
	ConsistentQueryPerShard
	ConsistentQueryTimeoutCount
	QueryBeforeFirstDecisionCount
	QueryBufferExceededCount
	QueryRegistryInvalidStateCount
	WorkerNotSupportsConsistentQueryCount
	DecisionStartToCloseTimeoutOverrideCount
	ReplicationTaskCleanupCount
	ReplicationTaskCleanupFailure
	ReplicationTaskLatency
	ExponentialReplicationTaskLatency
	ExponentialReplicationTaskFetchLatency
	ReplicationTasksFetchedSize
	MutableStateChecksumMismatch
	MutableStateChecksumInvalidated
	MutableStateCorruptionDetected
	MutableStateRebuildChecksumMatch
	MutableStateRebuildChecksumMismatch
	WorkflowRepairAttempted
	WorkflowRepairSuccess
	WorkflowRepairFailure
	WorkflowRepairTimeout
	WorkflowRepairDuration
	FailoverMarkerCount
	FailoverMarkerInsertFailure
	FailoverMarkerNotificationFailure
	FailoverMarkerUpdateShardFailure
	FailoverMarkerCallbackCount
	FailoverMarkerDroppedRegressedDomain
	HistoryFailoverCallbackCount
	WorkflowVersionCount
	WorkflowTypeCount
	WorkflowStartedCount
	LargeHistoryBlobCount
	LargeHistoryEventCount
	LargeHistorySizeCount
	UpdateWorkflowExecutionCount
	WorkflowIDCacheSizeGauge
	WorkflowIDCacheRequestsExternalRatelimitedCounter
	WorkflowIDCacheRequestsExternalMaxRequestsPerSecondsTimer
	WorkflowIDCacheRequestsExternalMaxRequestsPerSecondsHistogram
	WorkflowIDCacheRequestsInternalMaxRequestsPerSecondsTimer
	WorkflowIDCacheRequestsInternalMaxRequestsPerSecondsHistogram
	WorkflowIDCacheRequestsInternalRatelimitedCounter
	VirtualQueueCountGauge
	VirtualQueuePausedGauge
	VirtualQueueRunningGauge
	CachedQueueHitsCounter
	CachedQueueMissesCounter
	CachedQueueSizeHistogram
	CachedQueueShadowMismatchCounter
	CachedQueueInjectAttemptCounter
	CachedQueueDroppedFutureTimerTasksDurationHistogram
	CachedQueuePrefetchSuccessCounter
	CachedQueuePrefetchFailureCounter
	CachedQueuePrefetchGapDetectedCounter
	CachedQueuePrefetchLatency
	CachedQueuePrefetchLatencyHistogram

	TaskRequestsPerTaskList
	TaskLatencyPerTaskListHistogram
	TaskProcessingLatencyPerTaskListHistogram
	TaskQueueLatencyPerTaskListHistogram
	TaskScheduleLatencyPerTaskListHistogram
	TaskScheduleSubmittedPerTaskList
	TaskScheduleThrottledPerTaskList

	// HistoryTaskDLQReinjectFailuresCounter counts DLQ page re-injection failures (alert on this)
	HistoryTaskDLQReinjectFailuresCounter
	// HistoryTaskDLQPageSizeBytes tracks the serialized byte size of each re-injected DLQ page
	HistoryTaskDLQPageSizeBytes
	// HistoryTaskDLQBusyResponsesCounter counts ServiceBusy responses received by the DLQ processor,
	// including the last one when retries run out
	HistoryTaskDLQBusyResponsesCounter
	// HistoryTaskDLQAckLevelRows tracks how many DLQ ack-level rows a shard carries, recorded
	// once per periodic sweep from the length of the shard-scoped ack-level read
	HistoryTaskDLQAckLevelRows
	// AsyncWorkflowQueueFetchedCounter counts messages read from the async workflow queue
	AsyncWorkflowQueueFetchedCounter
	// AsyncWorkflowQueueSubmittedCounter counts messages submitted to the history engine
	AsyncWorkflowQueueSubmittedCounter
	// AsyncWorkflowQueueSuccessCounter counts messages successfully processed
	AsyncWorkflowQueueSuccessCounter
	// AsyncWorkflowQueueAlreadyStartedCounter counts messages whose workflow was already started
	AsyncWorkflowQueueAlreadyStartedCounter
	// AsyncWorkflowQueueForwardedCounter counts messages forwarded to the active cluster
	AsyncWorkflowQueueForwardedCounter
	// AsyncWorkflowQueueDecodeFailuresCounter counts messages that failed to decode
	AsyncWorkflowQueueDecodeFailuresCounter
	// AsyncWorkflowQueueDLQCounter counts messages written to the async workflow queue DLQ
	AsyncWorkflowQueueDLQCounter
	// AsyncWorkflowQueueDLQFailuresCounter counts failures writing messages to the async workflow queue DLQ
	AsyncWorkflowQueueDLQFailuresCounter
	// AsyncWorkflowQueuePollFailuresCounter counts failures reading from the async workflow queue
	AsyncWorkflowQueuePollFailuresCounter
	// AsyncWorkflowQueueCommitFailuresCounter counts failures persisting the async workflow queue ack level
	AsyncWorkflowQueueCommitFailuresCounter
	// AsyncWorkflowQueueGCFailuresCounter counts failures deleting acknowledged async workflow queue messages
	AsyncWorkflowQueueGCFailuresCounter
	// AsyncWorkflowQueueBacklogGauge tracks the number of async workflow queue messages fetched but not yet acknowledged
	AsyncWorkflowQueueBacklogGauge
	// AsyncWorkflowQueueAckLevelGauge tracks the persisted async workflow queue ack level
	AsyncWorkflowQueueAckLevelGauge
	// AsyncWorkflowQueueGCDeletedUpToGauge tracks the message id up to which async workflow queue messages were deleted
	AsyncWorkflowQueueGCDeletedUpToGauge
	// AsyncWorkflowQueueProcessLatency tracks the latency of processing an async workflow queue message
	AsyncWorkflowQueueProcessLatency

	NumHistoryMetrics
)

// Matching metrics enum
const (
	PollSuccessPerTaskListCounter = iota + NumHistoryMetrics
	PollTimeoutPerTaskListCounter
	PollSuccessWithSyncPerTaskListCounter
	LeaseRequestPerTaskListCounter
	LeaseFailurePerTaskListCounter
	ConditionFailedErrorPerTaskListCounter
	RespondQueryTaskFailedPerTaskListCounter
	SyncThrottlePerTaskListCounter
	BufferThrottlePerTaskListCounter
	BufferUnknownTaskDispatchError
	BufferIsolationGroupRedirectCounter
	BufferIsolationGroupRedirectFailureCounter
	BufferIsolationGroupMisconfiguredCounter
	SyncMatchLatencyPerTaskList
	SyncMatchLatencyPerTaskListHistogram
	AsyncMatchLatencyPerTaskList
	AsyncMatchLatencyPerTaskListHistogram
	AsyncMatchDispatchTimeoutCounterPerTaskList
	ExpiredTasksPerTaskListCounter
	ForwardedPerTaskListCounter
	ForwardTaskCallsPerTaskList
	ForwardTaskErrorsPerTaskList
	SyncMatchForwardTaskThrottleErrorPerTasklist
	AsyncMatchForwardTaskThrottleErrorPerTasklist
	ForwardTaskLatencyPerTaskList
	ForwardTaskLatencyPerTaskListHistogram
	ForwardQueryCallsPerTaskList
	ForwardQueryErrorsPerTaskList
	ForwardQueryLatencyPerTaskList
	ForwardQueryLatencyPerTaskListHistogram
	ForwardPollCallsPerTaskList
	ForwardPollErrorsPerTaskList
	ForwardPollLatencyPerTaskList
	ForwardPollLatencyPerTaskListHistogram
	LocalToLocalMatchPerTaskListCounter
	LocalToRemoteMatchPerTaskListCounter
	RemoteToLocalMatchPerTaskListCounter
	RemoteToRemoteMatchPerTaskListCounter
	IsolationTaskMatchPerTaskListCounter
	IsolationSuccessPerTaskListCounter
	PollerPerTaskListCounter
	PollerInvalidIsolationGroupCounter
	TaskListPartitionUpdateFailedCounter
	TaskListManagersGauge
	TaskLagPerTaskListGauge
	TaskBacklogPerTaskListGauge
	TaskCountPerTaskListGauge
	RateLimitPerTaskListGauge
	SyncMatchLocalPollLatencyPerTaskList
	SyncMatchLocalPollLatencyPerTaskListHistogram
	SyncMatchForwardPollLatencyPerTaskList
	SyncMatchForwardPollLatencyPerTaskListHistogram
	AsyncMatchLocalPollCounterPerTaskList
	AsyncMatchLocalPollAttemptPerTaskList
	AsyncMatchLocalPollAttemptPerTaskListHistogram
	AsyncMatchLocalPollLatencyPerTaskList
	AsyncMatchLocalPollLatencyPerTaskListHistogram
	AsyncMatchForwardPollCounterPerTaskList
	AsyncMatchForwardPollAttemptPerTaskList
	AsyncMatchForwardPollAttemptPerTaskListHistogram
	AsyncMatchForwardPollLatencyPerTaskList
	AsyncMatchForwardPollLatencyPerTaskListHistogram
	AsyncMatchLocalPollAfterForwardFailedCounterPerTaskList
	AsyncMatchLocalPollAfterForwardFailedAttemptPerTaskList
	AsyncMatchLocalPollAfterForwardFailedAttemptPerTaskListHistogram
	AsyncMatchLocalPollAfterForwardFailedLatencyPerTaskList
	AsyncMatchLocalPollAfterForwardFailedLatencyPerTaskListHistogram
	PollLocalMatchLatencyPerTaskList
	PollLocalMatchLatencyPerTaskListHistogram
	PollForwardMatchLatencyPerTaskList
	PollForwardMatchLatencyPerTaskListHistogram
	PollLocalMatchAfterForwardFailedLatencyPerTaskList
	PollLocalMatchAfterForwardFailedLatencyPerTaskListHistogram
	PollDecisionTaskAlreadyStartedCounterPerTaskList
	PollActivityTaskAlreadyStartedCounterPerTaskList
	TaskListReadWritePartitionMismatchGauge
	TaskListPollerPartitionMismatchGauge
	EstimatedAddTaskQPSGauge
	TaskListPartitionUpscaleThresholdGauge
	TaskListPartitionDownscaleThresholdGauge
	StandbyClusterTasksCompletedCounterPerTaskList
	StandbyClusterTasksNotStartedCounterPerTaskList
	StandbyClusterTasksCompletionFailurePerTaskList
	TaskIsolationLeakPerTaskList
	PartitionUpscale
	PartitionDownscale
	IsolationRebalance
	IsolationGroupPartitionsGauge
	IsolationGroupStartedPolling
	IsolationGroupStoppedPolling
	IsolationGroupUpscale
	IsolationGroupDownscale
	PartitionDrained

	NumMatchingMetrics
)

// Worker metrics enum
const (
	ReplicatorMessages = iota + NumMatchingMetrics
	ReplicatorFailures
	ReplicatorMessagesDropped
	ReplicatorLatency
	ReplicatorLatencyHistogram
	ReplicatorDLQFailures
	ESProcessorRequests
	ESProcessorRetries
	ESProcessorFailures
	ESProcessorCorruptedData
	ESProcessorProcessMsgLatency
	ESProcessorProcessMsgLatencyHistogram
	IndexProcessorCorruptedData
	IndexProcessorProcessMsgLatency
	IndexProcessorProcessMsgLatencyHistogram
	ArchiverNonRetryableErrorCount
	ArchiverStartedCount
	ArchiverStoppedCount
	ArchiverCoroutineStartedCount
	ArchiverCoroutineStoppedCount
	ArchiverHandleHistoryRequestLatency
	ArchiverHandleHistoryRequestLatencyHistogram
	ArchiverHandleVisibilityRequestLatency
	ArchiverHandleVisibilityRequestLatencyHistogram
	ArchiverUploadWithRetriesLatency
	ArchiverUploadWithRetriesLatencyHistogram
	ArchiverDeleteWithRetriesLatency
	ArchiverDeleteWithRetriesLatencyHistogram
	ArchiverUploadFailedAllRetriesCount
	ArchiverUploadSuccessCount
	ArchiverDeleteFailedAllRetriesCount
	ArchiverDeleteSuccessCount
	ArchiverHandleVisibilityFailedAllRetiresCount
	ArchiverHandleVisibilitySuccessCount
	ArchiverBacklogSizeGauge
	ArchiverPumpTimeoutCount
	ArchiverPumpSignalThresholdCount
	ArchiverPumpTimeoutWithoutSignalsCount
	ArchiverPumpSignalChannelClosedCount
	ArchiverWorkflowStartedCount
	ArchiverNumPumpedRequestsCount
	ArchiverNumHandledRequestsCount
	ArchiverPumpedNotEqualHandledCount
	ArchiverHandleAllRequestsLatency
	ArchiverWorkflowStoppingCount
	TaskProcessedCount
	TaskDeletedCount
	TaskListProcessedCount
	TaskListDeletedCount
	TaskListOutstandingCount
	ExecutionsOutstandingCount
	StartedCount
	StoppedCount
	ExecutorTasksDeferredCount
	ExecutorTasksDroppedCount
	BatcherProcessorSuccess
	BatcherProcessorFailures
	HistoryScavengerSuccessCount
	HistoryScavengerErrorCount
	HistoryScavengerSkipCount
	DomainReplicationEnqueueDLQCount
	ScannerExecutionsGauge
	ScannerCorruptedGauge
	ScannerCheckFailedGauge
	ScannerCorruptionByTypeGauge
	ScannerCorruptedOpenExecutionGauge
	ScannerShardSizeMaxGauge
	ScannerShardSizeMedianGauge
	ScannerShardSizeMinGauge
	ScannerShardSizeNinetyGauge
	ScannerShardSizeSeventyFiveGauge
	ScannerShardSizeTwentyFiveGauge
	ScannerShardSizeTenGauge
	ShardScannerScan
	ShardScannerFix
	DataCorruptionWorkflowCount
	DataCorruptionWorkflowFailure
	DataCorruptionWorkflowSuccessCount
	DataCorruptionWorkflowSkipCount
	ESAnalyzerNumStuckWorkflowsDiscovered
	ESAnalyzerNumStuckWorkflowsRefreshed
	ESAnalyzerNumStuckWorkflowsFailedToRefresh
	ESAnalyzerNumLongRunningWorkflows
	AsyncWorkflowConsumerCount
	AsyncWorkflowProcessMsgLatency
	AsyncWorkflowProcessMsgLatencyHistogram
	AsyncWorkflowFailureCorruptMsgCount
	AsyncWorkflowFailureByFrontendCount
	AsyncWorkflowSuccessCount
	DiagnosticsWorkflowStartedCount
	DiagnosticsWorkflowSuccess
	DiagnosticsWorkflowExecutionLatency
	DiagnosticsWorkflowExecutionLatencyHistogram

	// Scheduler worker metrics
	// SchedulerWorkerActiveGauge is the number of per-domain workers running on this host (host-level)
	SchedulerWorkerActiveGauge
	// SchedulerWorkerStartedCount counts domain workers started on this host (host-level)
	SchedulerWorkerStartedCount
	// SchedulerWorkerStoppedCount counts domain workers stopped on this host (host-level)
	SchedulerWorkerStoppedCount
	// SchedulerWorkerStartErrorsCountPerDomain counts worker start failures; domain-tagged to surface per-domain recurring failures
	SchedulerWorkerStartErrorsCountPerDomain
	// SchedulerWorkerRefreshLatencyHistogram measures end-to-end duration of one refreshWorkers() call (host-level)
	SchedulerWorkerRefreshLatencyHistogram
	// SchedulerWorkerLookupFailuresCount counts LookupN failures during refresh; ownership decision skipped (host-level)
	SchedulerWorkerLookupFailuresCount
	// SchedulerWorkerDomainCoverageCount is incremented every refresh cycle for each domain with an active worker on this host;
	// rate dropping to zero for a domain means no host is covering it (per-domain)
	SchedulerWorkerDomainCoverageCount
	// Scheduler activity metrics
	// SchedulerFireStartedCountPerDomain measures successfully started target workflows; use trigger_source to differentiate schedule vs backfill rates.
	SchedulerFireStartedCountPerDomain
	// SchedulerFireSkippedCountPerDomain measures fires dropped entirely under SkipNew overlap policy.
	SchedulerFireSkippedCountPerDomain
	// SchedulerFireBufferedCountPerDomain measures fires deferred for sequential execution under the Buffer overlap policy.
	SchedulerFireBufferedCountPerDomain
	// SchedulerFireAlreadyRunningCountPerDomain measures fires that lost the race between describe-check and start: a running workflow already owned the workflow ID.
	SchedulerFireAlreadyRunningCountPerDomain
	// SchedulerFireErrorCountPerDomain measures fire activity failures (will be retried by SDK).
	SchedulerFireErrorCountPerDomain
	// SchedulerFireLatencyPerDomainHistogram measures scheduler lag from cron-intended fire time to StartWorkflow completion. Schedule fires only; backfill excluded.
	SchedulerFireLatencyPerDomainHistogram
	// SchedulerOverlapCancelCountPerDomain measures confirmed cancels under CancelPrevious policy; excludes workflows already gone.
	SchedulerOverlapCancelCountPerDomain
	// SchedulerOverlapTerminateCountPerDomain measures confirmed terminates under TerminatePrevious policy; excludes workflows already gone.
	SchedulerOverlapTerminateCountPerDomain

	NumWorkerMetrics
)

// MetricDefs record the metrics for all services
var MetricDefs = map[ServiceIdx]map[MetricIdx]metricDefinition{
	Common: {
		CadenceRequests:                                              {metricName: "cadence_requests", metricType: Counter},
		CadenceFailures:                                              {metricName: "cadence_errors", metricType: Counter},
		CadenceLatency:                                               {metricName: "cadence_latency", metricType: Timer},
		CadenceLatencyHistogram:                                      {metricName: "cadence_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		CadenceErrBadRequestCounter:                                  {metricName: "cadence_errors_bad_request", metricType: Counter},
		CadenceErrDomainNotActiveCounter:                             {metricName: "cadence_errors_domain_not_active", metricType: Counter},
		CadenceErrServiceBusyCounter:                                 {metricName: "cadence_errors_service_busy", metricType: Counter},
		CadenceErrEntityNotExistsCounter:                             {metricName: "cadence_errors_entity_not_exists", metricType: Counter},
		CadenceErrWorkflowExecutionAlreadyCompletedCounter:           {metricName: "cadence_errors_workflow_execution_already_completed", metricType: Counter},
		CadenceErrExecutionAlreadyStartedCounter:                     {metricName: "cadence_errors_execution_already_started", metricType: Counter},
		CadenceErrDomainAlreadyExistsCounter:                         {metricName: "cadence_errors_domain_already_exists", metricType: Counter},
		CadenceErrCancellationAlreadyRequestedCounter:                {metricName: "cadence_errors_cancellation_already_requested", metricType: Counter},
		CadenceErrQueryFailedCounter:                                 {metricName: "cadence_errors_query_failed", metricType: Counter},
		CadenceErrLimitExceededCounter:                               {metricName: "cadence_errors_limit_exceeded", metricType: Counter},
		CadenceErrContextTimeoutCounter:                              {metricName: "cadence_errors_context_timeout", metricType: Counter},
		CadenceErrGRPCConnectionClosingCounter:                       {metricName: "cadence_errors_grpc_connection_closing", metricType: Counter},
		CadenceErrServiceUnavailableCounter:                          {metricName: "cadence_errors_service_unavailable", metricType: Counter},
		CadenceErrRetryTaskCounter:                                   {metricName: "cadence_errors_retry_task", metricType: Counter},
		CadenceErrBadBinaryCounter:                                   {metricName: "cadence_errors_bad_binary", metricType: Counter},
		CadenceErrClientVersionNotSupportedCounter:                   {metricName: "cadence_errors_client_version_not_supported", metricType: Counter},
		CadenceErrIncompleteHistoryCounter:                           {metricName: "cadence_errors_incomplete_history", metricType: Counter},
		CadenceErrNonDeterministicCounter:                            {metricName: "cadence_errors_nondeterministic", metricType: Counter},
		CadenceErrUnauthorizedCounter:                                {metricName: "cadence_errors_unauthorized", metricType: Counter},
		CadenceErrAuthorizeFailedCounter:                             {metricName: "cadence_errors_authorize_failed", metricType: Counter},
		CadenceRequestsWithoutCallerType:                             {metricName: "cadence_requests_without_caller_type", metricType: Counter},
		CadenceErrRemoteSyncMatchFailedCounter:                       {metricName: "cadence_errors_remote_syncmatch_failed", metricType: Counter},
		CadenceErrDomainNameExceededWarnLimit:                        {metricName: "cadence_errors_domain_name_exceeded_warn_limit", metricType: Counter},
		CadenceErrIdentityExceededWarnLimit:                          {metricName: "cadence_errors_identity_exceeded_warn_limit", metricType: Counter},
		CadenceErrWorkflowIDExceededWarnLimit:                        {metricName: "cadence_errors_workflow_id_exceeded_warn_limit", metricType: Counter},
		CadenceErrSignalNameExceededWarnLimit:                        {metricName: "cadence_errors_signal_name_exceeded_warn_limit", metricType: Counter},
		CadenceErrWorkflowTypeExceededWarnLimit:                      {metricName: "cadence_errors_workflow_type_exceeded_warn_limit", metricType: Counter},
		CadenceErrRequestIDExceededWarnLimit:                         {metricName: "cadence_errors_request_id_exceeded_warn_limit", metricType: Counter},
		CadenceErrTaskListNameExceededWarnLimit:                      {metricName: "cadence_errors_task_list_name_exceeded_warn_limit", metricType: Counter},
		CadenceErrActivityIDExceededWarnLimit:                        {metricName: "cadence_errors_activity_id_exceeded_warn_limit", metricType: Counter},
		CadenceErrActivityTypeExceededWarnLimit:                      {metricName: "cadence_errors_activity_type_exceeded_warn_limit", metricType: Counter},
		CadenceErrMarkerNameExceededWarnLimit:                        {metricName: "cadence_errors_marker_name_exceeded_warn_limit", metricType: Counter},
		CadenceErrTimerIDExceededWarnLimit:                           {metricName: "cadence_errors_timer_id_exceeded_warn_limit", metricType: Counter},
		CadenceErrSemaphoreNameExceededWarnLimit:                     {metricName: "cadence_errors_semaphore_name_exceeded_warn_limit", metricType: Counter},
		PersistenceRequests:                                          {metricName: "persistence_requests", metricType: Counter},
		PersistenceFailures:                                          {metricName: "persistence_errors", metricType: Counter},
		PersistenceLatency:                                           {metricName: "persistence_latency", metricType: Timer},
		PersistenceLatencyHistogram:                                  {metricName: "persistence_latency_ns", metricType: Histogram, exponentialBuckets: Default1ms100s},
		PersistenceLatencyManualHistogram:                            {metricName: "persistence_latency_histogram", metricType: Histogram, buckets: PersistenceLatencyBuckets},
		PersistenceLatencyHistogramPerHost:                           {metricName: "persistence_latency_histogram_per_host", metricType: Histogram, buckets: PersistenceLatencyBuckets},
		PersistenceErrShardExistsCounter:                             {metricName: "persistence_errors_shard_exists", metricType: Counter},
		PersistenceErrShardOwnershipLostCounter:                      {metricName: "persistence_errors_shard_ownership_lost", metricType: Counter},
		PersistenceErrConditionFailedCounter:                         {metricName: "persistence_errors_condition_failed", metricType: Counter},
		PersistenceErrCurrentWorkflowConditionFailedCounter:          {metricName: "persistence_errors_current_workflow_condition_failed", metricType: Counter},
		PersistenceErrTimeoutCounter:                                 {metricName: "persistence_errors_timeout", metricType: Counter},
		PersistenceErrBusyCounter:                                    {metricName: "persistence_errors_busy", metricType: Counter},
		PersistenceErrEntityNotExistsCounter:                         {metricName: "persistence_errors_entity_not_exists", metricType: Counter},
		PersistenceErrExecutionAlreadyStartedCounter:                 {metricName: "persistence_errors_execution_already_started", metricType: Counter},
		PersistenceErrDomainAlreadyExistsCounter:                     {metricName: "persistence_errors_domain_already_exists", metricType: Counter},
		PersistenceErrBadRequestCounter:                              {metricName: "persistence_errors_bad_request", metricType: Counter},
		PersistenceErrDuplicateRequestCounter:                        {metricName: "persistence_errors_duplicate_request", metricType: Counter},
		PersistenceErrDBUnavailableCounter:                           {metricName: "persistence_errors_db_unavailable", metricType: Counter},
		PersistenceSampledCounter:                                    {metricName: "persistence_sampled", metricType: Counter},
		PersistenceEmptyResponseCounter:                              {metricName: "persistence_empty_response", metricType: Counter},
		PersistenceResponseRowSize:                                   {metricName: "persistence_response_row_size", metricType: Histogram, buckets: ResponseRowSizeBuckets},
		PersistenceResponsePayloadSize:                               {metricName: "persistence_response_payload_size", metricType: Histogram, buckets: ResponsePayloadSizeBuckets},
		PersistenceRequestsPerDomain:                                 {metricName: "persistence_requests_per_domain", metricRollupName: "persistence_requests_rollup", metricType: Counter},
		PersistenceRequestsPerShard:                                  {metricName: "persistence_requests_per_shard", metricType: Counter},
		PersistenceFailuresPerDomain:                                 {metricName: "persistence_errors_per_domain", metricRollupName: "persistence_errors_rollup", metricType: Counter},
		PersistenceLatencyPerDomain:                                  {metricName: "persistence_latency_per_domain", metricRollupName: "persistence_latency_rollup", metricType: Timer},
		PersistenceLatencyPerDomainHistogram:                         {metricName: "persistence_latency_per_domain_ns", metricRollupName: "persistence_latency_ns_rollup", metricType: Histogram, exponentialBuckets: Default1ms100s},
		PersistenceLatencyPerShard:                                   {metricName: "persistence_latency_per_shard", metricType: Timer},
		PersistenceLatencyPerShardHistogram:                          {metricName: "persistence_latency_per_shard_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		PersistenceErrShardExistsCounterPerDomain:                    {metricName: "persistence_errors_shard_exists_per_domain", metricRollupName: "persistence_errors_shard_exists_rollup", metricType: Counter},
		PersistenceErrShardOwnershipLostCounterPerDomain:             {metricName: "persistence_errors_shard_ownership_lost_per_domain", metricRollupName: "persistence_errors_shard_ownership_lost_rollup", metricType: Counter},
		PersistenceErrConditionFailedCounterPerDomain:                {metricName: "persistence_errors_condition_failed_per_domain", metricRollupName: "persistence_errors_condition_failed_rollup", metricType: Counter},
		PersistenceErrCurrentWorkflowConditionFailedCounterPerDomain: {metricName: "persistence_errors_current_workflow_condition_failed_per_domain", metricRollupName: "persistence_errors_current_workflow_condition_failed_rollup", metricType: Counter},
		PersistenceErrTimeoutCounterPerDomain:                        {metricName: "persistence_errors_timeout_per_domain", metricRollupName: "persistence_errors_timeout_rollup", metricType: Counter},
		PersistenceErrBusyCounterPerDomain:                           {metricName: "persistence_errors_busy_per_domain", metricRollupName: "persistence_errors_busy_rollup", metricType: Counter},
		PersistenceErrEntityNotExistsCounterPerDomain:                {metricName: "persistence_errors_entity_not_exists_per_domain", metricRollupName: "persistence_errors_entity_not_exists_rollup", metricType: Counter},
		PersistenceErrExecutionAlreadyStartedCounterPerDomain:        {metricName: "persistence_errors_execution_already_started_per_domain", metricRollupName: "persistence_errors_execution_already_started_rollup", metricType: Counter},
		PersistenceErrDomainAlreadyExistsCounterPerDomain:            {metricName: "persistence_errors_domain_already_exists_per_domain", metricRollupName: "persistence_errors_domain_already_exists_rollup", metricType: Counter},
		PersistenceErrBadRequestCounterPerDomain:                     {metricName: "persistence_errors_bad_request_per_domain", metricRollupName: "persistence_errors_bad_request_rollup", metricType: Counter},
		PersistenceErrDuplicateRequestCounterPerDomain:               {metricName: "persistence_errors_duplicate_request_per_domain", metricRollupName: "persistence_errors_duplicate_request_rollup", metricType: Counter},
		PersistenceErrDBUnavailableCounterPerDomain:                  {metricName: "persistence_errors_db_unavailable_per_domain", metricRollupName: "persistence_errors_db_unavailable_rollup", metricType: Counter},
		PersistenceSampledCounterPerDomain:                           {metricName: "persistence_sampled_per_domain", metricRollupName: "persistence_sampled", metricType: Counter},
		PersistenceEmptyResponseCounterPerDomain:                     {metricName: "persistence_empty_response_per_domain", metricRollupName: "persistence_empty_response", metricType: Counter},
		NoSQLShardStoreReadFromOriginalColumnCounter:                 {metricName: "nosql_shard_store_read_from_original_column", metricType: Counter},
		NoSQLShardStoreReadFromDataBlobCounter:                       {metricName: "nosql_shard_store_read_from_data_blob", metricType: Counter},
		CadenceClientRequests:                                        {metricName: "cadence_client_requests", metricType: Counter},
		CadenceClientFailures:                                        {metricName: "cadence_client_errors", metricType: Counter},
		CadenceClientLatency:                                         {metricName: "cadence_client_latency", metricType: Timer},
		CadenceClientLatencyHistogram:                                {metricName: "cadence_client_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		CadenceTasklistRequests:                                      {metricName: "cadence_tasklist_request", metricType: Counter},
		CadenceDcRedirectionClientRequests:                           {metricName: "cadence_client_requests_redirection", metricType: Counter},
		CadenceDcRedirectionClientFailures:                           {metricName: "cadence_client_errors_redirection", metricType: Counter},
		CadenceDcRedirectionClientLatency:                            {metricName: "cadence_client_latency_redirection", metricType: Timer},
		CadenceDcRedirectionClientLatencyHistogram:                   {metricName: "cadence_client_latency_redirection_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		CadenceAuthorizationLatency:                                  {metricName: "cadence_authorization_latency", metricType: Timer},
		CadenceAuthorizationLatencyHistogram:                         {metricName: "cadence_authorization_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		DomainCachePrepareCallbacksLatency:                           {metricName: "domain_cache_prepare_callbacks_latency", metricType: Timer},
		DomainCachePrepareCallbacksLatencyHistogram:                  {metricName: "domain_cache_prepare_callbacks_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		DomainCacheCallbacksLatency:                                  {metricName: "domain_cache_callbacks_latency", metricType: Timer},
		DomainCacheCallbacksLatencyHistogram:                         {metricName: "domain_cache_callbacks_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		DomainCacheCallbacksCount:                                    {metricName: "domain_cache_callbacks_count", metricType: Counter},
		HistorySize:                                                  {metricName: "history_size", metricType: Timer},
		HistorySizeHistogram:                                         {metricName: "history_size_counts", metricType: Histogram, intExponentialBuckets: Mid8B16MB},
		HistoryCount:                                                 {metricName: "history_count", metricType: Timer},
		HistoryCountHistogram:                                        {metricName: "history_count_counts", metricType: Histogram, intExponentialBuckets: Mid1To50k},
		EventBlobSizeExceedLimit:                                     {metricName: "blob_size_exceed_limit", metricType: Counter},
		HistorySizeExceedLimit:                                       {metricName: "history_size_exceed_limit", metricType: Counter},
		EventBlobSize:                                                {metricName: "event_blob_size", metricType: Timer},
		EventBlobSizeHistogram:                                       {metricName: "event_blob_size_counts", metricType: Histogram, intExponentialBuckets: Mid8B16MB},
		DecisionResultCount:                                          {metricName: "decision_result_count", metricType: Timer},
		DecisionResultCountHistogram:                                 {metricName: "decision_result_count_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ArchivalConfigFailures:                                       {metricName: "archivalconfig_failures", metricType: Counter},
		ActiveClusterGauge:                                           {metricName: "active_cluster", metricType: Gauge},
		ElasticsearchRequests:                                        {metricName: "elasticsearch_requests", metricType: Counter},
		ElasticsearchFailures:                                        {metricName: "elasticsearch_errors", metricType: Counter},
		ElasticsearchLatency:                                         {metricName: "elasticsearch_latency", metricType: Timer},
		ElasticsearchLatencyHistogram:                                {metricName: "elasticsearch_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ElasticsearchErrBadRequestCounter:                            {metricName: "elasticsearch_errors_bad_request", metricType: Counter},
		ElasticsearchErrBusyCounter:                                  {metricName: "elasticsearch_errors_busy", metricType: Counter},
		ElasticsearchRequestsPerDomain:                               {metricName: "elasticsearch_requests_per_domain", metricRollupName: "elasticsearch_requests", metricType: Counter},
		ElasticsearchFailuresPerDomain:                               {metricName: "elasticsearch_errors_per_domain", metricRollupName: "elasticsearch_errors", metricType: Counter},
		ElasticsearchLatencyPerDomain:                                {metricName: "elasticsearch_latency_per_domain", metricRollupName: "elasticsearch_latency", metricType: Timer},
		ElasticsearchLatencyPerDomainHistogram:                       {metricName: "elasticsearch_latency_per_domain_ns", metricRollupName: "elasticsearch_latency_ns", metricType: Histogram, exponentialBuckets: Mid1ms24h},
		ElasticsearchErrBadRequestCounterPerDomain:                   {metricName: "elasticsearch_errors_bad_request_per_domain", metricRollupName: "elasticsearch_errors_bad_request", metricType: Counter},
		ElasticsearchErrBusyCounterPerDomain:                         {metricName: "elasticsearch_errors_busy_per_domain", metricRollupName: "elasticsearch_errors_busy", metricType: Counter},
		PinotRequests:                                                {metricName: "pinot_requests", metricType: Counter},
		PinotFailures:                                                {metricName: "pinot_errors", metricType: Counter},
		PinotLatency:                                                 {metricName: "pinot_latency", metricType: Timer},
		PinotLatencyHistogram:                                        {metricName: "pinot_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		PinotErrBadRequestCounter:                                    {metricName: "pinot_errors_bad_request", metricType: Counter},
		PinotErrBusyCounter:                                          {metricName: "pinot_errors_busy", metricType: Counter},
		PinotRequestsPerDomain:                                       {metricName: "pinot_requests_per_domain", metricRollupName: "pinot_requests", metricType: Counter},
		PinotFailuresPerDomain:                                       {metricName: "pinot_errors_per_domain", metricRollupName: "pinot_errors", metricType: Counter},
		PinotLatencyPerDomain:                                        {metricName: "pinot_latency_per_domain", metricRollupName: "pinot_latency", metricType: Timer},
		PinotLatencyPerDomainHistogram:                               {metricName: "pinot_latency_per_domain_ns", metricRollupName: "pinot_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		PinotErrBadRequestCounterPerDomain:                           {metricName: "pinot_errors_bad_request_per_domain", metricRollupName: "pinot_errors_bad_request", metricType: Counter},
		PinotErrBusyCounterPerDomain:                                 {metricName: "pinot_errors_busy_per_domain", metricRollupName: "pinot_errors_busy", metricType: Counter},
		SequentialTaskSubmitRequest:                                  {metricName: "sequentialtask_submit_request", metricType: Counter},
		SequentialTaskSubmitRequestTaskQueueExist:                    {metricName: "sequentialtask_submit_request_taskqueue_exist", metricType: Counter},
		SequentialTaskSubmitRequestTaskQueueMissing:                  {metricName: "sequentialtask_submit_request_taskqueue_missing", metricType: Counter},
		SequentialTaskSubmitLatency:                                  {metricName: "sequentialtask_submit_latency", metricType: Timer},
		SequentialTaskSubmitLatencyHistogram:                         {metricName: "sequentialtask_submit_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		SequentialTaskQueueSize:                                      {metricName: "sequentialtask_queue_size", metricType: Timer},
		SequentialTaskQueueSizeHistogram:                             {metricName: "sequentialtask_queue_size_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		SequentialTaskQueueProcessingLatency:                         {metricName: "sequentialtask_queue_processing_latency", metricType: Timer},
		SequentialTaskQueueProcessingLatencyHistogram:                {metricName: "sequentialtask_queue_processing_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		SequentialTaskTaskProcessingLatency:                          {metricName: "sequentialtask_task_processing_latency", metricType: Timer},
		SequentialTaskTaskProcessingLatencyHistogram:                 {metricName: "sequentialtask_task_processing_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ParallelTaskSubmitRequest:                                    {metricName: "paralleltask_submit_request", metricType: Counter},
		ParallelTaskSubmitLatency:                                    {metricName: "paralleltask_submit_latency", metricType: Timer},
		ParallelTaskSubmitLatencyHistogram:                           {metricName: "paralleltask_submit_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ParallelTaskTaskProcessingLatency:                            {metricName: "paralleltask_task_processing_latency", metricType: Timer},
		ParallelTaskTaskProcessingLatencyHistogram:                   {metricName: "paralleltask_task_processing_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		PriorityTaskSubmitRequest:                                    {metricName: "prioritytask_submit_request", metricType: Counter},
		PriorityTaskSubmitLatency:                                    {metricName: "prioritytask_submit_latency", metricType: Timer},
		PriorityTaskSubmitLatencyHistogram:                           {metricName: "prioritytask_submit_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		KafkaConsumerMessageIn:                                       {metricName: "kafka_consumer_message_in", metricType: Counter},
		KafkaConsumerMessageAck:                                      {metricName: "kafka_consumer_message_ack", metricType: Counter},
		KafkaConsumerMessageNack:                                     {metricName: "kafka_consumer_message_nack", metricType: Counter},
		KafkaConsumerMessageNackDlqErr:                               {metricName: "kafka_consumer_message_nack_dlq_err", metricType: Counter},
		KafkaConsumerSessionStart:                                    {metricName: "kafka_consumer_session_start", metricType: Counter},
		GracefulFailoverLatency:                                      {metricName: "graceful_failover_latency", metricType: Timer},
		GracefulFailoverLatencyHistogram:                             {metricName: "graceful_failover_latency_ns", metricType: Histogram, exponentialBuckets: Mid1ms24h},
		GracefulFailoverFailure:                                      {metricName: "graceful_failover_failures", metricType: Counter},
		GracefulFailoverInitiationSuccess:                            {metricName: "graceful_failover_initiation_success", metricType: Counter},
		GracefulFailoverInitiationFailure:                            {metricName: "graceful_failover_initiation_failures", metricType: Counter},

		HistoryArchiverArchiveNonRetryableErrorCount:              {metricName: "history_archiver_archive_non_retryable_error", metricType: Counter},
		HistoryArchiverArchiveTransientErrorCount:                 {metricName: "history_archiver_archive_transient_error", metricType: Counter},
		HistoryArchiverArchiveSuccessCount:                        {metricName: "history_archiver_archive_success", metricType: Counter},
		HistoryArchiverHistoryMutatedCount:                        {metricName: "history_archiver_history_mutated", metricType: Counter},
		HistoryArchiverTotalUploadSize:                            {metricName: "history_archiver_total_upload_size", metricType: Timer},
		HistoryArchiverTotalUploadSizeHistogram:                   {metricName: "history_archiver_total_upload_size_counts", metricType: Histogram, intExponentialBuckets: Mid8B16MB},
		HistoryArchiverHistorySize:                                {metricName: "history_archiver_history_size", metricType: Timer},
		HistoryArchiverHistorySizeHistogram:                       {metricName: "history_archiver_history_size_counts", metricType: Histogram, intExponentialBuckets: Mid8B16MB},
		HistoryArchiverDuplicateArchivalsCount:                    {metricName: "history_archiver_duplicate_archivals", metricType: Counter},
		HistoryArchiverBlobExistsCount:                            {metricName: "history_archiver_blob_exists", metricType: Counter},
		HistoryArchiverBlobSize:                                   {metricName: "history_archiver_blob_size", metricType: Timer},
		HistoryArchiverBlobSizeHistogram:                          {metricName: "history_archiver_blob_size_counts", metricType: Histogram, intExponentialBuckets: Mid8B16MB},
		HistoryArchiverRunningDeterministicConstructionCheckCount: {metricName: "history_archiver_running_deterministic_construction_check", metricType: Counter},
		HistoryArchiverDeterministicConstructionCheckFailedCount:  {metricName: "history_archiver_deterministic_construction_check_failed", metricType: Counter},
		HistoryArchiverRunningBlobIntegrityCheckCount:             {metricName: "history_archiver_running_blob_integrity_check", metricType: Counter},
		HistoryArchiverBlobIntegrityCheckFailedCount:              {metricName: "history_archiver_blob_integrity_check_failed", metricType: Counter},
		VisibilityArchiverArchiveNonRetryableErrorCount:           {metricName: "visibility_archiver_archive_non_retryable_error", metricType: Counter},
		VisibilityArchiverArchiveTransientErrorCount:              {metricName: "visibility_archiver_archive_transient_error", metricType: Counter},
		VisibilityArchiveSuccessCount:                             {metricName: "visibility_archiver_archive_success", metricType: Counter},
		MatchingClientForwardedCounter:                            {metricName: "forwarded", metricType: Counter},
		MatchingClientInvalidTaskListName:                         {metricName: "invalid_task_list_name", metricType: Counter},

		// per task list common metrics
		CadenceRequestsPerTaskList: {
			metricName: "cadence_requests_per_tl", metricRollupName: "cadence_requests_rollup", metricType: Counter,
		},
		CadenceRequestsPerTaskListWithoutRollup: {
			metricName: "cadence_requests_per_tl", metricType: Counter,
		},
		CadenceFailuresPerTaskList: {
			metricName: "cadence_errors_per_tl", metricRollupName: "cadence_errors_rollup", metricType: Counter,
		},
		CadenceLatencyPerTaskList: {
			metricName: "cadence_latency_per_tl", metricRollupName: "cadence_latency_rollup", metricType: Timer,
		},
		CadenceLatencyPerTaskListHistogram: {
			metricName: "cadence_latency_per_tl_ns", metricRollupName: "cadence_latency_ns_rollup", metricType: Histogram, exponentialBuckets: Low1ms100s,
		},
		CadenceErrBadRequestPerTaskListCounter: {
			metricName: "cadence_errors_bad_request_per_tl", metricRollupName: "cadence_errors_bad_request_rollup", metricType: Counter,
		},
		CadenceErrDomainNotActivePerTaskListCounter: {
			metricName: "cadence_errors_domain_not_active_per_tl", metricRollupName: "cadence_errors_domain_not_active_rollup", metricType: Counter,
		},
		CadenceErrServiceBusyPerTaskListCounter: {
			metricName: "cadence_errors_service_busy_per_tl", metricRollupName: "cadence_errors_service_busy_rollup", metricType: Counter,
		},
		CadenceErrEntityNotExistsPerTaskListCounter: {
			metricName: "cadence_errors_entity_not_exists_per_tl", metricRollupName: "cadence_errors_entity_not_exists_rollup", metricType: Counter,
		},
		CadenceErrExecutionAlreadyStartedPerTaskListCounter: {
			metricName: "cadence_errors_execution_already_started_per_tl", metricRollupName: "cadence_errors_execution_already_started_rollup", metricType: Counter,
		},
		CadenceErrDomainAlreadyExistsPerTaskListCounter: {
			metricName: "cadence_errors_domain_already_exists_per_tl", metricRollupName: "cadence_errors_domain_already_exists_rollup", metricType: Counter,
		},
		CadenceErrCancellationAlreadyRequestedPerTaskListCounter: {
			metricName: "cadence_errors_cancellation_already_requested_per_tl", metricRollupName: "cadence_errors_cancellation_already_requested_rollup", metricType: Counter,
		},
		CadenceErrQueryFailedPerTaskListCounter: {
			metricName: "cadence_errors_query_failed_per_tl", metricRollupName: "cadence_errors_query_failed_rollup", metricType: Counter,
		},
		CadenceErrLimitExceededPerTaskListCounter: {
			metricName: "cadence_errors_limit_exceeded_per_tl", metricRollupName: "cadence_errors_limit_exceeded_rollup", metricType: Counter,
		},
		CadenceErrContextTimeoutPerTaskListCounter: {
			metricName: "cadence_errors_context_timeout_per_tl", metricRollupName: "cadence_errors_context_timeout_rollup", metricType: Counter,
		},
		CadenceErrRetryTaskPerTaskListCounter: {
			metricName: "cadence_errors_retry_task_per_tl", metricRollupName: "cadence_errors_retry_task_rollup", metricType: Counter,
		},
		CadenceErrBadBinaryPerTaskListCounter: {
			metricName: "cadence_errors_bad_binary_per_tl", metricRollupName: "cadence_errors_bad_binary_rollup", metricType: Counter,
		},
		CadenceErrClientVersionNotSupportedPerTaskListCounter: {
			metricName: "cadence_errors_client_version_not_supported_per_tl", metricRollupName: "cadence_errors_client_version_not_supported_rollup", metricType: Counter,
		},
		CadenceErrIncompleteHistoryPerTaskListCounter: {
			metricName: "cadence_errors_incomplete_history_per_tl", metricRollupName: "cadence_errors_incomplete_history_rollup", metricType: Counter,
		},
		CadenceErrNonDeterministicPerTaskListCounter: {
			metricName: "cadence_errors_nondeterministic_per_tl", metricRollupName: "cadence_errors_nondeterministic_rollup", metricType: Counter,
		},
		CadenceErrUnauthorizedPerTaskListCounter: {
			metricName: "cadence_errors_unauthorized_per_tl", metricRollupName: "cadence_errors_unauthorized_rollup", metricType: Counter,
		},
		CadenceErrAuthorizeFailedPerTaskListCounter: {
			metricName: "cadence_errors_authorize_failed_per_tl", metricRollupName: "cadence_errors_authorize_failed_rollup", metricType: Counter,
		},
		CadenceErrRemoteSyncMatchFailedPerTaskListCounter: {
			metricName: "cadence_errors_remote_syncmatch_failed_per_tl", metricRollupName: "cadence_errors_remote_syncmatch_failed_rollup", metricType: Counter,
		},
		CadenceErrStickyWorkerUnavailablePerTaskListCounter: {
			metricName: "cadence_errors_sticky_worker_unavailable_per_tl", metricRollupName: "cadence_errors_sticky_worker_unavailable_rollup", metricType: Counter,
		},
		CadenceErrReadOnlyPartitionPerTaskListCounter: {
			metricName: "cadence_errors_read_only_partition_per_tl", metricRollupName: "cadence_errors_read_only_partition_rollup", metricType: Counter,
		},
		CadenceErrTaskListNotOwnedByHostPerTaskListCounter: {
			metricName: "cadence_errors_task_list_not_owned_by_host_per_tl", metricRollupName: "cadence_errors_task_list_not_owned_by_host_rollup", metricType: Counter,
		},
		CadenceErrSemaphoreNotOwnedByHostCounter: {
			metricName: "cadence_errors_semaphore_not_owned_by_host", metricType: Counter,
		},
		CadenceErrSemaphoreContextTimeoutCounter: {
			metricName: "cadence_errors_semaphore_context_timeout", metricType: Counter,
		},
		CadenceShardSuccessGauge:             {metricName: "cadence_shard_success", metricType: Gauge},
		CadenceShardFailureGauge:             {metricName: "cadence_shard_failure", metricType: Gauge},
		DomainReplicationQueueSizeGauge:      {metricName: "domain_replication_queue_size", metricType: Gauge},
		DomainReplicationQueueSizeErrorCount: {metricName: "domain_replication_queue_failed", metricType: Counter},
		DomainCacheUpdateLatency:             {metricName: "domain_cache_update_latency", metricType: Histogram, buckets: DomainCacheUpdateBuckets},
		ParentClosePolicyProcessorSuccess:    {metricName: "parent_close_policy_processor_requests", metricType: Counter},
		ParentClosePolicyProcessorFailures:   {metricName: "parent_close_policy_processor_errors", metricType: Counter},

		ValidatedWorkflowCount:      {metricName: "task_validator_count", metricType: Counter},
		HashringViewIdentifier:      {metricName: "hashring_view_identifier", metricType: Counter},
		DescribeWorkflowStatusError: {metricName: "describe_wf_error", metricType: Counter},
		DescribeWorkflowStatusCount: {metricName: "describe_wf_status", metricType: Counter},

		AsyncRequestPayloadSize:          {metricName: "async_request_payload_size_per_domain", metricRollupName: "async_request_payload_size", metricType: Timer},
		AsyncRequestPayloadSizeHistogram: {metricName: "async_request_payload_size_per_domain_counts", metricRollupName: "async_request_payload_size_counts", metricType: Histogram, intExponentialBuckets: Mid8B16MB},
		AsyncRequestMissingRequestID:     {metricName: "async_request_missing_request_id_per_domain", metricRollupName: "async_request_missing_request_id", metricType: Counter},

		GlobalRatelimiterStartupUsageHistogram:  {metricName: "global_ratelimiter_startup_usage_histogram", metricType: Histogram, buckets: GlobalRatelimiterUsageHistogram},
		GlobalRatelimiterFailingUsageHistogram:  {metricName: "global_ratelimiter_failing_usage_histogram", metricType: Histogram, buckets: GlobalRatelimiterUsageHistogram},
		GlobalRatelimiterGlobalUsageHistogram:   {metricName: "global_ratelimiter_global_usage_histogram", metricType: Histogram, buckets: GlobalRatelimiterUsageHistogram},
		GlobalRatelimiterUpdateLatency:          {metricName: "global_ratelimiter_update_latency", metricType: Timer},
		GlobalRatelimiterUpdateLatencyHistogram: {metricName: "global_ratelimiter_update_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		GlobalRatelimiterAllowedRequestsCount:   {metricName: "global_ratelimiter_allowed_requests", metricType: Counter},
		GlobalRatelimiterRejectedRequestsCount:  {metricName: "global_ratelimiter_rejected_requests", metricType: Counter},
		GlobalRatelimiterQuota:                  {metricName: "global_ratelimiter_quota", metricType: Gauge},

		GlobalRatelimiterInitialized:       {metricName: "global_ratelimiter_initialized", metricType: Histogram, buckets: GlobalRatelimiterUsageHistogram},
		GlobalRatelimiterReinitialized:     {metricName: "global_ratelimiter_reinitialized", metricType: Histogram, buckets: GlobalRatelimiterUsageHistogram},
		GlobalRatelimiterUpdated:           {metricName: "global_ratelimiter_updated", metricType: Histogram, buckets: GlobalRatelimiterUsageHistogram},
		GlobalRatelimiterDecayed:           {metricName: "global_ratelimiter_decayed", metricType: Histogram, buckets: GlobalRatelimiterUsageHistogram},
		GlobalRatelimiterLimitsQueried:     {metricName: "global_ratelimiter_limits_queried", metricType: Histogram, buckets: GlobalRatelimiterUsageHistogram},
		GlobalRatelimiterHostLimitsQueried: {metricName: "global_ratelimiter_host_limits_queried", metricType: Histogram, buckets: GlobalRatelimiterUsageHistogram},
		GlobalRatelimiterRemovedLimits:     {metricName: "global_ratelimiter_removed_limits", metricType: Histogram, buckets: GlobalRatelimiterUsageHistogram},
		GlobalRatelimiterRemovedHostLimits: {metricName: "global_ratelimiter_removed_host_limits", metricType: Histogram, buckets: GlobalRatelimiterUsageHistogram},

		P2PPeersCount:                          {metricName: "peers_count", metricType: Gauge},
		P2PPeerAdded:                           {metricName: "peer_added", metricType: Counter},
		P2PPeerRemoved:                         {metricName: "peer_removed", metricType: Counter},
		TaskListPartitionConfigVersionGauge:    {metricName: "task_list_partition_config_version", metricType: Gauge},
		TaskListPartitionConfigNumReadGauge:    {metricName: "task_list_partition_config_num_read", metricType: Gauge},
		TaskListPartitionConfigNumWriteGauge:   {metricName: "task_list_partition_config_num_write", metricType: Gauge},
		PercentageOnboardedToShardManagerGauge: {metricName: "percentage_onboarded_to_shard_manager", metricType: Gauge},
		ShardDistributorResolverLookups:        {metricName: "shard_distributor_resolver_lookups", metricType: Counter},

		BaseCacheByteSize:           {metricName: "cache_byte_size", metricType: Gauge},
		BaseCacheByteSizeLimitGauge: {metricName: "cache_byte_size_limit", metricType: Gauge},
		BaseCacheHit:                {metricName: "cache_hit", metricType: Counter},
		BaseCacheMiss:               {metricName: "cache_miss", metricType: Counter},
		BaseCacheCount:              {metricName: "cache_count", metricType: Counter},
		BaseCacheCountLimitGauge:    {metricName: "cache_count_limit", metricType: Gauge},
		BaseCacheFullCounter:        {metricName: "cache_full", metricType: Counter},
		BaseCacheEvictCounter:       {metricName: "cache_evict", metricType: Counter},

		ActiveClusterManagerLookupRequestCount: {metricName: "active_cluster_manager_lookup_request_count", metricType: Counter},
		ActiveClusterManagerLookupSuccessCount: {metricName: "active_cluster_manager_lookup_success_count", metricType: Counter},
		ActiveClusterManagerLookupFailureCount: {metricName: "active_cluster_manager_lookup_failure_count", metricType: Counter},
		ActiveClusterManagerLookupLatency:      {metricName: "active_cluster_manager_lookup_latency", metricType: Histogram, buckets: ExponentialDurationBuckets},

		ClusterForwardingPolicyRequests: {metricName: "cluster_forwarding_policy_requests", metricType: Counter},

		ClusterMetadataFailureToResolveCounter:            {metricName: "failed_to_resolve_failover_version", metricType: Counter},
		ClusterMetadataGettingMinFailoverVersionCounter:   {metricName: "getting_min_failover_version_counter", metricType: Counter},
		ClusterMetadataGettingFailoverVersionCounter:      {metricName: "getting_failover_version_counter", metricType: Counter},
		ClusterMetadataResolvingFailoverVersionCounter:    {metricName: "resolving_failover_version_counter", metricType: Counter},
		ClusterMetadataResolvingMinFailoverVersionCounter: {metricName: "resolving_min_failover_version_counter", metricType: Counter},

		RingResolverError: {metricName: "ring_resolver_error", metricType: Counter},

		WorkflowQueryAgeDays: {metricName: "workflow_query_age_days", metricType: Histogram, buckets: WorkflowAgeDaysBuckets},

		// Budget manager metrics
		BudgetManagerCapacityBytes:    {metricName: "budget_manager_capacity_bytes", metricType: Gauge},
		BudgetManagerCapacityCount:    {metricName: "budget_manager_capacity_count", metricType: Gauge},
		BudgetManagerUsedBytes:        {metricName: "budget_manager_used_bytes", metricType: Gauge},
		BudgetManagerUsedCount:        {metricName: "budget_manager_used_count", metricType: Gauge},
		BudgetManagerSoftThreshold:    {metricName: "budget_manager_soft_threshold", metricType: Gauge},
		BudgetManagerActiveCacheCount: {metricName: "budget_manager_active_cache_count", metricType: Gauge},
		BudgetManagerHardCapExceeded:  {metricName: "budget_manager_hard_cap_exceeded", metricType: Counter},
		BudgetManagerSoftCapExceeded:  {metricName: "budget_manager_soft_cap_exceeded", metricType: Counter},

		WeightedChannelPoolSizeGauge: {metricName: "weighted_channel_pool_size", metricType: Gauge},
	},
	History: {
		TaskRequests:                                  {metricName: "task_requests", metricType: Counter},
		TaskLatency:                                   {metricName: "task_latency", metricType: Timer},
		TaskLatencyHistogram:                          {metricName: "task_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		TaskAttemptTimer:                              {metricName: "task_attempt", metricType: Timer},
		TaskAttemptCountsHistogram:                    {metricName: "task_attempt_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		TaskFailures:                                  {metricName: "task_errors", metricType: Counter},
		TaskDiscarded:                                 {metricName: "task_errors_discarded", metricType: Counter},
		TaskStandbyRetryCounter:                       {metricName: "task_errors_standby_retry_counter", metricType: Counter},
		TaskNotActiveCounter:                          {metricName: "task_errors_not_active_counter", metricType: Counter},
		TaskLimitExceededCounter:                      {metricName: "task_errors_limit_exceeded_counter", metricType: Counter},
		TaskProcessingLatency:                         {metricName: "task_latency_processing", metricType: Timer},
		TaskProcessingLatencyHistogram:                {metricName: "task_latency_processing_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		TaskQueueLatency:                              {metricName: "task_latency_queue", metricType: Timer},
		TaskQueueLatencyHistogram:                     {metricName: "task_latency_queue_ns", metricType: Histogram, exponentialBuckets: Mid1ms24h},
		ScheduleToStartHistoryQueueLatencyPerTaskList: {metricName: "schedule_to_start_history_queue_latency_per_tl", metricType: Timer},
		ScheduleToStartHistoryQueueLatencyPerTaskListHistogram: {metricName: "schedule_to_start_history_queue_latency_per_tl_ns", metricType: Histogram, exponentialBuckets: Mid1ms24h},
		TaskRequestsOldScheduler:                               {metricName: "task_requests_old_scheduler", metricType: Counter},
		TaskRequestsNewScheduler:                               {metricName: "task_requests_new_scheduler", metricType: Counter},
		PendingTaskGauge:                                       {metricName: "pending_task_gauge", metricType: Gauge},
		ReschedulerTaskCountGauge:                              {metricName: "rescheduler_task_count", metricType: Gauge},
		NewHistoryTaskCounter:                                  {metricName: "new_history_task_counter", metricType: Counter},

		// per domain task metrics

		TaskRequestsPerDomain:                    {metricName: "task_requests_per_domain", metricRollupName: "task_requests", metricType: Counter},
		TaskLatencyPerDomain:                     {metricName: "task_latency_per_domain", metricRollupName: "task_latency", metricType: Timer},
		TaskLatencyPerDomainHistogram:            {metricName: "task_latency_per_domain_ns", metricRollupName: "task_latency_ns", metricType: Histogram, exponentialBuckets: Mid1ms24h},
		TaskAttemptTimerPerDomain:                {metricName: "task_attempt_per_domain", metricRollupName: "task_attempt", metricType: Timer},
		TaskAttemptPerDomainCountsHistogram:      {metricName: "task_attempt_per_domain_counts", metricRollupName: "task_attempt_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		TaskFailuresPerDomain:                    {metricName: "task_errors_per_domain", metricRollupName: "task_errors", metricType: Counter},
		TaskWorkflowBusyPerDomain:                {metricName: "task_errors_workflow_busy_per_domain", metricRollupName: "task_errors_workflow_busy", metricType: Counter},
		TaskDiscardedPerDomain:                   {metricName: "task_errors_discarded_per_domain", metricRollupName: "task_errors_discarded", metricType: Counter},
		TaskUnsupportedPerDomain:                 {metricName: "task_errors_unsupported_per_domain", metricRollupName: "task_errors_discarded", metricType: Counter},
		TaskStandbyRetryCounterPerDomain:         {metricName: "task_errors_standby_retry_counter_per_domain", metricRollupName: "task_errors_standby_retry_counter", metricType: Counter},
		TaskListNotOwnedByHostCounterPerDomain:   {metricName: "task_errors_task_list_not_owned_by_host_counter_per_domain", metricRollupName: "task_errors_task_list_not_owned_by_host_counter", metricType: Counter},
		TaskPendingActiveCounterPerDomain:        {metricName: "task_errors_pending_active_counter_per_domain", metricRollupName: "task_errors_pending_active_counter", metricType: Counter},
		TaskNotActiveCounterPerDomain:            {metricName: "task_errors_not_active_counter_per_domain", metricRollupName: "task_errors_not_active_counter", metricType: Counter},
		TaskTargetNotActiveCounterPerDomain:      {metricName: "task_errors_target_not_active_counter_per_domain", metricRollupName: "task_errors_target_not_active_counter", metricType: Counter},
		TaskLimitExceededCounterPerDomain:        {metricName: "task_errors_limit_exceeded_counter_per_domain", metricRollupName: "task_errors_limit_exceeded_counter", metricType: Counter},
		TaskProcessingLatencyPerDomain:           {metricName: "task_latency_processing_per_domain", metricRollupName: "task_latency_processing", metricType: Timer},
		TaskProcessingLatencyPerDomainHistogram:  {metricName: "task_latency_processing_per_domain_ns", metricRollupName: "task_latency_processing_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		TaskQueueLatencyPerDomain:                {metricName: "task_latency_queue_per_domain", metricRollupName: "task_latency_queue", metricType: Timer},
		TaskQueueLatencyPerDomainHistogram:       {metricName: "task_latency_queue_per_domain_ns", metricRollupName: "task_latency_queue_ns", metricType: Histogram, exponentialBuckets: Mid1ms24h},
		TaskScheduleLatencyPerDomain:             {metricName: "task_latency_schedule_per_domain", metricRollupName: "task_latency_schedule", metricType: Histogram, buckets: HistoryTaskLatencyBuckets},
		TaskEnqueueToFetchLatency:                {metricName: "task_latency_enqueue_to_fetch", metricType: Histogram, buckets: HistoryTaskLatencyBuckets},
		TransferTaskMissingEventCounterPerDomain: {metricName: "transfer_task_missing_event_counter_per_domain", metricRollupName: "transfer_task_missing_event_counter", metricType: Counter},
		ReplicationTasksAppliedPerDomain:         {metricName: "replication_tasks_applied_per_domain", metricType: Counter},
		WorkflowTerminateCounterPerDomain:        {metricName: "workflow_terminate_counter_per_domain", metricRollupName: "workflow_terminate_counter", metricType: Counter},
		TaskSchedulerAllowedCounterPerDomain:     {metricName: "task_scheduler_allowed_counter_per_domain", metricRollupName: "task_scheduler_allowed_counter", metricType: Counter},
		TaskSchedulerThrottledCounterPerDomain:   {metricName: "task_scheduler_throttled_counter_per_domain", metricRollupName: "task_scheduler_throttled_counter", metricType: Counter},

		// per task list task metrics

		TaskRequestsPerTaskList:                   {metricName: "task_requests_per_task_list", metricType: Counter},
		TaskLatencyPerTaskListHistogram:           {metricName: "task_latency_per_task_list_ns", metricType: Histogram, exponentialBuckets: High1ms24h},
		TaskProcessingLatencyPerTaskListHistogram: {metricName: "task_latency_processing_per_task_list_ns", metricType: Histogram, exponentialBuckets: High1ms24h},
		TaskQueueLatencyPerTaskListHistogram:      {metricName: "task_latency_queue_per_task_list_ns", metricType: Histogram, exponentialBuckets: High1ms24h},
		TaskScheduleLatencyPerTaskListHistogram:   {metricName: "task_latency_schedule_per_task_list_ns", metricType: Histogram, exponentialBuckets: High1ms24h},
		TaskScheduleSubmittedPerTaskList:          {metricName: "task_schedule_submitted_per_task_list", metricType: Counter},
		TaskScheduleThrottledPerTaskList:          {metricName: "task_schedule_throttled_per_task_list", metricType: Counter},

		HistoryTaskDLQReinjectFailuresCounter:   {metricName: "history_task_dlq_reinject_failures", metricType: Counter},
		HistoryTaskDLQPageSizeBytes:             {metricName: "history_task_dlq_page_size_bytes", metricType: Histogram, buckets: ResponsePayloadSizeBuckets},
		HistoryTaskDLQBusyResponsesCounter:      {metricName: "history_task_dlq_busy_responses", metricType: Counter},
		HistoryTaskDLQAckLevelRows:              {metricName: "history_task_dlq_ack_level_rows", metricType: Histogram, buckets: TaskCountBuckets},
		AsyncWorkflowQueueFetchedCounter:        {metricName: "async_workflow_queue_fetched", metricType: Counter},
		AsyncWorkflowQueueSubmittedCounter:      {metricName: "async_workflow_queue_submitted", metricType: Counter},
		AsyncWorkflowQueueSuccessCounter:        {metricName: "async_workflow_queue_success", metricType: Counter},
		AsyncWorkflowQueueAlreadyStartedCounter: {metricName: "async_workflow_queue_already_started", metricType: Counter},
		AsyncWorkflowQueueForwardedCounter:      {metricName: "async_workflow_queue_forwarded", metricType: Counter},
		AsyncWorkflowQueueDecodeFailuresCounter: {metricName: "async_workflow_queue_decode_failures", metricType: Counter},
		AsyncWorkflowQueueDLQCounter:            {metricName: "async_workflow_queue_dlq", metricType: Counter},
		AsyncWorkflowQueueDLQFailuresCounter:    {metricName: "async_workflow_queue_dlq_failures", metricType: Counter},
		AsyncWorkflowQueuePollFailuresCounter:   {metricName: "async_workflow_queue_poll_failures", metricType: Counter},
		AsyncWorkflowQueueCommitFailuresCounter: {metricName: "async_workflow_queue_commit_failures", metricType: Counter},
		AsyncWorkflowQueueGCFailuresCounter:     {metricName: "async_workflow_queue_gc_failures", metricType: Counter},
		AsyncWorkflowQueueBacklogGauge:          {metricName: "async_workflow_queue_backlog", metricType: Gauge},
		AsyncWorkflowQueueAckLevelGauge:         {metricName: "async_workflow_queue_ack_level", metricType: Gauge},
		AsyncWorkflowQueueGCDeletedUpToGauge:    {metricName: "async_workflow_queue_gc_deleted_up_to", metricType: Gauge},
		AsyncWorkflowQueueProcessLatency:        {metricName: "async_workflow_queue_process_latency", metricType: Timer},

		TaskBatchCompleteCounter:                                      {metricName: "task_batch_complete_counter", metricType: Counter},
		TaskBatchCompleteFailure:                                      {metricName: "task_batch_complete_error", metricType: Counter},
		TaskRedispatchQueuePendingTasksTimer:                          {metricName: "task_redispatch_queue_pending_tasks", metricType: Timer},
		TaskRedispatchQueuePendingTasksHistogram:                      {metricName: "task_redispatch_queue_pending_tasks_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		TransferTaskThrottledCounter:                                  {metricName: "transfer_task_throttled_counter", metricType: Counter},
		TimerTaskThrottledCounter:                                     {metricName: "timer_task_throttled_counter", metricType: Counter},
		CrossClusterTaskThrottledCounter:                              {metricName: "cross_cluster_task_throttled_counter", metricType: Counter},
		TransferTaskMissingEventCounter:                               {metricName: "transfer_task_missing_event_counter", metricType: Counter},
		ProcessingQueueNumTimer:                                       {metricName: "processing_queue_num", metricType: Timer},
		ProcessingQueueNumHistogram:                                   {metricName: "processing_queue_num_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ProcessingQueueMaxLevelTimer:                                  {metricName: "processing_queue_max_level", metricType: Timer},
		ProcessingQueueMaxLevelHistogram:                              {metricName: "processing_queue_max_level_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ProcessingQueuePendingTaskSplitCounter:                        {metricName: "processing_queue_pending_task_split_counter", metricType: Counter},
		ProcessingQueueStuckTaskSplitCounter:                          {metricName: "processing_queue_stuck_task_split_counter", metricType: Counter},
		ProcessingQueueSelectedDomainSplitCounter:                     {metricName: "processing_queue_selected_domain_split_counter", metricType: Counter},
		ProcessingQueueRandomSplitCounter:                             {metricName: "processing_queue_random_split_counter", metricType: Counter},
		ProcessingQueueThrottledCounter:                               {metricName: "processing_queue_throttled_counter", metricType: Counter},
		CorruptedHistoryTaskCounter:                                   {metricName: "corrupted_history_task_counter", metricType: Counter},
		QueueValidatorLostTaskCounter:                                 {metricName: "queue_validator_lost_task_counter", metricType: Counter},
		QueueValidatorDropTaskCounter:                                 {metricName: "queue_validator_drop_task_counter", metricType: Counter},
		QueueValidatorInvalidLoadCounter:                              {metricName: "queue_validator_invalid_load_counter", metricType: Counter},
		QueueValidatorValidationCounter:                               {metricName: "queue_validator_validation_counter", metricType: Counter},
		QueueValidatorValidationFailure:                               {metricName: "queue_validator_validation_error", metricType: Counter},
		ActivityE2ELatency:                                            {metricName: "activity_end_to_end_latency", metricType: Timer},
		ActivityE2ELatencyHistogram:                                   {metricName: "activity_end_to_end_latency_ns", metricType: Histogram, exponentialBuckets: Mid1ms24h},
		ActivityLostCounter:                                           {metricName: "activity_lost", metricType: Counter},
		AckLevelUpdateCounter:                                         {metricName: "ack_level_update", metricType: Counter},
		AckLevelUpdateFailedCounter:                                   {metricName: "ack_level_update_failed", metricType: Counter},
		DecisionTypeScheduleActivityCounter:                           {metricName: "schedule_activity_decision", metricType: Counter},
		DecisionTypeCompleteWorkflowCounter:                           {metricName: "complete_workflow_decision", metricType: Counter},
		DecisionTypeFailWorkflowCounter:                               {metricName: "fail_workflow_decision", metricType: Counter},
		DecisionTypeCancelWorkflowCounter:                             {metricName: "cancel_workflow_decision", metricType: Counter},
		DecisionTypeStartTimerCounter:                                 {metricName: "start_timer_decision", metricType: Counter},
		DecisionTypeCancelActivityCounter:                             {metricName: "cancel_activity_decision", metricType: Counter},
		DecisionTypeCancelTimerCounter:                                {metricName: "cancel_timer_decision", metricType: Counter},
		DecisionTypeRecordMarkerCounter:                               {metricName: "record_marker_decision", metricType: Counter},
		DecisionTypeCancelExternalWorkflowCounter:                     {metricName: "cancel_external_workflow_decision", metricType: Counter},
		DecisionTypeContinueAsNewCounter:                              {metricName: "continue_as_new_decision", metricType: Counter},
		DecisionTypeSignalExternalWorkflowCounter:                     {metricName: "signal_external_workflow_decision", metricType: Counter},
		DecisionTypeUpsertWorkflowSearchAttributesCounter:             {metricName: "upsert_workflow_search_attributes_decision", metricType: Counter},
		DecisionTypeAcquireSemaphoreCounter:                           {metricName: "acquire_semaphore_decision", metricType: Counter},
		DecisionTypeReleaseSemaphoreCounter:                           {metricName: "release_semaphore_decision", metricType: Counter},
		DecisionTypeChildWorkflowCounter:                              {metricName: "child_workflow_decision", metricType: Counter},
		EmptyCompletionDecisionsCounter:                               {metricName: "empty_completion_decisions", metricType: Counter},
		MultipleCompletionDecisionsCounter:                            {metricName: "multiple_completion_decisions", metricType: Counter},
		FailedDecisionsCounter:                                        {metricName: "failed_decisions", metricType: Counter},
		DecisionAttemptTimer:                                          {metricName: "decision_attempt", metricType: Timer},
		DecisionAttemptHistogram:                                      {metricName: "decision_attempt_counts", metricType: Histogram, intExponentialBuckets: Mid1To50k},
		DecisionRetriesExceededCounter:                                {metricName: "decision_retries_exceeded", metricType: Counter},
		StaleMutableStateCounter:                                      {metricName: "stale_mutable_state", metricType: Counter},
		DataInconsistentCounter:                                       {metricName: "data_inconsistent", metricType: Counter},
		DuplicateBufferedEventCounter:                                 {metricName: "duplicate_buffered_event", metricType: Counter},
		TimerResurrectionCounter:                                      {metricName: "timer_resurrection", metricType: Counter},
		TimerProcessingDeletionTimerNoopDueToMutableStateNotLoading:   {metricName: "timer_processing_skipping_deletion_due_to_missing_mutable_state", metricType: Counter},
		TimerProcessingDeletionTimerNoopDueToWFRunning:                {metricName: "timer_processing_skipping_deletion_due_to_running", metricType: Counter},
		ActivityResurrectionCounter:                                   {metricName: "activity_resurrection", metricType: Counter},
		AutoResetPointsLimitExceededCounter:                           {metricName: "auto_reset_points_exceed_limit", metricType: Counter},
		AutoResetPointCorruptionCounter:                               {metricName: "auto_reset_point_corruption", metricType: Counter},
		ConcurrencyUpdateFailureCounter:                               {metricName: "concurrency_update_failure", metricType: Counter},
		ChildWorkflowCompletionOtherBranchCounter:                     {metricName: "child_workflow_completion_other_branch", metricType: Counter},
		ChildWorkflowStaleBranchReplacedCounter:                       {metricName: "child_workflow_stale_branch_replaced", metricType: Counter},
		ChildWorkflowStaleBranchNewExecutionCounter:                   {metricName: "child_workflow_stale_branch_new_execution", metricType: Counter},
		ChildWorkflowChainAdoptedCounter:                              {metricName: "child_workflow_chain_adopted", metricType: Counter},
		ChildWorkflowCompletionRequestedCounter:                       {metricName: "child_workflow_completion_requested", metricType: Counter},
		CadenceErrShardOwnershipLostCounter:                           {metricName: "cadence_errors_shard_ownership_lost", metricType: Counter},
		CadenceErrEventAlreadyStartedCounter:                          {metricName: "cadence_errors_event_already_started", metricType: Counter},
		HeartbeatTimeoutCounter:                                       {metricName: "heartbeat_timeout", metricType: Counter},
		ScheduleToStartTimeoutCounter:                                 {metricName: "schedule_to_start_timeout", metricType: Counter},
		StartToCloseTimeoutCounter:                                    {metricName: "start_to_close_timeout", metricType: Counter},
		ScheduleToCloseTimeoutCounter:                                 {metricName: "schedule_to_close_timeout", metricType: Counter},
		NewTimerCounter:                                               {metricName: "new_timer", metricType: Counter},
		NewTimerNotifyCounter:                                         {metricName: "new_timer_notifications", metricType: Counter},
		AcquireShardsCounter:                                          {metricName: "acquire_shards_count", metricType: Counter},
		AcquireShardsLatency:                                          {metricName: "acquire_shards_latency", metricType: Timer},
		AcquireShardsLatencyHistogram:                                 {metricName: "acquire_shards_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ShardClosedCounter:                                            {metricName: "shard_closed_count", metricType: Counter},
		ShardItemCreatedCounter:                                       {metricName: "sharditem_created_count", metricType: Counter},
		ShardItemRemovedCounter:                                       {metricName: "sharditem_removed_count", metricType: Counter},
		ShardItemAcquisitionLatency:                                   {metricName: "sharditem_acquisition_latency", metricType: Timer},
		ShardItemAcquisitionLatencyHistogram:                          {metricName: "sharditem_acquisition_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ShardInfoReplicationPendingTasksTimer:                         {metricName: "shardinfo_replication_pending_task", metricType: Timer},
		ShardInfoReplicationPendingTasksHistogram:                     {metricName: "shardinfo_replication_pending_task_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ShardInfoTransferActivePendingTasksTimer:                      {metricName: "shardinfo_transfer_active_pending_task", metricType: Timer},
		ShardInfoTransferActivePendingTasksHistogram:                  {metricName: "shardinfo_transfer_active_pending_task_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ShardInfoTransferStandbyPendingTasksTimer:                     {metricName: "shardinfo_transfer_standby_pending_task", metricType: Timer},
		ShardInfoTransferStandbyPendingTasksHistogram:                 {metricName: "shardinfo_transfer_standby_pending_task_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ShardInfoTimerActivePendingTasksTimer:                         {metricName: "shardinfo_timer_active_pending_task", metricType: Timer},
		ShardInfoTimerActivePendingTasksHistogram:                     {metricName: "shardinfo_timer_active_pending_task_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ShardInfoTimerStandbyPendingTasksTimer:                        {metricName: "shardinfo_timer_standby_pending_task", metricType: Timer},
		ShardInfoTimerStandbyPendingTasksHistogram:                    {metricName: "shardinfo_timer_standby_pending_task_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ShardInfoCrossClusterPendingTasksTimer:                        {metricName: "shardinfo_cross_cluster_pending_task", metricType: Timer},
		ShardInfoCrossClusterPendingTasksHistogram:                    {metricName: "shardinfo_cross_cluster_pending_task_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ShardInfoReplicationLagTimer:                                  {metricName: "shardinfo_replication_lag", metricType: Timer},
		ShardInfoReplicationLagHistogram:                              {metricName: "shardinfo_replication_lag_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ShardInfoTransferLagTimer:                                     {metricName: "shardinfo_transfer_lag", metricType: Timer},
		ShardInfoTransferLagHistogram:                                 {metricName: "shardinfo_transfer_lag_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ShardInfoTimerLagTimer:                                        {metricName: "shardinfo_timer_lag", metricType: Timer},
		ShardInfoTimerLagHistogram:                                    {metricName: "shardinfo_timer_lag_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ShardInfoTransferDiffTimer:                                    {metricName: "shardinfo_transfer_diff", metricType: Timer},
		ShardInfoTransferDiffHistogram:                                {metricName: "shardinfo_transfer_diff_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ShardInfoTimerDiffTimer:                                       {metricName: "shardinfo_timer_diff", metricType: Timer},
		ShardInfoTimerDiffHistogram:                                   {metricName: "shardinfo_timer_diff_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ShardInfoTransferFailoverInProgressTimer:                      {metricName: "shardinfo_transfer_failover_in_progress", metricType: Timer},
		ShardInfoTransferFailoverInProgressHistogram:                  {metricName: "shardinfo_transfer_failover_in_progress_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ShardInfoTimerFailoverInProgressTimer:                         {metricName: "shardinfo_timer_failover_in_progress", metricType: Timer},
		ShardInfoTimerFailoverInProgressHistogram:                     {metricName: "shardinfo_timer_failover_in_progress_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ShardInfoTransferFailoverLatencyTimer:                         {metricName: "shardinfo_transfer_failover_latency", metricType: Timer},
		ShardInfoTransferFailoverLatencyHistogram:                     {metricName: "shardinfo_transfer_failover_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ShardInfoTimerFailoverLatencyTimer:                            {metricName: "shardinfo_timer_failover_latency", metricType: Timer},
		ShardInfoTimerFailoverLatencyHistogram:                        {metricName: "shardinfo_timer_failover_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		SyncShardFromRemoteCounter:                                    {metricName: "syncshard_remote_count", metricType: Counter},
		SyncShardFromRemoteFailure:                                    {metricName: "syncshard_remote_failed", metricType: Counter},
		MembershipChangedCounter:                                      {metricName: "membership_changed_count", metricType: Counter},
		NumShardsGauge:                                                {metricName: "numshards_gauge", metricType: Gauge},
		GetEngineForShardErrorCounter:                                 {metricName: "get_engine_for_shard_errors", metricType: Counter},
		GetEngineForShardLatency:                                      {metricName: "get_engine_for_shard_latency", metricType: Timer},
		GetEngineForShardLatencyHistogram:                             {metricName: "get_engine_for_shard_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		RemoveEngineForShardLatency:                                   {metricName: "remove_engine_for_shard_latency", metricType: Timer},
		RemoveEngineForShardLatencyHistogram:                          {metricName: "remove_engine_for_shard_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		CompleteDecisionWithStickyEnabledCounter:                      {metricName: "complete_decision_sticky_enabled_count", metricType: Counter},
		CompleteDecisionWithStickyDisabledCounter:                     {metricName: "complete_decision_sticky_disabled_count", metricType: Counter},
		DecisionHeartbeatTimeoutCounter:                               {metricName: "decision_heartbeat_timeout_count", metricType: Counter},
		HistoryEventNotificationQueueingLatency:                       {metricName: "history_event_notification_queueing_latency", metricType: Timer},
		HistoryEventNotificationQueueingLatencyHistogram:              {metricName: "history_event_notification_queueing_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		HistoryEventNotificationFanoutLatency:                         {metricName: "history_event_notification_fanout_latency", metricType: Timer},
		HistoryEventNotificationFanoutLatencyHistogram:                {metricName: "history_event_notification_fanout_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		HistoryEventNotificationInFlightMessageGauge:                  {metricName: "history_event_notification_inflight_message_gauge", metricType: Gauge},
		HistoryEventNotificationFailDeliveryCount:                     {metricName: "history_event_notification_fail_delivery_count", metricType: Counter},
		EmptyReplicationEventsCounter:                                 {metricName: "empty_replication_events", metricType: Counter},
		DuplicateReplicationEventsCounter:                             {metricName: "duplicate_replication_events", metricType: Counter},
		StaleReplicationEventsCounter:                                 {metricName: "stale_replication_events", metricType: Counter},
		HistoryConflictsCounter:                                       {metricName: "history_conflicts", metricType: Counter},
		CompleteTaskFailedCounter:                                     {metricName: "complete_task_fail_count", metricType: Counter},
		CacheSize:                                                     {metricName: "cache_size", metricType: Timer},
		CacheSizeHistogram:                                            {metricName: "cache_size_counts", metricType: Histogram, buckets: TaskCountBuckets},
		CacheSizeGauge:                                                {metricName: "cache_size_gauge", metricType: Gauge},
		CacheRequests:                                                 {metricName: "cache_requests", metricType: Counter},
		CacheFailures:                                                 {metricName: "cache_errors", metricType: Counter},
		CacheLatency:                                                  {metricName: "cache_latency", metricType: Timer},
		ExponentialCacheLatency:                                       {metricName: "cache_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		CacheHitCounter:                                               {metricName: "cache_hit", metricType: Counter},
		CacheMissCounter:                                              {metricName: "cache_miss", metricType: Counter},
		CacheFullCounter:                                              {metricName: "cache_full", metricType: Counter},
		AcquireLockFailedCounter:                                      {metricName: "acquire_lock_failed", metricType: Counter},
		WorkflowContextCleared:                                        {metricName: "workflow_context_cleared", metricType: Counter},
		WorkflowContextLockLatency:                                    {metricName: "workflow_context_lock_latency", metricType: Timer},
		WorkflowContextLockLatencyHistogram:                           {metricName: "workflow_context_lock_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		MutableStateSize:                                              {metricName: "mutable_state_size", metricType: Timer},
		MutableStateSizeHistogram:                                     {metricName: "mutable_state_size_counts", metricType: Histogram, intExponentialBuckets: Mid8B16MB},
		ExecutionInfoSize:                                             {metricName: "execution_info_size", metricType: Timer},
		ExecutionInfoSizeHistogram:                                    {metricName: "execution_info_size_counts", metricType: Histogram, intExponentialBuckets: Mid8B16MB},
		ActivityInfoSize:                                              {metricName: "activity_info_size", metricType: Timer},
		ActivityInfoSizeHistogram:                                     {metricName: "activity_info_size_counts", metricType: Histogram, intExponentialBuckets: Mid8B16MB},
		TimerInfoSize:                                                 {metricName: "timer_info_size", metricType: Timer},
		TimerInfoSizeHistogram:                                        {metricName: "timer_info_size_counts", metricType: Histogram, intExponentialBuckets: Mid8B16MB},
		ChildInfoSize:                                                 {metricName: "child_info_size", metricType: Timer},
		ChildInfoSizeHistogram:                                        {metricName: "child_info_size_counts", metricType: Histogram, intExponentialBuckets: Mid8B16MB},
		SignalInfoSize:                                                {metricName: "signal_info_size", metricType: Timer},
		SignalInfoSizeHistogram:                                       {metricName: "signal_info_size_counts", metricType: Histogram, intExponentialBuckets: Mid8B16MB},
		BufferedEventsSize:                                            {metricName: "buffered_events_size", metricType: Timer},
		BufferedEventsSizeHistogram:                                   {metricName: "buffered_events_size_counts", metricType: Histogram, intExponentialBuckets: Mid8B16MB},
		ActivityInfoCount:                                             {metricName: "activity_info_count", metricType: Timer},
		ActivityInfoCountHistogram:                                    {metricName: "activity_info_count_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		TimerInfoCount:                                                {metricName: "timer_info_count", metricType: Timer},
		TimerInfoCountHistogram:                                       {metricName: "timer_info_count_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ChildInfoCount:                                                {metricName: "child_info_count", metricType: Timer},
		ChildInfoCountHistogram:                                       {metricName: "child_info_count_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		SignalInfoCount:                                               {metricName: "signal_info_count", metricType: Timer},
		SignalInfoCountHistogram:                                      {metricName: "signal_info_count_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		RequestCancelInfoCount:                                        {metricName: "request_cancel_info_count", metricType: Timer},
		RequestCancelInfoCountHistogram:                               {metricName: "request_cancel_info_count_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		BufferedEventsCount:                                           {metricName: "buffered_events_count", metricType: Timer},
		BufferedEventsCountHistogram:                                  {metricName: "buffered_events_count_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		DeleteActivityInfoCount:                                       {metricName: "delete_activity_info", metricType: Timer},
		DeleteActivityInfoCountHistogram:                              {metricName: "delete_activity_info_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		DeleteTimerInfoCount:                                          {metricName: "delete_timer_info", metricType: Timer},
		DeleteTimerInfoCountHistogram:                                 {metricName: "delete_timer_info_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		DeleteChildInfoCount:                                          {metricName: "delete_child_info", metricType: Timer},
		DeleteChildInfoCountHistogram:                                 {metricName: "delete_child_info_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		DeleteSignalInfoCount:                                         {metricName: "delete_signal_info", metricType: Timer},
		DeleteSignalInfoCountHistogram:                                {metricName: "delete_signal_info_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		DeleteRequestCancelInfoCount:                                  {metricName: "delete_request_cancel_info", metricType: Timer},
		DeleteRequestCancelInfoCountHistogram:                         {metricName: "delete_request_cancel_info_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		WorkflowRetryBackoffTimerCount:                                {metricName: "workflow_retry_backoff_timer", metricType: Counter},
		WorkflowCronBackoffTimerCount:                                 {metricName: "workflow_cron_backoff_timer", metricType: Counter},
		WorkflowCleanupDeleteCount:                                    {metricName: "workflow_cleanup_delete", metricType: Counter},
		WorkflowCleanupArchiveCount:                                   {metricName: "workflow_cleanup_archive", metricType: Counter},
		WorkflowCleanupNopCount:                                       {metricName: "workflow_cleanup_nop", metricType: Counter},
		WorkflowCleanupDeleteHistoryInlineCount:                       {metricName: "workflow_cleanup_delete_history_inline", metricType: Counter},
		WorkflowCleanupTimerTasksSentForDeletionCount:                 {metricName: "workflow_cleanup_timer_tasks_sent_for_deletion", metricType: Counter},
		WorkflowSuccessCount:                                          {metricName: "workflow_success", metricType: Counter},
		WorkflowCancelCount:                                           {metricName: "workflow_cancel", metricType: Counter},
		WorkflowFailedCount:                                           {metricName: "workflow_failed", metricType: Counter},
		WorkflowTimeoutCount:                                          {metricName: "workflow_timeout", metricType: Counter},
		WorkflowTerminateCount:                                        {metricName: "workflow_terminate", metricType: Counter},
		WorkflowContinuedAsNew:                                        {metricName: "workflow_continued_as_new", metricType: Counter},
		WorkflowCompletedUnknownType:                                  {metricName: "workflow_completed_unknown_type", metricType: Counter},
		WorkflowCreationFailedCleanupHaltedTimeoutCount:               {metricName: "workflow_creation_failed_cleanup_halted_timeout_count", metricType: Counter}, // where an attempt to cleanup after wf start failure was halted due to a timeout making it uncertain if it's safe
		WorkflowCreationFailedCleanupUnknownCount:                     {metricName: "workflow_creation_failed_cleanup_unknown_count", metricType: Counter},        // where an attempt to cleanup after wf start failure was halted due to not having enough certainty
		WorkflowCreationFailedCleanupSuccessCount:                     {metricName: "workflow_creation_failed_cleanup_success_count", metricType: Counter},        // where an attempt to cleanup after wf start failure failure was successful
		WorkflowCreationFailedCleanupFailureCount:                     {metricName: "workflow_creation_failed_cleanup_failure_count", metricType: Counter},        // where an attempt to cleanup in failure also resulted in failure
		ArchiverClientSendSignalCount:                                 {metricName: "archiver_client_sent_signal", metricType: Counter},
		ArchiverClientSendSignalFailureCount:                          {metricName: "archiver_client_send_signal_error", metricType: Counter},
		ArchiverClientHistoryRequestCount:                             {metricName: "archiver_client_history_request", metricType: Counter},
		ArchiverClientHistoryInlineArchiveAttemptCount:                {metricName: "archiver_client_history_inline_archive_attempt", metricType: Counter},
		ArchiverClientHistoryInlineArchiveFailureCount:                {metricName: "archiver_client_history_inline_archive_failure", metricType: Counter},
		ArchiverClientHistoryInlineArchiveThrottledCount:              {metricName: "archiver_client_history_inline_archive_throttled", metricType: Counter},
		ArchiverClientVisibilityRequestCount:                          {metricName: "archiver_client_visibility_request", metricType: Counter},
		ArchiverClientVisibilityInlineArchiveAttemptCount:             {metricName: "archiver_client_visibility_inline_archive_attempt", metricType: Counter},
		ArchiverClientVisibilityInlineArchiveFailureCount:             {metricName: "archiver_client_visibility_inline_archive_failure", metricType: Counter},
		ArchiverClientVisibilityInlineArchiveThrottledCount:           {metricName: "archiver_client_visibility_inline_archive_throttled", metricType: Counter},
		ArchiverClientSendSignalCountPerDomain:                        {metricName: "archiver_client_sent_signal_per_domain", metricRollupName: "archiver_client_sent_signal", metricType: Counter},
		ArchiverClientSendSignalFailureCountPerDomain:                 {metricName: "archiver_client_send_signal_error_per_domain", metricRollupName: "archiver_client_send_signal_error", metricType: Counter},
		ArchiverClientHistoryRequestCountPerDomain:                    {metricName: "archiver_client_history_request_per_domain", metricRollupName: "archiver_client_history_request", metricType: Counter},
		ArchiverClientHistoryInlineArchiveAttemptCountPerDomain:       {metricName: "archiver_client_history_inline_archive_attempt_per_domain", metricRollupName: "archiver_client_history_inline_archive_attempt", metricType: Counter},
		ArchiverClientHistoryInlineArchiveFailureCountPerDomain:       {metricName: "archiver_client_history_inline_archive_failure_per_domain", metricRollupName: "archiver_client_history_inline_archive_failure", metricType: Counter},
		ArchiverClientHistoryInlineArchiveThrottledCountPerDomain:     {metricName: "archiver_client_history_inline_archive_throttled_per_domain", metricRollupName: "archiver_client_history_inline_archive_throttled", metricType: Counter},
		ArchiverClientVisibilityRequestCountPerDomain:                 {metricName: "archiver_client_visibility_request_per_domain", metricRollupName: "archiver_client_visibility_request", metricType: Counter},
		ArchiverClientVisibilityInlineArchiveAttemptCountPerDomain:    {metricName: "archiver_client_visibility_inline_archive_attempt_per_domain", metricRollupName: "archiver_client_visibility_inline_archive_attempt", metricType: Counter},
		ArchiverClientVisibilityInlineArchiveFailureCountPerDomain:    {metricName: "archiver_client_visibility_inline_archive_failure_per_domain", metricRollupName: "archiver_client_visibility_inline_archive_failure", metricType: Counter},
		ArchiverClientVisibilityInlineArchiveThrottledCountPerDomain:  {metricName: "archiver_client_visibility_inline_archive_throttled_per_domain", metricRollupName: "archiver_client_visibility_inline_archive_throttled", metricType: Counter},
		LastRetrievedMessageID:                                        {metricName: "last_retrieved_message_id", metricType: Gauge},
		LastProcessedMessageID:                                        {metricName: "last_processed_message_id", metricType: Gauge},
		ReplicationLatency:                                            {metricName: "replication_latency", metricType: Gauge},
		ReplicationTasksApplied:                                       {metricName: "replication_tasks_applied", metricType: Counter},
		ReplicationTasksFailed:                                        {metricName: "replication_tasks_failed", metricType: Counter},
		ReplicationTasksLag:                                           {metricName: "replication_tasks_lag", metricType: Timer},
		ReplicationTasksLagHistogram:                                  {metricName: "replication_tasks_lag_counts", metricType: Histogram, buckets: TaskCountBuckets},
		ReplicationTasksLagGauge:                                      {metricName: "replication_tasks_lag_gauge", metricType: Gauge},
		ReplicationTasksLagRaw:                                        {metricName: "replication_tasks_lag_raw", metricType: Timer},
		ReplicationTasksLagRawHistogram:                               {metricName: "replication_tasks_lag_raw_counts", metricType: Histogram, buckets: TaskCountBuckets},
		ReplicationTasksLagRawGauge:                                   {metricName: "replication_tasks_lag_raw_gauge", metricType: Gauge},
		ReplicationTasksDelay:                                         {metricName: "replication_tasks_delay", metricType: Histogram, buckets: ReplicationTaskDelayBucket},
		ReplicationTasksFetched:                                       {metricName: "replication_tasks_fetched", metricType: Timer},
		ReplicationTasksFetchedHistogram:                              {metricName: "replication_tasks_fetched_counts", metricType: Histogram, buckets: ResponseRowSizeBuckets},
		ReplicationTasksFetchedCounter:                                {metricName: "replication_tasks_fetched_counter", metricType: Counter},
		ReplicationTasksReturned:                                      {metricName: "replication_tasks_returned", metricType: Timer},
		ReplicationTasksReturnedGauge:                                 {metricName: "replication_tasks_returned_gauge", metricType: Gauge},
		ReplicationTasksReturnedCounter:                               {metricName: "replication_tasks_returned_counter", metricType: Counter},
		ReplicationTasksReturnedDiff:                                  {metricName: "replication_tasks_returned_diff", metricType: Timer},
		ReplicationTasksReturnedDiffGauge:                             {metricName: "replication_tasks_returned_diff_gauge", metricType: Gauge},
		ReplicationTasksReturnedDiffCounter:                           {metricName: "replication_tasks_returned_diff_counter", metricType: Counter},
		ReplicationTasksAppliedLatency:                                {metricName: "replication_tasks_applied_latency", metricType: Timer},
		ReplicationTasksAppliedLatencyHistogram:                       {metricName: "replication_tasks_applied_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ReplicationTasksBatchSize:                                     {metricName: "replication_tasks_batch_size", metricType: Gauge},
		ReplicationDynamicTaskBatchSizerDecision:                      {metricName: "replication_dynamic_task_batch_sizer_decision", metricType: Counter},
		ReplicationDLQFailed:                                          {metricName: "replication_dlq_enqueue_failed", metricType: Counter},
		ReplicationDLQMaxLevelGauge:                                   {metricName: "replication_dlq_max_level", metricType: Gauge},
		ReplicationDLQAckLevelGauge:                                   {metricName: "replication_dlq_ack_level", metricType: Gauge},
		ReplicationDLQProbeFailed:                                     {metricName: "replication_dlq_probe_failed", metricType: Counter},
		ReplicationDLQSize:                                            {metricName: "replication_dlq_size", metricType: Gauge},
		ReplicationDLQValidationFailed:                                {metricName: "replication_dlq_validation_failed", metricType: Counter},
		ReplicationMessageTooLargePerShard:                            {metricName: "replication_message_too_large_per_shard", metricType: Counter},
		GetReplicationMessagesForShardLatency:                         {metricName: "get_replication_messages_for_shard", metricType: Timer},
		GetReplicationMessagesForShardLatencyHistogram:                {metricName: "get_replication_messages_for_shard_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		GetDLQReplicationMessagesLatency:                              {metricName: "get_dlq_replication_messages", metricType: Timer},
		GetDLQReplicationMessagesLatencyHistogram:                     {metricName: "get_dlq_replication_messages_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		SignalReapplyDuplicateSkippedCount:                            {metricName: "signal_reapply_duplicate_skipped_count", metricType: Counter},
		AppliedSignalOriginRecordedCount:                              {metricName: "applied_signal_origin_recorded_count", metricType: Counter},
		EventReapplySkippedCount:                                      {metricName: "event_reapply_skipped_count", metricType: Counter},
		DirectQueryDispatchLatency:                                    {metricName: "direct_query_dispatch_latency", metricType: Timer},
		DirectQueryDispatchLatencyHistogram:                           {metricName: "direct_query_dispatch_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		DirectQueryDispatchStickyLatency:                              {metricName: "direct_query_dispatch_sticky_latency", metricType: Timer},
		DirectQueryDispatchStickyLatencyHistogram:                     {metricName: "direct_query_dispatch_sticky_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		DirectQueryDispatchNonStickyLatency:                           {metricName: "direct_query_dispatch_non_sticky_latency", metricType: Timer},
		DirectQueryDispatchNonStickyLatencyHistogram:                  {metricName: "direct_query_dispatch_non_sticky_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		DirectQueryDispatchStickySuccessCount:                         {metricName: "direct_query_dispatch_sticky_success", metricType: Counter},
		DirectQueryDispatchNonStickySuccessCount:                      {metricName: "direct_query_dispatch_non_sticky_success", metricType: Counter},
		DirectQueryDispatchClearStickinessLatency:                     {metricName: "direct_query_dispatch_clear_stickiness_latency", metricType: Timer},
		DirectQueryDispatchClearStickinessLatencyHistogram:            {metricName: "direct_query_dispatch_clear_stickiness_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		DirectQueryDispatchClearStickinessSuccessCount:                {metricName: "direct_query_dispatch_clear_stickiness_success", metricType: Counter},
		DirectQueryDispatchTimeoutBeforeNonStickyCount:                {metricName: "direct_query_dispatch_timeout_before_non_sticky", metricType: Counter},
		DecisionTaskQueryLatency:                                      {metricName: "decision_task_query_latency", metricType: Timer},
		DecisionTaskQueryLatencyHistogram:                             {metricName: "decision_task_query_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ConsistentQueryPerShard:                                       {metricName: "consistent_query_per_shard", metricType: Counter},
		ConsistentQueryTimeoutCount:                                   {metricName: "consistent_query_timeout", metricType: Counter},
		QueryBeforeFirstDecisionCount:                                 {metricName: "query_before_first_decision", metricType: Counter},
		QueryBufferExceededCount:                                      {metricName: "query_buffer_exceeded", metricType: Counter},
		QueryRegistryInvalidStateCount:                                {metricName: "query_registry_invalid_state", metricType: Counter},
		WorkerNotSupportsConsistentQueryCount:                         {metricName: "worker_not_supports_consistent_query", metricType: Counter},
		DecisionStartToCloseTimeoutOverrideCount:                      {metricName: "decision_start_to_close_timeout_overrides", metricType: Counter},
		ReplicationTaskCleanupCount:                                   {metricName: "replication_task_cleanup_count", metricType: Counter},
		ReplicationTaskCleanupFailure:                                 {metricName: "replication_task_cleanup_failed", metricType: Counter},
		ReplicationTaskLatency:                                        {metricName: "replication_task_latency", metricType: Timer},
		ExponentialReplicationTaskLatency:                             {metricName: "replication_task_latency_ns", metricType: Histogram, exponentialBuckets: Mid1ms24h},
		ExponentialReplicationTaskFetchLatency:                        {metricName: "replication_task_fetch_latency_ns", metricType: Histogram, exponentialBuckets: Mid1ms24h},
		ReplicationTasksFetchedSize:                                   {metricName: "replication_tasks_fetched_size", metricType: Histogram, buckets: ResponseRowSizeBuckets},
		MutableStateChecksumMismatch:                                  {metricName: "mutable_state_checksum_mismatch", metricType: Counter},
		MutableStateChecksumInvalidated:                               {metricName: "mutable_state_checksum_invalidated", metricType: Counter},
		MutableStateCorruptionDetected:                                {metricName: "mutable_state_corruption_detected", metricType: Counter},
		MutableStateRebuildChecksumMatch:                              {metricName: "mutable_state_rebuild_checksum_match", metricType: Counter},
		MutableStateRebuildChecksumMismatch:                           {metricName: "mutable_state_rebuild_checksum_mismatch", metricType: Counter},
		WorkflowRepairAttempted:                                       {metricName: "workflow_repair_attempted", metricType: Counter},
		WorkflowRepairSuccess:                                         {metricName: "workflow_repair_success", metricType: Counter},
		WorkflowRepairFailure:                                         {metricName: "workflow_repair_failure", metricType: Counter},
		WorkflowRepairTimeout:                                         {metricName: "workflow_repair_timeout", metricType: Counter},
		WorkflowRepairDuration:                                        {metricName: "workflow_repair_duration_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		FailoverMarkerCount:                                           {metricName: "failover_marker_count", metricType: Gauge},
		FailoverMarkerInsertFailure:                                   {metricName: "failover_marker_insert_failures", metricType: Counter},
		FailoverMarkerNotificationFailure:                             {metricName: "failover_marker_notification_failures", metricType: Counter},
		FailoverMarkerUpdateShardFailure:                              {metricName: "failover_marker_update_shard_failures", metricType: Counter},
		FailoverMarkerCallbackCount:                                   {metricName: "failover_marker_callback_count", metricType: Counter},
		FailoverMarkerDroppedRegressedDomain:                          {metricName: "failover_marker_dropped_regressed_domain", metricType: Counter},
		HistoryFailoverCallbackCount:                                  {metricName: "failover_callback_handler_count", metricType: Counter},
		TransferTasksCount:                                            {metricName: "transfer_tasks_count", metricType: Timer},
		TransferTasksCountHistogram:                                   {metricName: "transfer_tasks_count_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		TimerTasksCount:                                               {metricName: "timer_tasks_count", metricType: Timer},
		TimerTasksCountHistogram:                                      {metricName: "timer_tasks_count_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		ReplicationTasksCount:                                         {metricName: "replication_tasks_count", metricType: Timer},
		ReplicationTasksCountHistogram:                                {metricName: "replication_tasks_count_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		WorkflowVersionCount:                                          {metricName: "workflow_version_count", metricType: Gauge},
		WorkflowTypeCount:                                             {metricName: "workflow_type_count", metricType: Gauge},
		WorkflowStartedCount:                                          {metricName: "workflow_started_count", metricType: Counter},
		LargeHistoryBlobCount:                                         {metricName: "large_history_blob_count", metricType: Counter},
		LargeHistoryEventCount:                                        {metricName: "large_history_event_count", metricType: Counter},
		LargeHistorySizeCount:                                         {metricName: "large_history_size_count", metricType: Counter},
		UpdateWorkflowExecutionCount:                                  {metricName: "update_workflow_execution_count", metricType: Counter},
		WorkflowIDCacheSizeGauge:                                      {metricName: "workflow_id_cache_size", metricType: Gauge},
		WorkflowIDCacheRequestsExternalRatelimitedCounter:             {metricName: "workflow_id_external_requests_ratelimited", metricType: Counter},
		WorkflowIDCacheRequestsExternalMaxRequestsPerSecondsTimer:     {metricName: "workflow_id_external_requests_max_requests_per_seconds", metricType: Timer},
		WorkflowIDCacheRequestsExternalMaxRequestsPerSecondsHistogram: {metricName: "workflow_id_external_requests_max_requests_per_seconds_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		WorkflowIDCacheRequestsInternalMaxRequestsPerSecondsTimer:     {metricName: "workflow_id_internal_requests_max_requests_per_seconds", metricType: Timer},
		WorkflowIDCacheRequestsInternalMaxRequestsPerSecondsHistogram: {metricName: "workflow_id_internal_requests_max_requests_per_seconds_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		WorkflowIDCacheRequestsInternalRatelimitedCounter:             {metricName: "workflow_id_internal_requests_ratelimited", metricType: Counter},
		VirtualQueueCountGauge:                                        {metricName: "virtual_queue_count", metricType: Gauge},
		VirtualQueuePausedGauge:                                       {metricName: "virtual_queue_paused", metricType: Gauge},
		VirtualQueueRunningGauge:                                      {metricName: "virtual_queue_running", metricType: Gauge},
		CachedQueueHitsCounter:                                        {metricName: "cached_queue_hits", metricType: Counter},
		CachedQueueMissesCounter:                                      {metricName: "cached_queue_misses", metricType: Counter},
		CachedQueueSizeHistogram:                                      {metricName: "cached_queue_size", metricType: Histogram, buckets: TaskCountBuckets},
		CachedQueueShadowMismatchCounter:                              {metricName: "cached_queue_shadow_mismatch", metricType: Counter},
		CachedQueueInjectAttemptCounter:                               {metricName: "cached_queue_inject_attempt", metricType: Counter},
		CachedQueueDroppedFutureTimerTasksDurationHistogram:           {metricName: "cached_queue_dropped_future_timer_tasks_duration_ns", metricType: Histogram, exponentialBuckets: Mid1ms24h},
		CachedQueuePrefetchSuccessCounter:                             {metricName: "cached_queue_prefetch_success", metricType: Counter},
		CachedQueuePrefetchFailureCounter:                             {metricName: "cached_queue_prefetch_failure", metricType: Counter},
		CachedQueuePrefetchGapDetectedCounter:                         {metricName: "cached_queue_prefetch_gap_detected", metricType: Counter},
		CachedQueuePrefetchLatency:                                    {metricName: "cached_queue_prefetch_latency", metricType: Timer},
		CachedQueuePrefetchLatencyHistogram:                           {metricName: "cached_queue_prefetch_latency_ns", metricType: Histogram, exponentialBuckets: Mid1ms24h},
	},
	Matching: {
		PollSuccessPerTaskListCounter:                                    {metricName: "poll_success_per_tl", metricRollupName: "poll_success"},
		PollTimeoutPerTaskListCounter:                                    {metricName: "poll_timeouts_per_tl", metricRollupName: "poll_timeouts"},
		PollSuccessWithSyncPerTaskListCounter:                            {metricName: "poll_success_sync_per_tl", metricRollupName: "poll_success_sync"},
		LeaseRequestPerTaskListCounter:                                   {metricName: "lease_requests_per_tl", metricRollupName: "lease_requests"},
		LeaseFailurePerTaskListCounter:                                   {metricName: "lease_failures_per_tl", metricRollupName: "lease_failures"},
		ConditionFailedErrorPerTaskListCounter:                           {metricName: "condition_failed_errors_per_tl", metricRollupName: "condition_failed_errors"},
		RespondQueryTaskFailedPerTaskListCounter:                         {metricName: "respond_query_failed_per_tl", metricRollupName: "respond_query_failed"},
		SyncThrottlePerTaskListCounter:                                   {metricName: "sync_throttle_count_per_tl", metricRollupName: "sync_throttle_count"},
		BufferThrottlePerTaskListCounter:                                 {metricName: "buffer_throttle_count_per_tl", metricRollupName: "buffer_throttle_count"},
		BufferUnknownTaskDispatchError:                                   {metricName: "buffer_unknown_task_dispatch_error_per_tl", metricRollupName: "buffer_unknown_task_dispatch_error"},
		BufferIsolationGroupRedirectCounter:                              {metricName: "buffer_isolation_group_redirected_per_tl", metricRollupName: "buffer_isolation_group_redirected"},
		BufferIsolationGroupRedirectFailureCounter:                       {metricName: "buffer_isolation_group_redirect_failure_per_tl", metricRollupName: "buffer_isolation_group_redirect_failure"},
		BufferIsolationGroupMisconfiguredCounter:                         {metricName: "buffer_isolation_group_misconfigured_failure_per_tl", metricRollupName: "buffer_isolation_group_misconfigured_failure"},
		ExpiredTasksPerTaskListCounter:                                   {metricName: "tasks_expired_per_tl", metricRollupName: "tasks_expired"},
		ForwardedPerTaskListCounter:                                      {metricName: "forwarded_per_tl", metricRollupName: "forwarded"},
		ForwardTaskCallsPerTaskList:                                      {metricName: "forward_task_calls_per_tl", metricRollupName: "forward_task_calls"},
		ForwardTaskErrorsPerTaskList:                                     {metricName: "forward_task_errors_per_tl", metricRollupName: "forward_task_errors"},
		SyncMatchForwardTaskThrottleErrorPerTasklist:                     {metricName: "sync_forward_task_throttle_errors_per_tl", metricRollupName: "sync_forward_task_throttle_errors"},
		AsyncMatchForwardTaskThrottleErrorPerTasklist:                    {metricName: "async_forward_task_throttle_errors_per_tl", metricRollupName: "async_forward_task_throttle_errors"},
		ForwardQueryCallsPerTaskList:                                     {metricName: "forward_query_calls_per_tl", metricRollupName: "forward_query_calls"},
		ForwardQueryErrorsPerTaskList:                                    {metricName: "forward_query_errors_per_tl", metricRollupName: "forward_query_errors"},
		ForwardPollCallsPerTaskList:                                      {metricName: "forward_poll_calls_per_tl", metricRollupName: "forward_poll_calls"},
		ForwardPollErrorsPerTaskList:                                     {metricName: "forward_poll_errors_per_tl", metricRollupName: "forward_poll_errors"},
		SyncMatchLatencyPerTaskList:                                      {metricName: "syncmatch_latency_per_tl", metricRollupName: "syncmatch_latency", metricType: Timer},
		SyncMatchLatencyPerTaskListHistogram:                             {metricName: "syncmatch_latency_per_tl_ns", metricRollupName: "syncmatch_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		AsyncMatchLatencyPerTaskList:                                     {metricName: "asyncmatch_latency_per_tl", metricRollupName: "asyncmatch_latency", metricType: Timer},
		AsyncMatchLatencyPerTaskListHistogram:                            {metricName: "asyncmatch_latency_per_tl_ns", metricRollupName: "asyncmatch_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		AsyncMatchDispatchTimeoutCounterPerTaskList:                      {metricName: "asyncmatch_dispatch_timeouts_per_tl", metricRollupName: "asyncmatch_dispatch_timeouts"},
		ForwardTaskLatencyPerTaskList:                                    {metricName: "forward_task_latency_per_tl", metricRollupName: "forward_task_latency", metricType: Timer},
		ForwardTaskLatencyPerTaskListHistogram:                           {metricName: "forward_task_latency_per_tl_ns", metricRollupName: "forward_task_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ForwardQueryLatencyPerTaskList:                                   {metricName: "forward_query_latency_per_tl", metricRollupName: "forward_query_latency", metricType: Timer},
		ForwardQueryLatencyPerTaskListHistogram:                          {metricName: "forward_query_latency_per_tl_ns", metricRollupName: "forward_query_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ForwardPollLatencyPerTaskList:                                    {metricName: "forward_poll_latency_per_tl", metricRollupName: "forward_poll_latency", metricType: Timer},
		ForwardPollLatencyPerTaskListHistogram:                           {metricName: "forward_poll_latency_per_tl_ns", metricRollupName: "forward_poll_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		LocalToLocalMatchPerTaskListCounter:                              {metricName: "local_to_local_matches_per_tl", metricRollupName: "local_to_local_matches"},
		LocalToRemoteMatchPerTaskListCounter:                             {metricName: "local_to_remote_matches_per_tl", metricRollupName: "local_to_remote_matches"},
		RemoteToLocalMatchPerTaskListCounter:                             {metricName: "remote_to_local_matches_per_tl", metricRollupName: "remote_to_local_matches"},
		RemoteToRemoteMatchPerTaskListCounter:                            {metricName: "remote_to_remote_matches_per_tl", metricRollupName: "remote_to_remote_matches"},
		IsolationTaskMatchPerTaskListCounter:                             {metricName: "isolation_task_matches_per_tl", metricType: Counter},
		IsolationSuccessPerTaskListCounter:                               {metricName: "isolation_success_per_tl", metricRollupName: "isolation_success"},
		PollerPerTaskListCounter:                                         {metricName: "poller_count_per_tl", metricRollupName: "poller_count"},
		PollerInvalidIsolationGroupCounter:                               {metricName: "poller_invalid_isolation_group_per_tl", metricType: Counter},
		TaskListPartitionUpdateFailedCounter:                             {metricName: "tasklist_partition_update_failed_per_tl", metricType: Counter},
		TaskListManagersGauge:                                            {metricName: "tasklist_managers", metricType: Gauge},
		TaskLagPerTaskListGauge:                                          {metricName: "task_lag_per_tl", metricType: Gauge},
		TaskBacklogPerTaskListGauge:                                      {metricName: "task_backlog_per_tl", metricType: Gauge},
		TaskCountPerTaskListGauge:                                        {metricName: "task_count_per_tl", metricType: Gauge},
		RateLimitPerTaskListGauge:                                        {metricName: "rate_limit_per_tl", metricType: Gauge},
		SyncMatchLocalPollLatencyPerTaskList:                             {metricName: "syncmatch_local_poll_latency_per_tl", metricRollupName: "syncmatch_local_poll_latency", metricType: Timer},
		SyncMatchLocalPollLatencyPerTaskListHistogram:                    {metricName: "syncmatch_local_poll_latency_per_tl_ns", metricRollupName: "syncmatch_local_poll_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		SyncMatchForwardPollLatencyPerTaskList:                           {metricName: "syncmatch_forward_poll_latency_per_tl", metricRollupName: "syncmatch_forward_poll_latency", metricType: Timer},
		SyncMatchForwardPollLatencyPerTaskListHistogram:                  {metricName: "syncmatch_forward_poll_latency_per_tl_ns", metricRollupName: "syncmatch_forward_poll_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		AsyncMatchLocalPollCounterPerTaskList:                            {metricName: "asyncmatch_local_poll_per_tl", metricRollupName: "asyncmatch_local_poll"},
		AsyncMatchLocalPollAttemptPerTaskList:                            {metricName: "asyncmatch_local_poll_attempt_per_tl", metricRollupName: "asyncmatch_local_poll_attempt", metricType: Timer},
		AsyncMatchLocalPollAttemptPerTaskListHistogram:                   {metricName: "asyncmatch_local_poll_attempt_per_tl_counts", metricRollupName: "asyncmatch_local_poll_attempt_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		AsyncMatchLocalPollLatencyPerTaskList:                            {metricName: "asyncmatch_local_poll_latency_per_tl", metricRollupName: "asyncmatch_local_poll_latency", metricType: Timer},
		AsyncMatchLocalPollLatencyPerTaskListHistogram:                   {metricName: "asyncmatch_local_poll_latency_per_tl_ns", metricRollupName: "asyncmatch_local_poll_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		AsyncMatchForwardPollCounterPerTaskList:                          {metricName: "asyncmatch_forward_poll_per_tl", metricRollupName: "asyncmatch_forward_poll"},
		AsyncMatchForwardPollAttemptPerTaskList:                          {metricName: "asyncmatch_forward_poll_attempt_per_tl", metricRollupName: "asyncmatch_forward_poll_attempt", metricType: Timer},
		AsyncMatchForwardPollAttemptPerTaskListHistogram:                 {metricName: "asyncmatch_forward_poll_attempt_per_tl_counts", metricRollupName: "asyncmatch_forward_poll_attempt_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		AsyncMatchForwardPollLatencyPerTaskList:                          {metricName: "asyncmatch_forward_poll_latency_per_tl", metricRollupName: "asyncmatch_forward_poll_latency", metricType: Timer},
		AsyncMatchForwardPollLatencyPerTaskListHistogram:                 {metricName: "asyncmatch_forward_poll_latency_per_tl_ns", metricRollupName: "asyncmatch_forward_poll_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		AsyncMatchLocalPollAfterForwardFailedCounterPerTaskList:          {metricName: "asyncmatch_local_poll_after_forward_failed_per_tl", metricRollupName: "asyncmatch_local_poll_after_forward_failed"},
		AsyncMatchLocalPollAfterForwardFailedAttemptPerTaskList:          {metricName: "asyncmatch_local_poll_after_forward_failed_attempt_per_tl", metricRollupName: "asyncmatch_local_poll_after_forward_failed_attempt", metricType: Timer},
		AsyncMatchLocalPollAfterForwardFailedAttemptPerTaskListHistogram: {metricName: "asyncmatch_local_poll_after_forward_failed_attempt_per_tl_counts", metricRollupName: "asyncmatch_local_poll_after_forward_failed_attempt_counts", metricType: Histogram, intExponentialBuckets: Mid1To16k},
		AsyncMatchLocalPollAfterForwardFailedLatencyPerTaskList:          {metricName: "asyncmatch_local_poll_after_forward_failed_latency_per_tl", metricRollupName: "asyncmatch_local_poll_after_forward_failed_latency", metricType: Timer},
		AsyncMatchLocalPollAfterForwardFailedLatencyPerTaskListHistogram: {metricName: "asyncmatch_local_poll_after_forward_failed_latency_per_tl_ns", metricRollupName: "asyncmatch_local_poll_after_forward_failed_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		PollLocalMatchLatencyPerTaskList:                                 {metricName: "poll_local_match_latency_per_tl", metricRollupName: "poll_local_match_latency", metricType: Timer},
		PollLocalMatchLatencyPerTaskListHistogram:                        {metricName: "poll_local_match_latency_per_tl_ns", metricRollupName: "poll_local_match_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		PollForwardMatchLatencyPerTaskList:                               {metricName: "poll_forward_match_latency_per_tl", metricRollupName: "poll_forward_match_latency", metricType: Timer},
		PollForwardMatchLatencyPerTaskListHistogram:                      {metricName: "poll_forward_match_latency_per_tl_ns", metricRollupName: "poll_forward_match_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		PollLocalMatchAfterForwardFailedLatencyPerTaskList:               {metricName: "poll_local_match_after_forward_failed_latency_per_tl", metricRollupName: "poll_local_match_after_forward_failed_latency", metricType: Timer},
		PollLocalMatchAfterForwardFailedLatencyPerTaskListHistogram:      {metricName: "poll_local_match_after_forward_failed_latency_per_tl_ns", metricRollupName: "poll_local_match_after_forward_failed_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		PollDecisionTaskAlreadyStartedCounterPerTaskList:                 {metricName: "poll_decision_task_already_started_per_tl", metricType: Counter},
		PollActivityTaskAlreadyStartedCounterPerTaskList:                 {metricName: "poll_activity_task_already_started_per_tl", metricType: Counter},
		TaskListReadWritePartitionMismatchGauge:                          {metricName: "tasklist_read_write_partition_mismatch", metricType: Gauge},
		TaskListPollerPartitionMismatchGauge:                             {metricName: "tasklist_poller_partition_mismatch", metricType: Gauge},
		EstimatedAddTaskQPSGauge:                                         {metricName: "estimated_add_task_qps_per_tl", metricType: Gauge},
		TaskListPartitionUpscaleThresholdGauge:                           {metricName: "tasklist_partition_upscale_threshold", metricType: Gauge},
		TaskListPartitionDownscaleThresholdGauge:                         {metricName: "tasklist_partition_downscale_threshold", metricType: Gauge},
		StandbyClusterTasksCompletedCounterPerTaskList:                   {metricName: "standby_cluster_tasks_completed_per_tl", metricType: Counter},
		StandbyClusterTasksNotStartedCounterPerTaskList:                  {metricName: "standby_cluster_tasks_not_started_per_tl", metricType: Counter},
		StandbyClusterTasksCompletionFailurePerTaskList:                  {metricName: "standby_cluster_tasks_completion_failure_per_tl", metricType: Counter},
		TaskIsolationLeakPerTaskList:                                     {metricName: "task_isolation_leak_per_tl", metricRollupName: "task_isolation_leak"},
		PartitionUpscale:                                                 {metricName: "partition_upscale_per_tl", metricRollupName: "partition_upscale"},
		PartitionDownscale:                                               {metricName: "partition_downscale_per_tl", metricRollupName: "partition_downscale"},
		PartitionDrained:                                                 {metricName: "partition_drained_per_tl", metricRollupName: "partition_drained"},
		IsolationRebalance:                                               {metricName: "isolation_rebalance_per_tl", metricRollupName: "isolation_rebalance"},
		IsolationGroupStartedPolling:                                     {metricName: "ig_started_polling_per_tl", metricRollupName: "ig_started_polling"},
		IsolationGroupStoppedPolling:                                     {metricName: "ig_stopped_polling_per_tl", metricRollupName: "ig_stopped_polling"},
		IsolationGroupUpscale:                                            {metricName: "ig_upscale_per_tl", metricRollupName: "ig_upscale"},
		IsolationGroupDownscale:                                          {metricName: "ig_downscale_per_tl", metricRollupName: "ig_downscale"},
		IsolationGroupPartitionsGauge:                                    {metricName: "ig_partitions_per_tl", metricType: Gauge},
	},
	Worker: {
		ReplicatorMessages:                              {metricName: "replicator_messages"},
		ReplicatorFailures:                              {metricName: "replicator_errors"},
		ReplicatorMessagesDropped:                       {metricName: "replicator_messages_dropped"},
		ReplicatorLatency:                               {metricName: "replicator_latency", metricType: Timer},
		ReplicatorLatencyHistogram:                      {metricName: "replicator_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ReplicatorDLQFailures:                           {metricName: "replicator_dlq_enqueue_fails", metricType: Counter},
		ESProcessorRequests:                             {metricName: "es_processor_requests"},
		ESProcessorRetries:                              {metricName: "es_processor_retries"},
		ESProcessorFailures:                             {metricName: "es_processor_errors"},
		ESProcessorCorruptedData:                        {metricName: "es_processor_corrupted_data"},
		ESProcessorProcessMsgLatency:                    {metricName: "es_processor_process_msg_latency", metricType: Timer},
		ESProcessorProcessMsgLatencyHistogram:           {metricName: "es_processor_process_msg_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		IndexProcessorCorruptedData:                     {metricName: "index_processor_corrupted_data"},
		IndexProcessorProcessMsgLatency:                 {metricName: "index_processor_process_msg_latency", metricType: Timer},
		IndexProcessorProcessMsgLatencyHistogram:        {metricName: "index_processor_process_msg_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ArchiverNonRetryableErrorCount:                  {metricName: "archiver_non_retryable_error"},
		ArchiverStartedCount:                            {metricName: "archiver_started"},
		ArchiverStoppedCount:                            {metricName: "archiver_stopped"},
		ArchiverCoroutineStartedCount:                   {metricName: "archiver_coroutine_started"},
		ArchiverCoroutineStoppedCount:                   {metricName: "archiver_coroutine_stopped"},
		ArchiverHandleHistoryRequestLatency:             {metricName: "archiver_handle_history_request_latency", metricType: Timer},
		ArchiverHandleHistoryRequestLatencyHistogram:    {metricName: "archiver_handle_history_request_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ArchiverHandleVisibilityRequestLatency:          {metricName: "archiver_handle_visibility_request_latency", metricType: Timer},
		ArchiverHandleVisibilityRequestLatencyHistogram: {metricName: "archiver_handle_visibility_request_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ArchiverUploadWithRetriesLatency:                {metricName: "archiver_upload_with_retries_latency", metricType: Timer},
		ArchiverUploadWithRetriesLatencyHistogram:       {metricName: "archiver_upload_with_retries_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ArchiverDeleteWithRetriesLatency:                {metricName: "archiver_delete_with_retries_latency", metricType: Timer},
		ArchiverDeleteWithRetriesLatencyHistogram:       {metricName: "archiver_delete_with_retries_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		ArchiverUploadFailedAllRetriesCount:             {metricName: "archiver_upload_failed_all_retries"},
		ArchiverUploadSuccessCount:                      {metricName: "archiver_upload_success"},
		ArchiverDeleteFailedAllRetriesCount:             {metricName: "archiver_delete_failed_all_retries"},
		ArchiverDeleteSuccessCount:                      {metricName: "archiver_delete_success"},
		ArchiverHandleVisibilityFailedAllRetiresCount:   {metricName: "archiver_handle_visibility_failed_all_retries"},
		ArchiverHandleVisibilitySuccessCount:            {metricName: "archiver_handle_visibility_success"},
		ArchiverBacklogSizeGauge:                        {metricName: "archiver_backlog_size"},
		ArchiverPumpTimeoutCount:                        {metricName: "archiver_pump_timeout"},
		ArchiverPumpSignalThresholdCount:                {metricName: "archiver_pump_signal_threshold"},
		ArchiverPumpTimeoutWithoutSignalsCount:          {metricName: "archiver_pump_timeout_without_signals"},
		ArchiverPumpSignalChannelClosedCount:            {metricName: "archiver_pump_signal_channel_closed"},
		ArchiverWorkflowStartedCount:                    {metricName: "archiver_workflow_started"},
		ArchiverNumPumpedRequestsCount:                  {metricName: "archiver_num_pumped_requests"},
		ArchiverNumHandledRequestsCount:                 {metricName: "archiver_num_handled_requests"},
		ArchiverPumpedNotEqualHandledCount:              {metricName: "archiver_pumped_not_equal_handled"},
		ArchiverHandleAllRequestsLatency:                {metricName: "archiver_handle_all_requests_latency"},
		ArchiverWorkflowStoppingCount:                   {metricName: "archiver_workflow_stopping"},
		TaskProcessedCount:                              {metricName: "task_processed", metricType: Gauge},
		TaskDeletedCount:                                {metricName: "task_deleted", metricType: Gauge},
		TaskListProcessedCount:                          {metricName: "tasklist_processed", metricType: Gauge},
		TaskListDeletedCount:                            {metricName: "tasklist_deleted", metricType: Gauge},
		TaskListOutstandingCount:                        {metricName: "tasklist_outstanding", metricType: Gauge},
		ExecutionsOutstandingCount:                      {metricName: "executions_outstanding", metricType: Gauge},
		StartedCount:                                    {metricName: "started", metricType: Counter},
		StoppedCount:                                    {metricName: "stopped", metricType: Counter},
		ExecutorTasksDeferredCount:                      {metricName: "executor_deferred", metricType: Counter},
		ExecutorTasksDroppedCount:                       {metricName: "executor_dropped", metricType: Counter},
		BatcherProcessorSuccess:                         {metricName: "batcher_processor_requests", metricType: Counter},
		BatcherProcessorFailures:                        {metricName: "batcher_processor_errors", metricType: Counter},
		HistoryScavengerSuccessCount:                    {metricName: "scavenger_success", metricType: Counter},
		HistoryScavengerErrorCount:                      {metricName: "scavenger_errors", metricType: Counter},
		HistoryScavengerSkipCount:                       {metricName: "scavenger_skips", metricType: Counter},
		DomainReplicationEnqueueDLQCount:                {metricName: "domain_replication_dlq_enqueue_requests", metricType: Counter},
		ScannerExecutionsGauge:                          {metricName: "scanner_executions", metricType: Gauge},
		ScannerCorruptedGauge:                           {metricName: "scanner_corrupted", metricType: Gauge},
		ScannerCheckFailedGauge:                         {metricName: "scanner_check_failed", metricType: Gauge},
		ScannerCorruptionByTypeGauge:                    {metricName: "scanner_corruption_by_type", metricType: Gauge},
		ScannerCorruptedOpenExecutionGauge:              {metricName: "scanner_corrupted_open_execution", metricType: Gauge},
		ScannerShardSizeMaxGauge:                        {metricName: "scanner_shard_size_max", metricType: Gauge},
		ScannerShardSizeMedianGauge:                     {metricName: "scanner_shard_size_median", metricType: Gauge},
		ScannerShardSizeMinGauge:                        {metricName: "scanner_shard_size_min", metricType: Gauge},
		ScannerShardSizeNinetyGauge:                     {metricName: "scanner_shard_size_ninety", metricType: Gauge},
		ScannerShardSizeSeventyFiveGauge:                {metricName: "scanner_shard_size_seventy_five", metricType: Gauge},
		ScannerShardSizeTwentyFiveGauge:                 {metricName: "scanner_shard_size_twenty_five", metricType: Gauge},
		ScannerShardSizeTenGauge:                        {metricName: "scanner_shard_size_ten", metricType: Gauge},
		ShardScannerScan:                                {metricName: "shardscanner_scan", metricType: Counter},
		ShardScannerFix:                                 {metricName: "shardscanner_fix", metricType: Counter},
		DataCorruptionWorkflowFailure:                   {metricName: "data_corruption_workflow_failure", metricType: Counter},
		DataCorruptionWorkflowSuccessCount:              {metricName: "data_corruption_workflow_success", metricType: Counter},
		DataCorruptionWorkflowCount:                     {metricName: "data_corruption_workflow_count", metricType: Counter},
		DataCorruptionWorkflowSkipCount:                 {metricName: "data_corruption_workflow_skips", metricType: Counter},
		ESAnalyzerNumStuckWorkflowsDiscovered:           {metricName: "es_analyzer_num_stuck_workflows_discovered", metricType: Counter},
		ESAnalyzerNumStuckWorkflowsRefreshed:            {metricName: "es_analyzer_num_stuck_workflows_refreshed", metricType: Counter},
		ESAnalyzerNumStuckWorkflowsFailedToRefresh:      {metricName: "es_analyzer_num_stuck_workflows_failed_to_refresh", metricType: Counter},
		ESAnalyzerNumLongRunningWorkflows:               {metricName: "es_analyzer_num_long_running_workflows", metricType: Counter},
		AsyncWorkflowConsumerCount:                      {metricName: "async_workflow_consumer_count", metricType: Gauge},
		AsyncWorkflowProcessMsgLatency:                  {metricName: "async_workflow_process_msg_latency", metricType: Timer},
		AsyncWorkflowProcessMsgLatencyHistogram:         {metricName: "async_workflow_process_msg_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		AsyncWorkflowFailureCorruptMsgCount:             {metricName: "async_workflow_failure_corrupt_msg", metricType: Counter},
		AsyncWorkflowFailureByFrontendCount:             {metricName: "async_workflow_failure_by_frontend", metricType: Counter},
		AsyncWorkflowSuccessCount:                       {metricName: "async_workflow_success", metricType: Counter},
		DiagnosticsWorkflowStartedCount:                 {metricName: "diagnostics_workflow_count", metricType: Counter},
		DiagnosticsWorkflowSuccess:                      {metricName: "diagnostics_workflow_success", metricType: Counter},
		DiagnosticsWorkflowExecutionLatency:             {metricName: "diagnostics_workflow_execution_latency", metricType: Timer},
		DiagnosticsWorkflowExecutionLatencyHistogram:    {metricName: "diagnostics_workflow_execution_latency_ns", metricType: Histogram, exponentialBuckets: Low1ms100s},
		SchedulerWorkerActiveGauge:                      {metricName: "scheduler_worker_active_gauge", metricType: Gauge},
		SchedulerWorkerStartedCount:                     {metricName: "scheduler_worker_started_count", metricType: Counter},
		SchedulerWorkerStoppedCount:                     {metricName: "scheduler_worker_stopped_count", metricType: Counter},
		SchedulerWorkerStartErrorsCountPerDomain:        {metricName: "scheduler_worker_start_errors_count_per_domain", metricType: Counter},
		SchedulerWorkerRefreshLatencyHistogram:          {metricName: "scheduler_worker_refresh_latency_ns", metricType: Histogram, exponentialBuckets: Default1ms100s},
		SchedulerWorkerLookupFailuresCount:              {metricName: "scheduler_worker_lookup_failures_count", metricType: Counter},
		SchedulerWorkerDomainCoverageCount:              {metricName: "scheduler_worker_domain_coverage_count", metricType: Counter},
		SchedulerFireStartedCountPerDomain:              {metricName: "scheduler_fire_started_per_domain", metricType: Counter},
		SchedulerFireSkippedCountPerDomain:              {metricName: "scheduler_fire_skipped_per_domain", metricType: Counter},
		SchedulerFireBufferedCountPerDomain:             {metricName: "scheduler_fire_buffered_per_domain", metricType: Counter},
		SchedulerFireAlreadyRunningCountPerDomain:       {metricName: "scheduler_fire_already_running_per_domain", metricType: Counter},
		SchedulerFireErrorCountPerDomain:                {metricName: "scheduler_fire_error_per_domain", metricType: Counter},
		SchedulerFireLatencyPerDomainHistogram:          {metricName: "scheduler_fire_latency_per_domain_ns", metricType: Histogram, exponentialBuckets: Default1ms100s},
		SchedulerOverlapCancelCountPerDomain:            {metricName: "scheduler_overlap_cancel_per_domain", metricType: Counter},
		SchedulerOverlapTerminateCountPerDomain:         {metricName: "scheduler_overlap_terminate_per_domain", metricType: Counter},
	},
}

var (
	// PersistenceLatencyBuckets contains duration buckets for measuring persistence latency
	PersistenceLatencyBuckets = tally.DurationBuckets([]time.Duration{
		1 * time.Millisecond,
		2 * time.Millisecond,
		3 * time.Millisecond,
		4 * time.Millisecond,
		5 * time.Millisecond,
		6 * time.Millisecond,
		7 * time.Millisecond,
		8 * time.Millisecond,
		9 * time.Millisecond,
		10 * time.Millisecond,
		12 * time.Millisecond,
		15 * time.Millisecond,
		17 * time.Millisecond,
		20 * time.Millisecond,
		25 * time.Millisecond,
		30 * time.Millisecond,
		35 * time.Millisecond,
		40 * time.Millisecond,
		50 * time.Millisecond,
		60 * time.Millisecond,
		70 * time.Millisecond,
		80 * time.Millisecond,
		90 * time.Millisecond,
		100 * time.Millisecond,
		120 * time.Millisecond,
		150 * time.Millisecond,
		170 * time.Millisecond,
		200 * time.Millisecond,
		250 * time.Millisecond,
		300 * time.Millisecond,
		400 * time.Millisecond,
		500 * time.Millisecond,
		600 * time.Millisecond,
		700 * time.Millisecond,
		800 * time.Millisecond,
		900 * time.Millisecond,
		1 * time.Second,
		2 * time.Second,
		3 * time.Second,
		4 * time.Second,
		5 * time.Second,
		6 * time.Second,
		7 * time.Second,
		8 * time.Second,
		9 * time.Second,
		10 * time.Second,
		12 * time.Second,
		15 * time.Second,
		20 * time.Second,
		25 * time.Second,
		30 * time.Second,
		35 * time.Second,
		40 * time.Second,
		50 * time.Second,
		60 * time.Second,
	})

	// ReplicationTaskDelayBucket contains buckets for replication task delay
	ReplicationTaskDelayBucket = tally.DurationBuckets([]time.Duration{
		0 * time.Second, // zero value is needed for the first bucket
		1 * time.Second,
		10 * time.Second,
		1 * time.Minute,
		5 * time.Minute,
		10 * time.Minute,
		30 * time.Minute,
		1 * time.Hour,
		2 * time.Hour,
		6 * time.Hour,
		12 * time.Hour,
		24 * time.Hour,
		36 * time.Hour,
		48 * time.Hour,
		72 * time.Hour,
		96 * time.Hour,
		120 * time.Hour,
		144 * time.Hour,
		168 * time.Hour, // one week
	})

	HistoryTaskLatencyBuckets = tally.DurationBuckets([]time.Duration{
		1 * time.Millisecond,
		5 * time.Millisecond,
		10 * time.Millisecond,
		20 * time.Millisecond,
		50 * time.Millisecond,
		100 * time.Millisecond,
		200 * time.Millisecond,
		250 * time.Millisecond,
		500 * time.Millisecond,
		1 * time.Second,
		2 * time.Second,
		5 * time.Second,
		10 * time.Second,
		30 * time.Second,
		1 * time.Minute,
		5 * time.Minute,
		10 * time.Minute,
		1 * time.Hour,
	})
)

// GlobalRatelimiterUsageHistogram contains buckets for tracking how many ratelimiters are
// in which various states (startup, healthy, failing, as well as aggregator-side quantities, deleted, etc).
//
// this is intended for coarse scale checking, not alerting, so the buckets
// should be considered unstable and can be changed whenever desired.
var GlobalRatelimiterUsageHistogram = append(
	tally.ValueBuckets{0},                              // need an explicit 0 or zero is reported as 1
	tally.MustMakeExponentialValueBuckets(1, 2, 17)..., // 1..65536
)

// ResponseRowSizeBuckets contains buckets for tracking how many rows are returned per persistence operation
var ResponseRowSizeBuckets = append(
	tally.ValueBuckets{0},                              // need an explicit 0 or zero is reported as 1
	tally.MustMakeExponentialValueBuckets(1, 2, 17)..., // 1..65536
)

// TaskCountBuckets contains buckets for tracking task counts that can reach into the millions,
// such as replication lag measured as task ID distance (2^20 = 1,048,576).
var TaskCountBuckets = append(
	tally.ValueBuckets{0},                              // need an explicit 0 or zero is reported as 1
	tally.MustMakeExponentialValueBuckets(1, 2, 21)..., // 1..1048576
)

// DomainCacheUpdateBuckets contain metric results for domain update operations
var DomainCacheUpdateBuckets = append(
	tally.ValueBuckets{0},                              // need an explicit 0 or zero is reported as 1
	tally.MustMakeExponentialValueBuckets(1, 2, 17)..., // 1..65536
)

// ResponsePayloadSizeBuckets contains buckets for tracking the size of the payload returned per persistence operation
var ResponsePayloadSizeBuckets = append(
	tally.ValueBuckets{0},                                 // need an explicit 0 or zero is reported as 1
	tally.MustMakeExponentialValueBuckets(1024, 2, 20)..., // 1kB..1GB
)

// WorkflowAgeDaysBuckets contains day-granularity buckets (0 through 31) for tracking queried workflow age
var WorkflowAgeDaysBuckets = tally.MustMakeLinearValueBuckets(0, 1, 32)

// ExponentialDurationBuckets is a set of exponential duration buckets
var ExponentialDurationBuckets = func() tally.DurationBuckets {
	// generate 79 buckets, starting from 1ms, with a factor of 2^0.25
	buckets, err := tally.ExponentialDurationBuckets(1*time.Millisecond, math.Pow(2, 0.25), 79)
	if err != nil {
		panic(err)
	}
	// add a 0 bucket to the beginning
	buckets = append([]time.Duration{0}, buckets...)
	return buckets
}()

// ErrorClass is an enum to help with classifying SLA vs. non-SLA errors (SLA = "service level agreement")
type ErrorClass uint8

const (
	// NoError indicates that there is no error (error should be nil)
	NoError = ErrorClass(iota)
	// UserError indicates that this is NOT an SLA-reportable error
	UserError
	// InternalError indicates that this is an SLA-reportable error
	InternalError
)

// Empty returns true if the metricName is an empty string
func (mn MetricName) Empty() bool {
	return mn == ""
}

// String returns string representation of this metric name
func (mn MetricName) String() string {
	return string(mn)
}
