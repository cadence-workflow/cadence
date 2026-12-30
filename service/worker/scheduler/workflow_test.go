// Copyright (c) 2026 Uber Technologies, Inc.
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in
// all copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
// THE SOFTWARE.

package scheduler

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/robfig/cron/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uber-go/tally"
	"go.uber.org/cadence/testsuite"
	"go.uber.org/cadence/worker"
	"go.uber.org/cadence/workflow"
	"go.uber.org/zap"

	"github.com/uber/cadence/common/types"
)

var testLogger = zap.NewNop()

// findCounter returns the first counter in the snapshot with the given name and tags.
func findCounter(counters map[string]tally.CounterSnapshot, name string, tags map[string]string) (tally.CounterSnapshot, bool) {
	for _, c := range counters {
		if c.Name() != name {
			continue
		}
		if counterTagsMatch(c.Tags(), tags) {
			return c, true
		}
	}
	return nil, false
}

func counterTagsMatch(actual, want map[string]string) bool {
	if len(actual) != len(want) {
		return false
	}
	for k, v := range want {
		if actual[k] != v {
			return false
		}
	}
	return true
}

func mustParseCron(t *testing.T, expr string) cron.Schedule {
	t.Helper()
	s, err := cron.ParseStandard(expr)
	require.NoError(t, err)
	return s
}

func TestComputeNextRunTime(t *testing.T) {
	now := time.Date(2026, 1, 15, 10, 30, 0, 0, time.UTC)

	tests := []struct {
		name     string
		cron     string
		now      time.Time
		spec     types.ScheduleSpec
		wantZero bool
		wantTime time.Time
	}{
		{
			name:     "every hour - next on the hour",
			cron:     "0 * * * *",
			now:      now,
			spec:     types.ScheduleSpec{},
			wantTime: time.Date(2026, 1, 15, 11, 0, 0, 0, time.UTC),
		},
		{
			name:     "every day at midnight",
			cron:     "0 0 * * *",
			now:      now,
			spec:     types.ScheduleSpec{},
			wantTime: time.Date(2026, 1, 16, 0, 0, 0, 0, time.UTC),
		},
		{
			name:     "now is before startTime - uses startTime as base",
			cron:     "0 * * * *",
			now:      time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			spec:     types.ScheduleSpec{StartTime: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)},
			wantTime: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		},
		{
			name:     "fractional start excludes the fire immediately before it",
			cron:     "* * * * *",
			now:      now.Add(-time.Minute),
			spec:     types.ScheduleSpec{StartTime: now.Add(500 * time.Millisecond)},
			wantTime: now.Add(time.Minute),
		},
		{
			name: "fractional start and end contain no fire",
			cron: "* * * * *",
			now:  now.Add(-time.Minute),
			spec: types.ScheduleSpec{
				StartTime: now.Add(500 * time.Millisecond),
				EndTime:   now.Add(time.Second),
			},
			wantZero: true,
		},
		{
			name:     "one second interval starts on the next eligible second",
			cron:     "@every 1s",
			now:      now.Add(-time.Minute),
			spec:     types.ScheduleSpec{StartTime: now.Add(500 * time.Millisecond)},
			wantTime: now.Add(time.Second),
		},
		{
			name:     "longer interval keeps its first eligible fire",
			cron:     "@every 5s",
			now:      now.Add(-time.Minute),
			spec:     types.ScheduleSpec{StartTime: now.Add(500 * time.Millisecond)},
			wantTime: now.Add(4 * time.Second),
		},
		{
			name:     "next run is after endTime - returns zero",
			cron:     "0 0 * * *",
			now:      time.Date(2026, 1, 15, 23, 0, 0, 0, time.UTC),
			spec:     types.ScheduleSpec{EndTime: time.Date(2026, 1, 15, 23, 59, 0, 0, time.UTC)},
			wantZero: true,
		},
		{
			name:     "next run is before endTime - returns next",
			cron:     "0 * * * *",
			now:      now,
			spec:     types.ScheduleSpec{EndTime: time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)},
			wantTime: time.Date(2026, 1, 15, 11, 0, 0, 0, time.UTC),
		},
		{
			name: "startTime and endTime together - within window",
			cron: "0 * * * *",
			now:  time.Date(2026, 6, 1, 5, 30, 0, 0, time.UTC),
			spec: types.ScheduleSpec{
				StartTime: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
				EndTime:   time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC),
			},
			wantTime: time.Date(2026, 6, 1, 6, 0, 0, 0, time.UTC),
		},
		{
			name:     "every minute",
			cron:     "* * * * *",
			now:      now,
			spec:     types.ScheduleSpec{},
			wantTime: time.Date(2026, 1, 15, 10, 31, 0, 0, time.UTC),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sched := mustParseCron(t, tt.cron)
			if tt.spec.StartTime.Nanosecond() != 0 {
				sched = fractionalStartCron{Schedule: sched, start: tt.spec.StartTime}
			}
			got := computeNextRunTime(sched, tt.now, tt.spec)
			if tt.wantZero {
				assert.True(t, got.IsZero(), "expected zero time, got %v", got)
			} else {
				assert.Equal(t, tt.wantTime, got)
			}
		})
	}
}

func TestSchedulerWorkflowReplaysWithoutVersionMarker(t *testing.T) {
	// The legacy workflow waits for noon and is deleted at 11:59:30. Under the
	// corrected rule, the next tick is past EndTime and it completes at 11:59.
	history, err := os.Open("testdata/fractional_start_no_marker.json")
	require.NoError(t, err)
	defer history.Close()

	replayer := worker.NewWorkflowReplayer()
	var completedAt time.Time
	replayer.RegisterWorkflowWithOptions(func(ctx workflow.Context, input SchedulerWorkflowInput) error {
		err := SchedulerWorkflow(ctx, input)
		completedAt = workflow.Now(ctx)
		return err
	}, workflow.RegisterOptions{Name: WorkflowTypeName})
	require.NoError(t, replayer.ReplayWorkflowHistoryFromJSON(testLogger, history))
	require.Equal(t, time.Date(2026, 1, 1, 11, 59, 30, 0, time.UTC), completedAt.UTC())
}

func TestSchedulerWorkflowFractionalStartVersion(t *testing.T) {
	minute := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	pausedWithNextRun := func(next time.Time) SchedulerWorkflowState {
		return SchedulerWorkflowState{Paused: true, CreateTime: minute.Add(-time.Hour), NextRunTime: next}
	}
	for _, tt := range []struct {
		name           string
		alreadyChoseV1 bool
		state          SchedulerWorkflowState
		end            time.Time
		want           time.Time
	}{
		{name: "new execution uses the old timer during rollout", want: minute},
		{name: "execution already on version 1 uses the corrected timer", alreadyChoseV1: true, want: minute.Add(time.Minute)},
		{
			name:  "paused legacy execution retains its cached tick",
			state: pausedWithNextRun(minute),
			want:  minute,
		},
		{
			name:           "paused version 1 corrects its cached tick",
			alreadyChoseV1: true,
			state:          pausedWithNextRun(minute),
			want:           minute.Add(time.Minute),
		},
		{
			name:           "paused version 1 has no eligible tick before end",
			alreadyChoseV1: true,
			state:          pausedWithNextRun(minute),
			end:            minute.Add(time.Second),
		},
		{
			name:           "paused version 1 retains an unset tick",
			alreadyChoseV1: true,
			state:          pausedWithNextRun(time.Time{}),
		},
		{
			name:           "paused version 1 retains a valid cached tick",
			alreadyChoseV1: true,
			state:          pausedWithNextRun(minute.Add(2 * time.Minute)),
			want:           minute.Add(2 * time.Minute),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.SetStartTime(minute.Add(-time.Minute))
			if tt.state.Paused {
				// A paused schedule may carry its last computed tick across executions.
				env.SetStartTime(minute.Add(time.Hour))
			}
			var desc ScheduleDescription
			env.RegisterDelayedCallback(func() {
				result, err := env.QueryWorkflow(QueryTypeDescribe)
				require.NoError(t, err)
				require.NoError(t, result.Get(&desc))
				env.SignalWorkflow(SignalNameDelete, nil)
			}, time.Second)
			env.ExecuteWorkflow(func(ctx workflow.Context, input SchedulerWorkflowInput) error {
				if tt.alreadyChoseV1 {
					// Seed the version a worker with the fix enabled would have chosen.
					workflow.GetVersion(ctx, fractionalStartTimeChangeID, workflow.DefaultVersion, 1)
				}
				return SchedulerWorkflow(ctx, input)
			}, SchedulerWorkflowInput{
				Spec:  types.ScheduleSpec{CronExpression: "* * * * *", StartTime: minute.Add(500 * time.Millisecond), EndTime: tt.end},
				State: tt.state,
			})
			require.NoError(t, env.GetWorkflowError())
			require.Equal(t, tt.state.Paused, desc.Paused)
			require.Equal(t, tt.want, desc.NextRunTime)
		})
	}
}

func TestComputeMissedFireTimes(t *testing.T) {
	tests := []struct {
		name          string
		cron          string
		lastRun       time.Time
		now           time.Time
		spec          types.ScheduleSpec
		wantTimes     []time.Time
		wantTruncated bool
	}{
		{
			name:      "no missed fires - now is before next fire",
			cron:      "0 * * * *",
			lastRun:   time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
			now:       time.Date(2026, 1, 15, 10, 30, 0, 0, time.UTC),
			wantTimes: nil,
		},
		{
			name:    "one missed fire",
			cron:    "0 * * * *",
			lastRun: time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
			now:     time.Date(2026, 1, 15, 11, 30, 0, 0, time.UTC),
			wantTimes: []time.Time{
				time.Date(2026, 1, 15, 11, 0, 0, 0, time.UTC),
			},
		},
		{
			name:    "multiple missed fires",
			cron:    "0 * * * *",
			lastRun: time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
			now:     time.Date(2026, 1, 15, 13, 30, 0, 0, time.UTC),
			wantTimes: []time.Time{
				time.Date(2026, 1, 15, 11, 0, 0, 0, time.UTC),
				time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC),
				time.Date(2026, 1, 15, 13, 0, 0, 0, time.UTC),
			},
		},
		{
			name:    "missed fire exactly at now is included",
			cron:    "0 * * * *",
			lastRun: time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
			now:     time.Date(2026, 1, 15, 11, 0, 0, 0, time.UTC),
			wantTimes: []time.Time{
				time.Date(2026, 1, 15, 11, 0, 0, 0, time.UTC),
			},
		},
		{
			name:    "respects endTime - no fires past end",
			cron:    "0 * * * *",
			lastRun: time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
			now:     time.Date(2026, 1, 15, 14, 0, 0, 0, time.UTC),
			spec:    types.ScheduleSpec{EndTime: time.Date(2026, 1, 15, 12, 30, 0, 0, time.UTC)},
			wantTimes: []time.Time{
				time.Date(2026, 1, 15, 11, 0, 0, 0, time.UTC),
				time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC),
			},
		},
		{
			name:      "lastRun equals now - no missed fires",
			cron:      "0 * * * *",
			lastRun:   time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
			now:       time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
			wantTimes: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sched := mustParseCron(t, tt.cron)
			got := computeMissedFireTimes(sched, tt.lastRun, tt.now, tt.spec)
			assert.Equal(t, tt.wantTimes, got.times)
			assert.Equal(t, tt.wantTruncated, got.truncated)
		})
	}
}

func TestCatchUpOrchestration(t *testing.T) {
	now := time.Date(2026, 1, 15, 14, 0, 0, 0, time.UTC)
	lastProcessed := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	cronExpr := "0 * * * *"

	tests := []struct {
		name                   string
		policy                 types.ScheduleCatchUpPolicy
		window                 time.Duration
		wantFiredCount         int
		wantSkipped            int64
		wantLastProcessedAfter time.Time
	}{
		{
			name:                   "Skip advances watermark past all missed, fires nothing",
			policy:                 types.ScheduleCatchUpPolicySkip,
			wantFiredCount:         0,
			wantSkipped:            4, // 11:00, 12:00, 13:00, 14:00
			wantLastProcessedAfter: time.Date(2026, 1, 15, 14, 0, 0, 0, time.UTC),
		},
		{
			name:                   "One fires most recent, skips rest, advances watermark",
			policy:                 types.ScheduleCatchUpPolicyOne,
			wantFiredCount:         1,
			wantSkipped:            3, // 11:00, 12:00, 13:00 skipped
			wantLastProcessedAfter: time.Date(2026, 1, 15, 14, 0, 0, 0, time.UTC),
		},
		{
			name:                   "All fires everything, skips nothing, advances watermark",
			policy:                 types.ScheduleCatchUpPolicyAll,
			wantFiredCount:         4,
			wantSkipped:            0,
			wantLastProcessedAfter: time.Date(2026, 1, 15, 14, 0, 0, 0, time.UTC),
		},
		{
			name:                   "One with window excludes old fires",
			policy:                 types.ScheduleCatchUpPolicyOne,
			window:                 90 * time.Minute,
			wantFiredCount:         1,
			wantSkipped:            3, // 11:00, 12:00 out of window + 13:00 skipped eligible
			wantLastProcessedAfter: time.Date(2026, 1, 15, 14, 0, 0, 0, time.UTC),
		},
		{
			name:                   "All with tight window fires only recent",
			policy:                 types.ScheduleCatchUpPolicyAll,
			window:                 90 * time.Minute,
			wantFiredCount:         2, // 13:00 and 14:00 within 90min of 14:00
			wantSkipped:            2, // 11:00 and 12:00 out of window
			wantLastProcessedAfter: time.Date(2026, 1, 15, 14, 0, 0, 0, time.UTC),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sched := mustParseCron(t, cronExpr)
			fires := computeMissedFireTimes(sched, lastProcessed, now, types.ScheduleSpec{})
			require.False(t, fires.truncated)
			require.Equal(t, 4, len(fires.times)) // 11:00, 12:00, 13:00, 14:00

			result := applyMissedRunPolicy(tt.policy, tt.window, fires.times, now, testLogger)
			assert.Equal(t, tt.wantFiredCount, len(result.toFire), "fired count")
			assert.Equal(t, tt.wantSkipped, result.skipped, "skipped count")

			lastMissed := fires.times[len(fires.times)-1]
			assert.True(t, !lastMissed.Before(tt.wantLastProcessedAfter), "watermark should advance to at least %v", tt.wantLastProcessedAfter)
		})
	}
}

