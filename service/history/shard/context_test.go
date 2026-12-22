// The MIT License (MIT)
//
// Copyright (c) 2017-2020 Uber Technologies Inc.
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package shard

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"github.com/uber-go/tally"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/cache"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/cluster"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/testlogger"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/mocks"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	hcommon "github.com/uber/cadence/service/history/common"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/engine"
	"github.com/uber/cadence/service/history/events"
	"github.com/uber/cadence/service/history/resource"
	"github.com/uber/cadence/service/history/simulation"
)

const (
	testShardID                   = 123
	testRangeID                   = 1
	testTransferMaxReadLevel      = 10
	testMaxTransferSequenceNumber = 100
	testCluster                   = "test-cluster"
	testDomain                    = "test-domain"
	testDomainID                  = "test-domain-id"
	testWorkflowID                = "test-workflow-id"
)

type (
	contextTestSuite struct {
		suite.Suite
		*require.Assertions

		controller       *gomock.Controller
		mockResource     *resource.Test
		mockShardManager *mocks.ShardManager

		metricsClient metrics.Client
		logger        log.Logger

		context *contextImpl
	}
)

func TestContextSuite(t *testing.T) {
	s := new(contextTestSuite)
	suite.Run(t, s)
}

func (s *contextTestSuite) SetupTest() {
	s.Assertions = require.New(s.T())

	s.controller = gomock.NewController(s.T())
	s.mockResource = resource.NewTest(s.T(), s.controller, metrics.History)
	s.mockShardManager = s.mockResource.ShardMgr

	s.metricsClient = metrics.NewClient(tally.NoopScope, metrics.History, metrics.MigrationConfig{})
	s.logger = testlogger.New(s.T())

	s.context = s.newContext()
}

func (s *contextTestSuite) newContext() *contextImpl {
	eventsCache := events.NewMockCache(s.controller)
	config := config.NewForTest()
	shardInfo := &persistence.ShardInfo{
		ShardID: testShardID,
		RangeID: testRangeID,
		// the following fields will be initialized
		// when acquiring the shard if they are nil
		ClusterTransferAckLevel: make(map[string]int64),
		ClusterTimerAckLevel:    make(map[string]time.Time),
		ClusterReplicationLevel: make(map[string]int64),
		TransferProcessingQueueStates: &types.ProcessingQueueStates{
			StatesByCluster: make(map[string][]*types.ProcessingQueueState),
		},
		TimerProcessingQueueStates: &types.ProcessingQueueStates{
			StatesByCluster: make(map[string][]*types.ProcessingQueueState),
		},
		QueueStates: make(map[int32]*types.QueueState),
	}
	context := &contextImpl{
		Resource:                     s.mockResource,
		shardID:                      shardInfo.ShardID,
		rangeID:                      shardInfo.RangeID,
		shardInfo:                    shardInfo,
		activeClusterManager:         s.mockResource.ActiveClusterMgr,
		closeCallback:                func(i int, item *historyShardsItem) {},
		config:                       config,
		logger:                       s.logger,
		throttledLogger:              s.logger,
		taskSequenceNumber:           1,
		immediateTaskMaxReadLevel:    testTransferMaxReadLevel,
		maxTaskSequenceNumber:        testMaxTransferSequenceNumber,
		scheduledTaskMaxReadLevelMap: make(map[string]time.Time),
		remoteClusterCurrentTime:     make(map[string]time.Time),
		failoverLevels:               make(map[persistence.HistoryTaskCategory]map[string]persistence.FailoverLevel),
		eventsCache:                  eventsCache,
	}

	context.executionManager = newNotifyingExecutionManager(s.mockResource.ExecutionMgr, newTaskNotifier(
		context.shardID, context.config, context.logger,
		context.GetEngine, context.fetchClusterCurrentTimesLocked,
	))

	s.Require().True(testMaxTransferSequenceNumber < (1<<context.config.RangeSizeBits), "bad config value")

	return context
}

func (s *contextTestSuite) TearDownTest() {
	s.controller.Finish()
}

// test various setters and getters
func (s *contextTestSuite) TestAccessorMethods() {
	s.Assert().EqualValues(testShardID, s.context.GetShardID())
	s.Assert().Equal(s.mockResource, s.context.GetService())
	s.Assert().Equal(s.mockResource.ExecutionMgr, s.context.GetExecutionManager())
	s.Assert().EqualValues(testTransferMaxReadLevel, s.context.UpdateIfNeededAndGetQueueMaxReadLevel(persistence.HistoryTaskCategoryTransfer, cluster.TestCurrentClusterName).GetTaskID())
	s.Assert().Equal(s.logger, s.context.GetLogger())
	s.Assert().Equal(s.logger, s.context.GetThrottledLogger())

	mockEngine := engine.NewMockEngine(s.controller)
	s.context.SetEngine(mockEngine)
	s.Assert().Equal(mockEngine, s.context.GetEngine())
}

func (s *contextTestSuite) TestTransferQueueState() {
	s.context.shardInfo.TransferAckLevel = 5
	queueState, err := s.context.GetQueueState(persistence.HistoryTaskCategoryTransfer)
	s.NoError(err)
	s.EqualValues(6, queueState.ExclusiveMaxReadLevel.TaskID)

	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Once().Return(nil)
	err = s.context.UpdateQueueState(persistence.HistoryTaskCategoryTransfer, &types.QueueState{
		VirtualQueueStates: map[int64]*types.VirtualQueueState{
			0: {
				VirtualSliceStates: []*types.VirtualSliceState{
					{
						TaskRange: &types.TaskRange{
							InclusiveMin: &types.TaskKey{TaskID: 7},
							ExclusiveMax: &types.TaskKey{TaskID: 10},
						},
					},
				},
			},
		},
		ExclusiveMaxReadLevel: &types.TaskKey{TaskID: 10},
	})
	s.NoError(err)
	queueState, err = s.context.GetQueueState(persistence.HistoryTaskCategoryTransfer)
	s.NoError(err)
	s.EqualValues(10, queueState.ExclusiveMaxReadLevel.TaskID)
	s.Assert().Equal(0, s.context.shardInfo.StolenSinceRenew)

	s.EqualValues(6, s.context.GetQueueAckLevel(persistence.HistoryTaskCategoryTransfer).GetTaskID())
	s.EqualValues(6, s.context.GetQueueClusterAckLevel(persistence.HistoryTaskCategoryTransfer, cluster.TestCurrentClusterName).GetTaskID())
	s.Equal([]*types.ProcessingQueueState{
		{
			Level:    common.Int32Ptr(0),
			AckLevel: common.Int64Ptr(6),
			MaxLevel: common.Int64Ptr(math.MaxInt64),
			DomainFilter: &types.DomainFilter{
				ReverseMatch: true,
			},
		},
	}, s.context.shardInfo.TransferProcessingQueueStates.StatesByCluster[cluster.TestCurrentClusterName])
}

func (s *contextTestSuite) TestTimerQueueState() {
	now := time.Now()
	s.context.shardInfo.TimerAckLevel = now
	queueState, err := s.context.GetQueueState(persistence.HistoryTaskCategoryTimer)
	s.NoError(err)
	s.Equal(now.UnixNano(), queueState.ExclusiveMaxReadLevel.ScheduledTimeNano)

	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Once().Return(nil)
	err = s.context.UpdateQueueState(persistence.HistoryTaskCategoryTimer, &types.QueueState{
		VirtualQueueStates: map[int64]*types.VirtualQueueState{
			0: {
				VirtualSliceStates: []*types.VirtualSliceState{
					{
						TaskRange: &types.TaskRange{
							InclusiveMin: &types.TaskKey{ScheduledTimeNano: now.Add(time.Second).UnixNano()},
							ExclusiveMax: &types.TaskKey{ScheduledTimeNano: now.Add(time.Second * 2).UnixNano()},
						},
					},
				},
			},
		},
		ExclusiveMaxReadLevel: &types.TaskKey{ScheduledTimeNano: now.Add(time.Second * 2).UnixNano()},
	})
	s.NoError(err)
	queueState, err = s.context.GetQueueState(persistence.HistoryTaskCategoryTimer)
	s.NoError(err)
	s.Equal(now.Add(time.Second*2).UnixNano(), queueState.ExclusiveMaxReadLevel.ScheduledTimeNano)
	s.Assert().Equal(0, s.context.shardInfo.StolenSinceRenew)

	s.EqualValues(now.Add(time.Second).UnixNano(), s.context.GetQueueAckLevel(persistence.HistoryTaskCategoryTimer).GetScheduledTime().UnixNano())
	s.EqualValues(now.Add(time.Second).UnixNano(), s.context.GetQueueClusterAckLevel(persistence.HistoryTaskCategoryTimer, cluster.TestCurrentClusterName).GetScheduledTime().UnixNano())
	s.Equal([]*types.ProcessingQueueState{
		{
			Level:    common.Int32Ptr(0),
			AckLevel: common.Int64Ptr(now.Add(time.Second).UnixNano()),
			MaxLevel: common.Int64Ptr(math.MaxInt64),
			DomainFilter: &types.DomainFilter{
				ReverseMatch: true,
			},
		},
	}, s.context.shardInfo.TimerProcessingQueueStates.StatesByCluster[cluster.TestCurrentClusterName])
}

func (s *contextTestSuite) TestTransferAckLevel() {
	// validate default value returned
	s.context.shardInfo.TransferAckLevel = 5
	s.Assert().EqualValues(5, s.context.GetQueueAckLevel(persistence.HistoryTaskCategoryTransfer).GetTaskID())

	// update and validate it's returned
	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Once().Return(nil)
	s.context.UpdateQueueAckLevel(persistence.HistoryTaskCategoryTransfer, persistence.NewImmediateTaskKey(20))
	s.Assert().EqualValues(20, s.context.GetQueueAckLevel(persistence.HistoryTaskCategoryTransfer).GetTaskID())
	s.Assert().Equal(0, s.context.shardInfo.StolenSinceRenew)
}

func (s *contextTestSuite) TestClusterTransferAckLevel() {
	// update and validate cluster transfer ack level
	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Once().Return(nil)
	s.context.UpdateQueueClusterAckLevel(persistence.HistoryTaskCategoryTransfer, cluster.TestCurrentClusterName, persistence.NewImmediateTaskKey(5))
	s.Assert().EqualValues(5, s.context.GetQueueClusterAckLevel(persistence.HistoryTaskCategoryTransfer, cluster.TestCurrentClusterName).GetTaskID())
	s.Assert().Equal(0, s.context.shardInfo.StolenSinceRenew)

	// get cluster transfer ack level for non existing cluster
	s.context.shardInfo.TransferAckLevel = 10
	s.Assert().EqualValues(10, s.context.GetQueueClusterAckLevel(persistence.HistoryTaskCategoryTransfer, "non-existing-cluster").GetTaskID())
}

func (s *contextTestSuite) TestTimerAckLevel() {
	// validate default value returned
	now := time.Now()
	s.context.shardInfo.TimerAckLevel = now
	s.Assert().Equal(now.UnixNano(), s.context.GetQueueAckLevel(persistence.HistoryTaskCategoryTimer).GetScheduledTime().UnixNano())

	// update and validate it's returned
	newTime := time.Now()
	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Once().Return(nil)
	s.context.UpdateQueueAckLevel(persistence.HistoryTaskCategoryTimer, persistence.NewHistoryTaskKey(newTime, 0))
	s.Assert().EqualValues(newTime.UnixNano(), s.context.GetQueueAckLevel(persistence.HistoryTaskCategoryTimer).GetScheduledTime().UnixNano())
	s.Assert().Equal(0, s.context.shardInfo.StolenSinceRenew)
}

func (s *contextTestSuite) TestClusterTimerAckLevel() {
	// update and validate cluster timer ack level
	now := time.Now()
	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Once().Return(nil)
	s.context.UpdateQueueClusterAckLevel(persistence.HistoryTaskCategoryTimer, cluster.TestCurrentClusterName, persistence.NewHistoryTaskKey(now, 0))
	s.Assert().EqualValues(now.UnixNano(), s.context.GetQueueClusterAckLevel(persistence.HistoryTaskCategoryTimer, cluster.TestCurrentClusterName).GetScheduledTime().UnixNano())
	s.Assert().Equal(0, s.context.shardInfo.StolenSinceRenew)

	// get cluster timer ack level for non existing cluster
	s.context.shardInfo.TimerAckLevel = now
	s.Assert().EqualValues(now.UnixNano(), s.context.GetQueueClusterAckLevel(persistence.HistoryTaskCategoryTimer, "non-existing-cluster").GetScheduledTime().UnixNano())
}

