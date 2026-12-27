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

//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination context_mock.go -package shard github.com/uber/cadence/history/shard/context Context

package shard

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/activecluster"
	"github.com/uber/cadence/common/backoff"
	"github.com/uber/cadence/common/cache"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/cluster"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/engine"
	"github.com/uber/cadence/service/history/events"
	"github.com/uber/cadence/service/history/resource"
	"github.com/uber/cadence/service/history/simulation"
)

type (
	// Context represents a history engine shard
	Context interface {
		GetShardID() int
		GetService() resource.Resource
		GetExecutionManager() persistence.ExecutionManager
		GetHistoryManager() persistence.HistoryManager
		GetDomainCache() cache.DomainCache
		GetActiveClusterManager() activecluster.Manager
		GetClusterMetadata() cluster.Metadata
		GetConfig() *config.Config
		// GetRangeID returns the shard's current rangeID, read atomically.
		GetRangeID() int64
		GetEventsCache() events.Cache
		// GetLogger returns a logger tagged with this shard (history item includes shard-id).
		// Prefer it for work scoped to a shard so logs remain attributable when downstream adds tags.
		GetLogger() log.Logger
		GetThrottledLogger() log.Logger
		GetMetricsClient() metrics.Client
		GetTimeSource() clock.TimeSource
		PreviousShardOwnerWasDifferent() bool
		GetReplicationBudgetManager() cache.Manager
		GetHistoryTaskDLQWriter() TaskDLQWriter

		GetEngine() engine.Engine
		SetEngine(engine.Engine)

		GenerateTaskID() (int64, error)
		GenerateTaskIDs(number int) ([]int64, error)

		UpdateIfNeededAndGetQueueMaxReadLevel(category persistence.HistoryTaskCategory, cluster string) persistence.HistoryTaskKey

		SetCurrentTime(cluster string, currentTime time.Time)
		GetCurrentTime(cluster string) time.Time
		GetLastUpdatedTime() time.Time

		GetQueueAckLevel(category persistence.HistoryTaskCategory) persistence.HistoryTaskKey
		UpdateQueueAckLevel(category persistence.HistoryTaskCategory, ackLevel persistence.HistoryTaskKey) error
		GetQueueClusterAckLevel(category persistence.HistoryTaskCategory, cluster string) persistence.HistoryTaskKey
		UpdateQueueClusterAckLevel(category persistence.HistoryTaskCategory, cluster string, ackLevel persistence.HistoryTaskKey) error
		GetQueueState(category persistence.HistoryTaskCategory) (*types.QueueState, error)
		UpdateQueueState(category persistence.HistoryTaskCategory, state *types.QueueState) error
		// GetPersistedTimerAckLevel returns the timer ack level in the last shard info this host wrote
		// under its own range ID. Zero until the first such write.
		GetPersistedTimerAckLevel() time.Time

		GetTransferProcessingQueueStates(cluster string) []*types.ProcessingQueueState
		UpdateTransferProcessingQueueStates(cluster string, states []*types.ProcessingQueueState) error

		GetTimerProcessingQueueStates(cluster string) []*types.ProcessingQueueState
		UpdateTimerProcessingQueueStates(cluster string, states []*types.ProcessingQueueState) error

		UpdateFailoverLevel(category persistence.HistoryTaskCategory, failoverID string, level persistence.FailoverLevel) error
		DeleteFailoverLevel(category persistence.HistoryTaskCategory, failoverID string) error
		GetAllFailoverLevels(category persistence.HistoryTaskCategory) map[string]persistence.FailoverLevel

		GetDomainNotificationVersion() int64
		UpdateDomainNotificationVersion(domainNotificationVersion int64) error

		GetWorkflowExecution(ctx context.Context, request *persistence.GetWorkflowExecutionRequest) (*persistence.GetWorkflowExecutionResponse, error)
		CreateWorkflowExecution(ctx context.Context, request *persistence.CreateWorkflowExecutionRequest) (*persistence.CreateWorkflowExecutionResponse, error)
		UpdateWorkflowExecution(ctx context.Context, request *persistence.UpdateWorkflowExecutionRequest) (*persistence.UpdateWorkflowExecutionResponse, error)
		ConflictResolveWorkflowExecution(ctx context.Context, request *persistence.ConflictResolveWorkflowExecutionRequest) (*persistence.ConflictResolveWorkflowExecutionResponse, error)
		AppendHistoryV2Events(ctx context.Context, request *persistence.AppendHistoryNodesRequest, domainID string, execution types.WorkflowExecution) (*persistence.AppendHistoryNodesResponse, error)

		ReplicateFailoverMarkers(ctx context.Context, markers []*persistence.FailoverMarkerTask) error
		// EnqueueAsyncWorkflowMessage allocates the message id and writes the queue row while holding a
		// per-shard enqueue lock, so one owner's message ids reach the store in allocation order. The shard
		// lock is held only for the allocation, not the write. The request carries the range id the id was
		// minted under; the store rejects the write with ShardOwnershipLostError once the shard's range id
		// differs. If this host renewed the range itself the enqueue is retried under the new one, otherwise
		// another host owns the shard and it is closed. request.MessageID and request.RangeID are overwritten;
		// the allocated id is returned.
		EnqueueAsyncWorkflowMessage(ctx context.Context, request *persistence.EnqueueAsyncWorkflowMessageRequest) (int64, error)
		ReinjectHistoryTasks(ctx context.Context, tasks []persistence.Task) error
		AddingPendingFailoverMarker(*types.FailoverMarkerAttributes) error
		ValidateAndUpdateFailoverMarkers() ([]*types.FailoverMarkerAttributes, error)
	}

	contextImpl struct {
		resource.Resource

		shardItem                *historyShardsItem
		shardID                  int
		rangeID                  int64
		executionManager         *notifyingExecutionManager
		activeClusterManager     activecluster.Manager
		eventsCache              events.Cache
		closeCallback            func(int, *historyShardsItem)
		closedAt                 atomic.Pointer[time.Time]
		config                   *config.Config
		persistenceConfig        *persistence.DynamicConfiguration
		logger                   log.Logger
		throttledLogger          log.Logger
		engine                   engine.Engine
		replicationBudgetManager cache.Manager

		sync.RWMutex
		// asyncEnqueueMu serializes async workflow enqueues on this shard so message ids reach the store in
		// allocation order. It is held across id allocation and the queue write; the shard lock is taken only
		// for allocation, so a slow queue write does not block workflow updates. Lock order: asyncEnqueueMu
		// before the shard lock, never the reverse.
		asyncEnqueueMu               sync.Mutex
		lastUpdated                  time.Time
		persistedTimerAckLevel       time.Time
		shardInfo                    *persistence.ShardInfo
		taskSequenceNumber           int64
		maxTaskSequenceNumber        int64
		immediateTaskMaxReadLevel    int64
		scheduledTaskMaxReadLevelMap map[string]time.Time                                                     // cluster -> timerMaxReadLevel
		failoverLevels               map[persistence.HistoryTaskCategory]map[string]persistence.FailoverLevel // category -> uuid -> FailoverLevel

		// historyTaskDLQWriter wraps the host-wide DLQ manager with a shard-scoped ack-level dedup
		// cache. The cache dies with the shard.
		historyTaskDLQWriter TaskDLQWriter

		// exist only in memory
		remoteClusterCurrentTime map[string]time.Time

		// true if previous owner was different from the acquirer's identity.
		previousShardOwnerWasDifferent bool
	}

	// TaskDLQWriter is the subset of persistence.HistoryTaskDLQManager used to write History Task Dead Letter Queue tasks and ack levels.
	TaskDLQWriter interface {
		CreateHistoryDLQTask(ctx context.Context, request persistence.CreateHistoryDLQTaskRequest) error
		CreateHistoryDLQAckLevelIfNotExists(ctx context.Context, request persistence.CreateHistoryDLQAckLevelRequest) error
	}
)

var _ Context = (*contextImpl)(nil)

type ErrShardClosed struct {
	Msg      string
	ClosedAt time.Time
}

var _ error = (*ErrShardClosed)(nil)

func (e *ErrShardClosed) Error() string {
	return e.Msg
}

const (
	TimeBeforeShardClosedIsError = 10 * time.Second
)

const (
	// transfer/cross cluster diff/lag is in terms of taskID, which is calculated based on shard rangeID
	// on shard movement, taskID will increase by around 1 million
	logWarnTransferLevelDiff    = 3000000 // 3 million
	logWarnCrossClusterLevelLag = 3000000 // 3 million
	logWarnTimerLevelDiff       = time.Duration(30 * time.Minute)
	historySizeLogThreshold     = 10 * 1024 * 1024
	minContextTimeout           = 1 * time.Second
	activeClusterLookupTimeout  = 1 * time.Second
)

func (s *contextImpl) GetShardID() int {
	return s.shardID
}

func (s *contextImpl) GetService() resource.Resource {
	return s.Resource
}

// GetExecutionManager returns the unwrapped manager. The shard's own writes go through the
// notifying wrapper; external callers only read, complete and delete, none of which notify.
func (s *contextImpl) GetExecutionManager() persistence.ExecutionManager {
	return s.executionManager.wrapped
}

func (s *contextImpl) GetEngine() engine.Engine {
	return s.engine
}

func (s *contextImpl) SetEngine(engine engine.Engine) {
	s.engine = engine
}

func (s *contextImpl) GetActiveClusterManager() activecluster.Manager {
	return s.activeClusterManager
}

func (s *contextImpl) GenerateTaskID() (int64, error) {
	s.Lock()
	defer s.Unlock()

	return s.generateTaskIDLocked()
}

func (s *contextImpl) GenerateTaskIDs(number int) ([]int64, error) {
	s.Lock()
	defer s.Unlock()

	result := []int64{}
	for i := 0; i < number; i++ {
		id, err := s.generateTaskIDLocked()
		if err != nil {
			return nil, err
		}
		result = append(result, id)
	}
	return result, nil
}

func (s *contextImpl) UpdateIfNeededAndGetQueueMaxReadLevel(category persistence.HistoryTaskCategory, cluster string) persistence.HistoryTaskKey {
	switch category.Type() {
	case persistence.HistoryTaskCategoryTypeImmediate:
		return s.getImmediateTaskMaxReadLevel()
	case persistence.HistoryTaskCategoryTypeScheduled:
		return s.updateScheduledTaskMaxReadLevel(cluster)
	default:
		s.logger.Fatal("unknown history task category", tag.Dynamic("category-type", category.Type()))
	}
	return persistence.HistoryTaskKey{}
}

