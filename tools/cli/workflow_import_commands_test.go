package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gogo/protobuf/proto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/yarpc"
	"go.uber.org/yarpc/yarpcerrors"

	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	protomapper "github.com/uber/cadence/common/types/mapper/proto"
	"github.com/uber/cadence/tools/cli/clitest"
)

func TestImportWorkflow(t *testing.T) {
	setImportRetryInitialWait(t, 0)
	// three batches: events 1 and 2, event 3, and events 4 and 5
	batches := []*types.DataBlob{
		testEventBatch(t, 1, 2),
		testEventBatch(t, 3, 3),
		testEventBatch(t, 4, 5),
	}
	type importCall struct {
		check func(t *testing.T, req *types.ImportWorkflowExecutionRequest)
		resp  *types.ImportWorkflowExecutionResponse
		err   error
	}
	type completeCall struct {
		wantToken []byte
		err       error
	}
	response := func(token string, nextEventID int64) *types.ImportWorkflowExecutionResponse {
		return &types.ImportWorkflowExecutionResponse{
			Execution:   &types.WorkflowExecution{WorkflowID: "source-workflow-id", RunID: "new-run-id"},
			PageToken:   []byte(token),
			NextEventID: nextEventID,
		}
	}
	firstPage := func(wantBatches int) func(t *testing.T, req *types.ImportWorkflowExecutionRequest) {
		return func(t *testing.T, req *types.ImportWorkflowExecutionRequest) {
			assert.Nil(t, req.PageToken)
			require.NotNil(t, req.StartParameters)
			assert.Len(t, req.HistoryBatches, wantBatches)
		}
	}
	laterPage := func(wantToken string, wantFirstEventID int64, wantBatches int) func(t *testing.T, req *types.ImportWorkflowExecutionRequest) {
		return func(t *testing.T, req *types.ImportWorkflowExecutionRequest) {
			assert.Equal(t, []byte(wantToken), req.PageToken)
			assert.Nil(t, req.StartParameters)
			require.Len(t, req.HistoryBatches, wantBatches)
			assert.Equal(t, wantFirstEventID, testEventBatchFirstID(t, req.HistoryBatches[0]))
		}
	}

	runNotFoundErr := &types.EntityNotExistsError{Message: "not found"}

	tests := map[string]struct {
		args          []clitest.CliArgument
		file          []byte
		noFile        bool
		importCalls   []importCall
		completeCalls []completeCall
		wantError     string
	}{
		"success: one page and the complete call": {
			importCalls: []importCall{{
				check: func(t *testing.T, req *types.ImportWorkflowExecutionRequest) {
					assert.Equal(t, "test-domain", req.GetDomain())
					assert.Equal(t, "source-workflow-id", req.GetWorkflowID())
					assert.Len(t, req.HistoryBatches, 3)
					assert.Nil(t, req.PageToken)
					params := req.GetStartParameters()
					assert.Equal(t, testExportExecution, params.GetSourceExecution())
					assert.Equal(t, int64(5), params.GetImportLastEventID())
					assert.Equal(t, int32(constants.ExportVersion), params.GetExportVersion())
					assert.NotEmpty(t, params.GetRequestID())
					assert.Nil(t, params.WorkflowIDReusePolicy)
					assert.False(t, params.GetForceRestart())
					assert.Empty(t, params.GetTaskList())
					assert.Nil(t, params.WorkflowExecutionTimeoutSeconds)
				},
				resp: response("token1", 6),
			}},
			completeCalls: []completeCall{{wantToken: []byte("token1")}},
		},
		"success: all optional flags provided": {
			args: []clitest.CliArgument{
				clitest.StringArgument(FlagWorkflowID, "new-workflow-id"),
				clitest.IntArgument(FlagWorkflowIDReusePolicy, int(types.WorkflowIDReusePolicyTerminateIfRunning)),
				clitest.BoolArgument(FlagForce, true),
				clitest.StringArgument(FlagTaskList, "new-task-list"),
				clitest.IntArgument(FlagExecutionTimeout, 60),
			},
			importCalls: []importCall{{
				check: func(t *testing.T, req *types.ImportWorkflowExecutionRequest) {
					assert.Equal(t, "new-workflow-id", req.GetWorkflowID())
					params := req.GetStartParameters()
					assert.Equal(t, types.WorkflowIDReusePolicyTerminateIfRunning.Ptr(), params.WorkflowIDReusePolicy)
					assert.True(t, params.GetForceRestart())
					assert.Equal(t, "new-task-list", params.GetTaskList())
					assert.Equal(t, int32(60), params.GetWorkflowExecutionTimeoutSeconds())
				},
				resp: response("token1", 6),
			}},
			completeCalls: []completeCall{{wantToken: []byte("token1")}},
		},
		"success: page size splits the batches into pages": {
			args: []clitest.CliArgument{clitest.IntArgument(FlagPageSize, 2)},
			importCalls: []importCall{
				{check: firstPage(2), resp: response("token1", 4)},
				{check: laterPage("token1", 4, 1), resp: response("token2", 6)},
			},
			completeCalls: []completeCall{{wantToken: []byte("token2")}},
		},
		"success: import continues from the next event ID of a server that is behind": {
			args: []clitest.CliArgument{clitest.IntArgument(FlagPageSize, 2)},
			importCalls: []importCall{
				{check: firstPage(2), resp: response("token1", 4)},
				{check: laterPage("token1", 4, 1), resp: response("token2", 3)},
				{check: laterPage("token2", 3, 2), resp: response("token3", 6)},
			},
			completeCalls: []completeCall{{wantToken: []byte("token3")}},
		},
		"success: run not found on a later page starts the import again with the same request": {
			args: []clitest.CliArgument{clitest.IntArgument(FlagPageSize, 2)},
			importCalls: []importCall{
				{check: firstPage(2), resp: response("token1", 4)},
				{check: laterPage("token1", 4, 1), err: &types.EntityNotExistsError{Message: "not found"}},
				{check: firstPage(2), resp: response("token2", 4)},
				{check: laterPage("token2", 4, 1), resp: response("token3", 6)},
			},
			completeCalls: []completeCall{{wantToken: []byte("token3")}},
		},
		"success: import continues from the next event ID of a server that is ahead": {
			args: []clitest.CliArgument{clitest.IntArgument(FlagPageSize, 1)},
			importCalls: []importCall{
				{check: firstPage(1), resp: response("token1", 4)},
				{check: laterPage("token1", 4, 1), resp: response("token2", 6)},
			},
			completeCalls: []completeCall{{wantToken: []byte("token2")}},
		},
		"success: run not found on the complete call starts the import again with the same request": {
			importCalls: []importCall{
				{check: firstPage(3), resp: response("token1", 6)},
				{check: firstPage(3), resp: response("token2", 6)},
			},
			completeCalls: []completeCall{
				{wantToken: []byte("token1"), err: runNotFoundErr},
				{wantToken: []byte("token2")},
			},
		},
		"success: service busy error is retried": {
			importCalls: []importCall{
				{check: firstPage(3), err: &types.ServiceBusyError{Message: "busy"}},
				{check: firstPage(3), resp: response("token1", 6)},
			},
			completeCalls: []completeCall{{wantToken: []byte("token1")}},
		},
		"error: import that does not progress": {
			args: []clitest.CliArgument{clitest.IntArgument(FlagPageSize, 2)},
			importCalls: []importCall{
				{check: firstPage(2), resp: response("token1", 4)},
				{check: laterPage("token1", 4, 1), resp: response("token2", 4)},
			},
			wantError: "did not progress",
		},
		"error: next event ID that does not start a batch": {
			args: []clitest.CliArgument{clitest.IntArgument(FlagPageSize, 2)},
			importCalls: []importCall{
				{check: firstPage(2), resp: response("token1", 5)},
			},
			wantError: "no history batch that starts at event 5",
		},
		"error: retries are limited": {
			importCalls: func() []importCall {
				calls := make([]importCall, importMaxAttempts)
				for i := range calls {
					calls[i] = importCall{check: firstPage(3), err: &types.ServiceBusyError{Message: "busy"}}
				}
				return calls
			}(),
			wantError: "busy",
		},
		"error: restarts after run not found are limited": {
			importCalls: func() []importCall {
				calls := make([]importCall, importMaxRunNotFoundRestarts+1)
				for i := range calls {
					calls[i] = importCall{check: firstPage(3), resp: response("token1", 6)}
				}
				return calls
			}(),
			completeCalls: func() []completeCall {
				calls := make([]completeCall, importMaxRunNotFoundRestarts+1)
				for i := range calls {
					calls[i] = completeCall{wantToken: []byte("token1"), err: runNotFoundErr}
				}
				return calls
			}(),
			wantError: "the run of the import is not found",
		},
		"error: run not found on the first page is not a restart": {
			importCalls: []importCall{
				{check: firstPage(3), err: runNotFoundErr},
			},
			wantError: "not found",
		},
		"error: invalid reuse policy": {
			args:      []clitest.CliArgument{clitest.IntArgument(FlagWorkflowIDReusePolicy, 9)},
			wantError: "Invalid workflow ID reuse policy",
		},
		"error: bad request is not retried": {
			importCalls: []importCall{
				{check: firstPage(3), err: &types.BadRequestError{Message: "bad request"}},
			},
			wantError: "bad request",
		},
		"error: complete call that aborts the import": {
			importCalls: []importCall{{check: firstPage(3), resp: response("token1", 6)}},
			completeCalls: []completeCall{{
				wantToken: []byte("token1"),
				err:       &types.BadRequestError{Message: "The import is aborted, because the workflow has a parent workflow."},
			}},
			wantError: "The import is aborted",
		},
		"error: file that is not an export file": {
			file:      []byte("not an export file"),
			wantError: "Failed to read the export file",
		},
		"error: export file with no history batches": {
			file:      testExportFile(t, nil),
			wantError: "The export file is not valid",
		},
		"error: export file with no source run": {
			file:      testExportFileWithExecution(t, nil, batches),
			wantError: "the export file has no source workflow ID or run ID",
		},
		"error: input file that does not exist": {
			noFile:    true,
			wantError: "Failed to read the export file",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			td := newCLITestData(t)
			importIndex := 0
			requestIDs := map[string]bool{}
			td.mockFrontendClient.EXPECT().ImportWorkflowExecution(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, req *types.ImportWorkflowExecutionRequest, _ ...yarpc.CallOption) (*types.ImportWorkflowExecutionResponse, error) {
					require.Less(t, importIndex, len(tc.importCalls), "unexpected import call")
					call := tc.importCalls[importIndex]
					importIndex++
					if req.StartParameters != nil {
						requestIDs[req.StartParameters.GetRequestID()] = true
					}
					call.check(t, req)
					return call.resp, call.err
				}).Times(len(tc.importCalls))
			completeIndex := 0
			td.mockFrontendClient.EXPECT().CompleteImportWorkflowExecution(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, req *types.CompleteImportWorkflowExecutionRequest, _ ...yarpc.CallOption) (*types.CompleteImportWorkflowExecutionResponse, error) {
					require.Less(t, completeIndex, len(tc.completeCalls), "unexpected complete call")
					call := tc.completeCalls[completeIndex]
					completeIndex++
					assert.Equal(t, "test-domain", req.GetDomain())
					assert.Equal(t, call.wantToken, req.PageToken)
					if call.err != nil {
						return nil, call.err
					}
					return &types.CompleteImportWorkflowExecutionResponse{
						Execution: &types.WorkflowExecution{WorkflowID: req.GetWorkflowID(), RunID: "new-run-id"},
					}, nil
				}).Times(len(tc.completeCalls))

			file := tc.file
			if file == nil {
				file = testExportFile(t, batches)
			}
			inputFile := filepath.Join(t.TempDir(), "export")
			if !tc.noFile {
				require.NoError(t, os.WriteFile(inputFile, file, 0644))
			}
			args := append([]clitest.CliArgument{
				clitest.StringArgument(FlagDomain, "test-domain"),
				clitest.StringArgument(FlagInputFile, inputFile),
			}, tc.args...)
			err := ImportWorkflow(clitest.NewCLIContext(t, td.app, args...))
			// every first page of one command run has the same request ID
			assert.LessOrEqual(t, len(requestIDs), 1)
			if tc.wantError != "" {
				assert.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			assert.Contains(t, td.consoleOutput(), "run ID new-run-id")
		})
	}
}

