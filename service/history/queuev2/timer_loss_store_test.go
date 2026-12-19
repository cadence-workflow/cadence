package queuev2

// The timer loss harness runs the real shard controller and shard context, the cached timer
// reader, the scheduled queue with queueBase (ack level save and range delete) and the virtual
// slices over a fake database. The clocks, the virtual queue manager and the engine are mocks. No
// production goroutine runs, so a test picks every interleaving. This file is the fake database.

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/uber/cadence/common/persistence"
)

// opKind is a database call that a test can hold, so that other actions run while it waits.
type opKind string

const (
	opRead   opKind = "read"   // GetHistoryTasks, held after it reads the rows
	opDelete opKind = "delete" // RangeCompleteHistoryTask, held before it deletes
	opRenew  opKind = "renew"  // UpdateShard that raises the range ID, held before it writes
)

type writeMode int

const (
	writeOK          writeMode = iota
	writeTimeoutLate           // the caller gets a timeout, and the write lands later if the range ID still matches
	writeTimeoutLost           // the caller gets a timeout, and the write never lands
)

type gate struct{ arrived, release chan struct{} }

type pendingWrite struct {
	rangeID int64
	tasks   []persistence.Task
}

// simStore is the fake database: the shard row and the timer task table of shard 0.
type simStore struct {
	mu        sync.Mutex
	step      int
	row       *persistence.ShardInfo
	timers    map[int64]persistence.Task // the table
	landed    map[int64]persistence.Task // every timer that was ever written to the table
	pending   []*pendingWrite
	nextWrite writeMode
	gates     map[opKind]*gate
	trace     []string
}

func newSimStore(start time.Time) *simStore {
	return &simStore{
		row:    (&persistence.ShardInfo{RangeID: 1, TimerAckLevel: start}).ToNilSafeCopy(),
		timers: map[int64]persistence.Task{},
		landed: map[int64]persistence.Task{},
		gates:  map[opKind]*gate{},
	}
}

func (s *simStore) logf(format string, args ...any) {
	s.trace = append(s.trace, fmt.Sprintf("[%02d] ", s.step)+fmt.Sprintf(format, args...))
}

func (s *simStore) setGate(k opKind, g *gate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if g == nil {
		delete(s.gates, k)
		return
	}
	s.gates[k] = g
}

// wait parks the caller at the gate for k, if the test set one.
func (s *simStore) wait(k opKind) {
	s.mu.Lock()
	g := s.gates[k]
	delete(s.gates, k)
	s.mu.Unlock()
	if g != nil {
		close(g.arrived)
		<-g.release
	}
}

func describe(tasks []persistence.Task) string {
	parts := []string{}
	for _, t := range tasks {
		parts = append(parts, fmt.Sprintf("%d@%s", t.GetTaskID(), ts(t.GetVisibilityTimestamp())))
	}
	return "[" + strings.Join(parts, " ") + "]"
}

func ts(t time.Time) string { return t.UTC().Format("15:04:05.000") }

func sortedKeys(m map[int64]persistence.Task) []int64 {
	ids := make([]int64, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return m[ids[i]].GetTaskKey().Less(m[ids[j]].GetTaskKey()) })
	return ids
}

func (s *simStore) getShard() (*persistence.GetShardResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logf("GetShard: range %d, timer ack %s", s.row.RangeID, ts(s.row.TimerAckLevel))
	return &persistence.GetShardResponse{ShardInfo: s.row.ToNilSafeCopy()}, nil
}

