package engineimpl

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"

	"github.com/pborman/uuid"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/elasticsearch/validator"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/execution"
)

var (
	errImportAborted              = &types.BadRequestError{Message: "The import is aborted. The run of this import was aborted or replaced."}
	errImportWorkflowIDNotSet     = &types.BadRequestError{Message: "WorkflowID is not set on the request."}
	errImportWorkflowIDTooLong    = &types.BadRequestError{Message: "WorkflowId exceeds length limit."}
	errImportWorkflowTypeTooLong  = &types.BadRequestError{Message: "WorkflowType exceeds length limit."}
	errImportTaskListTooLong      = &types.BadRequestError{Message: "TaskList exceeds length limit."}
	errImportStartParamsNotSet    = &types.BadRequestError{Message: "StartParameters is not set on the first page of an import."}
	errImportInvalidRequestID     = &types.BadRequestError{Message: "RequestID must be a valid UUID."}
	errImportSourceNotSet         = &types.BadRequestError{Message: "SourceExecution must have a workflow ID and a run ID."}
	errImportLastEventIDNotSet    = &types.BadRequestError{Message: "ImportLastEventID must be 1 or more."}
	errImportExportVersion        = &types.BadRequestError{Message: "ExportVersion is not supported by this server."}
	errImportNoHistory            = &types.BadRequestError{Message: "The first page of an import must have history batches."}
	errImportFirstEventNotStarted = &types.BadRequestError{Message: "The history must start with the workflow execution started event with ID 1."}
	errImportInvalidPageToken     = &types.BadRequestError{Message: "The page token is not valid."}
	errImportSourceMismatch       = &types.BadRequestError{Message: "The run is not an import of this source run."}

	errImportOtherSourceInProgress    = &types.BadRequestError{Message: "The workflow has an import in progress of another source run. Use force restart to replace it."}
	errImportOtherLastEventInProgress = &types.BadRequestError{Message: "The workflow has an import in progress of a history with another last event. Use force restart to replace it."}
	errImportBatchMismatch            = &types.BadRequestError{Message: "The history batch does not start at the next event of the run."}
	errImportBatchAfterClose          = &types.BadRequestError{Message: "The history batch is after the close event of the run."}
	errImportNotComplete              = &types.BadRequestError{Message: "The import is not complete. The run does not have all the events of the history."}
)

// importPageToken identifies the run of an import and the next event that the run needs.
type importPageToken struct {
	DomainID            string `json:"domainID"`
	WorkflowID          string `json:"workflowID"`
	RunID               string `json:"runID"`
	NextExpectedEventID int64  `json:"nextExpectedEventID"`
	// SourceTaskList is the task list of the source start event. The scheduled activities on it move to the
	// task list of the new run.
	SourceTaskList string `json:"sourceTaskList,omitempty"`
	// SourceExecution is the source run of the import. It must match the source of the run of the token.
	SourceExecution *types.WorkflowExecution `json:"sourceExecution"`
}

func serializeImportPageToken(token *importPageToken) ([]byte, error) {
	return json.Marshal(token)
}

// deserializeImportPageToken returns the token, and checks that it is for the domain and the workflow ID of the
// request.
func deserializeImportPageToken(data []byte, domainID, workflowID string) (*importPageToken, error) {
	token := &importPageToken{}
	if err := json.Unmarshal(data, token); err != nil {
		return nil, errImportInvalidPageToken
	}
	if token.RunID == "" || token.DomainID != domainID || token.WorkflowID != workflowID ||
		token.SourceExecution.GetWorkflowID() == "" || token.SourceExecution.GetRunID() == "" {
		return nil, errImportInvalidPageToken
	}
	return token, nil
}

// validateImportRun checks that the run is an import of the source run. A page token can have the run ID of a
// run that is not imported, or of an import of another source run.
func validateImportRun(mutableState execution.MutableState, sourceExecution *types.WorkflowExecution) error {
	if !isSameExecution(mutableState.GetExecutionInfo().ImportSourceExecution, sourceExecution) {
		return errImportSourceMismatch
	}
	return nil
}

// validateImportStartParameters checks the fields that the first page of an import must have.
func validateImportStartParameters(parameters *types.ImportWorkflowStartParameters) error {
	if parameters == nil {
		return errImportStartParamsNotSet
	}
	if uuid.Parse(parameters.GetRequestID()) == nil {
		return errImportInvalidRequestID
	}
	if parameters.GetSourceExecution().GetWorkflowID() == "" || parameters.GetSourceExecution().GetRunID() == "" {
		return errImportSourceNotSet
	}
	if parameters.GetImportLastEventID() < constants.FirstEventID {
		return errImportLastEventIDNotSet
	}
	if parameters.GetExportVersion() < constants.MinImportExportVersion || parameters.GetExportVersion() > constants.ExportVersion {
		return errImportExportVersion
	}
	return nil
}

// deserializeImportBatches returns the events of each history batch. It checks the CRC32 checksum of each batch.
// Export sets a checksum on every batch, so a batch without a checksum is refused.
func deserializeImportBatches(blobs []*types.DataBlob) ([][]*types.HistoryEvent, error) {
	serializer := persistence.NewPayloadSerializer()
	batches := make([][]*types.HistoryEvent, 0, len(blobs))
	for i, blob := range blobs {
		if blob == nil {
			return nil, &types.BadRequestError{Message: fmt.Sprintf("History batch %v is not set.", i)}
		}
		if err := verifyImportBlobChecksum(blob, i); err != nil {
			return nil, err
		}
		events, err := serializer.DeserializeBatchEvents(persistence.NewDataBlobFromInternal(blob))
		if err != nil {
			return nil, &types.BadRequestError{Message: fmt.Sprintf("Cannot deserialize history batch %v: %v", i, err)}
		}
		batches = append(batches, events)
	}
	return batches, nil
}

