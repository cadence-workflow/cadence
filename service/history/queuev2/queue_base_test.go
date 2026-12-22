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
			name:                     "Successfully update queue state after deleting tasks in two batches",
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
				mockShard.EXPECT().GetShardID().Return(0).AnyTimes()
				mockShard.EXPECT().GetExecutionManager().Return(mockExecutionManager).AnyTimes()
				request := &persistence.RangeCompleteHistoryTaskRequest{
					TaskCategory:        persistence.HistoryTaskCategoryTransfer,
					InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
					ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
					PageSize:            100,
					ShardID:             common.Ptr(0),
				}
				gomock.InOrder(
					mockExecutionManager.EXPECT().RangeCompleteHistoryTask(gomock.Any(), request).Return(&persistence.RangeCompleteHistoryTaskResponse{TasksCompleted: 100}, nil),
					mockExecutionManager.EXPECT().RangeCompleteHistoryTask(gomock.Any(), request).Return(&persistence.RangeCompleteHistoryTaskResponse{TasksCompleted: 10}, nil),
					mockShard.EXPECT().UpdateQueueState(persistence.HistoryTaskCategoryTransfer, gomock.Any()).Return(nil),
				)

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

			queueBase.updateQueueStateTimer.Stop()

			// Execute
			queueBase.updateQueueState(context.Background())

			// Verify
			if !tt.expectError {
				assert.Equal(t, tt.expectedExclusiveAckLevel, queueBase.exclusiveAckLevel)
			}
			assertTimerFiresAfter(t, mockTimeSource.(clock.MockedTimeSource), queueBase.updateQueueStateTimer, time.Second*11)
		})
	}
}

func assertTimerFiresAfter(t *testing.T, timeSource clock.MockedTimeSource, timer clock.Timer, d time.Duration) {
	t.Helper()
	timeSource.Advance(d)
	select {
	case <-timer.Chan():
	default:
		t.Error("the update queue state timer was not reset")
	}
}

