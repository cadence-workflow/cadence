// Copyright (c) 2017-2020 Uber Technologies, Inc.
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
	"errors"
	"testing"
	"time"

	"github.com/pborman/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/client/matching"
	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/archiver"
	"github.com/uber/cadence/common/archiver/provider"
	"github.com/uber/cadence/common/cache"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/cluster"
	dc "github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/mocks"
	"github.com/uber/cadence/common/ndc"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/constants"
	"github.com/uber/cadence/service/history/events"
	"github.com/uber/cadence/service/history/execution"
	"github.com/uber/cadence/service/history/shard"
	"github.com/uber/cadence/service/history/taskdlq"
	test "github.com/uber/cadence/service/history/testing"
	warchiver "github.com/uber/cadence/service/worker/archiver"
)

type (
	transferStandbyTaskExecutorSuite struct {
		suite.Suite
		*require.Assertions

		controller             *gomock.Controller
		mockShard              *shard.TestContext
		mockDomainCache        *cache.MockDomainCache
		mockNDCHistoryResender *ndc.MockHistoryResender
		mockMatchingClient     *matching.MockClient

		mockVisibilityMgr    *mocks.VisibilityManager
		mockExecutionMgr     *mocks.ExecutionManager
		mockArchivalClient   *warchiver.MockClient
		mockArchivalMetadata *archiver.MockArchivalMetadata
		mockArchiverProvider *provider.MockArchiverProvider
		mockDLQWriter        *mockDLQWriter

		logger             log.Logger
		domainID           string
		domainName         string
		domainEntry        *cache.DomainCacheEntry
		version            int64
		clusterName        string
		historyTaskDLQMode string

		timeSource           clock.MockedTimeSource
		fetchHistoryDuration time.Duration
		discardDuration      time.Duration

		transferStandbyTaskExecutor *transferStandbyTaskExecutor
	}
)

func TestTransferStandbyTaskExecutorSuite(t *testing.T) {
	s := new(transferStandbyTaskExecutorSuite)
	suite.Run(t, s)
}

func (s *transferStandbyTaskExecutorSuite) SetupSuite() {

}

func (s *transferStandbyTaskExecutorSuite) SetupTest() {
	s.Assertions = require.New(s.T())

	s.historyTaskDLQMode = constants.HistoryTaskDLQModeEnabled
	testConfig := config.NewForTest()
	testConfig.HistoryTaskDLQMode = func(_ string) string { return s.historyTaskDLQMode }
	s.domainID = constants.TestDomainID
	s.domainName = constants.TestDomainName
	s.domainEntry = constants.TestGlobalDomainEntry
	s.version = s.domainEntry.GetFailoverVersion()

	s.timeSource = clock.NewMockedTimeSource()
	s.fetchHistoryDuration = testConfig.StandbyTaskMissingEventsResendDelay() +
		(testConfig.StandbyTaskMissingEventsDiscardDelay()-testConfig.StandbyTaskMissingEventsResendDelay())/2
	s.discardDuration = testConfig.StandbyTaskMissingEventsDiscardDelay() * 2

	s.controller = gomock.NewController(s.T())
	s.mockNDCHistoryResender = ndc.NewMockHistoryResender(s.controller)

	s.mockShard = shard.NewTestContext(
		s.T(),
		s.controller,
		&persistence.ShardInfo{
			RangeID:          1,
			TransferAckLevel: 0,
		},
		testConfig,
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

	s.mockMatchingClient = s.mockShard.Resource.MatchingClient
	s.mockExecutionMgr = s.mockShard.Resource.ExecutionMgr
	s.mockVisibilityMgr = s.mockShard.Resource.VisibilityMgr
	s.mockArchivalClient = warchiver.NewMockClient(s.controller)
	s.mockArchivalMetadata = s.mockShard.Resource.ArchivalMetadata
	s.mockArchiverProvider = s.mockShard.Resource.ArchiverProvider
	s.mockDomainCache = s.mockShard.Resource.DomainCache
	s.mockDomainCache.EXPECT().GetDomainByID(constants.TestDomainID).Return(constants.TestGlobalDomainEntry, nil).AnyTimes()
	s.mockDomainCache.EXPECT().GetDomainName(constants.TestDomainID).Return(constants.TestDomainName, nil).AnyTimes()
	s.mockDomainCache.EXPECT().GetDomain(constants.TestDomainName).Return(constants.TestGlobalDomainEntry, nil).AnyTimes()
	s.mockDomainCache.EXPECT().GetDomainID(constants.TestDomainName).Return(constants.TestDomainID, nil).AnyTimes()

	s.mockDomainCache.EXPECT().GetDomainByID(constants.TestRateLimitedDomainID).Return(constants.TestRateLimitedDomainEntry, nil).AnyTimes()
	s.mockDomainCache.EXPECT().GetDomainName(constants.TestRateLimitedDomainID).Return(constants.TestRateLimitedDomainName, nil).AnyTimes()
	s.mockDomainCache.EXPECT().GetDomain(constants.TestRateLimitedDomainName).Return(constants.TestRateLimitedDomainEntry, nil).AnyTimes()
	s.mockDomainCache.EXPECT().GetDomainID(constants.TestRateLimitedDomainName).Return(constants.TestRateLimitedDomainID, nil).AnyTimes()

	s.mockDomainCache.EXPECT().GetDomainByID(constants.TestActiveActiveDomainID).Return(constants.TestActiveActiveDomainEntry, nil).AnyTimes()
	s.mockDomainCache.EXPECT().GetDomainName(constants.TestActiveActiveDomainID).Return(constants.TestActiveActiveDomainName, nil).AnyTimes()
	s.mockDomainCache.EXPECT().GetDomain(constants.TestActiveActiveDomainName).Return(constants.TestActiveActiveDomainEntry, nil).AnyTimes()
	s.mockDomainCache.EXPECT().GetDomainID(constants.TestActiveActiveDomainName).Return(constants.TestActiveActiveDomainID, nil).AnyTimes()

	testActiveClusterInfo := &types.ActiveClusterInfo{
		ActiveClusterName: constants.TestGlobalDomainEntry.GetReplicationConfig().ActiveClusterName,
		FailoverVersion:   constants.TestGlobalDomainEntry.GetFailoverVersion(),
	}
	s.mockShard.Resource.ActiveClusterMgr.EXPECT().GetActiveClusterInfoByWorkflow(gomock.Any(), constants.TestDomainID, gomock.Any(), gomock.Any()).Return(testActiveClusterInfo, nil).AnyTimes()
	s.mockShard.Resource.ActiveClusterMgr.EXPECT().GetActiveClusterInfoByWorkflow(gomock.Any(), constants.TestActiveActiveDomainID, constants.TestWorkflowID, constants.TestRunID).Return(&types.ActiveClusterInfo{ActiveClusterName: cluster.TestAlternativeClusterName}, nil).AnyTimes()
	s.mockShard.Resource.ActiveClusterMgr.EXPECT().GetActiveClusterSelectionPolicyForWorkflow(gomock.Any(), constants.TestActiveActiveDomainID, gomock.Any(), gomock.Any()).Return(&types.ActiveClusterSelectionPolicy{
		ClusterAttribute: &types.ClusterAttribute{
			Scope: taskdlq.DefaultClusterAttributeScope,
			Name:  taskdlq.DefaultClusterAttributeName,
		},
	}, nil).AnyTimes()

	s.logger = s.mockShard.GetLogger()
	s.clusterName = cluster.TestAlternativeClusterName
	s.mockDLQWriter = &mockDLQWriter{}
	s.transferStandbyTaskExecutor = NewTransferStandbyTaskExecutor(
		s.mockShard,
		s.mockArchivalClient,
		execution.NewCache(s.mockShard),
		s.mockNDCHistoryResender,
		s.logger,
		s.clusterName,
		testConfig,
		s.mockDLQWriter,
	).(*transferStandbyTaskExecutor)
	s.transferStandbyTaskExecutor.getRemoteClusterNameFn = func(ctx context.Context, taskInfo persistence.Task) (string, error) {
		return s.clusterName, nil
	}
}

func (s *transferStandbyTaskExecutorSuite) TearDownTest() {
	s.controller.Finish()
	s.mockShard.Finish(s.T())
	s.transferStandbyTaskExecutor.Stop()
}

func (s *transferStandbyTaskExecutorSuite) TestProcessActivityTask_Pending() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	event, _ := test.AddActivityTaskScheduledEvent(
		mutableState,
		decisionCompletionID,
		"activity-1",
		"some random activity type",
		mutableState.GetExecutionInfo().TaskList,
		[]byte{}, 1, 1, 1, 1,
	)

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.ActivityTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TaskList:   "unused",
		ScheduleID: event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))
}

