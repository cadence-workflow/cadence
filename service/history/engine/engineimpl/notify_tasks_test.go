package engineimpl

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/cluster"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/log/testlogger"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	hcommon "github.com/uber/cadence/service/history/common"
	"github.com/uber/cadence/service/history/events"
	"github.com/uber/cadence/service/history/queue"
	"github.com/uber/cadence/service/history/shard"
)

func TestHydrateReplicationTask(t *testing.T) {
	workflowIdentifier := persistence.WorkflowIdentifier{
		DomainID:   "domain-id",
		WorkflowID: "workflow-id",
		RunID:      "run-id",
	}
	taskData := persistence.TaskData{
		TaskID:              1,
		Version:             10,
		VisibilityTimestamp: time.Unix(0, 100),
	}
	exec := &persistence.WorkflowExecutionInfo{
		DomainID:   "domain-id",
		WorkflowID: "workflow-id",
		RunID:      "run-id",
		State:      persistence.WorkflowStateRunning,
	}
	versionHistories := &persistence.VersionHistories{
		Histories: []*persistence.VersionHistory{
			{
				BranchToken: []byte("branch-token"),
				Items:       []*persistence.VersionHistoryItem{{EventID: 5, Version: 10}},
			},
		},
	}
	activityTime := time.Unix(0, 200)
	activities := map[int64]*persistence.ActivityInfo{
		7: {
			Version:                  10,
			ScheduleID:               7,
			ScheduledTime:            activityTime,
			StartedID:                constants.EmptyEventID,
			LastHeartBeatUpdatedTime: activityTime,
			Attempt:                  1,
		},
	}
	history := events.PersistedBlobs{
		{
			DataBlob:     persistence.DataBlob{Encoding: constants.EncodingTypeJSON, Data: []byte("events")},
			BranchToken:  []byte("branch-token"),
			FirstEventID: 5,
		},
	}

	testCases := []struct {
		name     string
		task     persistence.Task
		wantTask *types.ReplicationTask
		wantErr  bool
	}{
		{
			name: "Valid: history task",
			task: &persistence.HistoryReplicationTask{
				WorkflowIdentifier: workflowIdentifier,
				TaskData:           taskData,
				FirstEventID:       5,
				NextEventID:        6,
				BranchToken:        []byte("branch-token"),
			},
			wantTask: &types.ReplicationTask{
				TaskType:     types.ReplicationTaskTypeHistoryV2.Ptr(),
				SourceTaskID: 1,
				CreationTime: common.Ptr(int64(100)),
				HistoryTaskV2Attributes: &types.HistoryTaskV2Attributes{
					DomainID:            "domain-id",
					WorkflowID:          "workflow-id",
					RunID:               "run-id",
					VersionHistoryItems: []*types.VersionHistoryItem{{EventID: 5, Version: 10}},
					Events: &types.DataBlob{
						EncodingType: types.EncodingTypeJSON.Ptr(),
						Data:         []byte("events"),
					},
				},
			},
		},
		{
			name: "Valid: sync activity task",
			task: &persistence.SyncActivityTask{
				WorkflowIdentifier: workflowIdentifier,
				TaskData:           taskData,
				ScheduledID:        7,
			},
			wantTask: &types.ReplicationTask{
				TaskType:     types.ReplicationTaskTypeSyncActivity.Ptr(),
				SourceTaskID: 1,
				CreationTime: common.Ptr(int64(100)),
				SyncActivityTaskAttributes: &types.SyncActivityTaskAttributes{
					DomainID:          "domain-id",
					WorkflowID:        "workflow-id",
					RunID:             "run-id",
					Version:           10,
					ScheduledID:       7,
					ScheduledTime:     common.Ptr(int64(200)),
					StartedID:         constants.EmptyEventID,
					LastHeartbeatTime: common.Ptr(int64(200)),
					Attempt:           1,
					LastFailureReason: common.Ptr(""),
					VersionHistory: &types.VersionHistory{
						BranchToken: []byte("branch-token"),
						Items:       []*types.VersionHistoryItem{{EventID: 5, Version: 10}},
					},
				},
			},
		},
		{
			name: "Valid: failover marker task",
			task: &persistence.FailoverMarkerTask{
				DomainID: "domain-id",
				TaskData: taskData,
			},
			wantTask: &types.ReplicationTask{
				TaskType:     types.ReplicationTaskTypeFailoverMarker.Ptr(),
				SourceTaskID: 1,
				CreationTime: common.Ptr(int64(100)),
				FailoverMarkerAttributes: &types.FailoverMarkerAttributes{
					DomainID:        "domain-id",
					FailoverVersion: 10,
				},
			},
		},
		{
			name: "Valid: workflow preparing ended task",
			task: &persistence.WorkflowPreparingEndedTask{
				WorkflowIdentifier: workflowIdentifier,
				TaskData:           taskData,
			},
			wantTask: &types.ReplicationTask{
				TaskType:     types.ReplicationTaskTypeWorkflowPreparingEnded.Ptr(),
				SourceTaskID: 1,
				CreationTime: common.Ptr(int64(100)),
				WorkflowPreparingEndedTaskAttributes: &types.WorkflowPreparingEndedTaskAttributes{
					DomainID:   "domain-id",
					WorkflowID: "workflow-id",
					RunID:      "run-id",
					VersionHistory: &types.VersionHistory{
						BranchToken: []byte("branch-token"),
						Items:       []*types.VersionHistoryItem{{EventID: 5, Version: 10}},
					},
				},
			},
		},
		{
			name: "Invalid: unknown replication task",
			task: &persistence.DecisionTask{
				WorkflowIdentifier: workflowIdentifier,
				TaskData:           taskData,
			},
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			replicationTask, err := hydrateReplicationTask(tc.task, exec, versionHistories, activities, history)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantTask, replicationTask)
		})
	}
}

