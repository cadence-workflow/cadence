package matching

import (
	"regexp"
	"strconv"

	"github.com/dgryski/go-farm"

	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/shardmanager"
)

const uuidRegex = `[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`

var uuidRegexp = regexp.MustCompile(uuidRegex)

// TaskListKey identifies the task list a request is for, which decides its shard and owner.
type TaskListKey struct {
	DomainID string
	Name     string
	// Type is persistence.TaskListTypeDecision or persistence.TaskListTypeActivity.
	Type int
}

// TaskListDifferentiator decides which shard holds a task list and whether the shard distributor
// manages it.
type TaskListDifferentiator struct {
	excludeShortLivedTaskLists dynamicproperties.BoolPropertyFn
	shardTaskListsByHash       dynamicproperties.BoolPropertyFn
	hashTaskType               dynamicproperties.BoolPropertyFn
	percentageOnboarded        shardmanager.PercentageOnboarded
	shardCount                 int
}

func NewTaskListDifferentiator(
	metricsClient metrics.Client,
	excludeShortLivedTaskLists dynamicproperties.BoolPropertyFn,
	shardTaskListsByHash dynamicproperties.BoolPropertyFn,
	hashTaskType dynamicproperties.BoolPropertyFn,
	percentageOnboarded dynamicproperties.IntPropertyFn,
	shardCount int,
) *TaskListDifferentiator {
	return &TaskListDifferentiator{
		excludeShortLivedTaskLists: excludeShortLivedTaskLists,
		shardTaskListsByHash:       shardTaskListsByHash,
		hashTaskType:               hashTaskType,
		percentageOnboarded:        shardmanager.NewPercentageOnboarded(metricsClient, metrics.ShardManagerOnboardingScope, percentageOnboarded, shardCount),
		shardCount:                 shardCount,
	}
}

// TaskListShard is the shard that holds a task list, and whether the shard distributor manages it.
type TaskListShard struct {
	id                          string
	onboardedToShardDistributor bool
}

// ShardID returns the task list's shard ID, or "" and false if the hash ring owns the task list.
// The ID is one of shardCount shards when task lists are sharded by hash. Otherwise each task list
// name has its own shard, named after it, shared by every domain that uses the name.
func (s TaskListShard) ShardID() (id string, onboardedToShardDistributor bool) {
	return s.id, s.onboardedToShardDistributor
}

// TaskListShard returns the shard that holds the task list and whether the shard distributor
// manages it. It reads the dynamic config once, so the two always agree. Callers that make several
// decisions about one task list should compute it once and pass it on.
func (d *TaskListDifferentiator) TaskListShard(taskListKey TaskListKey) TaskListShard {
	// This regex checks if the task list name has a UUID, if it does we
	// consider it a short lived tasklist that will not be managed by the shard distributor.
	excludedAsShortLived := d.excludeShortLivedTaskLists() && uuidRegexp.MatchString(taskListKey.Name)

	if d.shardTaskListsByHash() {
		var shardIndex uint64
		if d.hashTaskType() {
			shardIndex = taskListWithTypeShardIndex(taskListKey.DomainID, taskListKey.Name, taskListKey.Type, d.shardCount)
		} else {
			shardIndex = taskListShardIndex(taskListKey.DomainID, taskListKey.Name, d.shardCount)
		}
		// Onboard the first percentageOnboarded percent of shards, so every task list in a shard
		// gets the same decision.
		if excludedAsShortLived || !d.percentageOnboarded.ShardOnboarded(int(shardIndex)) {
			return TaskListShard{id: "", onboardedToShardDistributor: false}
		}
		return TaskListShard{id: formatShardID(shardIndex), onboardedToShardDistributor: true}
	}

	hash := farm.Fingerprint64([]byte(taskListKey.Name))
	if excludedAsShortLived || !isbelowPercentage(hash, d.percentageOnboarded.Current()) {
		return TaskListShard{id: "", onboardedToShardDistributor: false}
	}
	return TaskListShard{id: taskListKey.Name, onboardedToShardDistributor: true}
}

// ShardDistributorEnabled reports whether the onboarding percentage is above 0. Matching hosts
// heartbeat to the shard distributor only while it is, so setting it to 0 offboards them.
func (d *TaskListDifferentiator) ShardDistributorEnabled() bool {
	return d.percentageOnboarded.Enabled()
}

// ShardsByHash reports whether task lists are currently grouped into hashed shards.
func (d *TaskListDifferentiator) ShardsByHash() bool {
	return d.shardTaskListsByHash()
}

// ShardCount returns how many shards task lists hash into.
func (d *TaskListDifferentiator) ShardCount() int {
	return d.shardCount
}

// TaskListToShard returns which of shardCount shards a task list hashes to by domain ID and name, which
// is its shard while matching.hashTaskTypeForShardManager is disabled.
func TaskListToShard(domainID, taskListName string, shardCount int) string {
	shardIndex := taskListShardIndex(domainID, taskListName, shardCount)
	return formatShardID(shardIndex)
}

// TaskListWithTypeToShard returns which of shardCount shards a task list hashes to by domain ID, name
// and task type, which is its shard while matching.hashTaskTypeForShardManager is enabled.
func TaskListWithTypeToShard(domainID, taskListName string, taskType int, shardCount int) string {
	shardIndex := taskListWithTypeShardIndex(domainID, taskListName, taskType, shardCount)
	return formatShardID(shardIndex)
}

// The domain ID is hashed too, so task lists that share a name across domains spread over the shards.
func taskListShardIndex(domainID, taskListName string, shardCount int) uint64 {
	hash := farm.Fingerprint64([]byte(domainID + "/" + taskListName))
	return hash % uint64(shardCount)
}

// taskListWithTypeShardIndex also hashes the task type, so the decision and activity task lists of a
// name spread over the shards.
func taskListWithTypeShardIndex(domainID, taskListName string, taskType int, shardCount int) uint64 {
	hash := farm.Fingerprint64([]byte(domainID + "/" + taskListName + "/" + strconv.Itoa(taskType)))
	return hash % uint64(shardCount)
}

// formatShardID formats a shard index the way the shard manager formats the shard IDs of a fixed
// namespace.
func formatShardID(shardIndex uint64) string {
	return strconv.FormatUint(shardIndex, 10)
}

func isbelowPercentage(hash uint64, percentageOnboarded int) bool {
	return int(hash%100) < percentageOnboarded
}
