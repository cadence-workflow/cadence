package chaos

import (
	"context"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestConfigValidate(t *testing.T) {
	valid := Config{MeanTimeBetweenKills: 20 * time.Second, MinTimeBetweenKills: 10 * time.Second, MaxDowntime: time.Second}
	tests := []struct {
		name    string
		change  func(*Config)
		wantErr bool
	}{
		{name: "valid", change: func(*Config) {}},
		{name: "no jitter", change: func(c *Config) { c.MinTimeBetweenKills = c.MeanTimeBetweenKills }},
		{name: "zero mean time between kills", change: func(c *Config) { c.MeanTimeBetweenKills, c.MinTimeBetweenKills = 0, 0 }, wantErr: true},
		{name: "min time between kills above the mean", change: func(c *Config) { c.MinTimeBetweenKills = time.Minute }, wantErr: true},
		{name: "negative min time between kills", change: func(c *Config) { c.MinTimeBetweenKills = -time.Second }, wantErr: true},
		{name: "max downtime below min downtime", change: func(c *Config) { c.MinDowntime = 2 * time.Second }, wantErr: true},
		{name: "crash loop probability above 1", change: func(c *Config) { c.CrashLoop.Probability = 1.5 }, wantErr: true},
		{name: "crash loop probability NaN", change: func(c *Config) { c.CrashLoop.Probability = math.NaN() }, wantErr: true},
		{name: "negative crash loop uptime", change: func(c *Config) { c.CrashLoop.Uptime = -time.Second }, wantErr: true},
		{name: "negative crash loop downtime", change: func(c *Config) { c.CrashLoop.Downtime = -time.Second }, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := valid
			tt.change(&cfg)
			if tt.wantErr {
				assert.Error(t, cfg.Validate())
			} else {
				assert.NoError(t, cfg.Validate())
			}
		})
	}
}

func TestNewSchedule(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
	}{
		{
			name: "crash loops only",
			cfg: Config{Seed: 1, Duration: 10 * time.Minute, MeanTimeBetweenKills: 20 * time.Second, MinTimeBetweenKills: 10 * time.Second,
				MinDowntime: 200 * time.Millisecond, MaxDowntime: 1200 * time.Millisecond, CrashLoop: CrashLoopConfig{Probability: 1}},
		},
		{
			name: "plain kills without jitter",
			cfg: Config{Seed: 7, Duration: 10 * time.Minute, MeanTimeBetweenKills: time.Minute, MinTimeBetweenKills: time.Minute,
				MinDowntime: 30 * time.Second, MaxDowntime: 90 * time.Second},
		},
		{
			name: "half of the kills are crash loops",
			cfg: Config{Seed: 3, Duration: 10 * time.Minute, MeanTimeBetweenKills: 10 * time.Second, MinTimeBetweenKills: time.Second,
				MinDowntime: time.Second, MaxDowntime: time.Second, CrashLoop: CrashLoopConfig{Probability: 0.5}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			const numHosts = 3
			require.NoError(t, tt.cfg.Validate())
			s := NewSchedule(tt.cfg, numHosts)
			require.NotEmpty(t, s.Kills)
			assert.Equal(t, s, NewSchedule(tt.cfg, numHosts), "same seed must give the same schedule")

			prev := time.Duration(0)
			for _, k := range s.Kills {
				assert.GreaterOrEqual(t, k.At-prev, tt.cfg.MinTimeBetweenKills)
				assert.LessOrEqual(t, k.At-prev, 2*tt.cfg.MeanTimeBetweenKills-tt.cfg.MinTimeBetweenKills)
				assert.LessOrEqual(t, k.At, tt.cfg.Duration)
				assert.True(t, k.Host >= 0 && k.Host < numHosts, "host %d out of range", k.Host)
				assert.GreaterOrEqual(t, k.Downtime, tt.cfg.MinDowntime)
				assert.LessOrEqual(t, k.Downtime, tt.cfg.MaxDowntime)
				prev = k.At
			}
			hasCrashLoop := slices.ContainsFunc(s.Kills, func(k Kill) bool { return k.CrashLoop })
			hasPlainKill := slices.ContainsFunc(s.Kills, func(k Kill) bool { return !k.CrashLoop })
			assert.Equal(t, tt.cfg.CrashLoop.Probability > 0, hasCrashLoop)
			assert.Equal(t, tt.cfg.CrashLoop.Probability < 1, hasPlainKill)
		})
	}
}

func TestScheduleRun(t *testing.T) {
	crashLoop := CrashLoopConfig{Probability: 1, Uptime: time.Millisecond, Downtime: time.Millisecond}
	tests := []struct {
		name  string
		kills []Kill
		// expect sets the calls in order. cancel cancels the ctx of Run.
		expect func(m *MockCluster, cancel context.CancelFunc) []any
		// cancelFirst cancels the ctx before Run starts.
		cancelFirst bool
		// timeout, when set, ends the ctx of Run after this long.
		timeout time.Duration
	}{
		{
			name:  "plain kill starts the host after its down time",
			kills: []Kill{{Host: 1, Downtime: time.Millisecond}, {At: time.Millisecond, Host: 2}},
			expect: func(m *MockCluster, _ context.CancelFunc) []any {
				return []any{
					m.EXPECT().StopHistoryHost(1), m.EXPECT().StartHistoryHost(1),
					m.EXPECT().StopHistoryHost(2), m.EXPECT().StartHistoryHost(2),
				}
			},
		},
		{
			name:  "crash loop kills the host again after its up time",
			kills: []Kill{{Host: 0, Downtime: time.Millisecond, CrashLoop: true}},
			expect: func(m *MockCluster, _ context.CancelFunc) []any {
				return []any{
					m.EXPECT().StopHistoryHost(0), m.EXPECT().StartHistoryHost(0),
					m.EXPECT().StopHistoryHost(0), m.EXPECT().StartHistoryHost(0),
				}
			},
		},
		{
			name:  "done ctx starts the current host again and skips the rest",
			kills: []Kill{{Host: 0, Downtime: time.Hour, CrashLoop: true}, {At: time.Millisecond, Host: 1}},
			expect: func(m *MockCluster, cancel context.CancelFunc) []any {
				return []any{
					m.EXPECT().StopHistoryHost(0).Do(func(int) { cancel() }),
					m.EXPECT().StartHistoryHost(0),
				}
			},
		},
		{
			name:    "ctx done while waiting for a kill kills nothing",
			kills:   []Kill{{At: time.Hour, Host: 0}},
			timeout: 10 * time.Millisecond,
			expect:  func(*MockCluster, context.CancelFunc) []any { return nil },
		},
		{
			name:        "done ctx before the first kill kills nothing",
			kills:       []Kill{{Host: 0}},
			cancelFirst: true,
			expect:      func(*MockCluster, context.CancelFunc) []any { return nil },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewMockCluster(gomock.NewController(t))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tt.timeout > 0 {
				ctx, cancel = context.WithTimeout(ctx, tt.timeout)
				defer cancel()
			}
			if calls := tt.expect(m, cancel); len(calls) > 0 {
				gomock.InOrder(calls...)
			}
			if tt.cancelFirst {
				cancel()
			}
			Schedule{Kills: tt.kills, crashLoop: crashLoop}.Run(ctx, m)
		})
	}
}
