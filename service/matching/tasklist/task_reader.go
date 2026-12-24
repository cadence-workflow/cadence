// Copyright (c) 2017-2020 Uber Technologies Inc.

// Portions of the Software are attributed to Copyright (c) 2020 Temporal Technologies Inc.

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

package tasklist

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"

	"github.com/uber/cadence/common/backoff"
	"github.com/uber/cadence/common/cache"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/cluster"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/messaging"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/matching/config"
	"github.com/uber/cadence/service/matching/event"
)

var epochStartTime = time.Unix(0, 0)

const (
	// a task buffer which is not using an isolation group
	defaultTaskBufferIsolationGroup = ""

	// a buffer to add to the dispatch timeout to have some room even task waits for the whole rate-limit period
	taskDispatchTimeoutBuffer = 100 * time.Millisecond
)

type (
	taskReader struct {

		// taskBuffers: This is the in-memory queue of tasks for dispatch
		// that are enqueued for pollers to pickup. It's written to by
		// - getTasksPump - the primary means of loading async matching tasks
		// - task dispatch redirection - when a task is redirected from another isolation group
		taskBuffers     map[string]chan *persistence.TaskInfo
		notifyC         chan struct{} // Used as signal to notify pump of new tasks
		tlMgr           *taskListManagerImpl
		taskListID      *Identifier
		config          *config.TaskListConfig
		db              *taskListDB
		taskWriter      *taskWriter
		taskGC          *taskGC
		taskAckManager  messaging.AckManager
		domainCache     cache.DomainCache
		clusterMetadata cluster.Metadata
		timeSource      clock.TimeSource
		// The cancel objects are to cancel the ratelimiter Wait in dispatchBufferedTasks. The ideal
		// approach is to use request-scoped contexts and use a unique one for each call to Wait. However
		// in order to cancel it on shutdown, we need a new goroutine for each call that would wait on
		// the shutdown channel. To optimize on efficiency, we instead create one and tag it on the struct
		// so the cancel can be called directly on shutdown.
		cancelCtx                context.Context
		cancelFunc               context.CancelFunc
		stopped                  int64 // set to 1 if the reader is stopped or is shutting down
		logger                   log.Logger
		scope                    metrics.Scope
		throttleRetry            *backoff.ThrottleRetry
		dispatchTask             func(context.Context, *InternalTask) error
		getIsolationGroupForTask func(context.Context, *persistence.TaskInfo) (string, time.Duration)
		rateLimit                func() rate.Limit

		// stopWg is used to wait for all dispatchers to stop.
		stopWg sync.WaitGroup

		// fatalCh is closed when the reader hits an error that makes the whole task list
		// unusable. The reader only reports it, the manager owns the teardown.
		fatalCh   chan struct{}
		fatalOnce sync.Once
	}
)

func newTaskReader(tlMgr *taskListManagerImpl, isolationGroups []string) *taskReader {
	ctx, cancel := context.WithCancel(context.Background())
	taskBuffers := make(map[string]chan *persistence.TaskInfo)

	// Validate batch size to prevent system failures
	batchSize := tlMgr.config.GetTasksBatchSize()
	if batchSize <= 0 {
		fallback := dynamicproperties.IntKeys[dynamicproperties.MatchingGetTasksBatchSize].DefaultValue
		tlMgr.logger.Warn("matching.getTasksBatchSize is set to invalid value, using default value",
			tag.Dynamic("invalidBatchSize", batchSize),
			tag.Dynamic("correctedBatchSize", fallback))
		batchSize = fallback
	}

	taskBuffers[defaultTaskBufferIsolationGroup] = make(chan *persistence.TaskInfo, batchSize-1)
	for _, g := range isolationGroups {
		taskBuffers[g] = make(chan *persistence.TaskInfo, batchSize-1)
	}
	return &taskReader{
		tlMgr:          tlMgr,
		taskListID:     tlMgr.taskListID,
		config:         tlMgr.config,
		db:             tlMgr.db,
		taskWriter:     tlMgr.taskWriter,
		taskGC:         tlMgr.taskGC,
		taskAckManager: tlMgr.taskAckManager,
		cancelCtx:      ctx,
		cancelFunc:     cancel,
		notifyC:        make(chan struct{}, 1),
		fatalCh:        make(chan struct{}),
		// we always dequeue the head of the buffer and try to dispatch it to a poller
		// so allocate one less than desired target buffer size
		taskBuffers:              taskBuffers,
		domainCache:              tlMgr.domainCache,
		clusterMetadata:          tlMgr.clusterMetadata,
		timeSource:               tlMgr.timeSource,
		logger:                   tlMgr.logger,
		scope:                    tlMgr.scope,
		dispatchTask:             tlMgr.DispatchTask,
		getIsolationGroupForTask: tlMgr.getIsolationGroupForTask,
		rateLimit:                tlMgr.limiter.Limit,
		throttleRetry: backoff.NewThrottleRetry(
			backoff.WithRetryPolicy(persistenceOperationRetryPolicy),
			backoff.WithRetryableError(persistence.IsTransientError),
		),
	}
}