func TestQueueBase_UpdateQueueState_Timer(t *testing.T) {
	timerKey := func(seconds int64) persistence.HistoryTaskKey {
		return persistence.NewHistoryTaskKey(time.Unix(seconds, 0), 0)
	}

	tests := map[string]struct {
		persistedAckLevel    time.Time
		deletedTimerAckLevel persistence.HistoryTaskKey
		updateQueueStateErr  error
		rangeCompleteErr     error
		fullBatches          int // delete queries that remove a whole page before the last one
		maxBatchCount        int
		wantDeleteUpTo       *persistence.HistoryTaskKey
		wantDeletedLevel     persistence.HistoryTaskKey
	}{
		"deletes from the minimum key to the persisted ack level": {
			persistedAckLevel: time.Unix(150, 0),
			wantDeleteUpTo:    common.Ptr(timerKey(150)),
			wantDeletedLevel:  timerKey(150),
		},
		"nothing persisted yet": {
			wantDeletedLevel: persistence.MinimumHistoryTaskKey,
		},
		"persisted ack level did not move": {
			persistedAckLevel:    time.Unix(150, 0),
			deletedTimerAckLevel: timerKey(150),
			wantDeletedLevel:     timerKey(150),
		},
		"a failed queue state save does not block deleting below an earlier persisted level": {
			persistedAckLevel:    time.Unix(150, 0),
			deletedTimerAckLevel: timerKey(120),
			updateQueueStateErr:  assert.AnError,
			wantDeleteUpTo:       common.Ptr(timerKey(150)),
			wantDeletedLevel:     timerKey(150),
		},
		"a failed delete is retried next time": {
			persistedAckLevel:    time.Unix(150, 0),
			deletedTimerAckLevel: timerKey(120),
			rangeCompleteErr:     assert.AnError,
			wantDeleteUpTo:       common.Ptr(timerKey(150)),
			wantDeletedLevel:     timerKey(120),
		},
		"a persisted ack level below the deleted level is not deleted again": {
			persistedAckLevel:    time.Unix(120, 0),
			deletedTimerAckLevel: timerKey(150),
			wantDeletedLevel:     timerKey(150),
		},
		"tasks deleted in several batches within the max number of delete batches": {
			persistedAckLevel:    time.Unix(150, 0),
			deletedTimerAckLevel: timerKey(120),
			fullBatches:          2,
			maxBatchCount:        5,
			wantDeleteUpTo:       common.Ptr(timerKey(150)),
			wantDeletedLevel:     timerKey(150),
		},
		"tasks left after the max number of delete batches are deleted next time": {
			persistedAckLevel:    time.Unix(150, 0),
			deletedTimerAckLevel: timerKey(120),
			fullBatches:          5,
			maxBatchCount:        5,
			wantDeleteUpTo:       common.Ptr(timerKey(150)),
			wantDeletedLevel:     timerKey(120),
		},
		"a max batch count of 0 still makes one delete query": {
			persistedAckLevel:    time.Unix(150, 0),
			deletedTimerAckLevel: timerKey(120),
			fullBatches:          1,
			wantDeleteUpTo:       common.Ptr(timerKey(150)),
			wantDeletedLevel:     timerKey(120),
		},
		"a negative max batch count still makes one delete query": {
			persistedAckLevel:    time.Unix(150, 0),
			deletedTimerAckLevel: timerKey(120),
			fullBatches:          1,
			maxBatchCount:        -1,
			wantDeleteUpTo:       common.Ptr(timerKey(150)),
			wantDeletedLevel:     timerKey(120),
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockShard := shard.NewMockContext(ctrl)
			mockExecutionManager := persistence.NewMockExecutionManager(ctrl)
			mockVirtualQueueManager := NewMockVirtualQueueManager(ctrl)
			mockMonitor := NewMockMonitor(ctrl)
			mockTimeSource := clock.NewMockedTimeSource()

			mockMonitor.EXPECT().GetTotalPendingTaskCount().Return(0)
			mockVirtualQueueManager.EXPECT().UpdateAndGetState().Return(map[int64][]VirtualSliceState{
				0: {{Range: Range{InclusiveMinTaskKey: timerKey(200), ExclusiveMaxTaskKey: timerKey(300)}, Predicate: NewUniversalPredicate()}},
			})
			mockShard.EXPECT().GetShardID().Return(0).AnyTimes()
			mockShard.EXPECT().GetExecutionManager().Return(mockExecutionManager).AnyTimes()

			// the queue state is saved before anything is deleted
			calls := []any{
				mockShard.EXPECT().UpdateQueueState(persistence.HistoryTaskCategoryTimer, gomock.Any()).Return(tc.updateQueueStateErr),
				mockShard.EXPECT().GetPersistedTimerAckLevel().Return(tc.persistedAckLevel),
			}
			if tc.wantDeleteUpTo != nil {
				request := &persistence.RangeCompleteHistoryTaskRequest{
					TaskCategory:        persistence.HistoryTaskCategoryTimer,
					InclusiveMinTaskKey: persistence.MinimumHistoryTaskKey,
					ExclusiveMaxTaskKey: *tc.wantDeleteUpTo,
					PageSize:            100,
					ShardID:             common.Ptr(0),
				}
				for i := 0; i < tc.fullBatches; i++ {
					calls = append(calls, mockExecutionManager.EXPECT().RangeCompleteHistoryTask(gomock.Any(), request).
						Return(&persistence.RangeCompleteHistoryTaskResponse{TasksCompleted: 100}, nil))
				}
				if tc.fullBatches < max(tc.maxBatchCount, 1) {
					calls = append(calls, mockExecutionManager.EXPECT().RangeCompleteHistoryTask(gomock.Any(), request).
						Return(&persistence.RangeCompleteHistoryTaskResponse{TasksCompleted: persistence.UnknownNumRowsAffected}, tc.rangeCompleteErr))
				}
			}
			gomock.InOrder(calls...)

			queueBase := &queueBase{
				shard:                 mockShard,
				metricsClient:         metrics.NoopClient,
				metricsScope:          metrics.NoopScope,
				logger:                testlogger.New(t),
				category:              persistence.HistoryTaskCategoryTimer,
				timeSource:            mockTimeSource,
				monitor:               mockMonitor,
				virtualQueueManager:   mockVirtualQueueManager,
				exclusiveAckLevel:     timerKey(100),
				deletedTimerAckLevel:  tc.deletedTimerAckLevel,
				newVirtualSliceState:  VirtualSliceState{Range: Range{InclusiveMinTaskKey: timerKey(1000), ExclusiveMaxTaskKey: persistence.MaximumHistoryTaskKey}},
				updateQueueStateTimer: mockTimeSource.NewTimer(time.Second * 10),
				options: &Options{
					DeleteBatchSize:                    dynamicproperties.GetIntPropertyFn(100),
					DeleteMaxBatchCount:                dynamicproperties.GetIntPropertyFn(tc.maxBatchCount),
					UpdateAckInterval:                  dynamicproperties.GetDurationPropertyFn(time.Second * 10),
					UpdateAckIntervalJitterCoefficient: dynamicproperties.GetFloatPropertyFn(0.1),
				},
			}

			queueBase.updateQueueStateTimer.Stop()

			queueBase.updateQueueState(context.Background())

			// the in-memory ack level moves without a delete up to it
			assert.Equal(t, timerKey(200), queueBase.exclusiveAckLevel)
			assert.Equal(t, tc.wantDeletedLevel, queueBase.deletedTimerAckLevel)
			assertTimerFiresAfter(t, mockTimeSource, queueBase.updateQueueStateTimer, time.Second*11)
		})
	}
}

