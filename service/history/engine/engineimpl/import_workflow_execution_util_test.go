package engineimpl

import (
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/execution"
)

const testImportRequestID = "4e8f3b54-2d6c-4a5e-9b1f-6c2a7d9e0f13"

func TestImportPageToken(t *testing.T) {
	token := &importPageToken{
		DomainID:            "domain-id",
		WorkflowID:          "workflow-id",
		RunID:               "run-id",
		NextExpectedEventID: 7,
		SourceTaskList:      "source-task-list",
		SourceExecution:     &types.WorkflowExecution{WorkflowID: "source-workflow-id", RunID: "source-run-id"},
	}
	data, err := serializeImportPageToken(token)
	require.NoError(t, err)

	tests := map[string]struct {
		data       []byte
		domainID   string
		workflowID string
		wantToken  *importPageToken
		wantErr    error
	}{
		"success: valid token": {
			data:       data,
			domainID:   "domain-id",
			workflowID: "workflow-id",
			wantToken:  token,
		},
		"error: token of another domain": {
			data:       data,
			domainID:   "other-domain-id",
			workflowID: "workflow-id",
			wantErr:    errImportInvalidPageToken,
		},
		"error: token of another workflow ID": {
			data:       data,
			domainID:   "domain-id",
			workflowID: "other-workflow-id",
			wantErr:    errImportInvalidPageToken,
		},
		"error: token that is not JSON": {
			data:       []byte("not a token"),
			domainID:   "domain-id",
			workflowID: "workflow-id",
			wantErr:    errImportInvalidPageToken,
		},
		"error: token without a run ID": {
			data:       []byte(`{"domainID":"domain-id","workflowID":"workflow-id","sourceExecution":{"workflowId":"w","runId":"r"}}`),
			domainID:   "domain-id",
			workflowID: "workflow-id",
			wantErr:    errImportInvalidPageToken,
		},
		"error: token without a source execution": {
			data:       []byte(`{"domainID":"domain-id","workflowID":"workflow-id","runID":"run-id"}`),
			domainID:   "domain-id",
			workflowID: "workflow-id",
			wantErr:    errImportInvalidPageToken,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := deserializeImportPageToken(tc.data, tc.domainID, tc.workflowID)
			assert.Equal(t, tc.wantErr, err)
			assert.Equal(t, tc.wantToken, got)
		})
	}
}

func TestValidateImportStartParameters(t *testing.T) {
	valid := func() *types.ImportWorkflowStartParameters {
		return &types.ImportWorkflowStartParameters{
			SourceExecution:   &types.WorkflowExecution{WorkflowID: "source-workflow-id", RunID: "source-run-id"},
			ImportLastEventID: 5,
			RequestID:         testImportRequestID,
			ExportVersion:     constants.ExportVersion,
		}
	}
	tests := map[string]struct {
		parameters func() *types.ImportWorkflowStartParameters
		wantErr    error
	}{
		"success: valid parameters": {
			parameters: valid,
		},
		"error: no parameters": {
			parameters: func() *types.ImportWorkflowStartParameters { return nil },
			wantErr:    errImportStartParamsNotSet,
		},
		"error: request ID is not a UUID": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := valid()
				p.RequestID = "request-id"
				return p
			},
			wantErr: errImportInvalidRequestID,
		},
		"error: no source execution": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := valid()
				p.SourceExecution = nil
				return p
			},
			wantErr: errImportSourceNotSet,
		},
		"error: source execution without a run ID": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := valid()
				p.SourceExecution.RunID = ""
				return p
			},
			wantErr: errImportSourceNotSet,
		},
		"error: no import last event ID": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := valid()
				p.ImportLastEventID = 0
				return p
			},
			wantErr: errImportLastEventIDNotSet,
		},
		"error: no export version": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := valid()
				p.ExportVersion = 0
				return p
			},
			wantErr: errImportExportVersion,
		},
		"error: export version older than the oldest supported version": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := valid()
				p.ExportVersion = constants.MinImportExportVersion - 1
				return p
			},
			wantErr: errImportExportVersion,
		},
		"error: export version newer than this server": {
			parameters: func() *types.ImportWorkflowStartParameters {
				p := valid()
				p.ExportVersion = constants.ExportVersion + 1
				return p
			},
			wantErr: errImportExportVersion,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.wantErr, validateImportStartParameters(tc.parameters()))
		})
	}
}

