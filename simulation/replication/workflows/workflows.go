package workflows

import (
	"github.com/uber/cadence/simulation/replication/workflows/activityloop"
	"github.com/uber/cadence/simulation/replication/workflows/chain"
	"github.com/uber/cadence/simulation/replication/workflows/childactivityloop"
	"github.com/uber/cadence/simulation/replication/workflows/childworkflowloop"
	"github.com/uber/cadence/simulation/replication/workflows/noop"
	"github.com/uber/cadence/simulation/replication/workflows/query"
	"github.com/uber/cadence/simulation/replication/workflows/retryactivityfailover"
	"github.com/uber/cadence/simulation/replication/workflows/stickydecisionfailover"
	"github.com/uber/cadence/simulation/replication/workflows/timeractivityloop"
)

// Add workflows and activities to this map to register them with the worker.
var (
	Workflows = func(clusterName string) map[string]any {
		queryWFRunner := &query.Runner{ClusterName: clusterName}
		childWorkflowLoopRunner := &childworkflowloop.Runner{ClusterName: clusterName}
		return map[string]any{
			"timer-activity-loop-workflow":      timeractivityloop.Workflow,
			"activity-loop-workflow":            activityloop.Workflow,
			"query-workflow":                    queryWFRunner.Workflow,
			"child-activity-loop-workflow":      childactivityloop.Workflow,
			"child-workflow-loop":               childWorkflowLoopRunner.Workflow,
			"activity-retry-failover-workflow":  retryactivityfailover.Workflow,
			"sticky-decision-failover-workflow": stickydecisionfailover.Workflow,
			"noop-workflow":                     noop.Workflow,
			"chain-workflow":                    chain.Workflow,
		}
	}
	Activities = map[string]any{
		"timer-activity-loop-format-string-activity": timeractivityloop.FormatStringActivity,
		"activity-loop-format-string-activity":       activityloop.FormatStringActivity,
		"fail-on-first-attempt-activity":             retryactivityfailover.FailOnFirstAttemptActivity,
	}
)
