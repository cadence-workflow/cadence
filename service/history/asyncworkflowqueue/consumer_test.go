package asyncworkflowqueue

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/log/testlogger"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/persistence/asyncworkflowqueuetest"
	"github.com/uber/cadence/common/task"
)

const (
	testShardID        = 1
	testRangeID        = 7
	testCluster        = "cluster-a"
	testPollInterval   = time.Second
	testCommitInterval = 5 * time.Second
	testPageSize       = 2
)

// recordingScheduler is a Scheduler fake: Submit records the task and then delegates to
// onSubmit (1-based call number), which may ack the task or return an error.
type recordingScheduler struct {
	mu       sync.Mutex
	tasks    []task.Task
	onSubmit func(call int, t task.Task) error
}

func (s *recordingScheduler) Start(context.Context) error { return nil }
func (s *recordingScheduler) Stop(context.Context) error  { return nil }

func (s *recordingScheduler) Submit(t task.Task) error {
	s.mu.Lock()
	s.tasks = append(s.tasks, t)
	n := len(s.tasks)
	fn := s.onSubmit
	s.mu.Unlock()
	if fn != nil {
		return fn(n, t)
	}
	return nil
}

func (s *recordingScheduler) submitted() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.tasks)
}

func ackOnSubmit(_ int, t task.Task) error {
	t.Ack()
	return nil
}

type harness struct {
	ts       clock.MockedTimeSource
	mgr      *persistence.MockAsyncWorkflowQueueManager
	sched    *recordingScheduler
	enabled  *atomic.Bool
	consumer Consumer
}

// newHarness builds a consumer whose queue claims always succeed.
func newHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarnessWithoutClaims(t)
	h.mgr.EXPECT().ClaimAsyncWorkflowQueue(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
	return h
}

// newHarnessWithoutClaims leaves ClaimAsyncWorkflowQueue expectations to the test.
func newHarnessWithoutClaims(t *testing.T) *harness {
	t.Helper()
	ctrl := gomock.NewController(t)
	h := &harness{
		ts:      clock.NewMockedTimeSource(),
		mgr:     persistence.NewMockAsyncWorkflowQueueManager(ctrl),
		sched:   &recordingScheduler{},
		enabled: &atomic.Bool{},
	}
	h.enabled.Store(true)
	h.consumer = NewConsumer(ConsumerParams{
		ShardID:        testShardID,
		CurrentCluster: testCluster,
		RangeID:        func() int64 { return testRangeID },
		Manager:        h.mgr,
		Scheduler:      h.sched,
		Decoder:        NewMockDecoder(ctrl),
		Processor:      NewMockProcessor(ctrl),
		Enabled:        func(int) bool { return h.enabled.Load() },
		PollInterval:   func(int) time.Duration { return testPollInterval },
		CommitInterval: func(int) time.Duration { return testCommitInterval },
		PageSize:       func(int) int { return testPageSize },
		TimeSource:     h.ts,
		MetricsClient:  metrics.NewNoopMetricsClient(),
		Logger:         testlogger.New(t),
	})
	// Stop is idempotent; this only guards against leaking the loop goroutine when a test
	// fails early. It runs before the gomock controller's own cleanup.
	t.Cleanup(func() {
		_ = h.consumer.Stop(context.Background())
		// The consumer must never cancel a task: that would silently drop a later Ack/Nack.
		h.sched.mu.Lock()
		defer h.sched.mu.Unlock()
		for i, tk := range h.sched.tasks {
			assert.NotEqual(t, task.TaskStateCanceled, tk.State(), "task %d was canceled", i)
		}
	})
	return h
}

// start launches the consumer and waits until both timers (poll + commit) are armed.
func (h *harness) start(t *testing.T) {
	t.Helper()
	require.NoError(t, h.consumer.Start(context.Background()))
	h.ts.BlockUntil(2)
}

// tick advances the clock and waits until the loop has handled every fired timer and
// re-armed both of them, so all persistence calls for that tick have already happened.
func (h *harness) tick(d time.Duration) {
	h.ts.Advance(d)
	h.ts.BlockUntil(2)
}

func (h *harness) expectAckLevels(levels map[string]int64) *gomock.Call {
	return h.mgr.EXPECT().GetAsyncWorkflowAckLevels(gomock.Any(), &persistence.GetAsyncWorkflowAckLevelsRequest{ShardID: testShardID}).
		Return(&persistence.GetAsyncWorkflowAckLevelsResponse{AckLevels: levels}, nil)
}

