package task

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/log/testlogger"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/constants"
	"github.com/uber/cadence/service/history/execution"
	"github.com/uber/cadence/service/history/shard"
)

func TestTransferStandbyProcessRecordWorkflowStartedAndUpsert_Import(t *testing.T) {
	tests := map[string]struct {
		state         int
		isRecordStart bool
		wantRecord    bool
	}{
		"import in progress records the started workflow": {
			state:         persistence.WorkflowStatePreparing,
			isRecordStart: true,
			wantRecord:    true,
		},
		"import in progress upserts the search attributes": {
			state:      persistence.WorkflowStatePreparing,
			wantRecord: true,
		},
		"zombie import is skipped": {
			state:         persistence.WorkflowStateZombie,
			isRecordStart: true,
		},
		"completed workflow is skipped": {
			state:         persistence.WorkflowStateCompleted,
			isRecordStart: true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockShard := shard.NewTestContext(t, ctrl, &persistence.ShardInfo{ShardID: 0, RangeID: 1}, config.NewForTest())
			defer mockShard.Finish(t)
			mockShard.Resource.DomainCache.EXPECT().GetDomainByID(constants.TestDomainID).Return(constants.TestLocalDomainEntry, nil).AnyTimes()
			mockShard.Resource.DomainCache.EXPECT().GetDomainName(constants.TestDomainID).Return(constants.TestDomainName, nil).AnyTimes()

			visibilityMgr := persistence.NewMockVisibilityManager(ctrl)
			executionCache := execution.NewMockCache(ctrl)
			executor := &transferStandbyTaskExecutor{
				transferTaskExecutorBase: &transferTaskExecutorBase{
					shard:          mockShard,
					executionCache: executionCache,
					visibilityMgr:  visibilityMgr,
					logger:         testlogger.New(t),
					metricsClient:  metrics.NewNoopMetricsClient(),
					config:         mockShard.GetConfig(),
				},
			}

			// processTransfer loads the mutable state and checks the state before the helper
			mutableState := execution.NewMockMutableState(ctrl)
			wfContext := execution.NewMockContext(ctrl)
			executionCache.EXPECT().GetOrCreateWorkflowExecutionWithTimeout(constants.TestDomainID, gomock.Any(), gomock.Any()).
				Return(wfContext, execution.ReleaseFunc(func(error) {}), nil)
			wfContext.EXPECT().LoadWorkflowExecution(gomock.Any()).Return(mutableState, nil)
			mutableState.EXPECT().GetNextEventID().Return(int64(10)).AnyTimes()
			mutableState.EXPECT().IsWorkflowExecutionRunning().Return(false).AnyTimes()
			mutableState.EXPECT().GetExecutionInfo().Return(&persistence.WorkflowExecutionInfo{
				DomainID:   constants.TestDomainID,
				WorkflowID: constants.TestWorkflowID,
				RunID:      constants.TestRunID,
				State:      tc.state,
			}).AnyTimes()
			if tc.wantRecord {
				mutableState.EXPECT().GetStartVersion().Return(int64(0), nil).AnyTimes()
				mutableState.EXPECT().GetStartEvent(gomock.Any()).Return(&types.HistoryEvent{
					Timestamp:                               common.Int64Ptr(1000),
					WorkflowExecutionStartedEventAttributes: &types.WorkflowExecutionStartedEventAttributes{},
				}, nil)
				mutableState.EXPECT().HasPendingDecision().Return(false).AnyTimes()
				mutableState.EXPECT().HasInFlightDecision().Return(false).AnyTimes()
				mutableState.EXPECT().HasProcessedOrPendingDecision().Return(false).AnyTimes()
				if tc.isRecordStart {
					visibilityMgr.EXPECT().RecordWorkflowExecutionStarted(gomock.Any(), gomock.Any()).
						DoAndReturn(func(_ context.Context, request *persistence.RecordWorkflowExecutionStartedRequest) error {
							assert.Equal(t, types.WorkflowExecutionStatusStarted, request.ExecutionStatus)
							return nil
						})
				} else {
					visibilityMgr.EXPECT().UpsertWorkflowExecution(gomock.Any(), gomock.Any()).
						DoAndReturn(func(_ context.Context, request *persistence.UpsertWorkflowExecutionRequest) error {
							assert.Equal(t, types.WorkflowExecutionStatusStarted, request.ExecutionStatus)
							return nil
						})
				}
			}

			workflowIdentifier := persistence.WorkflowIdentifier{
				DomainID:   constants.TestDomainID,
				WorkflowID: constants.TestWorkflowID,
				RunID:      constants.TestRunID,
			}
			var err error
			if tc.isRecordStart {
				err = executor.processRecordWorkflowStarted(context.Background(), &persistence.RecordWorkflowStartedTask{WorkflowIdentifier: workflowIdentifier})
			} else {
				err = executor.processUpsertWorkflowSearchAttributes(context.Background(), &persistence.UpsertWorkflowSearchAttributesTask{WorkflowIdentifier: workflowIdentifier})
			}
			assert.NoError(t, err)
		})
	}
}