func verifyImportBlobChecksum(blob *types.DataBlob, batchIndex int) error {
	if len(blob.Checksum) == 0 {
		return &types.BadRequestError{Message: fmt.Sprintf("History batch %v has no checksum.", batchIndex)}
	}
	if len(blob.Checksum) != 4 {
		return &types.BadRequestError{Message: fmt.Sprintf(
			"History batch %v has a checksum of %v bytes, but a checksum must have 4 bytes.", batchIndex, len(blob.Checksum),
		)}
	}
	expected := binary.LittleEndian.Uint32(blob.Checksum)
	if actual := crc32.ChecksumIEEE(blob.Data); expected != actual {
		return &types.BadRequestError{Message: fmt.Sprintf(
			"History batch %v has the checksum %08x, but the data has the checksum %08x.", batchIndex, expected, actual,
		)}
	}
	return nil
}

// validateImportBatches checks the order of the events, because the state builder does not check it. The
// event IDs must be contiguous. No event can be after a close event or after the last event of the import.
// A close event can only be the last event of the import, and the last event of the import must be a valid
// end of an exported history.
func validateImportBatches(batches [][]*types.HistoryEvent, importLastEventID int64) error {
	var previous *types.HistoryEvent
	for _, batch := range batches {
		if len(batch) == 0 {
			return &types.BadRequestError{Message: "A history batch has no events."}
		}
		for _, event := range batch {
			if event == nil {
				return &types.BadRequestError{Message: "A history batch has an event that is not set."}
			}
			// the state builder reads the attributes without a check
			if !event.HasAttributes() {
				return &types.BadRequestError{Message: fmt.Sprintf(
					"Event %v has no type, or it has no attributes for its type.", event.ID,
				)}
			}
			if previous != nil && event.ID != previous.ID+1 {
				return &types.BadRequestError{Message: fmt.Sprintf(
					"The event IDs are not contiguous. Event %v follows event %v.", event.ID, previous.ID,
				)}
			}
			if event.GetEventType() == types.EventTypeWorkflowExecutionStarted && event.ID != constants.FirstEventID {
				return errImportFirstEventNotStarted
			}
			if event.ID > importLastEventID {
				return &types.BadRequestError{Message: fmt.Sprintf(
					"Event %v is after the last event of the import, event %v.", event.ID, importLastEventID,
				)}
			}
			if event.ID < importLastEventID && event.IsWorkflowCloseEvent() {
				return &types.BadRequestError{Message: fmt.Sprintf(
					"Close event %v is before the last event of the import, event %v.", event.ID, importLastEventID,
				)}
			}
			if event.ID == importLastEventID && !event.IsExportStopEvent() {
				return &types.BadRequestError{Message: fmt.Sprintf(
					"The last event of the import, event %v, has the type %v. It must be a close event or the start, time out or failure of a decision.",
					event.ID, event.GetEventType(),
				)}
			}
			previous = event
		}
	}
	return nil
}

// validateImportEvents checks the imported events against the limits of this cluster, the same as a start
// and a decision do. The events are written one time and replicated without change, so only the importing
// cluster does the check.
func (e *historyEngineImpl) validateImportEvents(events []*types.HistoryEvent, domainName string) error {
	searchAttributesValidator := validator.NewSearchAttributesValidator(
		e.logger,
		e.config.EnableQueryAttributeValidation,
		e.config.ValidSearchAttributes,
		e.config.SearchAttributesNumberOfKeysLimit,
		e.config.SearchAttributesSizeOfValueLimit,
		e.config.SearchAttributesTotalSizeLimit,
	)
	scope := e.metricsClient.Scope(metrics.HistoryImportWorkflowExecutionScope)
	for _, event := range events {
		switch event.GetEventType() {
		case types.EventTypeWorkflowExecutionStarted:
			attributes := event.WorkflowExecutionStartedEventAttributes
			if !common.IsValidIDLength(
				attributes.WorkflowType.GetName(),
				scope,
				e.config.MaxIDLengthWarnLimit(),
				e.config.WorkflowTypeMaxLength(domainName),
				metrics.CadenceErrWorkflowTypeExceededWarnLimit,
				domainName,
				e.logger,
				tag.IDTypeWorkflowType,
			) {
				return errImportWorkflowTypeTooLong
			}
			if !common.IsValidIDLength(
				attributes.TaskList.GetName(),
				scope,
				e.config.MaxIDLengthWarnLimit(),
				e.config.TaskListNameMaxLength(domainName),
				metrics.CadenceErrTaskListNameExceededWarnLimit,
				domainName,
				e.logger,
				tag.IDTypeTaskListName,
			) {
				return errImportTaskListTooLong
			}
			if err := searchAttributesValidator.ValidateSearchAttributes(attributes.GetSearchAttributes(), domainName); err != nil {
				return err
			}
		case types.EventTypeUpsertWorkflowSearchAttributes:
			attributes := event.UpsertWorkflowSearchAttributesEventAttributes
			if err := searchAttributesValidator.ValidateSearchAttributes(attributes.GetSearchAttributes(), domainName); err != nil {
				return err
			}
		}
	}
	return nil
}

// importApplyError returns the error of the state builder for imported events. The events come from the
// export, so an error means that the export is not valid and a retry does not help.
func importApplyError(err error) error {
	var serviceBusyError *types.ServiceBusyError
	var shardOwnershipLostError *types.ShardOwnershipLostError
	if errors.As(err, &serviceBusyError) ||
		errors.As(err, &shardOwnershipLostError) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, context.Canceled) {
		return err
	}
	return &types.BadRequestError{Message: "The history batch is not valid: " + err.Error()}
}
