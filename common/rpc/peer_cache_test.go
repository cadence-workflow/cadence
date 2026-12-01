package rpc

import (
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/yarpc/api/peer"
	"go.uber.org/yarpc/transport/grpc"
	gogrpc "google.golang.org/grpc"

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

type releaseRecorder struct {
	*grpc.Transport
	released chan string
}

func newReleaseRecorder(t *testing.T) *releaseRecorder {
	tr := grpc.NewTransport()
	require.NoError(t, tr.Start())
	return &releaseRecorder{Transport: tr, released: make(chan string, 10)}
}

func (r *releaseRecorder) ReleasePeer(id peer.Identifier, s peer.Subscriber) error {
	err := r.Transport.ReleasePeer(id, s)
	r.released <- id.Identifier()
	return err
}

func waitForRelease(t *testing.T, r *releaseRecorder, want string) {
	t.Helper()
	select {
	case got := <-r.released:
		assert.Equal(t, want, got)
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s to be released", want)
	}
}

func startCache(t *testing.T, tr peer.Transport) (*peerCache, clock.MockedTimeSource) {
	t.Helper()
	timeSource := clock.NewMockedTimeSource()
	cache := newPeerCache(tr, testlogger.New(t), metrics.NoopScope)
	cache.timeSource = timeSource
	cache.startSweeper()
	t.Cleanup(cache.stopSweeper)
	timeSource.BlockUntil(1)
	return cache, timeSource
}

func acquire(t *testing.T, cache *peerCache, addr string) (peer.Peer, func(error)) {
	t.Helper()
	p, onFinish, err := cache.Acquire(addr)
	require.NoError(t, err)
	return p, onFinish
}

func TestPeerCache_KeepsPeerWithCallInFlight(t *testing.T) {
	tr := newReleaseRecorder(t)
	defer tr.Stop()
	cache, timeSource := startCache(t, tr)

	busy, _ := acquire(t, cache, busyAddr)
	_, onFinish := acquire(t, cache, idleAddr)
	onFinish(nil)

	timeSource.Advance(100 * defaultPeerIdleTimeout)
	waitForRelease(t, tr, idleAddr)

	again, onFinish := acquire(t, cache, busyAddr)
	onFinish(nil)
	assert.Same(t, busy, again)
}

func TestPeerCache_ReleasesPeerAfterIdleTimeout(t *testing.T) {
	tr := newReleaseRecorder(t)
	defer tr.Stop()
	cache, timeSource := startCache(t, tr)

	_, onFinish := acquire(t, cache, olderAddr)
	onFinish(nil)
	timeSource.Advance(defaultPeerSweepInterval)
	newer, onFinish := acquire(t, cache, newerAddr)
	onFinish(nil)

	timeSource.Advance(defaultPeerIdleTimeout - defaultPeerSweepInterval)
	waitForRelease(t, tr, olderAddr)
	kept, onFinish := acquire(t, cache, newerAddr)
	onFinish(nil)
	assert.Same(t, newer, kept)

	timeSource.Advance(defaultPeerIdleTimeout)
	waitForRelease(t, tr, newerAddr)
	replaced, onFinish := acquire(t, cache, newerAddr)
	onFinish(nil)
	assert.NotSame(t, newer, replaced)
}

func TestPeerCache_UseResetsIdleTimer(t *testing.T) {
	tr := newReleaseRecorder(t)
	defer tr.Stop()
	cache, timeSource := startCache(t, tr)

	_, onFinish := acquire(t, cache, unusedAddr)
	onFinish(nil)
	reused, onFinish := acquire(t, cache, reusedAddr)
	onFinish(nil)

	timeSource.Advance(defaultPeerIdleTimeout - defaultPeerSweepInterval)
	_, onFinish = acquire(t, cache, reusedAddr)
	onFinish(nil)

	timeSource.Advance(defaultPeerSweepInterval)
	waitForRelease(t, tr, unusedAddr)
	again, onFinish := acquire(t, cache, reusedAddr)
	onFinish(nil)
	assert.Same(t, reused, again)
}

func TestPeerCache_ReleaseKeepsPeerOfAnotherCache(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := gogrpc.NewServer()
	go server.Serve(lis)
	defer server.Stop()
	addr := lis.Addr().String()

	tr := newReleaseRecorder(t)
	defer tr.Stop()
	releasing, timeSource := startCache(t, tr)
	keeping, _ := startCache(t, tr)

	_, onFinish := acquire(t, releasing, addr)
	onFinish(nil)
	kept, onFinish := acquire(t, keeping, addr)
	onFinish(nil)
	require.Eventually(t, func() bool { return kept.Status().ConnectionStatus == peer.Available }, 5*time.Second, 10*time.Millisecond)

	timeSource.Advance(defaultPeerIdleTimeout)
	waitForRelease(t, tr, addr)

	again, onFinish := acquire(t, releasing, addr)
	onFinish(nil)
	assert.Same(t, kept, again)
	assert.Equal(t, peer.Available, kept.Status().ConnectionStatus)
}