func (s *contextImpl) getImmediateTaskMaxReadLevel() persistence.HistoryTaskKey {
	s.RLock()
	defer s.RUnlock()
	return persistence.NewImmediateTaskKey(s.immediateTaskMaxReadLevel)
}

func (s *contextImpl) updateScheduledTaskMaxReadLevel(cluster string) persistence.HistoryTaskKey {
	s.Lock()
	defer s.Unlock()

	currentTime := s.GetTimeSource().Now()
	if cluster != "" && cluster != s.GetClusterMetadata().GetCurrentClusterName() {
		currentTime = s.remoteClusterCurrentTime[cluster]
	}

	newMaxReadLevel := currentTime.Add(s.config.TimerProcessorMaxTimeShift()).Truncate(persistence.DBTimestampMinPrecision)
	if newMaxReadLevel.After(s.scheduledTaskMaxReadLevelMap[cluster]) {
		s.scheduledTaskMaxReadLevelMap[cluster] = newMaxReadLevel
	}
	return persistence.NewHistoryTaskKey(s.scheduledTaskMaxReadLevelMap[cluster], 0)
}

func (s *contextImpl) GetQueueAckLevel(category persistence.HistoryTaskCategory) persistence.HistoryTaskKey {
	s.RLock()
	defer s.RUnlock()

	return s.getQueueAckLevelLocked(category)
}

func (s *contextImpl) getQueueAckLevelLocked(category persistence.HistoryTaskCategory) persistence.HistoryTaskKey {
	switch category {
	case persistence.HistoryTaskCategoryTransfer:
		return persistence.NewImmediateTaskKey(s.shardInfo.TransferAckLevel)
	case persistence.HistoryTaskCategoryTimer:
		return persistence.NewHistoryTaskKey(s.shardInfo.TimerAckLevel, 0)
	case persistence.HistoryTaskCategoryReplication:
		return persistence.NewImmediateTaskKey(s.shardInfo.ReplicationAckLevel)
	default:
		return persistence.HistoryTaskKey{}
	}
}

func (s *contextImpl) UpdateQueueAckLevel(category persistence.HistoryTaskCategory, ackLevel persistence.HistoryTaskKey) error {
	s.Lock()
	defer s.Unlock()

	switch category {
	case persistence.HistoryTaskCategoryTransfer:
		s.shardInfo.TransferAckLevel = ackLevel.GetTaskID()
		// for forward compatibility
		s.shardInfo.QueueStates[int32(persistence.HistoryTaskCategoryIDTransfer)] = &types.QueueState{
			ExclusiveMaxReadLevel: &types.TaskKey{TaskID: ackLevel.GetTaskID() + 1},
		}
	case persistence.HistoryTaskCategoryTimer:
		s.shardInfo.TimerAckLevel = ackLevel.GetScheduledTime()
		// for forward compatibility
		s.shardInfo.QueueStates[int32(persistence.HistoryTaskCategoryIDTimer)] = &types.QueueState{
			ExclusiveMaxReadLevel: &types.TaskKey{ScheduledTimeNano: ackLevel.GetScheduledTime().UnixNano()},
		}
	case persistence.HistoryTaskCategoryReplication:
		s.shardInfo.ReplicationAckLevel = ackLevel.GetTaskID()
	default:
		return fmt.Errorf("unknown history task category: %v", category)
	}
	s.shardInfo.StolenSinceRenew = 0
	return s.updateShardInfoLocked()
}

func (s *contextImpl) GetQueueClusterAckLevel(category persistence.HistoryTaskCategory, cluster string) persistence.HistoryTaskKey {
	s.RLock()
	defer s.RUnlock()

	switch category {
	case persistence.HistoryTaskCategoryTransfer:
		// if we can find corresponding ack level
		if ackLevel, ok := s.shardInfo.ClusterTransferAckLevel[cluster]; ok {
			return persistence.NewImmediateTaskKey(ackLevel)
		}
		// otherwise, default to existing ack level, which belongs to local cluster
		// this can happen if you add more cluster
		return persistence.NewImmediateTaskKey(s.shardInfo.TransferAckLevel)
	case persistence.HistoryTaskCategoryTimer:
		// if we can find corresponding ack level
		if ackLevel, ok := s.shardInfo.ClusterTimerAckLevel[cluster]; ok {
			return persistence.NewHistoryTaskKey(ackLevel, 0)
		}
		// otherwise, default to existing ack level, which belongs to local cluster
		// this can happen if you add more cluster
		return persistence.NewHistoryTaskKey(s.shardInfo.TimerAckLevel, 0)
	case persistence.HistoryTaskCategoryReplication:
		// if we can find corresponding replication level
		if replicationLevel, ok := s.shardInfo.ClusterReplicationLevel[cluster]; ok {
			return persistence.NewImmediateTaskKey(replicationLevel)
		}
		// New cluster always starts from -1
		return persistence.NewImmediateTaskKey(-1)
	default:
		return persistence.HistoryTaskKey{}
	}
}

func (s *contextImpl) UpdateQueueClusterAckLevel(category persistence.HistoryTaskCategory, cluster string, ackLevel persistence.HistoryTaskKey) error {
	s.Lock()
	defer s.Unlock()

	switch category {
	case persistence.HistoryTaskCategoryTransfer:
		s.shardInfo.ClusterTransferAckLevel[cluster] = ackLevel.GetTaskID()
	case persistence.HistoryTaskCategoryTimer:
		s.shardInfo.ClusterTimerAckLevel[cluster] = ackLevel.GetScheduledTime()
	case persistence.HistoryTaskCategoryReplication:
		s.shardInfo.ClusterReplicationLevel[cluster] = ackLevel.GetTaskID()
	default:
		return fmt.Errorf("unknown history task category: %v", category)
	}
	s.shardInfo.StolenSinceRenew = 0
	return s.updateShardInfoLocked()
}

func (s *contextImpl) GetQueueState(category persistence.HistoryTaskCategory) (*types.QueueState, error) {
	s.RLock()
	defer s.RUnlock()
	queueState, ok := s.shardInfo.QueueStates[int32(category.ID())]
	if !ok {
		switch category {
		case persistence.HistoryTaskCategoryTransfer:
			queueState = &types.QueueState{
				ExclusiveMaxReadLevel: &types.TaskKey{TaskID: s.shardInfo.TransferAckLevel + 1},
			}
		case persistence.HistoryTaskCategoryTimer:
			queueState = &types.QueueState{
				ExclusiveMaxReadLevel: &types.TaskKey{ScheduledTimeNano: s.shardInfo.TimerAckLevel.UnixNano()},
			}
		case persistence.HistoryTaskCategoryVisibility:
			// visibility queue has no legacy ack level, and no visibility task exists
			// before the queue state is first persisted, so start from the minimum key
			queueState = &types.QueueState{
				ExclusiveMaxReadLevel: &types.TaskKey{TaskID: persistence.MinimumHistoryTaskKey.GetTaskID()},
			}
		default:
			return nil, fmt.Errorf("unknown history task category: %v", category)
		}
	}
	return queueState, nil
}

func (s *contextImpl) UpdateQueueState(category persistence.HistoryTaskCategory, state *types.QueueState) error {
	s.Lock()
	defer s.Unlock()

	s.shardInfo.QueueStates[int32(category.ID())] = state

	// for backward compatibility
	// we must make sure that there is no task being missed when converting the queue state
	// it's ok to have tasks being processed multiple times
	// for immediate tasks the exclusive level should be converted back to inclusive level
	switch category {
	case persistence.HistoryTaskCategoryTransfer:
		ackLevel := state.ExclusiveMaxReadLevel.TaskID
		for _, virtualQueueState := range state.VirtualQueueStates {
			for _, virtualSliceState := range virtualQueueState.VirtualSliceStates {
				ackLevel = min(ackLevel, virtualSliceState.TaskRange.InclusiveMin.TaskID)
			}
		}
		// exclusive to inclusive
		ackLevel = ackLevel - 1
		s.shardInfo.TransferAckLevel = ackLevel
		for clusterName := range s.GetClusterMetadata().GetEnabledClusterInfo() {
			s.shardInfo.ClusterTransferAckLevel[clusterName] = ackLevel
			if s.shardInfo.TransferProcessingQueueStates.StatesByCluster == nil {
				s.shardInfo.TransferProcessingQueueStates.StatesByCluster = make(map[string][]*types.ProcessingQueueState)
			}
			s.shardInfo.TransferProcessingQueueStates.StatesByCluster[clusterName] = []*types.ProcessingQueueState{
				{
					Level:    common.Int32Ptr(0),
					AckLevel: common.Int64Ptr(ackLevel),
					MaxLevel: common.Int64Ptr(math.MaxInt64),
					DomainFilter: &types.DomainFilter{
						ReverseMatch: true,
					},
				},
			}
		}
	case persistence.HistoryTaskCategoryTimer:
		ackLevel := state.ExclusiveMaxReadLevel.ScheduledTimeNano
		for _, virtualQueueState := range state.VirtualQueueStates {
			for _, virtualSliceState := range virtualQueueState.VirtualSliceStates {
				ackLevel = min(ackLevel, virtualSliceState.TaskRange.InclusiveMin.ScheduledTimeNano)
			}
		}
		s.shardInfo.TimerAckLevel = time.Unix(0, ackLevel)
		for clusterName := range s.GetClusterMetadata().GetEnabledClusterInfo() {
			s.shardInfo.ClusterTimerAckLevel[clusterName] = time.Unix(0, ackLevel)
			if s.shardInfo.TimerProcessingQueueStates.StatesByCluster == nil {
				s.shardInfo.TimerProcessingQueueStates.StatesByCluster = make(map[string][]*types.ProcessingQueueState)
			}
			s.shardInfo.TimerProcessingQueueStates.StatesByCluster[clusterName] = []*types.ProcessingQueueState{
				{
					Level:    common.Int32Ptr(0),
					AckLevel: common.Int64Ptr(ackLevel),
					MaxLevel: common.Int64Ptr(math.MaxInt64),
					DomainFilter: &types.DomainFilter{
						ReverseMatch: true,
					},
				},
			}
		}
	case persistence.HistoryTaskCategoryReplication:
		return fmt.Errorf("replication queue state is not supported")
	}

	s.shardInfo.StolenSinceRenew = 0
	return s.updateShardInfoLocked()
}

func (s *contextImpl) GetPersistedTimerAckLevel() time.Time {
	s.RLock()
	defer s.RUnlock()
	return s.persistedTimerAckLevel
}

// recordPersistedTimerAckLevelLocked must be called only after the shard info was written successfully.
func (s *contextImpl) recordPersistedTimerAckLevelLocked(written *persistence.ShardInfo) {
	s.persistedTimerAckLevel = written.TimerAckLevel
}

