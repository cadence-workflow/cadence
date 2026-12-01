// Copyright (c) 2021 Uber Technologies, Inc.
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

package rpc

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/yarpc/api/peer"
	"go.uber.org/yarpc/api/transport"
	"go.uber.org/yarpc/peer/direct"
	"go.uber.org/yarpc/peer/hostport"
	"go.uber.org/yarpc/yarpcerrors"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/membership"
	"github.com/uber/cadence/common/metrics"
)

const (
	peerIdleTimeout   = 5 * time.Minute
	peerSweepInterval = time.Minute
)

// directPeerChooser is a peer.Chooser that chooses a peer based on the shard key.
type directPeerChooser struct {
	status               int32
	logger               log.Logger
	scope                metrics.Scope
	t                    peer.Transport
	timeSource           clock.TimeSource
	enableConnRetainMode dynamicproperties.BoolPropertyFn
	legacyChooser        peer.Chooser
	legacyChooserErr     error
	mu                   sync.RWMutex
	peers                map[string]*cachedPeer
	stopCh               chan struct{}
	sweeperWG            sync.WaitGroup
}

type cachedPeer struct {
	peer     peer.Peer
	inFlight atomic.Int64
	lastUsed atomic.Int64
	onFinish func(error)
}

func (*cachedPeer) NotifyStatusChanged(peer.Identifier) {}

func newDirectChooser(
	serviceName string,
	t peer.Transport,
	logger log.Logger,
	metricsCl metrics.Client,
	enableConnRetainMode dynamicproperties.BoolPropertyFn,
) *directPeerChooser {
	dpc := &directPeerChooser{
		logger:               logger.WithTags(tag.DestService(serviceName)),
		scope:                metricsCl.Scope(metrics.P2PRPCPeerChooserScope).Tagged(metrics.DestServiceTag(serviceName)),
		t:                    t,
		timeSource:           clock.NewRealTimeSource(),
		enableConnRetainMode: enableConnRetainMode,
		peers:                make(map[string]*cachedPeer),
		stopCh:               make(chan struct{}),
	}

	if dpc.enableConnRetainMode == nil {
		dpc.enableConnRetainMode = func(opts ...dynamicproperties.FilterOption) bool { return false }
	}

	return dpc
}

// Start statisfies the peer.Chooser interface.
func (g *directPeerChooser) Start() (err error) {
	if !atomic.CompareAndSwapInt32(&g.status, common.DaemonStatusInitialized, common.DaemonStatusStarted) {
		return nil
	}

	defer func() {
		if err != nil {
			g.logger.Error("direct peer chooser failed to start", tag.Error(err))
			return
		}
		g.logger.Info("direct peer chooser started")
	}()

	g.sweeperWG.Add(1)
	go g.sweepIdlePeers()

	if !g.enableConnRetainMode() {
		c, ok := g.getLegacyChooser()
		if ok {
			return c.Start()
		}

		return fmt.Errorf("failed to start direct peer chooser because direct peer chooser initialization failed, err: %v", g.legacyChooserErr)
	}

	return nil
}

// Stop statisfies the peer.Chooser interface.
func (g *directPeerChooser) Stop() error {
	if !atomic.CompareAndSwapInt32(&g.status, common.DaemonStatusStarted, common.DaemonStatusStopped) {
		return nil
	}

	var err error
	// Stop legacy chooser if it was initialized
	if g.legacyChooser != nil {
		err = g.legacyChooser.Stop()
	}

	close(g.stopCh)
	g.sweeperWG.Wait()

	g.logger.Info("direct peer chooser stopped", tag.Error(err))
	return err
}

// IsRunning statisfies the peer.Chooser interface.
func (g *directPeerChooser) IsRunning() bool {
	if atomic.LoadInt32(&g.status) != common.DaemonStatusStarted {
		return false
	}

	if !g.enableConnRetainMode() {
		c, ok := g.getLegacyChooser()
		if ok {
			return c.IsRunning()
		}
		return false
	}

	return true // no-op
}

