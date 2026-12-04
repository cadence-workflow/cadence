package asyncworkflowqueue

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/messaging"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
)

const (
	commitTimeout = 5 * time.Second
	claimTimeout  = 5 * time.Second
)

// Consumer is the per-history-shard daemon that reads async workflow queue rows and hands
// them to the host-level Scheduler.
type Consumer interface{ common.DaemonV2 }

// ConsumerParams holds the dependencies of a Consumer.
type ConsumerParams struct {
	ShardID        int
	CurrentCluster string
	// RangeID returns the shard's current range id. Each source's queue is claimed with it before the first read.
	RangeID        func() int64
	Manager        persistence.AsyncWorkflowQueueManager
	Scheduler      Scheduler
	Decoder        Decoder
	Processor      Processor
	Enabled        dynamicproperties.BoolPropertyFnWithShardIDFilter
	PollInterval   dynamicproperties.DurationPropertyFnWithShardIDFilter
	CommitInterval dynamicproperties.DurationPropertyFnWithShardIDFilter
	PageSize       dynamicproperties.IntPropertyFnWithShardIDFilter
	TimeSource     clock.TimeSource
	MetricsClient  metrics.Client
	Logger         log.Logger
}

// sourceState is the per-source-cluster progress. It is touched only by the loop goroutine
// and, after the loop exits, by Stop. Only ackMgr is shared with scheduler workers.
type sourceState struct {
	cursor        int64
	ackMgr        messaging.AckManager
	lastCommitted int64
}

type consumer struct {
	shardID        int
	currentCluster string
	rangeID        func() int64
	manager        persistence.AsyncWorkflowQueueManager
	scheduler      Scheduler
	decoder        Decoder
	processor      Processor
	enabled        dynamicproperties.BoolPropertyFnWithShardIDFilter
	pollInterval   dynamicproperties.DurationPropertyFnWithShardIDFilter
	commitInterval dynamicproperties.DurationPropertyFnWithShardIDFilter
	pageSize       dynamicproperties.IntPropertyFnWithShardIDFilter
	timeSource     clock.TimeSource
	scope          metrics.Scope
	logger         log.Logger

	mu     sync.Mutex // guards status, ctx and cancel
	status int32
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	// Touched only by the loop goroutine (and by Stop after the loop exits).
	states map[string]*sourceState
	// claimed holds the sources whose queue this consumer has claimed. A source gets no state, and so is
	// never read or committed, until it is in here.
	claimed map[string]struct{}
	tick    int
}

var _ Consumer = (*consumer)(nil)

// NewConsumer creates a Consumer. It does nothing until Start is called.
func NewConsumer(p ConsumerParams) Consumer {
	return &consumer{
		shardID:        p.ShardID,
		currentCluster: p.CurrentCluster,
		rangeID:        p.RangeID,
		manager:        p.Manager,
		scheduler:      p.Scheduler,
		decoder:        p.Decoder,
		processor:      p.Processor,
		enabled:        p.Enabled,
		pollInterval:   p.PollInterval,
		commitInterval: p.CommitInterval,
		pageSize:       p.PageSize,
		timeSource:     p.TimeSource,
		scope:          p.MetricsClient.Scope(metrics.AsyncWorkflowQueueConsumerScope, metrics.ShardIDTag(p.ShardID)),
		logger:         p.Logger.WithTags(tag.ShardID(p.ShardID)),
		states:         make(map[string]*sourceState),
		claimed:        make(map[string]struct{}),
		done:           make(chan struct{}),
	}
}

// Start launches the background loop. Idempotent.
func (c *consumer) Start(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status != common.DaemonStatusInitialized {
		return nil
	}
	c.status = common.DaemonStatusStarted
	c.ctx, c.cancel = context.WithCancel(ctx)
	go c.loop() // c.ctx is written before the goroutine starts
	return nil
}

// Stop cancels the loop, waits for it to exit and then performs a final ack-level commit.
// Idempotent, and a no-op before Start.
func (c *consumer) Stop(ctx context.Context) error {
	c.mu.Lock()
	if c.status != common.DaemonStatusStarted {
		c.mu.Unlock()
		return nil
	}
	c.status = common.DaemonStatusStopped
	cancel := c.cancel
	c.mu.Unlock()
	cancel()
	select {
	case <-c.done:
	case <-ctx.Done():
		// The loop may still own the per-source state, so skip the final commit. The cost is
		// redelivery of at most one commit interval of rows, which is idempotent.
		return ctx.Err()
	}
	commitCtx, commitCancel := context.WithTimeout(context.Background(), commitTimeout)
	defer commitCancel()
	c.commitAll(commitCtx)
	return nil
}