func (s *transferStandbyTaskExecutorSuite) TestProcessActivityTask_Pending_ActiveActiveDomain() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, constants.TestActiveActiveDomainID)
	s.NoError(err)

	event, _ := test.AddActivityTaskScheduledEvent(
		mutableState,
		decisionCompletionID,
		"activity-1",
		"some random activity type",
		mutableState.GetExecutionInfo().TaskList,
		[]byte{}, 1, 1, 1, 1,
	)

	now := time.Now()
	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	transferTask := s.newTransferTaskFromInfo(&persistence.ActivityTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   constants.TestActiveActiveDomainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TaskList:   mutableState.GetExecutionInfo().TaskList,
		ScheduleID: event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)
	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))
}

func (s *transferStandbyTaskExecutorSuite) TestProcessActivityTask_Pending_PushToMatching() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	event, ai := test.AddActivityTaskScheduledEvent(
		mutableState,
		decisionCompletionID,
		"activity-1",
		"some random activity type",
		mutableState.GetExecutionInfo().TaskList,
		[]byte{}, 1, 1, 1, 1,
	)

	now := time.Now()
	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	transferTask := s.newTransferTaskFromInfo(&persistence.ActivityTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TaskList:   mutableState.GetExecutionInfo().TaskList,
		ScheduleID: event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)
	s.mockMatchingClient.EXPECT().AddActivityTask(gomock.Any(), createAddActivityTaskRequest(transferTask, ai, mutableState.GetExecutionInfo().PartitionConfig)).Return(&types.AddActivityTaskResponse{}, nil).Times(1)
	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessActivityTask_SemaphoreHasNoToken() {
	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	semaphoreInfo := addSemaphoreWithToken(s.T(), mutableState, decisionCompletionID)
	event, _ := test.AddActivityTaskScheduledEvent(
		mutableState,
		decisionCompletionID,
		"activity-1",
		"some random activity type",
		mutableState.GetExecutionInfo().TaskList,
		[]byte{}, 1, 1, 1, 1,
	)
	_, err = mutableState.AddSemaphoreTokenLostEvent(semaphoreInfo.InitiatedID, types.SemaphoreTokenLostCauseNotHeld)
	s.NoError(err)
	mutableState.FlushBufferedEvents()

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.ActivityTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TaskList:   mutableState.GetExecutionInfo().TaskList,
		ScheduleID: event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, mutableState.GetNextEventID()-1, s.version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)
	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessActivityTask_Pending_TaskListKindEphemeral() {
	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	event, ai, _, _ := mutableState.AddActivityTaskScheduledEvent(decisionCompletionID, &types.ScheduleActivityTaskDecisionAttributes{
		ActivityID:                    "activity-1",
		ActivityType:                  &types.ActivityType{Name: "some random activity type"},
		TaskList:                      &types.TaskList{Name: mutableState.GetExecutionInfo().TaskList, Kind: types.TaskListKindEphemeral.Ptr()},
		Input:                         []byte{},
		ScheduleToCloseTimeoutSeconds: common.Int32Ptr(1),
		ScheduleToStartTimeoutSeconds: common.Int32Ptr(1),
		StartToCloseTimeoutSeconds:    common.Int32Ptr(1),
		HeartbeatTimeoutSeconds:       common.Int32Ptr(1),
	})

	now := time.Now()
	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	transferTask := s.newTransferTaskFromInfo(&persistence.ActivityTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TaskList:   mutableState.GetExecutionInfo().TaskList,
		ScheduleID: event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)
	s.mockMatchingClient.EXPECT().AddActivityTask(gomock.Any(), createAddActivityTaskRequest(transferTask, ai, mutableState.GetExecutionInfo().PartitionConfig)).Return(&types.AddActivityTaskResponse{}, nil).Times(1)
	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessActivityTask_Success() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	event, _ := test.AddActivityTaskScheduledEvent(
		mutableState,
		decisionCompletionID,
		"activity-1",
		"some random activity type",
		mutableState.GetExecutionInfo().TaskList,
		[]byte{}, 1, 1, 1, 1,
	)
	event = test.AddActivityTaskStartedEvent(mutableState, event.ID, "")
	mutableState.FlushBufferedEvents()

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.ActivityTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TaskList:   mutableState.GetExecutionInfo().TaskList,
		ScheduleID: event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessDecisionTask_Pending() {

	workflowExecution, mutableState, err := test.StartWorkflow(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	di := test.AddDecisionTaskScheduledEvent(mutableState)

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.DecisionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TaskList:   mutableState.GetExecutionInfo().TaskList,
		ScheduleID: di.ScheduleID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, di.ScheduleID, di.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))
}

func (s *transferStandbyTaskExecutorSuite) TestProcessDecisionTask_Pending_ActiveActiveDomain() {

	workflowExecution, mutableState, err := test.StartWorkflow(s.T(), s.mockShard, constants.TestActiveActiveDomainID)
	s.NoError(err)

	di := test.AddDecisionTaskScheduledEvent(mutableState)

	now := time.Now()
	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	transferTask := s.newTransferTaskFromInfo(&persistence.DecisionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   constants.TestActiveActiveDomainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TaskList:   mutableState.GetExecutionInfo().TaskList,
		ScheduleID: di.ScheduleID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, di.ScheduleID, di.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))
}

