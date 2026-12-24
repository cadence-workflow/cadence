package engineimpl

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/cluster"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/constants"
	"github.com/uber/cadence/service/history/engine/testdata"
	"github.com/uber/cadence/service/history/execution"
)

func TestStartWorkflowExecution_ConcurrentStartsShareOneCheck(t *testing.T) {
	const waitingStarts = 99
	starts := newConcurrentStarts(t)

	finishStarter := starts.beginStarter()
	for i := 0; i < waitingStarts; i++ {
		requestID := fmt.Sprintf("request-%d", i)
		starts.begin(requestID, requestID)
	}
	starts.awaitWaiting(waitingStarts)
	finishStarter()
	results := starts.wait()

	starter := results[testStarterRequest]
	require.NoError(t, starter.err)
	require.NotEmpty(t, starter.runID)
	delete(results, testStarterRequest)
	require.Len(t, results, waitingStarts)
	for requestID, result := range results {
		assert.Equal(t, alreadyRunningError(testStarterRequest, starter.runID), result.err, requestID)
	}
	assert.Equal(t, 2, starts.store.createCalls(), "one start creates the run, and one finds it for all the others")
}

func TestStartWorkflowExecution_ConcurrentStartsOnNormalPath(t *testing.T) {
	const waitingStarts = 9
	tests := []struct {
		name        string
		configure   func(*config.Config)
		reusePolicy *types.WorkflowIDReusePolicy
	}{
		{
			name: "coalescing is disabled",
			configure: func(cfg *config.Config) {
				cfg.EnableConcurrentStartCoalescing = dynamicproperties.GetBoolPropertyFnFilteredByDomain(false)
			},
			reusePolicy: types.WorkflowIDReusePolicyAllowDuplicate.Ptr(),
		},
		{
			name: "strong idempotency is enabled",
			configure: func(cfg *config.Config) {
				cfg.EnableStrongIdempotency = dynamicproperties.GetBoolPropertyFnFilteredByDomain(true)
			},
			reusePolicy: types.WorkflowIDReusePolicyAllowDuplicate.Ptr(),
		},
		{
			name:        "reject duplicate",
			configure:   func(*config.Config) {},
			reusePolicy: types.WorkflowIDReusePolicyRejectDuplicate.Ptr(),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			starts := newConcurrentStarts(t)
			tc.configure(starts.engine.config)
			starts.reusePolicy = tc.reusePolicy

			finishStarter := starts.beginStarter()
			for i := 0; i < waitingStarts; i++ {
				requestID := fmt.Sprintf("request-%d", i)
				starts.begin(requestID, requestID)
			}
			finishStarter()
			results := starts.wait()

			starter := results[testStarterRequest]
			require.NoError(t, starter.err)
			delete(results, testStarterRequest)
			for requestID, result := range results {
				assert.Equal(t, alreadyRunningError(testStarterRequest, starter.runID), result.err, requestID)
			}
			assert.Equal(t, waitingStarts+1, starts.store.createCalls(), "each start does its own check")
		})
	}
}

func TestStartWorkflowExecution_ConcurrentRetryOfStarterGetsItsRun(t *testing.T) {
	starts := newConcurrentStarts(t)

	finishStarter := starts.beginStarter()
	starts.begin("retry of the starter", testStarterRequest)
	starts.begin("request-1", "request-1")
	starts.begin("request-2", "request-2")
	starts.awaitWaiting(3)
	finishStarter()
	results := starts.wait()

	starter := results[testStarterRequest]
	require.NoError(t, starter.err)
	assert.Equal(t, starter, results["retry of the starter"])
	assert.Equal(t, alreadyRunningError(testStarterRequest, starter.runID), results["request-1"].err)
	assert.Equal(t, alreadyRunningError(testStarterRequest, starter.runID), results["request-2"].err)
}

