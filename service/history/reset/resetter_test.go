// Copyright (c) 2020 Uber Technologies, Inc.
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

package reset

import (
	"context"
	"testing"
	"time"

	"github.com/pborman/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/collection"
	commonconstants "github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/definition"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/testlogger"
	"github.com/uber/cadence/common/mocks"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/constants"
	"github.com/uber/cadence/service/history/events"
	"github.com/uber/cadence/service/history/execution"
	"github.com/uber/cadence/service/history/shard"
)

type (
	workflowResetterSuite struct {
		suite.Suite
		*require.Assertions

		controller         *gomock.Controller
		mockShard          *shard.TestContext
		mockStateRebuilder *execution.MockStateRebuilder

		mockHistoryV2Mgr *mocks.HistoryV2Manager

		logger       log.Logger
		domainID     string
		workflowID   string
		baseRunID    string
		currentRunID string
		resetRunID   string

		workflowResetter *workflowResetterImpl
	}
)

func TestWorkflowResetterSuite(t *testing.T) {
	s := new(workflowResetterSuite)
	suite.Run(t, s)
}

func (s *workflowResetterSuite) SetupSuite() {
}

func (s *workflowResetterSuite) TearDownSuite() {
}

func (s *workflowResetterSuite) SetupTest() {
	s.Assertions = require.New(s.T())

	s.logger = testlogger.New(s.Suite.T())
	s.controller = gomock.NewController(s.T())
	s.mockStateRebuilder = execution.NewMockStateRebuilder(s.controller)

	s.mockShard = shard.NewTestContext(
		s.T(),
		s.controller,
		&persistence.ShardInfo{
			ShardID:          0,
			RangeID:          1,
			TransferAckLevel: 0,
		},
		config.NewForTest(),
	)
	s.mockHistoryV2Mgr = s.mockShard.Resource.HistoryMgr

	s.workflowResetter = NewWorkflowResetter(
		s.mockShard,
		execution.NewCache(s.mockShard),
		s.logger,
	).(*workflowResetterImpl)
	s.workflowResetter.newStateRebuilder = func() execution.StateRebuilder {
		return s.mockStateRebuilder
	}

	s.domainID = constants.TestDomainID
	s.workflowID = "some random workflow ID"
	s.baseRunID = uuid.New()
	s.currentRunID = uuid.New()
	s.resetRunID = uuid.New()
}

func (s *workflowResetterSuite) TearDownTest() {
	s.controller.Finish()
	s.mockShard.Finish(s.T())
}

func (s *workflowResetterSuite) TestPersistToDB_CurrentTerminated() {
	currentWorkflowTerminated := true

	currentWorkflow := execution.NewMockWorkflow(s.controller)
	currentReleaseCalled := false
	currentContext := execution.NewMockContext(s.controller)
	currentMutableState := execution.NewMockMutableState(s.controller)
	var currentReleaseFn execution.ReleaseFunc = func(error) { currentReleaseCalled = true }
	currentWorkflow.EXPECT().GetContext().Return(currentContext).AnyTimes()
	currentWorkflow.EXPECT().GetMutableState().Return(currentMutableState).AnyTimes()
	currentWorkflow.EXPECT().GetReleaseFn().Return(currentReleaseFn).AnyTimes()

	resetWorkflow := execution.NewMockWorkflow(s.controller)
	resetReleaseCalled := false
	resetContext := execution.NewMockContext(s.controller)
	resetMutableState := execution.NewMockMutableState(s.controller)
	var targetReleaseFn execution.ReleaseFunc = func(error) { resetReleaseCalled = true }
	resetWorkflow.EXPECT().GetContext().Return(resetContext).AnyTimes()
	resetWorkflow.EXPECT().GetMutableState().Return(resetMutableState).AnyTimes()
	resetWorkflow.EXPECT().GetReleaseFn().Return(targetReleaseFn).AnyTimes()

	currentContext.EXPECT().UpdateWorkflowExecutionWithNewAsActive(
		gomock.Any(),
		gomock.Any(),
		resetContext,
		resetMutableState,
	).Return(nil).Times(1)

	err := s.workflowResetter.persistToDB(context.Background(), currentWorkflowTerminated, currentWorkflow, resetWorkflow)
	s.NoError(err)
	// persistToDB function is not charged of releasing locks
	s.False(currentReleaseCalled)
	s.False(resetReleaseCalled)
}

