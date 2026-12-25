package cli

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/gogo/protobuf/proto"
	"github.com/urfave/cli/v2"

	"github.com/uber/cadence/client/frontend"
	"github.com/uber/cadence/common/types"
	protomapper "github.com/uber/cadence/common/types/mapper/proto"
	"github.com/uber/cadence/tools/common/commoncli"
)

const (
	// exportMaxOtherClusterRestarts limits how many times the export starts again from the first page, when a cluster
	// refuses the page token because a different cluster made it, for example after a failover
	exportMaxOtherClusterRestarts = 3

	exportTokenFromOtherClusterMessage = "NextPageToken is from a different cluster"
)

// ExportWorkflow writes the history of a workflow run to a file.
func ExportWorkflow(c *cli.Context) error {
	domain, err := getRequiredOption(c, FlagDomain)
	if err != nil {
		return commoncli.Problem("Required flag not found: ", err)
	}
	workflowID, err := getRequiredOption(c, FlagWorkflowID)
	if err != nil {
		return commoncli.Problem("Required flag not found: ", err)
	}
	outputFile, err := getRequiredOption(c, FlagOutputFilename)
	if err != nil {
		return commoncli.Problem("Required flag not found: ", err)
	}
	var lastEventID *int64
	if c.IsSet(FlagLastEventID) {
		value := c.Int64(FlagLastEventID)
		lastEventID = &value
	}
	// check the value before the conversion to int32, so that a large value does not wrap
	pageSize := c.Int(FlagPageSize)
	if pageSize < 0 || pageSize > math.MaxInt32 {
		return commoncli.Problem("Invalid page size: ", fmt.Errorf("the page size must be between 0 and %d, but it is %d", math.MaxInt32, pageSize))
	}

	client, err := getWorkflowClient(c)
	if err != nil {
		return commoncli.Problem("Failed to create workflow client: ", err)
	}

	exportData, err := exportWorkflowPages(c, client, &types.ExportWorkflowExecutionRequest{
		Domain:      domain,
		Execution:   &types.WorkflowExecution{WorkflowID: workflowID, RunID: c.String(FlagRunID)},
		PageSize:    int32(pageSize),
		LastEventID: lastEventID,
	})
	if err != nil {
		return commoncli.Problem("Failed to export workflow execution: ", err)
	}

	data, err := proto.Marshal(protomapper.FromWorkflowExportData(exportData))
	if err != nil {
		return commoncli.Problem("Failed to serialize the export file: ", err)
	}
	if err := writeExportFile(outputFile, data); err != nil {
		return commoncli.Problem("Failed to write the export file: ", err)
	}

	fmt.Fprintf(getDeps(c).Output(), "Exported workflow ID %s, run ID %s to %s (%d history batches)\n",
		exportData.GetExecution().GetWorkflowID(), exportData.GetExecution().GetRunID(), outputFile, len(exportData.GetHistoryBatches()))
	return nil
}

// exportWorkflowPages reads all the export pages. The page token is valid only on the cluster that served the
// first page, so when another cluster serves a later page, the export starts again from the first page.
func exportWorkflowPages(
	c *cli.Context,
	client frontend.Client,
	firstPage *types.ExportWorkflowExecutionRequest,
) (*types.WorkflowExportData, error) {
	exportData := &types.WorkflowExportData{}
	execution := firstPage.Execution
	var nextPageToken []byte
	for restarts := 0; ; {
		req := &types.ExportWorkflowExecutionRequest{
			Domain:        firstPage.GetDomain(),
			Execution:     execution,
			PageSize:      firstPage.GetPageSize(),
			NextPageToken: nextPageToken,
		}
		if nextPageToken == nil {
			// the server reads the last event ID on the first page only
			req.LastEventID = firstPage.LastEventID
		}
		ctx, cancel, err := newContext(c)
		if err != nil {
			return nil, err
		}
		resp, err := client.ExportWorkflowExecution(ctx, req)
		cancel()
		if err != nil {
			if nextPageToken != nil && isExportTokenFromOtherClusterError(err) && restarts < exportMaxOtherClusterRestarts {
				restarts++
				exportData = &types.WorkflowExportData{}
				nextPageToken = nil
				continue
			}
			return nil, err
		}

		// keep the run ID of the first page, so that a restart does not export a newer run of the workflow
		execution = resp.GetExecution()
		exportData.Version = resp.GetVersion()
		exportData.Execution = resp.GetExecution()
		exportData.HistoryBatches = append(exportData.HistoryBatches, resp.GetHistoryBatches()...)
		if len(resp.GetNextPageToken()) == 0 {
			return exportData, nil
		}
		nextPageToken = resp.GetNextPageToken()
	}
}

// writeExportFile writes the file atomically with mode 0600. The history can have sensitive data, so only the
// owner can read the file. A failed write leaves an existing file unchanged.
func writeExportFile(path string, data []byte) (retErr error) {
	file, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	defer func() {
		if retErr != nil {
			retErr = errors.Join(retErr, os.Remove(file.Name()))
		}
	}()
	if _, err := file.Write(data); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Sync(); err != nil {
		return errors.Join(err, file.Close())
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func isExportTokenFromOtherClusterError(err error) bool {
	var badRequestError *types.BadRequestError
	return errors.As(err, &badRequestError) && strings.Contains(badRequestError.Message, exportTokenFromOtherClusterMessage)
}
