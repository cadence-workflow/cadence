// Package chaos kills history hosts of a test cluster on a seeded schedule, so that shards move between hosts while
// workflows run. The model and the config names follow Netflix Chaos Monkey: a kill stops a host, and the host comes
// back after a down time, like an instance the platform replaces.
package chaos

//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination chaos_mock.go -self_package github.com/uber/cadence/host/chaos

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"
)

type (
	// Config is a chaos schedule. Its fields are lowercase keys in the test cluster yaml.
	Config struct {
		// Seed makes the schedule the same on every run.
		Seed uint64
		// Duration is how long kills are scheduled for, from the start of the schedule.
		Duration time.Duration
		// MeanTimeBetweenKills is the mean gap between two kills.
		MeanTimeBetweenKills time.Duration
		// MinTimeBetweenKills is the shortest gap between two kills. Gaps are uniform in
		// [MinTimeBetweenKills, 2*MeanTimeBetweenKills-MinTimeBetweenKills].
		MinTimeBetweenKills time.Duration
		// MinDowntime is the shortest time a killed host stays down. Each kill draws a time in
		// [MinDowntime, MaxDowntime).
		MinDowntime time.Duration
		// MaxDowntime is the upper bound of the down time of a kill.
		MaxDowntime time.Duration
		// CrashLoop makes some kills crash loops.
		CrashLoop CrashLoopConfig
	}

	// CrashLoopConfig describes a kill that hits the host again soon after it comes back.
	CrashLoopConfig struct {
		// Probability is the share of kills that are crash loops, from 0 to 1.
		Probability float64
		// Uptime is how long the host runs after it comes back, before it is killed again.
		Uptime time.Duration
		// Downtime is how long the host stays down after the second kill.
		Downtime time.Duration
	}

	// Kill is one planned kill.
	Kill struct {
		// At is the offset from the start of the schedule.
		At time.Duration
		// Host is the index of the history host.
		Host int
		// Downtime is how long the host stays down before it starts again.
		Downtime time.Duration
		// CrashLoop is true when the host is killed again CrashLoopConfig.Uptime after it starts.
		CrashLoop bool
	}

	// Schedule is the list of kills for one run.
	Schedule struct {
		// Kills are ordered by At.
		Kills []Kill
		// crashLoop holds the timings of the crash loops.
		crashLoop CrashLoopConfig
	}

	// Cluster is the test cluster whose history hosts the schedule kills.
	Cluster interface {
		// StopHistoryHost stops the history host with the given index, so other hosts take its shards.
		StopHistoryHost(index int)
		// StartHistoryHost starts the stopped history host with the given index again.
		StartHistoryHost(index int)
	}
)

// Validate returns an error if the config can't build a schedule.
func (c Config) Validate() error {
	switch {
	case c.MeanTimeBetweenKills <= 0:
		return errors.New("chaos needs a positive meantimebetweenkills")
	case c.MinTimeBetweenKills < 0 || c.MinTimeBetweenKills > c.MeanTimeBetweenKills:
		return errors.New("chaos needs mintimebetweenkills between 0 and meantimebetweenkills")
	case c.MinDowntime < 0 || c.MaxDowntime < c.MinDowntime:
		return errors.New("chaos needs 0 <= mindowntime <= maxdowntime")
	// negated, so that NaN fails too
	case !(c.CrashLoop.Probability >= 0 && c.CrashLoop.Probability <= 1):
		return errors.New("chaos needs a crashloop probability between 0 and 1")
	case c.CrashLoop.Uptime < 0 || c.CrashLoop.Downtime < 0:
		return errors.New("chaos needs a crashloop uptime and downtime of at least 0")
	}
	return nil
}

// NewSchedule returns the kills for numHosts history hosts. The same config always gives the same kills, so a failed
// run can be replayed with its seed. cfg must be valid and numHosts positive.
func NewSchedule(cfg Config, numHosts int) Schedule {
	rng := rand.New(rand.NewPCG(cfg.Seed, cfg.Seed))
	maxGap := 2*cfg.MeanTimeBetweenKills - cfg.MinTimeBetweenKills
	s := Schedule{crashLoop: cfg.CrashLoop}
	at := time.Duration(0)
	for {
		at += between(rng, cfg.MinTimeBetweenKills, maxGap)
		if at > cfg.Duration {
			return s
		}
		s.Kills = append(s.Kills, Kill{
			At:        at,
			Host:      rng.IntN(numHosts),
			Downtime:  between(rng, cfg.MinDowntime, cfg.MaxDowntime),
			CrashLoop: rng.Float64() < cfg.CrashLoop.Probability,
		})
	}
}

// between returns a duration in [lo, hi), or lo when hi <= lo.
func between(rng *rand.Rand, lo, hi time.Duration) time.Duration {
	return lo + time.Duration(rng.Float64()*float64(max(hi-lo, 0)))
}

// Run kills the hosts on the schedule, one kill at a time. Kill times are offsets from the start, so a kill that is
// late because the previous one took longer runs at once. When ctx is done, Run starts the current host again and
// returns, so every host runs when it returns.
func (s Schedule) Run(ctx context.Context, cluster Cluster) {
	start := time.Now()
	for _, k := range s.Kills {
		if !sleep(ctx, time.Until(start.Add(k.At))) {
			return
		}
		s.kill(ctx, k, cluster)
	}
}

// kill stops the host, starts it again after its down time, and for a crash loop does it once more.
func (s Schedule) kill(ctx context.Context, k Kill, cluster Cluster) {
	cluster.StopHistoryHost(k.Host)
	sleep(ctx, k.Downtime)
	cluster.StartHistoryHost(k.Host)
	if !k.CrashLoop || !sleep(ctx, s.crashLoop.Uptime) {
		return
	}
	cluster.StopHistoryHost(k.Host)
	sleep(ctx, s.crashLoop.Downtime)
	cluster.StartHistoryHost(k.Host)
}

// sleep waits for d and returns true, or returns false at once when ctx is done.
func sleep(ctx context.Context, d time.Duration) bool {
	// select picks at random when both are ready, so check ctx first
	if ctx.Err() != nil {
		return false
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
