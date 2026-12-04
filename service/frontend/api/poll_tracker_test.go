package api

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	"go.uber.org/zap/zapcore"

	"github.com/uber/cadence/client/matching"
	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/testlogger"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
)

func TestPollTrackerCancelsEveryPollInFlight(t *testing.T) {
	client := matching.NewMockClient(gomock.NewController(t))
	tracker := NewPollTracker(log.NewNoop())
	failedPoll := newCancelRequest("poller-1")
	cancelledPoll := newCancelRequest("poller-2")
	tracker.PollStarted(failedPoll)
	tracker.PollStarted(cancelledPoll)

	client.EXPECT().CancelOutstandingPoll(gomock.Any(), failedPoll).Return(errors.New("matching is restarting"))
	client.EXPECT().CancelOutstandingPoll(gomock.Any(), cancelledPoll).Return(nil)

	tracker.cancelAll(context.Background(), client)
}

func TestPollTrackerLogsCancellationSummary(t *testing.T) {
	client := matching.NewMockClient(gomock.NewController(t))
	logger, logs := testlogger.NewObserved(t)
	tracker := NewPollTracker(logger)
	tracker.PollStarted(newCancelRequest("poller-1"))
	tracker.PollStarted(newCancelRequest("poller-2"))
	tracker.PollStarted(newCancelRequest("poller-3"))

	gomock.InOrder(
		client.EXPECT().CancelOutstandingPoll(gomock.Any(), gomock.Any()).Return(errors.New("matching is restarting")),
		client.EXPECT().CancelOutstandingPoll(gomock.Any(), gomock.Any()).Return(nil).Times(2),
	)

	tracker.cancelAll(context.Background(), client)

	summary := logs.FilterMessage("Finished cancelling outstanding polls").FilterLevelExact(zapcore.InfoLevel).All()
	if assert.Len(t, summary, 1) {
		fields := summary[0].ContextMap()
		assert.EqualValues(t, 2, fields["number-cancelled"])
		assert.EqualValues(t, 1, fields["number-failed"])
		assert.Contains(t, fields, "duration")
	}
}

func TestPollTrackerForgetsFinishedPolls(t *testing.T) {
	client := matching.NewMockClient(gomock.NewController(t))
	tracker := NewPollTracker(log.NewNoop())
	done := tracker.PollStarted(newCancelRequest("poller-1"))

	done()

	client.EXPECT().CancelOutstandingPoll(gomock.Any(), gomock.Any()).Times(0)
	tracker.cancelAll(context.Background(), client)
}

func TestPollTrackerIgnoresPollWithoutPollerID(t *testing.T) {
	logger, logs := testlogger.NewObserved(t)
	tracker := NewPollTracker(logger)

	tracker.PollStarted(newCancelRequest(""))

	assert.Empty(t, tracker.polls)
	assert.Equal(t, 1, logs.FilterMessage("Poll without poller ID is not tracked, it can't be cancelled on shutdown").FilterLevelExact(zapcore.WarnLevel).Len())
}

func newCancelRequest(pollerID string) *types.CancelOutstandingPollRequest {
	return &types.CancelOutstandingPollRequest{
		DomainUUID:   "domain-id",
		TaskListType: common.Int32Ptr(persistence.TaskListTypeDecision),
		TaskList:     &types.TaskList{Name: "/__cadence_sys/task-list/1", Kind: types.TaskListKindNormal.Ptr()},
		PollerID:     pollerID,
	}
}