func TestIsImportRetryableError(t *testing.T) {
	tests := map[string]struct {
		err  error
		want bool
	}{
		"retryable: service busy":           {err: &types.ServiceBusyError{}, want: true},
		"retryable: domain not active":      {err: &types.DomainNotActiveError{}, want: true},
		"retryable: internal service error": {err: &types.InternalServiceError{}, want: true},
		"retryable: context deadline":       {err: fmt.Errorf("call: %w", context.DeadlineExceeded), want: true},
		"retryable: yarpc unavailable":      {err: yarpcerrors.UnavailableErrorf("unavailable"), want: true},
		"retryable: yarpc deadline":         {err: yarpcerrors.DeadlineExceededErrorf("deadline"), want: true},
		"not retryable: bad request":        {err: &types.BadRequestError{}, want: false},
		"not retryable: entity not exists":  {err: &types.EntityNotExistsError{}, want: false},
		"not retryable: other error":        {err: errors.New("other"), want: false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, isImportRetryableError(tc.err))
		})
	}
}

func TestLoadImportBatches(t *testing.T) {
	tests := map[string]struct {
		blobs             []*types.DataBlob
		wantFirstEventIDs []int64
		wantLastEventID   int64
		wantError         string
	}{
		"success: first event ID of each batch and last event ID": {
			blobs:             []*types.DataBlob{testEventBatch(t, 1, 2), testEventBatch(t, 3, 5)},
			wantFirstEventIDs: []int64{1, 3},
			wantLastEventID:   5,
		},
		"error: no batches": {
			wantError: "no history batches",
		},
		"error: batch that is not set": {
			blobs:     []*types.DataBlob{testEventBatch(t, 1, 2), nil},
			wantError: "history batch 1 is not set",
		},
		"error: batch larger than the request limit": {
			blobs: []*types.DataBlob{{
				EncodingType: types.EncodingTypeThriftRW.Ptr(),
				Data:         make([]byte, importMaxPageBytes+1),
			}},
			wantError: "more than the import request limit",
		},
		"error: batch that cannot be read": {
			blobs:     []*types.DataBlob{testDataBlob("not a batch")},
			wantError: "cannot read history batch 0",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			batches, lastEventID, err := loadImportBatches(tc.blobs)
			if tc.wantError != "" {
				assert.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			firstEventIDs := make([]int64, 0, len(batches))
			for _, batch := range batches {
				firstEventIDs = append(firstEventIDs, batch.firstEventID)
			}
			assert.Equal(t, tc.wantFirstEventIDs, firstEventIDs)
			assert.Equal(t, tc.wantLastEventID, lastEventID)
		})
	}
}