func (s *workflowResetterSuite) TestPersistToDB_CurrentNotTerminated() {
	currentWorkflowTerminated := false
	currentLastWriteVersion := int64(1234)

	currentWorkflow := execution.NewMockWorkflow(s.controller)
	currentReleaseCalled := false
	currentContext := execution.NewMockContext(s.controller)
	currentMutableState := execution.NewMockMutableState(s.controller)
	var currentReleaseFn execution.ReleaseFunc = func(error) { currentReleaseCalled = true }
	currentWorkflow.EXPECT().GetContext().Return(currentContext).AnyTimes()
	currentWorkflow.EXPECT().GetMutableState().Return(currentMutableState).AnyTimes()
	currentWorkflow.EXPECT().GetReleaseFn().Return(currentReleaseFn).AnyTimes()

	currentMutableState.EXPECT().GetExecutionInfo().Return(&persistence.WorkflowExecutionInfo{
		RunID: s.currentRunID,
	}).AnyTimes()
	currentMutableState.EXPECT().GetLastWriteVersion().Return(currentLastWriteVersion, nil).AnyTimes()

	resetWorkflow := execution.NewMockWorkflow(s.controller)
	resetReleaseCalled := false
	resetContext := execution.NewMockContext(s.controller)
	resetMutableState := execution.NewMockMutableState(s.controller)
	var targetReleaseFn execution.ReleaseFunc = func(error) { resetReleaseCalled = true }
	resetWorkflow.EXPECT().GetContext().Return(resetContext).AnyTimes()
	resetWorkflow.EXPECT().GetMutableState().Return(resetMutableState).AnyTimes()
	resetWorkflow.EXPECT().GetReleaseFn().Return(targetReleaseFn).AnyTimes()

	resetSnapshot := &persistence.WorkflowSnapshot{}
	resetEventsSeq := []*persistence.WorkflowEvents{{
		DomainID:    s.domainID,
		WorkflowID:  s.workflowID,
		RunID:       s.resetRunID,
		BranchToken: []byte("some random reset branch token"),
		Events: []*types.HistoryEvent{{
			ID: 123,
		}},
	}}
	resetEvents := events.PersistedBlob{DataBlob: persistence.DataBlob{Data: make([]byte, 4321)}}
	resetMutableState.EXPECT().CloseTransactionAsSnapshot(
		gomock.Any(),
		execution.TransactionPolicyActive,
	).Return(resetSnapshot, resetEventsSeq, nil).Times(1)
	resetContext.EXPECT().PersistNonStartWorkflowBatchEvents(gomock.Any(), resetEventsSeq[0]).Return(resetEvents, nil).Times(1)
	resetContext.EXPECT().CreateWorkflowExecution(
		gomock.Any(),
		resetSnapshot,
		resetEvents,
		persistence.CreateWorkflowModeContinueAsNew,
		s.currentRunID,
		currentLastWriteVersion,
		persistence.CreateWorkflowRequestModeNew,
	).Return(nil).Times(1)

	err := s.workflowResetter.persistToDB(context.Background(), currentWorkflowTerminated, currentWorkflow, resetWorkflow)
	s.NoError(err)
	// persistToDB function is not charged of releasing locks
	s.False(currentReleaseCalled)
	s.False(resetReleaseCalled)
}

func (s *workflowResetterSuite) TestReplayResetWorkflow() {
	ctx := context.Background()
	baseBranchToken := []byte("some random base branch token")
	baseRebuildLastEventID := int64(1233)
	baseRebuildLastEventVersion := int64(12)
	baseNodeID := baseRebuildLastEventID + 1

	resetBranchToken := []byte("some random reset branch token")
	resetRequestID := uuid.New()
	resetHistorySize := int64(4411)
	resetMutableState := execution.NewMockMutableState(s.controller)
	domainName := uuid.New()
	s.mockShard.Resource.DomainCache.EXPECT().GetDomainName(gomock.Any()).Return(domainName, nil).AnyTimes()
	s.mockHistoryV2Mgr.On("ForkHistoryBranch", mock.Anything, &persistence.ForkHistoryBranchRequest{
		ForkBranchToken: baseBranchToken,
		ForkNodeID:      baseNodeID,
		Info:            persistence.BuildHistoryGarbageCleanupInfo(s.domainID, s.workflowID, s.resetRunID),
		ShardID:         common.IntPtr(s.mockShard.GetShardID()),
		DomainName:      domainName,
	}).Return(&persistence.ForkHistoryBranchResponse{NewBranchToken: resetBranchToken}, nil).Times(1)

	s.mockStateRebuilder.EXPECT().Rebuild(
		ctx,
		gomock.Any(),
		definition.NewWorkflowIdentifier(
			s.domainID,
			s.workflowID,
			s.baseRunID,
		),
		baseBranchToken,
		baseRebuildLastEventID,
		baseRebuildLastEventVersion,
		definition.NewWorkflowIdentifier(
			s.domainID,
			s.workflowID,
			s.resetRunID,
		),
		gomock.Any(),
		resetRequestID,
	).DoAndReturn(func(ctx context.Context, now time.Time, baseWorkflowIdentifier definition.WorkflowIdentifier, baseBranchToken []byte, baseRebuildLastEventID int64, baseRebuildLastEventVersion int64, targetWorkflowIdentifier definition.WorkflowIdentifier, targetBranchFn func() ([]byte, error), requestID string) (execution.MutableState, int64, error) {
		targetBranchToken, err := targetBranchFn()
		s.NoError(err)
		s.Equal(resetBranchToken, targetBranchToken)

		return resetMutableState, resetHistorySize, nil
	}).Times(1)

	resetWorkflow, err := s.workflowResetter.replayResetWorkflow(
		ctx,
		s.domainID,
		s.workflowID,
		s.baseRunID,
		baseBranchToken,
		baseRebuildLastEventID,
		baseRebuildLastEventVersion,
		s.resetRunID,
		resetRequestID,
	)
	s.NoError(err)
	s.Equal(resetHistorySize, resetWorkflow.GetContext().GetHistorySize())
	s.Equal(resetMutableState, resetWorkflow.GetMutableState())
}