// updateShard is conditional on the range ID and writes the whole row, like the real update.
func (s *simStore) updateShard(req *persistence.UpdateShardRequest) error {
	if req.ShardInfo.RangeID > req.PreviousRangeID {
		s.wait(opRenew)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.row.RangeID != req.PreviousRangeID {
		s.logf("UpdateShard fenced: row range %d, expected %d", s.row.RangeID, req.PreviousRangeID)
		return &persistence.ShardOwnershipLostError{Msg: "range ID mismatch"}
	}
	s.logf("UpdateShard: range %d->%d, timer ack %s->%s", s.row.RangeID, req.ShardInfo.RangeID, ts(s.row.TimerAckLevel), ts(req.ShardInfo.TimerAckLevel))
	s.row = req.ShardInfo.ToNilSafeCopy()
	return nil
}

func (s *simStore) updateWorkflow(req *persistence.UpdateWorkflowExecutionRequest) (*persistence.UpdateWorkflowExecutionResponse, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mode := s.nextWrite
	s.nextWrite = writeOK
	tasks := req.UpdateWorkflowMutation.TasksByCategory[persistence.HistoryTaskCategoryTimer]
	switch {
	case mode == writeTimeoutLate:
		s.pending = append(s.pending, &pendingWrite{rangeID: req.RangeID, tasks: tasks})
		s.logf("write timed out, may land later: %s", describe(tasks))
	case mode == writeTimeoutLost:
		s.logf("write timed out, never lands: %s", describe(tasks))
	case s.row.RangeID != req.RangeID:
		s.logf("write fenced: row range %d, write range %d", s.row.RangeID, req.RangeID)
		return nil, &persistence.ShardOwnershipLostError{Msg: "range ID mismatch"}
	default:
		s.landLocked("write landed", tasks)
		return &persistence.UpdateWorkflowExecutionResponse{}, nil
	}
	return nil, &persistence.TimeoutError{Msg: "simulated timeout"}
}

// landPending lands the i-th timed-out write if the shard row still has its range ID, because the
// real write is conditional on it.
func (s *simStore) landPending(i int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.pending[i]
	s.pending = append(s.pending[:i], s.pending[i+1:]...)
	if s.row.RangeID != p.rangeID {
		s.logf("late write fenced: row range %d, write range %d", s.row.RangeID, p.rangeID)
		return
	}
	s.landLocked("timed-out write landed", p.tasks)
}

func (s *simStore) landLocked(what string, tasks []persistence.Task) {
	for _, t := range tasks {
		s.timers[t.GetTaskID()] = t
		s.landed[t.GetTaskID()] = t
	}
	s.logf("%s: %s", what, describe(tasks))
}

// getTasks filters on the timestamp only, [min, max), and orders by (timestamp, task ID), like the
// real timer query. The page token is the ID of the last task returned.
func (s *simStore) getTasks(req *persistence.GetHistoryTasksRequest) (*persistence.GetHistoryTasksResponse, error) {
	s.mu.Lock()
	minTS, maxTS := req.InclusiveMinTaskKey.GetScheduledTime(), req.ExclusiveMaxTaskKey.GetScheduledTime()
	var after *persistence.HistoryTaskKey
	if req.NextPageToken != nil {
		id, err := strconv.ParseInt(string(req.NextPageToken), 10, 64)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		k := s.landed[id].GetTaskKey()
		after = &k
	}
	var out []persistence.Task
	var token []byte
	for _, id := range sortedKeys(s.timers) {
		t := s.timers[id]
		if v := t.GetVisibilityTimestamp(); v.Before(minTS) || !v.Before(maxTS) || (after != nil && !after.Less(t.GetTaskKey())) {
			continue
		}
		if len(out) == req.PageSize {
			token = []byte(strconv.FormatInt(out[len(out)-1].GetTaskID(), 10))
			break
		}
		out = append(out, t)
	}
	s.logf("read [%s,%s): %s", ts(minTS), ts(maxTS), describe(out))
	s.mu.Unlock()
	s.wait(opRead)
	return &persistence.GetHistoryTasksResponse{Tasks: out, NextPageToken: token}, nil
}

// rangeDelete has no range ID check, like production: the request has no range ID.
func (s *simStore) rangeDelete(req *persistence.RangeCompleteHistoryTaskRequest) (*persistence.RangeCompleteHistoryTaskResponse, error) {
	s.wait(opDelete)
	s.mu.Lock()
	defer s.mu.Unlock()
	minTS, maxTS := req.InclusiveMinTaskKey.GetScheduledTime(), req.ExclusiveMaxTaskKey.GetScheduledTime()
	var removed []int64
	for _, id := range sortedKeys(s.timers) {
		if v := s.timers[id].GetVisibilityTimestamp(); !v.Before(minTS) && v.Before(maxTS) {
			delete(s.timers, id)
			removed = append(removed, id)
		}
	}
	s.logf("range delete [%s,%s): removed %v", ts(minTS), ts(maxTS), removed)
	return &persistence.RangeCompleteHistoryTaskResponse{TasksCompleted: persistence.UnknownNumRowsAffected}, nil
}
