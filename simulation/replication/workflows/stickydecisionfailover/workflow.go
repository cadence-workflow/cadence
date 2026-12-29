package stickydecisionfailover

import (
	"go.uber.org/cadence/workflow"

	"github.com/uber/cadence/simulation/replication/types"
)

const signalName = "complete"

// Workflow waits for a signal after its first decision task completes. The
// first decision sets the sticky task list on the workflow execution, so the
// decision task scheduled by the signal uses the sticky task list.
func Workflow(ctx workflow.Context, input types.WorkflowInput) (types.WorkflowOutput, error) {
	logger := workflow.GetLogger(ctx)
	logger.Sugar().Infof("sticky-decision-failover-workflow started with input: %+v", input)

	var signal string
	workflow.GetSignalChannel(ctx, signalName).Receive(ctx, &signal)

	logger.Sugar().Infof("sticky-decision-failover-workflow received signal %q", signal)
	return types.WorkflowOutput{Count: 1}, nil
}