func (s *workflowResetterSuite) TestFailInflightActivity() {
	now := time.Now().UTC()
	terminateReason := "some random termination reason"

	mutableState := execution.NewMockMutableState(s.controller)

	activity1 := &persistence.ActivityInfo{
		Version:         12,
		ScheduleID:      123,
		ScheduledTime:   now.Add(-10 * time.Second),
		StartedID:       124,
		Details:         []byte("some random activity 1 details"),
		StartedIdentity: "some random activity 1 started identity",
	}
	activity2 := &persistence.ActivityInfo{
		Version:         12,
		ScheduleID:      456,
		ScheduledTime:   now.Add(-10 * time.Second),
		StartedID:       commonconstants.EmptyEventID,
		TimerTaskStatus: execution.TimerTaskStatusCreatedScheduleToStart,
	}
	mutableState.EXPECT().GetPendingActivityInfos().Return(map[int64]*persistence.ActivityInfo{
		activity1.ScheduleID: activity1,
		activity2.ScheduleID: activity2,
	}).AnyTimes()

	mutableState.EXPECT().AddActivityTaskFailedEvent(
		activity1.ScheduleID,
		activity1.StartedID,
		&types.RespondActivityTaskFailedRequest{
			Reason:   common.StringPtr(terminateReason),
			Details:  activity1.Details,
			Identity: activity1.StartedIdentity,
		},
	).Return(&types.HistoryEvent{}, nil).Times(1)

	mutableState.EXPECT().UpdateActivity(&persistence.ActivityInfo{
		Version:         activity2.Version,
		ScheduleID:      activity2.ScheduleID,
		ScheduledTime:   now,
		StartedID:       activity2.StartedID,
		TimerTaskStatus: execution.TimerTaskStatusNone,
	}).Return(nil).Times(1)

	err := s.workflowResetter.failInflightActivity(now, mutableState, terminateReason)
	s.NoError(err)
}

func (s *workflowResetterSuite) TestGenerateBranchToken() {
	baseBranchToken := []byte("some random base branch token")
	baseNodeID := int64(1234)

	resetBranchToken := []byte("some random reset branch token")
	domainName := uuid.New()
	s.mockShard.Resource.DomainCache.EXPECT().GetDomainName(gomock.Any()).Return(domainName, nil).AnyTimes()
	s.mockHistoryV2Mgr.On("ForkHistoryBranch", mock.Anything, &persistence.ForkHistoryBranchRequest{
		ForkBranchToken: baseBranchToken,
		ForkNodeID:      baseNodeID,
		Info:            persistence.BuildHistoryGarbageCleanupInfo(s.domainID, s.workflowID, s.resetRunID),
		ShardID:         common.IntPtr(s.mockShard.GetShardID()),
		DomainName:      domainName,
	}).Return(&persistence.ForkHistoryBranchResponse{NewBranchToken: resetBranchToken}, nil).Times(1)

	newBranchToken, err := s.workflowResetter.forkAndGenerateBranchToken(
		context.Background(), s.domainID, s.workflowID, baseBranchToken, baseNodeID, s.resetRunID,
	)
	s.NoError(err)
	s.Equal(resetBranchToken, newBranchToken)
}

func (s *workflowResetterSuite) TestTerminateWorkflow() {
	decision := &execution.DecisionInfo{
		Version:    123,
		ScheduleID: 1234,
		StartedID:  5678,
	}
	nextEventID := int64(666)
	terminateReason := "some random terminate reason"

	mutableState := execution.NewMockMutableState(s.controller)

	mutableState.EXPECT().GetNextEventID().Return(nextEventID).AnyTimes()
	mutableState.EXPECT().GetInFlightDecision().Return(decision, true).Times(1)
	mutableState.EXPECT().AddDecisionTaskFailedEvent(
		decision.ScheduleID,
		decision.StartedID,
		types.DecisionTaskFailedCauseForceCloseDecision,
		([]byte)(nil),
		execution.IdentityHistoryService,
		"",
		"",
		"",
		"",
		int64(0),
		"",
	).Return(&types.HistoryEvent{}, nil).Times(1)
	mutableState.EXPECT().FlushBufferedEvents().Return(nil).Times(1)
	mutableState.EXPECT().AddWorkflowExecutionTerminatedEvent(
		nextEventID,
		terminateReason,
		([]byte)(nil),
		execution.IdentityHistoryService,
	).Return(&types.HistoryEvent{}, nil).Times(1)

	err := s.workflowResetter.terminateWorkflow(mutableState, terminateReason)
	s.NoError(err)
}

