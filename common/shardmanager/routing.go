package shardmanager

import (
	"context"
	"time"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient"

	"github.com/uber/cadence/common/membership"
	"github.com/uber/cadence/common/metrics"
)

const (
	RoutingPathHashRing         = "hash_ring"
	RoutingPathShardDistributor = "shard_distributor"
)

const lookupOwnerTimeout = time.Second

// EmitRoutingPath counts one lookup routed through a path
func EmitRoutingPath(scope metrics.Scope, path string) {
	scope.Tagged(metrics.RoutingPathTag(path)).IncCounter(metrics.ShardDistributorResolverLookups)
}

// LookupOwner asks the spectator for the owner of shardKey, with a one second timeout.
// TODO: cache the host infos, building them on every lookup parses the owner's metadata each time.
func LookupOwner(spectator spectatorclient.Spectator, shardKey string) (membership.HostInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), lookupOwnerTimeout)
	defer cancel()
	owner, err := spectator.GetShardOwner(ctx, shardKey)
	if err != nil {
		return membership.HostInfo{}, err
	}
	return HostInfoFromOwner(owner)
}
