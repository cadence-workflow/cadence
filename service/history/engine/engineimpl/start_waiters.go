package engineimpl

import (
	"context"
	"sync"

	"github.com/uber/cadence/common/definition"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/execution"
)

type (
	// startWaiters tracks the start requests that wait for the lock of a workflow ID. When the request that holds the
	// lock finds an open run, it can answer the requests that were already waiting.
	//
	// It only holds requests that are waiting right now, and never keeps the open run for requests that come later.
	// The zero value is ready to use.
	startWaiters struct {
		mu      sync.Mutex
		lastSeq uint64
		waiting map[definition.WorkflowIdentifier]map[*startWaiter]struct{}
	}

	// startWaiter is one start request. A nil startWaiter is a request that does not take part in the sharing, and all
	// its methods do nothing.
	startWaiter struct {
		waiters             *startWaiters
		key                 definition.WorkflowIdentifier
		requestID           string
		activeClusterPolicy *types.ActiveClusterSelectionPolicy
		seq                 uint64
		stopLockWait        context.CancelCauseFunc

		// the fields below are guarded by waiters.mu

		left bool
		// cohortSeq is the seq of the last request that joined before this request left. The requests up to it that still
		// wait are the cohort of this request.
		cohortSeq uint64
		openRun   *persistence.WorkflowExecutionAlreadyStartedError
	}
)

// join adds a start request to the waiters of its workflow ID. The request must wait for the lock with the returned
// context, which is canceled when another request shares an open run with it, and must call leave after the wait.
func (s *startWaiters) join(
	ctx context.Context,
	domainID string,
	request *types.StartWorkflowExecutionRequest,
) (context.Context, *startWaiter) {
	lockCtx, stopLockWait := context.WithCancelCause(ctx)

	s.mu.Lock()
	defer s.mu.Unlock()

	s.lastSeq++
	w := &startWaiter{
		waiters:             s,
		key:                 definition.NewWorkflowIdentifier(domainID, request.GetWorkflowID(), ""),
		requestID:           request.GetRequestID(),
		activeClusterPolicy: request.ActiveClusterSelectionPolicy,
		seq:                 s.lastSeq,
		stopLockWait:        stopLockWait,
	}
	if s.waiting == nil {
		s.waiting = make(map[definition.WorkflowIdentifier]map[*startWaiter]struct{})
	}
	if s.waiting[w.key] == nil {
		s.waiting[w.key] = make(map[*startWaiter]struct{})
	}
	s.waiting[w.key][w] = struct{}{}
	return lockCtx, w
}

func (s *startWaiters) removeLocked(w *startWaiter) {
	delete(s.waiting[w.key], w)
	if len(s.waiting[w.key]) == 0 {
		delete(s.waiting, w.key)
	}
}

// leave ends the wait of the request and seals its cohort. It returns the open run that another request shared with
// this one, or nil. Only the first call seals the cohort, so it is safe to call it again.
func (w *startWaiter) leave() *persistence.WorkflowExecutionAlreadyStartedError {
	if w == nil {
		return nil
	}
	s := w.waiters
	s.mu.Lock()
	defer s.mu.Unlock()

	if !w.left {
		w.left = true
		w.cohortSeq = s.lastSeq
		s.removeLocked(w)
	}
	return w.openRun
}

// shareOpenRun gives the current run, which this request read from the database after it left, to its cohort. It does
// nothing if the run is not open.
//
// The whole cohort was already waiting when this request got the lock, so before it checked anything. The run was
// therefore open at some point during each of these requests, even if it closes before they return. A request that
// joined later is not in the cohort, because it could have started after the run closed.
//
// The caller must still hold the lock of the workflow ID, so that no request of the cohort gets the lock without the run.
func (w *startWaiter) shareOpenRun(run *persistence.WorkflowExecutionAlreadyStartedError) {
	if w == nil || !persistence.IsWorkflowRunning(run.State) {
		return
	}
	s := w.waiters
	s.mu.Lock()
	defer s.mu.Unlock()

	for other := range s.waiting[w.key] {
		if other.seq > w.cohortSeq {
			continue
		}
		// a retry of the request that started the run succeeds with the run, so it must take the lock itself
		if other.requestID == run.StartRequestID {
			continue
		}
		// this request only checked that the workflow is active in this cluster for its own policy
		if !other.activeClusterPolicy.Equals(w.activeClusterPolicy) {
			continue
		}
		other.openRun = run
		s.removeLocked(other)
		other.stopLockWait(execution.ErrLockNotNeeded)
	}
}