func (tr *taskReader) Start() {
	tr.Signal()
	for g := range tr.taskBuffers {
		g := g
		tr.stopWg.Add(1)
		go func() {
			defer tr.stopWg.Done()
			tr.dispatchBufferedTasks(g)
		}()
	}
	tr.stopWg.Add(1)
	go func() {
		defer tr.stopWg.Done()
		tr.getTasksPump()
	}()
}

func (tr *taskReader) Stop() {
	if atomic.CompareAndSwapInt64(&tr.stopped, 0, 1) {
		tr.cancelFunc()
		if err := tr.persistAckLevel(); err != nil {
			// The write only succeeds while the stored range ID matches ours, and another owner taking the lease increments it.
			var condErr *persistence.ConditionFailedError
			if errors.As(err, &condErr) {
				tr.logger.Info("Final ack level write failed because another owner holds the task list lease.", tag.Error(err))
			} else {
				tr.logger.Error("Persistent store operation failure",
					tag.StoreOperationUpdateTaskList,
					tag.Error(err))
			}
		}
		tr.taskGC.RunNow(tr.taskAckManager.GetAckLevel())
		tr.stopWg.Wait()
	}
}

// Fatal returns a channel that is closed when the reader hits an error that makes the whole
// task list unusable, and it must be unloaded.
func (tr *taskReader) Fatal() <-chan struct{} {
	return tr.fatalCh
}

func (tr *taskReader) signalFatal() {
	tr.fatalOnce.Do(func() { close(tr.fatalCh) })
}

func (tr *taskReader) Signal() {
	var event struct{}
	select {
	case tr.notifyC <- event:
	default: // channel already has an event, don't block
	}
}

func (tr *taskReader) dispatchBufferedTasks(isolationGroup string) {
dispatchLoop:
	for {
		select {
		case taskInfo, ok := <-tr.taskBuffers[isolationGroup]:
			if !ok { // Task list getTasks pump is shutdown
				break dispatchLoop
			}
			event.Log(event.E{
				TaskListName: tr.taskListID.GetName(),
				TaskListType: tr.taskListID.GetType(),
				TaskListKind: &tr.tlMgr.taskListKind,
				TaskInfo:     *taskInfo,
				EventName:    "Attempting to Dispatch Buffered Task",
			})
			breakDispatchLoop := tr.dispatchSingleTaskFromBufferWithRetries(taskInfo)
			if breakDispatchLoop {
				// shutting down
				break dispatchLoop
			}
		case <-tr.cancelCtx.Done():
			break dispatchLoop
		}
	}
}