func (h *harness) expectRead(source string, minID int64, ids ...int64) *gomock.Call {
	msgs := make([]*persistence.AsyncWorkflowMessage, 0, len(ids))
	for _, id := range ids {
		msgs = append(msgs, &persistence.AsyncWorkflowMessage{ShardID: testShardID, SourceCluster: source, MessageID: id})
	}
	return h.mgr.EXPECT().ReadAsyncWorkflowMessages(gomock.Any(), &persistence.ReadAsyncWorkflowMessagesRequest{
		ShardID:               testShardID,
		SourceCluster:         source,
		ExclusiveMinMessageID: minID,
		PageSize:              testPageSize,
	}).Return(&persistence.ReadAsyncWorkflowMessagesResponse{Messages: msgs}, nil)
}

func (h *harness) expectClaim(source string) *gomock.Call {
	return h.mgr.EXPECT().ClaimAsyncWorkflowQueue(gomock.Any(), &persistence.ClaimAsyncWorkflowQueueRequest{
		ShardID:       testShardID,
		SourceCluster: source,
		RangeID:       testRangeID,
	})
}

func ackLevelRequest(source string, level int64) *persistence.UpdateAsyncWorkflowAckLevelRequest {
	return &persistence.UpdateAsyncWorkflowAckLevelRequest{ShardID: testShardID, SourceCluster: source, AckLevel: level}
}

func TestConsumer_Disabled_MakesNoPersistenceCalls(t *testing.T) {
	h := newHarness(t)
	h.enabled.Store(false)
	// The mock has no expectations: any persistence call fails the test.
	h.start(t)

	h.tick(testPollInterval)
	h.tick(testCommitInterval)

	require.NoError(t, h.consumer.Stop(context.Background()))
	assert.Equal(t, 0, h.sched.submitted())
}

func TestConsumer_SeedsEverySourceFromAckLevelsAndAddsCurrentCluster(t *testing.T) {
	h := newHarness(t)
	// cluster-b and cluster-c come from the ack-levels response; the local cluster is
	// absent from it and must be added and seeded at 0.
	h.expectAckLevels(map[string]int64{"cluster-b": 10, "cluster-c": 20}).Times(1)
	h.expectRead("cluster-b", 10).Times(1)
	h.expectRead("cluster-c", 20).Times(1)
	h.expectRead(testCluster, 0).Times(1)
	h.start(t)

	h.tick(testPollInterval)

	require.NoError(t, h.consumer.Stop(context.Background()))
	assert.Equal(t, 0, h.sched.submitted())
}

func TestConsumer_PaginatesUntilShortPage(t *testing.T) {
	h := newHarness(t)
	h.expectAckLevels(map[string]int64{}).Times(1)
	gomock.InOrder(
		h.expectRead(testCluster, 0, 1, 2).Times(1), // full page (PageSize == 2)
		h.expectRead(testCluster, 2, 3).Times(1),    // short page ends the poll
	)
	h.start(t)

	h.tick(testPollInterval)

	assert.Equal(t, 3, h.sched.submitted())
	require.NoError(t, h.consumer.Stop(context.Background()))
}

func TestConsumer_AckAdvanceIsCommittedOnCommitTick(t *testing.T) {
	h := newHarness(t)
	h.sched.onSubmit = ackOnSubmit
	h.expectAckLevels(map[string]int64{}).Times(1)
	gomock.InOrder(
		h.expectRead(testCluster, 0, 1, 2).Times(1),
		h.expectRead(testCluster, 2).Times(1),
	)
	h.mgr.EXPECT().UpdateAsyncWorkflowAckLevel(gomock.Any(), ackLevelRequest(testCluster, 2)).Return(nil).Times(1)
	h.start(t)

	h.tick(testPollInterval) // poll: seed, read ids 1 and 2, both acked synchronously

	// Stop polling so the commit tick below only commits (the poll timer is due as well).
	h.enabled.Store(false)
	h.tick(testCommitInterval - testPollInterval)

	// Nothing is left to commit, so Stop must not call UpdateAsyncWorkflowAckLevel again
	// (Times(1) above).
	require.NoError(t, h.consumer.Stop(context.Background()))
}