func TestNotifyNewVisibilityTasks(t *testing.T) {
	info := &hcommon.NotifyTaskInfo{
		Tasks: []persistence.Task{
			&persistence.RecordWorkflowStartedTask{
				TaskData: persistence.TaskData{
					TaskID:  1,
					Version: cluster.TestCurrentClusterInitialFailoverVersion,
				},
			},
		},
	}

	tests := map[string]struct {
		info                *hcommon.NotifyTaskInfo
		registerProcessor   bool
		wantClusterLookup   bool
		wantProcessorNotify bool
	}{
		"notifies the visibility processor": {
			info:                info,
			registerProcessor:   true,
			wantClusterLookup:   true,
			wantProcessorNotify: true,
		},
		"no tasks is a no-op": {
			info:              &hcommon.NotifyTaskInfo{},
			registerProcessor: true,
		},
		"missing visibility processor does not panic": {
			info:              info,
			wantClusterLookup: true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockShard := shard.NewMockContext(ctrl)
			if tc.wantClusterLookup {
				mockShard.EXPECT().GetClusterMetadata().Return(cluster.TestActiveClusterMetadata).Times(1)
			}
			queueProcessors := map[persistence.HistoryTaskCategory]queue.Processor{}
			if tc.registerProcessor {
				mockProcessor := queue.NewMockProcessor(ctrl)
				if tc.wantProcessorNotify {
					mockProcessor.EXPECT().NotifyNewTask(cluster.TestCurrentClusterName, tc.info).Times(1)
				}
				queueProcessors[persistence.HistoryTaskCategoryVisibility] = mockProcessor
			}
			e := &historyEngineImpl{
				shard:           mockShard,
				logger:          testlogger.New(t),
				throttledLogger: testlogger.New(t),
				queueProcessors: queueProcessors,
			}

			e.NotifyNewVisibilityTasks(tc.info)
		})
	}
}
