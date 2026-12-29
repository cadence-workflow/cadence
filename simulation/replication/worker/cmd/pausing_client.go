package main

import (
	"context"
	"sync"
	"time"

	"go.uber.org/cadence/.gen/go/cadence/workflowserviceclient"
	"go.uber.org/cadence/.gen/go/shared"
	"go.uber.org/yarpc"
	"go.uber.org/zap"
)

// pausingWorkflowServiceClient pauses decision task polling after the first
// decision task completion for a configured workflow ID. It cancels and waits
// for in-flight long polls to exit before allowing the completion to reach the
// server, so no outstanding poll can claim a decision scheduled during the
// pause.
type pausingWorkflowServiceClient struct {
	workflowserviceclient.Interface

	workflowID    string
	pauseDuration time.Duration
	logger        *zap.Logger

	mu                sync.Mutex
	triggered         bool
	pausedUntil       time.Time
	inflightPolls     int
	pollsDone         chan struct{}
	activePollCancels map[int]context.CancelFunc
	nextPollID        int
	taskWorkflowIDs   map[string]string
}

func newPausingWorkflowServiceClient(
	base workflowserviceclient.Interface,
	workflowID string,
	pauseDuration time.Duration,
	logger *zap.Logger,
) workflowserviceclient.Interface {
	done := make(chan struct{})
	close(done)
	return &pausingWorkflowServiceClient{
		Interface:         base,
		workflowID:        workflowID,
		pauseDuration:     pauseDuration,
		logger:            logger,
		pollsDone:         done,
		activePollCancels: make(map[int]context.CancelFunc),
		taskWorkflowIDs:   make(map[string]string),
	}
}

func (c *pausingWorkflowServiceClient) PollForDecisionTask(
	ctx context.Context,
	request *shared.PollForDecisionTaskRequest,
	opts ...yarpc.CallOption,
) (*shared.PollForDecisionTaskResponse, error) {
	for {
		c.mu.Lock()
		if c.triggered && time.Now().Before(c.pausedUntil) {
			until := c.pausedUntil
			c.mu.Unlock()
			timer := time.NewTimer(time.Until(until))
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
			continue
		}
		if c.inflightPolls == 0 {
			c.pollsDone = make(chan struct{})
		}
		c.inflightPolls++
		pollID := c.nextPollID
		c.nextPollID++
		pollCtx, cancel := context.WithCancel(ctx)
		c.activePollCancels[pollID] = cancel
		c.mu.Unlock()

		resp, err := c.Interface.PollForDecisionTask(pollCtx, request, opts...)
		cancel()

		c.mu.Lock()
		delete(c.activePollCancels, pollID)
		c.inflightPolls--
		if c.inflightPolls == 0 {
			close(c.pollsDone)
		}
		if resp != nil && len(resp.TaskToken) > 0 && resp.WorkflowExecution != nil {
			c.taskWorkflowIDs[string(resp.TaskToken)] = resp.WorkflowExecution.GetWorkflowId()
		}
		c.mu.Unlock()
		return resp, err
	}
}

func (c *pausingWorkflowServiceClient) RespondDecisionTaskCompleted(
	ctx context.Context,
	request *shared.RespondDecisionTaskCompletedRequest,
	opts ...yarpc.CallOption,
) (*shared.RespondDecisionTaskCompletedResponse, error) {
	if request != nil {
		c.mu.Lock()
		taskToken := string(request.TaskToken)
		workflowID := c.taskWorkflowIDs[taskToken]
		delete(c.taskWorkflowIDs, taskToken)
		c.mu.Unlock()

		if workflowID == c.workflowID {
			pausedNow := c.pausePollingForWorkflow(workflowID)
			if pausedNow || c.isPollingPaused() {
				returnNewDecisionTask := false
				request.ReturnNewDecisionTask = &returnNewDecisionTask
			}
		}
	}
	return c.Interface.RespondDecisionTaskCompleted(ctx, request, opts...)
}

func (c *pausingWorkflowServiceClient) pausePollingForWorkflow(workflowID string) bool {
	c.mu.Lock()
	if c.triggered || workflowID != c.workflowID {
		c.mu.Unlock()
		return false
	}
	c.triggered = true
	c.pausedUntil = time.Now().Add(c.pauseDuration)
	for pollID, cancel := range c.activePollCancels {
		cancel()
		delete(c.activePollCancels, pollID)
	}
	pollsDone := c.pollsDone
	c.mu.Unlock()

	c.logger.Info("Pausing decision task polling after workflow decision completion",
		zap.String("workflowID", workflowID),
		zap.Duration("pauseDuration", c.pauseDuration),
	)

	select {
	case <-pollsDone:
	case <-time.After(10 * time.Second):
		c.logger.Warn("Timed out waiting for in-flight decision polls to cancel",
			zap.String("workflowID", workflowID),
		)
	}
	return true
}

func (c *pausingWorkflowServiceClient) isPollingPaused() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.triggered && time.Now().Before(c.pausedUntil)
}