func TestQueueBase_CompleteTaskBatch(t *testing.T) {
	tests := map[string]struct {
		category                   persistence.HistoryTaskCategory
		inclusiveMin, exclusiveMax persistence.HistoryTaskKey
		wantMin, wantMax           persistence.HistoryTaskKey
	}{
		"scheduled task keys are sent with task ID 0": {
			category:     persistence.HistoryTaskCategoryTimer,
			inclusiveMin: persistence.NewHistoryTaskKey(time.Unix(100, 0), 9),
			exclusiveMax: persistence.NewHistoryTaskKey(time.Unix(200, 0), 7),
			wantMin:      persistence.NewHistoryTaskKey(time.Unix(100, 0), 0),
			wantMax:      persistence.NewHistoryTaskKey(time.Unix(200, 0), 0),
		},
		"immediate task keys are sent as they are": {
			category:     persistence.HistoryTaskCategoryTransfer,
			inclusiveMin: persistence.NewImmediateTaskKey(100),
			exclusiveMax: persistence.NewImmediateTaskKey(200),
			wantMin:      persistence.NewImmediateTaskKey(100),
			wantMax:      persistence.NewImmediateTaskKey(200),
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockShard := shard.NewMockContext(ctrl)
			mockExecutionManager := persistence.NewMockExecutionManager(ctrl)
			mockShard.EXPECT().GetShardID().Return(0)
			mockShard.EXPECT().GetExecutionManager().Return(mockExecutionManager)
			mockExecutionManager.EXPECT().RangeCompleteHistoryTask(gomock.Any(), &persistence.RangeCompleteHistoryTaskRequest{
				TaskCategory:        tc.category,
				InclusiveMinTaskKey: tc.wantMin,
				ExclusiveMaxTaskKey: tc.wantMax,
				PageSize:            100,
				ShardID:             common.Ptr(0),
			}).Return(&persistence.RangeCompleteHistoryTaskResponse{TasksCompleted: 10}, nil)

			queueBase := &queueBase{
				shard:    mockShard,
				category: tc.category,
				options:  &Options{DeleteBatchSize: dynamicproperties.GetIntPropertyFn(100)},
			}

			hasMore, err := queueBase.completeTaskBatch(context.Background(), tc.inclusiveMin, tc.exclusiveMax)
			assert.NoError(t, err)
			assert.False(t, hasMore)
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