func (s *contextTestSuite) TestUpdateTransferFailoverLevel() {
	failoverLevel1 := persistence.FailoverLevel{
		StartTime:    time.Now(),
		MinLevel:     persistence.NewImmediateTaskKey(1),
		CurrentLevel: persistence.NewImmediateTaskKey(10),
		MaxLevel:     persistence.NewImmediateTaskKey(100),
		DomainIDs:    map[string]struct{}{"testDomainID": {}},
	}
	failoverLevel2 := persistence.FailoverLevel{
		StartTime:    time.Now(),
		MinLevel:     persistence.NewImmediateTaskKey(2),
		CurrentLevel: persistence.NewImmediateTaskKey(20),
		MaxLevel:     persistence.NewImmediateTaskKey(200),
		DomainIDs:    map[string]struct{}{"testDomainID2": {}},
	}

	err := s.context.UpdateFailoverLevel(persistence.HistoryTaskCategoryTransfer, "id1", failoverLevel1)
	s.NoError(err)
	err = s.context.UpdateFailoverLevel(persistence.HistoryTaskCategoryTransfer, "id2", failoverLevel2)
	s.NoError(err)

	gotLevels := s.context.GetAllFailoverLevels(persistence.HistoryTaskCategoryTransfer)
	s.Len(gotLevels, 2)
	assert.Equal(s.T(), failoverLevel1, gotLevels["id1"])
	assert.Equal(s.T(), failoverLevel2, gotLevels["id2"])

	err = s.context.DeleteFailoverLevel(persistence.HistoryTaskCategoryTransfer, "id1")
	s.NoError(err)
	gotLevels = s.context.GetAllFailoverLevels(persistence.HistoryTaskCategoryTransfer)
	s.Len(gotLevels, 1)
	assert.Equal(s.T(), failoverLevel2, gotLevels["id2"])
}

func (s *contextTestSuite) TestUpdateTimerFailoverLevel() {
	t := time.Now()
	failoverLevel1 := persistence.FailoverLevel{
		StartTime:    t,
		MinLevel:     persistence.NewHistoryTaskKey(t.Add(time.Minute), 0),
		CurrentLevel: persistence.NewHistoryTaskKey(t.Add(time.Minute*2), 0),
		MaxLevel:     persistence.NewHistoryTaskKey(t.Add(time.Minute*3), 0),
		DomainIDs:    map[string]struct{}{"testDomainID": {}},
	}
	failoverLevel2 := persistence.FailoverLevel{
		StartTime:    t,
		MinLevel:     persistence.NewHistoryTaskKey(t.Add(time.Minute*2), 0),
		CurrentLevel: persistence.NewHistoryTaskKey(t.Add(time.Minute*4), 0),
		MaxLevel:     persistence.NewHistoryTaskKey(t.Add(time.Minute*6), 0),
		DomainIDs:    map[string]struct{}{"testDomainID2": {}},
	}

	err := s.context.UpdateFailoverLevel(persistence.HistoryTaskCategoryTimer, "id1", failoverLevel1)
	s.NoError(err)
	err = s.context.UpdateFailoverLevel(persistence.HistoryTaskCategoryTimer, "id2", failoverLevel2)
	s.NoError(err)

	gotLevels := s.context.GetAllFailoverLevels(persistence.HistoryTaskCategoryTimer)
	s.Len(gotLevels, 2)
	assert.Equal(s.T(), failoverLevel1, gotLevels["id1"])
	assert.Equal(s.T(), failoverLevel2, gotLevels["id2"])

	err = s.context.DeleteFailoverLevel(persistence.HistoryTaskCategoryTimer, "id1")
	s.NoError(err)
	gotLevels = s.context.GetAllFailoverLevels(persistence.HistoryTaskCategoryTimer)
	s.Len(gotLevels, 1)
	assert.Equal(s.T(), failoverLevel2, gotLevels["id2"])
}

func (s *contextTestSuite) TestDomainNotificationVersion() {
	// test initial value
	s.EqualValues(0, s.context.GetDomainNotificationVersion())

	// test updated value
	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Once().Return(nil)
	err := s.context.UpdateDomainNotificationVersion(10)
	s.NoError(err)
	s.EqualValues(10, s.context.GetDomainNotificationVersion())
}

func (s *contextTestSuite) TestTimerMaxReadLevel() {
	// this test requires mocked time since we're comparing timestamps
	s.mockResource.TimeSource = clock.NewMockedTimeSource()

	// get current cluster's level
	gotLevel := s.context.UpdateIfNeededAndGetQueueMaxReadLevel(persistence.HistoryTaskCategoryTimer, cluster.TestCurrentClusterName)
	wantLevel := persistence.NewHistoryTaskKey(s.mockResource.TimeSource.Now().Add(s.context.config.TimerProcessorMaxTimeShift()).Truncate(persistence.DBTimestampMinPrecision), 0)
	s.Equal(wantLevel, gotLevel)

	// get remote cluster's level
	remoteCluster := "remote-cluster"
	now := time.Now()
	s.context.SetCurrentTime(remoteCluster, now)
	gotLevel = s.context.UpdateIfNeededAndGetQueueMaxReadLevel(persistence.HistoryTaskCategoryTimer, remoteCluster)
	wantLevel = persistence.NewHistoryTaskKey(now.Add(s.context.config.TimerProcessorMaxTimeShift()).Truncate(persistence.DBTimestampMinPrecision), 0)
	s.Equal(wantLevel, gotLevel)
}

func (s *contextTestSuite) TestGenerateTransferTaskID() {
	taskID, err := s.context.GenerateTaskID()
	s.Require().NoError(err)
	s.Assert().Equal(int64(1), taskID)

	taskID, err = s.context.GenerateTaskID()
	s.Require().NoError(err)
	s.Assert().Equal(int64(2), taskID)
}

func (s *contextTestSuite) TestGenerateTransferTaskIDs() {
	expectedTaskIDs := []int64{1, 2, 3, 4}

	taskIDs, err := s.context.GenerateTaskIDs(4)
	s.Require().NoError(err)
	s.Assert().Equal(expectedTaskIDs, taskIDs)
}

func (s *contextTestSuite) TestGenerateTransferTaskID_RenewsRange() {
	// we acquire task IDs until testMaxTransferSequenceNumber, then next generation should involve
	// renewing range
	_, err := s.context.GenerateTaskIDs(testMaxTransferSequenceNumber - 1)
	s.Require().NoError(err)

	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Once().Return(nil)

	taskID, err := s.context.GenerateTaskID()
	s.Require().NoError(err)

	newRangeID := testRangeID + 1
	s.Assert().EqualValues(newRangeID, s.context.getRangeID(), "RangeID should be incremented when renewing range")
	expectedTransferTaskID := newRangeID << s.context.config.RangeSizeBits

	s.Assert().EqualValues(expectedTransferTaskID, taskID)
}

func (s *contextTestSuite) TestRenewRangeLockedRetriesExceeded() {
	someError := errors.New("some error")
	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(someError)

	err := s.context.renewRangeLocked(false)
	s.Error(err)
}

func (s *contextTestSuite) TestUpdateClusterReplicationLevel_Succeeds() {
	lastTaskID := int64(123)

	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Once().Return(nil)
	err := s.context.UpdateQueueClusterAckLevel(persistence.HistoryTaskCategoryReplication, testCluster, persistence.NewImmediateTaskKey(lastTaskID))
	s.Require().NoError(err)

	s.Equal(lastTaskID, s.context.GetQueueClusterAckLevel(persistence.HistoryTaskCategoryReplication, testCluster).GetTaskID())
}

func (s *contextTestSuite) TestUpdateClusterReplicationLevel_FailsWhenUpdateShardFail() {
	ownershipLostError := &persistence.ShardOwnershipLostError{ShardID: testShardID, Msg: "testing ownership lost"}
	shardClosed := false
	closeCallbackCalled := make(chan bool)

	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(ownershipLostError)
	s.context.closeCallback = func(int, *historyShardsItem) {
		shardClosed = true
		closeCallbackCalled <- true
	}

	err := s.context.UpdateQueueClusterAckLevel(persistence.HistoryTaskCategoryReplication, testCluster, persistence.NewImmediateTaskKey(123))

	select {
	case <-closeCallbackCalled:
		break
	case <-time.NewTimer(time.Second).C:
		s.T().Fatal("close callback is still not called")
	}

	s.Require().ErrorContains(err, ownershipLostError.Msg)
	s.True(shardClosed, "the shard should have been closed on ShardOwnershipLostError")
}

func (s *contextTestSuite) TestReplicateFailoverMarkers() {
	cases := []struct {
		name    string
		markers []*persistence.FailoverMarkerTask
		err     error
		asserts func()
	}{
		{
			name: "Success",
			markers: []*persistence.FailoverMarkerTask{{
				TaskData: persistence.TaskData{},
				DomainID: testDomainID,
			}},
			asserts: func() {
				s.NoError(s.context.closedError())
			},
		},
		{
			name: "Shard ownership lost error",
			err:  &persistence.ShardOwnershipLostError{},
			asserts: func() {
				s.ErrorContains(s.context.closedError(), "shard closed")
			},
		},
		{
			name: "Other error",
			err:  assert.AnError,
			asserts: func() {
				s.NoError(s.context.closedError())
			},
		},
	}

	for _, tc := range cases {
		s.Run(tc.name, func() {
			// Need setup the suite manually, since we are in a subtest
			s.SetupTest()
			s.mockResource.ExecutionMgr.On("CreateFailoverMarkerTasks", mock.Anything, mock.Anything).Once().Return(tc.err)

			err := s.context.ReplicateFailoverMarkers(context.Background(), tc.markers)
			s.Equal(tc.err, err)
		})
	}
}