func (s *workflowResetterSuite) TestReapplyContinueAsNewWorkflowEvents() {
	ctx := context.Background()
	baseFirstEventID := int64(124)
	baseNextEventID := int64(456)
	baseBranchToken := []byte("some random base branch token")

	newRunID := uuid.New()
	newFirstEventID := commonconstants.FirstEventID
	newNextEventID := int64(6)
	newBranchToken := []byte("some random new branch token")

	domainName := "test-domain"

	baseEvent1 := &types.HistoryEvent{
		ID:                                   124,
		EventType:                            types.EventTypeDecisionTaskScheduled.Ptr(),
		DecisionTaskScheduledEventAttributes: &types.DecisionTaskScheduledEventAttributes{},
	}
	baseEvent2 := &types.HistoryEvent{
		ID:                                 125,
		EventType:                          types.EventTypeDecisionTaskStarted.Ptr(),
		DecisionTaskStartedEventAttributes: &types.DecisionTaskStartedEventAttributes{},
	}
	baseEvent3 := &types.HistoryEvent{
		ID:                                   126,
		EventType:                            types.EventTypeDecisionTaskCompleted.Ptr(),
		DecisionTaskCompletedEventAttributes: &types.DecisionTaskCompletedEventAttributes{},
	}
	baseEvent4 := &types.HistoryEvent{
		ID:        127,
		EventType: types.EventTypeWorkflowExecutionContinuedAsNew.Ptr(),
		WorkflowExecutionContinuedAsNewEventAttributes: &types.WorkflowExecutionContinuedAsNewEventAttributes{
			NewExecutionRunID: newRunID,
		},
	}

	newEvent1 := &types.HistoryEvent{
		ID:                                      1,
		EventType:                               types.EventTypeWorkflowExecutionStarted.Ptr(),
		WorkflowExecutionStartedEventAttributes: &types.WorkflowExecutionStartedEventAttributes{},
	}
	newEvent2 := &types.HistoryEvent{
		ID:                                   2,
		EventType:                            types.EventTypeDecisionTaskScheduled.Ptr(),
		DecisionTaskScheduledEventAttributes: &types.DecisionTaskScheduledEventAttributes{},
	}
	newEvent3 := &types.HistoryEvent{
		ID:                                 3,
		EventType:                          types.EventTypeDecisionTaskStarted.Ptr(),
		DecisionTaskStartedEventAttributes: &types.DecisionTaskStartedEventAttributes{},
	}
	newEvent4 := &types.HistoryEvent{
		ID:                                   4,
		EventType:                            types.EventTypeDecisionTaskCompleted.Ptr(),
		DecisionTaskCompletedEventAttributes: &types.DecisionTaskCompletedEventAttributes{},
	}
	newEvent5 := &types.HistoryEvent{
		ID:                                     5,
		EventType:                              types.EventTypeWorkflowExecutionFailed.Ptr(),
		WorkflowExecutionFailedEventAttributes: &types.WorkflowExecutionFailedEventAttributes{},
	}

	baseEvents := []*types.HistoryEvent{baseEvent1, baseEvent2, baseEvent3, baseEvent4}
	s.mockHistoryV2Mgr.On("ReadHistoryBranchByBatch", mock.Anything, &persistence.ReadHistoryBranchRequest{
		BranchToken:   baseBranchToken,
		MinEventID:    baseFirstEventID,
		MaxEventID:    baseNextEventID,
		PageSize:      execution.NDCDefaultPageSize,
		NextPageToken: nil,
		ShardID:       common.IntPtr(s.mockShard.GetShardID()),
		DomainName:    domainName,
	}).Return(&persistence.ReadHistoryBranchByBatchResponse{
		History:       []*types.History{{Events: baseEvents}},
		NextPageToken: nil,
	}, nil).Once()

	newEvents := []*types.HistoryEvent{newEvent1, newEvent2, newEvent3, newEvent4, newEvent5}
	s.mockHistoryV2Mgr.On("ReadHistoryBranchByBatch", mock.Anything, &persistence.ReadHistoryBranchRequest{
		BranchToken:   newBranchToken,
		MinEventID:    newFirstEventID,
		MaxEventID:    newNextEventID,
		PageSize:      execution.NDCDefaultPageSize,
		NextPageToken: nil,
		ShardID:       common.IntPtr(s.mockShard.GetShardID()),
		DomainName:    domainName,
	}).Return(&persistence.ReadHistoryBranchByBatchResponse{
		History:       []*types.History{{Events: newEvents}},
		NextPageToken: nil,
	}, nil).Once()
	resetMutableState := execution.NewMockMutableState(s.controller)
	s.mockShard.Resource.DomainCache.EXPECT().GetDomainName(gomock.Any()).Return("test-domain", nil).AnyTimes()
	resetContext := execution.NewMockContext(s.controller)
	resetContext.EXPECT().Lock(gomock.Any()).Return(nil).AnyTimes()
	resetContext.EXPECT().Unlock().AnyTimes()
	resetContext.EXPECT().LoadWorkflowExecution(gomock.Any()).Return(resetMutableState, nil).AnyTimes()
	resetContext.EXPECT().ByteSize().Return(uint64(1)).AnyTimes()
	resetMutableState.EXPECT().GetExecutionInfo().Return(&persistence.WorkflowExecutionInfo{}).AnyTimes()
	resetMutableState.EXPECT().GetNextEventID().Return(newNextEventID).AnyTimes()
	resetMutableState.EXPECT().GetCurrentBranchToken().Return(newBranchToken, nil).AnyTimes()
	resetContextCacheKey := definition.NewWorkflowIdentifier(s.domainID, s.workflowID, newRunID)
	_, _ = s.workflowResetter.executionCache.PutIfNotExist(resetContextCacheKey, resetContext)

	// Use a distinct currentRunID (not newRunID) so the test exercises the
	// cache-based path for the continue-as-new run.
	currentRunID := uuid.New()
	currentNextEventID := int64(1)
	currentBranchToken := []byte("some random current branch token")

	err := s.workflowResetter.reapplyResetAndContinueAsNewWorkflowEvents(
		ctx,
		resetMutableState,
		s.domainID,
		s.workflowID,
		s.baseRunID,
		baseBranchToken,
		baseFirstEventID,
		baseNextEventID,
		currentRunID,
		currentNextEventID,
		currentBranchToken,
		resetSignalSource{},
	)
	s.NoError(err)
}

