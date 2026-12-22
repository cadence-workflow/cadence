// The MIT License (MIT)

// Copyright (c) 2017-2020 Uber Technologies Inc.

// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package queuev2

import (
	"context"
	"time"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/backoff"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/quotas"
	"github.com/uber/cadence/service/history/queue"
	"github.com/uber/cadence/service/history/shard"
	"github.com/uber/cadence/service/history/task"
)

const (
	alertChSize = 10
	// Non-default readers will use critical pending task count * this coefficient
	// as its max pending task count so that their loading will never trigger pending
	// task alert & action
	nonRootQueueMaxPendingTaskCoefficient = 0.8
)

type (
	Options struct {
		PageSize                             dynamicproperties.IntPropertyFn
		DeleteBatchSize                      dynamicproperties.IntPropertyFn
		DeleteMaxBatchCount                  dynamicproperties.IntPropertyFn // set only for the timer queue
		MaxPollRPS                           dynamicproperties.IntPropertyFn
		MaxPollInterval                      dynamicproperties.DurationPropertyFn
		MaxPollIntervalJitterCoefficient     dynamicproperties.FloatPropertyFn
		UpdateAckInterval                    dynamicproperties.DurationPropertyFn
		UpdateAckIntervalJitterCoefficient   dynamicproperties.FloatPropertyFn
		RedispatchInterval                   dynamicproperties.DurationPropertyFn
		MaxPendingTasksCount                 dynamicproperties.IntPropertyFn
		PollBackoffInterval                  dynamicproperties.DurationPropertyFn
		PollBackoffIntervalJitterCoefficient dynamicproperties.FloatPropertyFn
		VirtualSliceForceAppendInterval      dynamicproperties.DurationPropertyFn
		// monitor & mitigator options
		CriticalPendingTaskCount    dynamicproperties.IntPropertyFn
		EnablePendingTaskCountAlert func() bool
		MaxVirtualQueueCount        dynamicproperties.IntPropertyFn

		EnableValidator        dynamicproperties.BoolPropertyFn
		ValidationInterval     dynamicproperties.DurationPropertyFn
		MaxStartJitterInterval dynamicproperties.DurationPropertyFn
	}

	queueBase struct {
		shard           shard.Context
		taskProcessor   task.Processor
		logger          log.Logger
		metricsClient   metrics.Client
		metricsScope    metrics.Scope
		category        persistence.HistoryTaskCategory
		options         *Options
		timeSource      clock.TimeSource
		taskInitializer task.Initializer

		rescheduler           task.Rescheduler
		queueReader           QueueReader
		monitor               Monitor
		mitigator             Mitigator
		updateQueueStateTimer clock.Timer
		virtualQueueManager   VirtualQueueManager
		exclusiveAckLevel     persistence.HistoryTaskKey
		alertCh               chan *Alert
		newVirtualSliceState  VirtualSliceState

		// deletedTimerAckLevel is the persisted timer ack level that the last full timer delete reached.
		// It starts at zero, so the first update after the shard is acquired deletes below the persisted
		// level right away.
		deletedTimerAckLevel persistence.HistoryTaskKey

		updateQueueStateFn func(ctx context.Context)
	}
)

