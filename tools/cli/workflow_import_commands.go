package cli

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"os"
	"time"

	"github.com/gogo/protobuf/proto"
	"github.com/pborman/uuid"
	apiv1 "github.com/uber/cadence-idl/go/proto/api/v1"
	"github.com/urfave/cli/v2"
	"go.uber.org/yarpc/yarpcerrors"

	"github.com/uber/cadence/client/frontend"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	protomapper "github.com/uber/cadence/common/types/mapper/proto"
	"github.com/uber/cadence/tools/common/commoncli"
)

const (
	// importMaxPageBytes keeps an import request under the default gRPC message size limit of 4MB, with space
	// for the other fields of the request
	importMaxPageBytes = 3 * 1024 * 1024
	importMaxAttempts  = 10
	importRetryMaxWait = 10 * time.Second
	// importMaxRunNotFoundRestarts limits how many times the import starts again from the first page, when a later
	// page or the complete call does not find the run of the import
	importMaxRunNotFoundRestarts = 3
)

// importRetryInitialWait is a variable, so that tests can set it to 0
var importRetryInitialWait = 500 * time.Millisecond

// errImportRunNotFound means that the cluster that serves the request does not have the run of the import.
// The first page did not replicate to it before a failover.
var errImportRunNotFound = errors.New("the run of the import is not found")

// ImportWorkflow imports the history in an export file as a new run.
func ImportWorkflow(c *cli.Context) error {
	domain, err := getRequiredOption(c, FlagDomain)
	if err != nil {
		return commoncli.Problem("Required flag not found: ", err)
	}
	inputFile, err := getRequiredOption(c, FlagInputFile)
	if err != nil {
		return commoncli.Problem("Required flag not found: ", err)
	}

	data, err := os.ReadFile(inputFile)
	if err != nil {
		return commoncli.Problem("Failed to read the export file: ", err)
	}
	exportData, err := unmarshalExportData(data)
	if err != nil {
		return commoncli.Problem("Failed to read the export file: ", err)
	}
	batches, lastEventID, err := loadImportBatches(exportData.GetHistoryBatches())
	if err != nil {
		return commoncli.Problem("The export file is not valid: ", err)
	}

	startParameters := &types.ImportWorkflowStartParameters{
		SourceExecution:   exportData.GetExecution(),
		ImportLastEventID: lastEventID,
		// one request ID for each run of the command, so that a retry of the first page finds its own run
		RequestID:     uuid.New(),
		ForceRestart:  c.Bool(FlagForce),
		TaskList:      c.String(FlagTaskList),
		ExportVersion: exportData.GetVersion(),
	}
	if c.IsSet(FlagWorkflowIDReusePolicy) {
		policy, err := getWorkflowIDReusePolicy(c.Int(FlagWorkflowIDReusePolicy))
		if err != nil {
			return commoncli.Problem("Invalid workflow ID reuse policy: ", err)
		}
		startParameters.WorkflowIDReusePolicy = policy
	}
	if c.IsSet(FlagExecutionTimeout) {
		// check the value before the conversion to int32, so that a large value does not wrap
		rawTimeout := c.Int(FlagExecutionTimeout)
		if rawTimeout <= 0 || rawTimeout > math.MaxInt32 {
			return commoncli.Problem("Invalid execution timeout: ", fmt.Errorf("the timeout must be between 1 and %d seconds, but it is %d", math.MaxInt32, rawTimeout))
		}
		timeout := int32(rawTimeout)
		startParameters.WorkflowExecutionTimeoutSeconds = &timeout
	}
	maxBatchesPerPage := c.Int(FlagPageSize)
	if maxBatchesPerPage < 0 {
		return commoncli.Problem("Invalid page size: ", fmt.Errorf("the page size must be 0 or more, but it is %d", maxBatchesPerPage))
	}

	workflowID := exportData.GetExecution().GetWorkflowID()
	if c.IsSet(FlagWorkflowID) {
		workflowID = c.String(FlagWorkflowID)
	}

	client, err := getWorkflowClient(c)
	if err != nil {
		return commoncli.Problem("Failed to create workflow client: ", err)
	}

	execution, err := importWorkflowPages(c, client, &types.ImportWorkflowExecutionRequest{
		Domain:          domain,
		WorkflowID:      workflowID,
		StartParameters: startParameters,
	}, batches, maxBatchesPerPage)
	if err != nil {
		return commoncli.Problem("Failed to import workflow execution: ", err)
	}

	fmt.Fprintf(getDeps(c).Output(), "Imported workflow ID %s, run ID %s into domain %s\n",
		execution.GetWorkflowID(), execution.GetRunID(), domain)
	return nil
}

func unmarshalExportData(data []byte) (*types.WorkflowExportData, error) {
	exportData := &apiv1.WorkflowExportData{}
	if err := proto.Unmarshal(data, exportData); err != nil {
		return nil, err
	}
	result := protomapper.ToWorkflowExportData(exportData)
	if result.GetExecution().GetWorkflowID() == "" || result.GetExecution().GetRunID() == "" {
		return nil, errors.New("the export file has no source workflow ID or run ID")
	}
	return result, nil
}

