package host

import (
	"context"
	"sort"
	"sync"

	"github.com/uber/cadence/common/membership"
)

// memberList is the member list of one test cluster. All in-process services of the cluster share it.
type memberList struct {
	mu sync.Mutex
	// members maps service name to the address of each running host of that service.
	members map[string]map[string]membership.HostInfo
	// providers are the joined providers, which get the change events.
	providers map[*peerProvider]struct{}
}

// peerProvider is an in-memory membership.PeerProvider for one host. It lets tests add and remove hosts
// while the production resolver and hashring run on top of it.
type peerProvider struct {
	list    *memberList
	service string
	self    membership.HostInfo
	// handlers maps service name to the subscriber of that service. Guarded by list.mu.
	handlers map[string]func(membership.ChangedEvent)
}

var _ membership.PeerProvider = (*peerProvider)(nil)

// newMemberList returns an empty member list.
func newMemberList() *memberList {
	return &memberList{
		members:   map[string]map[string]membership.HostInfo{},
		providers: map[*peerProvider]struct{}{},
	}
}

// newPeerProvider returns the provider of the host self, which runs the given service.
func (l *memberList) newPeerProvider(service string, self membership.HostInfo) *peerProvider {
	return &peerProvider{
		list:     l,
		service:  service,
		self:     self,
		handlers: map[string]func(membership.ChangedEvent){},
	}
}

// Start joins the host to the member list.
func (p *peerProvider) Start(context.Context) error {
	l := p.list
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.members[p.service]; !ok {
		l.members[p.service] = map[string]membership.HostInfo{}
	}
	l.members[p.service][p.self.GetAddress()] = p.self
	l.providers[p] = struct{}{}
	l.notify(p.service, membership.ChangedEvent{HostsAdded: []string{p.self.GetAddress()}})
	return nil
}

// Stop removes the host from the member list. It is safe to call more than once, because the
// hashring and the resolver both stop the provider.
func (p *peerProvider) Stop(context.Context) error {
	if err := p.SelfEvict(); err != nil {
		return err
	}
	p.list.mu.Lock()
	defer p.list.mu.Unlock()
	delete(p.list.providers, p)
	return nil
}

// GetMembers returns the hosts of the service, sorted by address.
func (p *peerProvider) GetMembers(service string) ([]membership.HostInfo, error) {
	p.list.mu.Lock()
	defer p.list.mu.Unlock()
	hosts := make([]membership.HostInfo, 0, len(p.list.members[service]))
	for _, h := range p.list.members[service] {
		hosts = append(hosts, h)
	}
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].GetAddress() < hosts[j].GetAddress() })
	return hosts, nil
}

// WhoAmI returns the host of this provider.
func (p *peerProvider) WhoAmI() (membership.HostInfo, error) {
	return p.self, nil
}

// SelfEvict removes the host from the member list while the host keeps running, like a host that
// shuts down gracefully. The provider still gets events, so its own ring drops the host.
func (p *peerProvider) SelfEvict() error {
	l := p.list
	l.mu.Lock()
	defer l.mu.Unlock()
	if _, ok := l.members[p.service][p.self.GetAddress()]; !ok {
		return nil
	}
	delete(l.members[p.service], p.self.GetAddress())
	l.notify(p.service, membership.ChangedEvent{HostsRemoved: []string{p.self.GetAddress()}})
	return nil
}

// Subscribe sets the handler that gets the change events of the named service.
func (p *peerProvider) Subscribe(service string, handler func(membership.ChangedEvent)) error {
	p.list.mu.Lock()
	defer p.list.mu.Unlock()
	p.handlers[service] = handler
	return nil
}

// notify calls the handlers of the service on every joined provider. The caller must hold l.mu. The
// hashring handler only signals a channel, so it does not block.
func (l *memberList) notify(service string, event membership.ChangedEvent) {
	for p := range l.providers {
		if handler, ok := p.handlers[service]; ok {
			handler(event)
		}
	}
}
