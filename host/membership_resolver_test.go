package host

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uber/cadence/common/membership"
	"github.com/uber/cadence/common/service"
)

// TestSharedRingResolver checks that hosts join and leave a shared ring and that other hosts are notified.
func TestSharedRingResolver(t *testing.T) {
	hostA, hostB := newHost(7201), newHost(7202)
	tests := []struct {
		name        string
		initial     []membership.HostInfo
		act         func(a, b membership.Resolver)
		wantMembers []membership.HostInfo
		// wantEvent is what host B's listener receives, nil for nothing
		wantEvent *membership.ChangedEvent
	}{
		{
			name:        "start joins the ring in identity order",
			initial:     []membership.HostInfo{hostB},
			act:         func(a, _ membership.Resolver) { a.Start() },
			wantMembers: []membership.HostInfo{hostA, hostB},
			wantEvent:   &membership.ChangedEvent{HostsAdded: []string{hostA.Identity()}},
		},
		{
			name:        "start of a host in the ring does nothing",
			initial:     []membership.HostInfo{hostA, hostB},
			act:         func(a, _ membership.Resolver) { a.Start() },
			wantMembers: []membership.HostInfo{hostA, hostB},
		},
		{
			name:        "evict self leaves the ring",
			initial:     []membership.HostInfo{hostA, hostB},
			act:         func(a, _ membership.Resolver) { require.NoError(t, a.EvictSelf()) },
			wantMembers: []membership.HostInfo{hostB},
			wantEvent:   &membership.ChangedEvent{HostsRemoved: []string{hostA.Identity()}},
		},
		{
			name:        "evict self of a host not in the ring does nothing",
			initial:     []membership.HostInfo{hostB},
			act:         func(a, _ membership.Resolver) { require.NoError(t, a.EvictSelf()) },
			wantMembers: []membership.HostInfo{hostB},
		},
		{
			name:    "unsubscribed listener is not notified",
			initial: []membership.HostInfo{hostA, hostB},
			act: func(a, b membership.Resolver) {
				require.NoError(t, b.Unsubscribe(service.History, "shard-controller"))
				require.NoError(t, a.EvictSelf())
			},
			wantMembers: []membership.HostInfo{hostB},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rings := newSimpleHashrings(map[string][]membership.HostInfo{service.History: tt.initial})
			a := newSharedRingResolver(service.History, rings, hostA)
			b := newSharedRingResolver(service.History, rings, hostB)
			events := make(chan *membership.ChangedEvent, 1)
			require.NoError(t, b.Subscribe(service.History, "shard-controller", events))
			// every host subscribes with the same name, and that must not replace host B's listener
			require.NoError(t, a.Subscribe(service.History, "shard-controller", make(chan *membership.ChangedEvent, 1)))

			tt.act(a, b)

			members, err := b.Members(service.History)
			require.NoError(t, err)
			assert.Equal(t, tt.wantMembers, members)
			select {
			case event := <-events:
				assert.Equal(t, tt.wantEvent, event)
			default:
				assert.Nil(t, tt.wantEvent)
			}
		})
	}
}

// TestSimpleHashringLookupEmpty checks the error when every host has left the ring.
func TestSimpleHashringLookupEmpty(t *testing.T) {
	_, err := newSimpleHashring(nil).Lookup("key")
	assert.ErrorIs(t, err, membership.ErrInsufficientHosts)
}