func (s *contextImpl) GetTransferProcessingQueueStates(cluster string) []*types.ProcessingQueueState {
	s.RLock()
	defer s.RUnlock()

	// if we can find corresponding processing queue states
	if states, ok := s.shardInfo.TransferProcessingQueueStates.StatesByCluster[cluster]; ok {
		return states
	}

	// check if we can find corresponding ack level
	var ackLevel int64
	var ok bool
	if ackLevel, ok = s.shardInfo.ClusterTransferAckLevel[cluster]; !ok {
		// otherwise, default to existing ack level, which belongs to local cluster
		// this can happen if you add more cluster
		ackLevel = s.shardInfo.TransferAckLevel
	}

	// otherwise, create default queue state based on existing ack level,
	// which belongs to local cluster. this can happen if you add more cluster
	return []*types.ProcessingQueueState{
		{
			Level:    common.Int32Ptr(0),
			AckLevel: common.Int64Ptr(ackLevel),
			MaxLevel: common.Int64Ptr(math.MaxInt64),
			DomainFilter: &types.DomainFilter{
				ReverseMatch: true,
			},
		},
	}
}

func (s *contextImpl) UpdateTransferProcessingQueueStates(cluster string, states []*types.ProcessingQueueState) error {
	s.Lock()
	defer s.Unlock()

	if len(states) == 0 {
		return errors.New("empty transfer processing queue states")
	}

	if s.shardInfo.TransferProcessingQueueStates.StatesByCluster == nil {
		s.shardInfo.TransferProcessingQueueStates.StatesByCluster = make(map[string][]*types.ProcessingQueueState)
	}
	s.shardInfo.TransferProcessingQueueStates.StatesByCluster[cluster] = states

	// for backward compatibility
	ackLevel := states[0].GetAckLevel()
	for _, state := range states {
		ackLevel = min(ackLevel, state.GetAckLevel())
	}
	s.shardInfo.ClusterTransferAckLevel[cluster] = ackLevel

	s.shardInfo.StolenSinceRenew = 0
	return s.updateShardInfoLocked()
}

func (s *contextImpl) GetTimerProcessingQueueStates(cluster string) []*types.ProcessingQueueState {
	s.RLock()
	defer s.RUnlock()

	// if we can find corresponding processing queue states
	if states, ok := s.shardInfo.TimerProcessingQueueStates.StatesByCluster[cluster]; ok {
		return states
	}

	// check if we can find corresponding ack level
	var ackLevel time.Time
	var ok bool
	if ackLevel, ok = s.shardInfo.ClusterTimerAckLevel[cluster]; !ok {
		// otherwise, default to existing ack level, which belongs to local cluster
		// this can happen if you add more cluster
		ackLevel = s.shardInfo.TimerAckLevel
	}

	// otherwise, create default queue state based on existing ack level,
	// which belongs to local cluster. this can happen if you add more cluster
	return []*types.ProcessingQueueState{
		{
			Level:    common.Int32Ptr(0),
			AckLevel: common.Int64Ptr(ackLevel.UnixNano()),
			MaxLevel: common.Int64Ptr(math.MaxInt64),
			DomainFilter: &types.DomainFilter{
				ReverseMatch: true,
			},
		},
	}
}

func (s *contextImpl) UpdateTimerProcessingQueueStates(cluster string, states []*types.ProcessingQueueState) error {
	s.Lock()
	defer s.Unlock()

	if len(states) == 0 {
		return errors.New("empty transfer processing queue states")
	}

	if s.shardInfo.TimerProcessingQueueStates.StatesByCluster == nil {
		s.shardInfo.TimerProcessingQueueStates.StatesByCluster = make(map[string][]*types.ProcessingQueueState)
	}
	s.shardInfo.TimerProcessingQueueStates.StatesByCluster[cluster] = states

	// for backward compatibility
	ackLevel := states[0].GetAckLevel()
	for _, state := range states {
		ackLevel = min(ackLevel, state.GetAckLevel())
	}
	s.shardInfo.ClusterTimerAckLevel[cluster] = time.Unix(0, ackLevel)

	s.shardInfo.StolenSinceRenew = 0
	return s.updateShardInfoLocked()
}

func (s *contextImpl) UpdateFailoverLevel(category persistence.HistoryTaskCategory, failoverID string, level persistence.FailoverLevel) error {
	s.Lock()
	defer s.Unlock()

	if _, ok := s.failoverLevels[category]; !ok {
		s.failoverLevels[category] = make(map[string]persistence.FailoverLevel)
	}
	s.failoverLevels[category][failoverID] = level
	return nil
}

func (s *contextImpl) DeleteFailoverLevel(category persistence.HistoryTaskCategory, failoverID string) error {
	s.Lock()
	defer s.Unlock()

	if levels, ok := s.failoverLevels[category]; ok {
		if level, ok := levels[failoverID]; ok {
			delete(levels, failoverID)
			switch category {
			case persistence.HistoryTaskCategoryTransfer:
				s.GetMetricsClient().RecordTimer(metrics.ShardInfoScope, metrics.ShardInfoTransferFailoverLatencyTimer, time.Since(level.StartTime))
				s.GetMetricsClient().Scope(metrics.ShardInfoScope).ExponentialHistogram(metrics.ShardInfoTransferFailoverLatencyHistogram, time.Since(level.StartTime))
			case persistence.HistoryTaskCategoryTimer:
				s.GetMetricsClient().RecordTimer(metrics.ShardInfoScope, metrics.ShardInfoTimerFailoverLatencyTimer, time.Since(level.StartTime))
				s.GetMetricsClient().Scope(metrics.ShardInfoScope).ExponentialHistogram(metrics.ShardInfoTimerFailoverLatencyHistogram, time.Since(level.StartTime))
			}
			return nil
		}
	}
	return nil
}

func (s *contextImpl) GetAllFailoverLevels(category persistence.HistoryTaskCategory) map[string]persistence.FailoverLevel {
	s.RLock()
	defer s.RUnlock()

	ret := map[string]persistence.FailoverLevel{}
	for k, v := range s.failoverLevels[category] {
		ret[k] = v
	}
	return ret
}

func (s *contextImpl) GetDomainNotificationVersion() int64 {
	s.RLock()
	defer s.RUnlock()

	return s.shardInfo.DomainNotificationVersion
}

func (s *contextImpl) UpdateDomainNotificationVersion(domainNotificationVersion int64) error {
	s.Lock()
	defer s.Unlock()

	s.shardInfo.DomainNotificationVersion = domainNotificationVersion
	return s.updateShardInfoLocked()
}

func (s *contextImpl) GetWorkflowExecution(
	ctx context.Context,
	request *persistence.GetWorkflowExecutionRequest,
) (*persistence.GetWorkflowExecutionResponse, error) {
	request.RangeID = atomic.LoadInt64(&s.rangeID) // This is to make sure read is not blocked by write, s.rangeID is synced with s.shardInfo.RangeID
	request.ShardID = common.Ptr(s.shardID)
	if err := s.closedError(); err != nil {
		return nil, err
	}
	return s.executionManager.GetWorkflowExecution(ctx, request)
}

func (s *contextImpl) CreateWorkflowExecution(
	ctx context.Context,
	request *persistence.CreateWorkflowExecutionRequest,
) (*persistence.CreateWorkflowExecutionResponse, error) {
	if err := s.closedError(); err != nil {
		return nil, err
	}

	ctx, cancel, err := s.ensureMinContextTimeout(ctx)
	if err != nil {
		return nil, err
	}
	if cancel != nil {
		defer cancel()
	}

	domainID := request.NewWorkflowSnapshot.ExecutionInfo.DomainID

	// do not try to get domain cache within shard lock
	domainEntry, err := s.GetDomainCache().GetDomainByID(domainID)
	if err != nil {
		return nil, err
	}

	s.Lock()
	defer s.Unlock()

	return s.createWorkflowExecutionLocked(ctx, request, domainEntry)
}

func (s *contextImpl) createWorkflowExecutionLocked(
	ctx context.Context,
	request *persistence.CreateWorkflowExecutionRequest,
	domainEntry *cache.DomainCacheEntry,
) (*persistence.CreateWorkflowExecutionResponse, error) {
	workflowID := request.NewWorkflowSnapshot.ExecutionInfo.WorkflowID

	immediateTaskMaxReadLevel := int64(0)
	if err := s.allocateTaskIDsLocked(
		domainEntry,
		workflowID,
		request.NewWorkflowSnapshot.TasksByCategory,
		&immediateTaskMaxReadLevel,
	); err != nil {
		return nil, err
	}

	if err := s.closedError(); err != nil {
		return nil, err
	}
	currentRangeID := s.getRangeID()
	request.RangeID = currentRangeID
	request.ShardID = common.Ptr(s.shardID)

	response, err := s.executionManager.CreateWorkflowExecution(ctx, request)
	switch err.(type) {
	case nil:
		// Update MaxReadLevel if write to DB succeeds
		s.updateMaxReadLevelLocked(immediateTaskMaxReadLevel)
		s.logCreateWorkflowExecutionEvents(request)
		return response, nil
	case *types.WorkflowExecutionAlreadyStartedError,
		*persistence.WorkflowExecutionAlreadyStartedError,
		*persistence.CurrentWorkflowConditionFailedError,
		*persistence.DuplicateRequestError,
		*types.ServiceBusyError:
		// No special handling required for these errors
		// We know write to DB fails if these errors are returned
		return nil, err
	case *persistence.ShardOwnershipLostError:
		{
			// Shard is stolen, trigger shutdown of history engine
			s.logger.Warn(
				"Closing shard: CreateWorkflowExecution failed due to stolen shard.",
				tag.Error(err),
			)
			s.closeShard()
			return nil, err
		}
	default:
		{
			// We have no idea if the write failed or will eventually make it to
			// persistence. Increment RangeID to guarantee that subsequent reads
			// will either see that write, or know for certain that it failed.
			// This allows the callers to reliably check the outcome by performing
			// a read.
			err1 := s.renewRangeLocked()
			if err1 != nil {
				// At this point we have no choice but to unload the shard, so that it
				// gets a new RangeID when it's reloaded.
				s.logger.Warn(
					"Closing shard: CreateWorkflowExecution failed due to unknown error.",
					tag.Error(err),
				)
				s.closeShard()
			}
			return nil, err
		}
	}
}

func (s *contextImpl) getDefaultEncoding(domainName string) constants.EncodingType {
	return constants.EncodingType(s.config.EventEncodingType(domainName))
}