func (s *workflowResetterSuite) TestReapplyContinueAsNewWorkflowEvents_CurrentRunShortCircuit() {
	// Regression test: when the continue-as-new chain reaches the currentRunID,
	// reapplyResetAndContinueAsNewWorkflowEvents must NOT attempt to acquire the
	// execution-context lock for that run (the caller already holds it, and Go
	// mutexes are not reentrant — attempting to re-lock causes a deadlock that
	// times out after resetWorkflowTimeout with "context deadline exceeded").
	ctx := context.Background()
	baseFirstEventID := int64(124)
	baseNextEventID := int64(456)
	baseBranchToken := []byte("some random base branch token")

	// currentRunID is the run the base workflow continued as new into.
	currentRunID := uuid.New()
	currentNextEventID := int64(6)
	currentBranchToken := []byte("some random current branch token")

	domainName := "test-domain"

	baseEvent1 := &types.HistoryEvent{
		ID:                                   124,
		EventType:                            types.EventTypeDecisionTaskScheduled.Ptr(),
		DecisionTaskScheduledEventAttributes: &types.DecisionTaskScheduledEventAttributes{},
	}
	baseEvent2 := &types.HistoryEvent{
		ID:                                 125,
		EventType:                          types.EventTypeDecisionTaskStarted.Ptr(),
		DecisionTaskStartedEventAttributes: &types.DecisionTaskStartedEventAttributes{},
	}
	baseEvent3 := &types.HistoryEvent{
		ID:                                   126,
		EventType:                            types.EventTypeDecisionTaskCompleted.Ptr(),
		DecisionTaskCompletedEventAttributes: &types.DecisionTaskCompletedEventAttributes{},
	}
	baseEvent4 := &types.HistoryEvent{
		ID:        127,
		EventType: types.EventTypeWorkflowExecutionContinuedAsNew.Ptr(),
		WorkflowExecutionContinuedAsNewEventAttributes: &types.WorkflowExecutionContinuedAsNewEventAttributes{
			NewExecutionRunID: currentRunID, // base continued into the current run
		},
	}

	currentEvent1 := &types.HistoryEvent{
		ID:                                      1,
		EventType:                               types.EventTypeWorkflowExecutionStarted.Ptr(),
		WorkflowExecutionStartedEventAttributes: &types.WorkflowExecutionStartedEventAttributes{},
	}
	currentEvent2 := &types.HistoryEvent{
		ID:                                   2,
		EventType:                            types.EventTypeDecisionTaskScheduled.Ptr(),
		DecisionTaskScheduledEventAttributes: &types.DecisionTaskScheduledEventAttributes{},
	}
	currentEvent3 := &types.HistoryEvent{
		ID:                                 3,
		EventType:                          types.EventTypeDecisionTaskStarted.Ptr(),
		DecisionTaskStartedEventAttributes: &types.DecisionTaskStartedEventAttributes{},
	}
	currentEvent4 := &types.HistoryEvent{
		ID:                                   4,
		EventType:                            types.EventTypeDecisionTaskCompleted.Ptr(),
		DecisionTaskCompletedEventAttributes: &types.DecisionTaskCompletedEventAttributes{},
	}
	currentEvent5 := &types.HistoryEvent{
		ID:                                     5,
		EventType:                              types.EventTypeWorkflowExecutionFailed.Ptr(),
		WorkflowExecutionFailedEventAttributes: &types.WorkflowExecutionFailedEventAttributes{},
	}

	baseEvents := []*types.HistoryEvent{baseEvent1, baseEvent2, baseEvent3, baseEvent4}
	s.mockHistoryV2Mgr.On("ReadHistoryBranchByBatch", mock.Anything, &persistence.ReadHistoryBranchRequest{
		BranchToken:   baseBranchToken,
		MinEventID:    baseFirstEventID,
		MaxEventID:    baseNextEventID,
		PageSize:      execution.NDCDefaultPageSize,
		NextPageToken: nil,
		ShardID:       common.IntPtr(s.mockShard.GetShardID()),
		DomainName:    domainName,
	}).Return(&persistence.ReadHistoryBranchByBatchResponse{
		History:       []*types.History{{Events: baseEvents}},
		NextPageToken: nil,
	}, nil).Once()

	currentEvents := []*types.HistoryEvent{currentEvent1, currentEvent2, currentEvent3, currentEvent4, currentEvent5}
	s.mockHistoryV2Mgr.On("ReadHistoryBranchByBatch", mock.Anything, &persistence.ReadHistoryBranchRequest{
		BranchToken:   currentBranchToken,
		MinEventID:    commonconstants.FirstEventID,
		MaxEventID:    currentNextEventID,
		PageSize:      execution.NDCDefaultPageSize,
		NextPageToken: nil,
		ShardID:       common.IntPtr(s.mockShard.GetShardID()),
		DomainName:    domainName,
	}).Return(&persistence.ReadHistoryBranchByBatchResponse{
		History:       []*types.History{{Events: currentEvents}},
		NextPageToken: nil,
	}, nil).Once()

	resetMutableState := execution.NewMockMutableState(s.controller)
	s.mockShard.Resource.DomainCache.EXPECT().GetDomainName(gomock.Any()).Return(domainName, nil).AnyTimes()
	resetMutableState.EXPECT().GetExecutionInfo().Return(&persistence.WorkflowExecutionInfo{}).AnyTimes()

	// The currentRunID must NOT be put in the execution cache. The function should
	// use the provided currentNextEventID/currentBranchToken directly, bypassing
	// the cache lock that the caller already holds.
	err := s.workflowResetter.reapplyResetAndContinueAsNewWorkflowEvents(
		ctx,
		resetMutableState,
		s.domainID,
		s.workflowID,
		s.baseRunID,
		baseBranchToken,
		baseFirstEventID,
		baseNextEventID,
		currentRunID,
		currentNextEventID,
		currentBranchToken,
		resetSignalSource{},
	)
	s.NoError(err)
}