func (s *contextTestSuite) TestReinjectHistoryTasks() {
	newTransferTask := func() *persistence.DecisionTask {
		return &persistence.DecisionTask{
			WorkflowIdentifier: persistence.WorkflowIdentifier{
				DomainID:   testDomainID,
				WorkflowID: testWorkflowID,
			},
		}
	}
	newTransferTaskForWorkflow := func(workflowID string) *persistence.DecisionTask {
		return &persistence.DecisionTask{
			WorkflowIdentifier: persistence.WorkflowIdentifier{
				DomainID:   testDomainID,
				WorkflowID: workflowID,
			},
		}
	}

	s.Run("transfer tasks get fresh, strictly-increasing IDs", func() {
		s.SetupTest()
		mockEngine := engine.NewMockEngine(s.controller)
		s.context.SetEngine(mockEngine)
		mockEngine.EXPECT().NotifyNewTransferTasks(gomock.Any()).Times(1)
		s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(s.setupAllocateTimerIDsTest(), nil)
		task1, task2 := newTransferTask(), newTransferTask()
		s.mockResource.ExecutionMgr.On("CreateHistoryTasks", mock.Anything, mock.MatchedBy(func(req *persistence.CreateHistoryTasksRequest) bool {
			return req.ShardID != nil && *req.ShardID == testShardID &&
				req.RangeID == testRangeID &&
				len(req.TasksByCategory[persistence.HistoryTaskCategoryTransfer]) == 2
		})).Once().Return(nil)

		err := s.context.ReinjectHistoryTasks(context.Background(), []persistence.Task{task1, task2})
		s.NoError(err)
		s.NotZero(task1.GetTaskID())
		s.Greater(task2.GetTaskID(), task1.GetTaskID())
	})

	s.Run("timer tasks are allocated using the per-domain entry", func() {
		s.SetupTest()
		mockEngine := engine.NewMockEngine(s.controller)
		s.context.SetEngine(mockEngine)
		mockEngine.EXPECT().NotifyNewTimerTasks(gomock.Any()).Times(1)
		s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(s.setupAllocateTimerIDsTest(), nil)
		timerTask := s.createMockTimerTask(createMockTimerTaskParams{
			Version:    constants.EmptyVersion,
			Timestamp:  time.Now().Add(time.Hour),
			DomainID:   testDomainID,
			WorkflowID: testWorkflowID,
			RunID:      "test-run-id",
		})
		s.mockResource.ExecutionMgr.On("CreateHistoryTasks", mock.Anything, mock.MatchedBy(func(req *persistence.CreateHistoryTasksRequest) bool {
			return len(req.TasksByCategory[persistence.HistoryTaskCategoryTimer]) == 1
		})).Once().Return(nil)

		err := s.context.ReinjectHistoryTasks(context.Background(), []persistence.Task{timerTask})
		s.NoError(err)
		s.NotZero(timerTask.GetTaskID())
	})

	s.Run("visibility tasks are written to the category they carry", func() {
		s.SetupTest()
		mockEngine := engine.NewMockEngine(s.controller)
		s.context.SetEngine(mockEngine)
		mockEngine.EXPECT().NotifyNewTransferTasks(gomock.Any()).Times(1)
		mockEngine.EXPECT().NotifyNewVisibilityTasks(gomock.Any()).Times(1)
		s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(s.setupAllocateTimerIDsTest(), nil)
		workflowIdentifier := persistence.WorkflowIdentifier{DomainID: testDomainID, WorkflowID: testWorkflowID}
		transferTask := &persistence.RecordWorkflowClosedTask{WorkflowIdentifier: workflowIdentifier}
		visibilityTask := &persistence.RecordWorkflowClosedTask{
			WorkflowIdentifier: workflowIdentifier,
			TaskCategory:       persistence.HistoryTaskCategoryVisibility,
		}
		s.mockResource.ExecutionMgr.On("CreateHistoryTasks", mock.Anything, mock.MatchedBy(func(req *persistence.CreateHistoryTasksRequest) bool {
			transferTasks := req.TasksByCategory[persistence.HistoryTaskCategoryTransfer]
			visibilityTasks := req.TasksByCategory[persistence.HistoryTaskCategoryVisibility]
			return len(transferTasks) == 1 && transferTasks[0] == transferTask &&
				len(visibilityTasks) == 1 && visibilityTasks[0] == visibilityTask
		})).Once().Return(nil)

		err := s.context.ReinjectHistoryTasks(context.Background(), []persistence.Task{transferTask, visibilityTask})
		s.NoError(err)
		s.NotZero(transferTask.GetTaskID())
		s.NotZero(visibilityTask.GetTaskID())
	})

	s.Run("multiple workflows in one domain share a single domain lookup", func() {
		s.SetupTest()
		mockEngine := engine.NewMockEngine(s.controller)
		s.context.SetEngine(mockEngine)
		// A single aggregated notification is expected for the whole batch, not one per execution.
		mockEngine.EXPECT().NotifyNewTransferTasks(gomock.Any()).Times(1)
		// Two executions in the same domain must resolve the domain entry exactly once.
		s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(s.setupAllocateTimerIDsTest(), nil).Times(1)
		task1, task2 := newTransferTaskForWorkflow("workflow-1"), newTransferTaskForWorkflow("workflow-2")
		s.mockResource.ExecutionMgr.On("CreateHistoryTasks", mock.Anything, mock.MatchedBy(func(req *persistence.CreateHistoryTasksRequest) bool {
			return len(req.TasksByCategory[persistence.HistoryTaskCategoryTransfer]) == 2
		})).Once().Return(nil)

		err := s.context.ReinjectHistoryTasks(context.Background(), []persistence.Task{task1, task2})
		s.NoError(err)
		s.NotZero(task1.GetTaskID())
		s.NotZero(task2.GetTaskID())
	})

	s.Run("shard ownership lost closes the shard", func() {
		s.SetupTest()
		mockEngine := engine.NewMockEngine(s.controller)
		s.context.SetEngine(mockEngine)
		// ShardOwnershipLostError is a definitive failure — no notification should fire.
		s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(s.setupAllocateTimerIDsTest(), nil)
		s.mockResource.ExecutionMgr.On("CreateHistoryTasks", mock.Anything, mock.Anything).Once().Return(&persistence.ShardOwnershipLostError{})

		err := s.context.ReinjectHistoryTasks(context.Background(), []persistence.Task{newTransferTask()})
		s.IsType(&persistence.ShardOwnershipLostError{}, err)
		s.ErrorContains(s.context.closedError(), "shard closed")
	})

	s.Run("other errors are propagated without closing the shard", func() {
		s.SetupTest()
		mockEngine := engine.NewMockEngine(s.controller)
		s.context.SetEngine(mockEngine)
		// assert.AnError is not in the definitive-failure whitelist, so it is treated as
		// possibly-successful and still triggers a notification with PersistenceError set.
		mockEngine.EXPECT().NotifyNewTransferTasks(gomock.Any()).Times(1).Do(func(info *hcommon.NotifyTaskInfo) {
			s.True(info.PersistenceError)
		})
		s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(s.setupAllocateTimerIDsTest(), nil)
		s.mockResource.ExecutionMgr.On("CreateHistoryTasks", mock.Anything, mock.Anything).Once().Return(assert.AnError)

		err := s.context.ReinjectHistoryTasks(context.Background(), []persistence.Task{newTransferTask()})
		s.Equal(assert.AnError, err)
		s.NoError(s.context.closedError())
	})

	s.Run("shard closes before persistence is attempted: CreateHistoryTasks and notify are both skipped", func() {
		s.SetupTest()
		// No expectations on the engine: notify runs only in the notifying execution manager, after
		// the write, so a skipped write must not notify.
		mockEngine := engine.NewMockEngine(s.controller)
		s.context.SetEngine(mockEngine)
		// Close the shard as a side effect of the (out-of-lock) domain lookup, so the closedError()
		// check right before CreateHistoryTasks sees it and skips the call (no .On registered for
		// CreateHistoryTasks, so the mock would fail the test if it were called anyway).
		s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).DoAndReturn(func(string) (*cache.DomainCacheEntry, error) {
			s.context.closeShard()
			return s.setupAllocateTimerIDsTest(), nil
		})

		err := s.context.ReinjectHistoryTasks(context.Background(), []persistence.Task{newTransferTask()})
		s.ErrorContains(err, "shard closed")
	})
}

func (s *contextTestSuite) TestCreateWorkflowExecution() {
	cases := []struct {
		name            string
		request         *persistence.CreateWorkflowExecutionRequest
		domainLookupErr error
		err             error
		response        *persistence.CreateWorkflowExecutionResponse
		setupMocks      func()
		asserts         func(*persistence.CreateWorkflowExecutionResponse, error)
	}{
		{
			name:     "Success",
			response: &persistence.CreateWorkflowExecutionResponse{},
			asserts: func(response *persistence.CreateWorkflowExecutionResponse, err error) {
				s.NoError(err)
				s.NotNil(response)
			},
		},
		{
			name: "No special handling",
			err:  &types.WorkflowExecutionAlreadyStartedError{},
			asserts: func(resp *persistence.CreateWorkflowExecutionResponse, err error) {
				s.Equal(err, &types.WorkflowExecutionAlreadyStartedError{})
				s.NoError(s.context.closedError())
			},
		},
		{
			name: "Shard ownership lost error",
			err:  &persistence.ShardOwnershipLostError{},
			asserts: func(resp *persistence.CreateWorkflowExecutionResponse, err error) {
				s.Equal(err, &persistence.ShardOwnershipLostError{})
				s.ErrorContains(s.context.closedError(), "shard closed")
			},
		},
		{
			name: "Other error - update shard succeed",
			err:  assert.AnError,
			setupMocks: func() {
				s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(nil)
			},
			asserts: func(resp *persistence.CreateWorkflowExecutionResponse, err error) {
				s.Equal(assert.AnError, err)
				s.NoError(s.context.closedError())
			},
		},
		{
			name: "Other error - update shard failed",
			err:  assert.AnError,
			setupMocks: func() {
				s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(assert.AnError)
			},
			asserts: func(resp *persistence.CreateWorkflowExecutionResponse, err error) {
				s.Equal(assert.AnError, err)
				s.ErrorContains(s.context.closedError(), "shard closed")
			},
		},
		{
			name:            "Domain lookup failed",
			domainLookupErr: assert.AnError,
			asserts: func(resp *persistence.CreateWorkflowExecutionResponse, err error) {
				s.ErrorIs(err, assert.AnError)
			},
		},
		{
			name: "Success with transfer tasks - notify called",
			request: &persistence.CreateWorkflowExecutionRequest{
				DomainName: testDomain,
				NewWorkflowSnapshot: persistence.WorkflowSnapshot{
					ExecutionInfo: &persistence.WorkflowExecutionInfo{
						DomainID:   testDomainID,
						WorkflowID: testWorkflowID,
					},
					TasksByCategory: map[persistence.HistoryTaskCategory][]persistence.Task{
						persistence.HistoryTaskCategoryTransfer: {
							&persistence.DecisionTask{
								WorkflowIdentifier: persistence.WorkflowIdentifier{
									DomainID:   testDomainID,
									WorkflowID: testWorkflowID,
								},
							},
						},
					},
				},
			},
			response: &persistence.CreateWorkflowExecutionResponse{},
			setupMocks: func() {
				mockEngine := engine.NewMockEngine(s.controller)
				s.context.SetEngine(mockEngine)
				mockEngine.EXPECT().NotifyNewTransferTasks(gomock.Any()).Times(1)
			},
			asserts: func(response *persistence.CreateWorkflowExecutionResponse, err error) {
				s.NoError(err)
				s.NotNil(response)
			},
		},
		{
			name: "Definitive error - notify suppressed",
			request: &persistence.CreateWorkflowExecutionRequest{
				DomainName: testDomain,
				NewWorkflowSnapshot: persistence.WorkflowSnapshot{
					ExecutionInfo: &persistence.WorkflowExecutionInfo{
						DomainID:   testDomainID,
						WorkflowID: testWorkflowID,
					},
					TasksByCategory: map[persistence.HistoryTaskCategory][]persistence.Task{
						persistence.HistoryTaskCategoryTransfer: {
							&persistence.DecisionTask{},
						},
					},
				},
			},
			err: &persistence.WorkflowExecutionAlreadyStartedError{},
			setupMocks: func() {
				mockEngine := engine.NewMockEngine(s.controller)
				s.context.SetEngine(mockEngine)
				// No EXPECT() for notify — if notify fires, gomock will fail the test
			},
			asserts: func(resp *persistence.CreateWorkflowExecutionResponse, err error) {
				s.ErrorAs(err, new(*persistence.WorkflowExecutionAlreadyStartedError))
			},
		},
	}

	for _, tc := range cases {
		s.Run(tc.name, func() {
			// Need setup the suite manually, since we are in a subtest
			s.SetupTest()
			ctx := context.Background()
			request := tc.request
			if request == nil {
				request = &persistence.CreateWorkflowExecutionRequest{
					DomainName: testDomain,
					NewWorkflowSnapshot: persistence.WorkflowSnapshot{
						ExecutionInfo: &persistence.WorkflowExecutionInfo{
							DomainID:   testDomainID,
							WorkflowID: testWorkflowID,
						},
					},
				}
			}

			domainCacheEntry := cache.NewLocalDomainCacheEntryForTest(
				&persistence.DomainInfo{ID: testDomainID},
				&persistence.DomainConfig{Retention: 7},
				testCluster,
			)
			s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(domainCacheEntry, tc.domainLookupErr)
			if tc.setupMocks != nil {
				tc.setupMocks()
			}

			s.mockResource.ExecutionMgr.On("CreateWorkflowExecution", ctx, mock.Anything).Once().Return(tc.response, tc.err)

			resp, err := s.context.CreateWorkflowExecution(ctx, request)
			tc.asserts(resp, err)
		})
	}
}