func (s *contextImpl) UpdateWorkflowExecution(
	ctx context.Context,
	request *persistence.UpdateWorkflowExecutionRequest,
) (*persistence.UpdateWorkflowExecutionResponse, error) {
	if err := s.closedError(); err != nil {
		return nil, err
	}
	ctx, cancel, err := s.ensureMinContextTimeout(ctx)
	if err != nil {
		return nil, err
	}
	if cancel != nil {
		defer cancel()
	}

	domainID := request.UpdateWorkflowMutation.ExecutionInfo.DomainID

	// do not try to get domain cache within shard lock
	domainEntry, err := s.GetDomainCache().GetDomainByID(domainID)
	if err != nil {
		return nil, err
	}
	request.Encoding = s.getDefaultEncoding(domainEntry.GetInfo().Name)

	s.Lock()
	defer s.Unlock()

	return s.updateWorkflowExecutionLocked(ctx, request, domainEntry)
}

func (s *contextImpl) updateWorkflowExecutionLocked(
	ctx context.Context,
	request *persistence.UpdateWorkflowExecutionRequest,
	domainEntry *cache.DomainCacheEntry,
) (*persistence.UpdateWorkflowExecutionResponse, error) {
	workflowID := request.UpdateWorkflowMutation.ExecutionInfo.WorkflowID

	immediateTaskMaxReadLevel := int64(0)
	if err := s.allocateTaskIDsLocked(
		domainEntry,
		workflowID,
		request.UpdateWorkflowMutation.TasksByCategory,
		&immediateTaskMaxReadLevel,
	); err != nil {
		return nil, err
	}
	if request.NewWorkflowSnapshot != nil {
		if err := s.allocateTaskIDsLocked(
			domainEntry,
			workflowID,
			request.NewWorkflowSnapshot.TasksByCategory,
			&immediateTaskMaxReadLevel,
		); err != nil {
			return nil, err
		}
	}

	if err := s.closedError(); err != nil {
		return nil, err
	}
	currentRangeID := s.getRangeID()
	request.RangeID = currentRangeID
	request.ShardID = common.Ptr(s.shardID)

	resp, err := s.executionManager.UpdateWorkflowExecution(ctx, request)
	switch err.(type) {
	case nil:
		// Update MaxReadLevel if write to DB succeeds
		s.updateMaxReadLevelLocked(immediateTaskMaxReadLevel)
		s.logUpdateWorkflowExecutionEvents(request)
		return resp, nil
	case *persistence.ConditionFailedError,
		*persistence.DuplicateRequestError,
		*types.ServiceBusyError:
		// No special handling required for these errors
		// We know write to DB fails if these errors are returned
		return nil, err
	case *persistence.ShardOwnershipLostError:
		{
			// Shard is stolen, trigger shutdown of history engine
			s.logger.Warn(
				"Closing shard: UpdateWorkflowExecution failed due to stolen shard.",
				tag.Error(err),
			)
			s.closeShard()
			return nil, err
		}
	default:
		{
			// We have no idea if the write failed or will eventually make it to
			// persistence. Increment RangeID to guarantee that subsequent reads
			// will either see that write, or know for certain that it failed.
			// This allows the callers to reliably check the outcome by performing
			// a read.
			err1 := s.renewRangeLocked()
			if err1 != nil {
				// At this point we have no choice but to unload the shard, so that it
				// gets a new RangeID when it's reloaded.
				s.logger.Warn(
					"Closing shard: UpdateWorkflowExecution failed due to unknown error.",
					tag.Error(err),
				)
				s.closeShard()
			}
			return nil, err
		}
	}
}

func (s *contextImpl) ConflictResolveWorkflowExecution(
	ctx context.Context,
	request *persistence.ConflictResolveWorkflowExecutionRequest,
) (*persistence.ConflictResolveWorkflowExecutionResponse, error) {
	if err := s.closedError(); err != nil {
		return nil, err
	}

	ctx, cancel, err := s.ensureMinContextTimeout(ctx)
	if err != nil {
		return nil, err
	}
	if cancel != nil {
		defer cancel()
	}

	domainID := request.ResetWorkflowSnapshot.ExecutionInfo.DomainID

	// do not try to get domain cache within shard lock
	domainEntry, err := s.GetDomainCache().GetDomainByID(domainID)
	if err != nil {
		return nil, err
	}

	request.Encoding = s.getDefaultEncoding(domainEntry.GetInfo().Name)

	s.Lock()
	defer s.Unlock()

	return s.conflictResolveWorkflowExecutionLocked(ctx, request, domainEntry)
}

func (s *contextImpl) conflictResolveWorkflowExecutionLocked(
	ctx context.Context,
	request *persistence.ConflictResolveWorkflowExecutionRequest,
	domainEntry *cache.DomainCacheEntry,
) (*persistence.ConflictResolveWorkflowExecutionResponse, error) {
	workflowID := request.ResetWorkflowSnapshot.ExecutionInfo.WorkflowID

	immediateTaskMaxReadLevel := int64(0)
	if request.CurrentWorkflowMutation != nil {
		if err := s.allocateTaskIDsLocked(
			domainEntry,
			workflowID,
			request.CurrentWorkflowMutation.TasksByCategory,
			&immediateTaskMaxReadLevel,
		); err != nil {
			return nil, err
		}
	}
	if err := s.allocateTaskIDsLocked(
		domainEntry,
		workflowID,
		request.ResetWorkflowSnapshot.TasksByCategory,
		&immediateTaskMaxReadLevel,
	); err != nil {
		return nil, err
	}
	if request.NewWorkflowSnapshot != nil {
		if err := s.allocateTaskIDsLocked(
			domainEntry,
			workflowID,
			request.NewWorkflowSnapshot.TasksByCategory,
			&immediateTaskMaxReadLevel,
		); err != nil {
			return nil, err
		}
	}

	if err := s.closedError(); err != nil {
		return nil, err
	}
	currentRangeID := s.getRangeID()
	request.RangeID = currentRangeID
	request.ShardID = common.Ptr(s.shardID)
	resp, err := s.executionManager.ConflictResolveWorkflowExecution(ctx, request)
	switch err.(type) {
	case nil:
		// Update MaxReadLevel if write to DB succeeds
		s.updateMaxReadLevelLocked(immediateTaskMaxReadLevel)
		s.logConflictResolveWorkflowExecutionEvents(request)
		return resp, nil
	case *persistence.ConditionFailedError,
		*types.ServiceBusyError:
		// No special handling required for these errors
		// We know write to DB fails if these errors are returned
		return nil, err
	case *persistence.ShardOwnershipLostError:
		{
			// RangeID might have been renewed by the same host while this update was in flight
			// Retry the operation if we still have the shard ownership
			// Shard is stolen, trigger shutdown of history engine
			s.logger.Warn(
				"Closing shard: ConflictResolveWorkflowExecution failed due to stolen shard.",
				tag.Error(err),
			)
			s.closeShard()
			return nil, err
		}
	default:
		{
			// We have no idea if the write failed or will eventually make it to
			// persistence. Increment RangeID to guarantee that subsequent reads
			// will either see that write, or know for certain that it failed.
			// This allows the callers to reliably check the outcome by performing
			// a read.
			err1 := s.renewRangeLocked()
			if err1 != nil {
				// At this point we have no choice but to unload the shard, so that it
				// gets a new RangeID when it's reloaded.
				s.logger.Warn(
					"Closing shard: ConflictResolveWorkflowExecution failed due to unknown error.",
					tag.Error(err),
				)
				s.closeShard()
			}
			return nil, err
		}
	}
}

func (s *contextImpl) ensureMinContextTimeout(
	parent context.Context,
) (context.Context, context.CancelFunc, error) {
	if err := parent.Err(); err != nil {
		return nil, nil, err
	}

	deadline, ok := parent.Deadline()
	if !ok || deadline.Sub(s.GetTimeSource().Now()) >= minContextTimeout {
		return parent, nil, nil
	}

	childCtx, cancel := context.WithTimeout(context.Background(), minContextTimeout)
	return childCtx, cancel, nil
}

func (s *contextImpl) AppendHistoryV2Events(
	ctx context.Context,
	request *persistence.AppendHistoryNodesRequest,
	domainID string,
	execution types.WorkflowExecution,
) (*persistence.AppendHistoryNodesResponse, error) {
	if err := s.closedError(); err != nil {
		return nil, err
	}

	domainName, err := s.GetDomainCache().GetDomainName(domainID)
	if err != nil {
		return nil, err
	}

	// NOTE: do not use generateNextTransferTaskIDLocked since
	// generateNextTransferTaskIDLocked is not guarded by lock
	transactionID, err := s.GenerateTaskID()
	if err != nil {
		return nil, err
	}

	request.Encoding = s.getDefaultEncoding(domainName)
	request.ShardID = common.Ptr(s.shardID)
	request.TransactionID = transactionID

	size := 0
	defer func() {
		s.GetMetricsClient().Scope(metrics.SessionSizeStatsScope, metrics.DomainTag(domainName)).
			RecordTimer(metrics.HistorySize, time.Duration(size))
		s.GetMetricsClient().Scope(metrics.SessionSizeStatsScope, metrics.DomainTag(domainName)).
			IntExponentialHistogram(metrics.HistorySizeHistogram, size)
		if size >= historySizeLogThreshold {
			s.throttledLogger.Warn("history size threshold breached",
				tag.WorkflowID(execution.GetWorkflowID()),
				tag.WorkflowRunID(execution.GetRunID()),
				tag.WorkflowDomainID(domainID),
				tag.WorkflowHistorySizeBytes(size))
		}
	}()
	resp, err0 := s.GetHistoryManager().AppendHistoryNodes(ctx, request)
	if resp != nil {
		size = len(resp.DataBlob.Data)
	}
	return resp, err0
}

func (s *contextImpl) GetConfig() *config.Config {
	return s.config
}

func (s *contextImpl) PreviousShardOwnerWasDifferent() bool {
	return s.previousShardOwnerWasDifferent
}

func (s *contextImpl) GetEventsCache() events.Cache {
	// the shard needs to be restarted to release the shard cache once global mode is on.
	if s.config.EventsCacheGlobalEnable() {
		return s.GetEventCache()
	}
	return s.eventsCache
}

func (s *contextImpl) GetLogger() log.Logger {
	return s.logger
}

func (s *contextImpl) GetThrottledLogger() log.Logger {
	return s.throttledLogger
}

func (s *contextImpl) GetReplicationBudgetManager() cache.Manager {
	return s.replicationBudgetManager
}

func (s *contextImpl) getRangeID() int64 {
	return s.shardInfo.RangeID
}

func (s *contextImpl) GetRangeID() int64 {
	return atomic.LoadInt64(&s.rangeID)
}