func (s *workflowResetterSuite) TestReapplyWorkflowEvents() {
	firstEventID := commonconstants.FirstEventID
	nextEventID := int64(6)
	branchToken := []byte("some random branch token")
	domainName := "test-domain"

	newRunID := uuid.New()
	event1 := &types.HistoryEvent{
		ID:                                      1,
		EventType:                               types.EventTypeWorkflowExecutionStarted.Ptr(),
		WorkflowExecutionStartedEventAttributes: &types.WorkflowExecutionStartedEventAttributes{},
	}
	event2 := &types.HistoryEvent{
		ID:                                   2,
		EventType:                            types.EventTypeDecisionTaskScheduled.Ptr(),
		DecisionTaskScheduledEventAttributes: &types.DecisionTaskScheduledEventAttributes{},
	}
	event3 := &types.HistoryEvent{
		ID:                                 3,
		EventType:                          types.EventTypeDecisionTaskStarted.Ptr(),
		DecisionTaskStartedEventAttributes: &types.DecisionTaskStartedEventAttributes{},
	}
	event4 := &types.HistoryEvent{
		ID:                                   4,
		EventType:                            types.EventTypeDecisionTaskCompleted.Ptr(),
		DecisionTaskCompletedEventAttributes: &types.DecisionTaskCompletedEventAttributes{},
	}
	event5 := &types.HistoryEvent{
		ID:        5,
		EventType: types.EventTypeWorkflowExecutionContinuedAsNew.Ptr(),
		WorkflowExecutionContinuedAsNewEventAttributes: &types.WorkflowExecutionContinuedAsNewEventAttributes{
			NewExecutionRunID: newRunID,
		},
	}
	events := []*types.HistoryEvent{event1, event2, event3, event4, event5}
	s.mockHistoryV2Mgr.On("ReadHistoryBranchByBatch", mock.Anything, &persistence.ReadHistoryBranchRequest{
		BranchToken:   branchToken,
		MinEventID:    firstEventID,
		MaxEventID:    nextEventID,
		PageSize:      execution.NDCDefaultPageSize,
		NextPageToken: nil,
		ShardID:       common.IntPtr(s.mockShard.GetShardID()),
		DomainName:    domainName,
	}).Return(&persistence.ReadHistoryBranchByBatchResponse{
		History:       []*types.History{{Events: events}},
		NextPageToken: nil,
	}, nil).Once()
	s.mockShard.Resource.DomainCache.EXPECT().GetDomainName(gomock.Any()).Return(domainName, nil).AnyTimes()
	mutableState := execution.NewMockMutableState(s.controller)
	mutableState.EXPECT().GetExecutionInfo().Return(&persistence.WorkflowExecutionInfo{}).AnyTimes()
	nextRunID, err := s.workflowResetter.reapplyWorkflowEvents(
		context.Background(),
		mutableState,
		s.baseRunID,
		firstEventID,
		nextEventID,
		branchToken,
		resetSignalSource{},
	)
	s.NoError(err)
	s.Equal(newRunID, nextRunID)
}

func (s *workflowResetterSuite) TestClosePendingDecisionTask() {
	sourceMutableState := execution.NewMockMutableState(s.controller)
	baseRunID := uuid.New()
	newRunID := uuid.New()
	baseForkEventVerison := int64(10)
	reason := "test"
	decisionScheduleEventID := int64(2)
	decisionStartEventID := decisionScheduleEventID + 1
	resetRequestID := "fe4a2833-f761-4cfe-91f2-6cd34c5e987a"

	// The workflow has decision schedule and decision start
	sourceMutableState.EXPECT().GetInFlightDecision().Return(&execution.DecisionInfo{
		ScheduleID: decisionScheduleEventID,
		StartedID:  decisionStartEventID,
	}, true).Times(1)
	sourceMutableState.EXPECT().GetPendingChildExecutionInfos().Return(make(map[int64]*persistence.ChildExecutionInfo)).Times(1)
	sourceMutableState.EXPECT().AddDecisionTaskFailedEvent(
		decisionScheduleEventID,
		decisionStartEventID,
		types.DecisionTaskFailedCauseResetWorkflow,
		nil,
		execution.IdentityHistoryService,
		reason,
		"",
		baseRunID,
		newRunID,
		baseForkEventVerison,
		resetRequestID,
	).Return(nil, nil).Times(1)

	_, err := s.workflowResetter.closePendingDecisionTask(
		sourceMutableState,
		baseRunID,
		newRunID,
		baseForkEventVerison,
		reason,
		resetRequestID,
	)
	s.NoError(err)

	// The workflow has only decision schedule
	sourceMutableState.EXPECT().GetInFlightDecision().Return(nil, false).Times(1)
	sourceMutableState.EXPECT().GetPendingDecision().Return(&execution.DecisionInfo{ScheduleID: decisionScheduleEventID}, true).Times(1)
	sourceMutableState.EXPECT().GetPendingChildExecutionInfos().Return(make(map[int64]*persistence.ChildExecutionInfo)).Times(1)
	sourceMutableState.EXPECT().AddDecisionTaskResetTimeoutEvent(
		decisionScheduleEventID,
		baseRunID,
		newRunID,
		baseForkEventVerison,
		reason,
		resetRequestID,
	).Return(nil, nil).Times(1)
	_, err = s.workflowResetter.closePendingDecisionTask(
		sourceMutableState,
		baseRunID,
		newRunID,
		baseForkEventVerison,
		reason,
		resetRequestID,
	)
	s.NoError(err)
}