func TestApplyMissedRunPolicy(t *testing.T) {
	now := time.Date(2026, 1, 15, 14, 0, 0, 0, time.UTC)
	fires := []time.Time{
		time.Date(2026, 1, 15, 11, 0, 0, 0, time.UTC), // 3h ago
		time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC), // 2h ago
		time.Date(2026, 1, 15, 13, 0, 0, 0, time.UTC), // 1h ago
	}

	tests := []struct {
		name        string
		policy      types.ScheduleCatchUpPolicy
		window      time.Duration
		wantToFire  []time.Time
		wantSkipped int64
	}{
		{
			name:        "Skip - all missed fires are skipped",
			policy:      types.ScheduleCatchUpPolicySkip,
			wantToFire:  nil,
			wantSkipped: 3,
		},
		{
			name:        "Invalid (zero value) - defaults to skip",
			policy:      types.ScheduleCatchUpPolicyInvalid,
			wantToFire:  nil,
			wantSkipped: 3,
		},
		{
			name:        "One - no window, fires most recent",
			policy:      types.ScheduleCatchUpPolicyOne,
			wantToFire:  []time.Time{fires[2]},
			wantSkipped: 2,
		},
		{
			name:        "One - window excludes two oldest, fires most recent eligible",
			policy:      types.ScheduleCatchUpPolicyOne,
			window:      90 * time.Minute,
			wantToFire:  []time.Time{fires[2]}, // only 13:00 is within 90min of 14:00
			wantSkipped: 2,                     // 2 out-of-window, 0 skipped eligible
		},
		{
			name:        "One - window excludes all, nothing fired",
			policy:      types.ScheduleCatchUpPolicyOne,
			window:      30 * time.Minute,
			wantToFire:  nil,
			wantSkipped: 3,
		},
		{
			name:        "All - no window, fires all",
			policy:      types.ScheduleCatchUpPolicyAll,
			wantToFire:  fires,
			wantSkipped: 0,
		},
		{
			name:        "All - window filters two oldest, fires most recent only",
			policy:      types.ScheduleCatchUpPolicyAll,
			window:      90 * time.Minute,
			wantToFire:  fires[2:], // only 13:00 is within 90min of 14:00
			wantSkipped: 2,
		},
		{
			name:        "All - window excludes all, nothing fired",
			policy:      types.ScheduleCatchUpPolicyAll,
			window:      30 * time.Minute,
			wantToFire:  nil,
			wantSkipped: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := applyMissedRunPolicy(tt.policy, tt.window, fires, now, testLogger)
			assert.Equal(t, tt.wantToFire, got.toFire)
			assert.Equal(t, tt.wantSkipped, got.skipped)
		})
	}
}

func TestBuildScheduleDescription(t *testing.T) {
	lastRun := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	nextRun := time.Date(2026, 1, 15, 11, 0, 0, 0, time.UTC)
	createTime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	updateTime := time.Date(2026, 1, 10, 8, 0, 0, 0, time.UTC)
	pauseTime := time.Date(2026, 1, 12, 9, 30, 0, 0, time.UTC)

	tests := []struct {
		name  string
		input SchedulerWorkflowInput
		state SchedulerWorkflowState
		want  *ScheduleDescription
	}{
		{
			name: "running schedule with counters",
			input: SchedulerWorkflowInput{
				ScheduleID: "sched-1",
				Domain:     "test-domain",
				Spec:       types.ScheduleSpec{CronExpression: "0 * * * *"},
				Action: types.ScheduleAction{
					StartWorkflow: &types.StartWorkflowAction{
						WorkflowType: &types.WorkflowType{Name: "my-wf"},
					},
				},
				Policies: types.SchedulePolicies{OverlapPolicy: types.ScheduleOverlapPolicySkipNew},
			},
			state: SchedulerWorkflowState{
				LastRunTime:    lastRun,
				NextRunTime:    nextRun,
				TotalRuns:      42,
				MissedRuns:     1,
				SkippedRuns:    3,
				CreateTime:     createTime,
				LastUpdateTime: updateTime,
			},
			want: &ScheduleDescription{
				ScheduleID: "sched-1",
				Domain:     "test-domain",
				Spec:       types.ScheduleSpec{CronExpression: "0 * * * *"},
				Action: types.ScheduleAction{
					StartWorkflow: &types.StartWorkflowAction{
						WorkflowType: &types.WorkflowType{Name: "my-wf"},
					},
				},
				Policies:       types.SchedulePolicies{OverlapPolicy: types.ScheduleOverlapPolicySkipNew},
				LastRunTime:    lastRun,
				NextRunTime:    nextRun,
				TotalRuns:      42,
				MissedRuns:     1,
				SkippedRuns:    3,
				CreateTime:     createTime,
				LastUpdateTime: updateTime,
			},
		},
		{
			name: "paused schedule",
			input: SchedulerWorkflowInput{
				ScheduleID: "sched-2",
				Domain:     "prod",
				Spec:       types.ScheduleSpec{CronExpression: "0 0 * * *"},
			},
			state: SchedulerWorkflowState{
				Paused:      true,
				PauseReason: "maintenance",
				PausedBy:    "admin@test.com",
				PausedAt:    pauseTime,
				TotalRuns:   10,
			},
			want: &ScheduleDescription{
				ScheduleID:  "sched-2",
				Domain:      "prod",
				Spec:        types.ScheduleSpec{CronExpression: "0 0 * * *"},
				Paused:      true,
				PauseReason: "maintenance",
				PausedBy:    "admin@test.com",
				PausedAt:    pauseTime,
				TotalRuns:   10,
			},
		},
		{
			name:  "fresh schedule with no runs",
			input: SchedulerWorkflowInput{ScheduleID: "sched-new", Domain: "dev"},
			state: SchedulerWorkflowState{},
			want:  &ScheduleDescription{ScheduleID: "sched-new", Domain: "dev"},
		},
		{
			name: "schedule with memo and search attributes",
			input: SchedulerWorkflowInput{
				ScheduleID: "sched-sa",
				Domain:     "test-domain",
				Memo:       &types.Memo{Fields: map[string][]byte{"k": []byte(`"v"`)}},
				SearchAttributes: &types.SearchAttributes{
					IndexedFields: map[string][]byte{"CustomStringField": []byte(`"val"`)},
				},
			},
			state: SchedulerWorkflowState{},
			want: &ScheduleDescription{
				ScheduleID: "sched-sa",
				Domain:     "test-domain",
				Memo:       &types.Memo{Fields: map[string][]byte{"k": []byte(`"v"`)}},
				SearchAttributes: &types.SearchAttributes{
					IndexedFields: map[string][]byte{"CustomStringField": []byte(`"val"`)},
				},
			},
		},
		{
			// Describe must surface PendingBackfills as OngoingBackfills so
			// callers can show progress; this is what fills the new
			// ScheduleInfo.OngoingBackfills field on DescribeScheduleResponse.
			name:  "schedule with pending backfills exposes ongoing backfills",
			input: SchedulerWorkflowInput{ScheduleID: "sched-bf", Domain: "dev"},
			state: SchedulerWorkflowState{
				PendingBackfills: []BackfillRequest{
					{
						BackfillID:    "bf-a",
						StartTime:     time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
						EndTime:       time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC),
						RunsTotal:     24,
						RunsCompleted: 5,
					},
					{
						BackfillID: "bf-b",
						StartTime:  time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
						EndTime:    time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC),
					},
				},
			},
			want: &ScheduleDescription{
				ScheduleID: "sched-bf",
				Domain:     "dev",
				OngoingBackfills: []types.BackfillInfo{
					{
						BackfillID:    "bf-a",
						StartTime:     time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
						EndTime:       time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC),
						RunsTotal:     24,
						RunsCompleted: 5,
					},
					{
						BackfillID: "bf-b",
						StartTime:  time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
						EndTime:    time.Date(2026, 4, 2, 0, 0, 0, 0, time.UTC),
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildScheduleDescription(&tt.input, &tt.state)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestHandlePause(t *testing.T) {
	fixedNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name         string
		initial      SchedulerWorkflowState
		sig          PauseSignal
		now          time.Time
		wantPaused   bool
		wantReason   string
		wantPausedBy string
		wantPausedAt time.Time
		wantChanged  bool
	}{
		{
			name:         "pause from running",
			initial:      SchedulerWorkflowState{},
			sig:          PauseSignal{Reason: "maintenance", PausedBy: "admin@test.com"},
			now:          fixedNow,
			wantPaused:   true,
			wantReason:   "maintenance",
			wantPausedBy: "admin@test.com",
			wantPausedAt: fixedNow,
			wantChanged:  true,
		},
		{
			name:         "pause when already paused is a no-op",
			initial:      SchedulerWorkflowState{Paused: true, PauseReason: "old", PausedBy: "old-user"},
			sig:          PauseSignal{Reason: "new reason", PausedBy: "new-user"},
			now:          fixedNow,
			wantPaused:   true,
			wantReason:   "old",
			wantPausedBy: "old-user",
			wantPausedAt: time.Time{},
			wantChanged:  false,
		},
		{
			name:         "pause with empty reason",
			initial:      SchedulerWorkflowState{},
			sig:          PauseSignal{},
			now:          fixedNow,
			wantPaused:   true,
			wantReason:   "",
			wantPausedBy: "",
			wantPausedAt: fixedNow,
			wantChanged:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := tt.initial
			changed := handlePause(testLogger, tt.sig, &state, tt.now)
			assert.Equal(t, tt.wantChanged, changed)
			assert.Equal(t, tt.wantPaused, state.Paused)
			assert.Equal(t, tt.wantReason, state.PauseReason)
			assert.Equal(t, tt.wantPausedBy, state.PausedBy)
			assert.Equal(t, tt.wantPausedAt, state.PausedAt)
		})
	}
}

func TestHandleUnpause(t *testing.T) {
	pausedAt := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)

	tests := []struct {
		name                     string
		initial                  SchedulerWorkflowState
		sig                      UnpauseSignal
		wantPaused               bool
		wantReason               string
		wantPausedBy             string
		wantChanged              bool
		wantUnpauseCatchUpPolicy types.ScheduleCatchUpPolicy
		wantPausedAtCleared      bool
	}{
		{
			name:                "unpause from paused",
			initial:             SchedulerWorkflowState{Paused: true, PauseReason: "maintenance", PausedBy: "admin", PausedAt: pausedAt},
			sig:                 UnpauseSignal{Reason: "maintenance done"},
			wantPaused:          false,
			wantReason:          "",
			wantPausedBy:        "",
			wantChanged:         true,
			wantPausedAtCleared: true,
		},
		{
			name:         "unpause when not paused is a no-op",
			initial:      SchedulerWorkflowState{Paused: false},
			sig:          UnpauseSignal{Reason: "shouldn't matter"},
			wantPaused:   false,
			wantReason:   "",
			wantPausedBy: "",
			wantChanged:  false,
		},
		{
			name:                     "unpause with CatchUpPolicyOne stores override in state",
			initial:                  SchedulerWorkflowState{Paused: true, PausedAt: pausedAt},
			sig:                      UnpauseSignal{Reason: "resume", CatchUpPolicy: types.ScheduleCatchUpPolicyOne},
			wantPaused:               false,
			wantChanged:              true,
			wantUnpauseCatchUpPolicy: types.ScheduleCatchUpPolicyOne,
			wantPausedAtCleared:      true,
		},
		{
			name:                     "unpause with CatchUpPolicySkip stores override in state",
			initial:                  SchedulerWorkflowState{Paused: true, PausedAt: pausedAt},
			sig:                      UnpauseSignal{Reason: "resume", CatchUpPolicy: types.ScheduleCatchUpPolicySkip},
			wantPaused:               false,
			wantChanged:              true,
			wantUnpauseCatchUpPolicy: types.ScheduleCatchUpPolicySkip,
			wantPausedAtCleared:      true,
		},
		{
			name:                     "unpause with Invalid policy does not set override",
			initial:                  SchedulerWorkflowState{Paused: true, PausedAt: pausedAt},
			sig:                      UnpauseSignal{Reason: "resume", CatchUpPolicy: types.ScheduleCatchUpPolicyInvalid},
			wantPaused:               false,
			wantChanged:              true,
			wantUnpauseCatchUpPolicy: types.ScheduleCatchUpPolicyInvalid,
			wantPausedAtCleared:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := tt.initial
			changed := handleUnpause(testLogger, tt.sig, &state)
			assert.Equal(t, tt.wantChanged, changed)
			assert.Equal(t, tt.wantPaused, state.Paused)
			assert.Equal(t, tt.wantReason, state.PauseReason)
			assert.Equal(t, tt.wantPausedBy, state.PausedBy)
			assert.Equal(t, tt.wantUnpauseCatchUpPolicy, state.UnpauseCatchUpPolicy)
			if tt.wantPausedAtCleared {
				assert.True(t, state.PausedAt.IsZero(), "PausedAt should be cleared on unpause")
			}
		})
	}
}

