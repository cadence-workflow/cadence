package shardmanager

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/uber-go/tally"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common/membership"
	"github.com/uber/cadence/common/metrics"
)

func TestEmitRoutingPath(t *testing.T) {
	for _, path := range []string{RoutingPathHashRing, RoutingPathShardDistributor} {
		t.Run(path, func(t *testing.T) {
			testScope := tally.NewTestScope("", nil)
			metricsClient := metrics.NewClient(testScope, metrics.Matching, metrics.MigrationConfig{})

			EmitRoutingPath(metricsClient.Scope(metrics.ShardDistributorResolverScope), path)

			counters := testScope.Snapshot().Counters()
			require.Len(t, counters, 1)
			for _, counter := range counters {
				assert.Equal(t, "shard_distributor_resolver_lookups", counter.Name())
				assert.Equal(t, path, counter.Tags()["routing_path"])
				assert.Equal(t, int64(1), counter.Value())
			}
		})
	}
}

func TestLookupOwner(t *testing.T) {
	spectatorErr := errors.New("spectator unavailable")
	tests := []struct {
		name        string
		owner       *spectatorclient.ShardOwner
		err         error
		wantErr     error
		wantErrText string
		wantAddress string
	}{
		{
			name: "owner found",
			owner: &spectatorclient.ShardOwner{
				ExecutorID: "executor-1",
				Metadata:   ExecutorMetadata("127.0.0.1", 7933, 7833),
			},
			wantAddress: "127.0.0.1:7933",
		},
		{
			name:    "spectator error is returned as is",
			err:     spectatorErr,
			wantErr: spectatorErr,
		},
		{
			name: "owner with bad metadata",
			owner: &spectatorclient.ShardOwner{
				ExecutorID: "executor-1",
				Metadata:   map[string]string{MetadataKeyHostIP: "127.0.0.1"},
			},
			wantErrText: "tchannel port not found in metadata",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spectator := spectatorclient.NewMockSpectator(gomock.NewController(t))
			spectator.EXPECT().GetShardOwner(gomock.Any(), "7").DoAndReturn(
				func(ctx context.Context, _ string) (*spectatorclient.ShardOwner, error) {
					deadline, ok := ctx.Deadline()
					require.True(t, ok, "the lookup should have a deadline")
					remaining := time.Until(deadline)
					assert.True(t, remaining > 0 && remaining <= lookupOwnerTimeout, "remaining %v", remaining)
					return tt.owner, tt.err
				})

			host, err := LookupOwner(spectator, "7")
			switch {
			case tt.wantErr != nil:
				assert.Same(t, tt.wantErr, err)
				assert.Equal(t, membership.HostInfo{}, host)
			case tt.wantErrText != "":
				assert.ErrorContains(t, err, tt.wantErrText)
				assert.Equal(t, membership.HostInfo{}, host)
			default:
				require.NoError(t, err)
				assert.Equal(t, tt.wantAddress, host.GetAddress())
				assert.Equal(t, "executor-1", host.Identity())
			}
		})
	}
}
