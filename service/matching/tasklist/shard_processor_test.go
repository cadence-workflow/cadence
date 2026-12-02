package tasklist

import (
	"testing"
	"time"

	smtypes "github.com/cadence-workflow/shard-manager/common/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/client/matching"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
)

func mustNewIdentifier(domainID, name string, taskType int) *Identifier {
	id, err := NewIdentifier(domainID, name, taskType)
	if err != nil {
		panic(err)
	}
	return id
}

var testIdentifier = mustNewIdentifier("domain-id", "tl", persistence.TaskListTypeDecision)

type shardProcessorTestData struct {
	mockRegistry   *MockTaskListRegistry
	shardProcessor ShardProcessor
}

func newShardProcessorTestData(t *testing.T, taskListID *Identifier) shardProcessorTestData {
	ctrl := gomock.NewController(t)

	mockRegistry := NewMockTaskListRegistry(ctrl)
	mockRegistry.EXPECT().ManagersByTaskListName(taskListID.GetName()).Return([]Manager{}).AnyTimes()

	shardCount := 100
	taskListDifferentiator := matching.NewTaskListDifferentiator(
		metrics.NewNoopMetricsClient(),
		dynamicproperties.GetBoolPropertyFn(false),
		dynamicproperties.GetBoolPropertyFn(false),
		dynamicproperties.GetBoolPropertyFn(false),
		dynamicproperties.GetIntPropertyFn(100),
		shardCount,
	)

	params := ShardProcessorParams{
		ShardID:                taskListID.GetName(),
		TaskListsRegistry:      mockRegistry,
		ReportTTL:              1 * time.Millisecond,
		TimeSource:             clock.NewRealTimeSource(),
		TaskListDifferentiator: taskListDifferentiator,
	}

	shardProcessor, err := NewShardProcessor(params)
	require.NoError(t, err)
	return shardProcessorTestData{
		mockRegistry:   mockRegistry,
		shardProcessor: shardProcessor,
	}
}

func TestNewShardProcessorFailsWithEmptyParams(t *testing.T) {
	params := ShardProcessorParams{}
	sp, err := NewShardProcessor(params)
	require.Nil(t, sp)
	require.Error(t, err)
}

func TestGetShardReport(t *testing.T) {
	td := newShardProcessorTestData(t, testIdentifier)

	shardReport := td.shardProcessor.GetShardReport()
	require.NotNil(t, shardReport)
	require.Equal(t, float64(0), shardReport.ShardLoad)
	require.Equal(t, smtypes.ShardStatusREADY, shardReport.Status)
}

func TestSetShardStatus(t *testing.T) {
	defer goleak.VerifyNone(t)
	td := newShardProcessorTestData(t, testIdentifier)

	td.shardProcessor.SetShardStatus(smtypes.ShardStatusREADY)
	shardReport := td.shardProcessor.GetShardReport()
	require.NotNil(t, shardReport)
	require.Equal(t, float64(0), shardReport.ShardLoad)
	require.Equal(t, smtypes.ShardStatusREADY, shardReport.Status)
}

func TestShardProcessor_ShardByHashSkipsTaskListsOwnedByHashRing(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctrl := gomock.NewController(t)
	shardID := "77"
	shardCount := 100
	reportTTL := time.Minute
	timeSource := clock.NewMockedTimeSource()

	// The decision and activity task lists share a name, so they are in the same shard.
	decisionTaskListID := mustNewIdentifier("domain-id", "orders", persistence.TaskListTypeDecision)
	require.Equal(t, shardID, matching.TaskListToShard(decisionTaskListID.GetDomainID(), decisionTaskListID.GetName(), shardCount))
	decisionTaskListQPS := 2.0
	decisionTaskList := NewMockManager(ctrl)
	decisionTaskList.EXPECT().TaskListID().Return(decisionTaskListID).AnyTimes()
	decisionTaskList.EXPECT().QueriesPerSecond().Return(decisionTaskListQPS)
	decisionTaskList.EXPECT().Stop()

	activityTaskListID := mustNewIdentifier("domain-id", "orders", persistence.TaskListTypeActivity)
	activityTaskListQPS := 3.0
	activityTaskList := NewMockManager(ctrl)
	activityTaskList.EXPECT().TaskListID().Return(activityTaskListID).AnyTimes()
	activityTaskList.EXPECT().QueriesPerSecond().Return(activityTaskListQPS)
	activityTaskList.EXPECT().Stop()

	// The shard must not stop a task list the hash ring owns, or count its load. Short-lived task
	// lists have a UUID in their name, and the differentiator leaves them on the hash ring even
	// though this one hashes to the same shard.
	hashRingTaskListID := mustNewIdentifier("domain-id", "f47ac10b-58cc-4372-a567-0e02b2c3d209", persistence.TaskListTypeDecision)
	require.Equal(t, shardID, matching.TaskListToShard(hashRingTaskListID.GetDomainID(), hashRingTaskListID.GetName(), shardCount))
	hashRingTaskList := NewMockManager(ctrl)
	hashRingTaskList.EXPECT().TaskListID().Return(hashRingTaskListID).AnyTimes()

	mockRegistry := NewMockTaskListRegistry(ctrl)
	mockRegistry.EXPECT().ManagersByShard(shardID).Return([]Manager{decisionTaskList, activityTaskList, hashRingTaskList}).Times(2)

	taskListDifferentiator := matching.NewTaskListDifferentiator(
		metrics.NewNoopMetricsClient(),
		dynamicproperties.GetBoolPropertyFn(true),
		dynamicproperties.GetBoolPropertyFn(true),
		dynamicproperties.GetBoolPropertyFn(false),
		dynamicproperties.GetIntPropertyFn(100),
		shardCount,
	)

	shardProcessor, err := NewShardProcessor(ShardProcessorParams{
		ShardID:                shardID,
		TaskListsRegistry:      mockRegistry,
		ReportTTL:              reportTTL,
		TimeSource:             timeSource,
		TaskListDifferentiator: taskListDifferentiator,
	})
	require.NoError(t, err)

	timeSource.Advance(reportTTL + time.Second)
	shardReport := shardProcessor.GetShardReport()
	require.Equal(t, decisionTaskListQPS+activityTaskListQPS, shardReport.ShardLoad)

	shardProcessor.Stop()
}