func TestStartWorkflowExecution_StartAfterSharedRunClosedCreatesNewRun(t *testing.T) {
	starts := newConcurrentStarts(t)
	finishStarter := starts.beginStarter()
	starts.begin("request-1", "request-1")
	starts.begin("request-2", "request-2")
	starts.awaitWaiting(2)
	finishStarter()
	starts.wait()

	starts.store.closeCurrentRun()
	starts.begin("later", "later")
	results := starts.wait()

	require.NoError(t, results["later"].err)
	assert.NotEmpty(t, results["later"].runID)
	assert.NotEqual(t, results[testStarterRequest].runID, results["later"].runID)
}

// The run changes after one start found it open, and before that start shares it. The starts that were already waiting
// still get the run, because it was open during their requests. A start that comes later must see the change.
func TestStartWorkflowExecution_RunChangesBeforeItIsShared(t *testing.T) {
	// startWhileRunIsShared calls changeRun when request-1 or request-2 found the open run but did not share it yet,
	// and then sends the late start.
	startWhileRunIsShared := func(t *testing.T, changeRun func(*currentRunStore)) map[string]startResult {
		starts := newConcurrentStarts(t)
		foundRun := make(chan struct{})
		shareRun := make(chan struct{})
		starts.store.onCreate[2] = func(create func() error) error {
			err := create()
			close(foundRun)
			<-shareRun
			return err
		}

		finishStarter := starts.beginStarter()
		starts.begin("request-1", "request-1")
		starts.begin("request-2", "request-2")
		starts.awaitWaiting(2)
		finishStarter()
		<-foundRun

		changeRun(starts.store)
		starts.begin("late", "late")
		starts.awaitWaiting(2) // the late start, and the one of request-1 and request-2 that did not get the lock
		close(shareRun)
		return starts.wait()
	}
	assertEarlyStartsGotFirstRun := func(t *testing.T, results map[string]startResult) {
		starter := results[testStarterRequest]
		require.NoError(t, starter.err)
		assert.Equal(t, alreadyRunningError(testStarterRequest, starter.runID), results["request-1"].err)
		assert.Equal(t, alreadyRunningError(testStarterRequest, starter.runID), results["request-2"].err)
	}

	t.Run("run closes, so the late start creates a new run", func(t *testing.T) {
		results := startWhileRunIsShared(t, func(store *currentRunStore) {
			store.closeCurrentRun()
		})

		assertEarlyStartsGotFirstRun(t, results)
		require.NoError(t, results["late"].err)
		assert.NotEqual(t, results[testStarterRequest].runID, results["late"].runID)
	})

	t.Run("run is replaced, so the late start finds the new run", func(t *testing.T) {
		const newRunID = "3c1a9d52-7c5b-4a55-9f0e-5a0c0f3f8f11"
		results := startWhileRunIsShared(t, func(store *currentRunStore) {
			store.replaceCurrentRun("replacement", newRunID)
		})

		assertEarlyStartsGotFirstRun(t, results)
		assert.Equal(t, alreadyRunningError("replacement", newRunID), results["late"].err)
	})
}

func TestStartWorkflowExecution_FailedCheckIsNotShared(t *testing.T) {
	// startWithFailedCheck fails the first check of the run with checkErr. It returns the errors of the waiting starts.
	startWithFailedCheck := func(t *testing.T, checkErr error) (starterRunID string, waitingErrs []error) {
		starts := newConcurrentStarts(t)
		starts.store.onCreate[2] = func(func() error) error { return checkErr }

		finishStarter := starts.beginStarter()
		starts.begin("request-1", "request-1")
		starts.begin("request-2", "request-2")
		starts.begin("request-3", "request-3")
		starts.awaitWaiting(3)
		finishStarter()
		results := starts.wait()

		require.NoError(t, results[testStarterRequest].err)
		return results[testStarterRequest].runID, []error{
			results["request-1"].err,
			results["request-2"].err,
			results["request-3"].err,
		}
	}

	t.Run("after a timeout, the next start does the check", func(t *testing.T) {
		checkErr := &persistence.TimeoutError{Msg: "timeout"}
		runID, errs := startWithFailedCheck(t, checkErr)

		alreadyRunning := alreadyRunningError(testStarterRequest, runID)
		assert.ElementsMatch(t, []error{checkErr, alreadyRunning, alreadyRunning}, errs)
	})

	t.Run("after the caller of the check is canceled, the next start does the check", func(t *testing.T) {
		runID, errs := startWithFailedCheck(t, context.Canceled)

		alreadyRunning := alreadyRunningError(testStarterRequest, runID)
		assert.ElementsMatch(t, []error{context.Canceled, alreadyRunning, alreadyRunning}, errs)
	})

	t.Run("after the shard is lost, no start gets the run", func(t *testing.T) {
		_, errs := startWithFailedCheck(t, &persistence.ShardOwnershipLostError{ShardID: 1, Msg: "lost"})

		for _, err := range errs {
			var alreadyStarted *types.WorkflowExecutionAlreadyStartedError
			require.Error(t, err)
			assert.NotErrorAs(t, err, &alreadyStarted)
		}
	})
}

