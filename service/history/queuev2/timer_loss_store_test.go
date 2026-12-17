package queuev2

// The timer loss harness runs the real shard controller and shard context, the cached timer
// reader, the scheduled queue with queueBase (ack level save and range delete) and the virtual
// slices over a fake database. The clocks, the virtual queue manager and the engine are mocks. No
// production goroutine runs, so a test picks every interleaving. This file is the fake database.

import (
	"fmt"
	"sort"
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