func (s *contextImpl) closedError() error {
	closedAt := s.closedAt.Load()
	if closedAt == nil {
		return nil
	}

	return &ErrShardClosed{
		Msg:      "shard closed",
		ClosedAt: *closedAt,
	}
}

func (s *contextImpl) closeShard() {
	if !s.closedAt.CompareAndSwap(nil, common.TimePtr(time.Now())) {
		return
	}

	s.logger.Info("Shard context closeShard called")
	go func() {
		s.closeCallback(s.shardID, s.shardItem)
	}()

	// fails any writes that may start after this point.
	s.shardInfo.RangeID = -1
	atomic.StoreInt64(&s.rangeID, s.shardInfo.RangeID)
}

func (s *contextImpl) generateTaskIDLocked() (int64, error) {
	if err := s.updateRangeIfNeededLocked(); err != nil {
		return -1, err
	}

	taskID := s.taskSequenceNumber
	s.taskSequenceNumber++

	return taskID, nil
}

func (s *contextImpl) updateRangeIfNeededLocked() error {
	if s.taskSequenceNumber < s.maxTaskSequenceNumber {
		return nil
	}

	return s.renewRangeLocked()
}

// renewRangeLocked moves the shard to the next range while this host owns it. It writes the whole
// in-memory shard info, which is safe because the owner's in-memory state is newer than the
// persisted one. It must not be used to take a shard from another host; use acquireRangeLocked for that.
func (s *contextImpl) renewRangeLocked() error {
	updatedShardInfo := s.shardInfo.ToNilSafeCopy()
	updatedShardInfo.RangeID++

	var err error
	if err := s.closedError(); err != nil {
		return err
	}
	err = s.GetShardManager().UpdateShard(context.Background(), &persistence.UpdateShardRequest{
		ShardInfo:       updatedShardInfo,
		PreviousRangeID: s.shardInfo.RangeID})
	switch err.(type) {
	case nil:
	case *persistence.ShardOwnershipLostError:
		// Shard is stolen, trigger history engine shutdown
		s.logger.Warn(
			"Closing shard: renewRangeLocked failed due to stolen shard.",
			tag.Error(err),
		)
		s.closeShard()
	default:
		s.logger.Warn("UpdateShard failed with an unknown error.",
			tag.Error(err),
			tag.ShardRangeID(updatedShardInfo.RangeID),
			tag.PreviousShardRangeID(s.shardInfo.RangeID))
	}
	if err != nil {
		// Failure in updating shard to grab new RangeID
		s.logger.Error("renewRangeLocked failed.",
			tag.StoreOperationUpdateShard,
			tag.Error(err),
			tag.ShardRangeID(updatedShardInfo.RangeID),
			tag.PreviousShardRangeID(s.shardInfo.RangeID))
		return err
	}

	s.setRangeLocked(updatedShardInfo)
	s.recordPersistedTimerAckLevelLocked(updatedShardInfo)
	return nil
}

// useAcquiredRangeLocked starts using the range acquired by acquireShard, and persists the shard info.
// s.shardInfo must be the shard info returned by ShardManager.AcquireShard, with Owner and StolenSinceRenew
// updated. AcquireShard only changes the range ID, so this write records the new owner and stolen count.
// It is fenced by the acquired range ID.
func (s *contextImpl) useAcquiredRangeLocked() error {
	s.setRangeLocked(s.shardInfo)
	// This write is part of acquiring the shard, so it must not change lastUpdated. Otherwise the first
	// shard info update after the acquire, such as a new queue ack level, would be throttled for
	// ShardUpdateMinInterval, and lastUpdated is also used for the shard acquisition latency metric.
	lastUpdated := s.lastUpdated
	err := s.forceUpdateShardInfoLocked()
	s.lastUpdated = lastUpdated
	if err != nil {
		s.logger.Error("Failed to persist acquired shard.",
			tag.StoreOperationUpdateShard,
			tag.Error(err),
			tag.ShardRangeID(s.shardInfo.RangeID))
		return err
	}
	return nil
}

// setRangeLocked updates the shard context to use the range of shardInfo after it is persisted
func (s *contextImpl) setRangeLocked(shardInfo *persistence.ShardInfo) {
	s.taskSequenceNumber = shardInfo.RangeID << s.config.RangeSizeBits
	s.maxTaskSequenceNumber = (shardInfo.RangeID + 1) << s.config.RangeSizeBits
	s.immediateTaskMaxReadLevel = s.taskSequenceNumber - 1
	atomic.StoreInt64(&s.rangeID, shardInfo.RangeID)
	s.shardInfo = shardInfo

	s.logger.Info("Range updated for shardID",
		tag.ShardRangeID(s.shardInfo.RangeID),
		tag.Number(s.taskSequenceNumber),
		tag.NextNumber(s.maxTaskSequenceNumber))
}

func (s *contextImpl) updateMaxReadLevelLocked(rl int64) {
	if rl > s.immediateTaskMaxReadLevel {
		s.logger.Debug(fmt.Sprintf("Updating MaxReadLevel: %v", rl))
		s.immediateTaskMaxReadLevel = rl
	}
}

func (s *contextImpl) updateShardInfoLocked() error {
	return s.persistShardInfoLocked(false)
}

func (s *contextImpl) forceUpdateShardInfoLocked() error {
	return s.persistShardInfoLocked(true)
}

func (s *contextImpl) persistShardInfoLocked(
	isForced bool,
) error {

	if err := s.closedError(); err != nil {
		return err
	}

	var err error
	now := clock.NewRealTimeSource().Now()
	if !isForced && s.lastUpdated.Add(s.config.ShardUpdateMinInterval()).After(now) {
		return nil
	}
	updatedShardInfo := s.shardInfo.ToNilSafeCopy()
	s.emitShardInfoMetricsLogsLocked()

	err = s.GetShardManager().UpdateShard(context.Background(), &persistence.UpdateShardRequest{
		ShardInfo:       updatedShardInfo,
		PreviousRangeID: s.shardInfo.RangeID,
	})

	if err != nil {
		// Shard is stolen, trigger history engine shutdown
		if _, ok := err.(*persistence.ShardOwnershipLostError); ok {
			s.logger.Warn(
				"Closing shard: updateShardInfoLocked failed due to stolen shard.",
				tag.Error(err),
			)
			s.closeShard()
		}
	} else {
		s.lastUpdated = now
		s.recordPersistedTimerAckLevelLocked(updatedShardInfo)
	}

	return err
}

func (s *contextImpl) emitShardInfoMetricsLogsLocked() {
	currentCluster := s.GetClusterMetadata().GetCurrentClusterName()
	clusterInfo := s.GetClusterMetadata().GetAllClusterInfo()

	minTransferLevel := s.shardInfo.ClusterTransferAckLevel[currentCluster]
	maxTransferLevel := s.shardInfo.ClusterTransferAckLevel[currentCluster]
	for clusterName, v := range s.shardInfo.ClusterTransferAckLevel {
		if !clusterInfo[clusterName].Enabled {
			continue
		}

		if v < minTransferLevel {
			minTransferLevel = v
		}
		if v > maxTransferLevel {
			maxTransferLevel = v
		}
	}
	diffTransferLevel := maxTransferLevel - minTransferLevel

	minTimerLevel := s.shardInfo.ClusterTimerAckLevel[currentCluster]
	maxTimerLevel := s.shardInfo.ClusterTimerAckLevel[currentCluster]
	for clusterName, v := range s.shardInfo.ClusterTimerAckLevel {
		if !clusterInfo[clusterName].Enabled {
			continue
		}

		if v.Before(minTimerLevel) {
			minTimerLevel = v
		}
		if v.After(maxTimerLevel) {
			maxTimerLevel = v
		}
	}
	diffTimerLevel := maxTimerLevel.Sub(minTimerLevel)

	replicationLag := s.immediateTaskMaxReadLevel - s.shardInfo.ReplicationAckLevel
	transferLag := s.immediateTaskMaxReadLevel - s.shardInfo.TransferAckLevel
	timerLag := time.Since(s.shardInfo.TimerAckLevel)

	transferFailoverInProgress := len(s.failoverLevels[persistence.HistoryTaskCategoryTransfer])
	timerFailoverInProgress := len(s.failoverLevels[persistence.HistoryTaskCategoryTimer])

	if s.config.EmitShardDiffLog() &&
		(logWarnTransferLevelDiff < diffTransferLevel ||
			logWarnTimerLevelDiff < diffTimerLevel ||
			logWarnTransferLevelDiff < transferLag ||
			logWarnTimerLevelDiff < timerLag) {

		logger := s.logger.WithTags(
			tag.ShardTime(s.remoteClusterCurrentTime),
			tag.ShardReplicationAck(s.shardInfo.ReplicationAckLevel),
			tag.ShardTimerAcks(s.shardInfo.ClusterTimerAckLevel),
			tag.ShardTransferAcks(s.shardInfo.ClusterTransferAckLevel),
		)

		logger.Warn("Shard ack levels diff exceeds warn threshold.")
	}

	metricsScope := s.GetMetricsClient().Scope(metrics.ShardInfoScope)
	metricsScope.RecordTimer(metrics.ShardInfoTransferDiffTimer, time.Duration(diffTransferLevel))
	metricsScope.IntExponentialHistogram(metrics.ShardInfoTransferDiffHistogram, int(diffTransferLevel))

	metricsScope.RecordTimer(metrics.ShardInfoTimerDiffTimer, diffTimerLevel)
	metricsScope.ExponentialHistogram(metrics.ShardInfoTimerDiffHistogram, diffTimerLevel)

	metricsScope.RecordTimer(metrics.ShardInfoReplicationLagTimer, time.Duration(replicationLag))
	metricsScope.IntExponentialHistogram(metrics.ShardInfoReplicationLagHistogram, int(replicationLag))

	metricsScope.RecordTimer(metrics.ShardInfoTransferLagTimer, time.Duration(transferLag))
	metricsScope.IntExponentialHistogram(metrics.ShardInfoTransferLagHistogram, int(transferLag))

	metricsScope.RecordTimer(metrics.ShardInfoTimerLagTimer, timerLag)
	metricsScope.ExponentialHistogram(metrics.ShardInfoTimerLagHistogram, timerLag)

	metricsScope.RecordTimer(metrics.ShardInfoTransferFailoverInProgressTimer, time.Duration(transferFailoverInProgress))
	metricsScope.IntExponentialHistogram(metrics.ShardInfoTransferFailoverInProgressHistogram, transferFailoverInProgress)

	metricsScope.RecordTimer(metrics.ShardInfoTimerFailoverInProgressTimer, time.Duration(timerFailoverInProgress))
	metricsScope.IntExponentialHistogram(metrics.ShardInfoTimerFailoverInProgressHistogram, timerFailoverInProgress)
}

