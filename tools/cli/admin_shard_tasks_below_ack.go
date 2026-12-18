package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/urfave/cli/v2"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/backoff"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/tools/common/commoncli"
)

type task struct {
	ShardID       int    `json:"shard_id"`
	TaskType      int    `json:"task_type"`
	TaskID        int64  `json:"task_id"`
	TaskTimestamp int64  `json:"task_timestamp"`
	DomainID      string `json:"domain_id"`
	WorkflowID    string `json:"workflow_id"`
	RunID         string `json:"run_id"`
}

// AdminScanTasksBelowAck prints the tasks below the ack level of a shard
func AdminScanTasksBelowAck(c *cli.Context) error {
	shardID, err := getRequiredIntOption(c, FlagShardID)
	if err != nil {
		return commoncli.Problem("Required flag not found", err)
	}
	taskType, err := getRequiredIntOption(c, FlagTaskType)
	if err != nil {
		return commoncli.Problem("Required flag not found", err)
	}
	category, err := taskCategoryFromTaskType(taskType)
	if err != nil {
		return commoncli.Problem("Invalid task type", err)
	}
	if err := validateTaskKeyFlag(c, category); err != nil {
		return commoncli.Problem("Invalid task key", err)
	}
	if pageSize := c.Int(FlagPageSize); pageSize <= 0 {
		return commoncli.Problem(fmt.Sprintf("--%s must be positive, got %d", FlagPageSize, pageSize), nil)
	}

	shardManager, err := getDeps(c).initializeShardManager(c)
	if err != nil {
		return commoncli.Problem("Failed to initialize shard manager", err)
	}
	ackLevel, err := readAckLevel(c, shardManager, shardID, category)
	if err != nil {
		return commoncli.Problem("Failed to read ack level", err)
	}
	ackLevel, err = ackLevelFromFlags(c, category, ackLevel)
	if err != nil {
		return commoncli.Problem("Invalid task key", err)
	}
	exclusiveMaxKey := ackLevel
	if category == persistence.HistoryTaskCategoryTransfer {
		// the transfer ack level is inclusive
		exclusiveMaxKey = persistence.NewImmediateTaskKey(ackLevel.GetTaskID() + 1)
	}

	executionManager, err := getDeps(c).initializeExecutionManager(c)
	if err != nil {
		return commoncli.Problem("Failed to initialize execution manager", err)
	}
	if err := scanTasks(c, executionManager, getDeps(c).Output(), shardID, taskType, category, exclusiveMaxKey); err != nil {
		return commoncli.Problem("Failed to scan tasks", err)
	}
	return nil
}

func taskCategoryFromTaskType(taskType int) (persistence.HistoryTaskCategory, error) {
	switch constants.TaskType(taskType) {
	case constants.TaskTypeTransfer:
		return persistence.HistoryTaskCategoryTransfer, nil
	case constants.TaskTypeTimer:
		return persistence.HistoryTaskCategoryTimer, nil
	default:
		return persistence.HistoryTaskCategory{}, fmt.Errorf("--%s must be %d (transfer) or %d (timer), got %d",
			FlagTaskType, constants.TaskTypeTransfer, constants.TaskTypeTimer, taskType)
	}
}

func validateTaskKeyFlag(c *cli.Context, category persistence.HistoryTaskCategory) error {
	if category == persistence.HistoryTaskCategoryTimer && c.IsSet(FlagTaskID) {
		return fmt.Errorf("--%s is for transfer tasks, use --%s for timer tasks", FlagTaskID, FlagTaskVisibilityTimestamp)
	}
	if category == persistence.HistoryTaskCategoryTransfer && c.IsSet(FlagTaskVisibilityTimestamp) {
		return fmt.Errorf("--%s is for timer tasks, use --%s for transfer tasks", FlagTaskVisibilityTimestamp, FlagTaskID)
	}
	return nil
}

