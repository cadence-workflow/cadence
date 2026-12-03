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

	"go.uber.org/yarpc/api/peer"
	"go.uber.org/yarpc/api/transport"
	"go.uber.org/yarpc/peer/direct"
	"go.uber.org/yarpc/yarpcerrors"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/membership"
	"github.com/uber/cadence/common/metrics"
)

// directPeerChooser is a peer.Chooser that chooses a peer based on the shard key.
type directPeerChooser struct {
	status               int32
	logger               log.Logger
	scope                metrics.Scope
	t                    peer.Transport
	enableConnRetainMode dynamicproperties.BoolPropertyFn
	legacyChooserMu      sync.RWMutex
	legacyChooser        peer.Chooser
	legacyChooserErr     error
	cache                *peerCache
}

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
		enableConnRetainMode: enableConnRetainMode,
	}
	dpc.cache = newPeerCache(t, dpc.logger, dpc.scope, clock.NewRealTimeSource())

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

	g.cache.Start()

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

	g.cache.Stop()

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

	p, onFinish, err := g.cache.Acquire(req.ShardKey)
	if err != nil {
		return nil, nil, yarpcerrors.InternalErrorf("failed to add peer for shard key %v, err: %v", req.ShardKey, err)
	}
	return p, onFinish, nil
}

func (g *directPeerChooser) UpdatePeers(string, []membership.HostInfo) {}

func (g *directPeerChooser) chooseFromLegacyDirectPeerChooser(ctx context.Context, req *transport.Request) (peer.Peer, func(error), error) {
	c, ok := g.getLegacyChooser()
	if !ok {
		return nil, nil, yarpcerrors.InternalErrorf("failed to get legacy direct peer chooser, err: %v", g.legacyChooserErr)
	}

	return c.Choose(ctx, req)
}

func (g *directPeerChooser) getLegacyChooser() (peer.Chooser, bool) {
	g.legacyChooserMu.RLock()

	if g.legacyChooser != nil {
		// Legacy chooser already created, return it
		g.legacyChooserMu.RUnlock()
		return g.legacyChooser, true
	}

	if g.legacyChooserErr != nil {
		// There was an error creating the legacy chooser, return false
		g.legacyChooserMu.RUnlock()
		return nil, false
	}

	g.legacyChooserMu.RUnlock()

	g.legacyChooserMu.Lock()
	g.legacyChooser, g.legacyChooserErr = direct.New(direct.Configuration{}, g.t)
	g.legacyChooserMu.Unlock()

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
