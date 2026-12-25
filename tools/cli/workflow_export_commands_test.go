package cli

import (
	"context"
	"encoding/binary"
	"hash/crc32"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"go.uber.org/yarpc"

	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/tools/cli/clitest"
)

var testExportExecution = &types.WorkflowExecution{WorkflowID: "source-workflow-id", RunID: "source-run-id"}

func TestExportWorkflow(t *testing.T) {
	otherClusterErr := &types.BadRequestError{Message: "NextPageToken is from a different cluster. Start the export again without a NextPageToken."}
	page := func(data string, nextPageToken []byte) *types.ExportWorkflowExecutionResponse {
		return &types.ExportWorkflowExecutionResponse{
			Execution:      testExportExecution,
			HistoryBatches: []*types.DataBlob{testDataBlob(data)},
			NextPageToken:  nextPageToken,
			Version:        constants.ExportVersion,
		}
	}
	type exportCall struct {
		wantToken       []byte
		wantLastEventID *int64
		resp            *types.ExportWorkflowExecutionResponse
		err             error
	}
	lastEventID := int64(7)

	tests := map[string]struct {
		args         []clitest.CliArgument
		runID        string
		outputFile   string
		existingFile bool
		calls        []exportCall
		wantData     []string
		wantError    string
	}{
		"success: one page": {
			calls:    []exportCall{{resp: page("batch1", nil)}},
			wantData: []string{"batch1"},
		},
		"success: existing output file that everyone can read gets mode 0600": {
			existingFile: true,
			calls:        []exportCall{{resp: page("batch1", nil)}},
			wantData:     []string{"batch1"},
		},
		"success: two pages without the last event ID": {
			calls: []exportCall{
				{resp: page("batch1", []byte("token"))},
				{wantToken: []byte("token"), resp: page("batch2", nil)},
			},
			wantData: []string{"batch1", "batch2"},
		},
		"success: two pages with the run ID flag": {
			runID: testExportExecution.RunID,
			calls: []exportCall{
				{resp: page("batch1", []byte("token"))},
				{wantToken: []byte("token"), resp: page("batch2", nil)},
			},
			wantData: []string{"batch1", "batch2"},
		},
		"success: two pages, and only the first request has the last event ID": {
			args: []clitest.CliArgument{clitest.Int64Argument(FlagLastEventID, lastEventID)},
			calls: []exportCall{
				{wantLastEventID: &lastEventID, resp: page("batch1", []byte("token"))},
				{wantToken: []byte("token"), resp: page("batch2", nil)},
			},
			wantData: []string{"batch1", "batch2"},
		},
		"success: token from another cluster starts the export again": {
			calls: []exportCall{
				{resp: page("batch1", []byte("token"))},
				{wantToken: []byte("token"), err: otherClusterErr},
				{resp: page("batch1-again", []byte("token"))},
				{wantToken: []byte("token"), resp: page("batch2", nil)},
			},
			wantData: []string{"batch1-again", "batch2"},
		},
		"error: restarts are limited": {
			calls: []exportCall{
				{resp: page("batch1", []byte("token"))},
				{wantToken: []byte("token"), err: otherClusterErr},
				{resp: page("batch1", []byte("token"))},
				{wantToken: []byte("token"), err: otherClusterErr},
				{resp: page("batch1", []byte("token"))},
				{wantToken: []byte("token"), err: otherClusterErr},
				{resp: page("batch1", []byte("token"))},
				{wantToken: []byte("token"), err: otherClusterErr},
			},
			wantError: "Failed to export workflow execution",
		},
		"error: other bad request on a later page is not a restart": {
			calls: []exportCall{
				{resp: page("batch1", []byte("token"))},
				{wantToken: []byte("token"), err: &types.BadRequestError{Message: "other bad request"}},
			},
			wantError: "other bad request",
		},
		"error: token from another cluster on the first page is not a restart": {
			calls:     []exportCall{{err: otherClusterErr}},
			wantError: "NextPageToken is from a different cluster",
		},
		"error: output file that cannot be written": {
			outputFile: filepath.Join(t.TempDir(), "missing", "export"),
			calls:      []exportCall{{resp: page("batch1", nil)}},
			wantError:  "Failed to write the export file",
		},
		"error: negative page size": {
			args:      []clitest.CliArgument{clitest.IntArgument(FlagPageSize, -1)},
			wantError: "the page size must be between 0 and 2147483647, but it is -1",
		},
		"error: page size over the int32 limit": {
			args:      []clitest.CliArgument{clitest.IntArgument(FlagPageSize, math.MaxInt32+1)},
			wantError: "the page size must be between 0 and 2147483647, but it is 2147483648",
		},
		"error: server error on the first page": {
			calls:     []exportCall{{err: &types.EntityNotExistsError{Message: "not found"}}},
			wantError: "Failed to export workflow execution",
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			td := newCLITestData(t)
			callIndex := 0
			td.mockFrontendClient.EXPECT().ExportWorkflowExecution(gomock.Any(), gomock.Any()).
				DoAndReturn(func(_ context.Context, req *types.ExportWorkflowExecutionRequest, _ ...yarpc.CallOption) (*types.ExportWorkflowExecutionResponse, error) {
					require.Less(t, callIndex, len(tc.calls), "unexpected export call")
					call := tc.calls[callIndex]
					callIndex++
					assert.Equal(t, "test-domain", req.GetDomain())
					// the first call sends the run ID flag, and the calls after it send the run ID from the response
					wantRunID := testExportExecution.RunID
					if callIndex == 1 {
						wantRunID = tc.runID
					}
					assert.Equal(t, wantRunID, req.Execution.GetRunID())
					assert.Equal(t, call.wantToken, req.NextPageToken)
					assert.Equal(t, call.wantLastEventID, req.LastEventID)
					return call.resp, call.err
				}).Times(len(tc.calls))

			outputFile := tc.outputFile
			if outputFile == "" {
				outputFile = filepath.Join(t.TempDir(), "export")
			}
			if tc.existingFile {
				require.NoError(t, os.WriteFile(outputFile, []byte("old export"), 0644))
				require.NoError(t, os.Chmod(outputFile, 0644))
			}
			args := append([]clitest.CliArgument{
				clitest.StringArgument(FlagDomain, "test-domain"),
				clitest.StringArgument(FlagWorkflowID, testExportExecution.WorkflowID),
				clitest.StringArgument(FlagOutputFilename, outputFile),
			}, tc.args...)
			if tc.runID != "" {
				args = append(args, clitest.StringArgument(FlagRunID, tc.runID))
			}
			err := ExportWorkflow(clitest.NewCLIContext(t, td.app, args...))
			if tc.wantError != "" {
				assert.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)

			info, err := os.Stat(outputFile)
			require.NoError(t, err)
			assert.Equal(t, os.FileMode(0600), info.Mode().Perm())
			// no temp file stays after the rename
			entries, err := os.ReadDir(filepath.Dir(outputFile))
			require.NoError(t, err)
			require.Len(t, entries, 1)
			assert.Equal(t, filepath.Base(outputFile), entries[0].Name())
			data, err := os.ReadFile(outputFile)
			require.NoError(t, err)
			exportData, err := unmarshalExportData(data)
			require.NoError(t, err)
			assert.Equal(t, int32(constants.ExportVersion), exportData.GetVersion())
			assert.Equal(t, testExportExecution, exportData.GetExecution())
			gotData := make([]string, 0, len(exportData.GetHistoryBatches()))
			for _, batch := range exportData.GetHistoryBatches() {
				gotData = append(gotData, string(batch.Data))
			}
			assert.Equal(t, tc.wantData, gotData)
		})
	}
}

func testDataBlob(data string) *types.DataBlob {
	return &types.DataBlob{EncodingType: types.EncodingTypeThriftRW.Ptr(), Data: []byte(data), Checksum: testChecksum([]byte(data))}
}

// testChecksum returns the CRC32 checksum of the data, in the format of a history batch checksum.
func testChecksum(data []byte) []byte {
	return binary.LittleEndian.AppendUint32(nil, crc32.ChecksumIEEE(data))
}