func (tr *taskReader) getTasksPump() {
	updateAckTimer := tr.timeSource.NewTimer(tr.config.UpdateAckInterval())
	defer updateAckTimer.Stop()
getTasksPumpLoop:
	for {
		tr.scope.UpdateGauge(metrics.TaskBacklogPerTaskListGauge, float64(tr.taskAckManager.GetBacklogCount()))
		select {
		case <-tr.cancelCtx.Done():
			break getTasksPumpLoop
		case <-tr.notifyC:
			{
				initialReadLevel := tr.taskAckManager.GetReadLevel()
				maxReadLevel := tr.taskWriter.GetMaxReadLevel()

				tasks, readLevel, isReadBatchDone, err := tr.getTaskBatch(initialReadLevel, maxReadLevel)
				if err != nil {
					tr.Signal() // re-enqueue the event
					// TODO: Should we ever stop retrying on db errors?
					continue getTasksPumpLoop
				}

				if len(tasks) == 0 {
					tr.taskAckManager.SetReadLevel(readLevel)

					if tr.taskAckManager.GetAckLevel() == initialReadLevel {
						// Even though we didn't handle any tasks, we want to advance the ack-level
						// in order to avoid needless querying database the next time.
						// This is safe since we started reading exactly from the current AckLevel and read no tasks
						tr.taskAckManager.SetAckLevel(readLevel)
					}

					if !isReadBatchDone {
						tr.Signal()
					}
					continue getTasksPumpLoop
				}

				if !tr.addTasksToBuffer(tasks) {
					break getTasksPumpLoop
				}
				// There maybe more tasks. We yield now, but signal pump to check again later.
				tr.Signal()
			}
		case <-updateAckTimer.Chan():
			{
				ackLevel := tr.taskAckManager.GetAckLevel()
				if size, err := tr.db.GetTaskListSize(ackLevel); err == nil {
					tr.scope.UpdateGauge(metrics.TaskCountPerTaskListGauge, float64(size))
				}
				if err := tr.persistAckLevel(); err != nil {
					var condErr *persistence.ConditionFailedError
					if errors.As(err, &condErr) {
						// The task list has been taken over by another host, so it has to be
						// unloaded. Report it and stop reading, the manager does the teardown.
						reportConditionFailed(tr.scope, tr.logger, err)
						tr.signalFatal()
						break getTasksPumpLoop
					}
					tr.logger.Error("Persistent store operation failure",
						tag.StoreOperationUpdateTaskList,
						tag.Error(err))
					// keep going as saving ack is not critical
				}
				tr.Signal() // periodically signal pump to check persistence for tasks
				updateAckTimer.Reset(tr.config.UpdateAckInterval())
			}
		}
	}
}

func (tr *taskReader) getTaskBatchWithRange(readLevel int64, maxReadLevel int64) ([]*persistence.TaskInfo, error) {
	var response *persistence.GetTasksResponse

	// Validate batch size to prevent requesting 0 tasks
	batchSize := tr.config.GetTasksBatchSize()
	if batchSize <= 0 {
		fallback := dynamicproperties.IntKeys[dynamicproperties.MatchingGetTasksBatchSize].DefaultValue
		tr.logger.Warn("matching.getTasksBatchSize is set to invalid value, using default value",
			tag.Dynamic("invalidBatchSize", batchSize),
			tag.Dynamic("correctedBatchSize", fallback))
		batchSize = fallback
	}

	op := func(ctx context.Context) (err error) {
		response, err = tr.db.GetTasks(readLevel, maxReadLevel, batchSize)
		return
	}
	err := tr.throttleRetry.Do(context.Background(), op)
	if err != nil {
		tr.logger.Error("Persistent store operation failure",
			tag.StoreOperationGetTasks,
			tag.Error(err),
			tag.WorkflowTaskListName(tr.taskListID.GetName()),
			tag.WorkflowTaskListType(tr.taskListID.GetType()))
		return nil, err
	}
	return response.Tasks, nil
}

