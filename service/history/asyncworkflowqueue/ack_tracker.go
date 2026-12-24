package asyncworkflowqueue

import (
	"fmt"
	"sort"
	"sync"

	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/messaging"
)

type ackEntry struct {
	id    int64
	acked bool
}

// ackTracker is a messaging.AckManager for sparse, strictly increasing ids. Message ids come
// from the shard task id counter and have large gaps, so the contiguous
// messaging.NewContinuousAckManager (which walks every integer between ack and read level)
// cannot be used. Work per ack is proportional to the number of tracked entries.
type ackTracker struct {
	logger log.Logger

	mu        sync.Mutex
	readLevel int64
	ackLevel  int64
	entries   []ackEntry // ordered by id, appended by ReadItem
	unacked   int64
}

func newAckTracker(logger log.Logger) messaging.AckManager {
	return &ackTracker{logger: logger, readLevel: -1, ackLevel: -1}
}

func (a *ackTracker) ReadItem(id int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.readLevel >= id {
		return fmt.Errorf("next item ID is less than or equal to current read level. itemID %d, readLevel %d", id, a.readLevel)
	}
	a.readLevel = id
	if a.ackLevel == -1 {
		// because of ordering, the first itemID is the minimum to ack
		a.ackLevel = id - 1
	}
	a.entries = append(a.entries, ackEntry{id: id})
	a.unacked++
	return nil
}

func (a *ackTracker) AckItem(id int64) int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	i := sort.Search(len(a.entries), func(i int) bool { return a.entries[i].id >= id })
	if i < len(a.entries) && a.entries[i].id == id && !a.entries[i].acked {
		a.entries[i].acked = true
		a.unacked--
	} else {
		a.logger.Warn("Duplicated completion for item", tag.TaskID(id))
	}

	n := 0
	for n < len(a.entries) && a.entries[n].acked {
		a.ackLevel = a.entries[n].id
		n++
	}
	if n > 0 {
		if n == len(a.entries) {
			a.entries = nil
		} else {
			a.entries = a.entries[n:]
		}
	}
	return a.ackLevel
}

func (a *ackTracker) GetReadLevel() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.readLevel
}

func (a *ackTracker) SetReadLevel(readLevel int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.readLevel = readLevel
}

func (a *ackTracker) GetAckLevel() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ackLevel
}

func (a *ackTracker) SetAckLevel(ackLevel int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if ackLevel > a.ackLevel {
		a.ackLevel = ackLevel
	}
	if ackLevel > a.readLevel {
		a.readLevel = ackLevel
	}
}

func (a *ackTracker) GetBacklogCount() int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.unacked
}