func (c *consumer) loop() {
	defer close(c.done)
	defer func() { log.CapturePanic(recover(), c.logger, nil) }()

	pollTimer := c.timeSource.NewTimer(c.pollInterval(c.shardID))
	defer pollTimer.Stop()
	commitTimer := c.timeSource.NewTimer(c.commitInterval(c.shardID))
	defer commitTimer.Stop()

	commitIfDue := func() {
		select {
		case <-commitTimer.Chan():
			c.commitAll(c.ctx)
			commitTimer.Reset(c.commitInterval(c.shardID))
		default:
		}
	}

	for {
		select {
		case <-c.ctx.Done():
			return
		case <-pollTimer.Chan():
			if c.enabled(c.shardID) && !c.pollAll(commitIfDue) {
				return
			}
			pollTimer.Reset(c.pollInterval(c.shardID))
		case <-commitTimer.Chan():
			c.commitAll(c.ctx)
			commitTimer.Reset(c.commitInterval(c.shardID))
		}
	}
}

// pollAll returns false when a newer owner holds the shard and the loop must exit.
func (c *consumer) pollAll(commitIfDue func()) bool {
	resp, err := c.manager.GetAsyncWorkflowAckLevels(c.ctx, &persistence.GetAsyncWorkflowAckLevelsRequest{ShardID: c.shardID})
	if err != nil {
		if c.ctx.Err() == nil {
			c.logger.Error("failed to get async workflow queue ack levels", tag.Error(err))
			c.scope.IncCounter(metrics.AsyncWorkflowQueuePollFailuresCounter)
		}
	} else if !c.seed(resp.AckLevels) {
		return false
	}

	sources := make([]string, 0, len(c.states))
	for source := range c.states {
		sources = append(sources, source)
	}
	sort.Strings(sources)

	// Rotate the starting source so a hot source cannot starve the others when a drain
	// is cut short.
	start := 0
	if len(sources) > 0 {
		start = c.tick % len(sources)
	}
	c.tick++
	for i := range sources {
		if c.ctx.Err() != nil {
			return true
		}
		source := sources[(start+i)%len(sources)]
		state, ok := c.states[source]
		if !ok {
			continue
		}
		c.pollSource(source, state, commitIfDue)
	}
	return true
}

// seed creates state for every source (ack-level keys plus the current cluster) lacking one, claiming
// the source's queue first. It returns false when a claim finds a newer owner of the shard.
func (c *consumer) seed(ackLevels map[string]int64) bool {
	sources := []string{c.currentCluster}
	for source := range ackLevels {
		if source != c.currentCluster {
			sources = append(sources, source)
		}
	}
	sort.Strings(sources)
	for _, source := range sources {
		if _, ok := c.states[source]; ok {
			continue
		}
		claimed, lost := c.claim(source)
		if lost {
			return false
		}
		if !claimed {
			continue // retried on the next poll
		}
		// Message ids are validated positive, so 0 means nothing acked.
		level := ackLevels[source]
		// Ids are sparse (shard task id counter), so the contiguous ack manager is unusable.
		ackMgr := newAckTracker(c.logger)
		// Both setters: ReadItem rejects ids <= readLevel, and a fresh tracker starts at -1.
		// SetAckLevel currently raises readLevel too, but do not depend on that side effect.
		ackMgr.SetAckLevel(level)
		ackMgr.SetReadLevel(level)
		c.states[source] = &sourceState{cursor: level, ackMgr: ackMgr, lastCommitted: level}
	}
	return true
}

// claim raises the source queue's range id to this shard's, once per consumer. A write to the queue under
// a lower range id is rejected from then on, including one in flight during the claim, so every row that
// shows up later was written by this owner or a newer one, and a previous owner's ids can no longer land
// below the cursor. lost is true when the queue is already claimed at a higher range id.
func (c *consumer) claim(source string) (claimed, lost bool) {
	if _, ok := c.claimed[source]; ok {
		return true, false
	}
	ctx, cancel := context.WithTimeout(c.ctx, claimTimeout)
	defer cancel()
	err := c.manager.ClaimAsyncWorkflowQueue(ctx, &persistence.ClaimAsyncWorkflowQueueRequest{
		ShardID:       c.shardID,
		SourceCluster: source,
		RangeID:       c.rangeID(),
	})
	var ownershipLost *persistence.ShardOwnershipLostError
	switch {
	case err == nil:
		c.claimed[source] = struct{}{}
		return true, false
	case errors.As(err, &ownershipLost):
		c.logger.Warn("async workflow queue is claimed by a newer shard owner, stopping consumer", tag.SourceCluster(source), tag.Error(err))
		return false, true
	default:
		if c.ctx.Err() == nil {
			c.logger.Error("failed to claim async workflow queue", tag.SourceCluster(source), tag.Error(err))
			c.scope.Tagged(metrics.SourceClusterTag(source)).IncCounter(metrics.AsyncWorkflowQueuePollFailuresCounter)
		}
		return false, false
	}
}

