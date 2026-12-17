package queuev2

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/cluster"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log/testlogger"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/shard"
	"github.com/uber/cadence/service/history/task"
)

func TestQueueBase_ProcessNewTasks(t *testing.T) {
	tests := []struct {
		name                         string
		category                     persistence.HistoryTaskCategory
		initialVirtualSlice          VirtualSliceState
		expectedVirtualSlices        []VirtualSlice
		expectedNewVirtualSliceState VirtualSliceState
		expectError                  bool
		setupMocks                   func(*gomock.Controller) (*shard.MockContext, *task.MockProcessor, clock.TimeSource, *MockVirtualQueueManager)
	}{
		{
			name:     "Successfully process new tasks for immediate category",
			category: persistence.HistoryTaskCategoryTransfer,
			initialVirtualSlice: VirtualSliceState{
				Range: Range{
					InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
					ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
				},
				Predicate: NewUniversalPredicate(),
			},
			expectedNewVirtualSliceState: VirtualSliceState{
				Range: Range{
					InclusiveMinTaskKey: persistence.NewImmediateTaskKey(201),
					ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
				},
				Predicate: NewUniversalPredicate(),
			},
			expectError: false,
			setupMocks: func(ctrl *gomock.Controller) (*shard.MockContext, *task.MockProcessor, clock.TimeSource, *MockVirtualQueueManager) {
				mockShard := shard.NewMockContext(ctrl)
				mockTaskProcessor := task.NewMockProcessor(ctrl)
				mockTimeSource := clock.NewMockedTimeSource()
				mockVirtualQueueManager := NewMockVirtualQueueManager(ctrl)

				mockShard.EXPECT().GetClusterMetadata().Return(cluster.TestActiveClusterMetadata).AnyTimes()
				mockShard.EXPECT().GetTimeSource().Return(mockTimeSource).AnyTimes()
				mockShard.EXPECT().UpdateIfNeededAndGetQueueMaxReadLevel(
					persistence.HistoryTaskCategoryTransfer,
					cluster.TestCurrentClusterName,
				).Return(persistence.NewImmediateTaskKey(200))
				mockVirtualQueueManager.EXPECT().AddNewVirtualSliceToRootQueue(gomock.Any()).DoAndReturn(func(s VirtualSlice) {
					assert.Equal(t, s.GetState().Range.InclusiveMinTaskKey, persistence.NewImmediateTaskKey(100))
					assert.Equal(t, s.GetState().Range.ExclusiveMaxTaskKey, persistence.NewImmediateTaskKey(201))
				})
				return mockShard, mockTaskProcessor, mockTimeSource, mockVirtualQueueManager
			},
		},
		{
			name:     "Successfully process new tasks for scheduled category",
			category: persistence.HistoryTaskCategoryTimer,
			initialVirtualSlice: VirtualSliceState{
				Range: Range{
					InclusiveMinTaskKey: persistence.NewHistoryTaskKey(time.Unix(100, 0), 100),
					ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
				},
				Predicate: NewUniversalPredicate(),
			},
			expectedNewVirtualSliceState: VirtualSliceState{
				Range: Range{
					InclusiveMinTaskKey: persistence.NewHistoryTaskKey(time.Unix(201, 0), 201),
					ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
				},
				Predicate: NewUniversalPredicate(),
			},
			expectError: false,
			setupMocks: func(ctrl *gomock.Controller) (*shard.MockContext, *task.MockProcessor, clock.TimeSource, *MockVirtualQueueManager) {
				mockShard := shard.NewMockContext(ctrl)
				mockTaskProcessor := task.NewMockProcessor(ctrl)
				mockTimeSource := clock.NewMockedTimeSource()
				mockVirtualQueueManager := NewMockVirtualQueueManager(ctrl)

				mockShard.EXPECT().GetClusterMetadata().Return(cluster.TestActiveClusterMetadata).AnyTimes()
				mockShard.EXPECT().GetTimeSource().Return(mockTimeSource).AnyTimes()
				mockShard.EXPECT().UpdateIfNeededAndGetQueueMaxReadLevel(
					persistence.HistoryTaskCategoryTimer,
					cluster.TestCurrentClusterName,
				).Return(persistence.NewHistoryTaskKey(time.Unix(201, 0), 201))
				mockVirtualQueueManager.EXPECT().AddNewVirtualSliceToRootQueue(gomock.Any()).DoAndReturn(func(s VirtualSlice) {
					assert.Equal(t, s.GetState().Range.InclusiveMinTaskKey, persistence.NewHistoryTaskKey(time.Unix(100, 0), 100))
					assert.Equal(t, s.GetState().Range.ExclusiveMaxTaskKey, persistence.NewHistoryTaskKey(time.Unix(201, 0), 201))
				})

				return mockShard, mockTaskProcessor, mockTimeSource, mockVirtualQueueManager
			},
		},
		{
			name:     "No new tasks to process",
			category: persistence.HistoryTaskCategoryTransfer,
			initialVirtualSlice: VirtualSliceState{
				Range: Range{
					InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
					ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
				},
				Predicate: NewUniversalPredicate(),
			},
			expectedNewVirtualSliceState: VirtualSliceState{
				Range: Range{
					InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
					ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
				},
				Predicate: NewUniversalPredicate(),
			},
			expectError: false,
			setupMocks: func(ctrl *gomock.Controller) (*shard.MockContext, *task.MockProcessor, clock.TimeSource, *MockVirtualQueueManager) {
				mockShard := shard.NewMockContext(ctrl)
				mockTaskProcessor := task.NewMockProcessor(ctrl)
				mockTimeSource := clock.NewMockedTimeSource()
				mockVirtualQueueManager := NewMockVirtualQueueManager(ctrl)

				mockShard.EXPECT().GetClusterMetadata().Return(cluster.TestActiveClusterMetadata).AnyTimes()
				mockShard.EXPECT().GetTimeSource().Return(mockTimeSource).AnyTimes()
				mockShard.EXPECT().UpdateIfNeededAndGetQueueMaxReadLevel(
					persistence.HistoryTaskCategoryTransfer,
					cluster.TestCurrentClusterName,
				).Return(persistence.NewImmediateTaskKey(99))

				return mockShard, mockTaskProcessor, mockTimeSource, mockVirtualQueueManager
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Setup
			ctrl := gomock.NewController(t)

			mockShard, mockTaskProcessor, mockTimeSource, mockVirtualQueueManager := tt.setupMocks(ctrl)

			queueBase := &queueBase{
				shard:                mockShard,
				taskProcessor:        mockTaskProcessor,
				metricsClient:        metrics.NoopClient,
				metricsScope:         metrics.NoopScope,
				logger:               testlogger.New(t),
				category:             tt.category,
				timeSource:           mockTimeSource,
				virtualQueueManager:  mockVirtualQueueManager,
				newVirtualSliceState: tt.initialVirtualSlice,
			}

			// Execute
			queueBase.processNewTasks()

			// Verify
			if !tt.expectError {
				assert.Equal(t, queueBase.newVirtualSliceState, tt.expectedNewVirtualSliceState)
			}
		})
	}
}