func TestDeserializeImportBatches(t *testing.T) {
	events := []*types.HistoryEvent{{ID: 1, EventType: types.EventTypeWorkflowExecutionStarted.Ptr()}}
	blob := serializeImportBatch(t, events)

	tests := map[string]struct {
		blobs       []*types.DataBlob
		wantBatches int
		wantErr     bool
	}{
		"success: no blobs": {
			blobs: nil,
		},
		"success: blob with a valid checksum": {
			blobs:       []*types.DataBlob{blob},
			wantBatches: 1,
		},
		"error: blob without a checksum": {
			blobs:   []*types.DataBlob{withChecksum(blob, nil)},
			wantErr: true,
		},
		"error: blob with a wrong checksum": {
			blobs:   []*types.DataBlob{withChecksum(blob, []byte{1, 2, 3, 4})},
			wantErr: true,
		},
		"error: blob with a checksum of a wrong length": {
			blobs:   []*types.DataBlob{withChecksum(blob, []byte{1, 2})},
			wantErr: true,
		},
		"error: blob that is not set": {
			blobs:   []*types.DataBlob{nil},
			wantErr: true,
		},
		"error: blob that cannot be deserialized": {
			blobs:   []*types.DataBlob{withValidChecksum(&types.DataBlob{EncodingType: types.EncodingTypeThriftRW.Ptr(), Data: []byte("not events")})},
			wantErr: true,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			batches, err := deserializeImportBatches(tc.blobs)
			if tc.wantErr {
				assert.IsType(t, &types.BadRequestError{}, err)
				return
			}
			require.NoError(t, err)
			assert.Len(t, batches, tc.wantBatches)
		})
	}
}

