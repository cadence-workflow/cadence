// Copyright (c) 2017 Uber Technologies, Inc.
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in
// all copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
// THE SOFTWARE.

package host

import (
	"errors"
	"fmt"

	"github.com/uber/cadence/common/membership"
)

type simpleResolver struct {
	serviceName string
	hostInfo    membership.HostInfo
	resolvers   map[string]*simpleHashring
}

// newSimpleHashrings returns one ring per service. Every in-process host gets a resolver over the same rings.
func newSimpleHashrings(hosts map[string][]membership.HostInfo) map[string]*simpleHashring {
	rings := make(map[string]*simpleHashring, len(hosts))
	for service, hostList := range hosts {
		rings[service] = newSimpleHashring(hostList)
	}
	return rings
}

// newSharedRingResolver returns a resolver for currentHost over rings that other in-process services can share.
func newSharedRingResolver(serviceName string, rings map[string]*simpleHashring, currentHost membership.HostInfo) membership.Resolver {
	return &simpleResolver{
		serviceName: serviceName,
		hostInfo:    currentHost,
		resolvers:   rings,
	}
}

// Start joins the ring of this host's service. Like ringpop, it runs after the host starts serving requests.
func (s *simpleResolver) Start() {
	if ring, ok := s.resolvers[s.serviceName]; ok {
		ring.addHost(s.hostInfo)
	}
}

func (s *simpleResolver) Stop() {
}

// EvictSelf leaves the ring, so that other hosts take over this host's work while it shuts down.
func (s *simpleResolver) EvictSelf() error {
	if ring, ok := s.resolvers[s.serviceName]; ok {
		ring.removeHost(s.hostInfo)
	}
	return nil
}

func (s *simpleResolver) WhoAmI() (membership.HostInfo, error) {
	return s.hostInfo, nil
}

func (s *simpleResolver) Subscribe(service string, name string, notifyChannel chan<- *membership.ChangedEvent) error {
	if ring, ok := s.resolvers[service]; ok {
		return ring.AddListener(s.listenerName(name), notifyChannel)
	}
	return nil
}

func (s *simpleResolver) Unsubscribe(service string, name string) error {
	if ring, ok := s.resolvers[service]; ok {
		return ring.RemoveListener(s.listenerName(name))
	}
	return nil
}

// listenerName makes subscriber names unique across hosts, because every host of a service subscribes with the same names.
func (s *simpleResolver) listenerName(name string) string {
	return s.hostInfo.Identity() + "/" + name
}

func (s *simpleResolver) Lookup(service string, key string) (membership.HostInfo, error) {
	resolver, ok := s.resolvers[service]
	if !ok {
		return membership.HostInfo{}, fmt.Errorf("cannot lookup host for service %q", service)
	}
	return resolver.Lookup(key)
}

func (s *simpleResolver) LookupN(service string, key string, n int) ([]membership.HostInfo, error) {
	resolver, ok := s.resolvers[service]
	if !ok {
		return nil, fmt.Errorf("cannot lookup host for service %q", service)
	}
	return resolver.LookupN(key, n)
}

func (s *simpleResolver) MemberCount(service string) (int, error) {
	members, err := s.Members(service)
	return len(members), err
}

func (s *simpleResolver) Members(service string) ([]membership.HostInfo, error) {
	resolver, ok := s.resolvers[service]
	if !ok {
		return nil, fmt.Errorf("cannot lookup host for service %q", service)
	}
	return resolver.Members(), nil
}

func (s *simpleResolver) LookupByAddress(service string, address string) (membership.HostInfo, error) {
	resolver, ok := s.resolvers[service]
	if !ok {
		return membership.HostInfo{}, fmt.Errorf("cannot lookup host for service %q", service)
	}
	for _, m := range resolver.Members() {
		if belongs, err := m.Belongs(address); err == nil && belongs {
			return m, nil
		}
	}

	return membership.HostInfo{}, errors.New("host not found")
}