func (s *contextTestSuite) TestUpdateWorkflowExecution() {
	cases := []struct {
		name            string
		request         *persistence.UpdateWorkflowExecutionRequest
		domainLookupErr error
		err             error
		response        *persistence.UpdateWorkflowExecutionResponse
		setupMocks      func()
		asserts         func(*persistence.UpdateWorkflowExecutionResponse, error)
	}{
		{
			name:     "Success",
			response: &persistence.UpdateWorkflowExecutionResponse{},
			asserts: func(response *persistence.UpdateWorkflowExecutionResponse, err error) {
				s.NoError(err)
				s.NotNil(response)
			},
		},
		{
			name: "No special handling",
			err:  &types.ServiceBusyError{},
			asserts: func(resp *persistence.UpdateWorkflowExecutionResponse, err error) {
				s.Equal(err, &types.ServiceBusyError{})
				s.NoError(s.context.closedError())
			},
		},
		{
			name: "Shard ownership lost error",
			err:  &persistence.ShardOwnershipLostError{},
			asserts: func(resp *persistence.UpdateWorkflowExecutionResponse, err error) {
				s.Equal(err, &persistence.ShardOwnershipLostError{})
				s.ErrorContains(s.context.closedError(), "shard closed")
			},
		},
		{
			name: "Other error - update shard succeed",
			err:  assert.AnError,
			setupMocks: func() {
				s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(nil)
			},
			asserts: func(resp *persistence.UpdateWorkflowExecutionResponse, err error) {
				s.Equal(assert.AnError, err)
				s.NoError(s.context.closedError())
			},
		},
		{
			name: "Other error - update shard failed",
			err:  assert.AnError,
			setupMocks: func() {
				s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(assert.AnError)
			},
			asserts: func(resp *persistence.UpdateWorkflowExecutionResponse, err error) {
				s.Equal(assert.AnError, err)
				s.ErrorContains(s.context.closedError(), "shard closed")
			},
		},
		{
			name:            "Domain lookup failed",
			domainLookupErr: assert.AnError,
			asserts: func(resp *persistence.UpdateWorkflowExecutionResponse, err error) {
				s.ErrorIs(err, assert.AnError)
			},
		},
		{
			name: "Success with timer tasks - notify called",
			request: &persistence.UpdateWorkflowExecutionRequest{
				RangeID: 123,
				Mode:    persistence.UpdateWorkflowModeUpdateCurrent,
				UpdateWorkflowMutation: persistence.WorkflowMutation{
					ExecutionInfo: &persistence.WorkflowExecutionInfo{
						DomainID:   testDomainID,
						WorkflowID: testWorkflowID,
					},
					TasksByCategory: map[persistence.HistoryTaskCategory][]persistence.Task{
						persistence.HistoryTaskCategoryTimer: {
							&persistence.DecisionTimeoutTask{
								WorkflowIdentifier: persistence.WorkflowIdentifier{
									DomainID:   testDomainID,
									WorkflowID: testWorkflowID,
								},
							},
						},
					},
				},
				NewWorkflowSnapshot: &persistence.WorkflowSnapshot{},
				DomainName:          testDomain,
			},
			response: &persistence.UpdateWorkflowExecutionResponse{},
			setupMocks: func() {
				mockEngine := engine.NewMockEngine(s.controller)
				s.context.SetEngine(mockEngine)
				mockEngine.EXPECT().NotifyNewTimerTasks(gomock.Any()).Times(1)
			},
			asserts: func(response *persistence.UpdateWorkflowExecutionResponse, err error) {
				s.NoError(err)
				s.NotNil(response)
			},
		},
		{
			name: "Ambiguous error with tasks - notify called with persistenceError=true",
			request: &persistence.UpdateWorkflowExecutionRequest{
				RangeID: 123,
				Mode:    persistence.UpdateWorkflowModeUpdateCurrent,
				UpdateWorkflowMutation: persistence.WorkflowMutation{
					ExecutionInfo: &persistence.WorkflowExecutionInfo{
						DomainID:   testDomainID,
						WorkflowID: testWorkflowID,
					},
					TasksByCategory: map[persistence.HistoryTaskCategory][]persistence.Task{
						persistence.HistoryTaskCategoryTransfer: {
							&persistence.DecisionTask{},
						},
					},
				},
				NewWorkflowSnapshot: &persistence.WorkflowSnapshot{},
				DomainName:          testDomain,
			},
			err: assert.AnError,
			setupMocks: func() {
				s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(nil)
				mockEngine := engine.NewMockEngine(s.controller)
				s.context.SetEngine(mockEngine)
				mockEngine.EXPECT().NotifyNewTransferTasks(gomock.Any()).Times(1)
			},
			asserts: func(resp *persistence.UpdateWorkflowExecutionResponse, err error) {
				s.Equal(assert.AnError, err)
			},
		},
		{
			// Covers the nil-snapshot guard in notifyTasksFromSnapshot: NewWorkflowSnapshot
			// is a pointer that may legitimately be nil on an update.
			name: "Success with timer task and nil new snapshot",
			request: &persistence.UpdateWorkflowExecutionRequest{
				RangeID: 123,
				Mode:    persistence.UpdateWorkflowModeUpdateCurrent,
				UpdateWorkflowMutation: persistence.WorkflowMutation{
					ExecutionInfo: &persistence.WorkflowExecutionInfo{
						DomainID:   testDomainID,
						WorkflowID: testWorkflowID,
					},
					TasksByCategory: map[persistence.HistoryTaskCategory][]persistence.Task{
						persistence.HistoryTaskCategoryTimer: {
							&persistence.DecisionTimeoutTask{},
						},
					},
				},
				NewWorkflowSnapshot: nil,
				DomainName:          testDomain,
			},
			response: &persistence.UpdateWorkflowExecutionResponse{},
			setupMocks: func() {
				mockEngine := engine.NewMockEngine(s.controller)
				s.context.SetEngine(mockEngine)
				mockEngine.EXPECT().NotifyNewTimerTasks(gomock.Any()).Times(1)
			},
			asserts: func(response *persistence.UpdateWorkflowExecutionResponse, err error) {
				s.NoError(err)
				s.NotNil(response)
			},
		},
	}

	for _, tc := range cases {
		s.Run(tc.name, func() {
			// Need setup the suite manually, since we are in a subtest
			s.SetupTest()
			ctx := context.Background()
			request := tc.request
			if request == nil {
				request = &persistence.UpdateWorkflowExecutionRequest{
					RangeID: 123,
					Mode:    persistence.UpdateWorkflowModeUpdateCurrent,
					UpdateWorkflowMutation: persistence.WorkflowMutation{
						ExecutionInfo: &persistence.WorkflowExecutionInfo{
							DomainID:   testDomainID,
							WorkflowID: testWorkflowID,
						},
					},
					NewWorkflowSnapshot: &persistence.WorkflowSnapshot{},
					DomainName:          testDomain,
				}
			}

			domainCacheEntry := cache.NewLocalDomainCacheEntryForTest(
				&persistence.DomainInfo{ID: testDomainID},
				&persistence.DomainConfig{Retention: 7},
				testCluster,
			)
			s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(domainCacheEntry, tc.domainLookupErr)
			if tc.setupMocks != nil {
				tc.setupMocks()
			}

			s.mockResource.ExecutionMgr.On("UpdateWorkflowExecution", ctx, mock.Anything).Once().Return(tc.response, tc.err)

			resp, err := s.context.UpdateWorkflowExecution(ctx, request)
			tc.asserts(resp, err)
		})
	}
}

func (s *contextTestSuite) TestConflictResolveWorkflowExecution() {
	cases := []struct {
		name            string
		request         *persistence.ConflictResolveWorkflowExecutionRequest
		domainLookupErr error
		err             error
		response        *persistence.ConflictResolveWorkflowExecutionResponse
		setupMocks      func()
		asserts         func(*persistence.ConflictResolveWorkflowExecutionResponse, error)
	}{
		{
			name:     "Success",
			response: &persistence.ConflictResolveWorkflowExecutionResponse{},
			asserts: func(response *persistence.ConflictResolveWorkflowExecutionResponse, err error) {
				s.NoError(err)
				s.NotNil(response)
			},
		},
		{
			name: "No special handling",
			err:  &types.ServiceBusyError{},
			asserts: func(resp *persistence.ConflictResolveWorkflowExecutionResponse, err error) {
				s.Equal(err, &types.ServiceBusyError{})
				s.NoError(s.context.closedError())
			},
		},
		{
			name: "Shard ownership lost error",
			err:  &persistence.ShardOwnershipLostError{},
			asserts: func(resp *persistence.ConflictResolveWorkflowExecutionResponse, err error) {
				s.Equal(err, &persistence.ShardOwnershipLostError{})
				s.ErrorContains(s.context.closedError(), "shard closed")
			},
		},
		{
			name: "Other error - update shard succeed",
			err:  assert.AnError,
			setupMocks: func() {
				s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(nil)
			},
			asserts: func(resp *persistence.ConflictResolveWorkflowExecutionResponse, err error) {
				s.Equal(assert.AnError, err)
				s.NoError(s.context.closedError())
			},
		},
		{
			name: "Other error - update shard failed",
			err:  assert.AnError,
			setupMocks: func() {
				s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(assert.AnError)
			},
			asserts: func(resp *persistence.ConflictResolveWorkflowExecutionResponse, err error) {
				s.Equal(assert.AnError, err)
				s.ErrorContains(s.context.closedError(), "shard closed")
			},
		},
		{
			name:            "Domain lookup failed",
			domainLookupErr: assert.AnError,
			asserts: func(resp *persistence.ConflictResolveWorkflowExecutionResponse, err error) {
				s.ErrorIs(err, assert.AnError)
			},
		},
		{
			name: "Success with tasks in reset snapshot - notify called",
			request: &persistence.ConflictResolveWorkflowExecutionRequest{
				ResetWorkflowSnapshot: persistence.WorkflowSnapshot{
					ExecutionInfo: &persistence.WorkflowExecutionInfo{
						DomainID:   testDomainID,
						WorkflowID: testWorkflowID,
					},
					TasksByCategory: map[persistence.HistoryTaskCategory][]persistence.Task{
						persistence.HistoryTaskCategoryTransfer: {
							&persistence.DecisionTask{
								WorkflowIdentifier: persistence.WorkflowIdentifier{
									DomainID:   testDomainID,
									WorkflowID: testWorkflowID,
								},
							},
						},
					},
				},
				NewWorkflowSnapshot:     &persistence.WorkflowSnapshot{},
				CurrentWorkflowMutation: &persistence.WorkflowMutation{},
				DomainName:              testDomain,
			},
			response: &persistence.ConflictResolveWorkflowExecutionResponse{},
			setupMocks: func() {
				mockEngine := engine.NewMockEngine(s.controller)
				s.context.SetEngine(mockEngine)
				mockEngine.EXPECT().NotifyNewTransferTasks(gomock.Any()).Times(1)
			},
			asserts: func(response *persistence.ConflictResolveWorkflowExecutionResponse, err error) {
				s.NoError(err)
				s.NotNil(response)
			},
		},
		{
			// Covers the nil-mutation guard in notifyTasksFromMutation: CurrentWorkflowMutation
			// is a pointer that may legitimately be nil on a conflict-resolve.
			name: "Success with transfer task in reset snapshot and nil current mutation",
			request: &persistence.ConflictResolveWorkflowExecutionRequest{
				ResetWorkflowSnapshot: persistence.WorkflowSnapshot{
					ExecutionInfo: &persistence.WorkflowExecutionInfo{
						DomainID:   testDomainID,
						WorkflowID: testWorkflowID,
					},
					TasksByCategory: map[persistence.HistoryTaskCategory][]persistence.Task{
						persistence.HistoryTaskCategoryTransfer: {
							&persistence.DecisionTask{},
						},
					},
				},
				NewWorkflowSnapshot:     &persistence.WorkflowSnapshot{},
				CurrentWorkflowMutation: nil,
				DomainName:              testDomain,
			},
			response: &persistence.ConflictResolveWorkflowExecutionResponse{},
			setupMocks: func() {
				mockEngine := engine.NewMockEngine(s.controller)
				s.context.SetEngine(mockEngine)
				mockEngine.EXPECT().NotifyNewTransferTasks(gomock.Any()).Times(1)
			},
			asserts: func(response *persistence.ConflictResolveWorkflowExecutionResponse, err error) {
				s.NoError(err)
				s.NotNil(response)
			},
		},
	}

	for _, tc := range cases {
		s.Run(tc.name, func() {
			// Need setup the suite manually, since we are in a subtest
			s.SetupTest()
			ctx := context.Background()
			request := tc.request
			if request == nil {
				request = &persistence.ConflictResolveWorkflowExecutionRequest{
					ResetWorkflowSnapshot: persistence.WorkflowSnapshot{
						ExecutionInfo: &persistence.WorkflowExecutionInfo{
							DomainID:   testDomainID,
							WorkflowID: testWorkflowID,
						},
					},
					NewWorkflowSnapshot:     &persistence.WorkflowSnapshot{},
					CurrentWorkflowMutation: &persistence.WorkflowMutation{},
					DomainName:              testDomain,
				}
			}

			domainCacheEntry := cache.NewLocalDomainCacheEntryForTest(
				&persistence.DomainInfo{ID: testDomainID},
				&persistence.DomainConfig{Retention: 7},
				testCluster,
			)
			s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(domainCacheEntry, tc.domainLookupErr)
			if tc.setupMocks != nil {
				tc.setupMocks()
			}

			s.mockResource.ExecutionMgr.On("ConflictResolveWorkflowExecution", ctx, mock.Anything).Once().Return(tc.response, tc.err)

			resp, err := s.context.ConflictResolveWorkflowExecution(ctx, request)
			tc.asserts(resp, err)
		})
	}
}