func TestConsumer_CommitFailureIsRetriedOnNextCommitTick(t *testing.T) {
	h := newHarness(t)
	h.sched.onSubmit = ackOnSubmit
	h.expectAckLevels(map[string]int64{}).Times(1)
	gomock.InOrder(
		h.expectRead(testCluster, 0, 1, 2).Times(1),
		h.expectRead(testCluster, 2).Times(1),
	)
	gomock.InOrder(
		h.mgr.EXPECT().UpdateAsyncWorkflowAckLevel(gomock.Any(), ackLevelRequest(testCluster, 2)).Return(errors.New("boom")).Times(1),
		h.mgr.EXPECT().UpdateAsyncWorkflowAckLevel(gomock.Any(), ackLevelRequest(testCluster, 2)).Return(nil).Times(1),
	)
	h.start(t)

	h.tick(testPollInterval)
	h.enabled.Store(false)

	h.tick(testCommitInterval - testPollInterval) // first commit fails

	h.tick(testCommitInterval) // second commit succeeds

	// lastCommitted is now 2: Stop must not commit again (each Update expectation is Times(1)).
	require.NoError(t, h.consumer.Stop(context.Background()))
}

func TestConsumer_SubmitFailureDropsStateAndNextPollReseeds(t *testing.T) {
	h := newHarness(t)
	h.sched.onSubmit = func(call int, _ task.Task) error {
		if call == 1 {
			return errors.New("scheduler stopped")
		}
		return nil
	}
	// GetAsyncWorkflowAckLevels runs once per poll tick, so twice here. Both reads start at
	// the committed level 0: after the failed Submit the cursor must NOT stay at 1 (and the
	// stale ack manager, whose read level is already 1, must not be reused).
	h.expectAckLevels(map[string]int64{}).Times(2)
	h.expectRead(testCluster, 0, 1).Times(2)
	h.start(t)

	h.tick(testPollInterval)
	assert.Equal(t, 1, h.sched.submitted())

	h.tick(testPollInterval)
	assert.Equal(t, 2, h.sched.submitted())

	require.NoError(t, h.consumer.Stop(context.Background()))
}

func TestConsumer_StopPerformsFinalCommit(t *testing.T) {
	h := newHarness(t)
	h.sched.onSubmit = ackOnSubmit
	h.expectAckLevels(map[string]int64{}).Times(1)
	gomock.InOrder(
		h.expectRead(testCluster, 0, 1, 2).Times(1),
		h.expectRead(testCluster, 2).Times(1),
	)
	h.mgr.EXPECT().UpdateAsyncWorkflowAckLevel(gomock.Any(), ackLevelRequest(testCluster, 2)).
		DoAndReturn(func(ctx context.Context, _ *persistence.UpdateAsyncWorkflowAckLevelRequest) error {
			// The loop context is cancelled by Stop; the final commit must use a fresh one
			// with a deadline.
			assert.NoError(t, ctx.Err())
			_, hasDeadline := ctx.Deadline()
			assert.True(t, hasDeadline)
			return nil
		}).Times(1)
	h.start(t)

	h.tick(testPollInterval) // no commit tick has happened yet

	require.NoError(t, h.consumer.Stop(context.Background()))
}

func TestConsumer_ReadFailureSubmitsNothing(t *testing.T) {
	h := newHarness(t)
	h.expectAckLevels(map[string]int64{}).Times(1)
	h.mgr.EXPECT().ReadAsyncWorkflowMessages(gomock.Any(), gomock.Any()).Return(nil, errors.New("read failed")).Times(1)
	h.start(t)

	h.tick(testPollInterval)

	assert.Equal(t, 0, h.sched.submitted())
	require.NoError(t, h.consumer.Stop(context.Background()))
}

func TestConsumer_Lifecycle(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name string
		run  func(t *testing.T, h *harness)
	}{
		{
			name: "Stop before Start is a no-op and the consumer stays startable",
			run: func(t *testing.T, h *harness) {
				require.NoError(t, h.consumer.Stop(ctx))
				h.start(t)
				require.NoError(t, h.consumer.Stop(ctx))
			},
		},
		{
			name: "double Stop",
			run: func(t *testing.T, h *harness) {
				h.start(t)
				require.NoError(t, h.consumer.Stop(ctx))
				require.NoError(t, h.consumer.Stop(ctx))
			},
		},
		{
			name: "double Start starts one loop",
			run: func(t *testing.T, h *harness) {
				h.start(t)
				require.NoError(t, h.consumer.Start(ctx))
				require.NoError(t, h.consumer.Stop(ctx))
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.enabled.Store(false)
			tc.run(t, h)
		})
	}
}