func (s *transferStandbyTaskExecutorSuite) TestProcessDecisionTask_Pending_PushToMatching() {

	workflowExecution, mutableState, err := test.StartWorkflow(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	di := test.AddDecisionTaskScheduledEvent(mutableState)

	now := time.Now()
	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	transferTask := s.newTransferTaskFromInfo(&persistence.DecisionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TaskList:   mutableState.GetExecutionInfo().TaskList,
		ScheduleID: di.ScheduleID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, di.ScheduleID, di.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)
	s.mockMatchingClient.EXPECT().AddDecisionTask(gomock.Any(), createAddDecisionTaskRequest(transferTask, mutableState)).Return(&types.AddDecisionTaskResponse{}, nil).Times(1)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessDecisionTask_Pending_TaskListKindEphemeral() {

	workflowExecution, mutableState, err := test.StartWorkflowWithTaskList(&types.TaskList{Name: "ephemy", Kind: types.TaskListKindEphemeral.Ptr()}, s.mockShard, s.domainID)
	s.NoError(err)

	di := test.AddDecisionTaskScheduledEvent(mutableState)

	now := time.Now()
	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	transferTask := s.newTransferTaskFromInfo(&persistence.DecisionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TaskList:   mutableState.GetExecutionInfo().TaskList,
		ScheduleID: di.ScheduleID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, di.ScheduleID, di.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)
	s.mockMatchingClient.EXPECT().AddDecisionTask(gomock.Any(), createAddDecisionTaskRequest(transferTask, mutableState)).Return(&types.AddDecisionTaskResponse{}, nil).Times(1)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessDecisionTask_Success_FirstDecision() {

	workflowExecution, mutableState, err := test.StartWorkflow(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	di := test.AddDecisionTaskScheduledEvent(mutableState)

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.DecisionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TaskList:   mutableState.GetExecutionInfo().TaskList,
		ScheduleID: di.ScheduleID,
	})

	event := test.AddDecisionTaskStartedEvent(mutableState, di.ScheduleID, mutableState.GetExecutionInfo().TaskList, uuid.New())
	di.StartedID = event.ID

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessDecisionTask_Success_NonFirstDecision() {

	workflowExecution, mutableState, _, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	di := test.AddDecisionTaskScheduledEvent(mutableState)

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.DecisionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TaskList:   mutableState.GetExecutionInfo().TaskList,
		ScheduleID: di.ScheduleID,
	})

	event := test.AddDecisionTaskStartedEvent(mutableState, di.ScheduleID, mutableState.GetExecutionInfo().TaskList, uuid.New())
	di.StartedID = event.ID

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessCloseExecution() {
	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	event := test.AddCompleteWorkflowEvent(mutableState, decisionCompletionID, nil)

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.CloseExecutionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)
	s.mockVisibilityMgr.On("RecordWorkflowExecutionClosed", mock.Anything, mock.Anything).Return(nil).Once()
	s.mockArchivalMetadata.On("GetVisibilityConfig").Return(archiver.NewDisabledArchvialConfig())

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessCloseExecution_SkipVisibility() {
	transferTask := s.newTransferTaskFromInfo(&persistence.CloseExecutionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: constants.TestWorkflowID,
			RunID:      constants.TestRunID,
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: time.Now(),
			TaskID:              int64(59),
		},
		SkipVisibility: true,
	})

	_, err := s.transferStandbyTaskExecutor.Execute(transferTask)
	s.NoError(err)
	// the visibility queue records the workflow close, so the task doesn't even load the workflow
	s.mockExecutionMgr.AssertNotCalled(s.T(), "GetWorkflowExecution", mock.Anything, mock.Anything)
	s.mockVisibilityMgr.AssertNotCalled(s.T(), "RecordWorkflowExecutionClosed", mock.Anything, mock.Anything)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessRecordWorkflowClosedTask() {
	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	event := test.AddCompleteWorkflowEvent(mutableState, decisionCompletionID, nil)

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.RecordWorkflowClosedTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)
	s.mockVisibilityMgr.On("RecordWorkflowExecutionClosed", mock.Anything, mock.Anything).Return(nil).Once()
	s.mockArchivalMetadata.On("GetVisibilityConfig").Return(archiver.NewDisabledArchvialConfig())

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessCancelExecution_Pending() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	targetExecution := types.WorkflowExecution{
		WorkflowID: "some random target workflow ID",
		RunID:      uuid.New(),
	}

	event, _ := test.AddRequestCancelInitiatedEvent(
		mutableState,
		decisionCompletionID,
		uuid.New(),
		constants.TestDomainName,
		targetExecution.GetWorkflowID(),
		targetExecution.GetRunID(),
	)
	nextEventID := event.ID

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.CancelExecutionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TargetDomainID:   constants.TestDomainID,
		TargetWorkflowID: targetExecution.GetWorkflowID(),
		TargetRunID:      targetExecution.GetRunID(),
		InitiatedID:      event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		transferTask.GetDomainID(),
		transferTask.GetWorkflowID(),
		transferTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(s.version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.discardDuration))
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(s.domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessCancelExecution_Pending_ActiveActiveDomain() {

	domainID := constants.TestActiveActiveDomainID
	version := constants.TestActiveActiveDomainEntry.GetFailoverVersion()

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, domainID)
	s.NoError(err)
	targetExecution := types.WorkflowExecution{
		WorkflowID: "some random target workflow ID",
		RunID:      uuid.New(),
	}

	event, _ := test.AddRequestCancelInitiatedEvent(
		mutableState,
		decisionCompletionID,
		uuid.New(),
		constants.TestActiveActiveDomainName,
		targetExecution.GetWorkflowID(),
		targetExecution.GetRunID(),
	)
	nextEventID := event.ID

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.CancelExecutionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TargetDomainID:   domainID,
		TargetWorkflowID: targetExecution.GetWorkflowID(),
		TargetRunID:      targetExecution.GetRunID(),
		InitiatedID:      event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		transferTask.GetDomainID(),
		transferTask.GetWorkflowID(),
		transferTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.discardDuration))
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessCancelExecution_Success() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	targetExecution := types.WorkflowExecution{
		WorkflowID: "some random target workflow ID",
		RunID:      uuid.New(),
	}

	event, _ := test.AddRequestCancelInitiatedEvent(
		mutableState,
		decisionCompletionID,
		uuid.New(),
		constants.TestDomainName,
		targetExecution.GetWorkflowID(),
		targetExecution.GetRunID(),
	)
	event = test.AddCancelRequestedEvent(mutableState, event.ID, constants.TestDomainID, targetExecution.GetWorkflowID(), targetExecution.GetRunID())
	mutableState.FlushBufferedEvents()

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.CancelExecutionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TargetDomainID:   constants.TestDomainID,
		TargetWorkflowID: targetExecution.GetWorkflowID(),
		TargetRunID:      targetExecution.GetRunID(),
		InitiatedID:      event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessSignalExecution_Pending() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	targetExecution := types.WorkflowExecution{
		WorkflowID: "some random target workflow ID",
		RunID:      uuid.New(),
	}

	event, _ := test.AddRequestSignalInitiatedEvent(
		mutableState,
		decisionCompletionID,
		uuid.New(),
		constants.TestDomainName,
		targetExecution.GetWorkflowID(),
		targetExecution.GetRunID(),
		"some random signal name", nil, nil,
	)
	nextEventID := event.ID

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.SignalExecutionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TargetDomainID:   constants.TestDomainID,
		TargetWorkflowID: targetExecution.GetWorkflowID(),
		TargetRunID:      targetExecution.GetRunID(),
		InitiatedID:      event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		transferTask.GetDomainID(),
		transferTask.GetWorkflowID(),
		transferTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(s.version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.discardDuration))
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(s.domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessSignalExecution_Pending_ActiveActiveDomain() {

	domainID := constants.TestActiveActiveDomainID
	version := constants.TestActiveActiveDomainEntry.GetFailoverVersion()

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, domainID)
	s.NoError(err)
	targetExecution := types.WorkflowExecution{
		WorkflowID: "some random target workflow ID",
		RunID:      uuid.New(),
	}

	event, _ := test.AddRequestSignalInitiatedEvent(
		mutableState,
		decisionCompletionID,
		uuid.New(),
		constants.TestActiveActiveDomainName,
		targetExecution.GetWorkflowID(),
		targetExecution.GetRunID(),
		"some random signal name", nil, nil,
	)
	nextEventID := event.ID

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.SignalExecutionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TargetDomainID:   domainID,
		TargetWorkflowID: targetExecution.GetWorkflowID(),
		TargetRunID:      targetExecution.GetRunID(),
		InitiatedID:      event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		transferTask.GetDomainID(),
		transferTask.GetWorkflowID(),
		transferTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.discardDuration))
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessSignalExecution_Success() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	targetExecution := types.WorkflowExecution{
		WorkflowID: "some random target workflow ID",
		RunID:      uuid.New(),
	}

	event, _ := test.AddRequestSignalInitiatedEvent(
		mutableState,
		decisionCompletionID,
		uuid.New(),
		constants.TestDomainName,
		targetExecution.GetWorkflowID(),
		targetExecution.GetRunID(),
		"some random signal name", nil, nil,
	)

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.SignalExecutionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TargetDomainID:   constants.TestDomainID,
		TargetWorkflowID: targetExecution.GetWorkflowID(),
		TargetRunID:      targetExecution.GetRunID(),
		InitiatedID:      event.ID,
	})

	event = test.AddSignaledEvent(mutableState, event.ID, constants.TestDomainName, targetExecution.GetWorkflowID(), targetExecution.GetRunID(), nil)
	mutableState.FlushBufferedEvents()

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessStartChildExecution_Pending() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	childWorkflowID := "some random child workflow ID"

	event, _ := test.AddStartChildWorkflowExecutionInitiatedEvent(
		mutableState,
		decisionCompletionID,
		constants.TestDomainName,
		childWorkflowID,
		"some random child workflow type",
		"some random child task list",
		nil, 1, 1, nil,
	)
	nextEventID := event.ID

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.StartChildExecutionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TargetDomainID:   constants.TestDomainID,
		TargetWorkflowID: childWorkflowID,
		InitiatedID:      event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		transferTask.GetDomainID(),
		transferTask.GetWorkflowID(),
		transferTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(s.version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.discardDuration))
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(s.domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessStartChildExecution_Pending_ActiveActiveDomain() {

	domainID := constants.TestActiveActiveDomainID
	version := constants.TestActiveActiveDomainEntry.GetFailoverVersion()

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, domainID)
	s.NoError(err)
	childWorkflowID := "some random child workflow ID"

	event, _ := test.AddStartChildWorkflowExecutionInitiatedEvent(
		mutableState,
		decisionCompletionID,
		constants.TestActiveActiveDomainName,
		childWorkflowID,
		"some random child workflow type",
		"some random child task list",
		nil, 1, 1, nil,
	)
	nextEventID := event.ID

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.StartChildExecutionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TargetDomainID:   domainID,
		TargetWorkflowID: childWorkflowID,
		InitiatedID:      event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		transferTask.GetDomainID(),
		transferTask.GetWorkflowID(),
		transferTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.discardDuration))
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessStartChildExecution_Success() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	childWorkflowID := "some random child workflow ID"
	childWorkflowType := "some random child workflow type"
	event, childInfo := test.AddStartChildWorkflowExecutionInitiatedEvent(
		mutableState,
		decisionCompletionID,
		constants.TestDomainName,
		childWorkflowID,
		childWorkflowType,
		"some random child task list",
		nil, 1, 1, nil,
	)

	event = test.AddChildWorkflowExecutionStartedEvent(mutableState, event.ID, constants.TestDomainName, childWorkflowID, uuid.New(), childWorkflowType)
	mutableState.FlushBufferedEvents()
	childInfo.StartedID = event.ID

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.StartChildExecutionTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		TargetDomainID:   constants.TestDomainID,
		TargetWorkflowID: childWorkflowID,
		InitiatedID:      event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessRecordWorkflowStartedTask() {

	workflowExecution, mutableState, err := test.StartWorkflow(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	executionInfo := mutableState.GetExecutionInfo()
	executionInfo.CronSchedule = "@every 5s"
	executionInfo.ActiveClusterSelectionPolicy = &types.ActiveClusterSelectionPolicy{
		ClusterAttribute: &types.ClusterAttribute{
			Scope: "region",
			Name:  "us-west",
		},
	}
	startEvent, err := mutableState.GetStartEvent(context.Background())
	s.NoError(err)
	startEvent.WorkflowExecutionStartedEventAttributes.FirstDecisionTaskBackoffSeconds = common.Int32Ptr(5)

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.RecordWorkflowStartedTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, startEvent.ID, startEvent.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)
	if s.mockShard.GetConfig().EnableRecordWorkflowExecutionUninitialized(s.domainName) {
		s.mockVisibilityMgr.On(
			"RecordWorkflowExecutionUninitialized",
			mock.Anything,
			createRecordWorkflowExecutionUninitializedRequest(transferTask, mutableState, s.mockShard.GetTimeSource().Now(), 1234),
		).Once().Return(nil)
	}
	s.mockVisibilityMgr.On(
		"RecordWorkflowExecutionStarted",
		mock.Anything,
		createRecordWorkflowExecutionStartedRequest(
			s.T(),
			s.domainName, startEvent, transferTask, mutableState, 2, s.mockShard.GetTimeSource().Now(),
			false),
	).Return(nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessRecordWorkflowStartedTaskWithContextHeader() {
	// switch on context header in viz
	s.mockShard.GetConfig().EnableContextHeaderInVisibility = func(domain string) bool {
		return true
	}
	s.mockShard.GetConfig().ValidSearchAttributes = func(opts ...dc.FilterOption) map[string]interface{} {
		return map[string]interface{}{
			"Header_context_key": struct{}{},
		}
	}

	workflowExecution, mutableState, err := test.StartWorkflow(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	executionInfo := mutableState.GetExecutionInfo()
	executionInfo.CronSchedule = "@every 5s"
	startEvent, err := mutableState.GetStartEvent(context.Background())
	s.NoError(err)
	startEvent.WorkflowExecutionStartedEventAttributes.FirstDecisionTaskBackoffSeconds = common.Int32Ptr(5)

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.RecordWorkflowStartedTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, startEvent.ID, startEvent.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)
	if s.mockShard.GetConfig().EnableRecordWorkflowExecutionUninitialized(s.domainName) {
		s.mockVisibilityMgr.On(
			"RecordWorkflowExecutionUninitialized",
			mock.Anything,
			createRecordWorkflowExecutionUninitializedRequest(transferTask, mutableState, s.mockShard.GetTimeSource().Now(), 1234),
		).Once().Return(nil)
	}
	s.mockVisibilityMgr.On(
		"RecordWorkflowExecutionStarted",
		mock.Anything,
		createRecordWorkflowExecutionStartedRequest(
			s.T(),
			s.domainName, startEvent, transferTask, mutableState, 2, s.mockShard.GetTimeSource().Now(),
			true),
	).Return(nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessUpsertWorkflowSearchAttributesTask() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)
	executionInfo := mutableState.GetExecutionInfo()
	executionInfo.ActiveClusterSelectionPolicy = &types.ActiveClusterSelectionPolicy{
		ClusterAttribute: &types.ClusterAttribute{
			Scope: "region",
			Name:  "us-west",
		},
	}
	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.UpsertWorkflowSearchAttributesTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, decisionCompletionID, mutableState.GetCurrentVersion())
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)
	startEvent, err := mutableState.GetStartEvent(context.Background())
	s.NoError(err)
	s.mockVisibilityMgr.On(
		"UpsertWorkflowExecution",
		mock.Anything,
		createUpsertWorkflowSearchAttributesRequest(
			s.T(),
			s.domainName, startEvent, transferTask, mutableState, 2, s.mockShard.GetTimeSource().Now(),
			false),
	).Return(nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessUpsertWorkflowSearchAttributesTaskWithContextHeader() {
	// switch on context header in viz
	s.mockShard.GetConfig().EnableContextHeaderInVisibility = func(domain string) bool {
		return true
	}
	s.mockShard.GetConfig().ValidSearchAttributes = func(opts ...dc.FilterOption) map[string]interface{} {
		return map[string]interface{}{
			"Header_context_key": struct{}{},
		}
	}

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.UpsertWorkflowSearchAttributesTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, decisionCompletionID, mutableState.GetCurrentVersion())
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)
	startEvent, err := mutableState.GetStartEvent(context.Background())
	s.NoError(err)
	s.mockVisibilityMgr.On(
		"UpsertWorkflowExecution",
		mock.Anything,
		createUpsertWorkflowSearchAttributesRequest(
			s.T(),
			s.domainName, startEvent, transferTask, mutableState, 2, s.mockShard.GetTimeSource().Now(),
			true),
	).Return(nil).Once()

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessAcquireSemaphore_Pending() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	event, _, err := mutableState.AddSemaphoreAcquireInitiatedEvent(decisionCompletionID, &types.AcquireSemaphoreDecisionAttributes{SemaphoreName: "some random semaphore", WaitTimeoutSeconds: common.Int32Ptr(30)})
	s.NoError(err)
	nextEventID := event.ID

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.AcquireSemaphoreTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		InitiatedID: event.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.fetchHistoryDuration))
	s.mockNDCHistoryResender.EXPECT().SendSingleWorkflowHistory(
		s.clusterName,
		transferTask.GetDomainID(),
		transferTask.GetWorkflowID(),
		transferTask.GetRunID(),
		common.Int64Ptr(nextEventID),
		common.Int64Ptr(s.version),
		nil,
		nil,
	).Return(nil).Times(1)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.True(isRedispatchErr(err))

	s.mockShard.SetCurrentTime(s.clusterName, now.Add(s.discardDuration))
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.NoError(err)
	s.Require().Len(s.mockDLQWriter.calls, 1)
	s.Equal(s.domainID, s.mockDLQWriter.calls[0].DomainID)
}

