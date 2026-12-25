package host

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uber/cadence/common/membership"
)

func TestPeerProvider(t *testing.T) {
	hostA := membership.NewHostInfo("127.0.0.1:1")
	hostB := membership.NewHostInfo("127.0.0.1:2")
	frontend := membership.NewHostInfo("127.0.0.1:3")
	ctx := context.Background()

	tests := []struct {
		name string
		// run acts on the providers of hostA (history), hostB (history) and frontend. It returns the
		// events that hostA's history handler got.
		run         func(t *testing.T, a, b, f *peerProvider)
		wantHistory []membership.HostInfo
		wantEvents  []membership.ChangedEvent
	}{
		{
			name: "nobody joined",
			run:  func(t *testing.T, a, b, f *peerProvider) {},
		},
		{
			name: "members are per service",
			run: func(t *testing.T, a, b, f *peerProvider) {
				require.NoError(t, a.Start(ctx))
				require.NoError(t, f.Start(ctx))
				require.NoError(t, b.Start(ctx))
			},
			wantHistory: []membership.HostInfo{hostA, hostB},
			wantEvents: []membership.ChangedEvent{
				{HostsAdded: []string{"127.0.0.1:1"}},
				{HostsAdded: []string{"127.0.0.1:2"}},
			},
		},
		{
			name: "stop leaves and is safe to repeat",
			run: func(t *testing.T, a, b, f *peerProvider) {
				require.NoError(t, a.Start(ctx))
				require.NoError(t, b.Start(ctx))
				require.NoError(t, b.Stop(ctx))
				require.NoError(t, b.Stop(ctx))
			},
			wantHistory: []membership.HostInfo{hostA},
			wantEvents: []membership.ChangedEvent{
				{HostsAdded: []string{"127.0.0.1:1"}},
				{HostsAdded: []string{"127.0.0.1:2"}},
				{HostsRemoved: []string{"127.0.0.1:2"}},
			},
		},
		{
			name: "self evict leaves, and the host still gets events",
			run: func(t *testing.T, a, b, f *peerProvider) {
				require.NoError(t, a.Start(ctx))
				require.NoError(t, a.SelfEvict())
				require.NoError(t, b.Start(ctx))
			},
			wantHistory: []membership.HostInfo{hostB},
			wantEvents: []membership.ChangedEvent{
				{HostsAdded: []string{"127.0.0.1:1"}},
				{HostsRemoved: []string{"127.0.0.1:1"}},
				{HostsAdded: []string{"127.0.0.1:2"}},
			},
		},
		{
			name: "a host that joins again is a member again",
			run: func(t *testing.T, a, b, f *peerProvider) {
				require.NoError(t, a.Start(ctx))
				require.NoError(t, a.Stop(ctx))
				require.NoError(t, a.Start(ctx))
			},
			wantHistory: []membership.HostInfo{hostA},
			wantEvents: []membership.ChangedEvent{
				{HostsAdded: []string{"127.0.0.1:1"}},
				{HostsRemoved: []string{"127.0.0.1:1"}},
				{HostsAdded: []string{"127.0.0.1:1"}},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			list := newMemberList()
			a := list.newPeerProvider("history", hostA)
			b := list.newPeerProvider("history", hostB)
			f := list.newPeerProvider("frontend", frontend)
			var events []membership.ChangedEvent
			require.NoError(t, a.Subscribe("history", func(e membership.ChangedEvent) { events = append(events, e) }))
			// frontend events must not reach the history handler
			require.NoError(t, f.Subscribe("frontend", func(membership.ChangedEvent) {}))

			tt.run(t, a, b, f)

			got, err := b.GetMembers("history")
			require.NoError(t, err)
			assert.ElementsMatch(t, tt.wantHistory, got)
			assert.Equal(t, tt.wantEvents, events)
		})
	}
}

func TestPeerProviderWhoAmI(t *testing.T) {
	self := membership.NewHostInfo("127.0.0.1:1")
	got, err := newMemberList().newPeerProvider("history", self).WhoAmI()
	require.NoError(t, err)
	assert.Equal(t, self, got)
}