// importBatch is one history batch of the export file.
type importBatch struct {
	blob         *types.DataBlob
	firstEventID int64
}

// loadImportBatches reads the first event ID of each batch. The server can be behind or ahead of the client, so
// the import continues from the batch that starts at the next event ID that the server returns. It also returns
// the last event ID of the file.
func loadImportBatches(blobs []*types.DataBlob) ([]importBatch, int64, error) {
	if len(blobs) == 0 {
		return nil, 0, errors.New("the export file has no history batches")
	}
	serializer := persistence.NewPayloadSerializer()
	batches := make([]importBatch, 0, len(blobs))
	lastEventID := constants.FirstEventID - 1
	var lastEvent *types.HistoryEvent
	for i, blob := range blobs {
		if blob == nil {
			return nil, 0, fmt.Errorf("history batch %d is not set", i)
		}
		if len(blob.Data) > importMaxPageBytes {
			return nil, 0, fmt.Errorf("history batch %d has %d bytes, more than the import request limit of %d bytes", i, len(blob.Data), importMaxPageBytes)
		}
		if err := verifyImportBatchChecksum(blob, i); err != nil {
			return nil, 0, err
		}
		events, err := serializer.DeserializeBatchEvents(persistence.NewDataBlobFromInternal(blob))
		if err != nil {
			return nil, 0, fmt.Errorf("cannot read history batch %d: %w", i, err)
		}
		if len(events) == 0 {
			return nil, 0, fmt.Errorf("history batch %d has no events", i)
		}
		// event IDs start at 1 and increase by 1, inside each batch and from one batch to the next
		for _, event := range events {
			if wantEventID := lastEventID + 1; event.ID != wantEventID {
				return nil, 0, fmt.Errorf("history batch %d has event %d, but the next event must be %d", i, event.ID, wantEventID)
			}
			lastEventID = event.ID
		}
		batches = append(batches, importBatch{blob: blob, firstEventID: events[0].ID})
		lastEvent = events[len(events)-1]
	}
	// the server finds a last event that is not an export stop event only when the last page arrives, so this check
	// finds a file that was cut at a batch boundary before the import starts
	if !lastEvent.IsExportStopEvent() {
		return nil, 0, fmt.Errorf("the last event %d has type %v, and an import cannot end at it", lastEventID, lastEvent.GetEventType())
	}
	return batches, lastEventID, nil
}

// verifyImportBatchChecksum checks the CRC32 checksum of a batch. The server checks it too, but only when the page
// with the batch arrives, so this check finds a damaged file before the import starts.
func verifyImportBatchChecksum(blob *types.DataBlob, batchIndex int) error {
	if len(blob.Checksum) != 4 {
		return fmt.Errorf("history batch %d has a checksum of %d bytes, but it must have 4 bytes", batchIndex, len(blob.Checksum))
	}
	if expected, actual := binary.LittleEndian.Uint32(blob.Checksum), crc32.ChecksumIEEE(blob.Data); expected != actual {
		return fmt.Errorf("history batch %d has checksum %d, but its data has checksum %d", batchIndex, expected, actual)
	}
	return nil
}

// importWorkflowPages imports the batches and completes the import. When the run of the import is not found, it
// imports again from the first page with the same request ID. The server finds the same run if it arrived in the
// meantime, else it creates a new run.
func importWorkflowPages(
	c *cli.Context,
	client frontend.Client,
	firstPage *types.ImportWorkflowExecutionRequest,
	batches []importBatch,
	maxBatchesPerPage int,
) (*types.WorkflowExecution, error) {
	for restarts := 0; ; restarts++ {
		pageToken, err := importAllBatches(c, client, firstPage, batches, maxBatchesPerPage)
		if err == nil {
			var execution *types.WorkflowExecution
			execution, err = completeImport(c, client, firstPage, pageToken)
			if err == nil {
				return execution, nil
			}
		}
		if !errors.Is(err, errImportRunNotFound) || restarts >= importMaxRunNotFoundRestarts {
			return nil, err
		}
	}
}