// Returns a batch of tasks from persistence starting form current read level.
// Also return a number that can be used to update readLevel
// Also return a bool to indicate whether read is finished
func (tr *taskReader) getTaskBatch(readLevel, maxReadLevel int64) ([]*persistence.TaskInfo, int64, bool, error) {
	var tasks []*persistence.TaskInfo

	// counter i is used to break and let caller check whether tasklist is still alive and need resume read.
	for i := 0; i < 10 && readLevel < maxReadLevel; i++ {
		upper := readLevel + int64(tr.config.ReadRangeSize())
		if upper > maxReadLevel {
			upper = maxReadLevel
		}
		tasks, err := tr.getTaskBatchWithRange(readLevel, upper)
		if err != nil {
			return nil, readLevel, true, err
		}
		// return as long as it grabs any tasks
		if len(tasks) > 0 {
			return tasks, upper, true, nil
		}
		readLevel = upper
	}
	return tasks, readLevel, readLevel == maxReadLevel, nil // caller will update readLevel when no task grabbed
}

func (tr *taskReader) isTaskExpired(t *persistence.TaskInfo) bool {
	return !t.Expiry.IsZero() && t.Expiry.After(epochStartTime) && tr.timeSource.Now().After(t.Expiry)
}

func (tr *taskReader) addTasksToBuffer(tasks []*persistence.TaskInfo) bool {
	for _, t := range tasks {
		if !tr.addSingleTaskToBuffer(t) {
			return false // we are shutting down the task list
		}
	}
	return true
}

func (tr *taskReader) addSingleTaskToBuffer(task *persistence.TaskInfo) bool {
	if tr.isTaskExpired(task) {
		tr.scope.IncCounter(metrics.ExpiredTasksPerTaskListCounter)
		// Also increment readLevel for expired tasks otherwise it could result in
		// looping over the same tasks if all tasks read in the batch are expired
		tr.taskAckManager.SetReadLevel(task.TaskID)
		return true
	}
	err := tr.taskAckManager.ReadItem(task.TaskID)
	if err != nil {
		tr.logger.Fatal("critical bug when adding item to ackManager", tag.Error(err))
	}
	// Ignore the isolation duration as we're just putting it into a buffer to be dispatched later.
	isolationGroup, _ := tr.getIsolationGroupForTask(tr.cancelCtx, task)
	buffer, ok := tr.taskBuffers[isolationGroup]
	if !ok {
		buffer = tr.taskBuffers[defaultTaskBufferIsolationGroup]
	}
	select {
	case buffer <- task:
		return true
	case <-tr.cancelCtx.Done():
		return false
	}
}

func (tr *taskReader) persistAckLevel() error {
	ackLevel := tr.taskAckManager.GetAckLevel()
	if ackLevel >= 0 {
		maxReadLevel := tr.taskWriter.GetMaxReadLevel()
		// note: this metrics is only an estimation for the lag. taskID in DB may not be continuous,
		// especially when task list ownership changes.
		tr.scope.UpdateGauge(metrics.TaskLagPerTaskListGauge, float64(maxReadLevel-ackLevel))

		return tr.db.UpdateState(ackLevel)
	}
	return nil
}

// completeTask marks a task as processed. Only tasks created by taskReader (i.e. backlog from db) reach
// here. As part of completion:
//   - task is deleted from the database when err is nil
//   - new task is created and current task is deleted when err is not nil
func (tr *taskReader) completeTask(task *persistence.TaskInfo, err error) {
	if err != nil {
		// failed to start the task.
		// We cannot just remove it from persistence because then it will be lost.
		// We handle this by writing the task back to persistence with a higher taskID.
		// This will allow subsequent tasks to make progress, and hopefully by the time this task is picked-up
		// again the underlying reason for failing to start will be resolved.
		// Note that RecordTaskStarted only fails after retrying for a long time, so a single task will not be
		// re-written to persistence frequently.
		op := func(ctx context.Context) error {
			_, err := tr.taskWriter.appendTask(ctx, task)
			return err
		}
		err = tr.throttleRetry.Do(context.Background(), op)
		if err != nil {
			// OK, we also failed to write to persistence.
			// This should only happen in very extreme cases where persistence is completely down.
			// We still can't lose the old task so we just unload the entire task list
			tr.logger.Error("Failed to complete task", tag.Error(err))
			tr.signalFatal()
			return
		}
		tr.Signal()
	}
	ackLevel := tr.taskAckManager.AckItem(task.TaskID)
	tr.taskGC.Run(ackLevel)
}

