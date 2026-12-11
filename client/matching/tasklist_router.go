package matching

//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination tasklist_router_mock.go -self_package github.com/uber/cadence/client/matching

import (
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient"

	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/membership"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/service"
	"github.com/uber/cadence/common/shardmanager"
)

// TaskListRouter finds the matching host that owns a task list.
type TaskListRouter interface {
	FromTaskList(domainID, taskListName string) (membership.HostInfo, error)
}

type taskListRouter struct {
	resolver               membership.Resolver
	taskListDifferentiator *TaskListDifferentiator
	spectator              spectatorclient.Spectator
	metricsScope           metrics.Scope
}

func NewTaskListRouter(
	resolver membership.Resolver,
	taskListDifferentiator *TaskListDifferentiator,
	spectator spectatorclient.Spectator,
	logger log.Logger,
	metricsScope metrics.Scope,
) TaskListRouter {
	if spectator == nil {
		logger.Warn("No shard distributor client, routing every task list to the hash ring")
	}
	return &taskListRouter{
		resolver:               resolver,
		taskListDifferentiator: taskListDifferentiator,
		spectator:              spectator,
		metricsScope:           metricsScope,
	}
}

func (r *taskListRouter) FromTaskList(domainID, taskListName string) (membership.HostInfo, error) {
	shard := r.taskListDifferentiator.TaskListShard(domainID, taskListName)
	shardID, onboardedToShardDistributor := shard.ShardID()
	if !onboardedToShardDistributor || r.spectator == nil {
		shardmanager.EmitRoutingPath(r.metricsScope, shardmanager.RoutingPathHashRing)
		return r.resolver.Lookup(service.Matching, taskListName)
	}

	shardmanager.EmitRoutingPath(r.metricsScope, shardmanager.RoutingPathShardDistributor)
	return shardmanager.LookupOwner(r.spectator, shardID)
}
