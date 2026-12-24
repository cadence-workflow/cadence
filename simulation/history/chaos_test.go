package history

import (
	"context"
	"math/rand/v2"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uber/cadence/host"
	"github.com/uber/cadence/service/history/simulation"
)

const (
	// bounceUpTime is how long a bouncing host runs before it stops again. The host that took its shards at the
	// first stop runs its first timer range delete 30s (±15%) after it acquired them, so the second stop comes
	// just before that delete. That host lost the shards but doesn't know it, and gets them back at the second stop.
	bounceUpTime = 24 * time.Second
	// bounceAfterDownTime keeps a bouncing host down after its second stop, so that the host which got its shards
	// back runs that delete before the bouncing host starts again and reloads the shards.
	bounceAfterDownTime = 8 * time.Second
	// A bouncing host stays down for a time in [bounceMinDownTime, bounceMaxDownTime). The host that takes its
	// shards must own them long enough to fire the due timers, and not so long that the decisions those timers
	// start complete on it. Then it has no work left, stays alive as a stale owner, and without the bug 2 fix
	// deletes the timers the bouncing host creates. The right time depends on machine speed, so each bounce
	// draws its own.
	bounceMinDownTime = 200 * time.Millisecond
	bounceMaxDownTime = 1200 * time.Millisecond
)

// chaosAction stops or starts one history host at a fixed offset from the start of the schedule.
// A bounce is a stop that starts the host again after Down and stops it again after bounceUpTime.
type chaosAction struct {
	// At is the planned offset from the start of the schedule.
	At time.Duration
	// Host is the index of the history host.
	Host int
	// Stop is true for a stop and false for a start.
	Stop bool
	// Bounce is true for a stop that starts the host again for bounceUpTime.
	Bounce bool
	// Down is how long a bouncing host stays down. It is zero for other actions.
	Down time.Duration
}

// newChaosSchedule builds the stop/start actions for numHosts running history hosts.
// The same config always gives the same actions, so a failed run can be replayed with its seed.
func newChaosSchedule(cfg host.HistoryChaosConfig, numHosts int) []chaosAction {
	rng := rand.New(rand.NewPCG(cfg.Seed, cfg.Seed))
	running := make([]bool, numHosts)
	for i := range running {
		running[i] = true
	}

	var actions []chaosAction
	at := time.Duration(0)
	for {
		at += time.Duration(float64(cfg.ActionInterval) * (1 + cfg.ActionJitter*(2*rng.Float64()-1)))
		if at > cfg.Duration {
			return actions
		}
		up, down := splitHosts(running)
		// stop when allowed, and always when no host is down, so that shards keep moving
		stop := len(up) > cfg.MinHostsUp && (len(down) == 0 || rng.IntN(2) == 0)
		candidates := down
		if stop {
			candidates = up
		}
		if len(candidates) == 0 {
			continue
		}
		hostIndex := candidates[rng.IntN(len(candidates))]
		running[hostIndex] = !stop
		// draw only when bounces are on, so that schedules without bounces stay the same
		a := chaosAction{At: at, Host: hostIndex, Stop: stop}
		if stop && cfg.BounceRatio > 0 && rng.Float64() < cfg.BounceRatio {
			a.Bounce = true
			a.Down = bounceMinDownTime + time.Duration(rng.Float64()*float64(bounceMaxDownTime-bounceMinDownTime))
		}
		actions = append(actions, a)
	}
}

// splitHosts returns the indexes of the running and the stopped hosts.
func splitHosts(running []bool) (up, down []int) {
	for i, r := range running {
		if r {
			up = append(up, i)
		} else {
			down = append(down, i)
		}
	}
	return up, down
}

// chaosSeed returns the seed from HISTORY_SIMULATION_CHAOS_SEED if it is set, otherwise the configured one.
func chaosSeed(configured uint64) (uint64, error) {
	if v := os.Getenv("HISTORY_SIMULATION_CHAOS_SEED"); v != "" {
		return strconv.ParseUint(v, 10, 64)
	}
	return configured, nil
}