func (s *contextImpl) allocateTaskIDsLocked(
	domainEntry *cache.DomainCacheEntry,
	workflowID string,
	tasksByCategory map[persistence.HistoryTaskCategory][]persistence.Task,
	immediateTaskMaxReadLevel *int64,
) error {
	var err error
	var replicationTasks []persistence.Task
	for c, tasks := range tasksByCategory {
		switch c.Type() {
		case persistence.HistoryTaskCategoryTypeImmediate:
			if c.ID() == persistence.HistoryTaskCategoryIDReplication {
				replicationTasks = tasks
				continue
			}
			err = s.allocateTransferIDsLocked(tasks, immediateTaskMaxReadLevel)
		case persistence.HistoryTaskCategoryTypeScheduled:
			err = s.allocateTimerIDsLocked(domainEntry, workflowID, tasks)
		}
		if err != nil {
			return err
		}
	}

	// Ensure that task IDs for replication tasks are generated last.
	// This allows optimizing replication by checking whether there no potential tasks to read.
	return s.allocateTransferIDsLocked(
		replicationTasks,
		immediateTaskMaxReadLevel,
	)
}

func (s *contextImpl) allocateTransferIDsLocked(
	tasks []persistence.Task,
	immediateTaskMaxReadLevel *int64,
) error {
	now := s.GetTimeSource().Now()

	for _, task := range tasks {
		id, err := s.generateTaskIDLocked()
		if err != nil {
			return err
		}
		s.logger.Debug(fmt.Sprintf("Assigning task ID: %v", id))
		task.SetTaskID(id)
		// only set task visibility timestamp if it's not set
		if task.GetVisibilityTimestamp().IsZero() {
			task.SetVisibilityTimestamp(now)
		}
		*immediateTaskMaxReadLevel = id
	}
	return nil
}

// NOTE: allocateTimerIDsLocked should always been called after assigning taskID for transferTasks when assigning taskID together,
// because Cadence Indexer assume timer taskID of deleteWorkflowExecution is larger than transfer taskID of closeWorkflowExecution
// for a given workflow.
func (s *contextImpl) allocateTimerIDsLocked(
	domainEntry *cache.DomainCacheEntry,
	workflowID string,
	timerTasks []persistence.Task,
) error {
	now := s.GetTimeSource().Now().Truncate(persistence.DBTimestampMinPrecision)
	// assign IDs for the timer tasks. They need to be assigned under shard lock.
	cluster := s.GetClusterMetadata().GetCurrentClusterName()
	for _, task := range timerTasks {
		ts := task.GetVisibilityTimestamp().Truncate(persistence.DBTimestampMinPrecision)
		// always use current cluster's max read level for queue v2, and this is safe for rollback,
		// because if we go back to queue v1, the standby queue and active queue will start from the same ack level to read tasks
		if task.GetVersion() != constants.EmptyVersion && !s.GetConfig().EnableTimerQueueV2(s.shardID) {
			// cannot use version to determine the corresponding cluster for timer task
			// this is because during failover, timer task should be created as active
			// or otherwise, failover + active processing logic may not pick up the task.
			cluster = domainEntry.GetReplicationConfig().ActiveClusterName

			if domainEntry.GetReplicationConfig().IsActiveActive() {
				// Note: This doesn't work for initial backoff timer task because the workflow's active-cluster-selection-policy row is not stored yet.
				// Therefore GetActiveClusterInfoByWorkflow returns current cluster (fallback logic in activecluster manager)
				// Queue v2 doesn't use this logic and it must be enabled to properly handle initial backoff timer task for active-active domains.
				// Leaving this code block instead of rejecting the whole id allocation request.
				// Active-active domains should not be used in Cadence clusters that don't have queue v2 enabled.
				ctx, cancel := context.WithTimeout(context.Background(), activeClusterLookupTimeout)
				lookupRes, err := s.GetActiveClusterManager().GetActiveClusterInfoByWorkflow(ctx, task.GetDomainID(), task.GetWorkflowID(), task.GetRunID())
				cancel()
				if err != nil {
					return err
				}
				cluster = lookupRes.ActiveClusterName
			}
		}

		readCursorTS := s.scheduledTaskMaxReadLevelMap[cluster]
		// make sure scheduled task timestamp is higher than
		// 1. max read level, so that queue processor can read the task back.
		// 2. current time. Otherwise the task timestamp is in the past and causes aritical load latency in queue processor metrics.
		// Above cases can happen if shard move and new host have a time SKU,
		// or there is db write delay, or we are simply (re-)generating tasks for an old workflow.

		// Only log warnings for local-domain tasks (EmptyVersion) and tasks owned by the current cluster.
		// Remote/standby tasks are expected to have timestamps before the local read level or current time,
		// so these warnings would be noisy and not actionable for this host.
		shouldLog := task.GetVersion() == constants.EmptyVersion
		if !shouldLog {
			clusterName, err := s.GetClusterMetadata().ClusterNameForFailoverVersion(task.GetVersion())
			shouldLog = err == nil && clusterName == s.GetClusterMetadata().GetCurrentClusterName()
		}
		if ts.Before(readCursorTS) {
			// This can happen if shard move and new host have a time SKU, or there is db write delay.
			// We generate a new timer ID using timerMaxReadLevel.
			if shouldLog {
				s.logger.Warn("New timer generated is less than read level",
					tag.WorkflowDomainID(domainEntry.GetInfo().ID),
					tag.WorkflowID(workflowID),
					tag.Timestamp(ts),
					tag.CursorTimestamp(readCursorTS),
					tag.LagDuration(readCursorTS.Sub(ts)),
					tag.ClusterName(cluster),
					tag.ValueShardAllocateTimerBeforeRead)
			}
			ts = readCursorTS.Add(persistence.DBTimestampMinPrecision)
		}
		if ts.Before(now) {
			if shouldLog {
				s.logger.Warn("New timer generated is in the past",
					tag.WorkflowDomainID(domainEntry.GetInfo().ID),
					tag.WorkflowID(workflowID),
					tag.Timestamp(ts),
					tag.LagDuration(now.Sub(ts)),
					tag.ValueShardAllocateTimerBeforeRead)
			}
			ts = now.Add(persistence.DBTimestampMinPrecision)
		}
		task.SetVisibilityTimestamp(ts)

		seqNum, err := s.generateTaskIDLocked()
		if err != nil {
			return err
		}
		task.SetTaskID(seqNum)
		visibilityTs := task.GetVisibilityTimestamp()
		s.logger.Debug(fmt.Sprintf("Assigning new timer (timestamp: %v, seq: %v)) ackLeveL: %v",
			visibilityTs, task.GetTaskID(), s.shardInfo.TimerAckLevel))
	}
	return nil
}

func (s *contextImpl) SetCurrentTime(cluster string, currentTime time.Time) {
	s.Lock()
	defer s.Unlock()
	if cluster != s.GetClusterMetadata().GetCurrentClusterName() {
		prevTime := s.remoteClusterCurrentTime[cluster]
		if prevTime.Before(currentTime) {
			s.remoteClusterCurrentTime[cluster] = currentTime
		}
	} else {
		panic("Cannot set current time for current cluster")
	}
}

func (s *contextImpl) GetCurrentTime(cluster string) time.Time {
	s.RLock()
	defer s.RUnlock()
	return s.getCurrentTimeLocked(cluster)
}

// getCurrentTimeLocked returns the current time for a cluster without acquiring the shard lock.
func (s *contextImpl) getCurrentTimeLocked(cluster string) time.Time {
	if cluster != s.GetClusterMetadata().GetCurrentClusterName() {
		return s.remoteClusterCurrentTime[cluster]
	}
	return s.GetTimeSource().Now()
}

func (s *contextImpl) GetLastUpdatedTime() time.Time {
	s.RLock()
	defer s.RUnlock()
	return s.lastUpdated
}

func (s *contextImpl) ReplicateFailoverMarkers(
	ctx context.Context,
	markers []*persistence.FailoverMarkerTask,
) error {
	if err := s.closedError(); err != nil {
		return err
	}

	tasks := make([]persistence.Task, 0, len(markers))
	for _, marker := range markers {
		tasks = append(tasks, marker)
	}

	s.Lock()
	defer s.Unlock()

	immediateTaskMaxReadLevel := int64(0)
	if err := s.allocateTransferIDsLocked(
		tasks,
		&immediateTaskMaxReadLevel,
	); err != nil {
		return err
	}

	var err error
	if err := s.closedError(); err != nil {
		return err
	}
	err = s.executionManager.CreateFailoverMarkerTasks(
		ctx,
		&persistence.CreateFailoverMarkersRequest{
			RangeID: s.getRangeID(),
			Markers: markers,
			ShardID: common.Ptr(s.shardID),
		},
	)
	switch err.(type) {
	case nil:
		// Update MaxReadLevel if write to DB succeeds
		s.updateMaxReadLevelLocked(immediateTaskMaxReadLevel)
	case *persistence.ShardOwnershipLostError:
		// do not retry on ShardOwnershipLostError
		s.logger.Warn(
			"Closing shard: ReplicateFailoverMarkers failed due to stolen shard.",
			tag.Error(err),
		)
		s.closeShard()
	default:
		s.logger.Error(
			"Failed to insert the failover marker into replication queue.",
			tag.Error(err),
		)
	}
	return err
}

func (s *contextImpl) EnqueueAsyncWorkflowMessage(
	ctx context.Context,
	request *persistence.EnqueueAsyncWorkflowMessageRequest,
) (int64, error) {
	if err := s.closedError(); err != nil {
		return 0, err
	}

	s.asyncEnqueueMu.Lock()
	defer s.asyncEnqueueMu.Unlock()

	for {
		messageID, rangeID, err := s.allocateAsyncWorkflowMessageID()
		if err != nil {
			return 0, err
		}
		request.MessageID = messageID
		request.RangeID = rangeID

		err = s.GetService().GetPersistenceBean().GetAsyncWorkflowQueueManager().EnqueueAsyncWorkflowMessage(ctx, request)
		if err == nil {
			return messageID, nil
		}
		if !errors.As(err, new(*persistence.ShardOwnershipLostError)) || !s.renewedRangeSince(rangeID) {
			return 0, err
		}
		// This host renewed its own range while the write was in flight, so the store compared against a
		// range id this host no longer uses. Retry under the new range; the first row is a duplicate the
		// consumer dedups by request id.
	}
}