// The lock and the shared run can come at the same time. The start must then release the lock that it does not need.
func TestStartWorkflowExecution_SharedRunReleasesTheLock(t *testing.T) {
	starts := newConcurrentStarts(t)
	realCache := starts.engine.executionCache
	starts.engine.executionCache = &lockIgnoringCancelCache{Cache: realCache}

	finishStarter := starts.beginStarter()
	starts.begin("request-1", "request-1")
	starts.begin("request-2", "request-2")
	starts.awaitWaiting(2)
	finishStarter()
	starts.wait()
	require.Equal(t, 2, starts.store.createCalls(), "one of the starts must get the shared run")

	starts.engine.executionCache = realCache
	starts.begin("later", "later")
	results := starts.wait()

	alreadyRunning := alreadyRunningError(testStarterRequest, results[testStarterRequest].runID)
	assert.Equal(t, alreadyRunning, results["request-1"].err)
	assert.Equal(t, alreadyRunning, results["request-2"].err)
	assert.Equal(t, alreadyRunning, results["later"].err, "the later start must get the lock")
}

func TestCanShareOpenRun(t *testing.T) {
	allowDuplicate := types.WorkflowIDReusePolicyAllowDuplicate.Ptr()
	tests := []struct {
		name              string
		disabled          bool
		strongIdempotency bool
		reusePolicy       *types.WorkflowIDReusePolicy
		parent            *types.ParentExecutionInfo
		isSignalWithStart bool
		want              bool
	}{
		{
			name:        "allow duplicate",
			reusePolicy: allowDuplicate,
			want:        true,
		},
		{
			name:        "coalescing is disabled",
			disabled:    true,
			reusePolicy: allowDuplicate,
		},
		{
			name:              "strong idempotency is enabled",
			strongIdempotency: true,
			reusePolicy:       allowDuplicate,
		},
		{
			name:              "signal with start",
			reusePolicy:       allowDuplicate,
			isSignalWithStart: true,
		},
		{
			name:        "child start",
			reusePolicy: allowDuplicate,
			parent:      &types.ParentExecutionInfo{},
		},
		{
			name:        "no reuse policy",
			reusePolicy: nil,
		},
		{
			name:        "allow duplicate failed only",
			reusePolicy: types.WorkflowIDReusePolicyAllowDuplicateFailedOnly.Ptr(),
		},
		{
			name:        "reject duplicate",
			reusePolicy: types.WorkflowIDReusePolicyRejectDuplicate.Ptr(),
		},
		{
			name:        "terminate if running",
			reusePolicy: types.WorkflowIDReusePolicyTerminateIfRunning.Ptr(),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.NewForTest()
			cfg.EnableConcurrentStartCoalescing = dynamicproperties.GetBoolPropertyFnFilteredByDomain(!tc.disabled)
			cfg.EnableStrongIdempotency = dynamicproperties.GetBoolPropertyFnFilteredByDomain(tc.strongIdempotency)
			engine := &historyEngineImpl{config: cfg}
			request := newConcurrentStartRequest("request", tc.reusePolicy)
			request.ParentExecutionInfo = tc.parent

			assert.Equal(t, tc.want, engine.canShareOpenRun(constants.TestDomainName, request, tc.isSignalWithStart))
		})
	}
}

