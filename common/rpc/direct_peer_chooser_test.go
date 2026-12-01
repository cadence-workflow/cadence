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
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/yarpc/api/peer"
	"go.uber.org/yarpc/api/transport"
	"go.uber.org/yarpc/transport/grpc"
	gogrpc "google.golang.org/grpc"

	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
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

func startRetainingChooser(t *testing.T, tr peer.Transport) (*directPeerChooser, clock.MockedTimeSource) {
	t.Helper()
	timeSource := clock.NewMockedTimeSource()
	chooser := newDirectChooser("service", tr, testlogger.New(t), metrics.NewNoopMetricsClient(), dynamicproperties.GetBoolPropertyFn(true))
	chooser.peers.timeSource = timeSource
	require.NoError(t, chooser.Start())
	t.Cleanup(func() { chooser.Stop() })
	timeSource.BlockUntil(1)
	return chooser, timeSource
}

func choose(t *testing.T, chooser *directPeerChooser, addr string) (peer.Peer, func(error)) {
	t.Helper()
	p, onFinish, err := chooser.Choose(context.Background(), &transport.Request{Caller: "caller", Service: "service", ShardKey: addr})
	require.NoError(t, err)
	return p, onFinish
}

func TestDirectChooser_KeepsPeerWithCallInFlight(t *testing.T) {
	tr := newReleaseRecorder(t)
	defer tr.Stop()
	chooser, timeSource := startRetainingChooser(t, tr)

	busy, _ := choose(t, chooser, busyAddr)
	_, onFinish := choose(t, chooser, idleAddr)
	onFinish(nil)

	timeSource.Advance(100 * defaultPeerIdleTimeout)
	waitForRelease(t, tr, idleAddr)

	again, onFinish := choose(t, chooser, busyAddr)
	onFinish(nil)
	assert.Same(t, busy, again)
}

func TestDirectChooser_MembershipChangeKeepsPeers(t *testing.T) {
	tr := newReleaseRecorder(t)
	defer tr.Stop()
	chooser, _ := startRetainingChooser(t, tr)

	_, onFinish := choose(t, chooser, busyAddr)
	defer onFinish(nil)

	chooser.UpdatePeers("service", nil)
	assert.Empty(t, tr.released)
}

func TestDirectChooser_ReleasesPeerAfterIdleTimeout(t *testing.T) {
	tr := newReleaseRecorder(t)
	defer tr.Stop()
	chooser, timeSource := startRetainingChooser(t, tr)

	_, onFinish := choose(t, chooser, olderAddr)
	onFinish(nil)
	timeSource.Advance(defaultPeerSweepInterval)
	newer, onFinish := choose(t, chooser, newerAddr)
	onFinish(nil)

	timeSource.Advance(defaultPeerIdleTimeout - defaultPeerSweepInterval)
	waitForRelease(t, tr, olderAddr)
	kept, onFinish := choose(t, chooser, newerAddr)
	onFinish(nil)
	assert.Same(t, newer, kept)

	timeSource.Advance(defaultPeerIdleTimeout)
	waitForRelease(t, tr, newerAddr)
	replaced, onFinish := choose(t, chooser, newerAddr)
	onFinish(nil)
	assert.NotSame(t, newer, replaced)
}

func TestDirectChooser_UseResetsIdleTimer(t *testing.T) {
	tr := newReleaseRecorder(t)
	defer tr.Stop()
	chooser, timeSource := startRetainingChooser(t, tr)

	_, onFinish := choose(t, chooser, unusedAddr)
	onFinish(nil)
	reused, onFinish := choose(t, chooser, reusedAddr)
	onFinish(nil)

	timeSource.Advance(defaultPeerIdleTimeout - defaultPeerSweepInterval)
	_, onFinish = choose(t, chooser, reusedAddr)
	onFinish(nil)

	timeSource.Advance(defaultPeerSweepInterval)
	waitForRelease(t, tr, unusedAddr)
	again, onFinish := choose(t, chooser, reusedAddr)
	onFinish(nil)
	assert.Same(t, reused, again)
}