func (s *contextTestSuite) TestAppendHistoryV2Events() {
	cases := []struct {
		name            string
		err             error
		domainLookupErr error
		response        *persistence.AppendHistoryNodesResponse
		setup           func()
		asserts         func(*persistence.AppendHistoryNodesResponse, error)
	}{
		{
			name:     "Success",
			response: &persistence.AppendHistoryNodesResponse{},
			asserts: func(response *persistence.AppendHistoryNodesResponse, err error) {
				s.NoError(err)
				s.NotNil(response)
			},
		},
		{
			name:            "Domain lookup failed",
			domainLookupErr: assert.AnError,
			asserts: func(resp *persistence.AppendHistoryNodesResponse, err error) {
				s.ErrorIs(err, assert.AnError)
			},
		},
		{
			name: "History too big",
			response: &persistence.AppendHistoryNodesResponse{
				DataBlob: persistence.DataBlob{
					Data: make([]byte, historySizeLogThreshold+1),
				},
			},
			asserts: func(resp *persistence.AppendHistoryNodesResponse, err error) {
				// We do not err on history too big here, we just log it
				s.NoError(err)
				s.NotNil(resp)
			},
		},
	}

	for _, tc := range cases {
		s.Run(tc.name, func() {
			// Need setup the suite manually, since we are in a subtest
			s.SetupTest()
			ctx := context.Background()
			request := &persistence.AppendHistoryNodesRequest{}
			workflowExecution := types.WorkflowExecution{
				WorkflowID: testWorkflowID,
				RunID:      testWorkflowID,
			}

			s.mockResource.DomainCache.EXPECT().GetDomainName(testDomainID).Return(testDomain, tc.domainLookupErr)
			if tc.setup != nil {
				tc.setup()
			}

			s.mockResource.HistoryMgr.On("AppendHistoryNodes", ctx, mock.Anything).Once().Return(tc.response, tc.err)

			resp, err := s.context.AppendHistoryV2Events(ctx, request, testDomainID, workflowExecution)
			tc.asserts(resp, err)
		})
	}
}

func (s *contextTestSuite) TestValidateAndUpdateFailoverMarkers() {
	// This test verifies that failover markers are processed when a domain becomes active
	domainFailoverVersion := 100
	pendingActiveEndTime := common.Int64Ptr(1)
	domainCacheEntryInactivePendingActive := cache.NewDomainCacheEntryForTest(
		&persistence.DomainInfo{ID: testDomainID},
		&persistence.DomainConfig{Retention: 7},
		true,
		&persistence.DomainReplicationConfig{
			ActiveClusterName: cluster.TestAlternativeClusterName, // active is TestCurrentClusterName
			Clusters: []*persistence.ClusterReplicationConfig{
				{ClusterName: cluster.TestCurrentClusterName},
				{ClusterName: cluster.TestAlternativeClusterName},
			},
		},
		int64(domainFailoverVersion),
		pendingActiveEndTime,
		0, 0, 0,
	)
	domainCacheEntryActiveCluster := cache.NewGlobalDomainCacheEntryForTest(
		&persistence.DomainInfo{ID: testDomainID},
		&persistence.DomainConfig{Retention: 7},
		&persistence.DomainReplicationConfig{
			ActiveClusterName: cluster.TestCurrentClusterName, // active cluster
			Clusters: []*persistence.ClusterReplicationConfig{
				{ClusterName: cluster.TestCurrentClusterName},
				{ClusterName: cluster.TestAlternativeClusterName},
			},
		},
		int64(domainFailoverVersion),
	)
	s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(domainCacheEntryInactivePendingActive, nil)

	failoverMarker := types.FailoverMarkerAttributes{
		DomainID:        testDomainID,
		FailoverVersion: int64(domainFailoverVersion),
	}

	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(nil)
	s.NoError(s.context.AddingPendingFailoverMarker(&failoverMarker))
	s.Require().Len(s.context.shardInfo.PendingFailoverMarkers, 1, "we should have one failover marker saved since the cluster is not active")

	s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(domainCacheEntryActiveCluster, nil)

	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(nil)

	pendingFailoverMarkers, err := s.context.ValidateAndUpdateFailoverMarkers()
	s.NoError(err)
	s.Empty(pendingFailoverMarkers, "all pending failover tasks should be cleaned up")
}

func (s *contextTestSuite) TestValidateAndUpdateFailoverMarkers_DeprecatedDomain() {
	// This test verifies that pending failover markers are dropped during validation
	// when the domain is deprecated.
	// At insert time the domain is not deprecated, so the markers are saved.
	// Between insert and validation, the domain becomes deprecated, so they are dropped.
	domainFailoverVersion := 100
	pendingActiveEndTime := common.Int64Ptr(1)
	domainCacheEntryInactivePendingActive := cache.NewDomainCacheEntryForTest(
		&persistence.DomainInfo{ID: testDomainID},
		&persistence.DomainConfig{Retention: 7},
		true,
		&persistence.DomainReplicationConfig{
			ActiveClusterName: cluster.TestAlternativeClusterName, // current cluster is NOT active
			Clusters: []*persistence.ClusterReplicationConfig{
				{ClusterName: cluster.TestCurrentClusterName},
				{ClusterName: cluster.TestAlternativeClusterName},
			},
		},
		int64(domainFailoverVersion),
		pendingActiveEndTime,
		0, 0, 0,
	)
	domainCacheEntryInactiveClusterDeprecated := cache.NewDomainCacheEntryForTest(
		&persistence.DomainInfo{ID: testDomainID},
		&persistence.DomainConfig{Retention: 7},
		true,
		&persistence.DomainReplicationConfig{
			ActiveClusterName: cluster.TestAlternativeClusterName, // still not active here
			Clusters: []*persistence.ClusterReplicationConfig{
				{ClusterName: cluster.TestCurrentClusterName},
				{ClusterName: cluster.TestAlternativeClusterName},
			},
		},
		int64(domainFailoverVersion),
		pendingActiveEndTime,
		0, 0, 0,
	)
	domainCacheEntryInactiveClusterDeprecated.GetInfo().Status = persistence.DomainStatusDeprecated

	// Insertion: domain is inactive, pending-active, and not deprecated → markers get saved.
	s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(domainCacheEntryInactivePendingActive, nil).Times(2)

	failoverMarker := types.FailoverMarkerAttributes{
		DomainID:        testDomainID,
		FailoverVersion: int64(domainFailoverVersion),
	}

	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(nil)

	s.NoError(s.context.AddingPendingFailoverMarker(&failoverMarker))
	s.Require().Len(s.context.shardInfo.PendingFailoverMarkers, 1, "we should have one failover marker saved since the cluster is not active and not deprecated")
	s.NoError(s.context.AddingPendingFailoverMarker(&failoverMarker))
	s.Require().Len(s.context.shardInfo.PendingFailoverMarkers, 2)

	// Validation: domain is still inactive but now deprecated → markers are dropped.
	s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(domainCacheEntryInactiveClusterDeprecated, nil).Times(2)

	pendingFailoverMarkers, err := s.context.ValidateAndUpdateFailoverMarkers()
	s.NoError(err)
	s.Empty(pendingFailoverMarkers, "pending failover markers should be dropped when the domain is deprecated")
	s.Empty(s.context.shardInfo.PendingFailoverMarkers, "pending failover markers should be dropped from shard info when domain is deprecated")
}

func (s *contextTestSuite) TestValidateAndUpdateFailoverMarkers_FailoverCompleted() {
	domainFailoverVersion := 100
	pendingActiveEndTime := common.Int64Ptr(1)
	domainCacheEntryPendingActive := cache.NewDomainCacheEntryForTest(
		&persistence.DomainInfo{ID: testDomainID},
		&persistence.DomainConfig{Retention: 7},
		true,
		&persistence.DomainReplicationConfig{
			ActiveClusterName: cluster.TestAlternativeClusterName,
			Clusters: []*persistence.ClusterReplicationConfig{
				{ClusterName: cluster.TestCurrentClusterName},
				{ClusterName: cluster.TestAlternativeClusterName},
			},
		},
		int64(domainFailoverVersion),
		pendingActiveEndTime,
		0, 0, 0,
	)
	domainCacheEntryFailoverDone := cache.NewDomainCacheEntryForTest(
		&persistence.DomainInfo{ID: testDomainID},
		&persistence.DomainConfig{Retention: 7},
		true,
		&persistence.DomainReplicationConfig{
			ActiveClusterName: cluster.TestAlternativeClusterName, // still not active here (third standby)
			Clusters: []*persistence.ClusterReplicationConfig{
				{ClusterName: cluster.TestCurrentClusterName},
				{ClusterName: cluster.TestAlternativeClusterName},
			},
		},
		int64(domainFailoverVersion),
		nil, // FailoverEndTime cleared → failover completed
		0, 0, 0,
	)

	s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(domainCacheEntryPendingActive, nil)

	failoverMarker := types.FailoverMarkerAttributes{
		DomainID:        testDomainID,
		FailoverVersion: int64(domainFailoverVersion),
	}

	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(nil)
	s.NoError(s.context.AddingPendingFailoverMarker(&failoverMarker))
	s.Require().Len(s.context.shardInfo.PendingFailoverMarkers, 1)

	s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(domainCacheEntryFailoverDone, nil)

	pendingFailoverMarkers, err := s.context.ValidateAndUpdateFailoverMarkers()
	s.NoError(err)
	s.Empty(pendingFailoverMarkers, "stale marker should be dropped once the failover is no longer pending")
	s.Empty(s.context.shardInfo.PendingFailoverMarkers, "shard info should be cleared too")
}

func (s *contextTestSuite) TestValidateAndUpdateFailoverMarkers_DomainNoLongerExists() {
	domainFailoverVersion := 100
	pendingActiveEndTime := common.Int64Ptr(1)
	deletedDomainID := "deleted-domain-id"

	domainCacheEntryPendingActive := cache.NewDomainCacheEntryForTest(
		&persistence.DomainInfo{ID: testDomainID},
		&persistence.DomainConfig{Retention: 7},
		true,
		&persistence.DomainReplicationConfig{
			ActiveClusterName: cluster.TestAlternativeClusterName,
			Clusters: []*persistence.ClusterReplicationConfig{
				{ClusterName: cluster.TestCurrentClusterName},
				{ClusterName: cluster.TestAlternativeClusterName},
			},
		},
		int64(domainFailoverVersion),
		pendingActiveEndTime,
		0, 0, 0,
	)
	domainCacheEntryFailoverDone := cache.NewDomainCacheEntryForTest(
		&persistence.DomainInfo{ID: testDomainID},
		&persistence.DomainConfig{Retention: 7},
		true,
		&persistence.DomainReplicationConfig{
			ActiveClusterName: cluster.TestAlternativeClusterName,
			Clusters: []*persistence.ClusterReplicationConfig{
				{ClusterName: cluster.TestCurrentClusterName},
				{ClusterName: cluster.TestAlternativeClusterName},
			},
		},
		int64(domainFailoverVersion),
		nil,
		0, 0, 0,
	)

	s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(domainCacheEntryPendingActive, nil)
	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(nil)

	validMarker := types.FailoverMarkerAttributes{
		DomainID:        testDomainID,
		FailoverVersion: int64(domainFailoverVersion),
	}
	s.NoError(s.context.AddingPendingFailoverMarker(&validMarker))
	s.Require().Len(s.context.shardInfo.PendingFailoverMarkers, 1)

	// inject an orphan marker directly into shardInfo — simulates a marker whose
	// domain has since been deleted from the metadata store
	orphanMarker := &types.FailoverMarkerAttributes{
		DomainID:        deletedDomainID,
		FailoverVersion: int64(domainFailoverVersion),
	}
	s.context.shardInfo.PendingFailoverMarkers = append(s.context.shardInfo.PendingFailoverMarkers, orphanMarker)
	s.Require().Len(s.context.shardInfo.PendingFailoverMarkers, 2)

	s.mockResource.DomainCache.EXPECT().GetDomainByID(testDomainID).Return(domainCacheEntryFailoverDone, nil)
	s.mockResource.DomainCache.EXPECT().GetDomainByID(deletedDomainID).Return(nil, &types.EntityNotExistsError{Message: "domain not found"})

	pendingFailoverMarkers, err := s.context.ValidateAndUpdateFailoverMarkers()
	s.NoError(err, "orphan-domain marker must not poison the cleanup loop")
	s.Empty(pendingFailoverMarkers, "both the orphan and the otherwise-droppable marker should be cleaned")
	s.Empty(s.context.shardInfo.PendingFailoverMarkers, "shard info should be cleared of both markers")
}

