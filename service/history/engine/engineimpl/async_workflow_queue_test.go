package engineimpl

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/.gen/go/sqlblobs"
	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/cluster"
	"github.com/uber/cadence/common/codec"
	commonconstants "github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/persistence/asyncworkflowqueuetest"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/common/types/mapper/thrift"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/constants"
	"github.com/uber/cadence/service/history/engine/testdata"
)

type asyncWorkflowQueueHarness struct {
	eft     *testdata.EngineForTest
	store   *asyncworkflowqueuetest.Store
	mgr     persistence.AsyncWorkflowQueueManager
	created atomic.Int32 // CreateWorkflowExecution calls, i.e. workflows actually started
	reads   atomic.Int32 // ReadAsyncWorkflowMessages calls, i.e. consumer polls
}

func newAsyncWorkflowQueueHarness(t *testing.T) *asyncWorkflowQueueHarness {
	t.Helper()

	h := &asyncWorkflowQueueHarness{store: asyncworkflowqueuetest.NewStore()}
	h.mgr = asyncworkflowqueuetest.NewManager(h.store)

	h.eft = testdata.NewEngineForTest(t, NewEngineWithShardContext, testdata.WithConfig(func(cfg *config.Config) {
		cfg.AsyncWorkflowQueueConsumerEnabled = func(int) bool { return true }
		cfg.AsyncWorkflowQueuePollInterval = dynamicproperties.GetDurationPropertyFnFilteredByShardID(10 * time.Millisecond)
		cfg.AsyncWorkflowQueueCommitInterval = dynamicproperties.GetDurationPropertyFnFilteredByShardID(20 * time.Millisecond)
		cfg.AsyncWorkflowQueuePageSize = dynamicproperties.GetIntPropertyFilteredByShardID(100)
	}))

	// Route the mocked manager that the shard resource hands out to the in-memory fake store.
	m := h.eft.ShardCtx.Resource.AsyncWorkflowQueueMgr
	m.EXPECT().ReadAsyncWorkflowMessages(gomock.Any(), gomock.Any()).DoAndReturn(
		func(ctx context.Context, req *persistence.ReadAsyncWorkflowMessagesRequest) (*persistence.ReadAsyncWorkflowMessagesResponse, error) {
			h.reads.Add(1)
			return h.mgr.ReadAsyncWorkflowMessages(ctx, req)
		}).AnyTimes()
	m.EXPECT().ClaimAsyncWorkflowQueue(gomock.Any(), gomock.Any()).DoAndReturn(h.mgr.ClaimAsyncWorkflowQueue).AnyTimes()
	m.EXPECT().GetAsyncWorkflowAckLevels(gomock.Any(), gomock.Any()).DoAndReturn(h.mgr.GetAsyncWorkflowAckLevels).AnyTimes()
	m.EXPECT().UpdateAsyncWorkflowAckLevel(gomock.Any(), gomock.Any()).DoAndReturn(h.mgr.UpdateAsyncWorkflowAckLevel).AnyTimes()
	m.EXPECT().EnqueueAsyncWorkflowMessageToDLQ(gomock.Any(), gomock.Any()).DoAndReturn(h.mgr.EnqueueAsyncWorkflowMessageToDLQ).AnyTimes()
	m.EXPECT().RangeDeleteAsyncWorkflowMessages(gomock.Any(), gomock.Any()).DoAndReturn(h.mgr.RangeDeleteAsyncWorkflowMessages).AnyTimes()
	m.EXPECT().ReadAsyncWorkflowMessagesFromDLQ(gomock.Any(), gomock.Any()).DoAndReturn(h.mgr.ReadAsyncWorkflowMessagesFromDLQ).AnyTimes()
	m.EXPECT().RangeDeleteAsyncWorkflowMessagesFromDLQ(gomock.Any(), gomock.Any()).DoAndReturn(h.mgr.RangeDeleteAsyncWorkflowMessagesFromDLQ).AnyTimes()

	// Minimum persistence setup for engine.StartWorkflowExecution to succeed (mirrors the success case
	// in start_workflow_execution_test.go), but unlimited so many rows can start. The shard test resource
	// hands out testify-mock persistence managers, so those stubs use .On(); no new testify mocks are defined.
	res := h.eft.ShardCtx.Resource
	res.ActiveClusterMgr.EXPECT().
		GetActiveClusterInfoByClusterAttribute(gomock.Any(), constants.TestDomainID, nil).
		Return(&types.ActiveClusterInfo{ActiveClusterName: cluster.TestCurrentClusterName}, nil).AnyTimes()
	res.ExecutionMgr.On("CreateWorkflowExecution", mock.Anything, mock.Anything).
		Run(func(mock.Arguments) { h.created.Add(1) }).
		Return(&persistence.CreateWorkflowExecutionResponse{
			MutableStateUpdateSessionStats: &persistence.MutableStateUpdateSessionStats{},
		}, nil)
	res.HistoryMgr.On("ReadHistoryBranch", mock.Anything, mock.Anything).Return(&persistence.ReadHistoryBranchResponse{
		HistoryEvents: []*types.HistoryEvent{{
			ID:                                      1,
			WorkflowExecutionStartedEventAttributes: &types.WorkflowExecutionStartedEventAttributes{},
		}},
	}, nil)
	res.HistoryMgr.On("AppendHistoryNodes", mock.Anything, mock.AnythingOfType("*persistence.AppendHistoryNodesRequest")).
		Return(&persistence.AppendHistoryNodesResponse{}, nil)
	res.ShardMgr.On("UpdateShard", mock.Anything, mock.Anything).Return(nil)

	return h
}