func TestImportPageEnd(t *testing.T) {
	const mb = 1024 * 1024
	tests := map[string]struct {
		sizes             []int
		start             int
		maxBatchesPerPage int
		wantEnd           int
	}{
		"all batches: no batch limit and under the size limit": {
			sizes:   []int{mb, mb, mb / 2},
			wantEnd: 3,
		},
		"batch limit: page stops at the maximum number of batches": {
			sizes:             []int{1, 1, 1},
			maxBatchesPerPage: 2,
			wantEnd:           2,
		},
		"size limit: page stops before the batch that goes over the limit": {
			sizes:   []int{2 * mb, 2 * mb, 1},
			wantEnd: 1,
		},
		"size limit: page from a later start": {
			sizes:   []int{2 * mb, 2 * mb, mb},
			start:   1,
			wantEnd: 3,
		},
		"size limit: page has at least one batch": {
			sizes:   []int{importMaxPageBytes + 1, 1},
			wantEnd: 1,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			batches := make([]importBatch, 0, len(tc.sizes))
			for _, size := range tc.sizes {
				batches = append(batches, importBatch{blob: &types.DataBlob{Data: make([]byte, size)}})
			}
			assert.Equal(t, tc.wantEnd, importPageEnd(batches, tc.start, tc.maxBatchesPerPage))
		})
	}
}