func TestConsumer_StopWithExpiredContextReturnsErrWithoutBlocking(t *testing.T) {
	h := newHarness(t)
	blocked := make(chan struct{})
	release := make(chan struct{})
	h.sched.onSubmit = func(int, task.Task) error {
		close(blocked)
		<-release
		return nil
	}
	h.expectAckLevels(map[string]int64{}).Times(1)
	h.expectRead(testCluster, 0, 1).Times(1)
	h.start(t)

	h.ts.Advance(testPollInterval)
	<-blocked // the loop is now stuck inside Submit and cannot exit

	expired, cancel := context.WithCancel(context.Background())
	cancel()
	assert.ErrorIs(t, h.consumer.Stop(expired), context.Canceled)

	close(release)
}

func TestConsumer_StopConcurrentWithStart(t *testing.T) {
	for i := 0; i < 20; i++ {
		h := newHarness(t)
		h.enabled.Store(false)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); assert.NoError(t, h.consumer.Start(context.Background())) }()
		go func() { defer wg.Done(); assert.NoError(t, h.consumer.Stop(context.Background())) }()
		wg.Wait()
		// Whichever order won, a final Stop must return and the loop must have exited.
		require.NoError(t, h.consumer.Stop(context.Background()))
	}
}

func TestConsumer_CommitsMidPageWhileSubmitIsBlocked(t *testing.T) {
	h := newHarness(t)
	blocked := make(chan struct{})
	release := make(chan struct{})
	h.sched.onSubmit = func(call int, tk task.Task) error {
		if call == 1 {
			tk.Ack()
			return nil
		}
		close(blocked)
		<-release
		return nil
	}
	h.expectAckLevels(map[string]int64{}).Times(1)
	// The commit of level 1 must happen before the page ends (before the next read).
	gomock.InOrder(
		h.expectRead(testCluster, 0, 1, 2).Times(1),
		h.mgr.EXPECT().UpdateAsyncWorkflowAckLevel(gomock.Any(), ackLevelRequest(testCluster, 1)).Return(nil).Times(1),
		h.expectRead(testCluster, 2).Times(1),
	)
	h.start(t)

	h.ts.Advance(testPollInterval)
	<-blocked                        // loop is inside Submit for id 2
	h.ts.Advance(testCommitInterval) // commit timer is now due, but the loop cannot see it yet
	close(release)
	h.ts.BlockUntil(2) // poll finished and both timers re-armed

	require.NoError(t, h.consumer.Stop(context.Background()))
}

func TestConsumer_RotatesStartingSourceEachTick(t *testing.T) {
	h := newHarness(t)
	h.expectAckLevels(map[string]int64{"cluster-b": 0}).Times(2)
	gomock.InOrder(
		h.expectRead(testCluster, 0).Times(1),
		h.expectRead("cluster-b", 0).Times(1),
		h.expectRead("cluster-b", 0).Times(1),
		h.expectRead(testCluster, 0).Times(1),
	)
	h.start(t)

	h.tick(testPollInterval)
	h.tick(testPollInterval)

	require.NoError(t, h.consumer.Stop(context.Background()))
}

func TestConsumer_DisabledMidDrainStopsPaging(t *testing.T) {
	h := newHarness(t)
	h.expectAckLevels(map[string]int64{}).Times(1)
	h.expectRead(testCluster, 0, 1, 2).Times(1).Do(func(context.Context, *persistence.ReadAsyncWorkflowMessagesRequest) {
		h.enabled.Store(false)
	})
	h.start(t)

	h.tick(testPollInterval) // a second read would fail the test: no expectation

	require.NoError(t, h.consumer.Stop(context.Background()))
	assert.Equal(t, 2, h.sched.submitted())
}

func TestConsumer_ClaimsEachSourceOnceBeforeItsFirstRead(t *testing.T) {
	h := newHarnessWithoutClaims(t)
	h.expectAckLevels(map[string]int64{"cluster-b": 10}).Times(2)
	gomock.InOrder(
		h.expectClaim(testCluster).Return(nil).Times(1),
		h.expectRead(testCluster, 0).Times(2),
	)
	gomock.InOrder(
		h.expectClaim("cluster-b").Return(nil).Times(1),
		h.expectRead("cluster-b", 10).Times(2),
	)
	h.start(t)

	h.tick(testPollInterval)
	h.tick(testPollInterval) // the second poll reads again without claiming again

	require.NoError(t, h.consumer.Stop(context.Background()))
}