func (s *transferStandbyTaskExecutorSuite) TestProcessAcquireSemaphore_Success() {

	workflowExecution, mutableState, decisionCompletionID, err := test.SetupWorkflowWithCompletedDecision(s.T(), s.mockShard, s.domainID)
	s.NoError(err)

	initiatedEvent, _, err := mutableState.AddSemaphoreAcquireInitiatedEvent(decisionCompletionID, &types.AcquireSemaphoreDecisionAttributes{SemaphoreName: "some random semaphore", WaitTimeoutSeconds: common.Int32Ptr(30)})
	s.NoError(err)
	event, err := mutableState.AddSemaphoreAcquiredEvent(initiatedEvent.ID, 3)
	s.NoError(err)
	mutableState.FlushBufferedEvents()

	now := time.Now()
	transferTask := s.newTransferTaskFromInfo(&persistence.AcquireSemaphoreTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: workflowExecution.GetWorkflowID(),
			RunID:      workflowExecution.GetRunID(),
		},
		TaskData: persistence.TaskData{
			Version:             s.version,
			VisibilityTimestamp: now,
			TaskID:              int64(59),
		},
		InitiatedID: initiatedEvent.ID,
	})

	persistenceMutableState, err := test.CreatePersistenceMutableState(s.T(), mutableState, event.ID, event.Version)
	s.NoError(err)
	s.mockExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)

	s.mockShard.SetCurrentTime(s.clusterName, now)
	_, err = s.transferStandbyTaskExecutor.Execute(transferTask)
	s.Nil(err)
}

