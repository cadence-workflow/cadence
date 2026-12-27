package simulation

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sync"
	"time"
)

var (
	enabled = false

	// recordMu guards recording and recorded.
	recordMu  sync.Mutex
	recording bool
	recorded  []E
)

func init() {
	enabled = os.Getenv("HISTORY_LOG_EVENTS") == "true"
}

const (
	EventNameCreateHistoryTask  = "Create History Task"
	EventNameExecuteHistoryTask = "Execute History Task"

	// The events below build the shard ownership timeline that the simulation prints for a lost task.
	EventNameShardAcquired       = "Shard Acquired"
	EventNameShardClosed         = "Shard Closed"
	EventNameHistoryHostStopping = "History Host Stopping"
	EventNameHistoryHostStarted  = "History Host Started"
	EventNameChaosStarted        = "Chaos Started"
)

type E struct {
	ShardID    int
	DomainID   string
	WorkflowID string
	RunID      string

	EventTime time.Time

	// EventName describes the event. It is used to query events in simulations so don't change existing event names.
	EventName string
	Host      string
	Payload   map[string]any
}

func Enabled() bool {
	return enabled
}

// StartRecording makes LogEvents also keep the events in memory from now on, so a test that runs the history hosts
// in its own process can check them with RecordedEvents. It drops the events recorded before.
func StartRecording() {
	recordMu.Lock()
	defer recordMu.Unlock()
	recording = true
	recorded = nil
}

// RecordedEvents returns a copy of the events logged since StartRecording.
func RecordedEvents() []E {
	recordMu.Lock()
	defer recordMu.Unlock()
	return slices.Clone(recorded)
}

// record keeps e in memory if StartRecording was called.
func record(e E) {
	recordMu.Lock()
	defer recordMu.Unlock()
	if recording {
		recorded = append(recorded, e)
	}
}

func LogEvents(events ...E) {
	if !enabled {
		return
	}
	for _, e := range events {
		e.EventTime = time.Now()
		record(e)
		data, err := json.Marshal(e)
		if err != nil {
			fmt.Printf("failed to marshal event: %v", err)
		}

		fmt.Printf("History New Event: %s\n", data)
	}
}