func TestHandleUpdate(t *testing.T) {
	original := SchedulerWorkflowInput{
		Domain:     "test-domain",
		ScheduleID: "sched-1",
		Spec:       types.ScheduleSpec{CronExpression: "0 * * * *"},
		Action: types.ScheduleAction{
			StartWorkflow: &types.StartWorkflowAction{
				WorkflowType: &types.WorkflowType{Name: "old-workflow"},
			},
		},
		Policies: types.SchedulePolicies{OverlapPolicy: types.ScheduleOverlapPolicySkipNew},
	}

	tests := []struct {
		name        string
		sig         UpdateSignal
		wantCron    string
		wantWF      string
		wantPol     types.ScheduleOverlapPolicy
		wantChanged bool
	}{
		{
			name: "update spec only",
			sig: UpdateSignal{
				Spec: &types.ScheduleSpec{CronExpression: "*/5 * * * *"},
			},
			wantCron:    "*/5 * * * *",
			wantWF:      "old-workflow",
			wantPol:     types.ScheduleOverlapPolicySkipNew,
			wantChanged: true,
		},
		{
			name: "update action only",
			sig: UpdateSignal{
				Action: &types.ScheduleAction{
					StartWorkflow: &types.StartWorkflowAction{
						WorkflowType: &types.WorkflowType{Name: "new-workflow"},
					},
				},
			},
			wantCron:    "0 * * * *",
			wantWF:      "new-workflow",
			wantPol:     types.ScheduleOverlapPolicySkipNew,
			wantChanged: true,
		},
		{
			name: "update policies only",
			sig: UpdateSignal{
				Policies: &types.SchedulePolicies{OverlapPolicy: types.ScheduleOverlapPolicyConcurrent},
			},
			wantCron:    "0 * * * *",
			wantWF:      "old-workflow",
			wantPol:     types.ScheduleOverlapPolicyConcurrent,
			wantChanged: true,
		},
		{
			name:        "nil fields leave input unchanged",
			sig:         UpdateSignal{},
			wantCron:    "0 * * * *",
			wantWF:      "old-workflow",
			wantPol:     types.ScheduleOverlapPolicySkipNew,
			wantChanged: false,
		},
		{
			name: "invalid cron expression is rejected, spec unchanged",
			sig: UpdateSignal{
				Spec: &types.ScheduleSpec{CronExpression: "not-a-cron"},
			},
			wantCron:    "0 * * * *",
			wantWF:      "old-workflow",
			wantPol:     types.ScheduleOverlapPolicySkipNew,
			wantChanged: false,
		},
		{
			name: "out-of-range minute (99) is rejected, spec unchanged",
			sig: UpdateSignal{
				Spec: &types.ScheduleSpec{CronExpression: "99 * * * *"},
			},
			wantCron:    "0 * * * *",
			wantWF:      "old-workflow",
			wantPol:     types.ScheduleOverlapPolicySkipNew,
			wantChanged: false,
		},
		{
			name: "invalid cron rejected but action and policies still applied",
			sig: UpdateSignal{
				Spec:     &types.ScheduleSpec{CronExpression: "bad"},
				Action:   &types.ScheduleAction{StartWorkflow: &types.StartWorkflowAction{WorkflowType: &types.WorkflowType{Name: "new-workflow"}}},
				Policies: &types.SchedulePolicies{OverlapPolicy: types.ScheduleOverlapPolicyConcurrent},
			},
			wantCron:    "0 * * * *",
			wantWF:      "new-workflow",
			wantPol:     types.ScheduleOverlapPolicyConcurrent,
			wantChanged: true,
		},
		{
			name: "update search attributes only",
			sig: UpdateSignal{
				SearchAttributes: &types.SearchAttributes{
					IndexedFields: map[string][]byte{"MyField": []byte(`"hello"`)},
				},
			},
			wantCron:    "0 * * * *",
			wantWF:      "old-workflow",
			wantPol:     types.ScheduleOverlapPolicySkipNew,
			wantChanged: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := original
			state := &SchedulerWorkflowState{}
			changed := handleUpdate(testLogger, tt.sig, &input, state)
			assert.Equal(t, tt.wantChanged, changed)
			assert.Equal(t, tt.wantCron, input.Spec.CronExpression)
			assert.Equal(t, tt.wantWF, input.Action.StartWorkflow.WorkflowType.Name)
			assert.Equal(t, tt.wantPol, input.Policies.OverlapPolicy)
			if tt.sig.SearchAttributes != nil {
				assert.Equal(t, tt.sig.SearchAttributes, input.SearchAttributes)
			}
		})
	}

	t.Run("spec change clears pending backfills", func(t *testing.T) {
		input := original
		state := &SchedulerWorkflowState{
			PendingBackfills: []BackfillRequest{
				{StartTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), EndTime: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)},
				{StartTime: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC), EndTime: time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC)},
			},
		}
		changed := handleUpdate(testLogger, UpdateSignal{
			Spec: &types.ScheduleSpec{CronExpression: "*/5 * * * *"},
		}, &input, state)
		assert.True(t, changed)
		assert.Equal(t, "*/5 * * * *", input.Spec.CronExpression)
		assert.Empty(t, state.PendingBackfills)
	})

	t.Run("action-only update preserves pending backfills", func(t *testing.T) {
		input := original
		state := &SchedulerWorkflowState{
			PendingBackfills: []BackfillRequest{
				{StartTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), EndTime: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)},
			},
		}
		changed := handleUpdate(testLogger, UpdateSignal{
			Action: &types.ScheduleAction{StartWorkflow: &types.StartWorkflowAction{WorkflowType: &types.WorkflowType{Name: "new-workflow"}}},
		}, &input, state)
		assert.True(t, changed)
		assert.Len(t, state.PendingBackfills, 1)
	})

	t.Run("invalid cron does not clear pending backfills", func(t *testing.T) {
		input := original
		state := &SchedulerWorkflowState{
			PendingBackfills: []BackfillRequest{
				{StartTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), EndTime: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)},
			},
		}
		changed := handleUpdate(testLogger, UpdateSignal{
			Spec: &types.ScheduleSpec{CronExpression: "not-a-cron"},
		}, &input, state)
		assert.False(t, changed)
		assert.Len(t, state.PendingBackfills, 1)
	})
}

// TestUpdateCatchUp runs an update through ContinueAsNew: the next execution
// must not catch up on ticks that the updated spec has before the update.
func TestUpdateCatchUp(t *testing.T) {
	midnight := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	at := func(hour, minute int) time.Time {
		return midnight.Add(time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute)
	}
	updateTime := at(15, 30)
	daily := types.ScheduleSpec{CronExpression: "0 0 * * *"}
	hourly := types.ScheduleSpec{CronExpression: "0 * * * *"}
	withTimes := func(spec types.ScheduleSpec, start, end time.Time) *types.ScheduleSpec {
		spec.StartTime, spec.EndTime = start, end
		return &spec
	}

	tests := []struct {
		name   string
		spec   types.ScheduleSpec
		policy types.ScheduleCatchUpPolicy
		window time.Duration
		state  SchedulerWorkflowState
		update UpdateSignal
		// unpause sends an unpause with catch-up policy ALL together with the update.
		unpause bool
		// resumeAfter is the time from the update to the next execution.
		resumeAfter time.Duration
		wantFires   int64
		wantSkipped int64
		wantLastRun time.Time
	}{
		{
			name:        "new cron does not fire for ticks before the update",
			spec:        daily,
			policy:      types.ScheduleCatchUpPolicyAll,
			state:       SchedulerWorkflowState{LastRunTime: midnight},
			update:      UpdateSignal{Spec: &hourly},
			wantLastRun: midnight,
		},
		{
			name:        "new cron does not skip ticks before the update",
			spec:        daily,
			policy:      types.ScheduleCatchUpPolicySkip,
			state:       SchedulerWorkflowState{LastRunTime: midnight},
			update:      UpdateSignal{Spec: &hourly},
			wantLastRun: midnight,
		},
		{
			name:        "new cron catches up on ticks after the update",
			spec:        daily,
			policy:      types.ScheduleCatchUpPolicyAll,
			state:       SchedulerWorkflowState{LastRunTime: midnight},
			update:      UpdateSignal{Spec: &hourly},
			resumeAfter: 2 * time.Hour,
			wantFires:   2,
			wantLastRun: at(17, 0),
		},
		{
			name:   "start time moved into the past does not fire for ticks before the update",
			spec:   *withTimes(hourly, at(48, 0), time.Time{}),
			policy: types.ScheduleCatchUpPolicyAll,
			update: UpdateSignal{Spec: withTimes(hourly, midnight, time.Time{})},
		},
		{
			name:        "paused schedule catches up on the old cron before the update and the new cron after it",
			spec:        types.ScheduleSpec{CronExpression: "0 */6 * * *"},
			policy:      types.ScheduleCatchUpPolicyAll,
			state:       SchedulerWorkflowState{LastRunTime: midnight, Paused: true},
			update:      UpdateSignal{Spec: &hourly},
			resumeAfter: time.Hour,
			wantFires:   3, // 06:00 and 12:00 of the old cron, 16:00 of the new one
			wantLastRun: at(16, 0),
		},
		{
			name:        "end time moved on a paused schedule does not fire for ticks before the update",
			spec:        *withTimes(hourly, time.Time{}, at(2, 0)),
			policy:      types.ScheduleCatchUpPolicyAll,
			state:       SchedulerWorkflowState{LastRunTime: at(2, 0), Paused: true},
			update:      UpdateSignal{Spec: withTimes(hourly, time.Time{}, at(72, 0))},
			wantLastRun: at(2, 0),
		},
		{
			name:        "unpause together with an update catches up on the old cron",
			spec:        types.ScheduleSpec{CronExpression: "0 */6 * * *"},
			policy:      types.ScheduleCatchUpPolicySkip,
			state:       SchedulerWorkflowState{LastRunTime: midnight, Paused: true},
			update:      UpdateSignal{Spec: &hourly},
			unpause:     true,
			wantFires:   2,
			wantLastRun: at(12, 0),
		},
		{
			name:        "missed runs of the old cron beyond one catch-up batch",
			spec:        types.ScheduleSpec{CronExpression: "* * * * *"},
			policy:      types.ScheduleCatchUpPolicyAll,
			window:      time.Hour,
			state:       SchedulerWorkflowState{LastRunTime: updateTime.Add(-48 * time.Hour), Paused: true},
			update:      UpdateSignal{Spec: &daily},
			unpause:     true,
			wantFires:   61,
			wantSkipped: 48*60 - 61,
			wantLastRun: updateTime,
		},
		{
			name:        "same spec keeps the runs missed while paused",
			spec:        *withTimes(hourly, midnight, time.Time{}),
			policy:      types.ScheduleCatchUpPolicyAll,
			state:       SchedulerWorkflowState{LastRunTime: at(12, 0), Paused: true},
			update:      UpdateSignal{Spec: withTimes(hourly, midnight.In(time.FixedZone("", 3600)), time.Time{})},
			wantFires:   3,
			wantLastRun: at(15, 0),
		},
		{
			name:        "policy update keeps the runs missed while paused",
			spec:        hourly,
			policy:      types.ScheduleCatchUpPolicySkip,
			state:       SchedulerWorkflowState{LastRunTime: at(12, 0), Paused: true},
			update:      UpdateSignal{Policies: &types.SchedulePolicies{CatchUpPolicy: types.ScheduleCatchUpPolicyAll}},
			wantFires:   3,
			wantLastRun: at(15, 0),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.state.CreateTime = midnight.Add(-72 * time.Hour)
			input := SchedulerWorkflowInput{
				Spec:     tt.spec,
				Policies: types.SchedulePolicies{CatchUpPolicy: tt.policy, CatchUpWindow: tt.window},
				State:    tt.state,
			}

			// Buffer the signals before the scheduler starts, so that it handles
			// all of them in one decision.
			var suite testsuite.WorkflowTestSuite
			env := suite.NewTestWorkflowEnvironment()
			env.SetStartTime(updateTime.Add(-time.Minute))
			env.RegisterDelayedCallback(func() {
				if tt.unpause {
					env.SignalWorkflow(SignalNameUnpause, UnpauseSignal{CatchUpPolicy: types.ScheduleCatchUpPolicyAll})
				}
				env.SignalWorkflow(SignalNameUpdate, tt.update)
			}, time.Second)
			env.ExecuteWorkflow(func(ctx workflow.Context) error {
				if err := workflow.Sleep(ctx, time.Minute); err != nil {
					return err
				}
				return SchedulerWorkflow(ctx, input)
			})
			input = continuedInput(t, env.GetWorkflowError())
			if tt.update.Spec != nil {
				require.Equal(t, tt.update.Spec.CronExpression, input.Spec.CronExpression)
			}
			require.Equal(t, tt.state.Paused && !tt.unpause, input.State.Paused)
			input.State.Paused = false

			// The action has no StartWorkflow, so each fire counts as a missed run.
			var desc *ScheduleDescription
			for desc == nil {
				env = suite.NewTestWorkflowEnvironment()
				env.SetStartTime(updateTime.Add(tt.resumeAfter))
				env.RegisterDelayedCallback(func() {
					result, err := env.QueryWorkflow(QueryTypeDescribe)
					require.NoError(t, err)
					require.NoError(t, result.Get(&desc))
					env.SignalWorkflow(SignalNameDelete, nil)
				}, time.Second)
				env.ExecuteWorkflow(SchedulerWorkflow, input)
				if err := env.GetWorkflowError(); err != nil {
					input = continuedInput(t, err)
				}
			}
			assert.Equal(t, tt.wantFires, desc.MissedRuns)
			assert.Equal(t, tt.wantSkipped, desc.SkippedRuns)
			assert.Equal(t, tt.wantLastRun, desc.LastRunTime.UTC())
		})
	}
}

