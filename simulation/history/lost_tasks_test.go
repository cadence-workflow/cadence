package history

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/service/history/simulation"
)

const (
	// lostTaskChaosMargin is how much earlier the lost task cutoff is after chaos.
	lostTaskChaosMargin = 2 * time.Minute
	// lostTaskTimelines is how many lost tasks the test prints a timeline for.
	lostTaskTimelines = 10
	// timelineTimeFormat prints the time of day only, because a simulation runs for minutes.
	timelineTimeFormat = "15:04:05.000"
)

// taskKey identifies a history task in the create and execute events.
type taskKey struct {
	// ShardID is the shard of the task.
	ShardID int
	// Category is the task category name, like "timer" or "transfer".
	Category string
	// TaskType is the task type within the category.
	TaskType int
	// TaskID is the task ID.
	TaskID int64
	// Scheduled is the scheduled time in UTC, so that keys of the same task compare equal.
	Scheduled time.Time
}

// lostTask is a task that was created, was due before the cutoff, and never ran.
type lostTask struct {
	// Created is the event that created the task.
	Created simulation.E
	// Due is when the task should have run: a timer at its scheduled time, any other task when it was created.
	Due time.Time
}

// eventTaskKey returns the key of the task in a create or execute event.
func eventTaskKey(e simulation.E) taskKey {
	category, _ := e.Payload["task_category"].(string)
	taskType, _ := e.Payload["task_type"].(int)
	key, _ := e.Payload["task_key"].(persistence.HistoryTaskKey)
	return taskKey{
		ShardID:   e.ShardID,
		Category:  category,
		TaskType:  taskType,
		TaskID:    key.GetTaskID(),
		Scheduled: key.GetScheduledTime().UTC(),
	}
}

// findLostTasks returns the tasks that were due before cutoff but have no execute event, in the order of creation.
func findLostTasks(events []simulation.E, cutoff time.Time) []lostTask {
	executed := make(map[taskKey]bool)
	for _, e := range events {
		if e.EventName == simulation.EventNameExecuteHistoryTask {
			executed[eventTaskKey(e)] = true
		}
	}
	var lost []lostTask
	for _, e := range events {
		if e.EventName != simulation.EventNameCreateHistoryTask {
			continue
		}
		key := eventTaskKey(e)
		due := e.EventTime
		if key.Category == persistence.HistoryTaskCategoryTimer.Name() {
			due = key.Scheduled
		}
		if !executed[key] && !due.After(cutoff) {
			lost = append(lost, lostTask{Created: e, Due: due})
		}
	}
	return lost
}

