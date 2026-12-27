package workflow

import (
	"time"

	"go.uber.org/cadence/worker"
	"go.uber.org/cadence/workflow"
)

func RegisterWorker(w worker.Registry) {
	w.RegisterWorkflow(SimulationWorkflow)
}

// SimulationWorkflow sleeps 1s numSleeps times. When leftoverTimer is set, it also starts a timer of that length and
// never waits for it, so the timer fires after the workflow closed. One such timer is enough: history keeps a timer
// task only for the earliest pending timer of a workflow, so more of them would add no timer tasks.
func SimulationWorkflow(ctx workflow.Context, numSleeps int, leftoverTimer time.Duration) error {
	if leftoverTimer > 0 {
		workflow.NewTimer(ctx, leftoverTimer)
	}
	for i := 0; i < numSleeps; i++ {
		workflow.Sleep(ctx, time.Second)
	}
	return nil
}