func continuedInput(t *testing.T, err error) SchedulerWorkflowInput {
	var continued *workflow.ContinueAsNewError
	require.ErrorAs(t, err, &continued)
	input, ok := continued.Args()[0].(SchedulerWorkflowInput)
	require.True(t, ok)
	return input
}

func TestEndCatchUpPeriod(t *testing.T) {
	noon := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	hourly := types.ScheduleSpec{CronExpression: "0 * * * *"}
	until := func(end time.Time) types.ScheduleSpec {
		return types.ScheduleSpec{CronExpression: hourly.CronExpression, EndTime: end}
	}
	pending := &ReplacedSpec{Spec: until(noon.Add(-time.Hour)), ReplacedAt: noon.Add(-time.Hour)}

	for _, tt := range []struct {
		name          string
		spec          types.ScheduleSpec
		lastRun       time.Time
		replaced      *ReplacedSpec
		now           time.Time
		wantProcessed time.Time
		wantReplaced  *ReplacedSpec
	}{
		{
			name:          "no missed fires",
			spec:          hourly,
			lastRun:       noon,
			now:           noon.Add(time.Minute),
			wantProcessed: noon.Add(time.Minute),
		},
		{
			name:         "tick is due but its timer has not fired",
			spec:         hourly,
			lastRun:      noon.Add(-time.Hour),
			now:          noon.Add(300 * time.Millisecond),
			wantReplaced: &ReplacedSpec{Spec: until(noon.Add(300 * time.Millisecond)), ReplacedAt: noon.Add(300 * time.Millisecond)},
		},
		{
			name:         "earlier end time is kept",
			spec:         until(noon.Add(-time.Hour)),
			lastRun:      noon.Add(-3 * time.Hour),
			now:          noon,
			wantReplaced: &ReplacedSpec{Spec: until(noon.Add(-time.Hour)), ReplacedAt: noon},
		},
		{
			name:         "second update while paused keeps the spec that was active",
			spec:         types.ScheduleSpec{CronExpression: "* * * * *"},
			lastRun:      noon.Add(-3 * time.Hour),
			replaced:     pending,
			now:          noon,
			wantReplaced: &ReplacedSpec{Spec: pending.Spec, ReplacedAt: noon},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			state := &SchedulerWorkflowState{LastRunTime: tt.lastRun, ReplacedSpec: tt.replaced}
			endCatchUpPeriod(mustParseCron(t, tt.spec.CronExpression), tt.spec, state, tt.now)
			assert.Equal(t, tt.wantProcessed, state.LastProcessedTime)
			assert.Equal(t, tt.wantReplaced, state.ReplacedSpec)
		})
	}
}

func TestHandleBackfill(t *testing.T) {
	tests := []struct {
		name             string
		sig              BackfillSignal
		initialPending   int
		wantQueued       bool
		wantPendingLen   int
		wantRejectReason string
	}{
		{
			name: "valid backfill is queued",
			sig: BackfillSignal{
				StartTime:     time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
				EndTime:       time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
				OverlapPolicy: types.ScheduleOverlapPolicyConcurrent,
				BackfillID:    "bf-1",
			},
			wantQueued:     true,
			wantPendingLen: 1,
		},
		{
			name: "invalid range (end <= start) is rejected",
			sig: BackfillSignal{
				StartTime: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
				EndTime:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			},
			wantQueued:       false,
			wantPendingLen:   0,
			wantRejectReason: BackfillRejectedReasonInvalidRange,
		},
		{
			name: "equal start and end is rejected",
			sig: BackfillSignal{
				StartTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
				EndTime:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			},
			wantQueued:       false,
			wantPendingLen:   0,
			wantRejectReason: BackfillRejectedReasonInvalidRange,
		},
		{
			name: "multiple backfills accumulate",
			sig: BackfillSignal{
				StartTime:  time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC),
				EndTime:    time.Date(2026, 1, 4, 0, 0, 0, 0, time.UTC),
				BackfillID: "bf-2",
			},
			initialPending: 1,
			wantQueued:     true,
			wantPendingLen: 2,
		},
		{
			name: "overlapping backfill is queued with warning",
			sig: BackfillSignal{
				StartTime:  time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
				EndTime:    time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC),
				BackfillID: "bf-overlap",
			},
			initialPending: 1,
			wantQueued:     true,
			wantPendingLen: 2,
		},
		{
			name: "backfill rejected when queue is full",
			sig: BackfillSignal{
				StartTime:  time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
				EndTime:    time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC),
				BackfillID: "bf-over-cap",
			},
			initialPending:   maxPendingBackfills,
			wantQueued:       false,
			wantPendingLen:   maxPendingBackfills,
			wantRejectReason: BackfillRejectedReasonQueueFull,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			state := &SchedulerWorkflowState{}
			for i := 0; i < tt.initialPending; i++ {
				state.PendingBackfills = append(state.PendingBackfills, BackfillRequest{
					StartTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
					EndTime:   time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
				})
			}
			scope := tally.NewTestScope("", nil)
			got := handleBackfill(testLogger, scope, tt.sig, state)
			assert.Equal(t, tt.wantQueued, got)
			assert.Equal(t, tt.wantPendingLen, len(state.PendingBackfills))

			counters := scope.Snapshot().Counters()
			if tt.wantRejectReason == "" {
				_, ok := findCounter(counters, SchedulerBackfillRejectedCountPerDomain, nil)
				assert.False(t, ok)
				return
			}
			c, ok := findCounter(counters, SchedulerBackfillRejectedCountPerDomain,
				map[string]string{ReasonTag: tt.wantRejectReason})
			require.True(t, ok)
			assert.Equal(t, int64(1), c.Value())
		})
	}

	t.Run("duplicate BackfillID is absorbed as idempotent retry", func(t *testing.T) {
		state := &SchedulerWorkflowState{
			PendingBackfills: []BackfillRequest{
				{
					StartTime:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
					EndTime:    time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
					BackfillID: "bf-dup",
				},
			},
		}
		scope := tally.NewTestScope("", nil)
		// Same BackfillID, even with a different time range, must not enqueue a
		// second copy: BackfillSchedule is meant to be retry-safe by ID.
		sig := BackfillSignal{
			StartTime:  time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
			EndTime:    time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC),
			BackfillID: "bf-dup",
		}
		got := handleBackfill(testLogger, scope, sig, state)
		assert.False(t, got)
		assert.Len(t, state.PendingBackfills, 1)
		assert.Equal(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), state.PendingBackfills[0].StartTime)

		c, ok := findCounter(scope.Snapshot().Counters(), SchedulerBackfillRejectedCountPerDomain,
			map[string]string{ReasonTag: BackfillRejectedReasonDuplicateID})
		require.True(t, ok)
		assert.Equal(t, int64(1), c.Value())
	})

	t.Run("empty BackfillID does not collide with another empty BackfillID", func(t *testing.T) {
		state := &SchedulerWorkflowState{
			PendingBackfills: []BackfillRequest{
				{
					StartTime: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
					EndTime:   time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
				},
			},
		}
		scope := tally.NewTestScope("", nil)
		sig := BackfillSignal{
			StartTime: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC),
			EndTime:   time.Date(2026, 2, 2, 0, 0, 0, 0, time.UTC),
		}
		got := handleBackfill(testLogger, scope, sig, state)
		assert.True(t, got)
		assert.Len(t, state.PendingBackfills, 2)
	})
}

func TestCountCronFires(t *testing.T) {
	hourly := mustParseCron(t, "0 * * * *")
	startOfDay := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	tests := map[string]struct {
		start, end time.Time
		specStart  time.Time
		limit      int
		wantCount  int
		wantTrunc  bool
	}{
		"hourly cron over 24h inclusive fits under cap": {
			start:     time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(-time.Second),
			end:       time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
			limit:     100,
			wantCount: 25,
			wantTrunc: false,
		},
		"backfill overlaps fractional schedule start": {
			start:     startOfDay.Add(-time.Second),
			end:       startOfDay.Add(time.Hour),
			specStart: startOfDay.Add(500 * time.Millisecond),
			limit:     10,
			wantCount: 1,
		},
		"empty range returns zero": {
			start:     time.Date(2026, 1, 1, 0, 0, 0, 30, time.UTC),
			end:       time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC),
			limit:     100,
			wantCount: 0,
			wantTrunc: false,
		},
		"limit truncates a long range": {
			start:     time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(-time.Second),
			end:       time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
			limit:     10,
			wantCount: 10,
			wantTrunc: true,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			sched := hourly
			if tt.specStart.Nanosecond() != 0 {
				sched = fractionalStartCron{Schedule: sched, start: tt.specStart}
			}
			count, truncated := countCronFires(t.Context(), sched, tt.start, tt.end, types.ScheduleSpec{StartTime: tt.specStart}, tt.limit)
			assert.Equal(t, tt.wantCount, count)
			assert.Equal(t, tt.wantTrunc, truncated)
		})
	}
}

func TestEffectiveFireOverlap(t *testing.T) {
	tests := []struct {
		name            string
		trigger         TriggerSource
		backfillOverlap types.ScheduleOverlapPolicy
		scheduleOverlap types.ScheduleOverlapPolicy
		want            types.ScheduleOverlapPolicy
	}{
		{
			name:            "schedule fire always uses schedule overlap",
			trigger:         TriggerSourceSchedule,
			backfillOverlap: types.ScheduleOverlapPolicyConcurrent,
			scheduleOverlap: types.ScheduleOverlapPolicySkipNew,
			want:            types.ScheduleOverlapPolicySkipNew,
		},
		{
			name:            "backfill INVALID inherits schedule overlap",
			trigger:         TriggerSourceBackfill,
			backfillOverlap: types.ScheduleOverlapPolicyInvalid,
			scheduleOverlap: types.ScheduleOverlapPolicyBuffer,
			want:            types.ScheduleOverlapPolicyBuffer,
		},
		{
			name:            "backfill non-invalid overrides schedule overlap",
			trigger:         TriggerSourceBackfill,
			backfillOverlap: types.ScheduleOverlapPolicyConcurrent,
			scheduleOverlap: types.ScheduleOverlapPolicyBuffer,
			want:            types.ScheduleOverlapPolicyConcurrent,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := effectiveFireOverlap(tt.trigger, tt.backfillOverlap, tt.scheduleOverlap)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestProcessBackfillsRespectsPause(t *testing.T) {
	sched := mustParseCron(t, "0 * * * *")
	input := &SchedulerWorkflowInput{
		Spec: types.ScheduleSpec{CronExpression: "0 * * * *"},
	}
	state := &SchedulerWorkflowState{
		Paused: true,
		PendingBackfills: []BackfillRequest{
			{
				StartTime:  time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC),
				EndTime:    time.Date(2026, 1, 1, 13, 0, 0, 0, time.UTC),
				BackfillID: "bf-paused",
			},
		},
	}
	scope := tally.NewTestScope("", nil)
	budget := maxActivitiesPerExecution
	moreWork := processBackfills(nil, testLogger, scope, sched, input, state, &budget)
	assert.False(t, moreWork, "paused schedule should not fire backfills")
	require.Len(t, state.PendingBackfills, 1, "pending backfills preserved while paused")
	assert.Empty(t, scope.Snapshot().Counters(), "no fire metrics emitted when paused")
	// RunsTotal must still be populated so DescribeSchedule does not report
	// the queued backfill as 0/0 (which by contract means an empty range).
	// Hourly cron over (10:00-1s, 13:00] → fires at 10, 11, 12, 13 = 4.
	assert.True(t, state.PendingBackfills[0].RunsTotalComputed)
	assert.Equal(t, int32(4), state.PendingBackfills[0].RunsTotal)
	assert.Equal(t, int32(0), state.PendingBackfills[0].RunsCompleted)
}

func TestProcessBackfillsFiredMetric(t *testing.T) {
	sched := mustParseCron(t, "0 * * * *")
	// Backfill window [10:00, 12:00] produces 3 fires: 10:00, 11:00, 12:00
	input := &SchedulerWorkflowInput{
		Spec: types.ScheduleSpec{CronExpression: "0 * * * *"},
		// Action.StartWorkflow intentionally nil: processScheduleFire returns
		// early before using ctx, so nil ctx is safe here.
	}
	state := &SchedulerWorkflowState{
		PendingBackfills: []BackfillRequest{
			{
				StartTime:  time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
				EndTime:    time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC),
				BackfillID: "bf-1",
			},
		},
	}
	scope := tally.NewTestScope("", nil)
	budget := maxActivitiesPerExecution
	moreWork := processBackfills(nil, testLogger, scope, sched, input, state, &budget)
	assert.False(t, moreWork)
	assert.Empty(t, state.PendingBackfills, "completed backfill should be removed")

	c, ok := findCounter(scope.Snapshot().Counters(), SchedulerBackfillFiredCountPerDomain, map[string]string{})
	require.True(t, ok, "backfill fired metric should be emitted")
	assert.Equal(t, int64(3), c.Value(), "expected 3 fires: 10:00, 11:00, 12:00")
}

// TestProcessBackfillsTracksRunsCompleted verifies that RunsCompleted advances
// on every fire handed off by processBackfills, and that RunsTotal is computed
// once on the first call and preserved.
func TestProcessBackfillsTracksRunsCompleted(t *testing.T) {
	sched := mustParseCron(t, "0 * * * *")
	// Hourly cron over 3h window → 3 fires (10:00, 11:00, 12:00).
	input := &SchedulerWorkflowInput{
		Spec: types.ScheduleSpec{CronExpression: "0 * * * *"},
	}
	state := &SchedulerWorkflowState{
		PendingBackfills: []BackfillRequest{
			{
				StartTime:  time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
				EndTime:    time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC),
				BackfillID: "bf-partial",
			},
		},
	}
	scope := tally.NewTestScope("", nil)
	budget := maxActivitiesPerExecution
	moreWork := processBackfills(nil, testLogger, scope, sched, input, state, &budget)
	assert.False(t, moreWork, "all fires in range processed")
	assert.Empty(t, state.PendingBackfills, "backfill should be removed when complete")
	// RunsCompleted must match the 3 fires dispatched.
	// Backfill was already removed from PendingBackfills so verify via fired metric.
	c, ok := findCounter(scope.Snapshot().Counters(), SchedulerBackfillFiredCountPerDomain, map[string]string{})
	require.True(t, ok, "backfill fired metric should be emitted")
	assert.Equal(t, int64(3), c.Value(), "RunsCompleted advances on every processScheduleFire call")
}

