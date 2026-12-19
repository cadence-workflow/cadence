package queuev2

import (
	"context"
	"testing"
	"time"

	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common/cache"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/engine"
	hresource "github.com/uber/cadence/service/history/resource"
	"github.com/uber/cadence/service/history/shard"
)

// hostResource replaces the testify persistence mocks of resource.Test with the fake database.
type hostResource struct {
	*hresource.Test
	em persistence.ExecutionManager
	sm persistence.ShardManager
}

func (r *hostResource) GetExecutionManager() persistence.ExecutionManager { return r.em }
func (r *hostResource) GetShardManager() persistence.ShardManager         { return r.sm }

type deliveredTask struct {
	id    int64
	acked bool
}

type simHost struct {
	res       *hostResource
	clk       clock.MockedTimeSource
	sh        shard.Context
	reader    *cachedScheduledQueueReader
	qb        *queueBase
	eng       *engine.MockEngine
	slices    []VirtualSlice
	delivered []*deliveredTask // read and not fired yet
	nextForce time.Time
}

type heldOp struct {
	kind opKind
	g    *gate
	done chan struct{}
}

type sim struct {
	t     *testing.T
	ctrl  *gomock.Controller
	cfg   *config.Config
	st    *simStore
	h     *simHost
	fired map[int64]bool
	held  []*heldOp
}

func newSim(t *testing.T) *sim {
	start := time.Date(2030, 6, 1, 10, 0, 0, 0, time.UTC)
	s := &sim{t: t, ctrl: gomock.NewController(t), cfg: config.NewForTest(), st: newSimStore(start), fired: map[int64]bool{}}
	cfg := s.cfg
	cfg.EnableTimerQueueV2 = func(int) bool { return true }
	cfg.ShardUpdateMinInterval = dynamicproperties.GetDurationPropertyFn(0) // the shard throttles this on the real clock
	cfg.TimerProcessorCachedQueueReaderMode = dynamicproperties.GetStringPropertyFnFilteredByShardID("enabled")
	cfg.TimerTaskBatchSize = dynamicproperties.GetIntPropertyFn(5)
	cfg.TimerProcessorMaxPollInterval = dynamicproperties.GetDurationPropertyFn(10 * time.Minute)
	cfg.TimerProcessorMaxPollIntervalJitterCoefficient = dynamicproperties.GetFloatPropertyFn(0)
	cfg.TimerProcessorCacheTimeEvictionWindow = dynamicproperties.GetDurationPropertyFn(time.Minute)
	cfg.TimerProcessorCachePrefetchTriggerWindow = dynamicproperties.GetDurationPropertyFn(time.Minute)
	cfg.TimerProcessorCachedQueueReaderShadowSampleInterval = dynamicproperties.GetDurationPropertyFn(0) // a shadow sample reads from the DB and would hide cache misses

	em := persistence.NewMockExecutionManager(s.ctrl)
	em.EXPECT().UpdateWorkflowExecution(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, req *persistence.UpdateWorkflowExecutionRequest) (*persistence.UpdateWorkflowExecutionResponse, error) {
			return s.st.updateWorkflow(req)
		}).AnyTimes()
	em.EXPECT().GetHistoryTasks(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, req *persistence.GetHistoryTasksRequest) (*persistence.GetHistoryTasksResponse, error) {
			return s.st.getTasks(req)
		}).AnyTimes()
	em.EXPECT().RangeCompleteHistoryTask(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, req *persistence.RangeCompleteHistoryTaskRequest) (*persistence.RangeCompleteHistoryTaskResponse, error) {
			return s.st.rangeDelete(req)
		}).AnyTimes()
	sm := persistence.NewMockShardManager(s.ctrl)
	sm.EXPECT().GetShard(gomock.Any(), gomock.Any()).DoAndReturn(
		func(context.Context, *persistence.GetShardRequest) (*persistence.GetShardResponse, error) {
			return s.st.getShard()
		}).AnyTimes()
	sm.EXPECT().UpdateShard(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, req *persistence.UpdateShardRequest) error {
			return s.st.updateShard(req)
		}).AnyTimes()

	res := hresource.NewTest(t, s.ctrl, metrics.History)
	res.Logger = log.NewNoop()
	clk := clock.NewMockedTimeSourceAt(start)
	res.TimeSource = clk
	res.DomainCache.EXPECT().GetDomainByID(gomock.Any()).Return(
		cache.NewLocalDomainCacheEntryForTest(&persistence.DomainInfo{ID: "d", Name: "d"}, &persistence.DomainConfig{}, "active"), nil).AnyTimes()
	res.MembershipResolver.EXPECT().Lookup(gomock.Any(), gomock.Any()).Return(res.GetHostInfo(), nil).AnyTimes()
	s.h = &simHost{res: &hostResource{Test: res, em: em, sm: sm}, clk: clk}
	return s
}