func newQueueBase(
	shard shard.Context,
	taskProcessor task.Processor,
	logger log.Logger,
	metricsClient metrics.Client,
	metricsScope metrics.Scope,
	category persistence.HistoryTaskCategory,
	taskExecutor task.Executor,
	queueReader QueueReader,
	options *Options,
) *queueBase {
	timeSource := shard.GetTimeSource()
	persistenceQueueState, err := shard.GetQueueState(category)
	if err != nil {
		logger.Fatal("Failed to get queue state, probably task category is not supported", tag.Error(err), tag.Dynamic("category", category))
	}
	logger.Info("loading queue state", tag.Dynamic("queue-state", persistenceQueueState))
	queueState := FromPersistenceQueueState(persistenceQueueState)
	exclusiveAckLevel, _ := getExclusiveAckLevelAndMaxQueueIDFromQueueState(queueState)

	rescheduler := task.NewRescheduler(
		taskProcessor,
		timeSource,
		logger,
		metricsScope,
	)
	var queueType task.QueueType
	if category == persistence.HistoryTaskCategoryTransfer {
		queueType = task.QueueTypeTransfer
	} else if category == persistence.HistoryTaskCategoryTimer {
		queueType = task.QueueTypeTimer
	} else if category == persistence.HistoryTaskCategoryVisibility {
		queueType = task.QueueTypeVisibility
	}
	taskInitializer := func(t persistence.Task) task.Task {
		return task.NewHistoryTaskV2(
			shard,
			t,
			queueType,
			task.InitializeLoggerForTask(shard.GetShardID(), t, logger),
			taskExecutor,
			taskProcessor,
			rescheduler,
			shard.GetConfig().TaskCriticalRetryCount,
		)
	}
	monitor := NewMonitor(
		category,
		&MonitorOptions{
			CriticalPendingTaskCount:    options.CriticalPendingTaskCount,
			EnablePendingTaskCountAlert: options.EnablePendingTaskCountAlert,
		},
	)
	virtualQueueManager := NewVirtualQueueManager(
		taskProcessor,
		rescheduler,
		taskInitializer,
		queueReader,
		logger,
		metricsScope,
		timeSource,
		quotas.NewDynamicRateLimiter(options.MaxPollRPS.AsFloat64()),
		monitor,
		&VirtualQueueManagerOptions{
			RootQueueOptions: &VirtualQueueOptions{
				PageSize:                             options.PageSize,
				MaxPendingTasksCount:                 options.MaxPendingTasksCount,
				PollBackoffInterval:                  options.PollBackoffInterval,
				PollBackoffIntervalJitterCoefficient: options.PollBackoffIntervalJitterCoefficient,
			},
			NonRootQueueOptions: &VirtualQueueOptions{
				PageSize: options.PageSize,
				// non-root queues should not trigger task unloading
				// otherwise those virtual queues will keep loading, hit pending task count limit, unload, throttle, load, etc...
				// use a limit lower than the critical pending task count instead
				MaxPendingTasksCount: func(opts ...dynamicproperties.FilterOption) int {
					return int(float64(options.CriticalPendingTaskCount(opts...)) * nonRootQueueMaxPendingTaskCoefficient)
				},
				PollBackoffInterval:                  options.PollBackoffInterval,
				PollBackoffIntervalJitterCoefficient: options.PollBackoffIntervalJitterCoefficient,
			},
			VirtualSliceForceAppendInterval: options.VirtualSliceForceAppendInterval,
		},
		queueState.VirtualQueueStates,
	)
	mitigator := NewMitigator(
		virtualQueueManager,
		monitor,
		logger,
		metricsScope,
		&MitigatorOptions{
			MaxVirtualQueueCount: options.MaxVirtualQueueCount,
		},
	)
	q := &queueBase{
		shard:               shard,
		taskProcessor:       taskProcessor,
		logger:              logger,
		metricsClient:       metricsClient,
		metricsScope:        metricsScope,
		category:            category,
		options:             options,
		timeSource:          timeSource,
		taskInitializer:     taskInitializer,
		rescheduler:         rescheduler,
		queueReader:         queueReader,
		monitor:             monitor,
		mitigator:           mitigator,
		exclusiveAckLevel:   exclusiveAckLevel,
		virtualQueueManager: virtualQueueManager,
		alertCh:             make(chan *Alert, alertChSize),
		newVirtualSliceState: VirtualSliceState{
			Range: Range{
				InclusiveMinTaskKey: queueState.ExclusiveMaxReadLevel,
				ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
			},
			Predicate: NewUniversalPredicate(),
		},
	}
	q.updateQueueStateFn = q.updateQueueState
	return q
}

func (q *queueBase) Start() {
	q.rescheduler.Start()
	q.virtualQueueManager.Start()

	q.updateQueueStateTimer = q.timeSource.NewTimer(backoff.JitDuration(
		q.options.UpdateAckInterval(),
		q.options.UpdateAckIntervalJitterCoefficient(),
	))

	q.monitor.Subscribe(q.alertCh)
}

func (q *queueBase) Stop() {
	q.monitor.Unsubscribe()
	q.updateQueueStateTimer.Stop()
	q.virtualQueueManager.Stop()
	q.rescheduler.Stop()
}

func (q *queueBase) Category() persistence.HistoryTaskCategory {
	return q.category
}

func (q *queueBase) FailoverDomain(domainIDs map[string]struct{}) {
	q.rescheduler.RescheduleDomains(domainIDs)
}

func (q *queueBase) HandleAction(ctx context.Context, clusterName string, action *queue.Action) (*queue.ActionResult, error) {
	return nil, nil
}

func (q *queueBase) LockTaskProcessing() {}

func (q *queueBase) UnlockTaskProcessing() {}

