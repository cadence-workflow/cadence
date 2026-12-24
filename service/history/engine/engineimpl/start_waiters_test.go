package engineimpl

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/constants"
	"github.com/uber/cadence/service/history/execution"
)

const (
	testStartWorkflowID = "start-workflow-id"
	testStarterRequest  = "starter-request"
)

func openRunForTest() *persistence.WorkflowExecutionAlreadyStartedError {
	return &persistence.WorkflowExecutionAlreadyStartedError{
		StartRequestID: testStarterRequest,
		RunID:          "run-id",
		State:          persistence.WorkflowStateRunning,
	}
}

func joinForTest(waiters *startWaiters, requestID string) (context.Context, *startWaiter) {
	return waiters.join(context.Background(), constants.TestDomainID, &types.StartWorkflowExecutionRequest{
		WorkflowID: testStartWorkflowID,
		RequestID:  requestID,
	})
}

func TestStartWaiters_ShareOpenRun_GoesToWaitingRequest(t *testing.T) {
	for name, state := range map[string]int{
		"created run": persistence.WorkflowStateCreated,
		"running run": persistence.WorkflowStateRunning,
	} {
		t.Run(name, func(t *testing.T) {
			var waiters startWaiters
			_, holder := joinForTest(&waiters, "holder")
			lockCtx, waiter := joinForTest(&waiters, "waiter")
			run := openRunForTest()
			run.State = state

			require.Nil(t, holder.leave())
			holder.shareOpenRun(run)

			assert.ErrorIs(t, context.Cause(lockCtx), execution.ErrLockNotNeeded)
			assert.Equal(t, run, waiter.leave())
			assert.Empty(t, waiters.waiting)
		})
	}
}

func TestStartWaiters_ShareOpenRun_IgnoresRunThatIsNotOpen(t *testing.T) {
	for name, state := range map[string]int{
		"completed run":      persistence.WorkflowStateCompleted,
		"zombie run":         persistence.WorkflowStateZombie,
		"corrupted run":      persistence.WorkflowStateCorrupted,
		"import in progress": persistence.WorkflowStatePreparing,
	} {
		t.Run(name, func(t *testing.T) {
			var waiters startWaiters
			_, holder := joinForTest(&waiters, "holder")
			lockCtx, waiter := joinForTest(&waiters, "waiter")
			run := openRunForTest()
			run.State = state

			require.Nil(t, holder.leave())
			holder.shareOpenRun(run)

			assert.NoError(t, lockCtx.Err())
			assert.Nil(t, waiter.leave())
		})
	}
}

func TestStartWaiters_ShareOpenRun_SkipsRequestThatNeedsItsOwnCheck(t *testing.T) {
	tests := []struct {
		name    string
		request *types.StartWorkflowExecutionRequest
	}{
		{
			name: "other workflow ID",
			request: &types.StartWorkflowExecutionRequest{
				WorkflowID: "other-workflow-id",
				RequestID:  "waiter",
			},
		},
		{
			name: "retry of the request that started the run",
			request: &types.StartWorkflowExecutionRequest{
				WorkflowID: testStartWorkflowID,
				RequestID:  testStarterRequest,
			},
		},
		{
			name: "other active cluster selection policy",
			request: &types.StartWorkflowExecutionRequest{
				WorkflowID: testStartWorkflowID,
				RequestID:  "waiter",
				ActiveClusterSelectionPolicy: &types.ActiveClusterSelectionPolicy{
					ClusterAttribute: &types.ClusterAttribute{Scope: "region", Name: "region-1"},
				},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var waiters startWaiters
			_, holder := joinForTest(&waiters, "holder")
			lockCtx, waiter := waiters.join(context.Background(), constants.TestDomainID, tc.request)

			require.Nil(t, holder.leave())
			holder.shareOpenRun(openRunForTest())

			assert.NoError(t, lockCtx.Err())
			assert.Nil(t, waiter.leave())
			assert.Empty(t, waiters.waiting)
		})
	}
}

func TestStartWaiters_ShareOpenRun_SkipsRequestThatJoinedAfterTheCohortWasSealed(t *testing.T) {
	var waiters startWaiters
	_, holder := joinForTest(&waiters, "holder")

	require.Nil(t, holder.leave())
	lockCtx, late := joinForTest(&waiters, "late")
	// only the first leave seals the cohort
	require.Nil(t, holder.leave())
	holder.shareOpenRun(openRunForTest())

	assert.NoError(t, lockCtx.Err())
	assert.Nil(t, late.leave())
}

func TestStartWaiter_NilDoesNothing(t *testing.T) {
	var waiter *startWaiter

	assert.Nil(t, waiter.leave())
	assert.NotPanics(t, func() { waiter.shareOpenRun(openRunForTest()) })
}
