// Copyright (c) 2020 Uber Technologies, Inc.
// Portions of the Software are attributed to Copyright (c) 2020 Temporal Technologies Inc.
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in
// all copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
// THE SOFTWARE.

package task

import (
	"context"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/pborman/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/cache"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/cluster"
	commonconstants "github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/mocks"
	"github.com/uber/cadence/common/ndc"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/constants"
	"github.com/uber/cadence/service/history/engine"
	"github.com/uber/cadence/service/history/events"
	"github.com/uber/cadence/service/history/execution"
	"github.com/uber/cadence/service/history/shard"
	"github.com/uber/cadence/service/history/taskdlq"
	test "github.com/uber/cadence/service/history/testing"
)

type (
	timerStandbyTaskExecutorSuite struct {
		suite.Suite
		*require.Assertions

		controller             *gomock.Controller
		mockShard              *shard.TestContext
		mockEngine             *engine.MockEngine
		mockDomainCache        *cache.MockDomainCache
		mockNDCHistoryResender *ndc.MockHistoryResender

		mockExecutionMgr *mocks.ExecutionManager
		mockDLQWriter    *mockDLQWriter

		logger               log.Logger
		domainID             string
		domainEntry          *cache.DomainCacheEntry
		version              int64
		clusterName          string
		historyTaskDLQMode   string
		timeSource           clock.MockedTimeSource
		fetchHistoryDuration time.Duration
		discardDuration      time.Duration

		timerStandbyTaskExecutor *timerStandbyTaskExecutor
	}
)

func TestTimerStandbyTaskExecutorSuite(t *testing.T) {
	s := new(timerStandbyTaskExecutorSuite)
	suite.Run(t, s)
}

func (s *timerStandbyTaskExecutorSuite) SetupSuite() {

}

func (s *timerStandbyTaskExecutorSuite) SetupTest() {
	s.Assertions = require.New(s.T())

	s.historyTaskDLQMode = constants.HistoryTaskDLQModeEnabled
	config := config.NewForTest()
	config.HistoryTaskDLQMode = func(_ string) string { return s.historyTaskDLQMode }
	s.domainID = constants.TestDomainID
	s.domainEntry = constants.TestGlobalDomainEntry
	s.version = s.domainEntry.GetFailoverVersion()
	s.clusterName = cluster.TestAlternativeClusterName
	s.timeSource = clock.NewMockedTimeSource()
	s.fetchHistoryDuration = config.StandbyTaskMissingEventsResendDelay() +
		(config.StandbyTaskMissingEventsDiscardDelay()-config.StandbyTaskMissingEventsResendDelay())/2
	s.discardDuration = config.StandbyTaskMissingEventsDiscardDelay() * 2

	s.controller = gomock.NewController(s.T())

	s.mockShard = shard.NewTestContext(
		s.T(),
		s.controller,
		&persistence.ShardInfo{
			RangeID:          1,
			TransferAckLevel: 0,
		},
		config,
	)
	s.mockShard.SetEventsCache(events.NewCache(
		s.mockShard.GetShardID(),
		s.mockShard.GetHistoryManager(),
		s.mockShard.GetConfig(),
		s.mockShard.GetLogger(),
		s.mockShard.GetMetricsClient(),
		s.mockShard.GetDomainCache(),
	))
	s.mockShard.Resource.TimeSource = s.timeSource

	s.mockEngine = engine.NewMockEngine(s.controller)
	s.mockEngine.EXPECT().NotifyNewHistoryEvent(gomock.Any()).AnyTimes()
	s.mockEngine.EXPECT().NotifyNewTransferTasks(gomock.Any()).AnyTimes()
	s.mockEngine.EXPECT().NotifyNewTimerTasks(gomock.Any()).AnyTimes()
	s.mockEngine.EXPECT().NotifyNewReplicationTasks(gomock.Any()).AnyTimes()
	s.mockShard.SetEngine(s.mockEngine)
	s.mockNDCHistoryResender = ndc.NewMockHistoryResender(s.controller)

	// ack manager will use the domain information
	s.mockDomainCache = s.mockShard.Resource.DomainCache
	s.mockExecutionMgr = s.mockShard.Resource.ExecutionMgr
	s.mockDomainCache.EXPECT().GetDomainByID(constants.TestDomainID).Return(constants.TestGlobalDomainEntry, nil).AnyTimes()
	s.mockDomainCache.EXPECT().GetDomainName(constants.TestDomainID).Return(constants.TestDomainName, nil).AnyTimes()
	s.mockDomainCache.EXPECT().GetDomainByID(constants.TestActiveActiveDomainID).Return(constants.TestActiveActiveDomainEntry, nil).AnyTimes()
	s.mockDomainCache.EXPECT().GetDomainName(constants.TestActiveActiveDomainID).Return(constants.TestActiveActiveDomainName, nil).AnyTimes()

	testActiveClusterInfo := &types.ActiveClusterInfo{
		ActiveClusterName: constants.TestGlobalDomainEntry.GetReplicationConfig().ActiveClusterName,
		FailoverVersion:   constants.TestGlobalDomainEntry.GetFailoverVersion(),
	}
	s.mockShard.Resource.ActiveClusterMgr.EXPECT().GetActiveClusterInfoByWorkflow(gomock.Any(), constants.TestDomainID, gomock.Any(), gomock.Any()).Return(testActiveClusterInfo, nil).AnyTimes()
	s.mockShard.Resource.ActiveClusterMgr.EXPECT().GetActiveClusterInfoByWorkflow(gomock.Any(), constants.TestActiveActiveDomainID, gomock.Any(), gomock.Any()).Return(&types.ActiveClusterInfo{ActiveClusterName: cluster.TestAlternativeClusterName}, nil).AnyTimes()
	s.mockShard.Resource.ActiveClusterMgr.EXPECT().GetActiveClusterSelectionPolicyForWorkflow(gomock.Any(), constants.TestActiveActiveDomainID, gomock.Any(), gomock.Any()).Return(&types.ActiveClusterSelectionPolicy{
		ClusterAttribute: &types.ClusterAttribute{
			Scope: taskdlq.DefaultClusterAttributeScope,
			Name:  taskdlq.DefaultClusterAttributeName,
		},
	}, nil).AnyTimes()

	s.logger = s.mockShard.GetLogger()
	s.mockDLQWriter = &mockDLQWriter{}
	s.timerStandbyTaskExecutor = NewTimerStandbyTaskExecutor(
		s.mockShard,
		nil,
		execution.NewCache(s.mockShard),
		s.mockNDCHistoryResender,
		s.logger,
		s.mockShard.GetMetricsClient(),
		s.clusterName,
		config,
		s.mockDLQWriter,
	).(*timerStandbyTaskExecutor)
	s.timerStandbyTaskExecutor.getRemoteClusterNameFn = func(ctx context.Context, taskInfo persistence.Task) (string, error) {
		return s.clusterName, nil
	}
}