func (q *queueBase) processNewTasks() bool {
	newExclusiveMaxTaskKey := q.shard.UpdateIfNeededAndGetQueueMaxReadLevel(q.category, q.shard.GetClusterMetadata().GetCurrentClusterName())
	if q.category.Type() == persistence.HistoryTaskCategoryTypeImmediate {
		newExclusiveMaxTaskKey = persistence.NewImmediateTaskKey(newExclusiveMaxTaskKey.GetTaskID() + 1)
	}

	newVirtualSliceState, remainingVirtualSliceState, ok := q.newVirtualSliceState.TrySplitByTaskKey(newExclusiveMaxTaskKey)
	if !ok {
		return false
	}
	q.newVirtualSliceState = remainingVirtualSliceState

	newVirtualSlice := NewVirtualSlice(newVirtualSliceState, q.taskInitializer, q.queueReader, NewPendingTaskTracker(), q.logger)

	q.logger.Debug("processing new tasks", tag.Dynamic("inclusiveMinTaskKey", newVirtualSliceState.Range.InclusiveMinTaskKey), tag.Dynamic("exclusiveMaxTaskKey", newVirtualSliceState.Range.ExclusiveMaxTaskKey))
	q.virtualQueueManager.AddNewVirtualSliceToRootQueue(newVirtualSlice)
	return true
}

func (q *queueBase) updateQueueState(ctx context.Context) {
	q.metricsScope.IncCounter(metrics.AckLevelUpdateCounter)
	queueState := &QueueState{
		VirtualQueueStates:    q.virtualQueueManager.UpdateAndGetState(),
		ExclusiveMaxReadLevel: q.newVirtualSliceState.Range.InclusiveMinTaskKey,
	}
	newExclusiveAckLevel, maxQueueID := getExclusiveAckLevelAndMaxQueueIDFromQueueState(queueState)
	q.metricsScope.UpdateGauge(metrics.VirtualQueueCountGauge, float64(maxQueueID+1))

	// for backward compatibility, we record the timer metrics in shard info scope
	pendingTaskCount := q.monitor.GetTotalPendingTaskCount()
	if q.category == persistence.HistoryTaskCategoryTransfer {
		q.metricsClient.RecordTimer(metrics.ShardInfoScope, metrics.ShardInfoTransferActivePendingTasksTimer, time.Duration(pendingTaskCount))
		q.metricsClient.Scope(metrics.ShardInfoScope).IntExponentialHistogram(metrics.ShardInfoTransferActivePendingTasksHistogram, pendingTaskCount)
	} else if q.category == persistence.HistoryTaskCategoryTimer {
		q.metricsClient.RecordTimer(metrics.ShardInfoScope, metrics.ShardInfoTimerActivePendingTasksTimer, time.Duration(pendingTaskCount))
		q.metricsClient.Scope(metrics.ShardInfoScope).IntExponentialHistogram(metrics.ShardInfoTimerActivePendingTasksHistogram, pendingTaskCount)
	}

	// we emit the metrics in the queue scope and experiment with gauge metrics
	// TODO: review the metrics and remove this comment or change the metric from gauge to histogram
	q.metricsScope.UpdateGauge(metrics.PendingTaskGauge, float64(pendingTaskCount))

	q.logger.Debug("complete history tasks", tag.Dynamic("oldExclusiveAckLevel", q.exclusiveAckLevel), tag.Dynamic("newExclusiveAckLevel", newExclusiveAckLevel))
	defer q.updateQueueStateTimer.Reset(backoff.JitDuration(
		q.options.UpdateAckInterval(),
		q.options.UpdateAckIntervalJitterCoefficient(),
	))

	if q.category == persistence.HistoryTaskCategoryTimer {
		// Timer keys are fire times, so a new shard owner can write timers below this host's ack level (#8889).
		// A new owner starts from the persisted ack level, so timers are deleted only below the level this
		// host persisted. The queue state is saved first, so the delete can use the level from this save.
		// exclusiveAckLevel moves even when the delete fails, because the delete does not start from it.
		q.exclusiveAckLevel = newExclusiveAckLevel
		q.saveQueueState(queueState, pendingTaskCount)

		// The persisted level moves only when the shard info is written (at most every
		// history.shardUpdateMinInterval), so most updates skip the delete.
		persistedAckLevel := persistence.NewHistoryTaskKey(q.shard.GetPersistedTimerAckLevel(), 0)
		if persistedAckLevel.Compare(q.deletedTimerAckLevel) > 0 {
			q.metricsScope.IncCounter(metrics.TaskBatchCompleteCounter)
			// From the minimum key, so it also deletes timers that earlier owners of the shard left behind.
			hasMore, err := q.completeTaskBatches(ctx, persistence.MinimumHistoryTaskKey, persistedAckLevel, q.options.DeleteMaxBatchCount())
			// deletedTimerAckLevel moves only after a full delete, so a failed or partial delete
			// is retried at the next update.
			switch {
			case err != nil:
				q.logger.Error("Failed to range complete history tasks", tag.Error(err), tag.Dynamic("persistedAckLevel", persistedAckLevel))
			case hasMore:
				q.logger.Warn("Timer tasks are left after the max number of delete batches and will be deleted in the next update", tag.Dynamic("persistedAckLevel", persistedAckLevel))
			default:
				q.deletedTimerAckLevel = persistedAckLevel
			}
		}
	} else {
		// Other task IDs come from this host's range ID block, so a new owner's tasks are always
		// above this host's ack level.
		if newExclusiveAckLevel.Compare(q.exclusiveAckLevel) > 0 {
			q.metricsScope.IncCounter(metrics.TaskBatchCompleteCounter)
			if err := q.completeTasks(ctx, q.exclusiveAckLevel, newExclusiveAckLevel); err != nil {
				q.logger.Error("Failed to range complete history tasks", tag.Error(err), tag.Dynamic("oldExclusiveAckLevel", q.exclusiveAckLevel), tag.Dynamic("newExclusiveAckLevel", newExclusiveAckLevel))
				return
			}
			q.exclusiveAckLevel = newExclusiveAckLevel
		}

		// even though the ack level is not updated, we still need to update the queue state
		q.saveQueueState(queueState, pendingTaskCount)
	}
}

