package queuev2

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common/cache"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	ctask "github.com/uber/cadence/common/task"
	hcommon "github.com/uber/cadence/service/history/common"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/engine"
	hresource "github.com/uber/cadence/service/history/resource"
	"github.com/uber/cadence/service/history/shard"
	"github.com/uber/cadence/service/history/task"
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

// acquire loads the shard through the real shard controller: GetShard, then UpdateShard with a new
// range ID. The engine factory builds the queue stack on the new shard context.
func (s *sim) acquire() {
	h := s.h
	factory := shard.NewMockEngineFactory(s.ctrl)
	factory.EXPECT().CreateEngine(gomock.Any()).DoAndReturn(func(sc shard.Context) engine.Engine {
		s.buildStack(sc)
		return h.eng
	})
	_, err := shard.NewShardController(h.res, factory, s.cfg, nil).GetEngineForShard(0)
	require.NoError(s.t, err)
}

// buildStack builds the cached timer queue like timer_queue_factory.go, without starting it.
func (s *sim) buildStack(sc shard.Context) {
	h := s.h
	h.sh = sc
	scope := sc.GetMetricsClient().Scope(metrics.TimerQueueProcessorV2Scope)
	opts := &Options{
		PageSize:                           s.cfg.TimerTaskBatchSize,
		DeleteBatchSize:                    s.cfg.TimerTaskDeleteBatchSize,
		MaxPollRPS:                         s.cfg.TimerProcessorMaxPollRPS,
		MaxPollInterval:                    s.cfg.TimerProcessorMaxPollInterval,
		MaxPollIntervalJitterCoefficient:   s.cfg.TimerProcessorMaxPollIntervalJitterCoefficient,
		UpdateAckInterval:                  s.cfg.TimerProcessorUpdateAckInterval,
		UpdateAckIntervalJitterCoefficient: s.cfg.TimerProcessorUpdateAckIntervalJitterCoefficient,
		MaxPendingTasksCount:               s.cfg.QueueMaxPendingTaskCount,
		CriticalPendingTaskCount:           s.cfg.QueueCriticalPendingTaskCount,
		EnablePendingTaskCountAlert:        func() bool { return false },
		MaxVirtualQueueCount:               s.cfg.QueueMaxVirtualQueueCount,
	}
	dbReader := NewQueueReader(sc, persistence.HistoryTaskCategoryTimer, opts.MaxPollInterval, opts.MaxPollIntervalJitterCoefficient)
	h.reader = newCachedScheduledQueueReader(dbReader, newInMemQueue(), sc, scope)
	q := newScheduledQueue(sc, persistence.HistoryTaskCategoryTimer, task.NewMockProcessor(s.ctrl), task.NewMockExecutor(s.ctrl),
		log.NewNoop(), sc.GetMetricsClient(), scope, h.reader, opts)
	h.qb = q.base
	h.qb.updateQueueStateTimer = h.clk.NewTimer(time.Hour)
	h.qb.taskInitializer = s.taskInit
	h.qb.virtualQueueManager = s.virtualQueueManager()
	cq := newCachedQueue(q, q.base, h.reader)
	h.eng = engine.NewMockEngine(s.ctrl)
	h.eng.EXPECT().Start().AnyTimes()
	h.eng.EXPECT().Stop().AnyTimes()
	h.eng.EXPECT().NotifyNewTimerTasks(gomock.Any()).DoAndReturn(func(info *hcommon.NotifyTaskInfo) {
		cq.NotifyNewTask("", info)
	}).AnyTimes()
	sc.SetEngine(h.eng)
}

// virtualQueueManager keeps the slices in h.slices. A new slice is merged into the last one, except
// for the first slice and once per VirtualSliceForceAppendInterval, like appendOrMergeSlice.
func (s *sim) virtualQueueManager() VirtualQueueManager {
	h := s.h
	m := NewMockVirtualQueueManager(s.ctrl)
	m.EXPECT().AddNewVirtualSliceToRootQueue(gomock.Any()).DoAndReturn(func(sl VirtualSlice) {
		if now := h.clk.Now(); len(h.slices) == 0 || now.After(h.nextForce) {
			h.slices = append(h.slices, sl)
			h.nextForce = now.Add(s.cfg.VirtualSliceForceAppendInterval())
			return
		}
		if merged, ok := h.slices[len(h.slices)-1].TryMergeWithVirtualSlice(sl); ok {
			h.slices = append(h.slices[:len(h.slices)-1], merged...)
			return
		}
		h.slices = append(h.slices, sl)
	}).AnyTimes()
	m.EXPECT().UpdateAndGetState().DoAndReturn(func() map[int64][]VirtualSliceState {
		var states []VirtualSliceState
		kept := h.slices[:0]
		for _, sl := range h.slices {
			if st := sl.UpdateAndGetState(); !sl.IsEmpty() {
				kept = append(kept, sl)
				states = append(states, st)
			}
		}
		h.slices = kept
		return map[int64][]VirtualSliceState{rootQueueID: states}
	}).AnyTimes()
	m.EXPECT().GetMinReadLevel().DoAndReturn(func() persistence.HistoryTaskKey {
		minKey := persistence.MaximumHistoryTaskKey
		for _, sl := range h.slices {
			minKey = persistence.MinHistoryTaskKey(minKey, sl.GetReadLevel())
		}
		return minKey
	}).AnyTimes()
	return m
}

// taskInit makes a task mock for each task that a slice reads. fire acks it.
func (s *sim) taskInit(t persistence.Task) task.Task {
	d := &deliveredTask{id: t.GetTaskID()}
	m := task.NewMockTask(s.ctrl)
	m.EXPECT().GetTaskKey().Return(t.GetTaskKey()).AnyTimes()
	m.EXPECT().GetDomainID().Return("d").AnyTimes()
	m.EXPECT().State().DoAndReturn(func() ctask.State {
		if d.acked {
			return ctask.TaskStateAcked
		}
		return ctask.TaskStatePending
	}).AnyTimes()
	m.EXPECT().Cancel().AnyTimes()
	s.h.delivered = append(s.h.delivered, d)
	return m
}