func (s *workflowResetterSuite) TestReapplyEvents() {

	event1 := &types.HistoryEvent{
		ID:        101,
		EventType: types.EventTypeWorkflowExecutionSignaled.Ptr(),
		WorkflowExecutionSignaledEventAttributes: &types.WorkflowExecutionSignaledEventAttributes{
			SignalName: "some random signal name",
			Input:      []byte("some random signal input"),
			Identity:   "some random signal identity",
			RequestID:  "a255a38a-1e5b-47a1-a7fc-243566eed78e",
		},
	}
	event2 := &types.HistoryEvent{
		ID:                                   102,
		EventType:                            types.EventTypeDecisionTaskScheduled.Ptr(),
		DecisionTaskScheduledEventAttributes: &types.DecisionTaskScheduledEventAttributes{},
	}
	event3 := &types.HistoryEvent{
		ID:        103,
		EventType: types.EventTypeWorkflowExecutionSignaled.Ptr(),
		WorkflowExecutionSignaledEventAttributes: &types.WorkflowExecutionSignaledEventAttributes{
			SignalName: "another random signal name",
			Input:      []byte("another random signal input"),
			Identity:   "another random signal identity",
			RequestID:  "b4d446a7-c277-4cf7-93b4-0dc304f05346",
		},
	}
	events := []*types.HistoryEvent{event1, event2, event3}

	mutableState := execution.NewMockMutableState(s.controller)

	sourceRunID := s.baseRunID
	// The third event is a copy of an already reapplied signal.
	event3.WorkflowExecutionSignaledEventAttributes.Origin = &types.HistoryEventReference{
		RunID: uuid.New(), EventID: 7, Version: 2,
	}
	mutableState.EXPECT().IsResourceDuplicated(definition.NewEventReappliedID(sourceRunID, event1.ID, event1.Version)).Return(false)
	mutableState.EXPECT().AddReappliedWorkflowExecutionSignaled(event1, sourceRunID).Return(&types.HistoryEvent{}, nil)
	origin := event3.WorkflowExecutionSignaledEventAttributes.Origin
	mutableState.EXPECT().IsResourceDuplicated(definition.NewEventReappliedID(origin.RunID, origin.EventID, origin.Version)).Return(true)

	err := s.workflowResetter.reapplyEvents(mutableState, events, sourceRunID, true)
	s.NoError(err)

	plain := event1.GetWorkflowExecutionSignaledEventAttributes()
	mutableState.EXPECT().AddWorkflowExecutionSignaled(plain.SignalName, plain.Input, plain.Identity, "").Return(&types.HistoryEvent{}, nil)
	mutableState.EXPECT().IsResourceDuplicated(definition.NewEventReappliedID(origin.RunID, origin.EventID, origin.Version)).Return(false)
	mutableState.EXPECT().AddReappliedWorkflowExecutionSignaled(event3, sourceRunID).Return(&types.HistoryEvent{}, nil)
	s.NoError(s.workflowResetter.reapplyEvents(mutableState, events, sourceRunID, false))
}

func (s *workflowResetterSuite) TestPagination() {
	firstEventID := commonconstants.FirstEventID
	nextEventID := int64(101)
	branchToken := []byte("some random branch token")
	domainName := "some random domain name"

	event1 := &types.HistoryEvent{
		ID:                                      1,
		WorkflowExecutionStartedEventAttributes: &types.WorkflowExecutionStartedEventAttributes{},
	}
	event2 := &types.HistoryEvent{
		ID:                                   2,
		DecisionTaskScheduledEventAttributes: &types.DecisionTaskScheduledEventAttributes{},
	}
	event3 := &types.HistoryEvent{
		ID:                                 3,
		DecisionTaskStartedEventAttributes: &types.DecisionTaskStartedEventAttributes{},
	}
	event4 := &types.HistoryEvent{
		ID:                                   4,
		DecisionTaskCompletedEventAttributes: &types.DecisionTaskCompletedEventAttributes{},
	}
	event5 := &types.HistoryEvent{
		ID:                                   5,
		ActivityTaskScheduledEventAttributes: &types.ActivityTaskScheduledEventAttributes{},
	}
	history1 := []*types.History{{[]*types.HistoryEvent{event1, event2, event3}}}
	history2 := []*types.History{{[]*types.HistoryEvent{event4, event5}}}
	history := append(history1, history2...)
	pageToken := []byte("some random token")
	s.mockShard.Resource.DomainCache.EXPECT().GetDomainName(gomock.Any()).Return(domainName, nil).AnyTimes()
	s.mockHistoryV2Mgr.On("ReadHistoryBranchByBatch", mock.Anything, &persistence.ReadHistoryBranchRequest{
		BranchToken:   branchToken,
		MinEventID:    firstEventID,
		MaxEventID:    nextEventID,
		PageSize:      execution.NDCDefaultPageSize,
		NextPageToken: nil,
		ShardID:       common.IntPtr(s.mockShard.GetShardID()),
		DomainName:    domainName,
	}).Return(&persistence.ReadHistoryBranchByBatchResponse{
		History:       history1,
		NextPageToken: pageToken,
		Size:          12345,
	}, nil).Once()
	s.mockHistoryV2Mgr.On("ReadHistoryBranchByBatch", mock.Anything, &persistence.ReadHistoryBranchRequest{
		BranchToken:   branchToken,
		MinEventID:    firstEventID,
		MaxEventID:    nextEventID,
		PageSize:      execution.NDCDefaultPageSize,
		NextPageToken: pageToken,
		ShardID:       common.IntPtr(s.mockShard.GetShardID()),
		DomainName:    domainName,
	}).Return(&persistence.ReadHistoryBranchByBatchResponse{
		History:       history2,
		NextPageToken: nil,
		Size:          67890,
	}, nil).Once()

	paginationFn := s.workflowResetter.getPaginationFn(context.Background(), firstEventID, nextEventID, branchToken, s.domainID)
	iter := collection.NewPagingIterator(paginationFn)

	result := []*types.History{}
	for iter.HasNext() {
		item, err := iter.Next()
		s.NoError(err)
		result = append(result, item.(*types.History))
	}

	s.Equal(history, result)
}