func (q *queueBase) saveQueueState(queueState *QueueState, pendingTaskCount int) {
	persistenceQueueState := ToPersistenceQueueState(queueState)
	q.logger.Debug("store queue state", tag.Dynamic("queue-state", persistenceQueueState), tag.PendingTaskCount(pendingTaskCount))
	if err := q.shard.UpdateQueueState(q.category, persistenceQueueState); err != nil {
		q.logger.Error("Failed to update queue state", tag.Error(err))
		q.metricsScope.IncCounter(metrics.AckLevelUpdateFailedCounter)
	}
}

// completeTasks deletes all tasks in the range, one batch at a time.
func (q *queueBase) completeTasks(ctx context.Context, inclusiveMinTaskKey, exclusiveMaxTaskKey persistence.HistoryTaskKey) error {
	for {
		hasMore, err := q.completeTaskBatch(ctx, inclusiveMinTaskKey, exclusiveMaxTaskKey)
		if err != nil || !hasMore {
			return err
		}
	}
}

// completeTaskBatches deletes tasks in the range with at most maxBatchCount batches.
// It makes at least one batch, so a max of 0 in dynamic config does not stop the deletes.
// It returns true if there may be more tasks to delete.
func (q *queueBase) completeTaskBatches(ctx context.Context, inclusiveMinTaskKey, exclusiveMaxTaskKey persistence.HistoryTaskKey, maxBatchCount int) (bool, error) {
	maxBatchCount = max(maxBatchCount, 1)
	for i := 0; i < maxBatchCount; i++ {
		hasMore, err := q.completeTaskBatch(ctx, inclusiveMinTaskKey, exclusiveMaxTaskKey)
		if err != nil || !hasMore {
			return hasMore, err
		}
	}
	return true, nil
}

// completeTaskBatch deletes one batch of tasks in the range. It returns true if there may be more tasks to delete.
func (q *queueBase) completeTaskBatch(ctx context.Context, inclusiveMinTaskKey, exclusiveMaxTaskKey persistence.HistoryTaskKey) (bool, error) {
	if q.category.Type() == persistence.HistoryTaskCategoryTypeScheduled {
		inclusiveMinTaskKey = persistence.NewHistoryTaskKey(inclusiveMinTaskKey.GetScheduledTime(), 0)
		exclusiveMaxTaskKey = persistence.NewHistoryTaskKey(exclusiveMaxTaskKey.GetScheduledTime(), 0)
	}
	pageSize := q.options.DeleteBatchSize()
	resp, err := q.shard.GetExecutionManager().RangeCompleteHistoryTask(ctx, &persistence.RangeCompleteHistoryTaskRequest{
		TaskCategory:        q.category,
		InclusiveMinTaskKey: inclusiveMinTaskKey,
		ExclusiveMaxTaskKey: exclusiveMaxTaskKey,
		PageSize:            pageSize,
		ShardID:             common.Ptr(q.shard.GetShardID()),
	})
	if err != nil {
		return false, err
	}
	return persistence.HasMoreRowsToDelete(resp.TasksCompleted, pageSize), nil
}

func (q *queueBase) handleAlert(ctx context.Context, alert *Alert) {
	if alert == nil {
		return
	}

	q.mitigator.Mitigate(*alert)
	q.updateQueueStateFn(ctx)
}

func getExclusiveAckLevelAndMaxQueueIDFromQueueState(state *QueueState) (persistence.HistoryTaskKey, int64) {
	maxQueueID := int64(0)
	newExclusiveAckLevel := state.ExclusiveMaxReadLevel
	for queueID, virtualQueueState := range state.VirtualQueueStates {
		if len(virtualQueueState) != 0 {
			newExclusiveAckLevel = persistence.MinHistoryTaskKey(newExclusiveAckLevel, virtualQueueState[0].Range.InclusiveMinTaskKey)
		}
		maxQueueID = max(maxQueueID, queueID)
	}
	return newExclusiveAckLevel, maxQueueID
}
