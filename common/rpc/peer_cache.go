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
	peers map[string]*peerEntry

	stopCh    chan struct{}
	sweeperWG sync.WaitGroup
}

type peerEntry struct {
	peer         peer.Peer
	inFlight     atomic.Int64
	lastFinished atomic.Int64
	onFinish     func(error)
}

// NotifyStatusChanged makes each peerEntry a separate yarpc subscriber, so
// releasing one entry never closes a connection another entry still holds.
func (*peerEntry) NotifyStatusChanged(peer.Identifier) {}

func newPeerCache(t peer.Transport, logger log.Logger, scope metrics.Scope, timeSource clock.TimeSource) *peerCache {
	return &peerCache{
		transport:     t,
		logger:        logger,
		scope:         scope,
		timeSource:    timeSource,
		idleTimeout:   defaultPeerIdleTimeout,
		sweepInterval: defaultPeerSweepInterval,
		peers:         make(map[string]*peerEntry),
		stopCh:        make(chan struct{}),
	}
}

func (c *peerCache) Start() {
	c.sweeperWG.Add(1)
	go c.sweep()
}

func (c *peerCache) Stop() {
	close(c.stopCh)
	c.sweeperWG.Wait()
}

func (c *peerCache) Acquire(addr string) (peer.Peer, func(error), error) {
	e, ok := c.get(addr)
	if !ok {
		var err error
		if e, err = c.add(addr); err != nil {
			return nil, nil, err
		}
	}
	return e.peer, e.onFinish, nil
}

// get is the read-locked fast path; add takes the write lock only on a miss.
func (c *peerCache) get(addr string) (*peerEntry, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e, ok := c.peers[addr]
	if ok {
		e.inFlight.Add(1)
	}
	return e, ok
}

func (c *peerCache) add(addr string) (*peerEntry, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if e, ok := c.peers[addr]; ok {
		e.inFlight.Add(1)
		return e, nil
	}

	e := &peerEntry{}
	e.onFinish = func(error) {
		e.lastFinished.Store(c.timeSource.Now().UnixNano())
		e.inFlight.Add(-1)
	}
	p, err := c.transport.RetainPeer(hostport.Identify(addr), e)
	if err != nil {
		return nil, err
	}
	e.peer = p
	e.inFlight.Store(1)
	c.peers[addr] = e
	c.logger.Info("added peer to direct peer chooser", tag.Address(addr))
	c.scope.IncCounter(metrics.P2PPeerAdded)
	c.scope.UpdateGauge(metrics.P2PPeersCount, float64(len(c.peers)))
	return e, nil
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
		addr  string
		entry *peerEntry
		idle  time.Duration
	}

	now := c.timeSource.Now().UnixNano()
	var idle []idlePeer

	c.mu.Lock()
	for addr, e := range c.peers {
		if e.inFlight.Load() != 0 {
			continue
		}
		d := time.Duration(now - e.lastFinished.Load())
		if d < c.idleTimeout {
			continue
		}
		delete(c.peers, addr)
		idle = append(idle, idlePeer{addr: addr, entry: e, idle: d})
	}
	remaining := len(c.peers)
	c.mu.Unlock()

	if len(idle) == 0 {
		return
	}

	// Released outside the lock. If Acquire re-adds an address meanwhile, its new
	// entry is a separate subscriber, so this release leaves the connection open.
	for _, p := range idle {
		if err := c.transport.ReleasePeer(p.entry.peer, p.entry); err != nil {
			c.logger.Error("failed to release peer", tag.Error(err), tag.Address(p.addr))
			continue
		}
		c.logger.Info("removed peer from direct peer chooser", tag.Address(p.addr), tag.Dynamic("idle-duration", p.idle.Round(time.Second).String()))
	}
	c.scope.AddCounter(metrics.P2PPeerRemoved, int64(len(idle)))
	c.scope.UpdateGauge(metrics.P2PPeersCount, float64(remaining))
}