func newConcurrentStartRequest(
	requestID string,
	reusePolicy *types.WorkflowIDReusePolicy,
) *types.HistoryStartWorkflowExecutionRequest {
	return &types.HistoryStartWorkflowExecutionRequest{
		DomainUUID: constants.TestDomainID,
		StartRequest: &types.StartWorkflowExecutionRequest{
			Domain:                              constants.TestDomainName,
			WorkflowID:                          testStartWorkflowID,
			WorkflowType:                        &types.WorkflowType{Name: "workflow-type"},
			TaskList:                            &types.TaskList{Name: "task-list"},
			ExecutionStartToCloseTimeoutSeconds: common.Int32Ptr(3600),
			TaskStartToCloseTimeoutSeconds:      common.Int32Ptr(10),
			RequestID:                           requestID,
			WorkflowIDReusePolicy:               reusePolicy,
		},
	}
}

func alreadyRunningError(startRequestID, runID string) error {
	return &types.WorkflowExecutionAlreadyStartedError{
		Message:        fmt.Sprintf("Workflow execution is already running. WorkflowId: %v, RunId: %v.", testStartWorkflowID, runID),
		StartRequestID: startRequestID,
		RunID:          runID,
	}
}

type startResult struct {
	runID string
	err   error
}

// concurrentStarts sends concurrent starts of one workflow ID to a history engine that stores the run in a
// currentRunStore. By default, the starts can share an open run.
type concurrentStarts struct {
	t           *testing.T
	engine      *historyEngineImpl
	store       *currentRunStore
	reusePolicy *types.WorkflowIDReusePolicy

	wg      sync.WaitGroup
	mu      sync.Mutex
	results map[string]startResult
}

func newConcurrentStarts(t *testing.T) *concurrentStarts {
	eft := testdata.NewEngineForTest(t, NewEngineWithShardContext)
	store := &currentRunStore{onCreate: make(map[int]func(func() error) error)}

	cfg := eft.ShardCtx.GetConfig()
	cfg.EnableConcurrentStartCoalescing = dynamicproperties.GetBoolPropertyFnFilteredByDomain(true)
	cfg.EnableStrongIdempotency = dynamicproperties.GetBoolPropertyFnFilteredByDomain(false)

	eft.ShardCtx.Resource.ActiveClusterMgr.EXPECT().
		GetActiveClusterInfoByClusterAttribute(gomock.Any(), constants.TestDomainID, gomock.Any()).
		Return(&types.ActiveClusterInfo{ActiveClusterName: cluster.TestCurrentClusterName}, nil).
		AnyTimes()
	eft.ShardCtx.Resource.ExecutionMgr.On("CreateWorkflowExecution", mock.Anything, mock.Anything).
		Return(store.CreateWorkflowExecution)
	eft.ShardCtx.Resource.HistoryMgr.On("AppendHistoryNodes", mock.Anything, mock.Anything).
		Return(&persistence.AppendHistoryNodesResponse{}, nil)
	eft.ShardCtx.Resource.HistoryMgr.On("DeleteHistoryBranch", mock.Anything, mock.Anything).Return(nil).Maybe()
	eft.ShardCtx.Resource.ShardMgr.On("UpdateShard", mock.Anything, mock.Anything).Return(nil).Maybe()

	eft.Engine.Start()
	t.Cleanup(eft.Engine.Stop)
	return &concurrentStarts{
		t:           t,
		engine:      eft.Engine.(*historyEngineImpl),
		store:       store,
		reusePolicy: types.WorkflowIDReusePolicyAllowDuplicate.Ptr(),
		results:     make(map[string]startResult),
	}
}

// begin sends a start in the background. The name is the key of its result.
func (s *concurrentStarts) begin(name string, requestID string) {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		request := newConcurrentStartRequest(requestID, s.reusePolicy)
		resp, err := s.engine.StartWorkflowExecution(context.Background(), request)

		s.mu.Lock()
		defer s.mu.Unlock()
		s.results[name] = startResult{runID: resp.GetRunID(), err: err}
	}()
}