// allocateAsyncWorkflowMessageID takes the shard lock only long enough to allocate the id, confirm the
// shard is still open and read the range id the id was minted under. Callers must hold asyncEnqueueMu so
// the write that follows keeps allocation order.
func (s *contextImpl) allocateAsyncWorkflowMessageID() (messageID int64, rangeID int64, err error) {
	s.Lock()
	defer s.Unlock()

	messageID, err = s.generateTaskIDLocked()
	if err != nil {
		return 0, 0, err
	}
	if err := s.closedError(); err != nil {
		return 0, 0, err
	}
	return messageID, s.shardInfo.RangeID, nil
}

// renewedRangeSince reports whether this shard is still open and has renewed its range since rangeID was
// read. If not, the store saw another owner's range id and the shard is closed. Called after the store
// rejected an async enqueue with ShardOwnershipLostError.
func (s *contextImpl) renewedRangeSince(rangeID int64) bool {
	s.Lock()
	defer s.Unlock()

	if s.closedError() == nil && s.shardInfo.RangeID != rangeID {
		return true
	}
	s.closeShard()
	return false
}

// reinjectExecutionKey groups reinjected tasks by the execution they belong to, so
// allocateTaskIDsLocked can allocate IDs on a per-execution basis.
type reinjectExecutionKey struct {
	domainID   string
	workflowID string
}

func (s *contextImpl) ReinjectHistoryTasks(
	ctx context.Context,
	tasks []persistence.Task,
) error {
	if err := s.closedError(); err != nil {
		return err
	}

	tasksByExecution := make(map[reinjectExecutionKey]persistence.HistoryTasksByCategory)
	for _, task := range tasks {
		key := reinjectExecutionKey{domainID: task.GetDomainID(), workflowID: task.GetWorkflowID()}
		if tasksByExecution[key] == nil {
			tasksByExecution[key] = make(persistence.HistoryTasksByCategory)
		}
		category := task.GetTaskCategory()
		tasksByExecution[key][category] = append(tasksByExecution[key][category], task)
	}

	// Resolve domain entries before taking the shard lock to minimize the time spent holding the lock.
	// TODO(c-warren): Only timer tasks require a domain entry; transfer tasks are shard-global and don't need it.
	// Either only resolve domain entries for timer tasks or accept the additional cache hits.
	domainEntries := make(map[string]*cache.DomainCacheEntry)
	for key := range tasksByExecution {
		if _, ok := domainEntries[key.domainID]; ok {
			continue
		}
		domainEntry, err := s.GetDomainCache().GetDomainByID(key.domainID)
		if err != nil {
			return err
		}
		domainEntries[key.domainID] = domainEntry
	}

	s.Lock()
	defer s.Unlock()

	return s.reinjectHistoryTasksLocked(ctx, tasksByExecution, domainEntries)
}

func (s *contextImpl) reinjectHistoryTasksLocked(
	ctx context.Context,
	tasksByExecution map[reinjectExecutionKey]persistence.HistoryTasksByCategory,
	domainEntries map[string]*cache.DomainCacheEntry,
) error {
	immediateTaskMaxReadLevel := int64(0)
	// tasksByCategory is built after allocation of taskIDs. It is used to build the persistence request.
	tasksByCategory := make(persistence.HistoryTasksByCategory)
	for key, executionTasks := range tasksByExecution {
		if err := s.allocateTaskIDsLocked(
			domainEntries[key.domainID],
			key.workflowID,
			executionTasks,
			&immediateTaskMaxReadLevel,
		); err != nil {
			return err
		}
		for category, categoryTasks := range executionTasks {
			tasksByCategory[category] = append(tasksByCategory[category], categoryTasks...)
		}
	}

	if err := s.closedError(); err != nil {
		return err
	}
	err := s.executionManager.CreateHistoryTasks(
		ctx,
		&persistence.CreateHistoryTasksRequest{
			ShardID:         common.Ptr(s.shardID),
			RangeID:         s.getRangeID(),
			TasksByCategory: tasksByCategory,
		},
	)
	if err == nil {
		// Update MaxReadLevel if write to DB succeeds
		s.updateMaxReadLevelLocked(immediateTaskMaxReadLevel)
	} else if errors.As(err, new(*persistence.ShardOwnershipLostError)) {
		// If Shard ownership has been lost, close the shard and return the error.
		s.logger.Warn(
			"Closing shard: ReinjectHistoryTasks failed due to stolen shard.",
			tag.Error(err),
		)
		s.closeShard()
	} else {
		s.logger.Error(
			"Failed to re-inject history DLQ tasks into the executions table.",
			tag.Error(err),
		)
	}
	return err
}

func (s *contextImpl) AddingPendingFailoverMarker(
	marker *types.FailoverMarkerAttributes,
) error {
	domainEntry, err := s.GetDomainCache().GetDomainByID(marker.GetDomainID())
	if err != nil {
		return err
	}
	// if the domain is active the marker is expired
	isActive := domainEntry.IsActiveIn(s.GetClusterMetadata().GetCurrentClusterName())
	domainStatus := domainEntry.GetInfo().Status
	// if the domain is no longer pending-active and the marker belongs to that completed failover,
	// the marker is stale and should be dropped to avoid an infinite re-notify loop
	failoverCompleted := !domainEntry.IsDomainPendingActive() && domainEntry.GetFailoverVersion() >= marker.GetFailoverVersion()

	if domainStatus == persistence.DomainStatusDeprecated || isActive || domainEntry.GetFailoverVersion() > marker.GetFailoverVersion() || failoverCompleted {
		s.logger.Info("Skipped pending failover marker",
			tag.WorkflowDomainName(domainEntry.GetInfo().Name),
			tag.Reason(failoverMarkerSkipReason(isActive, failoverCompleted, domainEntry.GetFailoverVersion(), marker.GetFailoverVersion(), domainStatus)),
		)
		return nil
	}

	s.Lock()
	defer s.Unlock()

	s.shardInfo.PendingFailoverMarkers = append(s.shardInfo.PendingFailoverMarkers, marker)
	return s.forceUpdateShardInfoLocked()
}

func failoverMarkerSkipReason(isActive, failoverCompleted bool, domainFailoverVersion, markerFailoverVersion int64, domainStatus int) string {
	switch {
	case domainStatus == persistence.DomainStatusDeprecated:
		return "domain is deprecated"
	case isActive:
		return "domain is active in current cluster"
	case domainFailoverVersion > markerFailoverVersion:
		return "domain failover version is newer than marker"
	case failoverCompleted:
		return "domain failover already completed"
	default:
		return "unknown"
	}
}

func (s *contextImpl) ValidateAndUpdateFailoverMarkers() ([]*types.FailoverMarkerAttributes, error) {

	completedFailoverMarkers := make(map[*types.FailoverMarkerAttributes]struct{})
	var pendingMarkers []*types.FailoverMarkerAttributes

	s.RLock()
	// get a copy of pending markers while holding read lock
	pendingMarkers = make([]*types.FailoverMarkerAttributes, len(s.shardInfo.PendingFailoverMarkers))
	copy(pendingMarkers, s.shardInfo.PendingFailoverMarkers)

	for _, marker := range s.shardInfo.PendingFailoverMarkers {
		domainEntry, err := s.GetDomainCache().GetDomainByID(marker.GetDomainID())
		if err != nil {
			// if the domain no longer exists, drop the marker so it does not
			// stay stuck in PendingFailoverMarkers forever — otherwise this
			// one orphan marker would also bail the loop and prevent cleanup
			// of every other marker in the slice
			var notExists *types.EntityNotExistsError
			if errors.As(err, &notExists) {
				s.logger.Info("Dropped pending failover marker",
					tag.WorkflowDomainID(marker.GetDomainID()),
					tag.Reason("domain no longer exists"),
				)
				completedFailoverMarkers[marker] = struct{}{}
				continue
			}
			s.RUnlock()
			return nil, err
		}

		isActive := domainEntry.IsActiveIn(s.GetClusterMetadata().GetCurrentClusterName())
		domainStatus := domainEntry.GetInfo().Status
		failoverCompleted := !domainEntry.IsDomainPendingActive() && domainEntry.GetFailoverVersion() >= marker.GetFailoverVersion()

		// Drop failover markers if domain is deprecated
		// or domain is already active in the currentCluster
		// or domain have been failed over
		// or the failover this marker belongs to has already completed (no longer pending-active)
		if domainStatus == persistence.DomainStatusDeprecated || isActive || domainEntry.GetFailoverVersion() > marker.GetFailoverVersion() || failoverCompleted {
			s.logger.Info("Dropped pending failover marker",
				tag.WorkflowDomainName(domainEntry.GetInfo().Name),
				tag.Reason(failoverMarkerSkipReason(isActive, failoverCompleted, domainEntry.GetFailoverVersion(), marker.GetFailoverVersion(), domainStatus)),
			)
			completedFailoverMarkers[marker] = struct{}{}
		}
	}
	s.RUnlock()

	if len(completedFailoverMarkers) == 0 {
		// No markers to clean up, return the copy
		return pendingMarkers, nil
	}

	// clean up all pending failover tasks
	s.Lock()
	defer s.Unlock()

	// Re-read the current state since it might have changed
	currentPendingMarkers := s.shardInfo.PendingFailoverMarkers
	remainingMarkers := make([]*types.FailoverMarkerAttributes, 0, len(currentPendingMarkers))

	for _, marker := range currentPendingMarkers {
		if _, ok := completedFailoverMarkers[marker]; !ok {
			remainingMarkers = append(remainingMarkers, marker)
		}
	}

	s.shardInfo.PendingFailoverMarkers = remainingMarkers
	if err := s.updateShardInfoLocked(); err != nil {
		return nil, err
	}

	return s.shardInfo.PendingFailoverMarkers, nil
}