func TestQueueBase_UpdateQueueState(t *testing.T) {
	tests := []struct {
		name                      string
		category                  persistence.HistoryTaskCategory
		initialExclusiveAckLevel  persistence.HistoryTaskKey
		initialVirtualSliceState  VirtualSliceState
		expectedExclusiveAckLevel persistence.HistoryTaskKey
		expectError               bool
		setupMocks                func(*gomock.Controller) (*shard.MockContext, *task.MockProcessor, clock.TimeSource, *MockVirtualQueueManager, *MockMonitor, *MockMitigator)
	}{
		{
			name:                     "Successfully update queue state with new ack level",
			category:                 persistence.HistoryTaskCategoryTransfer,
			initialExclusiveAckLevel: persistence.NewImmediateTaskKey(100),
			initialVirtualSliceState: VirtualSliceState{
				Range: Range{
					InclusiveMinTaskKey: persistence.NewImmediateTaskKey(1000),
					ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
				},
				Predicate: NewUniversalPredicate(),
			},
			expectedExclusiveAckLevel: persistence.NewImmediateTaskKey(200),
			expectError:               false,
			setupMocks: func(ctrl *gomock.Controller) (*shard.MockContext, *task.MockProcessor, clock.TimeSource, *MockVirtualQueueManager, *MockMonitor, *MockMitigator) {
				mockShard := shard.NewMockContext(ctrl)
				mockTaskProcessor := task.NewMockProcessor(ctrl)
				mockTimeSource := clock.NewMockedTimeSource()
				mockVirtualQueueManager := NewMockVirtualQueueManager(ctrl)
				mockExecutionManager := persistence.NewMockExecutionManager(ctrl)
				mockMonitor := NewMockMonitor(ctrl)
				mockMitigator := NewMockMitigator(ctrl)

				mockMonitor.EXPECT().GetTotalPendingTaskCount().Return(100).Times(1)
				mockShard.EXPECT().GetShardID().Return(0)
				mockShard.EXPECT().GetExecutionManager().Return(mockExecutionManager).AnyTimes()
				mockExecutionManager.EXPECT().RangeCompleteHistoryTask(gomock.Any(), &persistence.RangeCompleteHistoryTaskRequest{
					TaskCategory:        persistence.HistoryTaskCategoryTransfer,
					InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
					ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
					PageSize:            100,
					ShardID:             common.Ptr(0),
				}).Return(&persistence.RangeCompleteHistoryTaskResponse{
					TasksCompleted: 10,
				}, nil)
				mockShard.EXPECT().UpdateQueueState(
					persistence.HistoryTaskCategoryTransfer,
					gomock.Any(),
				).Return(nil)

				mockVirtualQueueManager.EXPECT().UpdateAndGetState().Return(map[int64][]VirtualSliceState{
					1: {
						{
							Range: Range{
								InclusiveMinTaskKey: persistence.NewImmediateTaskKey(200),
								ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(300),
							},
							Predicate: NewUniversalPredicate(),
						},
					},
				})

				return mockShard, mockTaskProcessor, mockTimeSource, mockVirtualQueueManager, mockMonitor, mockMitigator
			},
		},
		{
			name:                     "Failed to range complete history tasks",
			category:                 persistence.HistoryTaskCategoryTransfer,
			initialExclusiveAckLevel: persistence.NewImmediateTaskKey(100),
			initialVirtualSliceState: VirtualSliceState{
				Range: Range{
					InclusiveMinTaskKey: persistence.NewImmediateTaskKey(1000),
					ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
				},
				Predicate: NewUniversalPredicate(),
			},
			expectedExclusiveAckLevel: persistence.NewImmediateTaskKey(100),
			expectError:               true,
			setupMocks: func(ctrl *gomock.Controller) (*shard.MockContext, *task.MockProcessor, clock.TimeSource, *MockVirtualQueueManager, *MockMonitor, *MockMitigator) {
				mockShard := shard.NewMockContext(ctrl)
				mockTaskProcessor := task.NewMockProcessor(ctrl)
				mockTimeSource := clock.NewMockedTimeSource()
				mockVirtualQueueManager := NewMockVirtualQueueManager(ctrl)
				mockExecutionManager := persistence.NewMockExecutionManager(ctrl)
				mockMonitor := NewMockMonitor(ctrl)
				mockMitigator := NewMockMitigator(ctrl)

				mockMonitor.EXPECT().GetTotalPendingTaskCount().Return(100).Times(1)
				mockShard.EXPECT().GetShardID().Return(0)
				mockShard.EXPECT().GetExecutionManager().Return(mockExecutionManager).AnyTimes()
				mockExecutionManager.EXPECT().RangeCompleteHistoryTask(gomock.Any(), &persistence.RangeCompleteHistoryTaskRequest{
					TaskCategory:        persistence.HistoryTaskCategoryTransfer,
					InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
					ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
					PageSize:            100,
					ShardID:             common.Ptr(0),
				}).Return(nil, assert.AnError)

				mockVirtualQueueManager.EXPECT().UpdateAndGetState().Return(map[int64][]VirtualSliceState{
					1: {
						{
							Range: Range{
								InclusiveMinTaskKey: persistence.NewImmediateTaskKey(200),
								ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(300),
							},
							Predicate: NewUniversalPredicate(),
						},
					},
				})

				return mockShard, mockTaskProcessor, mockTimeSource, mockVirtualQueueManager, mockMonitor, mockMitigator
			},
		},
		{
			name:                     "Successfully update queue state with no new ack level",
			category:                 persistence.HistoryTaskCategoryTransfer,
			initialExclusiveAckLevel: persistence.NewImmediateTaskKey(100),
			initialVirtualSliceState: VirtualSliceState{
				Range: Range{
					InclusiveMinTaskKey: persistence.NewImmediateTaskKey(1000),
					ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
				},
				Predicate: NewUniversalPredicate(),
			},
			expectedExclusiveAckLevel: persistence.NewImmediateTaskKey(100),
			expectError:               false,
			setupMocks: func(ctrl *gomock.Controller) (*shard.MockContext, *task.MockProcessor, clock.TimeSource, *MockVirtualQueueManager, *MockMonitor, *MockMitigator) {
				mockShard := shard.NewMockContext(ctrl)
				mockTaskProcessor := task.NewMockProcessor(ctrl)
				mockTimeSource := clock.NewMockedTimeSource()
				mockVirtualQueueManager := NewMockVirtualQueueManager(ctrl)
				mockMonitor := NewMockMonitor(ctrl)
				mockMitigator := NewMockMitigator(ctrl)

				mockMonitor.EXPECT().GetTotalPendingTaskCount().Return(100).Times(1)
				mockShard.EXPECT().UpdateQueueState(
					persistence.HistoryTaskCategoryTransfer,
					gomock.Any(),
				).Return(nil)

				mockVirtualQueueManager.EXPECT().UpdateAndGetState().Return(map[int64][]VirtualSliceState{
					1: {
						{
							Range: Range{
								InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
								ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(300),
							},
							Predicate: NewUniversalPredicate(),
						},
					},
				})

				return mockShard, mockTaskProcessor, mockTimeSource, mockVirtualQueueManager, mockMonitor, mockMitigator
			},
		},
		{
			name:                     "Failed to update queue state",
			category:                 persistence.HistoryTaskCategoryTransfer,
			initialExclusiveAckLevel: persistence.NewImmediateTaskKey(300),
			initialVirtualSliceState: VirtualSliceState{
				Range: Range{
					InclusiveMinTaskKey: persistence.NewImmediateTaskKey(1000),
					ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
				},
				Predicate: NewUniversalPredicate(),
			},
			expectedExclusiveAckLevel: persistence.NewImmediateTaskKey(200),
			expectError:               true,
			setupMocks: func(ctrl *gomock.Controller) (*shard.MockContext, *task.MockProcessor, clock.TimeSource, *MockVirtualQueueManager, *MockMonitor, *MockMitigator) {
				mockShard := shard.NewMockContext(ctrl)
				mockTaskProcessor := task.NewMockProcessor(ctrl)
				mockTimeSource := clock.NewMockedTimeSource()
				mockVirtualQueueManager := NewMockVirtualQueueManager(ctrl)
				mockMonitor := NewMockMonitor(ctrl)
				mockMitigator := NewMockMitigator(ctrl)

				mockMonitor.EXPECT().GetTotalPendingTaskCount().Return(100).Times(1)
				mockShard.EXPECT().UpdateQueueState(
					persistence.HistoryTaskCategoryTransfer,
					gomock.Any(),
				).Return(assert.AnError)

				mockVirtualQueueManager.EXPECT().UpdateAndGetState().Return(map[int64][]VirtualSliceState{
					1: {
						{
							Range: Range{
								InclusiveMinTaskKey: persistence.NewImmediateTaskKey(200),
								ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(300),
							},
							Predicate: NewUniversalPredicate(),
						},
					},
				})

				return mockShard, mockTaskProcessor, mockTimeSource, mockVirtualQueueManager, mockMonitor, mockMitigator
			},
		},
		{
			name:                     "Timer queue deletes only up to FencedUntilAt minus the max time shift",
			category:                 persistence.HistoryTaskCategoryTimer,
			initialExclusiveAckLevel: persistence.NewHistoryTaskKey(time.Unix(100, 0), 0),
			initialVirtualSliceState: VirtualSliceState{
				Range: Range{
					InclusiveMinTaskKey: persistence.MaximumHistoryTaskKey,
					ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
				},
				Predicate: NewUniversalPredicate(),
			},
			expectedExclusiveAckLevel: persistence.NewHistoryTaskKey(time.Unix(150, 0), 0),
			setupMocks: func(ctrl *gomock.Controller) (*shard.MockContext, *task.MockProcessor, clock.TimeSource, *MockVirtualQueueManager, *MockMonitor, *MockMitigator) {
				mockShard := shard.NewMockContext(ctrl)
				mockExecutionManager := persistence.NewMockExecutionManager(ctrl)
				mockVirtualQueueManager := NewMockVirtualQueueManager(ctrl)
				mockMonitor := NewMockMonitor(ctrl)

				mockMonitor.EXPECT().GetTotalPendingTaskCount().Return(100)
				mockShard.EXPECT().GetFencedUntilAt().Return(time.Unix(151, 0))
				mockShard.EXPECT().GetConfig().Return(&config.Config{TimerProcessorMaxTimeShift: dynamicproperties.GetDurationPropertyFn(time.Second)})
				mockShard.EXPECT().GetShardID().Return(0)
				mockShard.EXPECT().GetExecutionManager().Return(mockExecutionManager)
				mockExecutionManager.EXPECT().RangeCompleteHistoryTask(gomock.Any(), &persistence.RangeCompleteHistoryTaskRequest{
					TaskCategory:        persistence.HistoryTaskCategoryTimer,
					InclusiveMinTaskKey: persistence.NewHistoryTaskKey(time.Unix(100, 0), 0),
					ExclusiveMaxTaskKey: persistence.NewHistoryTaskKey(time.Unix(150, 0), 0),
					PageSize:            100,
					ShardID:             common.Ptr(0),
				}).Return(&persistence.RangeCompleteHistoryTaskResponse{TasksCompleted: 10}, nil)
				mockShard.EXPECT().UpdateQueueState(persistence.HistoryTaskCategoryTimer, gomock.Any()).Return(nil)
				mockVirtualQueueManager.EXPECT().UpdateAndGetState().Return(map[int64][]VirtualSliceState{
					1: {{
						Range: Range{
							InclusiveMinTaskKey: persistence.NewHistoryTaskKey(time.Unix(200, 0), 0),
							ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
						},
						Predicate: NewUniversalPredicate(),
					}},
				})

				return mockShard, task.NewMockProcessor(ctrl), clock.NewMockedTimeSource(), mockVirtualQueueManager, mockMonitor, NewMockMitigator(ctrl)
			},
		},
		{
			name:                     "Timer queue deletes nothing before the first successful write",
			category:                 persistence.HistoryTaskCategoryTimer,
			initialExclusiveAckLevel: persistence.NewHistoryTaskKey(time.Unix(100, 0), 0),
			initialVirtualSliceState: VirtualSliceState{
				Range: Range{
					InclusiveMinTaskKey: persistence.MaximumHistoryTaskKey,
					ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
				},
				Predicate: NewUniversalPredicate(),
			},
			expectedExclusiveAckLevel: persistence.NewHistoryTaskKey(time.Unix(100, 0), 0),
			setupMocks: func(ctrl *gomock.Controller) (*shard.MockContext, *task.MockProcessor, clock.TimeSource, *MockVirtualQueueManager, *MockMonitor, *MockMitigator) {
				mockShard := shard.NewMockContext(ctrl)
				mockVirtualQueueManager := NewMockVirtualQueueManager(ctrl)
				mockMonitor := NewMockMonitor(ctrl)

				mockMonitor.EXPECT().GetTotalPendingTaskCount().Return(100)
				mockShard.EXPECT().GetFencedUntilAt().Return(time.Time{})
				mockShard.EXPECT().GetConfig().Return(&config.Config{TimerProcessorMaxTimeShift: dynamicproperties.GetDurationPropertyFn(time.Second)})
				mockShard.EXPECT().UpdateQueueState(persistence.HistoryTaskCategoryTimer, gomock.Any()).Return(nil)
				mockVirtualQueueManager.EXPECT().UpdateAndGetState().Return(map[int64][]VirtualSliceState{
					1: {{
						Range: Range{
							InclusiveMinTaskKey: persistence.NewHistoryTaskKey(time.Unix(200, 0), 0),
							ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
						},
						Predicate: NewUniversalPredicate(),
					}},
				})

				return mockShard, task.NewMockProcessor(ctrl), clock.NewMockedTimeSource(), mockVirtualQueueManager, mockMonitor, NewMockMitigator(ctrl)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Setup
			ctrl := gomock.NewController(t)

			mockShard, mockTaskProcessor, mockTimeSource, mockVirtualQueueManager, mockMonitor, mockMitigator := tt.setupMocks(ctrl)

			queueBase := &queueBase{
				shard:                 mockShard,
				taskProcessor:         mockTaskProcessor,
				metricsClient:         metrics.NoopClient,
				metricsScope:          metrics.NoopScope,
				logger:                testlogger.New(t),
				category:              tt.category,
				timeSource:            mockTimeSource,
				monitor:               mockMonitor,
				mitigator:             mockMitigator,
				virtualQueueManager:   mockVirtualQueueManager,
				exclusiveAckLevel:     tt.initialExclusiveAckLevel,
				newVirtualSliceState:  tt.initialVirtualSliceState,
				updateQueueStateTimer: mockTimeSource.NewTimer(time.Second * 10),
				options: &Options{
					DeleteBatchSize:                    dynamicproperties.GetIntPropertyFn(100),
					UpdateAckInterval:                  dynamicproperties.GetDurationPropertyFn(time.Second * 10),
					UpdateAckIntervalJitterCoefficient: dynamicproperties.GetFloatPropertyFn(0.1),
				},
			}

			// Execute
			queueBase.updateQueueState(context.Background())

			// Verify
			if !tt.expectError {
				assert.Equal(t, tt.expectedExclusiveAckLevel, queueBase.exclusiveAckLevel)
			}
		})
	}
}

