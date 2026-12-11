package asyncworkflowqueue

import (
	"context"
	"sync"
	"time"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/backoff"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/task"
)

// Scheduler is the host-level FIFO executor of async workflow queue tasks.
type Scheduler interface {
	common.DaemonV2
	Submit(t task.Task) error // blocks until accepted or stopped
}

// scheduler adapts a task.Processor worker pool, whose Start and Stop take no context, to Scheduler.
type scheduler struct {
	processor task.Processor

	mu      sync.Mutex // guards status
	status  int32
	stopped chan struct{} // closed once the pool has shut down
}

// NewScheduler creates a Scheduler backed by a parallel task processor. Tasks never ask the
// processor to retry (see Task.RetryErr), so the retry policy only needs to be non-nil;
// all retrying of transient errors happens inside Task.Execute.
func NewScheduler(
	logger log.Logger,
	metricsClient metrics.Client,
	workerCount dynamicproperties.IntPropertyFn,
	queueSize dynamicproperties.IntPropertyFn,
) Scheduler {
	policy := backoff.NewExponentialRetryPolicy(time.Millisecond)
	policy.SetMaximumAttempts(1)

	return &scheduler{
		processor: task.NewParallelTaskProcessor(logger, metricsClient, &task.ParallelTaskProcessorOptions{
			QueueSize:   queueSize(),
			WorkerCount: workerCount,
			RetryPolicy: policy,
		}),
		status:  common.DaemonStatusInitialized,
		stopped: make(chan struct{}),
	}
}

// Start launches the workers. A second call is a no-op.
func (s *scheduler) Start(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status != common.DaemonStatusInitialized {
		return nil
	}
	s.status = common.DaemonStatusStarted
	s.processor.Start()
	return nil
}

// Stop drains the queue and waits for the workers to exit, or for ctx to end. The pool keeps shutting
// down in the background when ctx ends first, and a later call waits for it again. A no-op before Start.
func (s *scheduler) Stop(ctx context.Context) error {
	s.mu.Lock()
	switch s.status {
	case common.DaemonStatusInitialized:
		s.mu.Unlock()
		return nil
	case common.DaemonStatusStarted:
		s.status = common.DaemonStatusStopped
		go func() {
			defer close(s.stopped)
			s.processor.Stop()
		}()
	}
	s.mu.Unlock()

	select {
	case <-s.stopped:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *scheduler) Submit(t task.Task) error {
	return s.processor.Submit(t)
}
