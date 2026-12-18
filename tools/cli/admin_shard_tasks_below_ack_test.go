package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/tools/cli/clitest"
)

func TestAdminScanTasksBelowAck(t *testing.T) {
	const shardID = 1934
	ackTime := time.Date(2025, 12, 31, 23, 0, 0, 0, time.UTC)

	shardWithAckLevels := &persistence.GetShardResponse{ShardInfo: &persistence.ShardInfo{
		ShardID:          shardID,
		TransferAckLevel: 249,
		TimerAckLevel:    ackTime,
	}}

	transferTask := func(domainID, workflowID, runID string, taskID int64, ts time.Time) persistence.Task {
		return &persistence.ActivityTask{
			WorkflowIdentifier: persistence.WorkflowIdentifier{DomainID: domainID, WorkflowID: workflowID, RunID: runID},
			TaskData:           persistence.TaskData{TaskID: taskID, VisibilityTimestamp: ts},
		}
	}
	timerTask := func(domainID, workflowID, runID string, ts time.Time) persistence.Task {
		return &persistence.UserTimerTask{
			WorkflowIdentifier: persistence.WorkflowIdentifier{DomainID: domainID, WorkflowID: workflowID, RunID: runID},
			TaskData:           persistence.TaskData{VisibilityTimestamp: ts},
		}
	}
	t1 := time.Date(2025, 3, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)

	tests := []struct {
		name       string
		args       []clitest.CliArgument
		setup      func(td *cliTestData)
		wantErr    string
		wantOutput string
	}{
		{
			name:    "missing shard ID",
			args:    []clitest.CliArgument{clitest.IntArgument(FlagTaskType, 2)},
			wantErr: "Required flag not found",
		},
		{
			name:    "missing task type",
			args:    []clitest.CliArgument{clitest.IntArgument(FlagShardID, shardID)},
			wantErr: "Required flag not found",
		},
		{
			name: "unknown task type",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 4),
				clitest.IntArgument(FlagPageSize, 2),
			},
			wantErr: "--task_type must be 2 (transfer) or 3 (timer), got 4",
		},
		{
			name: "zero page size",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 2),
			},
			wantErr: "--pagesize must be positive, got 0",
		},
		{
			name: "timestamp given for transfer",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 2),
				clitest.Int64Argument(FlagTaskVisibilityTimestamp, 1),
				clitest.IntArgument(FlagPageSize, 2),
			},
			wantErr: "--task_timestamp is for timer tasks",
		},
		{
			name: "task ID given for timer",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 3),
				clitest.Int64Argument(FlagTaskID, 1),
				clitest.IntArgument(FlagPageSize, 2),
			},
			wantErr: "--task_id is for transfer tasks",
		},
		{
			name: "zero timer ack level scans nothing",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 3),
				clitest.IntArgument(FlagPageSize, 2),
			},
			setup: func(td *cliTestData) {
				shardManager := persistence.NewMockShardManager(td.ctrl)
				shardManager.EXPECT().GetShard(gomock.Any(), gomock.Any()).
					Return(&persistence.GetShardResponse{ShardInfo: &persistence.ShardInfo{ShardID: shardID}}, nil)
				td.mockManagerFactory.EXPECT().initializeShardManager(gomock.Any()).Return(shardManager, nil)
				td.mockManagerFactory.EXPECT().initializeExecutionManager(gomock.Any()).Return(persistence.NewMockExecutionManager(td.ctrl), nil)
			},
			wantOutput: "",
		},
		{
			name: "initialize shard manager fails",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 2),
				clitest.IntArgument(FlagPageSize, 2),
			},
			setup: func(td *cliTestData) {
				td.mockManagerFactory.EXPECT().initializeShardManager(gomock.Any()).Return(nil, errors.New("no db"))
			},
			wantErr: "no db",
		},
		{
			name: "get shard returns no shard info",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 2),
				clitest.IntArgument(FlagPageSize, 2),
			},
			setup: func(td *cliTestData) {
				shardManager := persistence.NewMockShardManager(td.ctrl)
				shardManager.EXPECT().GetShard(gomock.Any(), gomock.Any()).Return(&persistence.GetShardResponse{}, nil)
				td.mockManagerFactory.EXPECT().initializeShardManager(gomock.Any()).Return(shardManager, nil)
			},
			wantErr: "get shard 1934: empty shard info",
		},
		{
			name: "context for get shard fails",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 2),
				clitest.IntArgument(FlagPageSize, 2),
				clitest.StringArgument(FlagJWTPrivateKey, "/nonexistent/key.pem"),
			},
			setup: func(td *cliTestData) {
				td.mockManagerFactory.EXPECT().initializeShardManager(gomock.Any()).Return(persistence.NewMockShardManager(td.ctrl), nil)
			},
			wantErr: "create context",
		},
		{
			name: "get shard fails",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 2),
				clitest.IntArgument(FlagPageSize, 2),
			},
			setup: func(td *cliTestData) {
				shardManager := persistence.NewMockShardManager(td.ctrl)
				shardManager.EXPECT().GetShard(gomock.Any(), &persistence.GetShardRequest{ShardID: shardID}).
					Return(nil, errors.New("db is down"))
				td.mockManagerFactory.EXPECT().initializeShardManager(gomock.Any()).Return(shardManager, nil)
			},
			wantErr: "db is down",
		},
		{
			name: "transfer key above ack level",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 2),
				clitest.Int64Argument(FlagTaskID, 250),
				clitest.IntArgument(FlagPageSize, 2),
			},
			setup: func(td *cliTestData) {
				shardManager := persistence.NewMockShardManager(td.ctrl)
				shardManager.EXPECT().GetShard(gomock.Any(), gomock.Any()).Return(shardWithAckLevels, nil)
				td.mockManagerFactory.EXPECT().initializeShardManager(gomock.Any()).Return(shardManager, nil)
			},
			wantErr: "--task_id 250 is above the ack level 249",
		},
		{
			name: "timer key above ack level",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 3),
				clitest.Int64Argument(FlagTaskVisibilityTimestamp, ackTime.UnixNano()+1),
				clitest.IntArgument(FlagPageSize, 2),
			},
			setup: func(td *cliTestData) {
				shardManager := persistence.NewMockShardManager(td.ctrl)
				shardManager.EXPECT().GetShard(gomock.Any(), gomock.Any()).Return(shardWithAckLevels, nil)
				td.mockManagerFactory.EXPECT().initializeShardManager(gomock.Any()).Return(shardManager, nil)
			},
			wantErr: fmt.Sprintf("--task_timestamp %d is above the ack level %d", ackTime.UnixNano()+1, ackTime.UnixNano()),
		},
		{
			name: "transfer defaults to the ack level and pages through tasks",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 2),
				clitest.IntArgument(FlagPageSize, 2),
			},
			setup: func(td *cliTestData) {
				shardManager := persistence.NewMockShardManager(td.ctrl)
				shardManager.EXPECT().GetShard(gomock.Any(), gomock.Any()).Return(shardWithAckLevels, nil)
				td.mockManagerFactory.EXPECT().initializeShardManager(gomock.Any()).Return(shardManager, nil)

				executionManager := persistence.NewMockExecutionManager(td.ctrl)
				request := func(token []byte) *persistence.GetHistoryTasksRequest {
					return &persistence.GetHistoryTasksRequest{
						ShardID:             common.Ptr(shardID),
						TaskCategory:        persistence.HistoryTaskCategoryTransfer,
						InclusiveMinTaskKey: persistence.MinimumHistoryTaskKey,
						ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(250),
						PageSize:            2,
						NextPageToken:       token,
					}
				}
				gomock.InOrder(
					executionManager.EXPECT().GetHistoryTasks(gomock.Any(), request(nil)).Return(&persistence.GetHistoryTasksResponse{
						Tasks: []persistence.Task{
							transferTask("d2", "w2", "r2", 10, t1),
							transferTask("d1", "w1", "r1", 11, t1),
						},
						NextPageToken: []byte("page2"),
					}, nil),
					executionManager.EXPECT().GetHistoryTasks(gomock.Any(), request([]byte("page2"))).Return(&persistence.GetHistoryTasksResponse{
						Tasks: []persistence.Task{transferTask("d1", "w1", "r1", 12, t2)},
					}, nil),
				)
				td.mockManagerFactory.EXPECT().initializeExecutionManager(gomock.Any()).Return(executionManager, nil)
			},
			wantOutput: `{"shard_id":1934,"task_type":2,"task_id":10,"task_timestamp":1740823200000000000,"domain_id":"d2","workflow_id":"w2","run_id":"r2"}` + "\n" +
				`{"shard_id":1934,"task_type":2,"task_id":11,"task_timestamp":1740823200000000000,"domain_id":"d1","workflow_id":"w1","run_id":"r1"}` + "\n" +
				`{"shard_id":1934,"task_type":2,"task_id":12,"task_timestamp":1740823260000000000,"domain_id":"d1","workflow_id":"w1","run_id":"r1"}` + "\n",
		},
		{
			name: "initialize execution manager fails",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 2),
				clitest.IntArgument(FlagPageSize, 2),
			},
			setup: func(td *cliTestData) {
				shardManager := persistence.NewMockShardManager(td.ctrl)
				shardManager.EXPECT().GetShard(gomock.Any(), gomock.Any()).Return(shardWithAckLevels, nil)
				td.mockManagerFactory.EXPECT().initializeShardManager(gomock.Any()).Return(shardManager, nil)
				td.mockManagerFactory.EXPECT().initializeExecutionManager(gomock.Any()).Return(nil, errors.New("no db"))
			},
			wantErr: "no db",
		},
		{
			name: "transfer with the ack level given",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 2),
				clitest.Int64Argument(FlagTaskID, 249),
				clitest.IntArgument(FlagPageSize, 2),
			},
			setup: func(td *cliTestData) {
				shardManager := persistence.NewMockShardManager(td.ctrl)
				shardManager.EXPECT().GetShard(gomock.Any(), gomock.Any()).Return(shardWithAckLevels, nil)
				td.mockManagerFactory.EXPECT().initializeShardManager(gomock.Any()).Return(shardManager, nil)

				executionManager := persistence.NewMockExecutionManager(td.ctrl)
				executionManager.EXPECT().GetHistoryTasks(gomock.Any(), &persistence.GetHistoryTasksRequest{
					ShardID:             common.Ptr(shardID),
					TaskCategory:        persistence.HistoryTaskCategoryTransfer,
					InclusiveMinTaskKey: persistence.MinimumHistoryTaskKey,
					ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(250),
					PageSize:            2,
				}).Return(&persistence.GetHistoryTasksResponse{
					Tasks: []persistence.Task{transferTask("d1", "w1", "r1", 10, t1)},
				}, nil)
				td.mockManagerFactory.EXPECT().initializeExecutionManager(gomock.Any()).Return(executionManager, nil)
			},
			wantOutput: `{"shard_id":1934,"task_type":2,"task_id":10,"task_timestamp":1740823200000000000,"domain_id":"d1","workflow_id":"w1","run_id":"r1"}` + "\n",
		},
		{
			name: "timer with a key below the ack level uses task ID 0",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 3),
				clitest.Int64Argument(FlagTaskVisibilityTimestamp, ackTime.UnixNano()),
				clitest.IntArgument(FlagPageSize, 2),
			},
			setup: func(td *cliTestData) {
				shardManager := persistence.NewMockShardManager(td.ctrl)
				shardManager.EXPECT().GetShard(gomock.Any(), gomock.Any()).Return(shardWithAckLevels, nil)
				td.mockManagerFactory.EXPECT().initializeShardManager(gomock.Any()).Return(shardManager, nil)

				executionManager := persistence.NewMockExecutionManager(td.ctrl)
				executionManager.EXPECT().GetHistoryTasks(gomock.Any(), &persistence.GetHistoryTasksRequest{
					ShardID:             common.Ptr(shardID),
					TaskCategory:        persistence.HistoryTaskCategoryTimer,
					InclusiveMinTaskKey: persistence.MinimumHistoryTaskKey,
					ExclusiveMaxTaskKey: persistence.NewHistoryTaskKey(ackTime, 0),
					PageSize:            2,
				}).Return(&persistence.GetHistoryTasksResponse{
					Tasks: []persistence.Task{timerTask("d1", "w1", "r1", t1)},
				}, nil)
				td.mockManagerFactory.EXPECT().initializeExecutionManager(gomock.Any()).Return(executionManager, nil)
			},
			wantOutput: `{"shard_id":1934,"task_type":3,"task_id":0,"task_timestamp":1740823200000000000,"domain_id":"d1","workflow_id":"w1","run_id":"r1"}` + "\n",
		},
		{
			name: "no tasks below the ack level",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 2),
				clitest.IntArgument(FlagPageSize, 2),
			},
			setup: func(td *cliTestData) {
				shardManager := persistence.NewMockShardManager(td.ctrl)
				shardManager.EXPECT().GetShard(gomock.Any(), gomock.Any()).Return(shardWithAckLevels, nil)
				td.mockManagerFactory.EXPECT().initializeShardManager(gomock.Any()).Return(shardManager, nil)

				executionManager := persistence.NewMockExecutionManager(td.ctrl)
				executionManager.EXPECT().GetHistoryTasks(gomock.Any(), gomock.Any()).Return(&persistence.GetHistoryTasksResponse{}, nil)
				td.mockManagerFactory.EXPECT().initializeExecutionManager(gomock.Any()).Return(executionManager, nil)
			},
			wantOutput: "",
		},
		{
			name: "get history tasks fails",
			args: []clitest.CliArgument{
				clitest.IntArgument(FlagShardID, shardID),
				clitest.IntArgument(FlagTaskType, 2),
				clitest.IntArgument(FlagPageSize, 2),
			},
			setup: func(td *cliTestData) {
				shardManager := persistence.NewMockShardManager(td.ctrl)
				shardManager.EXPECT().GetShard(gomock.Any(), gomock.Any()).Return(shardWithAckLevels, nil)
				td.mockManagerFactory.EXPECT().initializeShardManager(gomock.Any()).Return(shardManager, nil)

				executionManager := persistence.NewMockExecutionManager(td.ctrl)
				executionManager.EXPECT().GetHistoryTasks(gomock.Any(), gomock.Any()).Return(nil, errors.New("read failed"))
				td.mockManagerFactory.EXPECT().initializeExecutionManager(gomock.Any()).Return(executionManager, nil)
			},
			wantErr: "read failed",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := newCLITestData(t)
			if tt.setup != nil {
				tt.setup(td)
			}

			err := AdminScanTasksBelowAck(clitest.NewCLIContext(t, td.app, tt.args...))

			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantOutput, td.consoleOutput())
		})
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