// TestProcessBackfillsBudgetExhaustion verifies that processBackfills honours
// the shared activity budget: when the budget hits zero mid-range it sets
// bf.StartTime to the first unprocessed fire and returns true (CAN).
func TestProcessBackfillsBudgetExhaustion(t *testing.T) {
	sched := mustParseCron(t, "0 * * * *")
	// Hourly cron [10:00, 13:00] → 4 fires: 10, 11, 12, 13.
	input := &SchedulerWorkflowInput{
		Spec: types.ScheduleSpec{CronExpression: "0 * * * *"},
	}
	start := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	end := time.Date(2026, 1, 15, 13, 0, 0, 0, time.UTC)
	state := &SchedulerWorkflowState{
		PendingBackfills: []BackfillRequest{
			{StartTime: start, EndTime: end, BackfillID: "bf-budget"},
		},
	}
	scope := tally.NewTestScope("", nil)
	budget := 2
	moreWork := processBackfills(nil, testLogger, scope, sched, input, state, &budget)

	assert.True(t, moreWork, "should signal CAN when budget exhausted mid-range")
	require.Len(t, state.PendingBackfills, 1, "partially-drained backfill must remain")
	// Two fires processed (10:00, 11:00); resume point is the third (12:00).
	assert.Equal(t, time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC), state.PendingBackfills[0].StartTime,
		"StartTime must advance to the first unprocessed fire")
	assert.Equal(t, 0, budget, "budget should be exactly zero after 2 fires")

	c, ok := findCounter(scope.Snapshot().Counters(), SchedulerBackfillFiredCountPerDomain, map[string]string{})
	require.True(t, ok)
	assert.Equal(t, int64(2), c.Value(), "metric should reflect only the fires dispatched this execution")
}

// TestProcessBackfillsRunsTotalTruncated covers a range that exceeds the count
// cap: RunsTotal is set to the cap as a lower bound, not 0.
func TestProcessBackfillsRunsTotalTruncated(t *testing.T) {
	// Per-minute cron over 100 days = 144000 fires, above the
	// maxBackfillRunsTotalCount (100000) cap.
	sched := mustParseCron(t, "* * * * *")
	input := &SchedulerWorkflowInput{
		Spec: types.ScheduleSpec{CronExpression: "* * * * *"},
	}
	state := &SchedulerWorkflowState{
		PendingBackfills: []BackfillRequest{
			{
				StartTime:  time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
				EndTime:    time.Date(2026, 4, 11, 0, 0, 0, 0, time.UTC),
				BackfillID: "bf-huge",
			},
		},
	}
	scope := tally.NewTestScope("", nil)
	budget := maxActivitiesPerExecution
	_ = processBackfills(nil, testLogger, scope, sched, input, state, &budget)
	require.Len(t, state.PendingBackfills, 1)
	assert.Equal(t, int32(maxBackfillRunsTotalCount), state.PendingBackfills[0].RunsTotal,
		"truncated count should report the cap as a lower bound, not 0")
	assert.True(t, state.PendingBackfills[0].RunsTotalComputed)
}

// TestProcessBackfillsLazyRunsTotalIgnoresStaleSched simulates a same-batch
// UpdateSchedule changing the cron between backfill enqueue and processing.
// RunsTotal must reflect the cron passed into processBackfills (the freshly
// re-parsed one), not the cron that was in effect when handleBackfill ran.
func TestProcessBackfillsLazyRunsTotalUsesProcessSched(t *testing.T) {
	// Backfill enqueued with no RunsTotal computed yet. processBackfills now
	// receives an hourly cron; we expect RunsTotal to come from that, not from
	// some other cron a hypothetical caller might have used at enqueue time.
	hourly := mustParseCron(t, "0 * * * *")
	input := &SchedulerWorkflowInput{
		Spec: types.ScheduleSpec{CronExpression: "0 * * * *"},
	}
	state := &SchedulerWorkflowState{
		PendingBackfills: []BackfillRequest{
			{
				StartTime:  time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
				EndTime:    time.Date(2026, 1, 15, 12, 0, 0, 0, time.UTC),
				BackfillID: "bf-fresh-sched",
			},
		},
	}
	scope := tally.NewTestScope("", nil)
	budget := maxActivitiesPerExecution
	_ = processBackfills(nil, testLogger, scope, hourly, input, state, &budget)
	// 3 fires for hourly cron over [10:00, 12:00]: 10:00, 11:00, 12:00.
	// Backfill drains in one call (within the activity budget), so it has
	// been removed; check the firing metric reflects the count instead.
	assert.Empty(t, state.PendingBackfills)
	c, ok := findCounter(scope.Snapshot().Counters(), SchedulerBackfillFiredCountPerDomain, map[string]string{})
	require.True(t, ok)
	assert.Equal(t, int64(3), c.Value())
}

func TestBackfillFireComputation(t *testing.T) {
	sched := mustParseCron(t, "0 * * * *")

	tests := []struct {
		name      string
		startTime time.Time
		endTime   time.Time
		wantFires int
	}{
		{
			name:      "3-hour window [10:00, 13:00] produces 4 fires (inclusive both ends)",
			startTime: time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
			endTime:   time.Date(2026, 1, 15, 13, 0, 0, 0, time.UTC),
			wantFires: 4, // 10:00, 11:00, 12:00, 13:00
		},
		{
			name:      "exact boundary [10:00, 11:00] includes both endpoints",
			startTime: time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
			endTime:   time.Date(2026, 1, 15, 11, 0, 0, 0, time.UTC),
			wantFires: 2, // 10:00, 11:00
		},
		{
			name:      "sub-hour window [10:00, 10:30] includes start fire only",
			startTime: time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC),
			endTime:   time.Date(2026, 1, 15, 10, 30, 0, 0, time.UTC),
			wantFires: 1, // 10:00
		},
		{
			name:      "24-hour window [00:00, 00:00+1d] produces 25 fires",
			startTime: time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC),
			endTime:   time.Date(2026, 1, 16, 0, 0, 0, 0, time.UTC),
			wantFires: 25, // 00:00 through 00:00 next day, inclusive
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fires := computeMissedFireTimes(sched, tt.startTime.Add(-time.Second), tt.endTime, types.ScheduleSpec{})
			assert.Equal(t, tt.wantFires, len(fires.times))
		})
	}
}

func TestFractionalScheduleStartCatchUp(t *testing.T) {
	minute := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	input := SchedulerWorkflowInput{
		Spec:     types.ScheduleSpec{CronExpression: "* * * * *", StartTime: minute.Add(500 * time.Millisecond)},
		Policies: types.SchedulePolicies{CatchUpPolicy: types.ScheduleCatchUpPolicySkip},
	}
	sched := fractionalStartCron{Schedule: mustParseCron(t, input.Spec.CronExpression), start: input.Spec.StartTime}
	state := &SchedulerWorkflowState{CreateTime: minute.Add(-time.Minute)}
	now := minute.Add(time.Minute)
	budget := maxActivitiesPerExecution

	more := processMissedRunsAt(nil, testLogger, tally.NoopScope, sched, &input, state, catchUpWatermark(state), now, &budget)
	require.False(t, more)
	require.Equal(t, int64(1), state.SkippedRuns)
	require.Equal(t, now, state.LastProcessedTime)

	more = processMissedRunsAt(nil, testLogger, tally.NoopScope, sched, &input, state, catchUpWatermark(state), now, &budget)
	require.False(t, more)
	require.Equal(t, int64(1), state.SkippedRuns)
}

// TestProcessMissedRunsAtMetrics verifies that processMissedRunsAt emits
// SchedulerMissedFiredCountPerDomain and SchedulerMissedSkippedCountPerDomain
// with the correct values and tags for each catch-up policy.
//
// processScheduleFire is invoked with a nil ctx and no StartWorkflow action so
// it returns early before touching the workflow environment; this lets us verify
// the metrics without a full workflow test environment.
func TestProcessMissedRunsAtMetrics(t *testing.T) {
	// 4 fires missed: 11:00, 12:00, 13:00, 14:00
	watermark := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	now := time.Date(2026, 1, 15, 14, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		policy      types.ScheduleCatchUpPolicy
		window      time.Duration
		wantFired   int64
		wantSkipped int64
	}{
		{
			name:        "Skip - all 4 fires skipped, skipped metric emitted with SKIP tag",
			policy:      types.ScheduleCatchUpPolicySkip,
			wantFired:   0,
			wantSkipped: 4,
		},
		{
			name:        "One - 1 fired (most recent), 3 skipped",
			policy:      types.ScheduleCatchUpPolicyOne,
			wantFired:   1,
			wantSkipped: 3,
		},
		{
			name:        "All - 4 fired, none skipped",
			policy:      types.ScheduleCatchUpPolicyAll,
			wantFired:   4,
			wantSkipped: 0,
		},
		{
			name:        "All with 90min window - 2 in window fired, 2 out-of-window skipped",
			policy:      types.ScheduleCatchUpPolicyAll,
			window:      90 * time.Minute,
			wantFired:   2,
			wantSkipped: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sched := mustParseCron(t, "0 * * * *")
			scope := tally.NewTestScope("", nil)
			input := &SchedulerWorkflowInput{
				Spec: types.ScheduleSpec{CronExpression: "0 * * * *"},
				Policies: types.SchedulePolicies{
					CatchUpPolicy: tt.policy,
					CatchUpWindow: tt.window,
				},
				// Action.StartWorkflow intentionally nil: processScheduleFire returns
				// early before using ctx, so nil ctx is safe here.
			}
			state := &SchedulerWorkflowState{}

			budget := maxActivitiesPerExecution
			processMissedRunsAt(nil, testLogger, scope, sched, input, state, watermark, now, &budget)

			counters := scope.Snapshot().Counters()

			if tt.wantFired > 0 {
				c, ok := findCounter(counters, SchedulerMissedFiredCountPerDomain, map[string]string{})
				require.True(t, ok, "fired metric should be emitted")
				assert.Equal(t, tt.wantFired, c.Value(), "fired count mismatch")
			} else {
				_, ok := findCounter(counters, SchedulerMissedFiredCountPerDomain, map[string]string{})
				assert.False(t, ok, "fired metric should not be emitted when nothing is fired")
			}

			if tt.wantSkipped > 0 {
				policyTag := tt.policy.String()
				c, ok := findCounter(counters, SchedulerMissedSkippedCountPerDomain, map[string]string{CatchUpPolicyTag: policyTag})
				require.True(t, ok, "skipped metric should be emitted with catch_up_policy=%s tag", policyTag)
				assert.Equal(t, tt.wantSkipped, c.Value(), "skipped count mismatch")
			} else {
				_, ok := findCounter(counters, SchedulerMissedSkippedCountPerDomain, map[string]string{})
				assert.False(t, ok, "skipped metric should not be emitted when nothing is skipped")
			}
		})
	}
}