func ackLevelFromFlags(c *cli.Context, category persistence.HistoryTaskCategory, ackLevel persistence.HistoryTaskKey) (persistence.HistoryTaskKey, error) {
	if category == persistence.HistoryTaskCategoryTimer {
		if !c.IsSet(FlagTaskVisibilityTimestamp) {
			return ackLevel, nil
		}
		timestamp := c.Int64(FlagTaskVisibilityTimestamp)
		if ackTimestamp := ackLevel.GetScheduledTime().UnixNano(); timestamp > ackTimestamp {
			return persistence.HistoryTaskKey{}, fmt.Errorf("--%s %d is above the ack level %d", FlagTaskVisibilityTimestamp, timestamp, ackTimestamp)
		}
		return persistence.NewHistoryTaskKey(time.Unix(0, timestamp).UTC(), 0), nil
	}
	if !c.IsSet(FlagTaskID) {
		return ackLevel, nil
	}
	taskID := c.Int64(FlagTaskID)
	if taskID > ackLevel.GetTaskID() {
		return persistence.HistoryTaskKey{}, fmt.Errorf("--%s %d is above the ack level %d", FlagTaskID, taskID, ackLevel.GetTaskID())
	}
	return persistence.NewImmediateTaskKey(taskID), nil
}

func readAckLevel(c *cli.Context, shardManager persistence.ShardManager, shardID int, category persistence.HistoryTaskCategory) (persistence.HistoryTaskKey, error) {
	ctx, cancel, err := newContext(c)
	if err != nil {
		return persistence.HistoryTaskKey{}, fmt.Errorf("create context: %w", err)
	}
	defer cancel()
	resp, err := shardManager.GetShard(ctx, &persistence.GetShardRequest{ShardID: shardID})
	if err != nil {
		return persistence.HistoryTaskKey{}, fmt.Errorf("get shard %d: %w", shardID, err)
	}
	if resp == nil || resp.ShardInfo == nil {
		return persistence.HistoryTaskKey{}, fmt.Errorf("get shard %d: empty shard info", shardID)
	}
	if category == persistence.HistoryTaskCategoryTimer {
		return persistence.NewHistoryTaskKey(resp.ShardInfo.TimerAckLevel, 0), nil
	}
	return persistence.NewImmediateTaskKey(resp.ShardInfo.TransferAckLevel), nil
}

func scanTasks(
	c *cli.Context,
	executionManager persistence.ExecutionManager,
	output io.Writer,
	shardID int,
	taskType int,
	category persistence.HistoryTaskCategory,
	exclusiveMaxKey persistence.HistoryTaskKey,
) error {
	if exclusiveMaxKey.Compare(persistence.MinimumHistoryTaskKey) <= 0 {
		return nil
	}
	throttleRetry := backoff.NewThrottleRetry(
		backoff.WithRetryPolicy(common.CreatePersistenceRetryPolicy()),
		backoff.WithRetryableError(func(err error) bool {
			return persistence.IsTransientError(err) || common.IsContextTimeoutError(err)
		}),
	)

	enc := json.NewEncoder(output)
	req := &persistence.GetHistoryTasksRequest{
		ShardID:             common.Ptr(shardID),
		TaskCategory:        category,
		InclusiveMinTaskKey: persistence.MinimumHistoryTaskKey,
		ExclusiveMaxTaskKey: exclusiveMaxKey,
		PageSize:            c.Int(FlagPageSize),
	}
	for {
		var resp *persistence.GetHistoryTasksResponse
		err := throttleRetry.Do(c.Context, func(context.Context) error {
			ctx, cancel, err := newContext(c)
			if err != nil {
				return err
			}
			defer cancel()
			resp, err = executionManager.GetHistoryTasks(ctx, req)
			return err
		})
		if err != nil {
			return err
		}
		for _, t := range resp.Tasks {
			if err := enc.Encode(task{
				ShardID:       shardID,
				TaskType:      taskType,
				TaskID:        t.GetTaskID(),
				TaskTimestamp: t.GetVisibilityTimestamp().UnixNano(),
				DomainID:      t.GetDomainID(),
				WorkflowID:    t.GetWorkflowID(),
				RunID:         t.GetRunID(),
			}); err != nil {
				return err
			}
		}
		if len(resp.NextPageToken) == 0 {
			return nil
		}
		req.NextPageToken = resp.NextPageToken
	}
}