func TestQueueBase_HandleAlert(t *testing.T) {
	ctrl := gomock.NewController(t)

	mockShard := shard.NewMockContext(ctrl)
	mockTaskProcessor := task.NewMockProcessor(ctrl)
	mockTimeSource := clock.NewMockedTimeSource()
	mockVirtualQueueManager := NewMockVirtualQueueManager(ctrl)
	mockMonitor := NewMockMonitor(ctrl)
	mockMitigator := NewMockMitigator(ctrl)
	mockMitigator.EXPECT().Mitigate(Alert{AlertType: AlertTypeQueuePendingTaskCount})

	updateQueueStateCalled := false
	queueBase := &queueBase{
		shard:               mockShard,
		taskProcessor:       mockTaskProcessor,
		metricsClient:       metrics.NoopClient,
		metricsScope:        metrics.NoopScope,
		logger:              testlogger.New(t),
		category:            persistence.HistoryTaskCategoryTransfer,
		timeSource:          mockTimeSource,
		monitor:             mockMonitor,
		mitigator:           mockMitigator,
		virtualQueueManager: mockVirtualQueueManager,
		exclusiveAckLevel:   persistence.NewImmediateTaskKey(100),
		newVirtualSliceState: VirtualSliceState{
			Range: Range{
				InclusiveMinTaskKey: persistence.NewImmediateTaskKey(1000),
				ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey,
			},
			Predicate: NewUniversalPredicate(),
		},
		updateQueueStateTimer: mockTimeSource.NewTimer(time.Second * 10),
		options: &Options{
			DeleteBatchSize:                    dynamicproperties.GetIntPropertyFn(100),
			UpdateAckInterval:                  dynamicproperties.GetDurationPropertyFn(time.Second * 10),
			UpdateAckIntervalJitterCoefficient: dynamicproperties.GetFloatPropertyFn(0.1),
		},
		updateQueueStateFn: func(ctx context.Context) {
			updateQueueStateCalled = true
		},
	}

	queueBase.handleAlert(context.Background(), &Alert{AlertType: AlertTypeQueuePendingTaskCount})

	assert.True(t, updateQueueStateCalled)
}

