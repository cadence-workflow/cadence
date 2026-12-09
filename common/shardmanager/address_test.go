package shardmanager

import (
	"testing"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/spectatorclient"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uber/cadence/common/membership"
)

func TestExecutorMetadata(t *testing.T) {
	assert.Equal(t, map[string]string{
		"hostIP":   "10.0.0.1",
		"tchannel": "7933",
		"grpc":     "7833",
	}, ExecutorMetadata("10.0.0.1", 7933, 7833))
}

func TestExecutorMetadata_RoundTrip(t *testing.T) {
	tests := []struct {
		name         string
		hostIP       string
		tchannelPort uint16
		grpcPort     uint16
		wantAddress  string
	}{
		{
			name:         "ipv4",
			hostIP:       "10.0.0.1",
			tchannelPort: 7933,
			grpcPort:     7833,
			wantAddress:  "10.0.0.1:7933",
		},
		{
			name:         "ipv6",
			hostIP:       "::1",
			tchannelPort: 7933,
			grpcPort:     7833,
			wantAddress:  "[::1]:7933",
		},
		{
			name:         "max ports",
			hostIP:       "127.0.0.1",
			tchannelPort: 65535,
			grpcPort:     65535,
			wantAddress:  "127.0.0.1:65535",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			owner := &spectatorclient.ShardOwner{
				ExecutorID: "executor-1",
				Metadata:   ExecutorMetadata(tt.hostIP, tt.tchannelPort, tt.grpcPort),
			}

			host, err := HostInfoFromOwner(owner)
			require.NoError(t, err)

			want := membership.NewDetailedHostInfo(tt.wantAddress, "executor-1", membership.PortMap{
				membership.PortTchannel: tt.tchannelPort,
				membership.PortGRPC:     tt.grpcPort,
			})
			assert.Equal(t, want, host)

			ringHost := membership.NewDetailedHostInfo(tt.wantAddress, "ring-identity", membership.PortMap{
				membership.PortTchannel: tt.tchannelPort,
			})
			belongs, err := ringHost.Belongs(host.GetAddress())
			require.NoError(t, err)
			assert.True(t, belongs, "the shard owner should resolve to the ring member with the same ip:tchannel")
		})
	}
}

func TestHostInfoFromOwner(t *testing.T) {
	tests := []struct {
		name         string
		owner        *spectatorclient.ShardOwner
		wantErr      string
		wantAddress  string
		wantTChannel string
		wantGRPC     string
	}{
		{
			name: "all keys",
			owner: &spectatorclient.ShardOwner{
				ExecutorID: "executor-1",
				Metadata:   map[string]string{"hostIP": "127.0.0.1", "tchannel": "7933", "grpc": "7833"},
			},
			wantAddress:  "127.0.0.1:7933",
			wantTChannel: "127.0.0.1:7933",
			wantGRPC:     "127.0.0.1:7833",
		},
		{
			name: "missing grpc port leaves it unset",
			owner: &spectatorclient.ShardOwner{
				ExecutorID: "executor-1",
				Metadata:   map[string]string{"hostIP": "127.0.0.1", "tchannel": "7933"},
			},
			wantAddress:  "127.0.0.1:7933",
			wantTChannel: "127.0.0.1:7933",
		},
		{
			name:    "nil owner",
			owner:   nil,
			wantErr: "shard owner is nil",
		},
		{
			name: "missing host IP",
			owner: &spectatorclient.ShardOwner{
				ExecutorID: "executor-1",
				Metadata:   map[string]string{"tchannel": "7933", "grpc": "7833"},
			},
			wantErr: `executor "executor-1": hostIP not found in metadata`,
		},
		{
			name: "empty host IP",
			owner: &spectatorclient.ShardOwner{
				ExecutorID: "executor-1",
				Metadata:   map[string]string{"hostIP": "", "tchannel": "7933"},
			},
			wantErr: `executor "executor-1": hostIP not found in metadata`,
		},
		{
			name: "nil metadata",
			owner: &spectatorclient.ShardOwner{
				ExecutorID: "executor-1",
			},
			wantErr: `executor "executor-1": hostIP not found in metadata`,
		},
		{
			name: "missing tchannel port",
			owner: &spectatorclient.ShardOwner{
				ExecutorID: "executor-1",
				Metadata:   map[string]string{"hostIP": "127.0.0.1", "grpc": "7833"},
			},
			wantErr: `executor "executor-1": tchannel port not found in metadata`,
		},
		{
			name: "non-numeric tchannel port",
			owner: &spectatorclient.ShardOwner{
				ExecutorID: "executor-1",
				Metadata:   map[string]string{"hostIP": "127.0.0.1", "tchannel": "abc"},
			},
			wantErr: `executor "executor-1": invalid tchannel port "abc"`,
		},
		{
			name: "tchannel port out of range",
			owner: &spectatorclient.ShardOwner{
				ExecutorID: "executor-1",
				Metadata:   map[string]string{"hostIP": "127.0.0.1", "tchannel": "65536"},
			},
			wantErr: `executor "executor-1": invalid tchannel port "65536"`,
		},
		{
			name: "invalid grpc port",
			owner: &spectatorclient.ShardOwner{
				ExecutorID: "executor-1",
				Metadata:   map[string]string{"hostIP": "127.0.0.1", "tchannel": "7933", "grpc": "-1"},
			},
			wantErr: `executor "executor-1": invalid grpc port "-1"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			host, err := HostInfoFromOwner(tt.owner)
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				assert.Equal(t, membership.HostInfo{}, host)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantAddress, host.GetAddress())
			assert.Equal(t, tt.owner.ExecutorID, host.Identity())

			tchannel, err := host.GetNamedAddress(membership.PortTchannel)
			require.NoError(t, err)
			assert.Equal(t, tt.wantTChannel, tchannel)

			grpc, err := host.GetNamedAddress(membership.PortGRPC)
			if tt.wantGRPC == "" {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantGRPC, grpc)
		})
	}
}