func TestValidateImportBatches(t *testing.T) {
	started := importEvent(1, types.EventTypeWorkflowExecutionStarted)
	startedNoAttributes := importEvent(1, types.EventTypeWorkflowExecutionStarted)
	startedNoAttributes.WorkflowExecutionStartedEventAttributes = nil
	startedLater := importEvent(3, types.EventTypeWorkflowExecutionStarted)
	decisionScheduled := importEvent(2, types.EventTypeDecisionTaskScheduled)
	decisionScheduledNoAttributes := importEvent(2, types.EventTypeDecisionTaskScheduled)
	decisionScheduledNoAttributes.DecisionTaskScheduledEventAttributes = nil
	noType := importEvent(2, types.EventTypeDecisionTaskScheduled)
	noType.EventType = nil
	decisionStarted := importEvent(3, types.EventTypeDecisionTaskStarted)
	decisionCompleted := importEvent(4, types.EventTypeDecisionTaskCompleted)
	completed := importEvent(5, types.EventTypeWorkflowExecutionCompleted)

	tests := map[string]struct {
		batches           [][]*types.HistoryEvent
		importLastEventID int64
		wantErr           bool
	}{
		"success: contiguous batches before the last event": {
			batches:           [][]*types.HistoryEvent{{started, decisionScheduled}},
			importLastEventID: 5,
		},
		"success: batches that end with a decision start": {
			batches:           [][]*types.HistoryEvent{{started, decisionScheduled}, {decisionStarted}},
			importLastEventID: 3,
		},
		"success: batches that end with the close event": {
			batches:           [][]*types.HistoryEvent{{started, decisionScheduled}, {decisionStarted}, {decisionCompleted, completed}},
			importLastEventID: 5,
		},
		"error: empty batch": {
			batches:           [][]*types.HistoryEvent{{}},
			importLastEventID: 5,
			wantErr:           true,
		},
		"error: event that is not set": {
			batches:           [][]*types.HistoryEvent{{nil}},
			importLastEventID: 5,
			wantErr:           true,
		},
		"error: started event with no attributes": {
			batches:           [][]*types.HistoryEvent{{startedNoAttributes, decisionScheduled}},
			importLastEventID: 5,
			wantErr:           true,
		},
		"error: event with no attributes for its type": {
			batches:           [][]*types.HistoryEvent{{started, decisionScheduledNoAttributes}},
			importLastEventID: 5,
			wantErr:           true,
		},
		"error: event with no type": {
			batches:           [][]*types.HistoryEvent{{started, noType}},
			importLastEventID: 5,
			wantErr:           true,
		},
		"error: started event that is not the first event": {
			batches:           [][]*types.HistoryEvent{{started, decisionScheduled}, {startedLater}},
			importLastEventID: 5,
			wantErr:           true,
		},
		"error: gap between batches": {
			batches:           [][]*types.HistoryEvent{{started}, {decisionStarted}},
			importLastEventID: 5,
			wantErr:           true,
		},
		"error: event after the last event of the import": {
			batches:           [][]*types.HistoryEvent{{started, decisionScheduled}, {decisionStarted}},
			importLastEventID: 2,
			wantErr:           true,
		},
		"error: close event before the last event of the import": {
			batches:           [][]*types.HistoryEvent{{decisionCompleted, completed}},
			importLastEventID: 7,
			wantErr:           true,
		},
		"error: last event of the import that is not a valid end": {
			batches:           [][]*types.HistoryEvent{{started, decisionScheduled}},
			importLastEventID: 2,
			wantErr:           true,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := validateImportBatches(tc.batches, tc.importLastEventID)
			if tc.wantErr {
				assert.IsType(t, &types.BadRequestError{}, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestRewriteImportStartEvent(t *testing.T) {
	importTime := time.Unix(1000, 0)
	source := &types.WorkflowExecution{WorkflowID: "source-workflow-id", RunID: "source-run-id"}

	tests := map[string]struct {
		attributes     *types.WorkflowExecutionStartedEventAttributes
		parameters     *types.ImportWorkflowStartParameters
		wantAttributes *types.WorkflowExecutionStartedEventAttributes
	}{
		"success: import values replace the values of the source": {
			attributes: &types.WorkflowExecutionStartedEventAttributes{
				TaskList:                            &types.TaskList{Name: "source-task-list"},
				ExecutionStartToCloseTimeoutSeconds: common.Int32Ptr(10),
				FirstExecutionRunID:                 "source-first-run-id",
				OriginalExecutionRunID:              "source-original-run-id",
				PrevAutoResetPoints:                 &types.ResetPoints{},
				PartitionConfig:                     map[string]string{"isolation-group": "zone"},
				ActiveClusterSelectionPolicy:        &types.ActiveClusterSelectionPolicy{},
				ImportSourceExecution:               &types.WorkflowExecution{WorkflowID: "earlier", RunID: "earlier"},
				ImportLastEventID:                   common.Int64Ptr(99),
				RequestID:                           "earlier-request-id",
			},
			parameters: &types.ImportWorkflowStartParameters{
				SourceExecution:   source,
				ImportLastEventID: 5,
				RequestID:         testImportRequestID,
			},
			wantAttributes: &types.WorkflowExecutionStartedEventAttributes{
				TaskList:                            &types.TaskList{Name: "source-task-list"},
				ExecutionStartToCloseTimeoutSeconds: common.Int32Ptr(10),
				FirstExecutionRunID:                 "new-run-id",
				OriginalExecutionRunID:              "new-run-id",
				ImportSourceExecution:               source,
				ImportTimestamp:                     common.Int64Ptr(importTime.UnixNano()),
				ImportLastEventID:                   common.Int64Ptr(5),
				RequestID:                           testImportRequestID,
			},
		},
		"success: task list and timeout overrides": {
			attributes: &types.WorkflowExecutionStartedEventAttributes{
				TaskList:                            &types.TaskList{Name: "source-task-list"},
				ExecutionStartToCloseTimeoutSeconds: common.Int32Ptr(10),
			},
			parameters: &types.ImportWorkflowStartParameters{
				SourceExecution:                 source,
				ImportLastEventID:               5,
				RequestID:                       testImportRequestID,
				TaskList:                        "target-task-list",
				WorkflowExecutionTimeoutSeconds: common.Int32Ptr(20),
			},
			wantAttributes: &types.WorkflowExecutionStartedEventAttributes{
				TaskList:                            &types.TaskList{Name: "target-task-list", Kind: types.TaskListKindNormal.Ptr()},
				ExecutionStartToCloseTimeoutSeconds: common.Int32Ptr(20),
				FirstExecutionRunID:                 "new-run-id",
				OriginalExecutionRunID:              "new-run-id",
				ImportSourceExecution:               source,
				ImportTimestamp:                     common.Int64Ptr(importTime.UnixNano()),
				ImportLastEventID:                   common.Int64Ptr(5),
				RequestID:                           testImportRequestID,
			},
		},
		"success: retry expiration starts again at the import": {
			attributes: &types.WorkflowExecutionStartedEventAttributes{
				RetryPolicy:         &types.RetryPolicy{ExpirationIntervalInSeconds: 60},
				ExpirationTimestamp: common.Int64Ptr(1),
			},
			parameters: &types.ImportWorkflowStartParameters{
				SourceExecution:   source,
				ImportLastEventID: 5,
				RequestID:         testImportRequestID,
			},
			wantAttributes: &types.WorkflowExecutionStartedEventAttributes{
				RetryPolicy:            &types.RetryPolicy{ExpirationIntervalInSeconds: 60},
				ExpirationTimestamp:    common.Int64Ptr(importTime.Add(time.Minute).UnixNano()),
				FirstExecutionRunID:    "new-run-id",
				OriginalExecutionRunID: "new-run-id",
				ImportSourceExecution:  source,
				ImportTimestamp:        common.Int64Ptr(importTime.UnixNano()),
				ImportLastEventID:      common.Int64Ptr(5),
				RequestID:              testImportRequestID,
			},
		},
		"success: retry expiration without an interval is removed": {
			attributes: &types.WorkflowExecutionStartedEventAttributes{
				RetryPolicy:         &types.RetryPolicy{},
				ExpirationTimestamp: common.Int64Ptr(1),
			},
			parameters: &types.ImportWorkflowStartParameters{
				SourceExecution:   source,
				ImportLastEventID: 5,
				RequestID:         testImportRequestID,
			},
			wantAttributes: &types.WorkflowExecutionStartedEventAttributes{
				RetryPolicy:            &types.RetryPolicy{},
				FirstExecutionRunID:    "new-run-id",
				OriginalExecutionRunID: "new-run-id",
				ImportSourceExecution:  source,
				ImportTimestamp:        common.Int64Ptr(importTime.UnixNano()),
				ImportLastEventID:      common.Int64Ptr(5),
				RequestID:              testImportRequestID,
			},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			event := &types.HistoryEvent{ID: 1, WorkflowExecutionStartedEventAttributes: tc.attributes}
			rewriteImportStartEvent(event, tc.parameters, "new-run-id", importTime)
			assert.Equal(t, tc.wantAttributes, event.WorkflowExecutionStartedEventAttributes)
		})
	}
}

func TestRewriteImportEvents(t *testing.T) {
	events := []*types.HistoryEvent{
		{
			ID:        2,
			Version:   1,
			TaskID:    100,
			EventType: types.EventTypeDecisionTaskScheduled.Ptr(),
			DecisionTaskScheduledEventAttributes: &types.DecisionTaskScheduledEventAttributes{
				TaskList: &types.TaskList{Name: "sticky-task-list", Kind: types.TaskListKindSticky.Ptr()},
			},
		},
		{
			ID:        5,
			Version:   1,
			TaskID:    101,
			EventType: types.EventTypeActivityTaskScheduled.Ptr(),
			ActivityTaskScheduledEventAttributes: &types.ActivityTaskScheduledEventAttributes{
				TaskList: &types.TaskList{Name: "source-task-list", Kind: types.TaskListKindNormal.Ptr()},
			},
		},
		{
			ID:        6,
			Version:   1,
			TaskID:    102,
			EventType: types.EventTypeActivityTaskScheduled.Ptr(),
			ActivityTaskScheduledEventAttributes: &types.ActivityTaskScheduledEventAttributes{
				TaskList: &types.TaskList{Name: "other-task-list"},
			},
		},
	}

	rewriteImportEvents(events, 10, "source-task-list", "target-task-list")

	for _, event := range events {
		assert.Equal(t, int64(10), event.Version)
		assert.Equal(t, constants.EmptyEventTaskID, event.TaskID)
	}
	assert.Equal(t, &types.TaskList{Name: "target-task-list", Kind: types.TaskListKindNormal.Ptr()}, events[0].DecisionTaskScheduledEventAttributes.TaskList)
	assert.Equal(t, &types.TaskList{Name: "target-task-list", Kind: types.TaskListKindNormal.Ptr()}, events[1].ActivityTaskScheduledEventAttributes.TaskList)
	assert.Equal(t, &types.TaskList{Name: "other-task-list"}, events[2].ActivityTaskScheduledEventAttributes.TaskList)
}

func TestImportApplyError(t *testing.T) {
	tests := map[string]struct {
		err        error
		wantSame   bool
		wantIsType error
	}{
		"success: service busy stays the same": {
			err:      &types.ServiceBusyError{},
			wantSame: true,
		},
		"success: shard ownership lost stays the same": {
			err:      &types.ShardOwnershipLostError{},
			wantSame: true,
		},
		"success: deadline exceeded stays the same": {
			err:      context.DeadlineExceeded,
			wantSame: true,
		},
		"success: canceled stays the same": {
			err:      context.Canceled,
			wantSame: true,
		},
		"success: other error becomes a bad request": {
			err:        errors.New("unknown event"),
			wantIsType: &types.BadRequestError{},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			got := importApplyError(tc.err)
			if tc.wantSame {
				assert.Equal(t, tc.err, got)
			} else {
				assert.IsType(t, tc.wantIsType, got)
			}
		})
	}
}

func TestValidateImportEvents(t *testing.T) {
	tests := map[string]struct {
		event       *types.HistoryEvent
		wantErr     error
		wantErrType error
	}{
		"success: valid started event": {
			event: testImportFirstBatch()[0],
		},
		"error: workflow type that is too long": {
			event: func() *types.HistoryEvent {
				event := testImportFirstBatch()[0]
				event.WorkflowExecutionStartedEventAttributes.WorkflowType.Name = strings.Repeat("a", 1001)
				return event
			}(),
			wantErr: errImportWorkflowTypeTooLong,
		},
		"error: task list that is too long": {
			event: func() *types.HistoryEvent {
				event := testImportFirstBatch()[0]
				event.WorkflowExecutionStartedEventAttributes.TaskList.Name = strings.Repeat("a", 1001)
				return event
			}(),
			wantErr: errImportTaskListTooLong,
		},
		"error: upsert of a search attribute that is not valid": {
			event: &types.HistoryEvent{
				ID:        5,
				EventType: types.EventTypeUpsertWorkflowSearchAttributes.Ptr(),
				UpsertWorkflowSearchAttributesEventAttributes: &types.UpsertWorkflowSearchAttributesEventAttributes{
					SearchAttributes: &types.SearchAttributes{IndexedFields: map[string][]byte{"NotAValidKey": []byte(`"value"`)}},
				},
			},
			wantErrType: &types.BadRequestError{},
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			engine := &historyEngineImpl{
				config:        config.NewForTest(),
				logger:        log.NewNoop(),
				metricsClient: metrics.NewNoopMetricsClient(),
			}
			err := engine.validateImportEvents([]*types.HistoryEvent{tc.event}, "test-domain")
			if tc.wantErrType != nil {
				assert.IsType(t, tc.wantErrType, err)
				return
			}
			assert.Equal(t, tc.wantErr, err)
		})
	}
}

func TestIsImportAborted(t *testing.T) {
	abortEvent := &types.HistoryEvent{
		ID:        6,
		EventType: types.EventTypeWorkflowExecutionTerminated.Ptr(),
		WorkflowExecutionTerminatedEventAttributes: &types.WorkflowExecutionTerminatedEventAttributes{
			Identity: execution.ImportIdentity,
		},
	}
	completedEvent := importEvent(6, types.EventTypeWorkflowExecutionCompleted)

	tests := map[string]struct {
		state               int
		closeEvent          *types.HistoryEvent
		closeEventErr       error
		nextExpectedEventID int64
		batches             [][]*types.HistoryEvent
		want                bool
		wantErr             bool
	}{
		"aborted: zombie": {
			state: persistence.WorkflowStateZombie,
			want:  true,
		},
		"not aborted: running run": {
			state: persistence.WorkflowStateRunning,
		},
		"not aborted: completed run with a close event that is not an abort": {
			state:               persistence.WorkflowStateCompleted,
			closeEvent:          completedEvent,
			nextExpectedEventID: 6,
		},
		"aborted: abort at or after the next expected event": {
			state:               persistence.WorkflowStateCompleted,
			closeEvent:          abortEvent,
			nextExpectedEventID: 6,
			want:                true,
		},
		"not aborted: abort that an earlier page imported": {
			state:               persistence.WorkflowStateCompleted,
			closeEvent:          abortEvent,
			nextExpectedEventID: 7,
		},
		"not aborted: abort that the batches of the request have": {
			state:               persistence.WorkflowStateCompleted,
			closeEvent:          abortEvent,
			nextExpectedEventID: 6,
			batches:             [][]*types.HistoryEvent{{abortEvent}},
		},
		"aborted: abort where the batches of the request have another event": {
			state:               persistence.WorkflowStateCompleted,
			closeEvent:          abortEvent,
			nextExpectedEventID: 6,
			batches:             [][]*types.HistoryEvent{{completedEvent}},
			want:                true,
		},
		"error: close event read fails": {
			state:         persistence.WorkflowStateCompleted,
			closeEventErr: errors.New("read failed"),
			wantErr:       true,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mutableState := execution.NewMockMutableState(ctrl)
			mutableState.EXPECT().GetExecutionInfo().Return(&persistence.WorkflowExecutionInfo{State: tc.state}).AnyTimes()
			if tc.state == persistence.WorkflowStateCompleted {
				mutableState.EXPECT().GetCompletionEvent(gomock.Any()).Return(tc.closeEvent, tc.closeEventErr)
			}

			got, err := isImportAborted(context.Background(), mutableState, tc.nextExpectedEventID, tc.batches)
			if tc.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// importEvent returns an event of the type with empty attributes of that type
func importEvent(id int64, eventType types.EventType) *types.HistoryEvent {
	event := &types.HistoryEvent{ID: id, EventType: eventType.Ptr()}
	attributes := reflect.ValueOf(event).Elem().FieldByName(eventType.String() + "EventAttributes")
	attributes.Set(reflect.New(attributes.Type().Elem()))
	return event
}

func serializeImportBatch(t *testing.T, events []*types.HistoryEvent) *types.DataBlob {
	blob, err := persistence.NewPayloadSerializer().SerializeBatchEvents(events, constants.EncodingTypeThriftRW)
	require.NoError(t, err)
	return withValidChecksum(blob.ToInternal())
}

// withValidChecksum sets the CRC32 checksum of the data, the same as export.
func withValidChecksum(blob *types.DataBlob) *types.DataBlob {
	checksum := make([]byte, 4)
	binary.LittleEndian.PutUint32(checksum, crc32.ChecksumIEEE(blob.Data))
	return withChecksum(blob, checksum)
}

func withChecksum(blob *types.DataBlob, checksum []byte) *types.DataBlob {
	return &types.DataBlob{EncodingType: blob.EncodingType, Data: blob.Data, Checksum: checksum}
}
