package tasklist

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/uber/cadence/common/clock"
	commonConfig "github.com/uber/cadence/common/config"
	"github.com/uber/cadence/common/dynamicconfig"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/matching/config"
)

// MustOffer has to give a task the whole match timeout after the rate limiter granted a token,
// however long the wait for that token was.
func TestMustOfferMatchTimeout(t *testing.T) {
	const (
		// the limiter below hands out one token per tokenWait
		tokenWait = 2 * time.Second
		// deliberately shorter than tokenWait: the old approach of sharing one deadline could not work with it
		matchTimeout = 500 * time.Millisecond
	)
	tests := []struct {
		name         string
		matchTimeout time.Duration
		ctxTimeout   time.Duration // zero for no deadline
		cancelAfter  time.Duration // zero for never
		pollAfter    time.Duration // zero for no poller
		wantErr      error
		wantElapsed  time.Duration
	}{
		{
			name:         "no poller: the match timeout starts after the token wait",
			matchTimeout: matchTimeout,
			wantErr:      context.DeadlineExceeded,
			wantElapsed:  tokenWait + matchTimeout,
		},
		{
			name:         "poller arriving after the token wait is matched",
			matchTimeout: matchTimeout,
			pollAfter:    tokenWait + matchTimeout/2,
			wantElapsed:  tokenWait + matchTimeout/2,
		},
		{
			name:         "poller arriving after the match timeout is too late",
			matchTimeout: matchTimeout,
			pollAfter:    tokenWait + 2*matchTimeout,
			wantErr:      context.DeadlineExceeded,
			wantElapsed:  tokenWait + matchTimeout,
		},
		{
			name:        "no match timeout: only the context bounds the match",
			ctxTimeout:  10 * time.Second,
			wantErr:     context.DeadlineExceeded,
			wantElapsed: 10 * time.Second,
		},
		{
			name:         "cancellation interrupts the token wait",
			matchTimeout: matchTimeout,
			cancelAfter:  time.Second,
			wantErr:      context.Canceled,
			wantElapsed:  time.Second,
		},
		{
			name:         "context deadline before the next token is throttled without waiting",
			matchTimeout: matchTimeout,
			ctxTimeout:   time.Second,
			wantErr:      ErrTasklistThrottled,
			wantElapsed:  0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				cfg := config.NewConfig(dynamicconfig.NewNopCollection(), dynamicconfig.NewNopCollection(), "some random hostname", commonConfig.RPC{}, func() []string { return nil })
				taskList := NewTestTaskListID(t, "domain-id", "tl", persistence.TaskListTypeActivity)
				tlCfg := newTaskListConfig(taskList, cfg, testDomainName)
				// stay on the local match path, forwarding is not what is tested here
				tlCfg.LocalTaskWaitTime = func() time.Duration { return time.Minute }
				limiter := clock.NewRatelimiter(rate.Every(tokenWait), 1)
				require.True(t, limiter.Allow()) // the next token is tokenWait away
				matcher := newTaskMatcher(tlCfg, nil, metrics.NoopScope, nil, log.NewNoop(), taskList, types.TaskListKindNormal, limiter)
				task := newInternalTask(&persistence.TaskInfo{TaskID: 1}, nil, types.TaskSourceDbBacklog, "", false, "")

				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if tc.ctxTimeout > 0 {
					ctx, cancel = context.WithTimeout(ctx, tc.ctxTimeout)
					defer cancel()
				}
				if tc.cancelAfter > 0 {
					time.AfterFunc(tc.cancelAfter, cancel)
				}
				if tc.pollAfter > 0 {
					time.AfterFunc(tc.pollAfter, func() {
						pollCtx, cancelPoll := context.WithTimeout(context.Background(), time.Second)
						defer cancelPoll()
						got, err := matcher.Poll(pollCtx, "")
						if assert.NoError(t, err) {
							assert.Same(t, task, got)
						}
					})
				}

				start := time.Now()
				err := matcher.MustOffer(ctx, task, tc.matchTimeout)

				if tc.wantErr != nil {
					assert.ErrorIs(t, err, tc.wantErr)
				} else {
					assert.NoError(t, err)
				}
				assert.Equal(t, tc.wantElapsed, time.Since(start))
				synctest.Wait()
			})
		})
	}
}