// lostTaskTimeline says who created a lost task, and lists the host stops and starts, the creation, and the
// ownership changes of its shard from a minute before the task was created until a minute after it was due.
// Times are UTC.
func lostTaskTimeline(events []simulation.E, t lostTask) string {
	key := eventTaskKey(t.Created)
	var b strings.Builder
	fmt.Fprintf(&b, "Shard %d, %s task %d, type %d, due %s\n",
		key.ShardID, key.Category, key.TaskID, key.TaskType, t.Due.UTC().Format(timelineTimeFormat))
	fmt.Fprintf(&b, "  created by %s on range %v, workflow %s\n", t.Created.Host, t.Created.Payload["range_id"], t.Created.WorkflowID)

	from := t.Created.EventTime.Add(-time.Minute)
	to := t.Due
	if t.Created.EventTime.After(to) {
		to = t.Created.EventTime
	}
	to = to.Add(time.Minute)
	for _, e := range events {
		var show bool
		switch e.EventName {
		case simulation.EventNameHistoryHostStopping, simulation.EventNameHistoryHostStarted:
			show = true
		case simulation.EventNameShardAcquired, simulation.EventNameShardClosed:
			show = e.ShardID == key.ShardID
		case simulation.EventNameCreateHistoryTask:
			show = e.ShardID == key.ShardID && eventTaskKey(e) == key
		}
		if !show || e.EventTime.Before(from) || e.EventTime.After(to) {
			continue
		}
		fmt.Fprintf(&b, "    %s %s %s", e.EventTime.UTC().Format(timelineTimeFormat), e.EventName, e.Host)
		if rangeID, ok := e.Payload["range_id"]; ok {
			fmt.Fprintf(&b, " range=%v", rangeID)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// taskEvent builds a create or execute event for a task, like the history hosts log them.
func taskEvent(name string, at time.Time, shardID int, category persistence.HistoryTaskCategory, key persistence.HistoryTaskKey) simulation.E {
	return simulation.E{
		EventName:  name,
		EventTime:  at,
		Host:       "host-a",
		ShardID:    shardID,
		WorkflowID: "wf",
		Payload: map[string]any{
			"task_category": category.Name(),
			"task_type":     2,
			"task_key":      key,
			"range_id":      int64(5),
		},
	}
}

func TestFindLostTasks(t *testing.T) {
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	timer := persistence.NewHistoryTaskKey(start.Add(10*time.Second), 7)
	transfer := persistence.NewImmediateTaskKey(8)
	createTimer := taskEvent(simulation.EventNameCreateHistoryTask, start, 1, persistence.HistoryTaskCategoryTimer, timer)
	createTransfer := taskEvent(simulation.EventNameCreateHistoryTask, start, 1, persistence.HistoryTaskCategoryTransfer, transfer)

	tests := []struct {
		name   string
		events []simulation.E
		cutoff time.Time
		want   []lostTask
	}{
		{
			name: "executed timer is not lost",
			events: []simulation.E{
				createTimer,
				// a different time zone, like a task read back from the database
				taskEvent(simulation.EventNameExecuteHistoryTask, start.Add(10*time.Second), 1, persistence.HistoryTaskCategoryTimer,
					persistence.NewHistoryTaskKey(timer.GetScheduledTime().In(time.FixedZone("x", 3600)), 7)),
			},
			cutoff: start.Add(time.Minute),
		},
		{
			name:   "timer due before the cutoff that never ran is lost",
			events: []simulation.E{createTimer},
			cutoff: start.Add(10 * time.Second),
			want:   []lostTask{{Created: createTimer, Due: timer.GetScheduledTime()}},
		},
		{
			name:   "timer due after the cutoff is not lost yet",
			events: []simulation.E{createTimer},
			cutoff: start.Add(9 * time.Second),
		},
		{
			name:   "transfer task is due when it is created",
			events: []simulation.E{createTransfer},
			cutoff: start,
			want:   []lostTask{{Created: createTransfer, Due: start}},
		},
		{
			name: "execute event of the same task ID on another shard does not count",
			events: []simulation.E{
				createTimer,
				taskEvent(simulation.EventNameExecuteHistoryTask, start.Add(10*time.Second), 2, persistence.HistoryTaskCategoryTimer, timer),
			},
			cutoff: start.Add(time.Minute),
			want:   []lostTask{{Created: createTimer, Due: timer.GetScheduledTime()}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, findLostTasks(tt.events, tt.cutoff))
		})
	}
}

func TestLostTaskTimeline(t *testing.T) {
	start := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	key := persistence.NewHistoryTaskKey(start.Add(10*time.Second), 7)
	created := taskEvent(simulation.EventNameCreateHistoryTask, start, 1, persistence.HistoryTaskCategoryTimer, key)
	events := []simulation.E{
		{EventName: simulation.EventNameShardAcquired, EventTime: start.Add(-2 * time.Minute), Host: "host-b", ShardID: 1, Payload: map[string]any{"range_id": int64(3)}},
		{EventName: simulation.EventNameShardAcquired, EventTime: start.Add(-time.Second), Host: "host-a", ShardID: 1, Payload: map[string]any{"range_id": int64(5)}},
		{EventName: simulation.EventNameShardAcquired, EventTime: start.Add(time.Second), Host: "host-c", ShardID: 2, Payload: map[string]any{"range_id": int64(9)}},
		created,
		taskEvent(simulation.EventNameCreateHistoryTask, start, 1, persistence.HistoryTaskCategoryTimer, persistence.NewHistoryTaskKey(start, 8)),
		{EventName: simulation.EventNameHistoryHostStopping, EventTime: start.Add(5 * time.Second), Host: "host-a"},
		{EventName: simulation.EventNameShardClosed, EventTime: start.Add(80 * time.Second), Host: "host-a", ShardID: 1},
	}
	want := `Shard 1, timer task 7, type 2, due 10:00:10.000
  created by host-a on range 5, workflow wf
    09:59:59.000 Shard Acquired host-a range=5
    10:00:00.000 Create History Task host-a range=5
    10:00:05.000 History Host Stopping host-a
`
	assert.Equal(t, want, lostTaskTimeline(events, lostTask{Created: created, Due: key.GetScheduledTime()}))
}