func (s *contextTestSuite) TestGetAndUpdateProcessingQueueStates() {
	clusterName := cluster.TestCurrentClusterName
	var initialQueueStates [][]*types.ProcessingQueueState
	initialQueueStates = append(initialQueueStates, s.context.GetTransferProcessingQueueStates(clusterName))
	initialQueueStates = append(initialQueueStates, s.context.GetTimerProcessingQueueStates(clusterName))
	for _, queueStates := range initialQueueStates {
		s.Len(queueStates, 1)
		s.Zero(queueStates[0].GetLevel())
		ackLevel := queueStates[0].GetAckLevel()
		if ackLevel != 0 {
			// for timer queue
			s.Equal(time.Time{}.UnixNano(), ackLevel)
		}
		s.Equal(int64(math.MaxInt64), queueStates[0].GetMaxLevel())
		s.Equal(&types.DomainFilter{ReverseMatch: true}, queueStates[0].GetDomainFilter())
	}

	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(nil)
	updatedTransferQueueStates := []*types.ProcessingQueueState{
		{
			Level:    common.Int32Ptr(0),
			AckLevel: common.Int64Ptr(123),
			MaxLevel: common.Int64Ptr(math.MaxInt64),
			DomainFilter: &types.DomainFilter{
				ReverseMatch: true,
			},
		},
	}
	updatedTimerQueueStates := []*types.ProcessingQueueState{
		{
			Level:    common.Int32Ptr(0),
			AckLevel: common.Int64Ptr(time.Now().UnixNano()),
			MaxLevel: common.Int64Ptr(math.MaxInt64),
			DomainFilter: &types.DomainFilter{
				ReverseMatch: true,
			},
		},
	}
	err := s.context.UpdateTransferProcessingQueueStates(clusterName, updatedTransferQueueStates)
	s.NoError(err)
	err = s.context.UpdateTimerProcessingQueueStates(clusterName, updatedTimerQueueStates)
	s.NoError(err)

	s.Equal(updatedTransferQueueStates, s.context.GetTransferProcessingQueueStates(clusterName))
	s.Equal(updatedTimerQueueStates, s.context.GetTimerProcessingQueueStates(clusterName))

	// check if cluster ack level for transfer and timer is backfilled for backward compatibility
	s.Equal(updatedTransferQueueStates[0].GetAckLevel(), s.context.GetQueueClusterAckLevel(persistence.HistoryTaskCategoryTransfer, clusterName).GetTaskID())
	s.Equal(time.Unix(0, updatedTimerQueueStates[0].GetAckLevel()), s.context.GetQueueClusterAckLevel(persistence.HistoryTaskCategoryTimer, clusterName).GetScheduledTime())
}

func TestGetWorkflowExecution(t *testing.T) {
	testCases := []struct {
		name           string
		request        *persistence.GetWorkflowExecutionRequest
		mockSetup      func(*mocks.ExecutionManager)
		expectedResult *persistence.GetWorkflowExecutionResponse
		expectedError  error
	}{
		{
			name: "Success",
			request: &persistence.GetWorkflowExecutionRequest{
				DomainID:  "testDomain",
				Execution: types.WorkflowExecution{WorkflowID: "testWorkflowID", RunID: "testRunID"},
			},
			mockSetup: func(mgr *mocks.ExecutionManager) {
				mgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{
					State: &persistence.WorkflowMutableState{
						ExecutionInfo: &persistence.WorkflowExecutionInfo{
							DomainID:   "testDomain",
							WorkflowID: "testWorkflowID",
							RunID:      "testRunID",
						},
					},
				}, nil)
			},
			expectedResult: &persistence.GetWorkflowExecutionResponse{
				State: &persistence.WorkflowMutableState{
					ExecutionInfo: &persistence.WorkflowExecutionInfo{
						DomainID:   "testDomain",
						WorkflowID: "testWorkflowID",
						RunID:      "testRunID",
					},
				},
			},
			expectedError: nil,
		},
		{
			name: "Error",
			request: &persistence.GetWorkflowExecutionRequest{
				DomainID:  "testDomain",
				Execution: types.WorkflowExecution{WorkflowID: "testWorkflowID", RunID: "testRunID"},
			},
			mockSetup: func(mgr *mocks.ExecutionManager) {
				mgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(nil, errors.New("some random error"))
			},
			expectedResult: nil,
			expectedError:  errors.New("some random error"),
		},
	}

	for _, tc := range testCases {
		mockExecutionMgr := &mocks.ExecutionManager{}
		shardContext := &contextImpl{
			executionManager: newNotifyingExecutionManager(mockExecutionMgr, nil),
			shardInfo: &persistence.ShardInfo{
				RangeID: 12,
			},
		}
		tc.mockSetup(mockExecutionMgr)

		result, err := shardContext.GetWorkflowExecution(context.Background(), tc.request)
		assert.Equal(t, tc.expectedResult, result)
		assert.Equal(t, tc.expectedError, err)
	}
}

func TestCloseShard(t *testing.T) {
	closeCallback := make(chan struct{})

	shardContext := &contextImpl{
		shardInfo: &persistence.ShardInfo{RangeID: 12},
		closeCallback: func(i int, item *historyShardsItem) {
			close(closeCallback)
		},
		logger: log.NewNoop(),
	}
	shardContext.closeShard()

	select {
	case <-closeCallback:
	case <-time.After(time.Second):
		assert.Fail(t, "closeCallback not called")
	}

	assert.WithinDuration(t, time.Now(), *shardContext.closedAt.Load(), time.Second)
	assert.Equal(t, int64(-1), shardContext.shardInfo.RangeID)
}