// runChaos runs the schedule and then starts every stopped host, so that each shard has a live owner afterwards.
// When ctx is done it returns after the current action and leaves the hosts as they are, so a failed test can
// tear down the cluster.
func (s *HistorySimulationSuite) runChaos(ctx context.Context, cfg host.HistoryChaosConfig) {
	numHosts := s.TestClusterConfig.HistoryConfig.NumHistoryHosts
	actions := newChaosSchedule(cfg, numHosts)
	simulation.LogEvents(simulation.E{
		EventName: simulation.EventNameChaosStarted,
		Payload:   map[string]any{"seed": cfg.Seed, "actions": len(actions)},
	})

	start := time.Now()
	running := make([]bool, numHosts)
	for i := range running {
		running[i] = true
	}
	for _, a := range actions {
		// the select below picks at random when a late action's timer is ready too, so check ctx first
		if ctx.Err() != nil {
			return
		}
		// Offsets are from the start, so slow host stops don't stretch the schedule. A stop or start takes seconds,
		// so a late action runs at once: with short intervals, actions run back to back and the chaos lasts longer
		// than Duration.
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Until(start.Add(a.At))):
		}
		switch {
		case a.Bounce:
			s.TestCluster.StopHistoryHost(a.Host)
			time.Sleep(a.Down)
			s.TestCluster.StartHistoryHost(a.Host)
			time.Sleep(bounceUpTime)
			s.TestCluster.StopHistoryHost(a.Host)
			time.Sleep(bounceAfterDownTime)
		case a.Stop:
			s.TestCluster.StopHistoryHost(a.Host)
		default:
			s.TestCluster.StartHistoryHost(a.Host)
		}
		running[a.Host] = !a.Stop
	}
	for i, r := range running {
		if !r {
			s.TestCluster.StartHistoryHost(i)
		}
	}
}

// TestNewChaosSchedule checks that a schedule is the same for the same seed, keeps its gaps and MinHostsUp, and only
// stops running hosts and starts stopped ones.
func TestNewChaosSchedule(t *testing.T) {
	tests := []struct {
		name string
		cfg  host.HistoryChaosConfig
	}{
		{
			name: "high, one host may be down",
			cfg:  host.HistoryChaosConfig{Seed: 1, Duration: 10 * time.Minute, ActionInterval: 5 * time.Second, ActionJitter: 0.5, MinHostsUp: 2},
		},
		{
			name: "low, no jitter",
			cfg:  host.HistoryChaosConfig{Seed: 7, Duration: 10 * time.Minute, ActionInterval: 2 * time.Minute, MinHostsUp: 2},
		},
		{
			name: "two hosts may be down",
			cfg:  host.HistoryChaosConfig{Seed: 3, Duration: 5 * time.Minute, ActionInterval: 10 * time.Second, ActionJitter: 0.5, MinHostsUp: 1},
		},
		{
			name: "medium, every stop is a bounce",
			cfg:  host.HistoryChaosConfig{Seed: 1, Duration: 10 * time.Minute, ActionInterval: 30 * time.Second, ActionJitter: 0.5, MinHostsUp: 2, BounceRatio: 1},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const numHosts = 3
			actions := newChaosSchedule(tt.cfg, numHosts)
			require.NotEmpty(t, actions)
			assert.Equal(t, actions, newChaosSchedule(tt.cfg, numHosts), "same seed must give the same schedule")

			running := []bool{true, true, true}
			prev := time.Duration(0)
			for _, a := range actions {
				gap := a.At - prev
				assert.GreaterOrEqual(t, float64(gap), float64(tt.cfg.ActionInterval)*(1-tt.cfg.ActionJitter))
				assert.LessOrEqual(t, float64(gap), float64(tt.cfg.ActionInterval)*(1+tt.cfg.ActionJitter))
				assert.LessOrEqual(t, a.At, tt.cfg.Duration)
				assert.Equal(t, a.Stop, running[a.Host], "stop only running hosts and start only stopped ones")
				assert.Equal(t, a.Stop && tt.cfg.BounceRatio == 1, a.Bounce, "every stop is a bounce at ratio 1, and none at ratio 0")
				if a.Bounce {
					assert.GreaterOrEqual(t, a.Down, bounceMinDownTime)
					assert.Less(t, a.Down, bounceMaxDownTime)
				} else {
					assert.Zero(t, a.Down)
				}
				running[a.Host] = !a.Stop
				up, _ := splitHosts(running)
				assert.GreaterOrEqual(t, len(up), tt.cfg.MinHostsUp)
				prev = a.At
			}
			assert.True(t, slices.ContainsFunc(actions, func(a chaosAction) bool { return a.Stop }))
		})
	}
}