func TestScanTasksErrors(t *testing.T) {
	tests := []struct {
		name    string
		args    []clitest.CliArgument
		output  io.Writer
		setup   func(executionManager *persistence.MockExecutionManager)
		wantErr string
	}{
		{
			name:    "context fails",
			args:    []clitest.CliArgument{clitest.StringArgument(FlagJWTPrivateKey, "/nonexistent/key.pem")},
			output:  &bytes.Buffer{},
			wantErr: "error populate context",
		},
		{
			name:   "write fails",
			output: failingWriter{},
			setup: func(executionManager *persistence.MockExecutionManager) {
				executionManager.EXPECT().GetHistoryTasks(gomock.Any(), gomock.Any()).Return(&persistence.GetHistoryTasksResponse{
					Tasks: []persistence.Task{&persistence.UserTimerTask{}},
				}, nil)
			},
			wantErr: "write failed",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			td := newCLITestData(t)
			executionManager := persistence.NewMockExecutionManager(td.ctrl)
			if tt.setup != nil {
				tt.setup(executionManager)
			}
			args := append(tt.args, clitest.IntArgument(FlagPageSize, 2))

			err := scanTasks(clitest.NewCLIContext(t, td.app, args...), executionManager, tt.output,
				1, 3, persistence.HistoryTaskCategoryTimer, persistence.NewHistoryTaskKey(time.Unix(0, 1), 0))

			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

// catches flags that clash with the DB flags
func TestAdminScanTasksBelowAckFlags(t *testing.T) {
	td := newCLITestData(t)
	err := clitest.RunCommandLine(t, td.app, "cadence admin shard scanTasksBelowAck --task_type 2")
	require.ErrorContains(t, err, "Required flag not found")
}
