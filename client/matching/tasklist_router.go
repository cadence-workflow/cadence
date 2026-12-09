package matching

//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination tasklist_router_mock.go -self_package github.com/uber/cadence/client/matching

import (
	"context"
	"time"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient"

	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/membership"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/service"
	"github.com/uber/cadence/common/shardmanager"
)

const (
	routingPathHashRing         = "hash_ring"
	routingPathShardDistributor = "shard_distributor"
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
		r.emitRoutingPathMetric(routingPathHashRing)
		return r.resolver.Lookup(service.Matching, taskListName)
	}

	r.emitRoutingPathMetric(routingPathShardDistributor)
	return r.lookUpInShardDistributor(shardID)
}

// TODO: cache the hostinfos, creating them on every request is relatively expensive (we need to do string parsing etc.)
func (r *taskListRouter) lookUpInShardDistributor(key string) (membership.HostInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	defer cancel()
	owner, err := r.spectator.GetShardOwner(ctx, key)
	if err != nil {
		return membership.HostInfo{}, err
	}
	return shardmanager.HostInfoFromOwner(owner)
}

func (r *taskListRouter) emitRoutingPathMetric(path string) {
	r.metricsScope.Tagged(metrics.RoutingPathTag(path)).IncCounter(metrics.ShardDistributorResolverLookups)
}