// importAllBatches sends the batches page by page and returns the page token of the last page. After each page,
// the import continues from the next event ID that the server returns. After a failover, the new active cluster
// can be behind, and the file has all the events.
func importAllBatches(
	c *cli.Context,
	client frontend.Client,
	firstPage *types.ImportWorkflowExecutionRequest,
	batches []importBatch,
	maxBatchesPerPage int,
) ([]byte, error) {
	lastEventID := firstPage.GetStartParameters().GetImportLastEventID()
	start := 0
	var pageToken []byte
	for {
		end := importPageEnd(batches, start, maxBatchesPerPage)
		req := &types.ImportWorkflowExecutionRequest{
			Domain:         firstPage.GetDomain(),
			WorkflowID:     firstPage.GetWorkflowID(),
			HistoryBatches: importPageBlobs(batches[start:end]),
			PageToken:      pageToken,
		}
		if pageToken == nil {
			req.StartParameters = firstPage.GetStartParameters()
		}
		resp, err := callWithImportRetry(c, func(ctx context.Context) (*types.ImportWorkflowExecutionResponse, error) {
			return client.ImportWorkflowExecution(ctx, req)
		})
		if err != nil {
			if pageToken != nil && isEntityNotExistsError(err) {
				err = fmt.Errorf("%w: %v", errImportRunNotFound, err)
			}
			return nil, fmt.Errorf("failed to import the history from event %d: %w", batches[start].firstEventID, err)
		}

		pageToken = resp.GetPageToken()
		nextEventID := resp.GetNextEventID()
		fmt.Fprintf(getDeps(c).Output(), "Imported events up to %d of %d\n", nextEventID-1, lastEventID)
		if nextEventID > lastEventID {
			return pageToken, nil
		}
		// the server applied none of the batches, and sending the same request again would loop forever
		if nextEventID == batches[start].firstEventID {
			return nil, fmt.Errorf("the import did not progress at event %d", nextEventID)
		}
		// get the index of the batch that starts at the next event ID from the server
		if start, err = findImportBatch(batches, nextEventID); err != nil {
			return nil, err
		}
	}
}

func completeImport(
	c *cli.Context,
	client frontend.Client,
	firstPage *types.ImportWorkflowExecutionRequest,
	pageToken []byte,
) (*types.WorkflowExecution, error) {
	resp, err := callWithImportRetry(c, func(ctx context.Context) (*types.CompleteImportWorkflowExecutionResponse, error) {
		return client.CompleteImportWorkflowExecution(ctx, &types.CompleteImportWorkflowExecutionRequest{
			Domain:     firstPage.GetDomain(),
			WorkflowID: firstPage.GetWorkflowID(),
			PageToken:  pageToken,
		})
	})
	if err != nil {
		if isEntityNotExistsError(err) {
			err = fmt.Errorf("%w: %v", errImportRunNotFound, err)
		}
		return nil, fmt.Errorf("failed to complete the import: %w", err)
	}
	return resp.GetExecution(), nil
}

// importPageEnd finds how many batches, from start, fit in one import request, and returns the index after the
// last one. A request has at most maxBatchesPerPage batches, or any number when maxBatchesPerPage is 0. It stays under the
// request size limit, but always has at least one batch.
func importPageEnd(batches []importBatch, start int, maxBatchesPerPage int) int {
	end := start
	size := 0
	for end < len(batches) {
		if maxBatchesPerPage > 0 && end-start >= maxBatchesPerPage {
			break
		}
		size += len(batches[end].blob.Data)
		if size > importMaxPageBytes && end > start {
			break
		}
		end++
	}
	return end
}

func importPageBlobs(batches []importBatch) []*types.DataBlob {
	blobs := make([]*types.DataBlob, 0, len(batches))
	for _, batch := range batches {
		blobs = append(blobs, batch.blob)
	}
	return blobs
}

// findImportBatch returns the index of the batch that starts at the event ID.
func findImportBatch(batches []importBatch, eventID int64) (int, error) {
	for i, batch := range batches {
		if batch.firstEventID == eventID {
			return i, nil
		}
	}
	return 0, fmt.Errorf("the export file has no history batch that starts at event %d", eventID)
}

// callWithImportRetry calls the server and retries transient errors with backoff. A retry sends the same request,
// and the server accepts the same request again.
func callWithImportRetry[T any](c *cli.Context, call func(ctx context.Context) (T, error)) (T, error) {
	wait := importRetryInitialWait
	for attempt := 1; ; attempt++ {
		ctx, cancel, err := newContext(c)
		if err != nil {
			var empty T
			return empty, err
		}
		resp, err := call(ctx)
		cancel()
		if err == nil || !isImportRetryableError(err) || attempt >= importMaxAttempts {
			return resp, err
		}
		time.Sleep(wait)
		wait = min(wait*2, importRetryMaxWait)
	}
}

// isImportRetryableError returns true for the errors of a failover or of a server with too much load.
func isImportRetryableError(err error) bool {
	var serviceBusyError *types.ServiceBusyError
	var domainNotActiveError *types.DomainNotActiveError
	var internalServiceError *types.InternalServiceError
	if errors.As(err, &serviceBusyError) ||
		errors.As(err, &domainNotActiveError) ||
		errors.As(err, &internalServiceError) ||
		errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	switch yarpcerrors.FromError(err).Code() {
	case yarpcerrors.CodeDeadlineExceeded, yarpcerrors.CodeUnavailable:
		return true
	default:
		return false
	}
}

func isEntityNotExistsError(err error) bool {
	var entityNotExistsError *types.EntityNotExistsError
	return errors.As(err, &entityNotExistsError)
}