// Tests that a standby completes a release task without calling Matching or loading the workflow.
func (s *transferStandbyTaskExecutorSuite) TestProcessReleaseSemaphore() {
	transferTask := s.newTransferTaskFromInfo(&persistence.ReleaseSemaphoreTask{
		WorkflowIdentifier: persistence.WorkflowIdentifier{
			DomainID:   s.domainID,
			WorkflowID: "wid",
			RunID:      "rid",
		},
		TaskData: persistence.TaskData{
			Version: s.version,
			TaskID:  int64(59),
		},
		InitiatedID:   7,
		SemaphoreName: "some random semaphore",
	})

	_, err := s.transferStandbyTaskExecutor.Execute(transferTask)
	s.NoError(err)
}

func (s *transferStandbyTaskExecutorSuite) newTransferTaskFromInfo(
	task persistence.Task,
) Task {
	return NewHistoryTask(s.mockShard, task, QueueTypeStandbyTransfer, s.logger, nil, nil, nil, nil, nil)
}

func TestProcessCloseExecution_StandbyChildCompletionWait(t *testing.T) {
	parentInfo := &types.ParentExecutionInfo{
		DomainUUID:  constants.TestDomainID,
		Domain:      constants.TestDomainName,
		Execution:   &types.WorkflowExecution{WorkflowID: "parent-workflow-id", RunID: "parent-run-id"},
		InitiatedID: 5,
	}
	otherDomainParentInfo := &types.ParentExecutionInfo{
		DomainUUID:  "parent-domain-id",
		Domain:      "parent-domain",
		Execution:   parentInfo.Execution,
		InitiatedID: parentInfo.InitiatedID,
	}
	tests := []struct {
		name                 string
		flagEnabled          bool
		parent               *types.ParentExecutionInfo
		continuedAsNew       bool
		recordWorkflowClosed bool
		skipVisibility       bool
		// the result of the domain cache for the domain of otherDomainParentInfo
		parentDomainEntry *cache.DomainCacheEntry
		parentDomainErr   error
		// nil when the task does not read the parent
		parentHistoryLength *int64
		wantRedispatch      bool
	}{
		{
			name:            "parent domain is not on this cluster",
			flagEnabled:     true,
			parent:          otherDomainParentInfo,
			parentDomainErr: &types.EntityNotExistsError{},
		},
		{
			name:        "parent domain is local",
			flagEnabled: true,
			parent:      otherDomainParentInfo,
			parentDomainEntry: cache.NewLocalDomainCacheEntryForTest(
				&persistence.DomainInfo{ID: "parent-domain-id", Name: "parent-domain"},
				&persistence.DomainConfig{Retention: 1},
				cluster.TestAlternativeClusterName,
			),
		},
		{
			name:   "flag disabled",
			parent: parentInfo,
		},
		{
			name:        "run without parent",
			flagEnabled: true,
		},
		{
			name:           "run continued as new",
			flagEnabled:    true,
			parent:         parentInfo,
			continuedAsNew: true,
		},
		{
			name:                 "record workflow closed task",
			flagEnabled:          true,
			parent:               parentInfo,
			recordWorkflowClosed: true,
		},
		{
			name:                "parent has the completion",
			flagEnabled:         true,
			parent:              parentInfo,
			parentHistoryLength: common.Int64Ptr(10),
		},
		{
			name:                "parent does not have the completion",
			flagEnabled:         true,
			parent:              parentInfo,
			parentHistoryLength: common.Int64Ptr(4),
			wantRedispatch:      true,
		},
		{
			name:           "skip visibility and flag disabled",
			parent:         parentInfo,
			skipVisibility: true,
		},
		{
			name:                "skip visibility and parent has the completion",
			flagEnabled:         true,
			parent:              parentInfo,
			skipVisibility:      true,
			parentHistoryLength: common.Int64Ptr(10),
		},
		{
			name:                "skip visibility and parent does not have the completion",
			flagEnabled:         true,
			parent:              parentInfo,
			skipVisibility:      true,
			parentHistoryLength: common.Int64Ptr(4),
			wantRedispatch:      true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			testConfig := config.NewForTest()
			testConfig.EnableStandbyChildCompletionWait = func(string) bool { return tc.flagEnabled }
			mockShard := shard.NewTestContext(t, ctrl, &persistence.ShardInfo{RangeID: 1}, testConfig)
			defer mockShard.Finish(t)
			mockShard.SetEventsCache(events.NewCache(
				mockShard.GetShardID(),
				mockShard.GetHistoryManager(),
				mockShard.GetConfig(),
				mockShard.GetLogger(),
				mockShard.GetMetricsClient(),
				mockShard.GetDomainCache(),
			))
			mockShard.Resource.DomainCache.EXPECT().GetDomainByID(constants.TestDomainID).Return(constants.TestGlobalDomainEntry, nil).AnyTimes()
			mockShard.Resource.DomainCache.EXPECT().GetDomainName(constants.TestDomainID).Return(constants.TestDomainName, nil).AnyTimes()
			mockShard.Resource.DomainCache.EXPECT().GetDomain(constants.TestDomainName).Return(constants.TestGlobalDomainEntry, nil).AnyTimes()
			mockShard.Resource.DomainCache.EXPECT().GetDomainID(constants.TestDomainName).Return(constants.TestDomainID, nil).AnyTimes()
			mockShard.Resource.ActiveClusterMgr.EXPECT().GetActiveClusterInfoByWorkflow(gomock.Any(), constants.TestDomainID, gomock.Any(), gomock.Any()).Return(&types.ActiveClusterInfo{
				ActiveClusterName: constants.TestGlobalDomainEntry.GetReplicationConfig().ActiveClusterName,
				FailoverVersion:   constants.TestGlobalDomainEntry.GetFailoverVersion(),
			}, nil).AnyTimes()
			if tc.parentDomainEntry != nil || tc.parentDomainErr != nil {
				mockShard.Resource.DomainCache.EXPECT().GetDomainByID("parent-domain-id").Return(tc.parentDomainEntry, tc.parentDomainErr).AnyTimes()
			}

			// the child closes on the standby cluster
			version := constants.TestGlobalDomainEntry.GetFailoverVersion()
			workflowExecution := types.WorkflowExecution{WorkflowID: constants.TestWorkflowID, RunID: constants.TestRunID}
			mutableState := execution.NewMutableStateBuilderWithVersionHistoriesWithEventV2(
				mockShard,
				mockShard.GetLogger(),
				version,
				workflowExecution.GetRunID(),
				constants.TestGlobalDomainEntry,
			)
			test.AddWorkflowExecutionStartedEventWithParent(mutableState, workflowExecution, "child-type", "child-tasklist", nil, 100, 10, tc.parent, "identity", nil)
			di := test.AddDecisionTaskScheduledEvent(mutableState)
			event := test.AddDecisionTaskStartedEvent(mutableState, di.ScheduleID, "child-tasklist", "identity")
			di.StartedID = event.ID
			event = test.AddDecisionTaskCompletedEvent(mutableState, di.ScheduleID, di.StartedID, nil, "identity")
			closeEvent := test.AddCompleteWorkflowEvent(mutableState, event.ID, nil)
			if tc.continuedAsNew {
				mutableState.GetExecutionInfo().CloseStatus = persistence.WorkflowCloseStatusContinuedAsNew
			}
			persistenceMutableState, err := test.CreatePersistenceMutableState(t, mutableState, closeEvent.ID, closeEvent.Version)
			require.NoError(t, err)

			// with SkipVisibility and the flag disabled, the task has no work and does not load the workflow
			if !tc.skipVisibility || tc.flagEnabled {
				mockShard.Resource.ExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.Anything).Return(&persistence.GetWorkflowExecutionResponse{State: persistenceMutableState}, nil)
			}
			if !tc.skipVisibility {
				mockShard.Resource.VisibilityMgr.On("RecordWorkflowExecutionClosed", mock.Anything, mock.Anything).Return(nil).Once()
				mockShard.Resource.ArchivalMetadata.On("GetVisibilityConfig").Return(archiver.NewDisabledArchvialConfig())
			}
			if tc.parentHistoryLength != nil {
				mockShard.Resource.HistoryClient.EXPECT().
					DescribeWorkflowExecution(gomock.Any(), &types.HistoryDescribeWorkflowExecutionRequest{
						DomainUUID: constants.TestDomainID,
						Request: &types.DescribeWorkflowExecutionRequest{
							Domain:    constants.TestDomainName,
							Execution: parentInfo.Execution,
						},
					}).
					Return(&types.DescribeWorkflowExecutionResponse{
						WorkflowExecutionInfo: &types.WorkflowExecutionInfo{HistoryLength: *tc.parentHistoryLength},
					}, nil)
			}

			executor := NewTransferStandbyTaskExecutor(
				mockShard,
				warchiver.NewMockClient(ctrl),
				execution.NewCache(mockShard),
				ndc.NewMockHistoryResender(ctrl),
				mockShard.GetLogger(),
				cluster.TestAlternativeClusterName,
				testConfig,
				&mockDLQWriter{},
			).(*transferStandbyTaskExecutor)
			now := time.Now()
			mockShard.SetCurrentTime(cluster.TestAlternativeClusterName, now)

			workflowIdentifier := persistence.WorkflowIdentifier{
				DomainID:   constants.TestDomainID,
				WorkflowID: workflowExecution.GetWorkflowID(),
				RunID:      workflowExecution.GetRunID(),
			}
			taskData := persistence.TaskData{
				Version:             version,
				VisibilityTimestamp: now,
				TaskID:              int64(59),
			}
			var taskInfo persistence.Task = &persistence.CloseExecutionTask{WorkflowIdentifier: workflowIdentifier, TaskData: taskData, SkipVisibility: tc.skipVisibility}
			if tc.recordWorkflowClosed {
				taskInfo = &persistence.RecordWorkflowClosedTask{WorkflowIdentifier: workflowIdentifier, TaskData: taskData}
			}

			_, err = executor.Execute(NewHistoryTask(mockShard, taskInfo, QueueTypeStandbyTransfer, mockShard.GetLogger(), nil, nil, nil, nil, nil))
			if tc.skipVisibility {
				// the visibility queue records the workflow close
				mockShard.Resource.VisibilityMgr.AssertNotCalled(t, "RecordWorkflowExecutionClosed", mock.Anything, mock.Anything)
			}
			if tc.wantRedispatch {
				require.True(t, isRedispatchErr(err), "got %v", err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestParentHasChildCompletion(t *testing.T) {
	info := &childCompletionInfo{
		parentDomainID:   constants.TestDomainID,
		parentWorkflowID: "parent-workflow-id",
		parentRunID:      "parent-run-id",
		initiatedID:      5,
		childWorkflowID:  "child-workflow-id",
		childRunID:       "child-run-id",
		childFirstRunID:  "child-first-run-id",
	}
	runningParent := func(historyLength int64, children ...*types.PendingChildExecutionInfo) *types.DescribeWorkflowExecutionResponse {
		return &types.DescribeWorkflowExecutionResponse{
			WorkflowExecutionInfo: &types.WorkflowExecutionInfo{HistoryLength: historyLength},
			PendingChildren:       children,
		}
	}
	pendingChild := func(initiatedID int64, workflowID, runID string) *types.PendingChildExecutionInfo {
		return &types.PendingChildExecutionInfo{InitiatedID: initiatedID, WorkflowID: workflowID, RunID: runID}
	}

	tests := []struct {
		name            string
		resp            *types.DescribeWorkflowExecutionResponse
		err             error
		retentionPassed bool
		want            bool
		wantErr         bool
	}{
		{
			name: "parent is not on this cluster yet",
			err:  &types.EntityNotExistsError{},
			want: false,
		},
		{
			name:            "parent is not found after the parent retention",
			err:             &types.EntityNotExistsError{},
			retentionPassed: true,
			want:            true,
		},
		{
			name:    "describe fails",
			err:     &types.InternalServiceError{},
			wantErr: true,
		},
		{
			name: "parent is closed",
			resp: &types.DescribeWorkflowExecutionResponse{
				WorkflowExecutionInfo: &types.WorkflowExecutionInfo{
					HistoryLength: 10,
					CloseStatus:   types.WorkflowExecutionCloseStatusCompleted.Ptr(),
				},
			},
			want: true,
		},
		{
			name: "parent does not have the initiated event yet",
			resp: runningParent(4),
			want: false,
		},
		{
			name: "parent does not have the started event yet",
			resp: runningParent(5, pendingChild(5, "child-workflow-id", "")),
			want: false,
		},
		{
			name: "pending child is this run",
			resp: runningParent(8, pendingChild(5, "child-workflow-id", "child-run-id")),
			want: false,
		},
		{
			name: "pending child is the first run of this chain",
			resp: runningParent(8, pendingChild(5, "child-workflow-id", "child-first-run-id")),
			want: false,
		},
		{
			name: "parent has the completion",
			resp: runningParent(10),
			want: true,
		},
		{
			name: "pending child is another chain",
			resp: runningParent(8, pendingChild(5, "child-workflow-id", "other-run-id")),
			want: true,
		},
		{
			name: "pending child has another workflow ID",
			resp: runningParent(8, pendingChild(5, "other-workflow-id", "")),
			want: true,
		},
		{
			name: "pending child has another initiated ID",
			resp: runningParent(8, pendingChild(6, "child-workflow-id", "")),
			want: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockShard := shard.NewTestContext(t, ctrl, &persistence.ShardInfo{}, config.NewForTest())
			mockShard.Resource.DomainCache.EXPECT().GetDomainName(constants.TestDomainID).Return(constants.TestDomainName, nil)
			mockShard.Resource.HistoryClient.EXPECT().
				DescribeWorkflowExecution(gomock.Any(), &types.HistoryDescribeWorkflowExecutionRequest{
					DomainUUID: constants.TestDomainID,
					Request: &types.DescribeWorkflowExecutionRequest{
						Domain:    constants.TestDomainName,
						Execution: &types.WorkflowExecution{WorkflowID: "parent-workflow-id", RunID: "parent-run-id"},
					},
				}).
				Return(tc.resp, tc.err)
			executor := &transferStandbyTaskExecutor{
				transferTaskExecutorBase: &transferTaskExecutorBase{shard: mockShard, logger: mockShard.GetLogger()},
				historyClient:            mockShard.Resource.HistoryClient,
			}
			caseInfo := *info
			caseInfo.parentRetention = time.Hour
			caseInfo.childStartTime = time.Now()
			if tc.retentionPassed {
				caseInfo.childStartTime = time.Now().Add(-2 * time.Hour)
			}
			if tc.err != nil {
				// the run is the first run of its chain, TestParentMayAlreadyBeDeleted covers the other runs
				caseInfo.childFirstRunID = caseInfo.childRunID
			}

			got, err := executor.parentHasChildCompletion(context.Background(), &caseInfo)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestWaitForChildCompletion(t *testing.T) {
	errPostAction := errors.New("post action")
	tests := []struct {
		name           string
		postActionInfo interface{}
		resp           *types.DescribeWorkflowExecutionResponse
		describeErr    error
		wantErr        error
	}{
		{
			name: "no child completion to wait for",
		},
		{
			name:           "parent has the completion",
			postActionInfo: &childCompletionInfo{parentDomainID: constants.TestDomainID, initiatedID: 5},
			resp: &types.DescribeWorkflowExecutionResponse{
				WorkflowExecutionInfo: &types.WorkflowExecutionInfo{HistoryLength: 10},
			},
		},
		{
			name:           "parent does not have the completion",
			postActionInfo: &childCompletionInfo{parentDomainID: constants.TestDomainID, initiatedID: 5},
			resp: &types.DescribeWorkflowExecutionResponse{
				WorkflowExecutionInfo: &types.WorkflowExecutionInfo{HistoryLength: 4},
			},
			wantErr: errPostAction,
		},
		{
			name:           "describe fails",
			postActionInfo: &childCompletionInfo{parentDomainID: constants.TestDomainID, initiatedID: 5},
			describeErr:    &types.InternalServiceError{Message: "describe"},
			wantErr:        errPostAction,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockShard := shard.NewTestContext(t, ctrl, &persistence.ShardInfo{}, config.NewForTest())
			if tc.postActionInfo != nil {
				mockShard.Resource.DomainCache.EXPECT().GetDomainName(constants.TestDomainID).Return(constants.TestDomainName, nil)
				mockShard.Resource.HistoryClient.EXPECT().DescribeWorkflowExecution(gomock.Any(), gomock.Any()).Return(tc.resp, tc.describeErr)
			}
			executor := &transferStandbyTaskExecutor{
				transferTaskExecutorBase: &transferTaskExecutorBase{shard: mockShard},
				historyClient:            mockShard.Resource.HistoryClient,
			}
			postAction := executor.waitForChildCompletion(func(context.Context, persistence.Task, interface{}, log.Logger) error {
				return errPostAction
			})

			err := postAction(context.Background(), &persistence.CloseExecutionTask{}, tc.postActionInfo, mockShard.GetLogger())
			require.Equal(t, tc.wantErr, err)
		})
	}
}

func TestParentMayAlreadyBeDeleted(t *testing.T) {
	now := time.Now()
	tests := []struct {
		name           string
		childFirstRun  string
		childStartTime time.Time
		// the parent retention is one hour, the child retention is two hours when this is zero
		childRetention time.Duration
		// nil when the task does not read the first run
		firstRunStartTime *time.Time
		firstRunErr       error
		want              bool
		wantErr           bool
	}{
		{
			name:           "first run within the parent retention",
			childFirstRun:  "child-run-id",
			childStartTime: now.Add(-30 * time.Minute),
			want:           false,
		},
		{
			name:           "first run after the parent retention",
			childFirstRun:  "child-run-id",
			childStartTime: now.Add(-2 * time.Hour),
			want:           true,
		},
		{
			name:           "run without the first run ID uses its own start time",
			childStartTime: now.Add(-2 * time.Hour),
			want:           true,
		},
		{
			name:              "chain started within the parent retention",
			childFirstRun:     "child-first-run-id",
			childStartTime:    now,
			firstRunStartTime: common.TimePtr(now.Add(-30 * time.Minute)),
			want:              false,
		},
		{
			name:              "chain started before the parent retention",
			childFirstRun:     "child-first-run-id",
			childStartTime:    now,
			firstRunStartTime: common.TimePtr(now.Add(-2 * time.Hour)),
			want:              true,
		},
		{
			name:           "first run is deleted by a child retention longer than the parent retention",
			childFirstRun:  "child-first-run-id",
			childStartTime: now,
			firstRunErr:    &types.EntityNotExistsError{},
			want:           true,
		},
		{
			name:           "first run is deleted by a child retention shorter than the parent retention",
			childFirstRun:  "child-first-run-id",
			childStartTime: now,
			childRetention: 30 * time.Minute,
			firstRunErr:    &types.EntityNotExistsError{},
			want:           false,
		},
		{
			name:           "first run is deleted and this run started before the parent retention",
			childFirstRun:  "child-first-run-id",
			childStartTime: now.Add(-2 * time.Hour),
			childRetention: 30 * time.Minute,
			firstRunErr:    &types.EntityNotExistsError{},
			want:           true,
		},
		{
			name:           "first run read fails",
			childFirstRun:  "child-first-run-id",
			childStartTime: now,
			firstRunErr:    &types.InternalServiceError{},
			wantErr:        true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockShard := shard.NewTestContext(t, ctrl, &persistence.ShardInfo{RangeID: 1}, config.NewForTest())
			if tc.firstRunStartTime != nil || tc.firstRunErr != nil {
				var resp *persistence.GetWorkflowExecutionResponse
				if tc.firstRunStartTime != nil {
					resp = &persistence.GetWorkflowExecutionResponse{State: &persistence.WorkflowMutableState{
						ExecutionInfo: &persistence.WorkflowExecutionInfo{StartTimestamp: *tc.firstRunStartTime},
					}}
				}
				mockShard.Resource.ExecutionMgr.On("GetWorkflowExecution", mock.Anything, mock.MatchedBy(func(req *persistence.GetWorkflowExecutionRequest) bool {
					return req.DomainID == constants.TestDomainID &&
						req.Execution.WorkflowID == "child-workflow-id" &&
						req.Execution.RunID == "child-first-run-id"
				})).Return(resp, tc.firstRunErr).Once()
			}
			executor := &transferStandbyTaskExecutor{
				transferTaskExecutorBase: &transferTaskExecutorBase{shard: mockShard},
			}
			childRetention := tc.childRetention
			if childRetention == 0 {
				childRetention = 2 * time.Hour
			}

			got, err := executor.parentMayAlreadyBeDeleted(context.Background(), &childCompletionInfo{
				childWorkflowID: "child-workflow-id",
				childRunID:      "child-run-id",
				childFirstRunID: tc.childFirstRun,
				childDomainID:   constants.TestDomainID,
				childDomainName: constants.TestDomainName,
				childStartTime:  tc.childStartTime,
				childRetention:  childRetention,
				parentRetention: time.Hour,
			})
			mockShard.Resource.ExecutionMgr.AssertExpectations(t)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestGetParentRetention(t *testing.T) {
	parentDomainInfo := &persistence.DomainInfo{ID: "parent-domain-id", Name: "parent-domain"}
	globalParentDomain := func(clusters ...string) *cache.DomainCacheEntry {
		replicationConfig := &persistence.DomainReplicationConfig{ActiveClusterName: clusters[0]}
		for _, clusterName := range clusters {
			replicationConfig.Clusters = append(replicationConfig.Clusters, &persistence.ClusterReplicationConfig{ClusterName: clusterName})
		}
		return cache.NewGlobalDomainCacheEntryForTest(parentDomainInfo, &persistence.DomainConfig{Retention: 3}, replicationConfig, constants.TestVersion)
	}

	tests := []struct {
		name                        string
		domainEntry                 *cache.DomainCacheEntry
		domainErr                   error
		want                        time.Duration
		wantParentCanExistInCluster bool
		wantErr                     bool
	}{
		{
			name:      "parent domain is not on this cluster",
			domainErr: &types.EntityNotExistsError{},
		},
		{
			name:      "domain cache fails",
			domainErr: &types.InternalServiceError{},
			wantErr:   true,
		},
		{
			name:        "parent domain is local",
			domainEntry: cache.NewLocalDomainCacheEntryForTest(parentDomainInfo, &persistence.DomainConfig{Retention: 3}, cluster.TestCurrentClusterName),
		},
		{
			name:        "parent domain is not replicated to this cluster",
			domainEntry: globalParentDomain(cluster.TestAlternativeClusterName),
		},
		{
			name:                        "parent domain is replicated to this cluster",
			domainEntry:                 globalParentDomain(cluster.TestAlternativeClusterName, cluster.TestCurrentClusterName),
			want:                        3 * 24 * time.Hour,
			wantParentCanExistInCluster: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockShard := shard.NewTestContext(t, ctrl, &persistence.ShardInfo{}, config.NewForTest())
			mockShard.Resource.DomainCache.EXPECT().GetDomainByID("parent-domain-id").Return(tc.domainEntry, tc.domainErr)
			executor := &transferStandbyTaskExecutor{
				transferTaskExecutorBase: &transferTaskExecutorBase{shard: mockShard},
			}

			got, parentCanExistInCluster, err := executor.getParentRetention(&persistence.WorkflowExecutionInfo{
				ParentDomainID:   "parent-domain-id",
				ParentWorkflowID: "parent-workflow-id",
			})
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantParentCanExistInCluster, parentCanExistInCluster)
			require.Equal(t, tc.want, got)
		})
	}
}
