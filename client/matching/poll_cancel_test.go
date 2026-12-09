package matching_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/client/matching"
	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
)

type poller struct {
	name         string
	taskListType int32
	// mockPoll makes the raw client answer the poll with pollErr, or with a response if pollErr is nil
	mockPoll func(raw *matching.MockClient, pollErr error)
	// poll returns the task list of the caller's request after the poll
	poll func(ctx context.Context, c matching.Client) (*types.TaskList, error)
}

var pollers = []poller{
	{
		name:         "PollForActivityTask",
		taskListType: persistence.TaskListTypeActivity,
		mockPoll: func(raw *matching.MockClient, pollErr error) {
			var resp *types.MatchingPollForActivityTaskResponse
			if pollErr == nil {
				resp = &types.MatchingPollForActivityTaskResponse{}
			}
			raw.EXPECT().PollForActivityTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(resp, pollErr)
		},
		poll: func(ctx context.Context, c matching.Client) (*types.TaskList, error) {
			request := &types.MatchingPollForActivityTaskRequest{
				DomainUUID:  testDomainID,
				PollerID:    testPollerID,
				PollRequest: &types.PollForActivityTaskRequest{TaskList: newRootTaskList()},
			}
			_, err := c.PollForActivityTask(ctx, request)
			return request.PollRequest.TaskList, err
		},
	},
	{
		name:         "PollForDecisionTask",
		taskListType: persistence.TaskListTypeDecision,
		mockPoll: func(raw *matching.MockClient, pollErr error) {
			var resp *types.MatchingPollForDecisionTaskResponse
			if pollErr == nil {
				resp = &types.MatchingPollForDecisionTaskResponse{}
			}
			raw.EXPECT().PollForDecisionTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(resp, pollErr)
		},
		poll: func(ctx context.Context, c matching.Client) (*types.TaskList, error) {
			request := &types.MatchingPollForDecisionTaskRequest{
				DomainUUID:  testDomainID,
				PollerID:    testPollerID,
				PollRequest: &types.PollForDecisionTaskRequest{TaskList: newRootTaskList()},
			}
			_, err := c.PollForDecisionTask(ctx, request)
			return request.PollRequest.TaskList, err
		},
	},
}

func TestPollKeepsCallerTaskList(t *testing.T) {
	for _, p := range pollers {
		t.Run(p.name+" succeeded", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			rawClient := matching.NewMockClient(ctrl)
			p.mockPoll(rawClient, nil)

			taskList, err := p.poll(context.Background(), newTestClient(ctrl, rawClient, matching.NewNoopPollTracker()))

			assert.NoError(t, err)
			assert.Equal(t, newRootTaskList(), taskList)
		})

		t.Run(p.name+" failed", func(t *testing.T) {
			ctrl := gomock.NewController(t)
			rawClient := matching.NewMockClient(ctrl)
			p.mockPoll(rawClient, &types.ServiceBusyError{})

			taskList, err := p.poll(context.Background(), newTestClient(ctrl, rawClient, matching.NewNoopPollTracker()))

			assert.Error(t, err)
			assert.Equal(t, newRootTaskList(), taskList)
		})
	}
}

func TestPollIsCancelledInMatchingWhenCallerIsGone(t *testing.T) {
	for _, p := range pollers {
		t.Run(p.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			rawClient := matching.NewMockClient(ctrl)
			p.mockPoll(rawClient, context.Canceled)
			rawClient.EXPECT().CancelOutstandingPoll(gomock.Any(), &types.CancelOutstandingPollRequest{
				DomainUUID:   testDomainID,
				TaskListType: common.Int32Ptr(p.taskListType),
				TaskList:     &types.TaskList{Name: testPartition, Kind: types.TaskListKindNormal.Ptr()},
				PollerID:     testPollerID,
			}, gomock.Any())
			ctx, cancel := context.WithCancel(context.Background())
			cancel()

			_, err := p.poll(ctx, newTestClient(ctrl, rawClient, matching.NewNoopPollTracker()))

			assert.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestPollIsNotCancelledInMatchingOnOtherErrors(t *testing.T) {
	for _, p := range pollers {
		t.Run(p.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			rawClient := matching.NewMockClient(ctrl)
			pollErr := errors.New("matching is restarting")
			p.mockPoll(rawClient, pollErr)
			rawClient.EXPECT().CancelOutstandingPoll(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

			_, err := p.poll(context.Background(), newTestClient(ctrl, rawClient, matching.NewNoopPollTracker()))

			assert.ErrorIs(t, err, pollErr)
		})
	}
}