func (tr *taskReader) newDispatchContext(task *InternalTask, isolationDuration time.Duration) (context.Context, context.CancelFunc) {
	// Isolated tasks keep the original path untouched: one deadline covers both
	// waiting for a token and matching.
	if task.isolationGroup != defaultTaskBufferIsolationGroup {
		return tr.newIsolatedDispatchContext(isolationDuration)
	}
	domainEntry, err := tr.domainCache.GetDomainByID(tr.taskListID.GetDomainID())
	if err == nil && !domainEntry.IsActiveIn(tr.clusterMetadata.GetCurrentClusterName()) {
		return tr.cancelCtx, func() {}
	}
	// MustOffer starts the default buffer's timeout after the limiter grants a token.
	task.dispatchTimeout = tr.config.AsyncTaskDispatchTimeout()
	if task.dispatchTimeout <= 0 {
		task.dispatchTimeout = dynamicproperties.DurationKeys[dynamicproperties.AsyncTaskDispatchTimeout].DefaultValue
	}
	return tr.cancelCtx, func() {}
}

func (tr *taskReader) newIsolatedDispatchContext(isolationDuration time.Duration) (context.Context, context.CancelFunc) {
	rps := float64(tr.rateLimit())
	timeout := tr.getDispatchTimeout(rps, isolationDuration)
	domainEntry, err := tr.domainCache.GetDomainByID(tr.taskListID.GetDomainID())
	if err != nil {
		// we don't know if the domain is active in the current cluster, assume it is active and set the timeout
		return context.WithTimeout(tr.cancelCtx, timeout)
	}
	if domainEntry.IsActiveIn(tr.clusterMetadata.GetCurrentClusterName()) {
		tr.logger.Debug("domain is active in the current cluster, setting timeout",
			tag.WorkflowDomainName(domainEntry.GetInfo().Name),
		)
		return context.WithTimeout(tr.cancelCtx, timeout)
	}
	return tr.cancelCtx, func() {}
}

func (tr *taskReader) getDispatchTimeout(rps float64, isolationDuration time.Duration) time.Duration {
	// this is the minimum timeout required to dispatch a task, if the timeout value is smaller than this
	// async task dispatch can be completely throttled, which could happen when ratePerSecond is pretty low
	minTimeout := time.Duration((float64)(time.Second*time.Duration(len(tr.taskBuffers)))/rps) + taskDispatchTimeoutBuffer

	// timeout = max (min(asyncDispatchTimeout, isolationDuration), minTimeout)
	timeout := tr.config.AsyncTaskDispatchTimeout()
	if timeout > isolationDuration && isolationDuration != noIsolationTimeout {
		timeout = isolationDuration
	}
	if timeout < minTimeout {
		timeout = minTimeout
	}
	return timeout
}

func (tr *taskReader) dispatchSingleTaskFromBufferWithRetries(taskInfo *persistence.TaskInfo) (breakDispatchLoop bool) {
	// retry loop for dispatching a single task
	for {
		breakDispatchLoop, breakRetryLoop := tr.dispatchSingleTaskFromBuffer(taskInfo)
		if breakRetryLoop {
			return breakDispatchLoop
		}
	}
}