func (h *asyncWorkflowQueueHarness) enqueueStart(t *testing.T, messageID int64) {
	t.Helper()
	req := &types.StartWorkflowExecutionAsyncRequest{
		StartWorkflowExecutionRequest: &types.StartWorkflowExecutionRequest{
			Domain:                              constants.TestDomainName,
			WorkflowID:                          fmt.Sprintf("async-wf-%d", messageID),
			WorkflowType:                        &types.WorkflowType{Name: "workflow-type"},
			TaskList:                            &types.TaskList{Name: "default-task-list"},
			Input:                               []byte("workflow input"),
			ExecutionStartToCloseTimeoutSeconds: common.Int32Ptr(3600),
			TaskStartToCloseTimeoutSeconds:      common.Int32Ptr(10),
			Identity:                            "async-test",
			RequestID:                           fmt.Sprintf("async-req-%d", messageID),
		},
	}
	inner, err := codec.NewThriftRWEncoder().Encode(thrift.FromStartWorkflowExecutionAsyncRequest(req))
	require.NoError(t, err)
	// The row payload is the ThriftRW-encoded sqlblobs.AsyncRequestMessage envelope around the inner request.
	payload, err := codec.NewThriftRWEncoder().Encode(&sqlblobs.AsyncRequestMessage{
		PartitionKey: common.StringPtr(req.WorkflowID),
		Type:         sqlblobs.AsyncRequestTypeStartWorkflowExecutionAsyncRequest.Ptr(),
		Encoding:     common.StringPtr(string(commonconstants.EncodingTypeThriftRW)),
		Payload:      inner,
	})
	require.NoError(t, err)
	h.enqueue(t, messageID, req.WorkflowID, req.RequestID, payload)
}

func (h *asyncWorkflowQueueHarness) enqueue(t *testing.T, messageID int64, workflowID, requestID string, payload []byte) {
	t.Helper()
	require.NoError(t, h.mgr.EnqueueAsyncWorkflowMessage(context.Background(), &persistence.EnqueueAsyncWorkflowMessageRequest{
		ShardID:         h.eft.ShardCtx.GetShardID(),
		SourceCluster:   cluster.TestCurrentClusterName,
		MessageID:       messageID,
		RangeID:         h.eft.ShardCtx.GetRangeID(), // the consumer claims the queue at the shard's range id
		DomainName:      constants.TestDomainName,
		WorkflowID:      workflowID,
		RequestID:       requestID,
		RequestType:     persistence.AsyncWorkflowRequestTypeStartWorkflow,
		Payload:         payload,
		PayloadEncoding: commonconstants.EncodingTypeThriftRW,
	}))
}

func (h *asyncWorkflowQueueHarness) ackLevel() int64 {
	level, _ := h.store.AckLevel(h.eft.ShardCtx.GetShardID(), cluster.TestCurrentClusterName)
	return level
}

func TestAsyncWorkflowQueue_StartsWorkflowsAndAdvancesAckLevel(t *testing.T) {
	const rows = 3
	h := newAsyncWorkflowQueueHarness(t)
	for id := int64(1); id <= rows; id++ {
		h.enqueueStart(t, id)
	}

	h.eft.Engine.Start()
	defer h.eft.Engine.Stop()

	require.Eventually(t, func() bool { return h.ackLevel() == rows }, 10*time.Second, 10*time.Millisecond,
		"ack level must reach the last message id")

	assert.Equal(t, int32(rows), h.created.Load(), "every row must start exactly one workflow")
	assert.Empty(t, h.store.DLQRows(h.eft.ShardCtx.GetShardID(), cluster.TestCurrentClusterName))
}

func TestAsyncWorkflowQueue_PoisonRowIsDeadLetteredAndDoesNotBlockQueue(t *testing.T) {
	h := newAsyncWorkflowQueueHarness(t)
	h.enqueue(t, 1, "poison-wf", "poison-req", []byte("this is not a thrift payload"))
	h.enqueueStart(t, 2)

	h.eft.Engine.Start()
	defer h.eft.Engine.Stop()

	require.Eventually(t, func() bool { return h.ackLevel() == 2 }, 10*time.Second, 10*time.Millisecond,
		"ack level must advance past the poison row")

	dlq := h.store.DLQRows(h.eft.ShardCtx.GetShardID(), cluster.TestCurrentClusterName)
	require.Len(t, dlq, 1)
	assert.Equal(t, int64(1), dlq[0].MessageID)
	assert.NotEmpty(t, dlq[0].Reason)
	assert.Equal(t, int32(1), h.created.Load(), "only the valid row may start a workflow")
}