func TestNewQueueBase(t *testing.T) {
	queueState := &types.QueueState{
		ExclusiveMaxReadLevel: &types.TaskKey{
			TaskID: 400,
		},
		VirtualQueueStates: map[int64]*types.VirtualQueueState{
			rootQueueID: {
				VirtualSliceStates: []*types.VirtualSliceState{
					{
						TaskRange: &types.TaskRange{
							InclusiveMin: &types.TaskKey{
								TaskID: 100,
							},
							ExclusiveMax: &types.TaskKey{
								TaskID: 200,
							},
						},
					},
					{
						TaskRange: &types.TaskRange{
							InclusiveMin: &types.TaskKey{
								TaskID: 200,
							},
							ExclusiveMax: &types.TaskKey{
								TaskID: 300,
							},
						},
					},
				},
			},
			1: {
				VirtualSliceStates: []*types.VirtualSliceState{
					{
						TaskRange: &types.TaskRange{
							InclusiveMin: &types.TaskKey{
								TaskID: 300,
							},
							ExclusiveMax: &types.TaskKey{
								TaskID: 400,
							},
						},
					},
				},
			},
		},
	}
	ctrl := gomock.NewController(t)
	mockShard := shard.NewMockContext(ctrl)
	mockTaskProcessor := task.NewMockProcessor(ctrl)
	mockTimeSource := clock.NewMockedTimeSource()

	mockShard.EXPECT().GetQueueState(persistence.HistoryTaskCategoryTransfer).Return(queueState, nil)

	mockShard.EXPECT().GetTimeSource().Return(mockTimeSource)

	queueBase := newQueueBase(
		mockShard,
		mockTaskProcessor,
		testlogger.New(t),
		metrics.NoopClient,
		metrics.NoopScope,
		persistence.HistoryTaskCategoryTransfer,
		nil,
		NewMockQueueReader(ctrl),
		&Options{
			DeleteBatchSize:    dynamicproperties.GetIntPropertyFn(100),
			RedispatchInterval: dynamicproperties.GetDurationPropertyFn(time.Second * 10),
			MaxPollRPS:         dynamicproperties.GetIntPropertyFn(100),
		},
	)

	assert.Equal(t, persistence.NewImmediateTaskKey(400), queueBase.newVirtualSliceState.Range.InclusiveMinTaskKey)
	virtualQueues := queueBase.virtualQueueManager.VirtualQueues()
	states := make(map[int64][]VirtualSliceState)
	for queueID, virtualQueue := range virtualQueues {
		states[queueID] = virtualQueue.GetState()
	}
	assert.Equal(t, map[int64][]VirtualSliceState{
		rootQueueID: {
			{
				Range:     Range{InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100), ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200)},
				Predicate: NewUniversalPredicate(),
			},
			{
				Range:     Range{InclusiveMinTaskKey: persistence.NewImmediateTaskKey(200), ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(300)},
				Predicate: NewUniversalPredicate(),
			},
		},
		1: {
			{
				Range:     Range{InclusiveMinTaskKey: persistence.NewImmediateTaskKey(300), ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(400)},
				Predicate: NewUniversalPredicate(),
			},
		},
	}, states)
}