// beginStarter sends the first start, and returns when it holds the workflow lock. It keeps the lock, and does not
// create the run, until the returned function is called.
func (s *concurrentStarts) beginStarter() (finishStarter func()) {
	hasLock := make(chan struct{})
	finish := make(chan struct{})
	s.store.onCreate[1] = func(create func() error) error {
		close(hasLock)
		<-finish
		return create()
	}
	s.begin(testStarterRequest, testStarterRequest)
	<-hasLock
	return func() { close(finish) }
}

// awaitWaiting blocks until exactly count starts that can share an open run wait for the workflow lock.
func (s *concurrentStarts) awaitWaiting(count int) {
	s.t.Helper()
	waiters := &s.engine.startWaiters
	require.Eventually(s.t, func() bool {
		waiters.mu.Lock()
		defer waiters.mu.Unlock()
		total := 0
		for _, waiting := range waiters.waiting {
			total += len(waiting)
		}
		return total == count
	}, 5*time.Second, time.Millisecond)
}

// wait returns the results when all starts are done, and checks that no waiter is left behind.
func (s *concurrentStarts) wait() map[string]startResult {
	s.t.Helper()
	s.wg.Wait()
	assert.Empty(s.t, s.engine.startWaiters.waiting)
	return s.results
}

// lockIgnoringCancelCache returns the workflow lock even if the wait for it was canceled.
type lockIgnoringCancelCache struct {
	execution.Cache
}

func (c *lockIgnoringCancelCache) GetOrCreateCurrentWorkflowExecution(
	ctx context.Context,
	domainID string,
	workflowID string,
) (execution.Context, execution.ReleaseFunc, error) {
	return c.Cache.GetOrCreateCurrentWorkflowExecution(context.WithoutCancel(ctx), domainID, workflowID)
}

// currentRunStore is an in-memory store of the current run of one workflow ID. It checks the same conditions as the
// database before it creates a run.
type currentRunStore struct {
	// onCreate replaces a create call, by its number starting from 1. The hook gets the original call. It must be set
	// before the first start.
	onCreate map[int]func(create func() error) error

	mu      sync.Mutex
	current *persistence.WorkflowExecutionAlreadyStartedError
	calls   int
}

func (s *currentRunStore) CreateWorkflowExecution(
	_ context.Context,
	request *persistence.CreateWorkflowExecutionRequest,
) (*persistence.CreateWorkflowExecutionResponse, error) {
	s.mu.Lock()
	s.calls++
	hook := s.onCreate[s.calls]
	s.mu.Unlock()

	create := func() error { return s.createRun(request) }
	if hook != nil {
		return &persistence.CreateWorkflowExecutionResponse{}, hook(create)
	}
	return &persistence.CreateWorkflowExecutionResponse{}, create()
}

func (s *currentRunStore) createRun(request *persistence.CreateWorkflowExecutionRequest) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch request.Mode {
	case persistence.CreateWorkflowModeBrandNew:
		if s.current != nil {
			current := *s.current
			return &current
		}
	case persistence.CreateWorkflowModeWorkflowIDReuse:
		if s.current.RunID != request.PreviousRunID || s.current.State != persistence.WorkflowStateCompleted {
			return &persistence.CurrentWorkflowConditionFailedError{Msg: "current run changed"}
		}
	default:
		return fmt.Errorf("unexpected create mode %v", request.Mode)
	}
	info := request.NewWorkflowSnapshot.ExecutionInfo
	s.current = &persistence.WorkflowExecutionAlreadyStartedError{
		StartRequestID: info.CreateRequestID,
		RunID:          info.RunID,
		State:          info.State,
		CloseStatus:    info.CloseStatus,
	}
	return nil
}

func (s *currentRunStore) closeCurrentRun() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current.State = persistence.WorkflowStateCompleted
	s.current.CloseStatus = persistence.WorkflowCloseStatusCompleted
}

func (s *currentRunStore) replaceCurrentRun(startRequestID, runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = &persistence.WorkflowExecutionAlreadyStartedError{
		StartRequestID: startRequestID,
		RunID:          runID,
		State:          persistence.WorkflowStateRunning,
	}
}

func (s *currentRunStore) createCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}