// The registry files a task list under its shard by domain ID and name and its shard by domain ID, name
// and task type, so flipping matching.hashTaskTypeForShardManager while task lists are loaded moves them
// between shard processors without re-registering them.
func TestShardProcessor_FollowsTaskListsWhenTheTaskTypeFlagFlips(t *testing.T) {
	defer goleak.VerifyNone(t)
	ctrl := gomock.NewController(t)
	shardCount := 100
	reportTTL := time.Second
	timeSource := clock.NewMockedTimeSource()

	domainShardID := "8" // farm.Fingerprint64([]byte("domain-b/billing"))%100

	decisionTaskListID := mustNewIdentifier("domain-b", "billing", persistence.TaskListTypeDecision)
	decisionShardID := "79" // farm.Fingerprint64([]byte("domain-b/billing/0"))%100
	require.Equal(t, domainShardID, matching.TaskListToShard(decisionTaskListID.GetDomainID(), decisionTaskListID.GetName(), shardCount))
	require.Equal(t, decisionShardID, matching.TaskListWithTypeToShard(decisionTaskListID.GetDomainID(), decisionTaskListID.GetName(), decisionTaskListID.GetType(), shardCount))
	decisionTaskListQPS := 2.0
	decisionTaskList := NewMockManager(ctrl)
	decisionTaskList.EXPECT().TaskListID().Return(decisionTaskListID).AnyTimes()
	decisionTaskList.EXPECT().QueriesPerSecond().Return(decisionTaskListQPS).AnyTimes()

	activityTaskListID := mustNewIdentifier("domain-b", "billing", persistence.TaskListTypeActivity)
	require.NotEqual(t, decisionShardID, matching.TaskListWithTypeToShard(activityTaskListID.GetDomainID(), activityTaskListID.GetName(), activityTaskListID.GetType(), shardCount))
	activityTaskListQPS := 3.0
	activityTaskList := NewMockManager(ctrl)
	activityTaskList.EXPECT().TaskListID().Return(activityTaskListID).AnyTimes()
	activityTaskList.EXPECT().QueriesPerSecond().Return(activityTaskListQPS).AnyTimes()

	registry := NewTaskListRegistry(metrics.NewNoopMetricsClient(), shardCount)
	registry.Register(*decisionTaskListID, decisionTaskList)
	registry.Register(*activityTaskListID, activityTaskList)

	hashTaskType := false
	taskListDifferentiator := matching.NewTaskListDifferentiator(
		metrics.NewNoopMetricsClient(),
		dynamicproperties.GetBoolPropertyFn(true),
		dynamicproperties.GetBoolPropertyFn(true),
		func(...dynamicproperties.FilterOption) bool { return hashTaskType },
		dynamicproperties.GetIntPropertyFn(100),
		shardCount,
	)
	domainShardProcessor := mustNewShardProcessorForTest(t, domainShardID, registry, reportTTL, timeSource, taskListDifferentiator)
	decisionShardProcessor := mustNewShardProcessorForTest(t, decisionShardID, registry, reportTTL, timeSource, taskListDifferentiator)

	timeSource.Advance(reportTTL + time.Second)
	assert.Equal(t, decisionTaskListQPS+activityTaskListQPS, domainShardProcessor.GetShardReport().ShardLoad, "without the task type both task lists should be in the shard of the domain and name")
	assert.Equal(t, 0.0, decisionShardProcessor.GetShardReport().ShardLoad, "no task list should be in the decision task list's shard before the flip")

	hashTaskType = true

	timeSource.Advance(reportTTL + time.Second)
	assert.Equal(t, 0.0, domainShardProcessor.GetShardReport().ShardLoad, "no task list should be left in the shard of the domain and name after the flip")
	assert.Equal(t, decisionTaskListQPS, decisionShardProcessor.GetShardReport().ShardLoad, "only the decision task list should be in its shard after the flip")

	decisionTaskList.EXPECT().Stop()
	decisionShardProcessor.Stop()
	domainShardProcessor.Stop()
}

func mustNewShardProcessorForTest(
	t *testing.T,
	shardID string,
	registry TaskListRegistry,
	reportTTL time.Duration,
	timeSource clock.TimeSource,
	taskListDifferentiator *matching.TaskListDifferentiator,
) ShardProcessor {
	t.Helper()
	shardProcessor, err := NewShardProcessor(ShardProcessorParams{
		ShardID:                shardID,
		TaskListsRegistry:      registry,
		ReportTTL:              reportTTL,
		TimeSource:             timeSource,
		TaskListDifferentiator: taskListDifferentiator,
	})
	require.NoError(t, err)
	return shardProcessor
}