func TestGetQueueState_Visibility(t *testing.T) {
	persistedState := &types.QueueState{
		ExclusiveMaxReadLevel: &types.TaskKey{TaskID: 100},
	}

	tests := map[string]struct {
		queueStates map[int32]*types.QueueState
		want        *types.QueueState
	}{
		"no persisted state starts from the minimum key": {
			queueStates: map[int32]*types.QueueState{},
			want: &types.QueueState{
				ExclusiveMaxReadLevel: &types.TaskKey{TaskID: 0},
			},
		},
		"persisted state is returned as is": {
			queueStates: map[int32]*types.QueueState{
				int32(persistence.HistoryTaskCategoryIDVisibility): persistedState,
			},
			want: persistedState,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			shardContext := &contextImpl{
				shardInfo: &persistence.ShardInfo{
					// legacy transfer ack level must not leak into the visibility queue state
					TransferAckLevel: 50,
					QueueStates:      tc.queueStates,
				},
			}

			got, err := shardContext.GetQueueState(persistence.HistoryTaskCategoryVisibility)
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestShardInfoWritesRecordPersistedTimerAckLevel(t *testing.T) {
	writtenTimerAckLevel := time.Unix(200, 0)
	previousTimerAckLevel := time.Unix(100, 0)
	renew := func(s *contextImpl) error { return s.renewRangeLocked(false) }
	persist := func(s *contextImpl) error { return s.persistShardInfoLocked(false) }

	tests := map[string]struct {
		write          func(s *contextImpl) error
		updateShardErr error
		want           time.Time
	}{
		"range renew succeeds": {
			write: renew,
			want:  writtenTimerAckLevel,
		},
		"range renew loses the shard": {
			write:          renew,
			updateShardErr: &persistence.ShardOwnershipLostError{ShardID: testShardID},
			want:           previousTimerAckLevel,
		},
		"range renew times out": {
			write:          renew,
			updateShardErr: &persistence.TimeoutError{},
			want:           previousTimerAckLevel,
		},
		"shard info save succeeds": {
			write: persist,
			want:  writtenTimerAckLevel,
		},
		"shard info save loses the shard": {
			write:          persist,
			updateShardErr: &persistence.ShardOwnershipLostError{ShardID: testShardID},
			want:           previousTimerAckLevel,
		},
		"shard info save times out": {
			write:          persist,
			updateShardErr: &persistence.TimeoutError{},
			want:           previousTimerAckLevel,
		},
		"shard info save skipped within the min interval": {
			write: func(s *contextImpl) error {
				s.lastUpdated = time.Now()
				return s.persistShardInfoLocked(false)
			},
			want: previousTimerAckLevel,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			mockResource := resource.NewTest(t, gomock.NewController(t), metrics.History)
			mockResource.ShardMgr.On("UpdateShard", mock.Anything, mock.Anything).Return(tc.updateShardErr).Maybe()
			shardContext := &contextImpl{
				Resource:               mockResource,
				config:                 config.NewForTest(),
				logger:                 testlogger.New(t),
				closeCallback:          func(int, *historyShardsItem) {},
				shardInfo:              (&persistence.ShardInfo{ShardID: testShardID, RangeID: testRangeID, TimerAckLevel: writtenTimerAckLevel}).ToNilSafeCopy(),
				persistedTimerAckLevel: previousTimerAckLevel,
			}

			err := tc.write(shardContext)

			assert.Equal(t, tc.updateShardErr, err)
			assert.Equal(t, tc.want, shardContext.GetPersistedTimerAckLevel())
		})
	}
}

func TestCloseShard_AlreadyClosed(t *testing.T) {
	closeTime := time.Unix(123, 456)

	shardContext := &contextImpl{
		closeCallback: func(i int, item *historyShardsItem) {
			assert.Fail(t, "closeCallback should not be called")
		},
	}
	shardContext.closedAt.Store(&closeTime)
	shardContext.closeShard()
	assert.Equal(t, closeTime, *shardContext.closedAt.Load())
}

func TestShardClosedGuard(t *testing.T) {
	shardContext := &contextImpl{
		shardInfo: &persistence.ShardInfo{},
	}

	testCases := []struct {
		name string
		call func() error
	}{
		{
			name: "GetWorkflowExecution",
			call: func() error {
				_, err := shardContext.GetWorkflowExecution(
					context.Background(),
					&persistence.GetWorkflowExecutionRequest{RangeID: 0},
				)
				return err
			},
		},
		{
			name: "CreateWorkflowExecution",
			call: func() error {
				_, err := shardContext.CreateWorkflowExecution(context.Background(), nil)
				return err
			},
		},
		{
			name: "UpdateWorkflowExecution",
			call: func() error {
				_, err := shardContext.UpdateWorkflowExecution(context.Background(), nil)
				return err
			},
		},
		{
			name: "ConflictResolveWorkflowExecution",
			call: func() error {
				_, err := shardContext.ConflictResolveWorkflowExecution(context.Background(), nil)
				return err
			},
		},
		{
			name: "AppendHistoryV2Events",
			call: func() error {
				_, err := shardContext.AppendHistoryV2Events(context.Background(), nil, "", types.WorkflowExecution{})
				return err
			},
		},
		{
			name: "renewRangeLocked",
			call: func() error {
				return shardContext.renewRangeLocked(false)
			},
		},
		{
			name: "persistShardInfoLocked",
			call: func() error {
				return shardContext.persistShardInfoLocked(false)
			},
		},
		{
			name: "ReplicateFailoverMarkers",
			call: func() error {
				return shardContext.ReplicateFailoverMarkers(context.Background(), nil)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			closedAt := time.Unix(123, 456)

			shardContext.closedAt.Store(&closedAt)
			err := tc.call()
			var shardClosedErr *ErrShardClosed
			assert.ErrorAs(t, err, &shardClosedErr)
			assert.Equal(t, closedAt, shardClosedErr.ClosedAt)
			assert.ErrorContains(t, err, "shard closed")
		})
	}
}

// setupAllocateTimerIDsTest creates common test setup for allocateTimerIDsLocked tests
func (s *contextTestSuite) setupAllocateTimerIDsTest() *cache.DomainCacheEntry {
	// Create basic domain cache entry with sensible defaults
	domainInfo := &persistence.DomainInfo{ID: testDomainID}
	domainConfig := &persistence.DomainConfig{}
	replicationConfig := &persistence.DomainReplicationConfig{
		ActiveClusterName: testCluster,
		Clusters: []*persistence.ClusterReplicationConfig{
			{ClusterName: testCluster},
		},
	}

	return cache.NewDomainCacheEntryForTest(
		domainInfo,
		domainConfig,
		false, // domainIsActiveActive - default to false
		replicationConfig,
		456, // failover version
		nil, // failover end time
		123, // failover notification version
		0,   // previous failover version
		1,   // notification version
	)
}

type createMockTimerTaskParams struct {
	Version    int64
	Timestamp  time.Time
	DomainID   string
	WorkflowID string
	RunID      string
}

func (s *contextTestSuite) createMockTimerTask(params createMockTimerTaskParams) *persistence.MockTask {
	mockTask := persistence.NewMockTask(s.controller)

	// Use variables to track changes made by the allocateTimerIDsLocked function
	var taskID int64
	var visibilityTimestamp = params.Timestamp

	mockTask.EXPECT().GetDomainID().Return(params.DomainID).AnyTimes()
	mockTask.EXPECT().GetWorkflowID().Return(params.WorkflowID).AnyTimes()
	mockTask.EXPECT().GetRunID().Return(params.RunID).AnyTimes()
	mockTask.EXPECT().GetVersion().Return(params.Version).AnyTimes()
	mockTask.EXPECT().GetTaskCategory().Return(persistence.HistoryTaskCategoryTimer).AnyTimes()
	mockTask.EXPECT().GetTaskType().Return(123).AnyTimes()
	mockTask.EXPECT().ByteSize().Return(uint64(100)).AnyTimes()

	// Mock GetTaskID to return the current task ID
	mockTask.EXPECT().GetTaskID().DoAndReturn(func() int64 {
		return taskID
	}).AnyTimes()

	// Mock SetTaskID to update the task ID variable
	mockTask.EXPECT().SetTaskID(gomock.Any()).DoAndReturn(func(id int64) {
		taskID = id
	}).AnyTimes()

	// Mock GetVisibilityTimestamp to return the current timestamp
	mockTask.EXPECT().GetVisibilityTimestamp().DoAndReturn(func() time.Time {
		return visibilityTimestamp
	}).AnyTimes()

	// Mock SetVisibilityTimestamp to update the timestamp variable
	mockTask.EXPECT().SetVisibilityTimestamp(gomock.Any()).DoAndReturn(func(ts time.Time) {
		visibilityTimestamp = ts
	}).AnyTimes()

	// Mock GetTaskKey to return the current key based on current values
	mockTask.EXPECT().GetTaskKey().DoAndReturn(func() persistence.HistoryTaskKey {
		return persistence.NewHistoryTaskKey(visibilityTimestamp, taskID)
	}).AnyTimes()

	return mockTask
}

func (s *contextTestSuite) TestAllocateTimerIDsLocked_WhenNoTasksProvidedReturnsSuccessfully() {
	domainCacheEntry := s.setupAllocateTimerIDsTest()

	err := s.context.allocateTimerIDsLocked(domainCacheEntry, testWorkflowID, []persistence.Task{})

	s.NoError(err)
}

func (s *contextTestSuite) TestAllocateTimerIDsLocked_WhenTaskHasEmptyVersionAllocatesTaskID() {
	domainCacheEntry := s.setupAllocateTimerIDsTest()

	task := s.createMockTimerTask(createMockTimerTaskParams{
		Version:    constants.EmptyVersion,
		Timestamp:  time.Now().Add(time.Hour),
		DomainID:   testDomainID,
		WorkflowID: testWorkflowID,
		RunID:      "test-run-id",
	})
	originalTaskID := task.GetTaskID()

	err := s.context.allocateTimerIDsLocked(domainCacheEntry, testWorkflowID, []persistence.Task{task})

	s.NoError(err)
	s.NotEqual(originalTaskID, task.GetTaskID(), "Task ID should have been updated")
	s.True(task.GetTaskID() > 0, "Task ID should be positive")
}

func (s *contextTestSuite) TestAllocateTimerIDsLocked_WhenTaskHasVersionAllocatesNewTaskID() {
	domainCacheEntry := s.setupAllocateTimerIDsTest()

	// Enable timer queue v2
	s.context.config.EnableTimerQueueV2 = func(int) bool {
		return true
	}

	task := s.createMockTimerTask(createMockTimerTaskParams{
		Version:    constants.EmptyVersion,
		Timestamp:  time.Now().Add(time.Hour),
		DomainID:   testDomainID,
		WorkflowID: testWorkflowID,
		RunID:      "test-run-id",
	})
	originalTaskID := task.GetTaskID()

	err := s.context.allocateTimerIDsLocked(domainCacheEntry, testWorkflowID, []persistence.Task{task})

	s.NoError(err)
	s.NotEqual(originalTaskID, task.GetTaskID(), "Task ID should have been updated")
	s.True(task.GetTaskID() > 0, "Task ID should be positive")
}

func (s *contextTestSuite) TestAllocateTimerIDsLocked_WhenTimerQueueV2DisabledUsesReplicationConfigClusterName() {
	domainInfo := &persistence.DomainInfo{ID: testDomainID}
	domainConfig := &persistence.DomainConfig{}
	replicationConfig := &persistence.DomainReplicationConfig{
		ActiveClusterName: "active-cluster",
		Clusters: []*persistence.ClusterReplicationConfig{
			{ClusterName: testCluster},
		},
	}
	domainCacheEntry := cache.NewDomainCacheEntryForTest(
		domainInfo, domainConfig, false, replicationConfig, 456, nil, 123, 0, 1,
	)

	// Disable timer queue v2
	s.context.config.EnableTimerQueueV2 = func(int) bool {
		return false
	}

	task := s.createMockTimerTask(createMockTimerTaskParams{
		Version:    constants.EmptyVersion,
		Timestamp:  time.Now().Add(time.Hour),
		DomainID:   testDomainID,
		WorkflowID: testWorkflowID,
		RunID:      "test-run-id",
	})
	originalTaskID := task.GetTaskID()

	err := s.context.allocateTimerIDsLocked(domainCacheEntry, testWorkflowID, []persistence.Task{task})

	s.NoError(err)
	s.NotEqual(originalTaskID, task.GetTaskID(), "Task ID should have been updated")
	s.True(task.GetTaskID() > 0, "Task ID should be positive")
}

func (s *contextTestSuite) TestAllocateTimerIDsLocked_WhenDomainIsActiveActiveUsesClusterManagerLookup() {

	// Create active-active domain cache entry
	domainInfo := &persistence.DomainInfo{ID: testDomainID}
	domainConfig := &persistence.DomainConfig{}
	replicationConfig := &persistence.DomainReplicationConfig{
		ActiveClusterName: "active-cluster",
		Clusters: []*persistence.ClusterReplicationConfig{
			{ClusterName: testCluster},
		},
		ActiveClusters: &types.ActiveClusters{
			AttributeScopes: map[string]types.ClusterAttributeScope{
				"region": {
					ClusterAttributes: map[string]types.ActiveClusterInfo{
						"region1": {
							ActiveClusterName: "active-cluster",
							FailoverVersion:   456,
						},
					},
				},
			},
		},
	}
	domainCacheEntry := cache.NewDomainCacheEntryForTest(
		domainInfo, domainConfig, true, replicationConfig, 456, nil, 123, 0, 1,
	)

	// Disable timer queue v2
	s.context.config.EnableTimerQueueV2 = func(int) bool {
		return false
	}

	// Setup active cluster manager mock
	s.mockResource.ActiveClusterMgr.EXPECT().GetActiveClusterInfoByWorkflow(
		gomock.Any(), testDomainID, testWorkflowID, gomock.Any(),
	).Return(&types.ActiveClusterInfo{
		ActiveClusterName: "looked-up-cluster",
	}, nil).Times(1)

	// Create task with non-empty version to trigger the lookup logic
	task := s.createMockTimerTask(createMockTimerTaskParams{
		Version:    123,
		Timestamp:  time.Now().Add(time.Hour),
		DomainID:   testDomainID,
		WorkflowID: testWorkflowID,
		RunID:      "test-run-id",
	})
	originalTaskID := task.GetTaskID()

	err := s.context.allocateTimerIDsLocked(domainCacheEntry, testWorkflowID, []persistence.Task{task})

	s.NoError(err)
	s.NotEqual(originalTaskID, task.GetTaskID(), "Task ID should have been updated")
	s.True(task.GetTaskID() > 0, "Task ID should be positive")
}

func (s *contextTestSuite) TestAllocateTimerIDsLocked_WhenTaskTimestampBeforeReadCursorAdjustsTimestamp() {
	s.mockResource.TimeSource = clock.NewMockedTimeSourceAt(time.Now())
	testTimeNow := s.mockResource.TimeSource.Now()
	domainCacheEntry := s.setupAllocateTimerIDsTest()

	// Set up scheduled task max read level map with read cursor ahead of task timestamp
	// Use the actual current cluster name from cluster metadata
	currentCluster := s.context.GetClusterMetadata().GetCurrentClusterName()
	readCursor := testTimeNow.Add(time.Second)
	s.context.scheduledTaskMaxReadLevelMap[currentCluster] = readCursor

	task := s.createMockTimerTask(createMockTimerTaskParams{
		Version:    constants.EmptyVersion,
		Timestamp:  readCursor.Add(-time.Second), // before read cursor
		DomainID:   testDomainID,
		WorkflowID: testWorkflowID,
		RunID:      "test-run-id",
	})

	err := s.context.allocateTimerIDsLocked(domainCacheEntry, testWorkflowID, []persistence.Task{task})

	s.NoError(err)

	// Verify timestamp was adjusted to be after read cursor
	s.True(task.GetVisibilityTimestamp().After(readCursor),
		"Task timestamp should be adjusted to be after read cursor")

	// Verify it's the expected adjusted time (readCursor + DBTimestampMinPrecision)
	expectedTime := readCursor.Add(persistence.DBTimestampMinPrecision)
	actualTime := task.GetVisibilityTimestamp()
	s.Equal(expectedTime.Truncate(persistence.DBTimestampMinPrecision),
		actualTime.Truncate(persistence.DBTimestampMinPrecision),
		"Adjusted timestamp should match expected adjusted time")
}

func (s *contextTestSuite) TestAllocateTimerIDsLocked_WhenTaskTimestampBeforeNow() {
	s.mockResource.TimeSource = clock.NewMockedTimeSourceAt(time.Now())
	testTimeNow := s.mockResource.TimeSource.Now()
	domainCacheEntry := s.setupAllocateTimerIDsTest()

	// Set up scheduled task max read level map with read cursor ahead of task timestamp
	// Use the actual current cluster name from cluster metadata
	currentCluster := s.context.GetClusterMetadata().GetCurrentClusterName()
	readCursor := testTimeNow.Add(-2 * time.Second) // read cursor is in the past
	s.context.scheduledTaskMaxReadLevelMap[currentCluster] = readCursor

	task := s.createMockTimerTask(createMockTimerTaskParams{
		Version:    constants.EmptyVersion,
		Timestamp:  readCursor.Add(-time.Second), // before now but after read cursor
		DomainID:   testDomainID,
		WorkflowID: testWorkflowID,
		RunID:      "test-run-id",
	})

	err := s.context.allocateTimerIDsLocked(domainCacheEntry, testWorkflowID, []persistence.Task{task})

	s.NoError(err)

	// Verify timestamp was adjusted to be after read cursor
	s.True(task.GetVisibilityTimestamp().After(readCursor),
		"Task timestamp should be adjusted to be after read cursor")

	// Verify it's the expected adjusted time (readCursor + DBTimestampMinPrecision)
	expectedTime := testTimeNow.Add(persistence.DBTimestampMinPrecision)
	actualTime := task.GetVisibilityTimestamp()
	s.Equal(expectedTime.Truncate(persistence.DBTimestampMinPrecision),
		actualTime.Truncate(persistence.DBTimestampMinPrecision),
		"Adjusted timestamp should match expected adjusted time")
}

func (s *contextTestSuite) TestAllocateTimerIDsLocked_WhenClusterManagerLookupFailsReturnsError() {
	// Create active-active domain cache entry
	domainInfo := &persistence.DomainInfo{ID: testDomainID}
	domainConfig := &persistence.DomainConfig{}
	replicationConfig := &persistence.DomainReplicationConfig{
		ActiveClusterName: "active-cluster",
		Clusters: []*persistence.ClusterReplicationConfig{
			{ClusterName: testCluster},
		},
		ActiveClusters: &types.ActiveClusters{
			AttributeScopes: map[string]types.ClusterAttributeScope{
				"region": {
					ClusterAttributes: map[string]types.ActiveClusterInfo{
						"region1": {
							ActiveClusterName: "active-cluster",
							FailoverVersion:   456,
						},
					},
				},
			},
		},
	}
	domainCacheEntry := cache.NewDomainCacheEntryForTest(
		domainInfo, domainConfig, true, replicationConfig, 456, nil, 123, 0, 1,
	)

	// Disable timer queue v2
	s.context.config.EnableTimerQueueV2 = func(int) bool {
		return false
	}

	// Setup active cluster manager mock to return error
	s.mockResource.ActiveClusterMgr.EXPECT().GetActiveClusterInfoByWorkflow(
		gomock.Any(), testDomainID, testWorkflowID, gomock.Any(),
	).Return(nil, assert.AnError).Times(1)

	// Create task with non-empty version to trigger the lookup logic
	task := s.createMockTimerTask(createMockTimerTaskParams{
		Version:    123,
		Timestamp:  time.Now().Add(time.Hour),
		DomainID:   testDomainID,
		WorkflowID: testWorkflowID,
		RunID:      "test-run-id",
	})

	err := s.context.allocateTimerIDsLocked(domainCacheEntry, testWorkflowID, []persistence.Task{task})

	s.Error(err)
	s.Equal(assert.AnError, err)
}

func (s *contextTestSuite) TestAllocateTimerIDsLocked_WhenTaskIDGenerationFailsReturnsError() {
	domainCacheEntry := s.setupAllocateTimerIDsTest()

	// Force task sequence number to exceed max to trigger error
	originalTaskSequenceNumber := s.context.taskSequenceNumber
	s.context.taskSequenceNumber = s.context.maxTaskSequenceNumber + 1
	s.mockShardManager.On("UpdateShard", mock.Anything, mock.Anything).Return(assert.AnError)
	defer func() {
		s.context.taskSequenceNumber = originalTaskSequenceNumber
	}()

	task := s.createMockTimerTask(createMockTimerTaskParams{
		Version:    constants.EmptyVersion,
		Timestamp:  time.Now().Add(time.Hour),
		DomainID:   testDomainID,
		WorkflowID: testWorkflowID,
		RunID:      "test-run-id",
	})

	err := s.context.allocateTimerIDsLocked(domainCacheEntry, testWorkflowID, []persistence.Task{task})

	s.Error(err)
	s.Equal(assert.AnError, err)
}

func (s *contextTestSuite) TestAllocateTimerIDsLocked_WhenMultipleTasksProvidedAllocatesAllTaskIDs() {

	// Create domain cache entry for non-active-active domain
	domainInfo := &persistence.DomainInfo{ID: testDomainID}
	domainConfig := &persistence.DomainConfig{}
	replicationConfig := &persistence.DomainReplicationConfig{
		ActiveClusterName: "active-cluster",
		Clusters: []*persistence.ClusterReplicationConfig{
			{ClusterName: testCluster},
		},
	}
	domainCacheEntry := cache.NewDomainCacheEntryForTest(
		domainInfo, domainConfig, false, replicationConfig, 456, nil, 123, 0, 1,
	)

	// Disable timer queue v2
	s.context.config.EnableTimerQueueV2 = func(int) bool {
		return false
	}

	task1 := s.createMockTimerTask(createMockTimerTaskParams{
		Version:    constants.EmptyVersion,
		Timestamp:  time.Now().Add(time.Hour),
		DomainID:   testDomainID,
		WorkflowID: testWorkflowID,
		RunID:      "test-run-id-1",
	})
	task2 := s.createMockTimerTask(createMockTimerTaskParams{
		DomainID:   testDomainID,
		WorkflowID: testWorkflowID,
		RunID:      "test-run-id-2",
		Version:    456,
		Timestamp:  time.Now().Add(2 * time.Hour),
	})

	originalTaskID1 := task1.GetTaskID()
	originalTaskID2 := task2.GetTaskID()

	err := s.context.allocateTimerIDsLocked(domainCacheEntry, testWorkflowID, []persistence.Task{task1, task2})

	s.NoError(err)
	s.NotEqual(originalTaskID1, task1.GetTaskID(), "Task 1 ID should have been updated")
	s.NotEqual(originalTaskID2, task2.GetTaskID(), "Task 2 ID should have been updated")
	s.True(task1.GetTaskID() > 0, "Task 1 ID should be positive")
	s.True(task2.GetTaskID() > 0, "Task 2 ID should be positive")
}

func TestFailoverMarkerSkipReason(t *testing.T) {
	tests := []struct {
		name                  string
		isActive              bool
		failoverCompleted     bool
		domainFailoverVersion int64
		markerFailoverVersion int64
		domainStatus          int
		want                  string
	}{
		{
			name:                  "active domain",
			isActive:              true,
			domainFailoverVersion: 100,
			markerFailoverVersion: 100,
			domainStatus:          persistence.DomainStatusRegistered,
			want:                  "domain is active in current cluster",
		},
		{
			name:                  "deprecated domain",
			isActive:              false,
			domainFailoverVersion: 100,
			markerFailoverVersion: 100,
			domainStatus:          persistence.DomainStatusDeprecated,
			want:                  "domain is deprecated",
		},
		{
			name:                  "newer domain failover version",
			isActive:              false,
			domainFailoverVersion: 200,
			markerFailoverVersion: 100,
			domainStatus:          persistence.DomainStatusRegistered,
			want:                  "domain failover version is newer than marker",
		},
		{
			name:                  "failover already completed",
			isActive:              false,
			failoverCompleted:     true,
			domainFailoverVersion: 100,
			markerFailoverVersion: 100,
			domainStatus:          persistence.DomainStatusRegistered,
			want:                  "domain failover already completed",
		},
		{
			name:                  "all skip conditions match",
			isActive:              true,
			failoverCompleted:     true,
			domainFailoverVersion: 200,
			markerFailoverVersion: 100,
			domainStatus:          persistence.DomainStatusDeprecated,
			want:                  "domain is deprecated",
		},
		{
			name:                  "no skip condition matches",
			isActive:              false,
			failoverCompleted:     false,
			domainFailoverVersion: 100,
			markerFailoverVersion: 100,
			domainStatus:          persistence.DomainStatusRegistered,
			want:                  "unknown",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := failoverMarkerSkipReason(tc.isActive, tc.failoverCompleted, tc.domainFailoverVersion, tc.markerFailoverVersion, tc.domainStatus)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestPrefetchClusterTimesLocked(t *testing.T) {
	// cluster.TestCurrentClusterInitialFailoverVersion = 0 → "active" (current cluster, skipped)
	// cluster.TestAlternativeClusterInitialFailoverVersion = 1 → "standby" (remote cluster, included)

	tests := map[string]struct {
		tasks        []persistence.Task
		remoteTime   map[string]time.Time
		expectedKeys []string
	}{
		"no tasks - empty map returned": {
			tasks:        []persistence.Task{},
			expectedKeys: nil,
		},
		"active cluster task - skipped": {
			tasks: []persistence.Task{
				// Version 0 maps to current cluster → skipped
				&persistence.DecisionTimeoutTask{TaskData: persistence.TaskData{Version: cluster.TestCurrentClusterInitialFailoverVersion}},
			},
			expectedKeys: nil,
		},
		"unknown failover version - skipped silently": {
			tasks: []persistence.Task{
				&persistence.DecisionTimeoutTask{TaskData: persistence.TaskData{Version: 9999}},
			},
			expectedKeys: nil,
		},
		"standby cluster task - included": {
			tasks: []persistence.Task{
				// Version 1 maps to standby cluster
				&persistence.DecisionTimeoutTask{TaskData: persistence.TaskData{Version: cluster.TestAlternativeClusterInitialFailoverVersion}},
			},
			remoteTime: map[string]time.Time{
				cluster.TestAlternativeClusterName: time.Now(),
			},
			expectedKeys: []string{cluster.TestAlternativeClusterName},
		},
		"duplicate standby cluster tasks - returned once": {
			tasks: []persistence.Task{
				&persistence.DecisionTimeoutTask{TaskData: persistence.TaskData{Version: cluster.TestAlternativeClusterInitialFailoverVersion}},
				&persistence.DecisionTimeoutTask{TaskData: persistence.TaskData{Version: cluster.TestAlternativeClusterInitialFailoverVersion}},
			},
			remoteTime: map[string]time.Time{
				cluster.TestAlternativeClusterName: time.Now(),
			},
			expectedKeys: []string{cluster.TestAlternativeClusterName},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			ctx := NewTestContext(
				t,
				ctrl,
				&persistence.ShardInfo{ShardID: 1, RangeID: 1},
				config.NewForTest(),
			)
			if tc.remoteTime != nil {
				ctx.contextImpl.remoteClusterCurrentTime = tc.remoteTime
			}

			result := ctx.contextImpl.fetchClusterCurrentTimesLocked(tc.tasks)

			if len(tc.expectedKeys) == 0 {
				assert.Empty(t, result)
			} else {
				for _, key := range tc.expectedKeys {
					assert.Contains(t, result, key)
				}
				assert.Len(t, result, len(tc.expectedKeys))
			}
		})
	}
}

func TestGetCurrentTimeLocked(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	ctx := NewTestContext(t, ctrl, &persistence.ShardInfo{ShardID: 1, RangeID: 1}, config.NewForTest())
	currentCluster := ctx.GetClusterMetadata().GetCurrentClusterName()

	// current cluster → returns timeSource.Now()
	result := ctx.contextImpl.getCurrentTimeLocked(currentCluster)
	assert.False(t, result.IsZero())

	// remote cluster → returns remoteClusterCurrentTime entry
	remoteTime := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	ctx.contextImpl.remoteClusterCurrentTime["standby"] = remoteTime
	result = ctx.contextImpl.getCurrentTimeLocked("standby")
	assert.Equal(t, remoteTime, result)
}

func TestShardedHistoryTaskDLQWriterAckLevel(t *testing.T) {
	req := persistence.CreateHistoryDLQAckLevelRequest{
		DomainID:              "dom",
		ClusterAttributeScope: "scope",
		ClusterAttributeName:  "cluster-a",
		TaskCategory:          persistence.HistoryTaskCategoryTransfer,
	}

	tests := []struct {
		name             string
		managerErrs      []error  // error the underlying manager returns on each call it actually receives
		wantErrs         []string // expected error from each writer call in order ("" == no error)
		wantManagerCalls int      // number of times the underlying manager is expected to be hit
	}{
		{
			name:             "first call fires the write and caches; second call is a no-op",
			managerErrs:      []error{nil},
			wantErrs:         []string{"", ""},
			wantManagerCalls: 1,
		},
		{
			name:             "error is propagated and not cached so a retry re-attempts",
			managerErrs:      []error{errors.New("boom"), nil},
			wantErrs:         []string{"boom", ""},
			wantManagerCalls: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			dlqMgr := persistence.NewMockHistoryTaskDLQManager(ctrl)

			var managerCalls int
			dlqMgr.EXPECT().
				CreateHistoryDLQAckLevelIfNotExists(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, got persistence.CreateHistoryDLQAckLevelRequest) error {
					assert.Equal(t, req, got)
					err := tc.managerErrs[managerCalls]
					managerCalls++
					return err
				}).
				Times(tc.wantManagerCalls)

			w := &shardedHistoryTaskDLQWriter{writer: dlqMgr, dlqAckLevelsCreated: make(map[dlqAckLevelKey]struct{})}
			for i, want := range tc.wantErrs {
				err := w.CreateHistoryDLQAckLevelIfNotExists(context.Background(), req)
				if want == "" {
					require.NoError(t, err, "call %d", i)
				} else {
					require.EqualError(t, err, want, "call %d", i)
				}
			}
			assert.Equal(t, tc.wantManagerCalls, managerCalls)
		})
	}
}

// TestGetEventsFromWorkflowWrites checks the simulation events built from the tasks of a workflow write.
func TestGetEventsFromWorkflowWrites(t *testing.T) {
	task := &persistence.UserTimerTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{DomainID: "domain", WorkflowID: "workflow", RunID: "run"},
		TaskData:           persistence.TaskData{TaskID: 7, VisibilityTimestamp: time.Unix(10, 0)},
	}
	tasks := map[persistence.HistoryTaskCategory][]persistence.Task{persistence.HistoryTaskCategoryTimer: {task}}
	created := []simulation.E{{
		EventName:  simulation.EventNameCreateHistoryTask,
		Host:       "host",
		ShardID:    3,
		DomainID:   "domain",
		WorkflowID: "workflow",
		RunID:      "run",
		Payload: map[string]any{
			"task_category": "timer",
			"task_type":     persistence.TaskTypeUserTimer,
			"task_key":      task.GetTaskKey(),
			"range_id":      int64(5),
		},
	}}
	tests := []struct {
		name   string
		events func(*contextImpl) []simulation.E
		want   []simulation.E
	}{
		{
			name: "snapshot",
			events: func(s *contextImpl) []simulation.E {
				return s.getEventsFromWorkflowSnapshot(&persistence.WorkflowSnapshot{TasksByCategory: tasks})
			},
			want: created,
		},
		{
			name: "mutation",
			events: func(s *contextImpl) []simulation.E {
				return s.getEventsFromWorkflowMutation(&persistence.WorkflowMutation{TasksByCategory: tasks})
			},
			want: created,
		},
		{
			name:   "nil snapshot",
			events: func(s *contextImpl) []simulation.E { return s.getEventsFromWorkflowSnapshot(nil) },
		},
		{
			name:   "nil mutation",
			events: func(s *contextImpl) []simulation.E { return s.getEventsFromWorkflowMutation(nil) },
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := &contextImpl{shardID: 3, rangeID: 5, config: &config.Config{HostName: "host"}}
			assert.Equal(t, tt.want, tt.events(s))
		})
	}
}