func acquireShard(
	shardItem *historyShardsItem,
	closeCallback func(int, *historyShardsItem),
) (Context, error) {

	var shardInfo *persistence.ShardInfo

	retryPolicy := backoff.NewExponentialRetryPolicy(50 * time.Millisecond)
	retryPolicy.SetMaximumInterval(time.Second)
	retryPolicy.SetExpirationInterval(5 * time.Second)

	retryPredicate := func(err error) bool {
		if persistence.IsTransientError(err) {
			return true
		}
		_, ok := err.(*persistence.ShardAlreadyExistError)
		return ok
	}

	getShard := func(ctx context.Context) error {
		resp, err := shardItem.GetShardManager().GetShard(ctx, &persistence.GetShardRequest{
			ShardID: shardItem.shardID,
		})
		if err == nil {
			shardInfo = resp.ShardInfo
			return nil
		}
		if _, ok := err.(*types.EntityNotExistsError); !ok {
			return err
		}

		// EntityNotExistsError error
		shardInfo = &persistence.ShardInfo{
			ShardID:          shardItem.shardID,
			RangeID:          0,
			TransferAckLevel: 0,
		}
		return shardItem.GetShardManager().CreateShard(ctx, &persistence.CreateShardRequest{ShardInfo: shardInfo})
	}

	throttleRetry := backoff.NewThrottleRetry(
		backoff.WithRetryPolicy(retryPolicy),
		backoff.WithRetryableError(retryPredicate),
	)
	err := throttleRetry.Do(context.Background(), getShard)
	if err != nil {
		shardItem.logger.Error("Fail to acquire shard.", tag.Error(err))
		return nil, err
	}

	// Fence the previous owner first by changing only the range ID, and then use the shard info read
	// after the fence. Writing the shard info read above together with the new range ID could overwrite
	// a state the previous owner persisted in between, such as a higher timer ack level, and the previous
	// owner may already have deleted timer tasks below that ack level.
	// AcquireShard is not retried: if it timed out after the range ID changed, a retry from the same range
	// fails anyway, and the shard controller acquires the shard again from the new range.
	acquireResp, err := shardItem.GetShardManager().AcquireShard(context.Background(), &persistence.AcquireShardRequest{
		ShardID:         shardItem.shardID,
		PreviousRangeID: shardInfo.RangeID,
	})
	if err != nil {
		shardItem.logger.Error("Fail to acquire shard.",
			tag.StoreOperationAcquireShard,
			tag.Error(err),
			tag.PreviousShardRangeID(shardInfo.RangeID))
		return nil, err
	}
	shardInfo = acquireResp.ShardInfo

	updatedShardInfo := shardInfo.ToNilSafeCopy()
	ownershipChanged := shardInfo.Owner != shardItem.GetHostInfo().Identity()
	updatedShardInfo.Owner = shardItem.GetHostInfo().Identity()
	updatedShardInfo.StolenSinceRenew++

	// initialize the cluster current time to be the same as ack level
	remoteClusterCurrentTime := make(map[string]time.Time)
	// TODO: get this information from QueueState once TimerAckLevel field is deprecated
	scheduledTaskMaxReadLevelMap := make(map[string]time.Time)
	for clusterName := range shardItem.GetClusterMetadata().GetEnabledClusterInfo() {
		if clusterName != shardItem.GetClusterMetadata().GetCurrentClusterName() {
			if currentTime, ok := shardInfo.ClusterTimerAckLevel[clusterName]; ok {
				remoteClusterCurrentTime[clusterName] = currentTime
				scheduledTaskMaxReadLevelMap[clusterName] = currentTime
			} else {
				remoteClusterCurrentTime[clusterName] = shardInfo.TimerAckLevel
				scheduledTaskMaxReadLevelMap[clusterName] = shardInfo.TimerAckLevel
			}
		} else { // active cluster
			scheduledTaskMaxReadLevelMap[clusterName] = shardInfo.TimerAckLevel
		}

		scheduledTaskMaxReadLevelMap[clusterName] = scheduledTaskMaxReadLevelMap[clusterName].Truncate(persistence.DBTimestampMinPrecision)
	}

	executionMgr := shardItem.GetExecutionManager()

	context := &contextImpl{
		Resource:                     shardItem.Resource,
		shardItem:                    shardItem,
		shardID:                      shardItem.shardID,
		activeClusterManager:         shardItem.GetActiveClusterManager(),
		shardInfo:                    updatedShardInfo,
		closeCallback:                closeCallback,
		config:                       shardItem.config,
		remoteClusterCurrentTime:     remoteClusterCurrentTime,
		scheduledTaskMaxReadLevelMap: scheduledTaskMaxReadLevelMap, // use ack to init read level
		failoverLevels:               make(map[persistence.HistoryTaskCategory]map[string]persistence.FailoverLevel),
		historyTaskDLQWriter: &shardedHistoryTaskDLQWriter{
			writer:              shardItem.GetHistoryTaskDLQManager(),
			dlqAckLevelsCreated: make(map[dlqAckLevelKey]struct{}),
		},
		logger:                         shardItem.logger,
		throttledLogger:                shardItem.throttledLogger,
		previousShardOwnerWasDifferent: ownershipChanged,
		replicationBudgetManager:       shardItem.replicationBudgetManager,
	}

	// set after the literal: the notifier captures method values, so the context must exist first
	context.executionManager = newNotifyingExecutionManager(executionMgr, newTaskNotifier(
		context.shardID, context.config, context.logger,
		context.GetEngine, context.fetchClusterCurrentTimesLocked,
	))

	// TODO remove once migrated to global event cache
	context.eventsCache = events.NewCache(
		context.shardID,
		context.Resource.GetHistoryManager(),
		context.config,
		context.logger,
		context.Resource.GetMetricsClient(),
		shardItem.GetDomainCache(),
	)

	context.logger.Debug(fmt.Sprintf("Global event cache mode: %v", context.config.EventsCacheGlobalEnable()))

	if err := context.useAcquiredRangeLocked(); err != nil {
		return nil, err
	}

	return context, nil
}

func (s *contextImpl) getEventsFromWorkflowSnapshot(snapshot *persistence.WorkflowSnapshot) []simulation.E {
	if snapshot == nil {
		return nil
	}
	var events []simulation.E
	for category, tasks := range snapshot.TasksByCategory {
		for _, task := range tasks {
			events = append(events, simulation.E{
				EventName:  simulation.EventNameCreateHistoryTask,
				Host:       s.config.HostName,
				ShardID:    s.shardID,
				DomainID:   task.GetDomainID(),
				WorkflowID: task.GetWorkflowID(),
				RunID:      task.GetRunID(),
				Payload: map[string]any{
					"task_category": category.Name(),
					"task_type":     task.GetTaskType(),
					"task_key":      task.GetTaskKey(),
					"range_id":      s.GetRangeID(),
				},
			})
		}
	}
	return events
}

func (s *contextImpl) getEventsFromWorkflowMutation(mutation *persistence.WorkflowMutation) []simulation.E {
	if mutation == nil {
		return nil
	}
	var events []simulation.E
	for category, tasks := range mutation.TasksByCategory {
		for _, task := range tasks {
			events = append(events, simulation.E{
				EventName:  simulation.EventNameCreateHistoryTask,
				Host:       s.config.HostName,
				ShardID:    s.shardID,
				DomainID:   task.GetDomainID(),
				WorkflowID: task.GetWorkflowID(),
				RunID:      task.GetRunID(),
				Payload: map[string]any{
					"task_category": category.Name(),
					"task_type":     task.GetTaskType(),
					"task_key":      task.GetTaskKey(),
					"range_id":      s.GetRangeID(),
				},
			})
		}
	}
	return events
}

func (s *contextImpl) logCreateWorkflowExecutionEvents(request *persistence.CreateWorkflowExecutionRequest) {
	if !simulation.Enabled() {
		return
	}
	events := s.getEventsFromWorkflowSnapshot(&request.NewWorkflowSnapshot)
	simulation.LogEvents(events...)
}

func (s *contextImpl) logUpdateWorkflowExecutionEvents(request *persistence.UpdateWorkflowExecutionRequest) {
	if !simulation.Enabled() {
		return
	}
	events := s.getEventsFromWorkflowMutation(&request.UpdateWorkflowMutation)
	simulation.LogEvents(events...)
	events = s.getEventsFromWorkflowSnapshot(request.NewWorkflowSnapshot)
	simulation.LogEvents(events...)
}

func (s *contextImpl) logConflictResolveWorkflowExecutionEvents(request *persistence.ConflictResolveWorkflowExecutionRequest) {
	if !simulation.Enabled() {
		return
	}
	events := s.getEventsFromWorkflowMutation(request.CurrentWorkflowMutation)
	simulation.LogEvents(events...)
	events = s.getEventsFromWorkflowSnapshot(&request.ResetWorkflowSnapshot)
	simulation.LogEvents(events...)
	events = s.getEventsFromWorkflowSnapshot(request.NewWorkflowSnapshot)
	simulation.LogEvents(events...)
}

// fetchClusterCurrentTimesLocked returns current times for all standby clusters referenced by timerTasks.
// Caller must hold s.Lock() or s.RLock().
func (s *contextImpl) fetchClusterCurrentTimesLocked(timerTasks []persistence.Task) map[string]time.Time {
	currentCluster := s.GetClusterMetadata().GetCurrentClusterName()
	clusterTimes := make(map[string]time.Time)
	for _, task := range timerTasks {
		clusterName, err := s.GetClusterMetadata().ClusterNameForFailoverVersion(task.GetVersion())
		if err != nil || clusterName == currentCluster {
			continue
		}
		if _, exists := clusterTimes[clusterName]; !exists {
			clusterTimes[clusterName] = s.getCurrentTimeLocked(clusterName)
		}
	}
	return clusterTimes
}

func (s *contextImpl) GetHistoryTaskDLQWriter() TaskDLQWriter {
	return s.historyTaskDLQWriter
}

// dlqAckLevelKey identifies a single DLQ partition + task category within a shard.
type dlqAckLevelKey struct {
	domainID              string
	clusterAttributeScope string
	clusterAttributeName  string
	taskCategoryID        int
}

// shardedHistoryTaskDLQWriter wraps the host-wide DLQ manager with a shard-scoped dedup cache so the
// idempotent ack-level write is issued at most once per partition/task-category for the life of the
// shard. It holds no shard reference: shardID is stamped onto each request by the caller.
type shardedHistoryTaskDLQWriter struct {
	writer TaskDLQWriter

	mu                  sync.Mutex
	dlqAckLevelsCreated map[dlqAckLevelKey]struct{}
}

var _ TaskDLQWriter = &shardedHistoryTaskDLQWriter{}

func (w *shardedHistoryTaskDLQWriter) CreateHistoryDLQTask(ctx context.Context, request persistence.CreateHistoryDLQTaskRequest) error {
	return w.writer.CreateHistoryDLQTask(ctx, request)
}

func (w *shardedHistoryTaskDLQWriter) CreateHistoryDLQAckLevelIfNotExists(ctx context.Context, request persistence.CreateHistoryDLQAckLevelRequest) error {
	key := dlqAckLevelKey{
		domainID:              request.DomainID,
		clusterAttributeScope: request.ClusterAttributeScope,
		clusterAttributeName:  request.ClusterAttributeName,
		taskCategoryID:        request.TaskCategory.ID(),
	}
	w.mu.Lock()
	_, cached := w.dlqAckLevelsCreated[key]
	w.mu.Unlock()
	if cached {
		return nil
	}
	if err := w.writer.CreateHistoryDLQAckLevelIfNotExists(ctx, request); err != nil {
		return err
	}
	w.mu.Lock()
	w.dlqAckLevelsCreated[key] = struct{}{}
	w.mu.Unlock()
	return nil
}