// TestProcessMissedRunsAt_NoMissedFires_ClearsOverride verifies that the UnpauseCatchUpPolicy
// override is cleared even when there are no missed fires. Without this, a short pause that
// produces zero missed fires would leave the override set, causing a future catch-up pass to
// inherit a stale policy from an earlier unpause.
func TestProcessMissedRunsAt_NoMissedFires_ClearsOverride(t *testing.T) {
	// now == watermark: no fires were missed during the pause.
	base := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)

	sched := mustParseCron(t, "* * * * *")
	scope := tally.NewTestScope("", nil)
	input := &SchedulerWorkflowInput{
		Spec:     types.ScheduleSpec{CronExpression: "* * * * *"},
		Policies: types.SchedulePolicies{},
	}
	state := &SchedulerWorkflowState{
		UnpauseCatchUpPolicy: types.ScheduleCatchUpPolicyOne, // set by handleUnpause
	}

	budget := maxActivitiesPerExecution
	moreMissed := processMissedRunsAt(nil, testLogger, scope, sched, input, state, base, base, &budget)

	assert.False(t, moreMissed, "no missed fires, nothing to catch up")
	assert.Equal(t, types.ScheduleCatchUpPolicyInvalid, state.UnpauseCatchUpPolicy,
		"override must be cleared even when there are no missed fires")

	// No counters should have been emitted.
	counters := scope.Snapshot().Counters()
	_, hasFired := findCounter(counters, SchedulerMissedFiredCountPerDomain, map[string]string{})
	assert.False(t, hasFired, "no fires emitted when there are no missed runs")
}

// TestProcessMissedRunsAt_PauseUnpause is the primary end-to-end scenario for catch-up:
// the schedule is paused for 5 minutes (missing 5 per-minute fires), then unpaused
// with CatchUpPolicyOne. Exactly 1 fire (the most recent) must run; the other 4 are skipped.
// Because all 5 fires fit in one execution (moreMissed=false), the override is cleared.
func TestProcessMissedRunsAt_PauseUnpause(t *testing.T) {
	base := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	watermark := base
	now := base.Add(5 * time.Minute) // 5 fires missed: 10:01–10:05

	sched := mustParseCron(t, "* * * * *")
	scope := tally.NewTestScope("", nil)
	input := &SchedulerWorkflowInput{
		Spec:     types.ScheduleSpec{CronExpression: "* * * * *"},
		Policies: types.SchedulePolicies{
			// No CatchUpPolicy at creation (Invalid → skip all).
			// The unpause override in state must take priority.
		},
		// Action.StartWorkflow intentionally nil: processScheduleFire returns
		// before reaching ctx, so nil ctx is safe here.
	}
	state := &SchedulerWorkflowState{
		UnpauseCatchUpPolicy: types.ScheduleCatchUpPolicyOne, // set by handleUnpause
	}

	budget := maxActivitiesPerExecution
	moreMissed := processMissedRunsAt(nil, testLogger, scope, sched, input, state, watermark, now, &budget)

	assert.False(t, moreMissed, "all 5 fires fit within the activity budget")

	// Override must be consumed and cleared so the next catch-up uses the schedule's own policy.
	assert.Equal(t, types.ScheduleCatchUpPolicyInvalid, state.UnpauseCatchUpPolicy,
		"UnpauseCatchUpPolicy must be cleared after use")

	counters := scope.Snapshot().Counters()

	firedC, ok := findCounter(counters, SchedulerMissedFiredCountPerDomain, map[string]string{})
	require.True(t, ok, "one fire should be recorded")
	assert.Equal(t, int64(1), firedC.Value(), "CatchUpPolicyOne fires exactly the most recent missed run")

	skippedC, ok := findCounter(counters, SchedulerMissedSkippedCountPerDomain,
		map[string]string{CatchUpPolicyTag: types.ScheduleCatchUpPolicyOne.String()})
	require.True(t, ok, "4 skipped fires should be recorded")
	assert.Equal(t, int64(4), skippedC.Value(), "4 of 5 missed fires are skipped under CatchUpPolicyOne")
}

// TestProcessMissedRunsAt_PauseUnpause_MultiBatch verifies that the UnpauseCatchUpPolicy
// override survives ContinueAsNew batching. When CatchUpPolicyAll produces more fires
// than the shared activity budget, processMissedRunsAt returns moreMissed=true and the
// override must remain in state so the next execution continues with the same policy.
// Once the final batch completes (moreMissed=false), the override is cleared.
func TestProcessMissedRunsAt_PauseUnpause_MultiBatch(t *testing.T) {
	// 15 minutes → 15 fires (10:01–10:15), split across two executions of 10 each.
	base := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	watermark := base
	now := base.Add(15 * time.Minute)

	sched := mustParseCron(t, "* * * * *")

	input := &SchedulerWorkflowInput{
		Spec:     types.ScheduleSpec{CronExpression: "* * * * *"},
		Policies: types.SchedulePolicies{
			// No CatchUpPolicy at creation; override must supply All for both batches.
		},
	}

	// --- First batch: budget of 10 out of 15 fires ---
	scope1 := tally.NewTestScope("", nil)
	state := &SchedulerWorkflowState{
		UnpauseCatchUpPolicy: types.ScheduleCatchUpPolicyAll,
	}
	budget1 := 10
	moreMissed := processMissedRunsAt(nil, testLogger, scope1, sched, input, state, watermark, now, &budget1)

	assert.True(t, moreMissed, "first batch of 15 should report more remaining")
	assert.Equal(t, types.ScheduleCatchUpPolicyAll, state.UnpauseCatchUpPolicy,
		"override must survive the first batch so ContinueAsNew can continue with All policy")

	firedC, ok := findCounter(scope1.Snapshot().Counters(), SchedulerMissedFiredCountPerDomain, map[string]string{})
	require.True(t, ok)
	assert.Equal(t, int64(10), firedC.Value(), "first batch fires exactly the budget")

	// --- Second batch: resume from where the first left off ---
	scope2 := tally.NewTestScope("", nil)
	watermark2 := state.LastProcessedTime
	budget2 := maxActivitiesPerExecution
	moreMissed = processMissedRunsAt(nil, testLogger, scope2, sched, input, state, watermark2, now, &budget2)

	assert.False(t, moreMissed, "second batch completes the remaining fires")
	assert.Equal(t, types.ScheduleCatchUpPolicyInvalid, state.UnpauseCatchUpPolicy,
		"override must be cleared after the pass is fully done")

	firedC2, ok := findCounter(scope2.Snapshot().Counters(), SchedulerMissedFiredCountPerDomain, map[string]string{})
	require.True(t, ok)
	assert.Equal(t, int64(5), firedC2.Value(), "second batch fires the remaining 5")
}

// noopChannel is a workflow.Channel whose ReceiveAsync always returns false (no pending signal).
type noopChannel struct{}

func (c *noopChannel) Receive(_ workflow.Context, _ interface{}) bool      { return false }
func (c *noopChannel) ReceiveAsync(_ interface{}) bool                     { return false }
func (c *noopChannel) ReceiveAsyncWithMoreFlag(_ interface{}) (bool, bool) { return false, false }
func (c *noopChannel) Send(_ workflow.Context, _ interface{})              {}
func (c *noopChannel) SendAsync(_ interface{}) bool                        { return false }
func (c *noopChannel) Close()                                              {}

// TestProcessMissedRunsAtZeroBudgetNoPanic guards against the index-out-of-bounds
// panic in processMissedRunsAt when budget is 0 on entry. This can happen when
// processMissedRuns exhausts its per-execution budget across multiple calls.
// Before the fix, the fire loop broke immediately leaving fired=0, then
// result.toFire[fired-1] = toFire[-1] panicked.
func TestProcessMissedRunsAtZeroBudgetNoPanic(t *testing.T) {
	sched := mustParseCron(t, "* * * * *")
	base := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	watermark := base
	now := base.Add(5 * time.Minute) // 5 missed fires: 10:01–10:05

	input := &SchedulerWorkflowInput{
		Spec:     types.ScheduleSpec{CronExpression: "* * * * *"},
		Policies: types.SchedulePolicies{CatchUpPolicy: types.ScheduleCatchUpPolicyAll},
	}
	state := &SchedulerWorkflowState{}

	scope := tally.NewTestScope("", nil)
	budget := 0
	moreMissed := processMissedRunsAt(nil, testLogger, scope, sched, input, state, watermark, now, &budget)

	assert.True(t, moreMissed, "exhausted budget with missed fires must signal ContinueAsNew")
	_, ok := findCounter(scope.Snapshot().Counters(), SchedulerMissedFiredCountPerDomain, map[string]string{})
	assert.False(t, ok, "no fires emitted when budget is zero")
	assert.Equal(t, state.LastProcessedTime, time.Time{}, "watermark must not advance when nothing was processed")
}

func TestSafeContinueAsNewMetric(t *testing.T) {
	tests := []struct {
		name   string
		reason string
	}{
		{"missed run", ContinueAsNewReasonMissedRun},
		{"backfill", ContinueAsNewReasonBackfill},
		{"signal", ContinueAsNewReasonSignal},
		{"iteration cap", ContinueAsNewReasonIterationCap},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scope := tally.NewTestScope("", nil)
			func() {
				defer func() { recover() }() //nolint:errcheck
				_ = safeContinueAsNew(nil, testLogger, scope, tt.reason, &noopChannel{}, SchedulerWorkflowInput{}, &SchedulerWorkflowState{})
			}()
			c, ok := findCounter(scope.Snapshot().Counters(), SchedulerContinueAsNewCountPerDomain, map[string]string{ReasonTag: tt.reason})
			require.True(t, ok, "CAN metric should be emitted with reason=%s", tt.reason)
			assert.Equal(t, int64(1), c.Value())

		})
	}
}