// Choose returns an existing peer for the shard key.
// ShardKey is {host}:{port} of the peer. It could be tchannel or grpc address.
func (g *directPeerChooser) Choose(ctx context.Context, req *transport.Request) (peer peer.Peer, onFinish func(error), err error) {
	if !g.enableConnRetainMode() {
		return g.chooseFromLegacyDirectPeerChooser(ctx, req)
	}

	if req.ShardKey == "" {
		return nil, nil, yarpcerrors.InvalidArgumentErrorf("chooser requires ShardKey to be non-empty")
	}

	g.mu.RLock()
	cp, ok := g.peers[req.ShardKey]
	if ok {
		cp.inFlight.Add(1)
		g.mu.RUnlock()
		return cp.peer, cp.onFinish, nil
	}
	g.mu.RUnlock()

	// peer is not cached, add new peer
	cp, err = g.addPeer(req.ShardKey)
	if err != nil {
		return nil, nil, yarpcerrors.InternalErrorf("failed to add peer for shard key %v, err: %v", req.ShardKey, err)
	}

	return cp.peer, cp.onFinish, nil
}

func (g *directPeerChooser) UpdatePeers(string, []membership.HostInfo) {}

func (g *directPeerChooser) addPeer(addr string) (*cachedPeer, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if cp, ok := g.peers[addr]; ok {
		cp.inFlight.Add(1)
		return cp, nil
	}

	cp := &cachedPeer{}
	cp.onFinish = func(error) {
		cp.lastUsed.Store(g.timeSource.Now().UnixNano())
		cp.inFlight.Add(-1)
	}
	p, err := g.t.RetainPeer(hostport.Identify(addr), cp)
	if err != nil {
		return nil, err
	}
	cp.peer = p
	cp.inFlight.Store(1)
	g.peers[addr] = cp
	g.logger.Info("added peer to direct peer chooser", tag.Address(addr))
	g.scope.IncCounter(metrics.P2PPeerAdded)
	g.scope.UpdateGauge(metrics.P2PPeersCount, float64(len(g.peers)))
	return cp, nil
}

func (g *directPeerChooser) sweepIdlePeers() {
	defer g.sweeperWG.Done()
	ticker := g.timeSource.NewTicker(peerSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-g.stopCh:
			return
		case <-ticker.Chan():
			g.releaseIdlePeers()
		}
	}
}

func (g *directPeerChooser) releaseIdlePeers() {
	now := g.timeSource.Now().UnixNano()
	g.mu.Lock()
	defer g.mu.Unlock()
	for addr, cp := range g.peers {
		if cp.inFlight.Load() != 0 {
			continue
		}
		idle := time.Duration(now - cp.lastUsed.Load())
		if idle < peerIdleTimeout {
			continue
		}
		if err := g.t.ReleasePeer(cp.peer, cp); err != nil {
			g.logger.Error("failed to release peer", tag.Error(err), tag.Address(addr))
		}
		delete(g.peers, addr)
		g.logger.Info("removed peer from direct peer chooser", tag.Address(addr), tag.Duration(idle))
		g.scope.IncCounter(metrics.P2PPeerRemoved)
		g.scope.UpdateGauge(metrics.P2PPeersCount, float64(len(g.peers)))
	}
}

func (g *directPeerChooser) chooseFromLegacyDirectPeerChooser(ctx context.Context, req *transport.Request) (peer.Peer, func(error), error) {
	c, ok := g.getLegacyChooser()
	if !ok {
		return nil, nil, yarpcerrors.InternalErrorf("failed to get legacy direct peer chooser, err: %v", g.legacyChooserErr)
	}

	return c.Choose(ctx, req)
}

func (g *directPeerChooser) getLegacyChooser() (peer.Chooser, bool) {
	g.mu.RLock()

	if g.legacyChooser != nil {
		// Legacy chooser already created, return it
		g.mu.RUnlock()
		return g.legacyChooser, true
	}

	if g.legacyChooserErr != nil {
		// There was an error creating the legacy chooser, return false
		g.mu.RUnlock()
		return nil, false
	}

	g.mu.RUnlock()

	g.mu.Lock()
	g.legacyChooser, g.legacyChooserErr = direct.New(direct.Configuration{}, g.t)
	g.mu.Unlock()

	if g.legacyChooserErr != nil {
		g.logger.Error("failed to create legacy direct peer chooser", tag.Error(g.legacyChooserErr))
		return nil, false
	}

	if atomic.LoadInt32(&g.status) == common.DaemonStatusStarted {
		// Start the legacy chooser if the current chooser is already started
		if err := g.legacyChooser.Start(); err != nil {
			g.logger.Error("failed to start legacy direct peer chooser", tag.Error(err))
			return nil, false
		}
	}

	return g.legacyChooser, true
}
