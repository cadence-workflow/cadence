package queuev2

import (
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTimerLoss_Scenarios(t *testing.T) {
	tests := []struct {
		name      string
		steps     func(t *testing.T, s *sim)
		wantFired int
	}{
		{
			name: "timer read from the cache",
			steps: func(t *testing.T, s *sim) {
				require.NoError(t, s.h.reader.prefetch())
				require.NoError(t, s.write(writeOK, 30*time.Second))
			},
			wantFired: 1,
		},
		{
			// #8869: the prefetch must not fill the cache with rows it read before the clear.
			name: "write with unknown result clears the cache during a prefetch",
			steps: func(t *testing.T, s *sim) {
				prefetch := s.async(opRead, func() { _ = s.h.reader.prefetch() }) // reads [now-1m, now+10m)
				require.NotNil(t, prefetch)
				_ = s.write(writeTimeoutLost, time.Second) // clears the cache and renews the range ID
				s.process()                                // the reader sees the new range ID
				s.advance(6 * time.Minute)
				require.NoError(t, s.write(writeOK, 500*time.Millisecond)) // inside the window the prefetch read
				s.release(prefetch)
				s.process() // reads the new timer's range from the cache, before the cache evicts it
			},
			wantFired: 1,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newSim(t)
			s.acquire()
			tt.steps(t, s)
			s.drain()
			assert.Empty(t, append(s.lost(), s.unfired()...), s.traceText())
			assert.Len(t, s.fired, tt.wantFired, s.traceText())
		})
	}
}

// action is one random step. A held action stops its database call half way, so that other
// actions run in between.
type action struct {
	kind    string
	held    bool
	arg     int
	offsets []time.Duration
}

var (
	advanceChoices = []time.Duration{100 * time.Millisecond, time.Second, 10 * time.Second, time.Minute, 6 * time.Minute}
	offsetChoices  = []time.Duration{-3 * time.Second, 0, 500 * time.Millisecond, 2 * time.Second, 30 * time.Second, 5 * time.Minute}
	actionWeights  = []struct {
		kind   string
		weight int
	}{
		{"write", 20}, {"writeTimeoutLate", 6}, {"writeTimeoutLost", 6}, {"prefetch", 14}, {"process", 12},
		{"fire", 10}, {"save", 10}, {"land", 6}, {"advance", 5}, {"release", 6},
	}
)

func randomAction(rng *rand.Rand) action {
	a := action{held: rng.Intn(5) == 0, arg: rng.Intn(1000)}
	for i := 1 + rng.Intn(2); i > 0; i-- {
		a.offsets = append(a.offsets, offsetChoices[rng.Intn(len(offsetChoices))])
	}
	total := 0
	for _, w := range actionWeights {
		total += w.weight
	}
	r := rng.Intn(total)
	for _, w := range actionWeights {
		if r -= w.weight; r < 0 {
			a.kind = w.kind
			break
		}
	}
	return a
}

// apply runs a if the current state allows it, and reports whether it ran. A held renew keeps the
// shard lock, so nothing that needs the lock runs until it is released.
func (s *sim) apply(a action) bool {
	switch a.kind {
	case "write", "writeTimeoutLate", "writeTimeoutLost":
		if s.isHeld(opRenew) {
			return false
		}
		mode := map[string]writeMode{"write": writeOK, "writeTimeoutLate": writeTimeoutLate, "writeTimeoutLost": writeTimeoutLost}[a.kind]
		if a.held && mode != writeOK {
			s.async(opRenew, func() { _ = s.write(mode, a.offsets...) }) // holds the range ID renew after the timeout
			return true
		}
		_ = s.write(mode, a.offsets...)
	case "prefetch":
		if s.isHeld(opRead) {
			return false
		}
		if a.held {
			s.async(opRead, func() { _ = s.h.reader.prefetch() })
			return true
		}
		_ = s.h.reader.prefetch()
	case "process":
		if s.isHeld(opRenew) {
			return false
		}
		s.process()
	case "fire":
		s.fire()
	case "save":
		if s.isHeld(opRenew) || s.isHeld(opDelete) {
			return false
		}
		if a.held {
			s.async(opDelete, s.save)
			return true
		}
		s.save()
	case "land":
		s.st.mu.Lock()
		n := len(s.st.pending)
		s.st.mu.Unlock()
		if n == 0 {
			return false
		}
		s.st.landPending(a.arg % n)
	case "advance":
		s.advance(advanceChoices[a.arg%len(advanceChoices)])
	case "release":
		if len(s.held) == 0 {
			return false
		}
		op := s.held[a.arg%len(s.held)]
		if op.kind == opDelete && s.isHeld(opRenew) {
			return false
		}
		s.release(op)
	}
	return true
}

// runRandom runs random actions on one shard owner and returns the first lost or unfired timer.
func runRandom(t *testing.T, seed int64, steps int) (string, *sim) {
	s := newSim(t)
	s.acquire()
	rng := rand.New(rand.NewSource(seed))
	for i := 1; i <= steps; i++ {
		for try := 0; try < 12; try++ { // pick again when the state does not allow the action
			a := randomAction(rng)
			s.mark(i, "%+v", a)
			if s.apply(a) {
				break
			}
		}
		if lost := s.lost(); len(lost) > 0 {
			s.releaseAll()
			return lost[0], s
		}
	}
	s.drain()
	if bad := append(s.lost(), s.unfired()...); len(bad) > 0 {
		return bad[0], s
	}
	return "", s
}

// TestTimerLoss_Random runs random actions on one shard owner: writes, write timeouts that land
// later or never, prefetches, reads, fires, ack level saves, clock moves, and database calls held
// half way. It fails when a timer is lost. A seed always gives the same run.
func TestTimerLoss_Random(t *testing.T) {
	for seed := int64(1); seed <= 300; seed++ {
		if bad, s := runRandom(t, seed, 30); bad != "" {
			require.Fail(t, "timer lost", "seed %d: %s\n%s", seed, bad, s.traceText())
		}
	}
}
