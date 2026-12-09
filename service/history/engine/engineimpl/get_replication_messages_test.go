package engineimpl

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
)

func TestConvertToReplicationTask(t *testing.T) {
	testCases := []struct {
		name     string
		taskInfo *types.ReplicationTaskInfo
		wantTask persistence.Task
		wantErr  bool
	}{
		{
			name: "Valid: history task",
			taskInfo: &types.ReplicationTaskInfo{
				DomainID:     "domain-id",
				WorkflowID:   "workflow-id",
				RunID:        "run-id",
				TaskType:     persistence.ReplicationTaskTypeHistory,
				TaskID:       1,
				Version:      10,
				FirstEventID: 5,
				NextEventID:  8,
			},
			wantTask: &persistence.HistoryReplicationTask{
				WorkflowIdentifier: persistence.WorkflowIdentifier{
					DomainID:   "domain-id",
					WorkflowID: "workflow-id",
					RunID:      "run-id",
				},
				TaskData: persistence.TaskData{
					TaskID:  1,
					Version: 10,
				},
				FirstEventID: 5,
				NextEventID:  8,
			},
		},
		{
			name: "Valid: sync activity task",
			taskInfo: &types.ReplicationTaskInfo{
				DomainID:    "domain-id",
				WorkflowID:  "workflow-id",
				RunID:       "run-id",
				TaskType:    persistence.ReplicationTaskTypeSyncActivity,
				TaskID:      1,
				Version:     10,
				ScheduledID: 7,
			},
			wantTask: &persistence.SyncActivityTask{
				WorkflowIdentifier: persistence.WorkflowIdentifier{
					DomainID:   "domain-id",
					WorkflowID: "workflow-id",
					RunID:      "run-id",
				},
				TaskData: persistence.TaskData{
					TaskID:  1,
					Version: 10,
				},
				ScheduledID: 7,
			},
		},
		{
			name: "Valid: failover marker task",
			taskInfo: &types.ReplicationTaskInfo{
				DomainID: "domain-id",
				TaskType: persistence.ReplicationTaskTypeFailoverMarker,
				TaskID:   1,
				Version:  10,
			},
			wantTask: &persistence.FailoverMarkerTask{
				DomainID: "domain-id",
				TaskData: persistence.TaskData{
					TaskID:  1,
					Version: 10,
				},
			},
		},
		{
			name: "Valid: workflow preparing ended task",
			taskInfo: &types.ReplicationTaskInfo{
				DomainID:   "domain-id",
				WorkflowID: "workflow-id",
				RunID:      "run-id",
				TaskType:   persistence.ReplicationTaskTypeWorkflowPreparingEnded,
				TaskID:     1,
				Version:    10,
			},
			wantTask: &persistence.WorkflowPreparingEndedTask{
				WorkflowIdentifier: persistence.WorkflowIdentifier{
					DomainID:   "domain-id",
					WorkflowID: "workflow-id",
					RunID:      "run-id",
				},
				TaskData: persistence.TaskData{
					TaskID:  1,
					Version: 10,
				},
			},
		},
		{
			name:     "Invalid: unsupported task type",
			taskInfo: &types.ReplicationTaskInfo{TaskType: -1},
			wantErr:  true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			task, err := convertToReplicationTask(tc.taskInfo)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.wantTask, task)
		})
	}
}