func (c *consumer) pollSource(source string, state *sourceState, commitIfDue func()) {
	sourceScope := c.scope.Tagged(metrics.SourceClusterTag(source))
	srcLogger := c.logger.WithTags(tag.SourceCluster(source))
	defer func() {
		if c.states[source] != state {
			return // state was dropped
		}
		sourceScope.UpdateGauge(metrics.AsyncWorkflowQueueBacklogGauge, float64(state.ackMgr.GetBacklogCount()))
		sourceScope.UpdateGauge(metrics.AsyncWorkflowQueueAckLevelGauge, float64(state.ackMgr.GetAckLevel()))
	}()

	for {
		pageSize := c.pageSize(c.shardID)
		resp, err := c.manager.ReadAsyncWorkflowMessages(c.ctx, &persistence.ReadAsyncWorkflowMessagesRequest{
			ShardID:               c.shardID,
			SourceCluster:         source,
			ExclusiveMinMessageID: state.cursor,
			PageSize:              pageSize,
		})
		if err != nil {
			if c.ctx.Err() != nil {
				return
			}
			srcLogger.Error("failed to read async workflow queue messages", tag.Error(err))
			sourceScope.IncCounter(metrics.AsyncWorkflowQueuePollFailuresCounter)
			return
		}

		for _, msg := range resp.Messages {
			sourceScope.IncCounter(metrics.AsyncWorkflowQueueFetchedCounter)
			if err := state.ackMgr.ReadItem(msg.MessageID); err != nil {
				srcLogger.Error("failed to register async workflow queue message with ack manager", tag.Error(err))
				sourceScope.IncCounter(metrics.AsyncWorkflowQueuePollFailuresCounter)
				delete(c.states, source)
				return
			}
			t := NewTask(c.ctx, TaskParams{
				Message:     msg,
				Decoder:     c.decoder,
				Processor:   c.processor,
				Manager:     c.manager,
				AckMgr:      state.ackMgr,
				RetryPolicy: common.CreateFrontendServiceRetryPolicy(),
				TimeSource:  c.timeSource,
				Scope:       sourceScope,
				Logger:      srcLogger,
			})
			if err := c.scheduler.Submit(t); err != nil {
				// Drop the state: the next tick re-seeds from the committed level and re-reads the row.
				srcLogger.Error("failed to submit async workflow queue task", tag.Error(err))
				delete(c.states, source)
				return
			}
			state.cursor = msg.MessageID
			sourceScope.IncCounter(metrics.AsyncWorkflowQueueSubmittedCounter)
			// Submit blocks under back-pressure; keep the commit timer from starving.
			commitIfDue()
		}

		if len(resp.Messages) == 0 || len(resp.Messages) < pageSize || c.ctx.Err() != nil || !c.enabled(c.shardID) {
			return
		}
	}
}

func (c *consumer) commitAll(ctx context.Context) {
	sources := make([]string, 0, len(c.states))
	for source := range c.states {
		sources = append(sources, source)
	}
	sort.Strings(sources)

	for _, source := range sources {
		state := c.states[source]
		level := state.ackMgr.GetAckLevel()
		if level <= state.lastCommitted {
			continue
		}
		updateCtx, cancel := context.WithTimeout(ctx, commitTimeout)
		err := c.manager.UpdateAsyncWorkflowAckLevel(updateCtx, &persistence.UpdateAsyncWorkflowAckLevelRequest{
			ShardID:       c.shardID,
			SourceCluster: source,
			AckLevel:      level,
		})
		cancel()
		if err != nil {
			if ctx.Err() == nil {
				c.logger.Error("failed to commit async workflow queue ack level", tag.SourceCluster(source), tag.Error(err))
				c.scope.Tagged(metrics.SourceClusterTag(source)).IncCounter(metrics.AsyncWorkflowQueueCommitFailuresCounter)
			}
			continue
		}
		state.lastCommitted = level
	}
}
