package rpc

import (
	"sync"
	"sync/atomic"
	"time"

	"go.uber.org/yarpc/api/peer"
	"go.uber.org/yarpc/peer/hostport"

	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/metrics"
)

const (
	defaultPeerIdleTimeout   = 5 * time.Minute
	defaultPeerSweepInterval = time.Minute
)

type peerCache struct {
	transport     peer.Transport
	logger        log.Logger
	scope         metrics.Scope
	timeSource    clock.TimeSource
	idleTimeout   time.Duration
	sweepInterval time.Duration

	mu    sync.RWMutex
	peers map[string]*cachedPeer

	stopCh    chan struct{}
	sweeperWG sync.WaitGroup
}

type cachedPeer struct {
	peer     peer.Peer
	inFlight atomic.Int64
	lastUsed atomic.Int64
	onFinish func(error)
}

// NotifyStatusChanged makes each cachedPeer a distinct subscriber, since yarpc
// closes a peer as soon as its last distinct subscriber releases it.
func (*cachedPeer) NotifyStatusChanged(peer.Identifier) {}

func newPeerCache(t peer.Transport, logger log.Logger, scope metrics.Scope) *peerCache {
	return &peerCache{
		transport:     t,
		logger:        logger,
		scope:         scope,
		timeSource:    clock.NewRealTimeSource(),
		idleTimeout:   defaultPeerIdleTimeout,
		sweepInterval: defaultPeerSweepInterval,
		peers:         make(map[string]*cachedPeer),
		stopCh:        make(chan struct{}),
	}
}

func (c *peerCache) startSweeper() {
	c.sweeperWG.Add(1)
	go c.sweep()
}

func (c *peerCache) stopSweeper() {
	close(c.stopCh)
	c.sweeperWG.Wait()
}

func (c *peerCache) Acquire(addr string) (peer.Peer, func(error), error) {
	cp, ok := c.get(addr)
	if !ok {
		var err error
		if cp, err = c.add(addr); err != nil {
			return nil, nil, err
		}
	}
	return cp.peer, cp.onFinish, nil
}

func (c *peerCache) get(addr string) (*cachedPeer, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	cp, ok := c.peers[addr]
	if ok {
		cp.inFlight.Add(1)
	}
	return cp, ok
}

func (c *peerCache) add(addr string) (*cachedPeer, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cp, ok := c.peers[addr]; ok {
		cp.inFlight.Add(1)
		return cp, nil
	}

	cp := &cachedPeer{}
	cp.onFinish = func(error) {
		cp.lastUsed.Store(c.timeSource.Now().UnixNano())
		cp.inFlight.Add(-1)
	}
	p, err := c.transport.RetainPeer(hostport.Identify(addr), cp)
	if err != nil {
		return nil, err
	}
	cp.peer = p
	cp.inFlight.Store(1)
	c.peers[addr] = cp
	c.logger.Info("added peer to direct peer chooser", tag.Address(addr))
	c.scope.IncCounter(metrics.P2PPeerAdded)
	c.scope.UpdateGauge(metrics.P2PPeersCount, float64(len(c.peers)))
	return cp, nil
}

func (c *peerCache) sweep() {
	defer c.sweeperWG.Done()
	ticker := c.timeSource.NewTicker(c.sweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.stopCh:
			return
		case <-ticker.Chan():
			c.releaseIdle()
		}
	}
}

func (c *peerCache) releaseIdle() {
	type idlePeer struct {
		addr string
		cp   *cachedPeer
		idle time.Duration
	}

	now := c.timeSource.Now().UnixNano()
	var idle []idlePeer

	c.mu.Lock()
	for addr, cp := range c.peers {
		if cp.inFlight.Load() != 0 {
			continue
		}
		d := time.Duration(now - cp.lastUsed.Load())
		if d < c.idleTimeout {
			continue
		}
		delete(c.peers, addr)
		idle = append(idle, idlePeer{addr: addr, cp: cp, idle: d})
	}
	remaining := len(c.peers)
	c.mu.Unlock()

	if len(idle) == 0 {
		return
	}

	for _, p := range idle {
		if err := c.transport.ReleasePeer(p.cp.peer, p.cp); err != nil {
			c.logger.Error("failed to release peer", tag.Error(err), tag.Address(p.addr))
			continue
		}
		c.logger.Info("removed peer from direct peer chooser", tag.Address(p.addr), tag.Duration(p.idle))
	}
	c.scope.AddCounter(metrics.P2PPeerRemoved, int64(len(idle)))
	c.scope.UpdateGauge(metrics.P2PPeersCount, float64(remaining))
}
