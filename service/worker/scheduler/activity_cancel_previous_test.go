package scheduler

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/cadence/testsuite"
	"go.uber.org/cadence/worker"
	"go.uber.org/cadence/workflow"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/client/frontend"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/types"
)

// fakeHistoryCancel mimics history's RequestCancelWorkflowExecution
// (request_cancel_workflow_execution.go): the first cancel is recorded with
// its RequestID; a later cancel succeeds only if it carries the same
// non-empty RequestID, otherwise CancellationAlreadyRequestedError.
type fakeHistoryCancel struct {
	requested bool
	requestID string
	calls     int
}

func (f *fakeHistoryCancel) cancel(_ context.Context, req *types.RequestCancelWorkflowExecutionRequest, _ ...interface{}) error {
	f.calls++
	if f.requested {
		if req.RequestID != "" && req.RequestID == f.requestID {
			return nil
		}
		return &types.CancellationAlreadyRequestedError{Message: "cancellation already requested for this workflow execution"}
	}
	f.requested = true
	f.requestID = req.RequestID
	return nil
}

func TestCancelPreviousRetriedFireIsDropped(t *testing.T) {
	ctrl := gomock.NewController(t)
	m := frontend.NewMockClient(ctrl)

	// The previous run is still open: cancel is cooperative.
	m.EXPECT().DescribeWorkflowExecution(gomock.Any(), gomock.Any()).
		Return(&types.DescribeWorkflowExecutionResponse{
			WorkflowExecutionInfo: &types.WorkflowExecutionInfo{CloseStatus: nil},
		}, nil).AnyTimes()
	h := &fakeHistoryCancel{}
	m.EXPECT().RequestCancelWorkflowExecution(gomock.Any(), gomock.Any()).DoAndReturn(h.cancel).AnyTimes()
	// Attempt 1's start fails transiently; a retried start would succeed.
	startCalls := 0
	m.EXPECT().StartWorkflowExecution(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, _ *types.StartWorkflowExecutionRequest, _ ...interface{}) (*types.StartWorkflowExecutionResponse, error) {
			startCalls++
			if startCalls == 1 {
				return nil, &types.ServiceBusyError{Message: "busy"}
			}
			return &types.StartWorkflowExecutionResponse{RunID: "new-run"}, nil
		}).AnyTimes()

	var s testsuite.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()
	env.SetWorkerOptions(worker.Options{
		BackgroundActivityContext: context.WithValue(context.Background(), schedulerContextKey, schedulerContext{
			FrontendClient: m,
			MetricsClient:  metrics.NewNoopMetricsClient(),
		}),
	})
	env.RegisterActivity(processScheduleFireActivity)

	req := ProcessFireRequest{
		Domain:     "test-domain",
		ScheduleID: "sched-1",
		Action: types.StartWorkflowAction{
			WorkflowType: &types.WorkflowType{Name: "wf"},
			TaskList:     &types.TaskList{Name: "tl"},
		},
		TriggerSource:       TriggerSourceSchedule,
		OverlapPolicy:       types.ScheduleOverlapPolicyCancelPrevious,
		LastStartedWorkflow: &RunningWorkflowInfo{WorkflowID: "old-wf", RunID: "old-run"},
	}

	// Same call the scheduler workflow makes in workflow.go (processFire).
	env.ExecuteWorkflow(func(ctx workflow.Context) (*ProcessFireResult, error) {
		actCtx := workflow.WithLocalActivityOptions(ctx, defaultActivityOptions())
		var result ProcessFireResult
		err := workflow.ExecuteLocalActivity(actCtx, processScheduleFireActivity, req).Get(ctx, &result)
		return &result, err
	})

	require.True(t, env.IsWorkflowCompleted())
	t.Logf("cancel calls=%d start calls=%d workflowErr=%v", h.calls, startCalls, env.GetWorkflowError())
	require.NoError(t, env.GetWorkflowError(), "fire should start the new run after the retry")
	var res ProcessFireResult
	require.NoError(t, env.GetWorkflowResult(&res))
	assert.Equal(t, int64(1), res.TotalDelta)
	assert.Equal(t, 2, startCalls)
}

// The previous run already has a cancel request (from an operator, or from an
// earlier fire that failed afterwards) and is still handling it.
func TestCancelPreviousAlreadyCancelRequested(t *testing.T) {
	ctrl := gomock.NewController(t)
	m := frontend.NewMockClient(ctrl)
	m.EXPECT().DescribeWorkflowExecution(gomock.Any(), gomock.Any()).
		Return(&types.DescribeWorkflowExecutionResponse{
			WorkflowExecutionInfo: &types.WorkflowExecutionInfo{CloseStatus: nil},
		}, nil)
	h := &fakeHistoryCancel{requested: true, requestID: "operator-request"}
	m.EXPECT().RequestCancelWorkflowExecution(gomock.Any(), gomock.Any()).DoAndReturn(h.cancel)
	m.EXPECT().StartWorkflowExecution(gomock.Any(), gomock.Any()).
		Return(&types.StartWorkflowExecutionResponse{RunID: "new-run"}, nil).MaxTimes(1)

	ctx := context.WithValue(context.Background(), schedulerContextKey, schedulerContext{
		FrontendClient: m,
		MetricsClient:  metrics.NewNoopMetricsClient(),
	})
	res, err := processScheduleFireActivity(ctx, ProcessFireRequest{
		Domain:     "test-domain",
		ScheduleID: "sched-1",
		Action: types.StartWorkflowAction{
			WorkflowType: &types.WorkflowType{Name: "wf"},
			TaskList:     &types.TaskList{Name: "tl"},
		},
		TriggerSource:       TriggerSourceSchedule,
		OverlapPolicy:       types.ScheduleOverlapPolicyCancelPrevious,
		LastStartedWorkflow: &RunningWorkflowInfo{WorkflowID: "old-wf", RunID: "old-run"},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), res.TotalDelta)
}