func TestClearSemaphoreTokens(t *testing.T) {
	tests := []struct {
		name     string
		tokenID  int
		addErr   error
		wantLost bool
		wantErr  error
	}{
		{
			name:     "hold with a token: the token is lost with cause RESET",
			tokenID:  7,
			wantLost: true,
		},
		{
			name:    "hold still waiting for a token: skipped",
			tokenID: commonconstants.NoSemaphoreTokenID,
		},
		{
			name:     "adding the event fails: the error is returned",
			tokenID:  7,
			addErr:   assert.AnError,
			wantLost: true,
			wantErr:  assert.AnError,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mutableState := execution.NewMockMutableState(gomock.NewController(t))
			mutableState.EXPECT().GetPendingSemaphoreInfos().Return(map[int64]*persistence.SemaphoreInfo{
				5: {InitiatedID: 5, TokenID: tc.tokenID},
			})
			if tc.wantLost {
				mutableState.EXPECT().AddSemaphoreTokenLostEvent(int64(5), types.SemaphoreTokenLostCauseReset).
					Return(&types.HistoryEvent{}, tc.addErr)
			}

			err := (&workflowResetterImpl{}).clearSemaphoreTokens(mutableState)
			assert.Equal(t, tc.wantErr, err)
		})
	}
}

func TestResetCopyNeedsOrigin(t *testing.T) {
	east := &types.ActiveClusterSelectionPolicy{ClusterAttribute: &types.ClusterAttribute{Scope: "region", Name: "east"}}
	west := &types.ActiveClusterSelectionPolicy{ClusterAttribute: &types.ClusterAttribute{Scope: "region", Name: "west"}}
	first := time.Unix(10, 0)
	second := time.Unix(20, 0)
	for _, tc := range []struct {
		name              string
		local, terminated bool
		source, reset     execution.WorkflowVectorClock
		want              bool
	}{
		{name: "same version on current branch", source: execution.WorkflowVectorClock{LastWriteVersion: 4}, reset: execution.WorkflowVectorClock{LastWriteVersion: 4}},
		{name: "closed source from before failover", source: execution.WorkflowVectorClock{LastWriteVersion: 2}, reset: execution.WorkflowVectorClock{LastWriteVersion: 4}, want: true},
		{name: "source terminated by reset", terminated: true, source: execution.WorkflowVectorClock{LastWriteVersion: 2}, reset: execution.WorkflowVectorClock{LastWriteVersion: 4}},
		{name: "local domain", local: true, source: execution.WorkflowVectorClock{LastWriteVersion: 2}, reset: execution.WorkflowVectorClock{LastWriteVersion: 4}},
		{name: "different policies ignore higher source version", source: execution.WorkflowVectorClock{ActiveClusterSelectionPolicy: east, LastWriteVersion: 20, StartTimestamp: first}, reset: execution.WorkflowVectorClock{ActiveClusterSelectionPolicy: west, LastWriteVersion: 4, StartTimestamp: second}, want: true},
		{name: "different policies ignore lower source version", source: execution.WorkflowVectorClock{ActiveClusterSelectionPolicy: east, LastWriteVersion: 2, StartTimestamp: second}, reset: execution.WorkflowVectorClock{ActiveClusterSelectionPolicy: west, LastWriteVersion: 4, StartTimestamp: first}},
		{name: "different policies break ties by run ID", source: execution.WorkflowVectorClock{ActiveClusterSelectionPolicy: east, RunID: "a", StartTimestamp: first}, reset: execution.WorkflowVectorClock{ActiveClusterSelectionPolicy: west, RunID: "b", StartTimestamp: first}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := resetCopyNeedsOrigin(!tc.local, tc.terminated, tc.source, tc.reset); got != tc.want {
				t.Fatalf("resetCopyNeedsOrigin() = %t, want %t", got, tc.want)
			}
		})
	}
}
