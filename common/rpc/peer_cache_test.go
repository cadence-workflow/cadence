package rpc

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/yarpc/api/peer"
	"go.uber.org/yarpc/transport/grpc"

	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/log/testlogger"
	"github.com/uber/cadence/common/metrics"
)

const (
	busyAddr   = "127.0.0.1:7001"
	idleAddr   = "127.0.0.1:7002"
	olderAddr  = "127.0.0.1:7003"
	newerAddr  = "127.0.0.1:7004"
	unusedAddr = "127.0.0.1:7005"
	reusedAddr = "127.0.0.1:7006"
)

// releaseRecorder lets tests wait for releases, which the sweeper makes on its
// own goroutine, and run code just before one happens.
type releaseRecorder struct {
	*grpc.Transport
	released      chan string
	beforeRelease func()
}

func newReleaseRecorder(t *testing.T) *releaseRecorder {
	tr := grpc.NewTransport()
	require.NoError(t, tr.Start())
	t.Cleanup(func() { tr.Stop() })
	return &releaseRecorder{Transport: tr, released: make(chan string, 10)}
}

func (r *releaseRecorder) ReleasePeer(id peer.Identifier, s peer.Subscriber) error {
	if r.beforeRelease != nil {
		r.beforeRelease()
	}
	err := r.Transport.ReleasePeer(id, s)
	r.released <- id.Identifier()
	return err
}

func (r *releaseRecorder) waitForRelease(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-r.released:
		assert.Equal(t, want, got)
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s to be released", want)
	}
}

type cacheTest struct {
	cache      *peerCache
	transport  *releaseRecorder
	timeSource clock.MockedTimeSource
}

func startCache(t *testing.T) cacheTest {
	t.Helper()
	tc := cacheTest{
		transport:  newReleaseRecorder(t),
		timeSource: clock.NewMockedTimeSource(),
	}
	tc.cache = newPeerCache(tc.transport, testlogger.New(t), metrics.NoopScope, tc.timeSource)
	tc.cache.Start()
	t.Cleanup(tc.cache.Stop)
	tc.timeSource.BlockUntil(1)
	return tc
}

func acquire(t *testing.T, cache *peerCache, addr string) (peer.Peer, func(error)) {
	t.Helper()
	p, onFinish, err := cache.Acquire(addr)
	require.NoError(t, err)
	return p, onFinish
}

func TestPeerCache_KeepsPeerWithCallInFlight(t *testing.T) {
	tc := startCache(t)

	busy, _ := acquire(t, tc.cache, busyAddr)
	_, onFinish := acquire(t, tc.cache, idleAddr)
	onFinish(nil)

	tc.timeSource.Advance(100 * defaultPeerIdleTimeout)
	tc.transport.waitForRelease(t, idleAddr)

	again, onFinish := acquire(t, tc.cache, busyAddr)
	onFinish(nil)
	assert.Same(t, busy, again)
}

func TestPeerCache_ReleasesPeerAfterIdleTimeout(t *testing.T) {
	tc := startCache(t)

	_, onFinish := acquire(t, tc.cache, olderAddr)
	onFinish(nil)
	tc.timeSource.Advance(defaultPeerSweepInterval)
	newer, onFinish := acquire(t, tc.cache, newerAddr)
	onFinish(nil)

	tc.timeSource.Advance(defaultPeerIdleTimeout - defaultPeerSweepInterval)
	tc.transport.waitForRelease(t, olderAddr)
	kept, onFinish := acquire(t, tc.cache, newerAddr)
	onFinish(nil)
	assert.Same(t, newer, kept)

	tc.timeSource.Advance(defaultPeerIdleTimeout)
	tc.transport.waitForRelease(t, newerAddr)
	replaced, onFinish := acquire(t, tc.cache, newerAddr)
	onFinish(nil)
	assert.NotSame(t, newer, replaced)
}

func TestPeerCache_UseResetsIdleTimer(t *testing.T) {
	tc := startCache(t)

	_, onFinish := acquire(t, tc.cache, unusedAddr)
	onFinish(nil)
	reused, onFinish := acquire(t, tc.cache, reusedAddr)
	onFinish(nil)

	tc.timeSource.Advance(defaultPeerIdleTimeout - defaultPeerSweepInterval)
	_, onFinish = acquire(t, tc.cache, reusedAddr)
	onFinish(nil)

	tc.timeSource.Advance(defaultPeerSweepInterval)
	tc.transport.waitForRelease(t, unusedAddr)
	again, onFinish := acquire(t, tc.cache, reusedAddr)
	onFinish(nil)
	assert.Same(t, reused, again)
}

// The transport replaces a peer it has closed, so getting the same peer back
// means the connection was never closed.
func TestPeerCache_ReleaseKeepsPeerOfAnotherCache(t *testing.T) {
	tc := startCache(t)
	other := newPeerCache(tc.transport, testlogger.New(t), metrics.NoopScope, clock.NewMockedTimeSource())

	_, onFinish := acquire(t, tc.cache, busyAddr)
	onFinish(nil)
	kept, onFinish := acquire(t, other, busyAddr)
	onFinish(nil)

	tc.timeSource.Advance(defaultPeerIdleTimeout)
	tc.transport.waitForRelease(t, busyAddr)

	again, onFinish := acquire(t, tc.cache, busyAddr)
	onFinish(nil)
	assert.Same(t, kept, again)
}

func TestPeerCache_AcquireDuringReleaseKeepsConnection(t *testing.T) {
	tc := startCache(t)
	other := newPeerCache(tc.transport, testlogger.New(t), metrics.NoopScope, clock.NewMockedTimeSource())

	idle, onFinish := acquire(t, tc.cache, busyAddr)
	onFinish(nil)

	var (
		reacquired peer.Peer
		finish     func(error)
		acquireErr error
	)
	tc.transport.beforeRelease = func() { reacquired, finish, acquireErr = tc.cache.Acquire(busyAddr) }
	tc.timeSource.Advance(defaultPeerIdleTimeout)
	tc.transport.waitForRelease(t, busyAddr)
	require.NoError(t, acquireErr)
	defer finish(nil)

	assert.Same(t, idle, reacquired)
	fromTransport, onFinish := acquire(t, other, busyAddr)
	onFinish(nil)
	assert.Same(t, reacquired, fromTransport)
}