func TestConsumer_ClaimRejectedForLostShardStopsTheLoopWithoutReading(t *testing.T) {
	h := newHarnessWithoutClaims(t)
	// No read, commit or second poll is expected: any of them fails the test.
	h.expectAckLevels(map[string]int64{}).Times(1)
	h.expectClaim(testCluster).Return(&persistence.ShardOwnershipLostError{ShardID: testShardID, Msg: "claimed at 8"}).Times(1)
	require.NoError(t, h.consumer.Start(context.Background()))
	h.ts.BlockUntil(2)

	h.ts.Advance(testPollInterval)
	<-h.consumer.(*consumer).done // the loop exits by itself, before Stop is called

	require.NoError(t, h.consumer.Stop(context.Background()))
	assert.Equal(t, 0, h.sched.submitted())
}

func TestConsumer_TransientClaimErrorIsRetriedAndNothingIsReadUntilItSucceeds(t *testing.T) {
	h := newHarnessWithoutClaims(t)
	h.expectAckLevels(map[string]int64{}).Times(2)
	gomock.InOrder(
		h.expectClaim(testCluster).Return(errors.New("timeout")).Times(1),
		h.expectClaim(testCluster).Return(nil).Times(1),
		h.expectRead(testCluster, 0, 1).Times(1),
	)
	h.start(t)

	h.tick(testPollInterval) // claim fails: the source is not seeded and not read
	assert.Equal(t, 0, h.sched.submitted())

	h.tick(testPollInterval)
	assert.Equal(t, 1, h.sched.submitted())

	require.NoError(t, h.consumer.Stop(context.Background()))
}

func TestConsumer_StaleEnqueueAfterClaimIsRejectedAndNeverDelivered(t *testing.T) {
	ctx := context.Background()
	mgr := asyncworkflowqueuetest.NewManager(asyncworkflowqueuetest.NewStore())
	enqueue := func(rangeID, messageID int64) error {
		return mgr.EnqueueAsyncWorkflowMessage(ctx, &persistence.EnqueueAsyncWorkflowMessageRequest{
			ShardID:         testShardID,
			SourceCluster:   testCluster,
			MessageID:       messageID,
			RangeID:         rangeID,
			DomainName:      "test-domain",
			WorkflowID:      "test-wf",
			RequestID:       "test-request",
			RequestType:     persistence.AsyncWorkflowRequestTypeStartWorkflow,
			Payload:         []byte("payload"),
			PayloadEncoding: constants.EncodingTypeThriftRW,
		})
	}
	// The previous owner (range id 6) wrote id 1 before this consumer started.
	require.NoError(t, enqueue(testRangeID-1, 1))

	h := newHarnessWithoutClaims(t)
	h.consumer = NewConsumer(ConsumerParams{
		ShardID:        testShardID,
		CurrentCluster: testCluster,
		RangeID:        func() int64 { return testRangeID },
		Manager:        mgr,
		Scheduler:      h.sched,
		Enabled:        func(int) bool { return true },
		PollInterval:   func(int) time.Duration { return testPollInterval },
		CommitInterval: func(int) time.Duration { return testCommitInterval },
		PageSize:       func(int) int { return testPageSize },
		TimeSource:     h.ts,
		MetricsClient:  metrics.NewNoopMetricsClient(),
		Logger:         testlogger.New(t),
	})
	h.start(t)

	h.tick(testPollInterval) // claims at range id 7, then reads id 1
	require.Equal(t, 1, h.sched.submitted())

	var ownershipLost *persistence.ShardOwnershipLostError
	require.ErrorAs(t, enqueue(testRangeID-1, 2), &ownershipLost, "the previous owner's write must be rejected after the claim")
	require.NoError(t, enqueue(testRangeID, 3))

	h.tick(testPollInterval)
	require.NoError(t, h.consumer.Stop(ctx))

	h.sched.mu.Lock()
	defer h.sched.mu.Unlock()
	var delivered []int64
	for _, tk := range h.sched.tasks {
		delivered = append(delivered, tk.(*asyncWorkflowTask).p.Message.MessageID)
	}
	assert.Equal(t, []int64{1, 3}, delivered)
}