func setImportRetryInitialWait(t *testing.T, wait time.Duration) {
	previous := importRetryInitialWait
	importRetryInitialWait = wait
	t.Cleanup(func() { importRetryInitialWait = previous })
}

// testEventBatch returns a serialized batch with the events from firstEventID to lastEventID.
func testEventBatch(t *testing.T, firstEventID, lastEventID int64) *types.DataBlob {
	events := make([]*types.HistoryEvent, 0, lastEventID-firstEventID+1)
	for id := firstEventID; id <= lastEventID; id++ {
		events = append(events, &types.HistoryEvent{ID: id, EventType: types.EventTypeMarkerRecorded.Ptr()})
	}
	blob, err := persistence.NewPayloadSerializer().SerializeBatchEvents(events, constants.EncodingTypeThriftRW)
	require.NoError(t, err)
	return blob.ToInternal()
}

func testEventBatchFirstID(t *testing.T, blob *types.DataBlob) int64 {
	events, err := persistence.NewPayloadSerializer().DeserializeBatchEvents(persistence.NewDataBlobFromInternal(blob))
	require.NoError(t, err)
	return events[0].ID
}

func testExportFile(t *testing.T, batches []*types.DataBlob) []byte {
	return testExportFileWithExecution(t, testExportExecution, batches)
}

func testExportFileWithExecution(t *testing.T, execution *types.WorkflowExecution, batches []*types.DataBlob) []byte {
	data, err := proto.Marshal(protomapper.FromWorkflowExportData(&types.WorkflowExportData{
		Version:        constants.ExportVersion,
		Execution:      execution,
		HistoryBatches: batches,
	}))
	require.NoError(t, err)
	return data
}