func TestDirectChooser_ReleaseKeepsPeerOfAnotherChooser(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := gogrpc.NewServer()
	go server.Serve(lis)
	defer server.Stop()
	addr := lis.Addr().String()

	tr := newReleaseRecorder(t)
	defer tr.Stop()
	releasing, timeSource := startRetainingChooser(t, tr)
	keeping, _ := startRetainingChooser(t, tr)

	_, onFinish := choose(t, releasing, addr)
	onFinish(nil)
	kept, onFinish := choose(t, keeping, addr)
	onFinish(nil)
	require.Eventually(t, func() bool { return kept.Status().ConnectionStatus == peer.Available }, 5*time.Second, 10*time.Millisecond)

	timeSource.Advance(defaultPeerIdleTimeout)
	waitForRelease(t, tr, addr)

	again, onFinish := choose(t, releasing, addr)
	onFinish(nil)
	assert.Same(t, kept, again)
	assert.Equal(t, peer.Available, kept.Status().ConnectionStatus)
}

func TestDirectChooser_StopKeepsPeersAndStopsSweeper(t *testing.T) {
	defer verifyNoGoroutineLeaks(t)
	tr := newReleaseRecorder(t)
	defer tr.Stop()
	chooser, _ := startRetainingChooser(t, tr)

	_, onFinish := choose(t, chooser, idleAddr)
	onFinish(nil)

	require.NoError(t, chooser.Stop())
	assert.Empty(t, tr.released)
}

func TestDirectChooser_StartStop(t *testing.T) {
	newReq := func(shardKey string) *transport.Request {
		return &transport.Request{
			Caller:   "caller",
			Service:  "service",
			ShardKey: shardKey,
		}
	}

	tests := []struct {
		desc           string
		retainConn     bool
		req            *transport.Request
		multipleChoose bool
		wantChooseErr  bool
	}{
		{
			desc:       "legacy chooser",
			retainConn: false,
			req:        newReq("key"),
		},
		{
			desc:          "legacy chooser - empty shard key",
			retainConn:    false,
			req:           newReq(""),
			wantChooseErr: true,
		},
		{
			desc:       "connection retain mode",
			retainConn: true,
			req:        newReq("key"),
		},
		{
			desc:          "connection retain mode - empty shard key",
			retainConn:    true,
			req:           newReq(""),
			wantChooseErr: true,
		},
		{
			desc:           "connection retain mode - multiple choose should return chooser from cache",
			retainConn:     true,
			req:            newReq("key"),
			multipleChoose: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.desc, func(t *testing.T) {
			defer verifyNoGoroutineLeaks(t)

			logger := testlogger.New(t)
			metricCl := metrics.NewNoopMetricsClient()
			serviceName := "service"
			directConnRetainFn := func(opts ...dynamicproperties.FilterOption) bool { return tc.retainConn }
			grpcTransport := grpc.NewTransport()
			require.NoError(t, grpcTransport.Start())
			defer grpcTransport.Stop()

			chooser := newDirectChooser(serviceName, grpcTransport, logger, metricCl, directConnRetainFn)

			assert.False(t, chooser.IsRunning(), "expected IsRunning()=false before Start()")

			if err := chooser.Start(); err != nil {
				t.Fatalf("failed to start direct peer chooser: %v", err)
			}

			assert.NoError(t, chooser.Start(), "starting again should be no-op")

			assert.True(t, chooser.IsRunning())

			peer, onFinish, err := chooser.Choose(context.Background(), tc.req)
			if tc.wantChooseErr != (err != nil) {
				t.Fatalf("Choose() err = %v, wantChooseErr = %v", err, tc.wantChooseErr)
			}

			if err == nil {
				assert.NotNil(t, peer)
				assert.NotNil(t, onFinish)

				// call onFinish will release the peer for legacy chooser
				onFinish(nil)
			}

			if tc.multipleChoose {
				peer2, onFinish2, err2 := chooser.Choose(context.Background(), tc.req)
				assert.NoError(t, err2)
				assert.NotNil(t, onFinish2)
				assert.Equal(t, peer, peer2)
				onFinish2(nil)
			}

			if err := chooser.Stop(); err != nil {
				t.Fatalf("failed to stop direct peer chooser: %v", err)
			}

			assert.NoError(t, chooser.Stop(), "stopping again should be no-op")
		})
	}
}

// verifyNoGoroutineLeaks polls for goroutine cleanup after a test.
// This can be used when a test or package cancels underlying goroutines asynchronously,
// without waiting for them to exit. e.g. yarpc's grpc peer transport
// Instead of asserting once this will poll for up to 2 seconds for goroutine cleanup.
func verifyNoGoroutineLeaks(t *testing.T) {
	t.Helper()
	var lastErr error
	ok := false

	for i := 0; i < 100; i++ {
		if lastErr = goleak.Find(); lastErr == nil {
			ok = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ok {
		t.Fatalf("goroutine leak detected: %v", lastErr)
	}
}