func (tr *taskReader) dispatchSingleTaskFromBuffer(taskInfo *persistence.TaskInfo) (breakDispatchLoop bool, breakRetries bool) {
	e := event.E{
		TaskListName: tr.taskListID.GetName(),
		TaskListType: tr.taskListID.GetType(),
		TaskListKind: &tr.tlMgr.taskListKind,
		TaskInfo:     *taskInfo,
	}
	if tr.isTaskExpired(taskInfo) {
		e.EventName = "Task Expired"
		event.Log(e)
		tr.scope.IncCounter(metrics.ExpiredTasksPerTaskListCounter)
		tr.taskAckManager.AckItem(taskInfo.TaskID)
		return false, true
	}
	isolationGroup, isolationDuration := tr.getIsolationGroupForTask(tr.cancelCtx, taskInfo)
	_, isolationGroupIsKnown := tr.taskBuffers[isolationGroup]
	if !isolationGroupIsKnown {
		isolationGroup = defaultTaskBufferIsolationGroup
		isolationDuration = noIsolationTimeout
	}
	task := newInternalTask(taskInfo, tr.completeTask, types.TaskSourceDbBacklog, "", false, isolationGroup)
	dispatchCtx, cancel := tr.newDispatchContext(task, isolationDuration)
	asyncMatchStart := time.Now()
	timerScope := tr.scope.StartTimer(metrics.AsyncMatchLatencyPerTaskList)
	err := tr.dispatchTask(dispatchCtx, task)
	timerScope.Stop()
	tr.scope.ExponentialHistogram(metrics.AsyncMatchLatencyPerTaskListHistogram, time.Since(asyncMatchStart))
	cancel()

	if err == nil {
		e.EventName = "Dispatched Buffered Task"
		event.Log(e)
		return false, true
	}

	if errors.Is(err, context.Canceled) {
		e.EventName = "Dispatch Failed because Context Cancelled"
		event.Log(e)
		tr.logger.Debug("Tasklist manager context is cancelled, shutting down")
		return true, true
	}

	if errors.Is(err, context.DeadlineExceeded) {
		// it only happens when isolation is enabled and there is no pollers from the given isolation group
		// if this happens, we don't want to block the task dispatching, because there might be pollers from
		// other isolation groups, we just simply continue and dispatch the task to a new isolation group which
		// has pollers
		tr.logger.Debug("Async task dispatch timed out",
			tag.IsolationGroup(isolationGroup),
			tag.WorkflowRunID(taskInfo.RunID),
			tag.WorkflowID(taskInfo.WorkflowID),
			tag.TaskID(taskInfo.TaskID),
			tag.Error(err),
			tag.WorkflowDomainID(taskInfo.DomainID),
		)
		e.EventName = "Dispatch Timed Out"
		event.Log(e)
		tr.scope.IncCounter(metrics.AsyncMatchDispatchTimeoutCounterPerTaskList)
		return false, false
	}

	if errors.Is(err, ErrTasklistThrottled) {
		e.EventName = "Dispatch failed because throttled. Will retry dispatch"
		event.Log(e)
		tr.scope.IncCounter(metrics.BufferThrottlePerTaskListCounter)
		runtime.Gosched()
		return false, false
	}

	if errors.Is(err, errTaskNotStarted) {
		e.EventName = "Dispatch failed on completing task on the passive side because task not started."
		event.Log(e)
		return false, false
	}

	if errors.Is(err, errWaitTimeNotReachedForEntityNotExists) {
		e.EventName = "Dispatch failed on completing task on the passive side because workflow could not be found and not enough time has passed to complete the task. Will retry dispatch"
		event.Log(e)
		return false, false
	}

	e.EventName = "Dispatch failed because of unknown error. Will retry dispatch"
	e.Payload = map[string]any{
		"error": err,
	}
	event.Log(e)
	e.Payload = nil

	tr.scope.IncCounter(metrics.BufferUnknownTaskDispatchError)
	tr.logger.Error("unknown error while dispatching task",
		tag.Error(err),
		tag.IsolationGroup(isolationGroup),
		tag.WorkflowRunID(taskInfo.RunID),
		tag.WorkflowID(taskInfo.WorkflowID),
		tag.TaskID(taskInfo.TaskID),
		tag.WorkflowDomainID(taskInfo.DomainID),
	)
	return false, false
}
