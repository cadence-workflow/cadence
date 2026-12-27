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
	"slices"
	"strings"
	"sync"

	"github.com/dgryski/go-farm"

	"github.com/uber/cadence/common/membership"
)

// simpleHashring is shared by all in-process services, so a host that joins or leaves is seen by all of them.
// Lookup hashes modulo the member count, so any membership change moves most keys, while ringpop moves about 1/N.
type simpleHashring struct {
	mu sync.RWMutex
	// hosts is sorted by identity, so a key's owner depends only on which hosts are in the ring. It is replaced,
	// never changed in place, so slices returned by Members stay valid.
	hosts     []membership.HostInfo
	listeners map[string]chan<- *membership.ChangedEvent
	hashfunc  func([]byte) uint32
}

// newSimpleHashring returns a ring with the given hosts. Hosts join and leave it when they start and stop.
func newSimpleHashring(hosts []membership.HostInfo) *simpleHashring {
	return &simpleHashring{
		hosts:     slices.SortedFunc(slices.Values(hosts), byIdentity),
		listeners: make(map[string]chan<- *membership.ChangedEvent),
		hashfunc:  farm.Fingerprint32,
	}
}

// addHost adds the host and notifies listeners. It does nothing if the host is already in the ring.
func (s *simpleHashring) addHost(host membership.HostInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, found := slices.BinarySearchFunc(s.hosts, host, byIdentity)
	if found {
		return
	}
	s.hosts = slices.Insert(slices.Clone(s.hosts), i, host)
	s.notifyLocked(&membership.ChangedEvent{HostsAdded: []string{host.Identity()}})
}

// removeHost removes the host and notifies listeners. It does nothing if the host is not in the ring.
func (s *simpleHashring) removeHost(host membership.HostInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, found := slices.BinarySearchFunc(s.hosts, host, byIdentity)
	if !found {
		return
	}
	s.hosts = slices.Delete(slices.Clone(s.hosts), i, i+1)
	s.notifyLocked(&membership.ChangedEvent{HostsRemoved: []string{host.Identity()}})
}

// notifyLocked sends the event to every listener without blocking, like the ringpop hashring. s.mu must be held.
func (s *simpleHashring) notifyLocked(event *membership.ChangedEvent) {
	for _, ch := range s.listeners {
		select {
		case ch <- event:
		default:
			// A busy listener misses this event. The shard controller still sees the change at its next periodic acquire.
		}
	}
}

// byIdentity is the sort order of simpleHashring.hosts.
func byIdentity(a, b membership.HostInfo) int {
	return strings.Compare(a.Identity(), b.Identity())
}

func (s *simpleHashring) Lookup(key string) (membership.HostInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.hosts) == 0 {
		return membership.HostInfo{}, membership.ErrInsufficientHosts
	}
	hash := int(s.hashfunc([]byte(key)))
	idx := hash % len(s.hosts)
	return s.hosts[idx], nil
}

// LookupN returns up to n hosts for the given key using consecutive slots in
// the ring, wrapping around if needed.
func (s *simpleHashring) LookupN(key string, n int) ([]membership.HostInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.hosts) == 0 {
		return nil, membership.ErrInsufficientHosts
	}
	hash := int(s.hashfunc([]byte(key)))
	start := hash % len(s.hosts)
	count := n
	if count > len(s.hosts) {
		count = len(s.hosts)
	}
	result := make([]membership.HostInfo, count)
	for i := range count {
		result[i] = s.hosts[(start+i)%len(s.hosts)]
	}
	return result, nil
}

func (s *simpleHashring) AddListener(name string, notifyChannel chan<- *membership.ChangedEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listeners[name] = notifyChannel
	return nil
}

func (s *simpleHashring) RemoveListener(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.listeners, name)
	return nil
}

func (s *simpleHashring) MemberCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.hosts)
}

func (s *simpleHashring) Members() []membership.HostInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hosts
}