func (s *timerStandbyTaskExecutorSuite) TearDownTest() {
	s.controller.Finish()
	s.mockShard.Finish(s.T())
}

func (s *timerStandbyTaskExecutorSuite) TestProcessUserTimerTimeout_Pending() {

	_, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	timerID := "timer"
	timerTimeout := 2 * time.Second
	event, _ := test.AddTimerStartedEvent(mutableState, decisionCompletionID, timerID, int64(timerTimeout.Seconds()))
	nextEventID := event.ID

	timerSequence := execution.NewTimerSequence(mutableState)
	mutableState.DeleteTimerTasks()
	modified, err := timerSequence.CreateNextUserTimer()
	s.NoError(err)
	s.True(modified)
	task := mutableState.GetTimerTasks()[0]
	timerTask := s.newTimerTaskFromInfo(task)

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		timerTask.GetDomainID(),
		timerTask.GetWorkflowID(),
		timerTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(s.version),
		nil,
		nil,
	).Return(nil).Times(1)

	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.discardDuration))
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(s.domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessUserTimerTimeout_Pending_ActiveActiveDomain() {

	domainID := constants.TestActiveActiveDomainID
	version := constants.TestActiveActiveDomainEntry.GetFailoverVersion()

	_, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, domainID)
	s.NoError(err)

	timerID := "timer"
	timerTimeout := 2 * time.Second
	event, _ := test.AddTimerStartedEvent(mutableState, decisionCompletionID, timerID, int64(timerTimeout.Seconds()))
	nextEventID := event.ID

	timerSequence := execution.NewTimerSequence(mutableState)
	mutableState.DeleteTimerTasks()
	modified, err := timerSequence.CreateNextUserTimer()
	s.NoError(err)
	s.True(modified)
	task := mutableState.GetTimerTasks()[0]
	timerTask := s.newTimerTaskFromInfo(task)

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		timerTask.GetDomainID(),
		timerTask.GetWorkflowID(),
		timerTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(version),
		nil,
		nil,
	).Return(nil).Times(1)

	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.discardDuration))
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessUserTimerTimeout_Success() {

	_, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	timerID := "timer"
	timerTimeout := 2 * time.Second
	event, _ := test.AddTimerStartedEvent(mutableState, decisionCompletionID, timerID, int64(timerTimeout.Seconds()))

	timerSequence := execution.NewTimerSequence(mutableState)
	mutableState.DeleteTimerTasks()
	modified, err := timerSequence.CreateNextUserTimer()
	s.NoError(err)
	s.True(modified)
	task := mutableState.GetTimerTasks()[0]
	timerTask := s.newTimerTaskFromInfo(task)

	event = test.AddTimerFiredEvent(mutableState, timerID)
	mutableState.FlushBufferedEvents()

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.Nil(err)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessUserTimerTimeout_Multiple() {

	_, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	timerID1 := "timer-1"
	timerTimeout1 := 2 * time.Second
	event, _ := test.AddTimerStartedEvent(mutableState, decisionCompletionID, timerID1, int64(timerTimeout1.Seconds()))

	timerID2 := "timer-2"
	timerTimeout2 := 50 * time.Second
	_, _ = test.AddTimerStartedEvent(mutableState, decisionCompletionID, timerID2, int64(timerTimeout2.Seconds()))

	timerSequence := execution.NewTimerSequence(mutableState)
	mutableState.DeleteTimerTasks()
	modified, err := timerSequence.CreateNextUserTimer()
	s.NoError(err)
	s.True(modified)
	task := mutableState.GetTimerTasks()[0]
	timerTask := s.newTimerTaskFromInfo(task)

	event = test.AddTimerFiredEvent(mutableState, timerID1)
	mutableState.FlushBufferedEvents()

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.Nil(err)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessActivityTimeout_Pending() {

	_, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	timerTimeout := 2 * time.Second
	scheduledEvent, _ := test.AddActivityTaskScheduledEvent(
		mutableState,
		decisionCompletionID,
		"activity",
		"activity type",
		mutableState.GetExecutionInfo().TaskList,
		[]byte(nil),
		int32(timerTimeout.Seconds()),
		int32(timerTimeout.Seconds()),
		int32(timerTimeout.Seconds()),
		int32(timerTimeout.Seconds()),
	)
	nextEventID := scheduledEvent.ID

	timerSequence := execution.NewTimerSequence(mutableState)
	mutableState.DeleteTimerTasks()
	modified, err := timerSequence.CreateNextActivityTimer()
	s.NoError(err)
	s.True(modified)
	task := mutableState.GetTimerTasks()[0]
	timerTask := s.newTimerTaskFromInfo(task)

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, scheduledEvent.ID, scheduledEvent.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		timerTask.GetDomainID(),
		timerTask.GetWorkflowID(),
		timerTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(s.version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.discardDuration))
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(s.domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessActivityTimeout_Pending_ActiveActiveDomain() {

	domainID := constants.TestActiveActiveDomainID
	version := constants.TestActiveActiveDomainEntry.GetFailoverVersion()

	_, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, domainID)
	s.NoError(err)

	timerTimeout := 2 * time.Second
	scheduledEvent, _ := test.AddActivityTaskScheduledEvent(
		mutableState,
		decisionCompletionID,
		"activity",
		"activity type",
		mutableState.GetExecutionInfo().TaskList,
		[]byte(nil),
		int32(timerTimeout.Seconds()),
		int32(timerTimeout.Seconds()),
		int32(timerTimeout.Seconds()),
		int32(timerTimeout.Seconds()),
	)
	nextEventID := scheduledEvent.ID

	timerSequence := execution.NewTimerSequence(mutableState)
	mutableState.DeleteTimerTasks()
	modified, err := timerSequence.CreateNextActivityTimer()
	s.NoError(err)
	s.True(modified)
	task := mutableState.GetTimerTasks()[0]
	timerTask := s.newTimerTaskFromInfo(task)

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, scheduledEvent.ID, scheduledEvent.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		timerTask.GetDomainID(),
		timerTask.GetWorkflowID(),
		timerTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.discardDuration))
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessActivityTimeout_Success() {

	_, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	identity := "identity"
	timerTimeout := 2 * time.Second
	scheduledEvent, _ := test.AddActivityTaskScheduledEvent(
		mutableState,
		decisionCompletionID,
		"activity",
		"activity type",
		mutableState.GetExecutionInfo().TaskList,
		[]byte(nil),
		int32(timerTimeout.Seconds()),
		int32(timerTimeout.Seconds()),
		int32(timerTimeout.Seconds()),
		int32(timerTimeout.Seconds()),
	)
	startedEvent := test.AddActivityTaskStartedEvent(mutableState, scheduledEvent.ID, identity)

	timerSequence := execution.NewTimerSequence(mutableState)
	mutableState.DeleteTimerTasks()
	modified, err := timerSequence.CreateNextActivityTimer()
	s.NoError(err)
	s.True(modified)
	task := mutableState.GetTimerTasks()[0]
	timerTask := s.newTimerTaskFromInfo(task)

	completeEvent := test.AddActivityTaskCompletedEvent(mutableState, scheduledEvent.ID, startedEvent.ID, []byte(nil), identity)
	mutableState.FlushBufferedEvents()

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, completeEvent.ID, completeEvent.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.Nil(err)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessActivityTimeout_Heartbeat_Noop() {

	_, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	timerTimeout := 2 * time.Second
	heartbeatTimerTimeout := time.Second
	scheduledEvent, _ := test.AddActivityTaskScheduledEvent(
		mutableState,
		decisionCompletionID,
		"activity",
		"activity type",
		mutableState.GetExecutionInfo().TaskList,
		[]byte(nil),
		int32(timerTimeout.Seconds()),
		int32(timerTimeout.Seconds()),
		int32(timerTimeout.Seconds()),
		int32(heartbeatTimerTimeout.Seconds()),
	)
	startedEvent := test.AddActivityTaskStartedEvent(mutableState, scheduledEvent.ID, "identity")
	mutableState.FlushBufferedEvents()

	timerSequence := execution.NewTimerSequence(mutableState)
	mutableState.DeleteTimerTasks()
	modified, err := timerSequence.CreateNextActivityTimer()
	s.NoError(err)
	s.True(modified)
	task := mutableState.GetTimerTasks()[0]
	s.Equal(int(execution.TimerTypeHeartbeat), task.(*persistence.ActivityTimeoutTask).TimeoutType)
	task.SetVisibilityTimestamp(task.GetVisibilityTimestamp().Add(-5 * time.Second))
	timerTask := s.newTimerTaskFromInfo(task)

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, startedEvent.ID, startedEvent.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.Nil(err)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessActivityTimeout_Multiple_CanUpdate() {

	_, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	identity := "identity"
	tasklist := "tasklist"
	activityID1 := "activity 1"
	activityType1 := "activity type 1"
	timerTimeout1 := 2 * time.Second
	scheduledEvent1, _ := test.AddActivityTaskScheduledEvent(mutableState, decisionCompletionID, activityID1, activityType1, tasklist, []byte(nil),
		int32(timerTimeout1.Seconds()), int32(timerTimeout1.Seconds()), int32(timerTimeout1.Seconds()), int32(timerTimeout1.Seconds()))
	startedEvent1 := test.AddActivityTaskStartedEvent(mutableState, scheduledEvent1.ID, identity)

	activityID2 := "activity 2"
	activityType2 := "activity type 2"
	timerTimeout2 := 20 * time.Second
	scheduledEvent2, _ := test.AddActivityTaskScheduledEvent(mutableState, decisionCompletionID, activityID2, activityType2, tasklist, []byte(nil),
		int32(timerTimeout2.Seconds()), int32(timerTimeout2.Seconds()), int32(timerTimeout2.Seconds()), int32(timerTimeout2.Seconds()))
	test.AddActivityTaskStartedEvent(mutableState, scheduledEvent2.ID, identity)
	activityInfo2 := mutableState.GetPendingActivityInfos()[scheduledEvent2.ID]
	activityInfo2.TimerTaskStatus |= execution.TimerTaskStatusCreatedHeartbeat
	activityInfo2.LastHeartBeatUpdatedTime = time.Now()

	timerSequence := execution.NewTimerSequence(mutableState)
	mutableState.DeleteTimerTasks()
	modified, err := timerSequence.CreateNextActivityTimer()
	s.NoError(err)
	s.True(modified)
	timerTask := s.newTimerTaskFromInfo(&persistence.ActivityTimeoutTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: mutableState.GetExecutionInfo().WorkflowID,
			RunID:      mutableState.GetExecutionInfo().RunID,
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			TaskID:              int64(100),
			VisibilityTimestamp: activityInfo2.LastHeartBeatUpdatedTime.Add(-5 * time.Second),
		},
		EventID: scheduledEvent2.ID,
	})

	completeEvent1 := test.AddActivityTaskCompletedEvent(mutableState, scheduledEvent1.ID, startedEvent1.ID, []byte(nil), identity)
	mutableState.FlushBufferedEvents()

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, completeEvent1.ID, completeEvent1.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()
	s.mockExecutionMgr.On("UpdateWorkflowExecution", mock.Anything, mock.MatchedBy(func(input *persistence.UpdateWorkflowExecutionRequest) bool {
		s.Equal(1, len(input.UpdateWorkflowMutation.TasksByCategory[persistence.HistoryTaskCategoryTimer]))
		s.Equal(1, len(input.UpdateWorkflowMutation.UpsertActivityInfos))
		mutableState.GetExecutionInfo().LastUpdatedTimestamp = input.UpdateWorkflowMutation.ExecutionInfo.LastUpdatedTimestamp
		input.RangeID = 0
		input.UpdateWorkflowMutation.ExecutionInfo.LastEventTaskID = 0
		mutableState.GetExecutionInfo().LastEventTaskID = 0
		mutableState.GetExecutionInfo().DecisionOriginalScheduledTimestamp = input.UpdateWorkflowMutation.ExecutionInfo.DecisionOriginalScheduledTimestamp
		expected := &persistence.UpdateWorkflowExecutionRequest{
			ShardID: common.Ptr(0),
			UpdateWorkflowMutation: persistence.WorkflowMutation{
				ExecutionInfo:             mutableState.GetExecutionInfo(),
				ExecutionStats:            &persistence.ExecutionStats{},
				TasksByCategory:           input.UpdateWorkflowMutation.TasksByCategory,
				Condition:                 mutableState.GetNextEventID(),
				UpsertActivityInfos:       input.UpdateWorkflowMutation.UpsertActivityInfos,
				DeleteActivityInfos:       []int64{},
				UpsertTimerInfos:          []*persistence.TimerInfo{},
				DeleteTimerInfos:          []string{},
				UpsertChildExecutionInfos: []*persistence.ChildExecutionInfo{},
				DeleteChildExecutionInfos: []int64{},
				UpsertRequestCancelInfos:  []*persistence.RequestCancelInfo{},
				DeleteRequestCancelInfos:  []int64{},
				UpsertSignalInfos:         []*persistence.SignalInfo{},
				DeleteSignalInfos:         []int64{},
				UpsertSignalRequestedIDs:  []string{},
				DeleteSignalRequestedIDs:  []string{},
				NewBufferedEvents:         nil,
				ClearBufferedEvents:       false,
				VersionHistories:          mutableState.GetVersionHistories(),
				WorkflowRequests:          []*persistence.WorkflowRequest{},
			},
			NewWorkflowSnapshot: nil,
			WorkflowRequestMode: persistence.CreateWorkflowRequestModeReplicated,
			Encoding:            commonconstants.EncodingType(s.mockShard.GetConfig().EventEncodingType(s.domainID)),
			DomainName:          constants.TestDomainName,
		}
		if diff := cmp.Diff(expected, input, cmpopts.EquateEmpty()); diff != "" {
			s.Failf("UpdateWorkflowExecution input mismatch", "(-want +got):\n%s", diff)
		}
		return true
	})).Return(&persistence.UpdateWorkflowExecutionResponse{MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{}}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.Nil(err)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessDecisionTimeout_Pending() {

	workflowExecution, mutableState, err := test.StartWorkflow(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	di := test.AddDecisionTaskScheduledEvent(mutableState)
	startedEvent := test.AddDecisionTaskStartedEvent(mutableState, di.ScheduleID, mutableState.GetExecutionInfo().TaskList, uuid.New())
	nextEventID := startedEvent.ID

	timerTask := s.newTimerTaskFromInfo(&persistence.DecisionTimeoutTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
		TimeoutType: int(types.TimeoutTypeStartToClose),
		EventID:     di.ScheduleID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, startedEvent.ID, startedEvent.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		timerTask.GetDomainID(),
		timerTask.GetWorkflowID(),
		timerTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(s.version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.discardDuration))
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(s.domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessDecisionTimeout_Pending_ActiveActiveDomain() {

	domainID := constants.TestActiveActiveDomainID
	version := constants.TestActiveActiveDomainEntry.GetFailoverVersion()

	workflowExecution, mutableState, err := test.StartWorkflow(s.T(), s.mockShard, domainID)
	s.NoError(err)

	di := test.AddDecisionTaskScheduledEvent(mutableState)
	startedEvent := test.AddDecisionTaskStartedEvent(mutableState, di.ScheduleID, mutableState.GetExecutionInfo().TaskList, uuid.New())
	nextEventID := startedEvent.ID

	timerTask := s.newTimerTaskFromInfo(&persistence.DecisionTimeoutTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
		TimeoutType: int(types.TimeoutTypeStartToClose),
		EventID:     di.ScheduleID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, startedEvent.ID, startedEvent.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		timerTask.GetDomainID(),
		timerTask.GetWorkflowID(),
		timerTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.discardDuration))
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessDecisionTimeout_ScheduleToStartTimer() {

	workflowExecution, mutableState, err := test.StartWorkflow(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	di := test.AddDecisionTaskScheduledEvent(mutableState)

	timerTask := s.newTimerTaskFromInfo(&persistence.DecisionTimeoutTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
		TimeoutType:     int(types.TimeoutTypeScheduleToStart),
		EventID:         di.ScheduleID,
		ScheduleAttempt: di.Attempt,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, di.ScheduleID, di.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))
}

func (s *timerStandbyTaskExecutorSuite) TestProcessDecisionTimeout_Success() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	timerTask := s.newTimerTaskFromInfo(&persistence.DecisionTimeoutTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
		TimeoutType: int(types.TimeoutTypeStartToClose),
		EventID:     mutableState.GetPreviousStartedEventID() - 1,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, decisionCompletionID, mutableState.GetCurrentVersion())
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.Nil(err)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessWorkflowBackoffTimer_Pending() {

	workflowExecution, mutableState, err := test.StartWorkflow(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	mutableState.FlushBufferedEvents()
	nextEventID := mutableState.GetNextEventID() - 1

	timerTask := s.newTimerTaskFromInfo(&persistence.WorkflowBackoffTimerTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, mutableState.GetNextEventID()-1, mutableState.GetCurrentVersion())
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		timerTask.GetDomainID(),
		timerTask.GetWorkflowID(),
		timerTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(s.version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.discardDuration))
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(s.domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessWorkflowBackoffTimer_Pending_ActiveActiveDomain() {

	domainID := constants.TestActiveActiveDomainID
	version := constants.TestActiveActiveDomainEntry.GetFailoverVersion()

	workflowExecution, mutableState, err := test.StartWorkflow(s.T(), s.mockShard, domainID)
	s.NoError(err)
	mutableState.FlushBufferedEvents()
	nextEventID := mutableState.GetNextEventID() - 1

	timerTask := s.newTimerTaskFromInfo(&persistence.WorkflowBackoffTimerTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, mutableState.GetNextEventID()-1, mutableState.GetCurrentVersion())
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		timerTask.GetDomainID(),
		timerTask.GetWorkflowID(),
		timerTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.discardDuration))
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessWorkflowBackoffTimer_Success() {

	workflowExecution, mutableState, err := test.StartWorkflow(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	di := test.AddDecisionTaskScheduledEvent(mutableState)

	timerTask := s.newTimerTaskFromInfo(&persistence.WorkflowBackoffTimerTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, di.ScheduleID, di.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.Nil(err)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessWorkflowTimeout_Pending() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	mutableState.FlushBufferedEvents()
	nextEventID := decisionCompletionID

	timerTask := s.newTimerTaskFromInfo(&persistence.WorkflowTimeoutTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, decisionCompletionID, mutableState.GetCurrentVersion())
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		timerTask.GetDomainID(),
		timerTask.GetWorkflowID(),
		timerTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(s.version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.discardDuration))
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(s.domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessWorkflowTimeout_Pending_ActiveActiveDomain() {

	domainID := constants.TestActiveActiveDomainID
	version := constants.TestActiveActiveDomainEntry.GetFailoverVersion()

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, domainID)
	s.NoError(err)
	mutableState.FlushBufferedEvents()
	nextEventID := decisionCompletionID

	timerTask := s.newTimerTaskFromInfo(&persistence.WorkflowTimeoutTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, decisionCompletionID, mutableState.GetCurrentVersion())
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		timerTask.GetDomainID(),
		timerTask.GetWorkflowID(),
		timerTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.discardDuration))
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessWorkflowTimeout_Success() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	event := test.AddCompleteWorkflowEvent(mutableState, decisionCompletionID, nil)

	timerTask := s.newTimerTaskFromInfo(&persistence.WorkflowTimeoutTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.Nil(err)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessSemaphoreAcquireTimeout_Pending() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	event, semaphoreInfo, err := mutableState.AddSemaphoreAcquireInitiatedEvent(decisionCompletionID, &types.AcquireSemaphoreDecisionAttributes{SemaphoreName: "my-semaphore", WaitTimeoutSeconds: common.Int32Ptr(30)})
	s.NoError(err)
	nextEventID := event.ID

	timerTask := s.newTimerTaskFromInfo(&persistence.SemaphoreAcquireTimeoutTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
		EventID: semaphoreInfo.InitiatedID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		timerTask.GetDomainID(),
		timerTask.GetWorkflowID(),
		timerTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(s.version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.discardDuration))
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(s.domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessSemaphoreAcquireTimeout_Pending_ActiveActiveDomain() {

	domainID := constants.TestActiveActiveDomainID
	version := constants.TestActiveActiveDomainEntry.GetFailoverVersion()

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, domainID)
	s.NoError(err)
	event, _, err := mutableState.AddSemaphoreAcquireInitiatedEvent(decisionCompletionID, &types.AcquireSemaphoreDecisionAttributes{SemaphoreName: "my-semaphore", WaitTimeoutSeconds: common.Int32Ptr(30)})
	s.NoError(err)
	nextEventID := event.ID

	timerTask := s.newTimerTaskFromInfo(&persistence.SemaphoreAcquireTimeoutTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
		EventID: event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		timerTask.GetDomainID(),
		timerTask.GetWorkflowID(),
		timerTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now().Add(s.discardDuration))
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessSemaphoreAcquireTimeout_Success() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	initiatedEvent, _, err := mutableState.AddSemaphoreAcquireInitiatedEvent(decisionCompletionID, &types.AcquireSemaphoreDecisionAttributes{SemaphoreName: "my-semaphore", WaitTimeoutSeconds: common.Int32Ptr(30)})
	s.NoError(err)

	timerTask := s.newTimerTaskFromInfo(&persistence.SemaphoreAcquireTimeoutTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
		EventID: initiatedEvent.ID,
	})

	event, err := mutableState.AddSemaphoreAcquireFailedEvent(initiatedEvent.ID, types.SemaphoreAcquireFailedCauseTimedOut)
	s.NoError(err)
	mutableState.FlushBufferedEvents()

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.Nil(err)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessSemaphoreAcquireTimeout_TokenLost() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	initiatedEvent, _, err := mutableState.AddSemaphoreAcquireInitiatedEvent(decisionCompletionID, &types.AcquireSemaphoreDecisionAttributes{SemaphoreName: "my-semaphore", WaitTimeoutSeconds: common.Int32Ptr(30)})
	s.NoError(err)

	timerTask := s.newTimerTaskFromInfo(&persistence.SemaphoreAcquireTimeoutTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
		EventID: initiatedEvent.ID,
	})

	_, err = mutableState.AddSemaphoreAcquiredEvent(initiatedEvent.ID, 3)
	s.NoError(err)
	event, err := mutableState.AddSemaphoreTokenLostEvent(initiatedEvent.ID, types.SemaphoreTokenLostCauseNotHeld)
	s.NoError(err)
	mutableState.FlushBufferedEvents()

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.Nil(err)
}

func (s *timerStandbyTaskExecutorSuite) TestProcessRetryTimeout() {

	workflowExecution, _, err := test.StartWorkflow(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	timerTask := s.newTimerTaskFromInfo(&persistence.ActivityRetryTimerTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			TaskID:              int64(100),
			VisibilityTimestamp: s.timeSource.Now(),
		},
	})

	s.mockShard.SetCurrentTime(s.clusterName, s.timeSource.Now())
	_, err = s.timerStandbyTaskExecutor.Execute(timerTask)
	s.Nil(err)
}

func (s *timerStandbyTaskExecutorSuite) newTimerTaskFromInfo(
	task persistence.Task,
) Task {
	return NewHistoryTask(s.mockShard, task, QueueTypeStandbyTimer, s.logger, nil, nil, nil, nil, nil)
}

func (s *timerStandbyTaskExecutorSuite) TestTransferTaskTimeout() {
	deleteHistoryEventTask := s.newTimerTaskFromInfo(&persistence.DeleteHistoryEventTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: "workflowID",
			RunID:      "runID",
		},
		TaskData: persistence.TaskData{
			Version: s.version,
			TaskID:  int64(100),
		},
	})
	s.timerStandbyTaskExecutor.Execute(deleteHistoryEventTask)
}

func TestTimerStandbyTaskExecutor_DecisionScheduleToStart(t *testing.T) {
	domainID := constants.TestDomainID
	clusterName := cluster.TestAlternativeClusterName
	version := constants.TestGlobalDomainEntry.GetFailoverVersion()

	type testCase struct {
		name               string
		sticky             bool
		started            bool
		completed          bool
		versionMismatch    bool
		attemptMismatch    bool
		wantWaitForHistory bool
	}

	testCases := []testCase{
		{
			name:               "sticky pending unstarted decision waits for replication",
			sticky:             true,
			wantWaitForHistory: true,
		},
		{
			name:               "non-sticky pending unstarted decision waits for replication",
			wantWaitForHistory: true,
		},
		{
			name:    "already started decision is acknowledged",
			started: true,
		},
		{
			name:      "completed decision is acknowledged",
			completed: true,
		},
		{
			name:            "version mismatch is acknowledged",
			versionMismatch: true,
		},
		{
			name:            "attempt mismatch is acknowledged",
			attemptMismatch: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			cfg := config.NewForTest()
			cfg.HistoryTaskDLQMode = func(string) string { return constants.HistoryTaskDLQModeEnabled }
			timeSource := clock.NewMockedTimeSource()

			mockShard := shard.NewTestContext(
				t,
				controller,
				&persistence.ShardInfo{
					RangeID:          1,
					TransferAckLevel: 0,
				},
				cfg,
			)
			defer mockShard.Finish(t)

			mockShard.SetEventsCache(events.NewCache(
				mockShard.GetShardID(),
				mockShard.GetHistoryManager(),
				cfg,
				mockShard.GetLogger(),
				mockShard.GetMetricsClient(),
				mockShard.GetDomainCache(),
			))
			mockShard.Resource.TimeSource = timeSource

			mockEngine := engine.NewMockEngine(controller)
			mockEngine.EXPECT().NotifyNewHistoryEvent(gomock.Any()).AnyTimes()
			mockEngine.EXPECT().NotifyNewTransferTasks(gomock.Any()).AnyTimes()
			mockEngine.EXPECT().NotifyNewTimerTasks(gomock.Any()).AnyTimes()
			mockEngine.EXPECT().NotifyNewReplicationTasks(gomock.Any()).AnyTimes()
			mockShard.SetEngine(mockEngine)

			mockDomainCache := mockShard.Resource.DomainCache
			mockDomainCache.EXPECT().GetDomainByID(domainID).Return(constants.TestGlobalDomainEntry, nil).AnyTimes()
			mockDomainCache.EXPECT().GetDomainName(domainID).Return(constants.TestDomainName, nil).AnyTimes()
			mockShard.Resource.ActiveClusterMgr.EXPECT().GetActiveClusterInfoByWorkflow(
				gomock.Any(),
				domainID,
				gomock.Any(),
				gomock.Any(),
			).Return(&types.ActiveClusterInfo{
				ActiveClusterName: constants.TestGlobalDomainEntry.GetReplicationConfig().ActiveClusterName,
				FailoverVersion:   constants.TestGlobalDomainEntry.GetFailoverVersion(),
			}, nil).AnyTimes()

			mockNDCHistoryResender := ndc.NewMockHistoryResender(controller)
			dlqWriter := &mockDLQWriter{}
			executor := NewTimerStandbyTaskExecutor(
				mockShard,
				nil,
				execution.NewCache(mockShard),
				mockNDCHistoryResender,
				mockShard.GetLogger(),
				mockShard.GetMetricsClient(),
				clusterName,
				cfg,
				dlqWriter,
			).(*timerStandbyTaskExecutor)
			executor.getRemoteClusterNameFn = func(context.Context, persistence.Task) (string, error) {
				return clusterName, nil
			}

			workflowExecution, mutableState, decisionScheduleID, lastEventID, lastEventVersion := setupStandbyDecisionWorkflow(t, mockShard, domainID, tc.sticky)
			decisionVersion := version
			taskVersion := version
			taskAttempt := int64(0)
			if mutableState != nil && !tc.completed {
				decision, ok := mutableState.GetDecisionInfo(decisionScheduleID)
				require.True(t, ok)
				decisionVersion = decision.Version
			}
			switch {
			case tc.started:
				startedEvent := test.AddDecisionTaskStartedEvent(mutableState, decisionScheduleID, mutableState.GetExecutionInfo().TaskList, uuid.New())
				lastEventID = startedEvent.ID
				lastEventVersion = startedEvent.Version
			case tc.completed:
				var decisionCompletionID int64
				workflowExecution, mutableState, decisionCompletionID, _ = test.SetupWorkflowWithCompletedDecision(t, mockShard, domainID)
				decisionScheduleID = mutableState.GetPreviousStartedEventID() - 1
				lastEventID = decisionCompletionID
				lastEventVersion = mutableState.GetCurrentVersion()
			case tc.versionMismatch:
				taskVersion = decisionVersion + 1
			case tc.attemptMismatch:
				mutableState.GetExecutionInfo().DecisionAttempt = 1
				taskAttempt = 0
			}

			timerTask := NewHistoryTask(mockShard, &persistence.DecisionTimeoutTask{
				WorkflowIdentifier: persistence.WorkflowIdentifier{
					DomainID:   domainID,
					WorkflowID: workflowExecution.GetWorkflowID(),
					RunID:      workflowExecution.GetRunID(),
				},
				TaskData: persistence.TaskData{
					Version:             taskVersion,
					TaskID:              int64(100),
					VisibilityTimestamp: timeSource.Now(),
				},
				TimeoutType:     int(types.TimeoutTypeScheduleToStart),
				EventID:         decisionScheduleID,
				ScheduleAttempt: taskAttempt,
			}, QueueTypeStandbyTimer, mockShard.GetLogger(), nil, nil, nil, nil, nil)

			persistenceMutableState, err := test.CreatePersistenceMutableState(t, mutableState, lastEventID, lastEventVersion)
			require.NoError(t, err)
			mockShard.Resource.ExecutionMgr.On(
				"GetWorkflowExecution",
				mock.Anything,
				mock.Anything,
			).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil).Once()

			mockShard.SetCurrentTime(clusterName, timeSource.Now())
			_, err = executor.Execute(timerTask)
			if !tc.wantWaitForHistory {
				require.NoError(t, err)
				require.Empty(t, dlqWriter.calls)
				return
			}

			require.True(t, isRedispatchErr(err), "expected first attempt to wait for history, got %v", err)

			mockShard.SetCurrentTime(clusterName, timeSource.Now().Add(
				cfg.StandbyTaskMissingEventsResendDelay()+
					(cfg.StandbyTaskMissingEventsDiscardDelay()-cfg.StandbyTaskMissingEventsResendDelay())/2,
			))
			mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
				clusterName,
				domainID,
				workflowExecution.GetWorkflowID(),
				workflowExecution.GetRunID(),
				common.Int64Ptr(lastEventID),
				common.Int64Ptr(lastEventVersion),
				nil,
				nil,
			).Return(nil).Times(1)
			_, err = executor.Execute(timerTask)
			require.True(t, isRedispatchErr(err), "expected resend attempt to wait for history, got %v", err)

			mockShard.SetCurrentTime(clusterName, timeSource.Now().Add(cfg.StandbyTaskMissingEventsDiscardDelay()*2))
			_, err = executor.Execute(timerTask)
			require.NoError(t, err)
			require.Len(t, dlqWriter.calls, 1)
		})
	}
}

func setupStandbyDecisionWorkflow(
	t *testing.T,
	mockShard *shard.TestContext,
	domainID string,
	sticky bool,
) (types.WorkflowExecution, execution.MutableState, int64, int64, int64) {
	workflowExecution, mutableState, err := test.StartWorkflow(t, mockShard, domainID)
	require.NoError(t, err)
	if sticky {
		executionInfo := mutableState.GetExecutionInfo()
		executionInfo.StickyTaskList = "sticky-task-list"
		executionInfo.StickyScheduleToStartTimeout = 10
	}
	decisionInfo := test.AddDecisionTaskScheduledEvent(mutableState)
	return workflowExecution, mutableState, decisionInfo.ScheduleID, decisionInfo.ScheduleID, decisionInfo.Version
}