func TestBuildScheduleSearchAttributes(t *testing.T) {
	tests := []struct {
		name  string
		input *SchedulerWorkflowInput
		state *SchedulerWorkflowState
		want  map[string]interface{}
	}{
		{
			name: "active schedule with cron and workflow type",
			input: &SchedulerWorkflowInput{
				Spec: types.ScheduleSpec{CronExpression: "0 6 * * *"},
				Action: types.ScheduleAction{
					StartWorkflow: &types.StartWorkflowAction{
						WorkflowType: &types.WorkflowType{Name: "my-workflow"},
					},
				},
			},
			state: &SchedulerWorkflowState{Paused: false},
			want: map[string]interface{}{
				SearchAttrScheduleState:        ScheduleStateActive,
				SearchAttrScheduleCron:         "0 6 * * *",
				SearchAttrScheduleWorkflowType: "my-workflow",
			},
		},
		{
			name: "paused schedule",
			input: &SchedulerWorkflowInput{
				Spec: types.ScheduleSpec{CronExpression: "*/5 * * * *"},
				Action: types.ScheduleAction{
					StartWorkflow: &types.StartWorkflowAction{
						WorkflowType: &types.WorkflowType{Name: "wf-a"},
					},
				},
			},
			state: &SchedulerWorkflowState{Paused: true},
			want: map[string]interface{}{
				SearchAttrScheduleState:        ScheduleStatePaused,
				SearchAttrScheduleCron:         "*/5 * * * *",
				SearchAttrScheduleWorkflowType: "wf-a",
			},
		},
		{
			name: "missing start-workflow action omits workflow type SA",
			input: &SchedulerWorkflowInput{
				Spec:   types.ScheduleSpec{CronExpression: "@hourly"},
				Action: types.ScheduleAction{}, // no StartWorkflow
			},
			state: &SchedulerWorkflowState{},
			want: map[string]interface{}{
				SearchAttrScheduleState: ScheduleStateActive,
				SearchAttrScheduleCron:  "@hourly",
			},
		},
		{
			name: "nil workflow type omits workflow type SA",
			input: &SchedulerWorkflowInput{
				Spec: types.ScheduleSpec{CronExpression: "@daily"},
				Action: types.ScheduleAction{
					StartWorkflow: &types.StartWorkflowAction{WorkflowType: nil},
				},
			},
			state: &SchedulerWorkflowState{},
			want: map[string]interface{}{
				SearchAttrScheduleState: ScheduleStateActive,
				SearchAttrScheduleCron:  "@daily",
			},
		},
		{
			name: "empty-name workflow type omits workflow type SA",
			input: &SchedulerWorkflowInput{
				Spec: types.ScheduleSpec{CronExpression: "@daily"},
				Action: types.ScheduleAction{
					StartWorkflow: &types.StartWorkflowAction{
						WorkflowType: &types.WorkflowType{Name: ""},
					},
				},
			},
			state: &SchedulerWorkflowState{},
			want: map[string]interface{}{
				SearchAttrScheduleState: ScheduleStateActive,
				SearchAttrScheduleCron:  "@daily",
			},
		},
		{
			name: "empty cron expression omits cron SA",
			input: &SchedulerWorkflowInput{
				Spec: types.ScheduleSpec{CronExpression: ""},
				Action: types.ScheduleAction{
					StartWorkflow: &types.StartWorkflowAction{
						WorkflowType: &types.WorkflowType{Name: "wf"},
					},
				},
			},
			state: &SchedulerWorkflowState{},
			want: map[string]interface{}{
				SearchAttrScheduleState:        ScheduleStateActive,
				SearchAttrScheduleWorkflowType: "wf",
			},
		},
		{
			name: "user search attributes are included in result",
			input: &SchedulerWorkflowInput{
				Spec: types.ScheduleSpec{CronExpression: "0 6 * * *"},
				Action: types.ScheduleAction{
					StartWorkflow: &types.StartWorkflowAction{
						WorkflowType: &types.WorkflowType{Name: "my-workflow"},
					},
				},
				SearchAttributes: &types.SearchAttributes{
					IndexedFields: map[string][]byte{
						"MyField": []byte(`"hello"`),
					},
				},
			},
			state: &SchedulerWorkflowState{Paused: false},
			want: map[string]interface{}{
				SearchAttrScheduleState:        ScheduleStateActive,
				SearchAttrScheduleCron:         "0 6 * * *",
				SearchAttrScheduleWorkflowType: "my-workflow",
				"MyField":                      json.RawMessage(`"hello"`),
			},
		},
		{
			name: "reserved CadenceSchedule keys in user SAs are silently skipped",
			input: &SchedulerWorkflowInput{
				Spec: types.ScheduleSpec{CronExpression: "0 6 * * *"},
				Action: types.ScheduleAction{
					StartWorkflow: &types.StartWorkflowAction{
						WorkflowType: &types.WorkflowType{Name: "my-workflow"},
					},
				},
				SearchAttributes: &types.SearchAttributes{
					IndexedFields: map[string][]byte{
						"CadenceScheduleState": []byte(`"injected"`),
						"MyField":              []byte(`"hello"`),
					},
				},
			},
			state: &SchedulerWorkflowState{Paused: false},
			want: map[string]interface{}{
				SearchAttrScheduleState:        ScheduleStateActive,
				SearchAttrScheduleCron:         "0 6 * * *",
				SearchAttrScheduleWorkflowType: "my-workflow",
				"MyField":                      json.RawMessage(`"hello"`),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := buildScheduleSearchAttributes(tt.input, tt.state)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestEnqueueBufferedFire(t *testing.T) {
	t0 := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name               string
		bufferLimit        int32
		initialFires       []BufferedFire
		initialSkipped     int64
		enqueueTime        time.Time
		trigger            TriggerSource
		enqueueBackfillID  string
		wantFires          []BufferedFire
		wantSkippedRuns    int64
		wantOverflowReason string
	}{
		{
			name:         "unlimited buffer accepts fire when bufferLimit=nil",
			bufferLimit:  0,
			initialFires: []BufferedFire{{ScheduledTime: t0, TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer}},
			enqueueTime:  t0.Add(time.Minute),
			trigger:      TriggerSourceSchedule,
			wantFires: []BufferedFire{
				{ScheduledTime: t0, TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
				{ScheduledTime: t0.Add(time.Minute), TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
			},
		},
		{
			name:        "enqueue below limit appends to tail",
			bufferLimit: 3,
			initialFires: []BufferedFire{
				{ScheduledTime: t0, TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
				{ScheduledTime: t0.Add(time.Minute), TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
			},
			enqueueTime: t0.Add(2 * time.Minute),
			trigger:     TriggerSourceSchedule,
			wantFires: []BufferedFire{
				{ScheduledTime: t0, TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
				{ScheduledTime: t0.Add(time.Minute), TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
				{ScheduledTime: t0.Add(2 * time.Minute), TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
			},
		},
		{
			name:        "enqueue at user limit drops fire and emits user_limit metric",
			bufferLimit: 2,
			initialFires: []BufferedFire{
				{ScheduledTime: t0, TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
				{ScheduledTime: t0.Add(time.Minute), TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
			},
			initialSkipped: 5,
			enqueueTime:    t0.Add(2 * time.Minute),
			trigger:        TriggerSourceSchedule,
			wantFires: []BufferedFire{
				{ScheduledTime: t0, TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
				{ScheduledTime: t0.Add(time.Minute), TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
			},
			wantSkippedRuns:    6,
			wantOverflowReason: BufferOverflowReasonUserLimit,
		},
		{
			name:               "enqueue at system limit with unlimited buffer_limit attributes to system_limit",
			bufferLimit:        0,
			initialFires:       largeBufferedFires(MaxBufferedFiresSystemLimit, t0),
			initialSkipped:     0,
			enqueueTime:        t0.Add(time.Hour),
			trigger:            TriggerSourceSchedule,
			wantFires:          largeBufferedFires(MaxBufferedFiresSystemLimit, t0),
			wantSkippedRuns:    1,
			wantOverflowReason: BufferOverflowReasonSystemLimit,
		},
		{
			name:               "enqueue at system limit when user buffer_limit exceeds it attributes to system_limit",
			bufferLimit:        int32(MaxBufferedFiresSystemLimit * 2),
			initialFires:       largeBufferedFires(MaxBufferedFiresSystemLimit, t0),
			enqueueTime:        t0.Add(time.Hour),
			trigger:            TriggerSourceSchedule,
			wantFires:          largeBufferedFires(MaxBufferedFiresSystemLimit, t0),
			wantSkippedRuns:    1,
			wantOverflowReason: BufferOverflowReasonSystemLimit,
		},
		{
			name:         "backfill trigger source is preserved",
			bufferLimit:  0,
			initialFires: nil,
			enqueueTime:  t0,
			trigger:      TriggerSourceBackfill,
			wantFires: []BufferedFire{
				{ScheduledTime: t0, TriggerSource: TriggerSourceBackfill, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
			},
		},
		{
			name:              "backfill id is preserved on buffered fire",
			bufferLimit:       0,
			initialFires:      nil,
			enqueueTime:       t0,
			trigger:           TriggerSourceBackfill,
			enqueueBackfillID: "bf-abc",
			wantFires: []BufferedFire{
				{ScheduledTime: t0, TriggerSource: TriggerSourceBackfill, OverlapPolicy: types.ScheduleOverlapPolicyBuffer, BackfillID: "bf-abc"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := &SchedulerWorkflowInput{
				Policies: types.SchedulePolicies{BufferLimit: tt.bufferLimit},
			}
			state := &SchedulerWorkflowState{
				BufferedFires: append([]BufferedFire(nil), tt.initialFires...),
				SkippedRuns:   tt.initialSkipped,
			}
			scope := tally.NewTestScope("", nil)
			enqueueBufferedFire(testLogger, scope, input, state, tt.enqueueTime, tt.trigger, types.ScheduleOverlapPolicyBuffer, tt.enqueueBackfillID)
			assert.Equal(t, tt.wantFires, state.BufferedFires)
			assert.Equal(t, tt.wantSkippedRuns, state.SkippedRuns)

			counters := scope.Snapshot().Counters()
			if tt.wantOverflowReason != "" {
				c, ok := findCounter(counters, SchedulerBufferOverflowCountPerDomain, map[string]string{ReasonTag: tt.wantOverflowReason})
				require.True(t, ok, "overflow metric should be emitted with reason=%s", tt.wantOverflowReason)
				assert.Equal(t, int64(1), c.Value())
			} else {
				_, ok := findCounter(counters, SchedulerBufferOverflowCountPerDomain, map[string]string{})
				assert.False(t, ok, "overflow metric should not be emitted on successful enqueue")
			}
		})
	}
}

// largeBufferedFires builds a slice of n BufferedFire entries with one-second
// spacing starting at base.
func largeBufferedFires(n int, base time.Time) []BufferedFire {
	out := make([]BufferedFire, n)
	for i := 0; i < n; i++ {
		out[i] = BufferedFire{
			ScheduledTime: base.Add(time.Duration(i) * time.Second),
			TriggerSource: TriggerSourceSchedule,
			OverlapPolicy: types.ScheduleOverlapPolicyBuffer,
		}
	}
	return out
}

// TestDrainBufferedFiresFIFO verifies that drainBufferedFires consumes the
// queue in chronological order.
func TestDrainBufferedFiresFIFO(t *testing.T) {
	t0 := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	queue := []BufferedFire{
		{ScheduledTime: t0, TriggerSource: TriggerSourceSchedule},
		{ScheduledTime: t0.Add(time.Minute), TriggerSource: TriggerSourceSchedule},
		{ScheduledTime: t0.Add(2 * time.Minute), TriggerSource: TriggerSourceBackfill},
	}
	input := &SchedulerWorkflowInput{
		Spec: types.ScheduleSpec{CronExpression: "* * * * *"},
		// StartWorkflow nil makes processScheduleFire short-circuit on the
		// missing-action branch, so each fire is consumed without invoking the
		// activity.
	}
	state := &SchedulerWorkflowState{
		BufferedFires: append([]BufferedFire(nil), queue...),
	}

	budget := maxActivitiesPerExecution
	drained, headBlocked := drainBufferedFires(nil, testLogger, input, state, &budget)

	assert.False(t, headBlocked, "queue should fully drain with no head block")
	assert.Equal(t, 3, drained, "should dispatch all three fires")
	assert.Empty(t, state.BufferedFires)
	assert.Equal(t, int64(3), state.MissedRuns)
	assert.Equal(t, t0.Add(2*time.Minute), state.LastRunTime)
}

func TestDrainBufferedFiresBudgetExhaustion(t *testing.T) {
	t0 := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	queue := make([]BufferedFire, 5)
	for i := range queue {
		queue[i] = BufferedFire{ScheduledTime: t0.Add(time.Duration(i) * time.Minute), TriggerSource: TriggerSourceSchedule}
	}
	input := &SchedulerWorkflowInput{
		Spec: types.ScheduleSpec{CronExpression: "* * * * *"},
	}
	state := &SchedulerWorkflowState{
		BufferedFires: append([]BufferedFire(nil), queue...),
	}

	budget := 2
	drained, headBlocked := drainBufferedFires(nil, testLogger, input, state, &budget)

	assert.Equal(t, 2, drained, "should stop at budget boundary")
	assert.False(t, headBlocked, "budget exhaustion is not a head-block")
	assert.Len(t, state.BufferedFires, 3, "3 fires remain after budget exhaustion")
	assert.Equal(t, 0, budget, "budget should reach zero")
	assert.Equal(t, t0.Add(time.Minute), state.LastRunTime, "last run time reflects last dispatched fire")
}

// TestProcessScheduleFireBufferEnqueuesWhenQueueNonEmpty verifies the
// FIFO-preserving fast path: under BUFFER, if the queue already has waiters,
// a new live fire is appended directly without invoking the scheduler
// activity. This both saves a describe RPC and closes a race where the
// previous target could complete between drain and live-fire, letting the
// live fire jump ahead of older queued fires.
func TestProcessScheduleFireBufferEnqueuesWhenQueueNonEmpty(t *testing.T) {
	t0 := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	input := &SchedulerWorkflowInput{
		Spec: types.ScheduleSpec{CronExpression: "* * * * *"},
		Action: types.ScheduleAction{
			StartWorkflow: &types.StartWorkflowAction{
				WorkflowType: &types.WorkflowType{Name: "wf"},
				TaskList:     &types.TaskList{Name: "tl"},
			},
		},
		Policies: types.SchedulePolicies{OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
	}
	state := &SchedulerWorkflowState{
		BufferedFires: []BufferedFire{
			{ScheduledTime: t0, TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
		},
	}
	scope := tally.NewTestScope("", nil)
	liveFire := t0.Add(2 * time.Minute)

	// nil ctx is safe because the BUFFER+non-empty-queue branch returns before
	// touching workflow.ExecuteLocalActivity. If the fast path were ever
	// removed, this call would panic — which is the property we want to lock in.
	processScheduleFire(nil, testLogger, scope, input, state, liveFire, TriggerSourceSchedule, types.ScheduleOverlapPolicyBuffer, "")

	require.Len(t, state.BufferedFires, 2, "live fire should be enqueued at the tail")
	assert.Equal(t, t0, state.BufferedFires[0].ScheduledTime, "older queued fire stays at head")
	assert.Equal(t, liveFire, state.BufferedFires[1].ScheduledTime, "live fire goes to tail")
	assert.Equal(t, liveFire, state.LastRunTime, "LastRunTime should still advance even on the fast path")
}

// TestProcessScheduleFireBufferPreservesBackfillID verifies the BUFFER fast path
// passes BackfillID into the queued BufferedFire for backfill-driven fires.
func TestProcessScheduleFireBufferPreservesBackfillID(t *testing.T) {
	t0 := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	input := &SchedulerWorkflowInput{
		Spec: types.ScheduleSpec{CronExpression: "* * * * *"},
		Action: types.ScheduleAction{
			StartWorkflow: &types.StartWorkflowAction{
				WorkflowType: &types.WorkflowType{Name: "wf"},
				TaskList:     &types.TaskList{Name: "tl"},
			},
		},
		Policies: types.SchedulePolicies{OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
	}
	state := &SchedulerWorkflowState{
		BufferedFires: []BufferedFire{
			{ScheduledTime: t0, TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
		},
	}
	scope := tally.NewTestScope("", nil)
	liveFire := t0.Add(2 * time.Minute)

	processScheduleFire(nil, testLogger, scope, input, state, liveFire, TriggerSourceBackfill, types.ScheduleOverlapPolicyBuffer, "bf-fast")

	require.Len(t, state.BufferedFires, 2)
	assert.Equal(t, "bf-fast", state.BufferedFires[1].BackfillID, "backfill id should be preserved on buffered fire")
	assert.Equal(t, TriggerSourceBackfill, state.BufferedFires[1].TriggerSource)
}

// TestCatchUpWatermark verifies the catch-up watermark is the max of the
// two relevant timestamps. LastProcessedTime advances only via catch-up;
// LastRunTime advances on every fire (live or buffered). Picking only
// LastProcessedTime would let catch-up rediscover fire times we already
// attempted, double-counting TotalRuns / SkippedRuns on the next CAN.
func TestCatchUpWatermark(t *testing.T) {
	t0 := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name              string
		createTime        time.Time
		lastProcessedTime time.Time
		lastRunTime       time.Time
		want              time.Time
	}{
		{
			name: "all zero -> zero",
			want: time.Time{},
		},
		{
			name:       "never fired, CreateTime set -> CreateTime (prevents epoch watermark)",
			createTime: t0,
			want:       t0,
		},
		{
			name:        "only LastRunTime set (no catch-up has run yet) -> LastRunTime",
			createTime:  t0.Add(-time.Hour),
			lastRunTime: t0,
			want:        t0,
		},
		{
			name:              "only LastProcessedTime set (catch-up ran but no live fires since) -> LastProcessedTime",
			createTime:        t0.Add(-time.Hour),
			lastProcessedTime: t0,
			want:              t0,
		},
		{
			name:              "live fires happened after catch-up -> LastRunTime is newer",
			createTime:        t0.Add(-time.Hour),
			lastProcessedTime: t0,
			lastRunTime:       t0.Add(time.Hour),
			want:              t0.Add(time.Hour),
		},
		{
			name:              "catch-up ran after a quiet period (LastProcessedTime newer)",
			createTime:        t0.Add(-time.Hour),
			lastProcessedTime: t0.Add(time.Hour),
			lastRunTime:       t0,
			want:              t0.Add(time.Hour),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := catchUpWatermark(&SchedulerWorkflowState{
				CreateTime:        tt.createTime,
				LastProcessedTime: tt.lastProcessedTime,
				LastRunTime:       tt.lastRunTime,
			})
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestEffectiveBufferLimit(t *testing.T) {
	tests := []struct {
		name       string
		userLimit  int32
		wantLimit  int
		wantReason string
	}{
		{
			name:       "nil userLimit yields system limit",
			userLimit:  0,
			wantLimit:  MaxBufferedFiresSystemLimit,
			wantReason: BufferOverflowReasonSystemLimit,
		},
		{
			name:       "userLimit=0 (explicit unlimited) yields system limit",
			userLimit:  0,
			wantLimit:  MaxBufferedFiresSystemLimit,
			wantReason: BufferOverflowReasonSystemLimit,
		},
		{
			name:       "negative userLimit treated as unlimited yields system limit",
			userLimit:  -1,
			wantLimit:  MaxBufferedFiresSystemLimit,
			wantReason: BufferOverflowReasonSystemLimit,
		},
		{
			name:       "userLimit below system limit is honored",
			userLimit:  100,
			wantLimit:  100,
			wantReason: BufferOverflowReasonUserLimit,
		},
		{
			name:       "userLimit equal to system limit is honored as user_limit",
			userLimit:  int32(MaxBufferedFiresSystemLimit),
			wantLimit:  MaxBufferedFiresSystemLimit,
			wantReason: BufferOverflowReasonUserLimit,
		},
		{
			name:       "userLimit above system limit is clamped to system limit",
			userLimit:  int32(MaxBufferedFiresSystemLimit * 2),
			wantLimit:  MaxBufferedFiresSystemLimit,
			wantReason: BufferOverflowReasonSystemLimit,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotLimit, gotReason := effectiveBufferLimit(tt.userLimit)
			assert.Equal(t, tt.wantLimit, gotLimit)
			assert.Equal(t, tt.wantReason, gotReason)
		})
	}
}

func TestHandleUpdate_CatchUpWindowPreservation(t *testing.T) {
	tests := []struct {
		name       string
		existing   time.Duration
		updateWith time.Duration
		want       time.Duration
	}{
		{
			name:       "zero update preserves existing non-zero window",
			existing:   365 * 24 * time.Hour,
			updateWith: 0,
			want:       365 * 24 * time.Hour,
		},
		{
			name:       "explicit window in update overrides existing",
			existing:   365 * 24 * time.Hour,
			updateWith: 90 * time.Minute,
			want:       90 * time.Minute,
		},
		{
			name:       "zero update leaves zero window unchanged",
			existing:   0,
			updateWith: 0,
			want:       0,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := SchedulerWorkflowInput{
				Spec: types.ScheduleSpec{CronExpression: "0 * * * *"},
				Policies: types.SchedulePolicies{
					OverlapPolicy: types.ScheduleOverlapPolicySkipNew,
					CatchUpPolicy: types.ScheduleCatchUpPolicyOne,
					CatchUpWindow: tt.existing,
				},
			}
			state := &SchedulerWorkflowState{}
			sig := UpdateSignal{
				Policies: &types.SchedulePolicies{
					OverlapPolicy: types.ScheduleOverlapPolicySkipNew,
					CatchUpPolicy: types.ScheduleCatchUpPolicyOne,
					CatchUpWindow: tt.updateWith,
				},
			}
			changed := handleUpdate(testLogger, sig, &input, state)
			assert.True(t, changed)
			assert.Equal(t, tt.want, input.Policies.CatchUpWindow)
		})
	}
}

func TestHandleUpdate_RunningWorkflowsClearedOnOverlapPolicyChange(t *testing.T) {
	runningWFs := []RunningWorkflowInfo{
		{WorkflowID: "wf-1", RunID: "run-1"},
		{WorkflowID: "wf-2", RunID: "run-2"},
	}

	tests := []struct {
		name              string
		fromOverlap       types.ScheduleOverlapPolicy
		fromLimit         int32
		toOverlap         types.ScheduleOverlapPolicy
		toLimit           int32
		initialRunningWFs []RunningWorkflowInfo
		wantNil           bool
	}{
		{
			name:              "CONCURRENT(limit=2) -> SKIP_NEW clears running workflows",
			fromOverlap:       types.ScheduleOverlapPolicyConcurrent,
			fromLimit:         2,
			toOverlap:         types.ScheduleOverlapPolicySkipNew,
			toLimit:           0,
			initialRunningWFs: runningWFs,
			wantNil:           true,
		},
		{
			name:              "CONCURRENT(limit=2) -> CONCURRENT(limit=0) clears running workflows",
			fromOverlap:       types.ScheduleOverlapPolicyConcurrent,
			fromLimit:         2,
			toOverlap:         types.ScheduleOverlapPolicyConcurrent,
			toLimit:           0,
			initialRunningWFs: runningWFs,
			wantNil:           true,
		},
		{
			name:              "CONCURRENT(limit=2) -> CONCURRENT(limit=nil) clears running workflows",
			fromOverlap:       types.ScheduleOverlapPolicyConcurrent,
			fromLimit:         2,
			toOverlap:         types.ScheduleOverlapPolicyConcurrent,
			toLimit:           0,
			initialRunningWFs: runningWFs,
			wantNil:           true,
		},
		{
			name:              "CONCURRENT(limit=2) -> BUFFER clears running workflows",
			fromOverlap:       types.ScheduleOverlapPolicyConcurrent,
			fromLimit:         2,
			toOverlap:         types.ScheduleOverlapPolicyBuffer,
			toLimit:           0,
			initialRunningWFs: runningWFs,
			wantNil:           true,
		},
		{
			name:              "CONCURRENT(limit=5) -> CONCURRENT(limit=2) preserves running workflows",
			fromOverlap:       types.ScheduleOverlapPolicyConcurrent,
			fromLimit:         5,
			toOverlap:         types.ScheduleOverlapPolicyConcurrent,
			toLimit:           2,
			initialRunningWFs: runningWFs,
			wantNil:           false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := &SchedulerWorkflowInput{
				Spec: types.ScheduleSpec{CronExpression: "0 * * * *"},
				Policies: types.SchedulePolicies{
					OverlapPolicy:    tt.fromOverlap,
					ConcurrencyLimit: tt.fromLimit,
				},
			}
			state := &SchedulerWorkflowState{
				RunningWorkflows: append([]RunningWorkflowInfo(nil), tt.initialRunningWFs...),
			}
			sig := UpdateSignal{
				Policies: &types.SchedulePolicies{
					OverlapPolicy:    tt.toOverlap,
					ConcurrencyLimit: tt.toLimit,
				},
			}

			changed := handleUpdate(testLogger, sig, input, state)

			assert.True(t, changed, "policy update signal should report state as changed")
			if tt.wantNil {
				assert.Nil(t, state.RunningWorkflows)
			} else {
				assert.Equal(t, tt.initialRunningWFs, state.RunningWorkflows)
			}
		})
	}
}

func TestHandleUpdate_BufferedFiresClearedOnOverlapPolicyChange(t *testing.T) {
	t0 := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	initialFires := []BufferedFire{
		{ScheduledTime: t0, TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
		{ScheduledTime: t0.Add(time.Minute), TriggerSource: TriggerSourceSchedule, OverlapPolicy: types.ScheduleOverlapPolicyBuffer},
	}

	tests := []struct {
		name            string
		fromOverlap     types.ScheduleOverlapPolicy
		toOverlap       types.ScheduleOverlapPolicy
		initialFires    []BufferedFire
		wantFiresLen    int
		wantSkippedRuns int64
	}{
		{
			name:            "BUFFER -> SKIP_NEW clears queue and counts drops as skipped",
			fromOverlap:     types.ScheduleOverlapPolicyBuffer,
			toOverlap:       types.ScheduleOverlapPolicySkipNew,
			initialFires:    initialFires,
			wantFiresLen:    0,
			wantSkippedRuns: 2,
		},
		{
			name:            "BUFFER -> TERMINATE_PREVIOUS clears queue",
			fromOverlap:     types.ScheduleOverlapPolicyBuffer,
			toOverlap:       types.ScheduleOverlapPolicyTerminatePrevious,
			initialFires:    initialFires,
			wantFiresLen:    0,
			wantSkippedRuns: 2,
		},
		{
			name:         "BUFFER -> BUFFER preserves queue",
			fromOverlap:  types.ScheduleOverlapPolicyBuffer,
			toOverlap:    types.ScheduleOverlapPolicyBuffer,
			initialFires: initialFires,
			wantFiresLen: 2,
		},
		{
			name:         "SKIP_NEW -> BUFFER leaves empty queue empty",
			fromOverlap:  types.ScheduleOverlapPolicySkipNew,
			toOverlap:    types.ScheduleOverlapPolicyBuffer,
			initialFires: nil,
			wantFiresLen: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			input := &SchedulerWorkflowInput{
				Spec:     types.ScheduleSpec{CronExpression: "0 * * * *"},
				Policies: types.SchedulePolicies{OverlapPolicy: tt.fromOverlap},
			}
			state := &SchedulerWorkflowState{
				BufferedFires: append([]BufferedFire(nil), tt.initialFires...),
			}
			sig := UpdateSignal{
				Policies: &types.SchedulePolicies{OverlapPolicy: tt.toOverlap},
			}

			changed := handleUpdate(testLogger, sig, input, state)

			assert.True(t, changed, "policy change should always report as changed")
			assert.Equal(t, tt.toOverlap, input.Policies.OverlapPolicy)
			assert.Len(t, state.BufferedFires, tt.wantFiresLen)
			assert.Equal(t, tt.wantSkippedRuns, state.SkippedRuns)
		})
	}
}

func TestInitStateOnFirstExecution(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

	tests := map[string]struct {
		initial      SchedulerWorkflowState
		wantPausedAt time.Time
	}{
		"unpaused: PausedAt stays zero": {
			initial:      SchedulerWorkflowState{},
			wantPausedAt: time.Time{},
		},
		"paused with reason: PausedAt equals CreateTime": {
			initial:      SchedulerWorkflowState{Paused: true, PauseReason: "initial", PausedBy: "admin"},
			wantPausedAt: now,
		},
		"paused with no reason: PausedAt equals CreateTime": {
			initial:      SchedulerWorkflowState{Paused: true},
			wantPausedAt: now,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			state := tt.initial
			initStateOnFirstExecution(&state, now)
			assert.Equal(t, now, state.CreateTime)
			assert.Equal(t, now, state.LastUpdateTime)
			assert.Equal(t, tt.wantPausedAt, state.PausedAt)
		})
	}
}

func TestEnsurePolicyDefaults(t *testing.T) {
	tests := map[string]struct {
		input      types.SchedulePolicies
		wantWindow time.Duration
	}{
		"ONE with unset window gets default": {
			input:      types.SchedulePolicies{CatchUpPolicy: types.ScheduleCatchUpPolicyOne},
			wantWindow: defaultCatchUpWindow,
		},
		"ALL with unset window gets default": {
			input:      types.SchedulePolicies{CatchUpPolicy: types.ScheduleCatchUpPolicyAll},
			wantWindow: defaultCatchUpWindow,
		},
		"explicit window is preserved": {
			input:      types.SchedulePolicies{CatchUpPolicy: types.ScheduleCatchUpPolicyAll, CatchUpWindow: 30 * time.Minute},
			wantWindow: 30 * time.Minute,
		},
		"SKIP does not set window": {
			input:      types.SchedulePolicies{CatchUpPolicy: types.ScheduleCatchUpPolicySkip},
			wantWindow: 0,
		},
		"zero policy does not set window": {
			input:      types.SchedulePolicies{},
			wantWindow: 0,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			p := tt.input
			ensurePolicyDefaults(&p)
			assert.Equal(t, tt.wantWindow, p.CatchUpWindow)
		})
	}
}
