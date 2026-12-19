package queuev2

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/persistence"
)

// write sends one workflow update through the real shard context, with a timer at now+offset for
// each offset.
func (s *sim) write(mode writeMode, offsets ...time.Duration) error {
	var tasks []persistence.Task
	for _, off := range offsets {
		tasks = append(tasks, &persistence.UserTimerTask{
			WorkflowIdentifier: persistence.WorkflowIdentifier{DomainID: "d", WorkflowID: "wf", RunID: "r"},
			TaskData:           persistence.TaskData{VisibilityTimestamp: s.h.clk.Now().Add(off), Version: constants.EmptyVersion},
		})
	}
	s.st.mu.Lock()
	s.st.nextWrite = mode
	s.st.mu.Unlock()
	_, err := s.h.sh.UpdateWorkflowExecution(context.Background(), &persistence.UpdateWorkflowExecutionRequest{
		UpdateWorkflowMutation: persistence.WorkflowMutation{
			ExecutionInfo:   &persistence.WorkflowExecutionInfo{DomainID: "d", WorkflowID: "wf", RunID: "r"},
			TasksByCategory: map[persistence.HistoryTaskCategory][]persistence.Task{persistence.HistoryTaskCategoryTimer: tasks},
		},
	})
	return err
}

// process creates a new slice up to the shard max read level and reads every page of every slice.
func (s *sim) process() {
	s.h.qb.processNewTasks()
	for _, sl := range s.h.slices {
		for sl.HasMoreTasks() {
			_, err := sl.GetTasks(context.Background(), 5)
			require.NoError(s.t, err)
		}
	}
}

// fire acks every task that was read.
func (s *sim) fire() {
	for _, d := range s.h.delivered {
		d.acked = true
		s.fired[d.id] = true
	}
	s.h.delivered = nil
}

// save runs the real ack level update: the range delete, then the shard row write.
func (s *sim) save() { s.h.qb.updateQueueStateFn(context.Background()) }

func (s *sim) advance(d time.Duration) { s.h.clk.Advance(d) }

// async runs f in a goroutine. It returns when f waits at the gate for kind, or nil when f finished
// without reaching it.
func (s *sim) async(kind opKind, f func()) *heldOp {
	op := &heldOp{kind: kind, g: &gate{arrived: make(chan struct{}), release: make(chan struct{})}, done: make(chan struct{})}
	s.st.setGate(kind, op.g)
	go func() { defer close(op.done); f() }()
	select {
	case <-op.g.arrived:
		s.held = append(s.held, op)
		return op
	case <-op.done:
		s.st.setGate(kind, nil)
		return nil
	case <-time.After(10 * time.Second):
		require.FailNow(s.t, "harness deadlock", "%s never reached its gate", kind)
		return nil
	}
}

func (s *sim) release(op *heldOp) {
	for i, o := range s.held {
		if o == op {
			s.held = append(s.held[:i], s.held[i+1:]...)
			break
		}
	}
	s.st.mu.Lock()
	s.st.logf("%s released", op.kind)
	s.st.mu.Unlock()
	close(op.g.release)
	select {
	case <-op.done:
	case <-time.After(10 * time.Second):
		require.FailNow(s.t, "harness deadlock", "%s did not finish after release", op.kind)
	}
}

func (s *sim) isHeld(k opKind) bool {
	for _, o := range s.held {
		if o.kind == k {
			return true
		}
	}
	return false
}

// releaseAll releases the held calls. A held renew keeps the shard lock, so it goes before a held
// delete, which needs the lock to save the ack level.
func (s *sim) releaseAll() {
	for len(s.held) > 0 {
		op := s.held[0]
		for _, o := range s.held {
			if o.kind != opDelete {
				op = o
				break
			}
		}
		s.release(op)
	}
}

// drain releases every held call and fires every timer that is due.
func (s *sim) drain() {
	s.releaseAll()
	for i := 0; i < 3; i++ {
		s.advance(time.Hour)
		s.process()
		s.fire()
		s.save()
	}
}

// lost lists the timers that were written to the table, did not fire, and are no longer in the table.
func (s *sim) lost() []string {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	var out []string
	for _, id := range sortedKeys(s.st.landed) {
		if _, ok := s.st.timers[id]; !ok && !s.fired[id] {
			out = append(out, fmt.Sprintf("timer %d due %s was lost", id, ts(s.st.landed[id].GetVisibilityTimestamp())))
		}
	}
	return out
}

// unfired lists the timers that are still in the table but did not fire.
func (s *sim) unfired() []string {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	var out []string
	for _, id := range sortedKeys(s.st.timers) {
		if !s.fired[id] {
			out = append(out, fmt.Sprintf("timer %d due %s did not fire", id, ts(s.st.timers[id].GetVisibilityTimestamp())))
		}
	}
	return out
}

func (s *sim) mark(step int, format string, args ...any) {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	s.st.step = step
	s.st.logf("action "+format, args...)
}

func (s *sim) traceText() string {
	s.st.mu.Lock()
	defer s.st.mu.Unlock()
	return strings.Join(s.st.trace, "\n")
}
