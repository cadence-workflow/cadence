package engineimpl

import (
	"context"
	"time"

	"github.com/pborman/uuid"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/cache"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/execution"
	"github.com/uber/cadence/service/history/workflow"
)

// ImportWorkflowExecution writes one page of an exported history to a run. The first page creates the run,
// and the run stays an import in progress until CompleteImportWorkflowExecution.
func (e *historyEngineImpl) ImportWorkflowExecution(
	ctx context.Context,
	request *types.HistoryImportWorkflowExecutionRequest,
) (*types.ImportWorkflowExecutionResponse, error) {
	importRequest := request.GetRequest()
	if importRequest.GetWorkflowID() == "" {
		return nil, errImportWorkflowIDNotSet
	}
	if len(importRequest.GetPageToken()) > 0 {
		return e.continueImport(ctx, request)
	}
	return e.startImport(ctx, request)
}

// startImport writes the first page of an import. It creates the run, or continues the import in progress
// of the same source run.
func (e *historyEngineImpl) startImport(
	ctx context.Context,
	request *types.HistoryImportWorkflowExecutionRequest,
) (_ *types.ImportWorkflowExecutionResponse, retError error) {
	importRequest := request.GetRequest()
	startParameters := importRequest.GetStartParameters()
	if err := validateImportStartParameters(startParameters); err != nil {
		return nil, err
	}

	batches, err := deserializeImportBatches(importRequest.GetHistoryBatches())
	if err != nil {
		return nil, err
	}
	if len(batches) == 0 {
		return nil, errImportNoHistory
	}
	if err := validateImportBatches(batches, startParameters.GetImportLastEventID()); err != nil {
		return nil, err
	}
	startEvent := batches[0][0]
	if startEvent.ID != constants.FirstEventID ||
		startEvent.GetEventType() != types.EventTypeWorkflowExecutionStarted ||
		startEvent.WorkflowExecutionStartedEventAttributes == nil {
		return nil, errImportFirstEventNotStarted
	}

	domainEntry, err := e.shard.GetDomainCache().GetDomainByID(request.GetDomainUUID())
	if err != nil {
		return nil, err
	}
	if domainEntry.GetInfo().Status != persistence.DomainStatusRegistered {
		return nil, errDomainDeprecated
	}
	domainID := domainEntry.GetInfo().ID
	workflowID := importRequest.GetWorkflowID()
	if !common.IsValidIDLength(
		workflowID,
		e.metricsClient.Scope(metrics.HistoryImportWorkflowExecutionScope),
		e.config.MaxIDLengthWarnLimit(),
		e.config.WorkflowIDMaxLength(domainEntry.GetInfo().Name),
		metrics.CadenceErrWorkflowIDExceededWarnLimit,
		domainEntry.GetInfo().Name,
		e.logger,
		tag.IDTypeWorkflowID,
	) {
		return nil, errImportWorkflowIDTooLong
	}

	// TODO: support an active cluster selection policy for the imported run. It needs a new field in
	// ImportWorkflowStartParameters, because the source policy can refer to a cluster attribute that the
	// target domain does not have. Until then, the run uses the active cluster of the domain.
	activeClusterInfo, err := e.activeClusterManager.GetActiveClusterInfoByClusterAttribute(ctx, domainID, nil)
	if err != nil {
		return nil, err
	}
	if activeClusterInfo.ActiveClusterName != e.currentClusterName {
		return nil, e.newDomainNotActiveError(domainEntry, activeClusterInfo.FailoverVersion)
	}

	// read the task list of the source before the start event changes
	sourceTaskList := startEvent.WorkflowExecutionStartedEventAttributes.TaskList.GetName()

	// hold the lock of the workflow ID, so that the checks of the current run and the write of the new run
	// are one step
	childCtx, childCancel := e.newChildContext(ctx)
	defer childCancel()
	_, currentRelease, err := e.executionCache.GetOrCreateCurrentWorkflowExecution(childCtx, domainID, workflowID)
	if err != nil {
		if err == context.DeadlineExceeded {
			return nil, workflow.ErrConcurrentStartRequest
		}
		return nil, err
	}
	defer func() { currentRelease(retError) }()

	importStart := &importStart{
		domainEntry:    domainEntry,
		version:        activeClusterInfo.FailoverVersion,
		workflowID:     workflowID,
		parameters:     startParameters,
		batches:        batches,
		sourceTaskList: sourceTaskList,
	}

	current, err := e.executionManager.GetCurrentExecution(ctx, &persistence.GetCurrentExecutionRequest{
		DomainID:   domainID,
		WorkflowID: workflowID,
		DomainName: domainEntry.GetInfo().Name,
	})
	if err != nil {
		if _, ok := err.(*types.EntityNotExistsError); !ok {
			return nil, err
		}
		// no current run, so create the import run as a brand new run
		return e.createImportRun(ctx, importStart, nil)
	}

	// a current run exists, so continue its import, replace it, or fail
	currentWorkflow, err := workflow.LoadOnce(ctx, e.executionCache, domainID, workflowID, current.RunID)
	if err != nil {
		return nil, err
	}
	defer func() { currentWorkflow.GetReleaseFn()(retError) }()

	return e.startImportOnCurrentRun(ctx, importStart, currentWorkflow)
}

// importStart holds the values of the first page of an import.
type importStart struct {
	domainEntry    *cache.DomainCacheEntry
	version        int64
	workflowID     string
	parameters     *types.ImportWorkflowStartParameters
	batches        [][]*types.HistoryEvent
	sourceTaskList string
}

// startImportOnCurrentRun writes the first page of an import when the workflow ID has a current run. The
// caller holds the lock of the workflow ID and the lock of the current run.
func (e *historyEngineImpl) startImportOnCurrentRun(
	ctx context.Context,
	importStart *importStart,
	currentWorkflow workflow.Context,
) (*types.ImportWorkflowExecutionResponse, error) {
	mutableState := currentWorkflow.GetMutableState()
	executionInfo := mutableState.GetExecutionInfo()
	startEvent, err := mutableState.GetStartEvent(ctx)
	if err != nil {
		return nil, err
	}
	startAttributes := startEvent.GetWorkflowExecutionStartedEventAttributes()
	parameters := importStart.parameters

	// a retry of the first page of the same import attempt finds its own run, in every state
	if execution.IsImportedRun(startAttributes, executionInfo.RunID) &&
		executionInfo.CreateRequestID == parameters.GetRequestID() {
		return e.applyImportBatches(ctx, currentWorkflow.GetContext(), mutableState, parameters.GetSourceExecution(), importStart.batches, importStart.sourceTaskList, constants.FirstEventID)
	}

	if executionInfo.State == persistence.WorkflowStatePreparing {
		if parameters.GetForceRestart() {
			return e.replaceCurrentRun(ctx, importStart, currentWorkflow)
		}
		if !isSameExecution(startAttributes.GetImportSourceExecution(), parameters.GetSourceExecution()) {
			return nil, errImportOtherSourceInProgress
		}
		if startAttributes.GetImportLastEventID() != parameters.GetImportLastEventID() {
			return nil, errImportOtherLastEventInProgress
		}
		// a new attempt continues the import in progress of the same source run
		return e.applyImportBatches(ctx, currentWorkflow.GetContext(), mutableState, parameters.GetSourceExecution(), importStart.batches, importStart.sourceTaskList, constants.FirstEventID)
	}

	if parameters.GetWorkflowIDReusePolicy() == types.WorkflowIDReusePolicyTerminateIfRunning &&
		persistence.IsWorkflowRunning(executionInfo.State) {
		return e.replaceCurrentRun(ctx, importStart, currentWorkflow)
	}

	// without a reuse policy, the import uses AllowDuplicateFailedOnly, the same as start
	if err := e.applyWorkflowIDReusePolicyHelper(
		executionInfo.CreateRequestID,
		executionInfo.RunID,
		executionInfo.State,
		executionInfo.CloseStatus,
		types.WorkflowExecution{WorkflowID: importStart.workflowID},
		parameters.GetWorkflowIDReusePolicy(),
	); err != nil {
		return nil, err
	}
	return e.replaceCurrentRun(ctx, importStart, currentWorkflow)
}

// replaceCurrentRun creates the new run in place of the current run. A running run is terminated, and an
// import in progress is aborted, in the same write as the create of the new run. A closed run stays as it is.
func (e *historyEngineImpl) replaceCurrentRun(
	ctx context.Context,
	importStart *importStart,
	currentWorkflow workflow.Context,
) (*types.ImportWorkflowExecutionResponse, error) {
	currentMutableState := currentWorkflow.GetMutableState()
	currentInfo := currentMutableState.GetExecutionInfo()

	if currentInfo.State == persistence.WorkflowStateCompleted || currentInfo.State == persistence.WorkflowStateCorrupted {
		return e.createImportRun(ctx, importStart, currentMutableState)
	}

	// this cluster ends the current run, so the current run must be active in this cluster
	activeCluster, err := e.clusterMetadata.ClusterNameForFailoverVersion(currentMutableState.GetCurrentVersion())
	if err != nil {
		return nil, err
	}
	if activeCluster != e.currentClusterName {
		return nil, e.newDomainNotActiveError(importStart.domainEntry, currentMutableState.GetCurrentVersion())
	}

	newExecution := types.WorkflowExecution{
		WorkflowID: importStart.workflowID,
		RunID:      uuid.New(),
	}
	if currentInfo.State == persistence.WorkflowStatePreparing {
		_, err = execution.AbortImport(ctx, currentMutableState, e.newTaskRefresher(), getTerminateIfRunningDetails(newExecution.GetRunID()))
	} else {
		err = execution.TerminateWorkflow(
			currentMutableState,
			currentMutableState.GetNextEventID(),
			TerminateIfRunningReason,
			getTerminateIfRunningDetails(newExecution.GetRunID()),
			execution.IdentityHistoryService,
		)
	}
	if err != nil {
		return nil, err
	}

	newMutableState, err := e.newImportMutableState(importStart, newExecution)
	if err != nil {
		return nil, err
	}

	domainID := importStart.domainEntry.GetInfo().ID
	if err := currentWorkflow.GetContext().UpdateWorkflowExecutionWithNewAsActive(
		ctx,
		e.timeSource.Now(),
		execution.NewContext(domainID, newExecution, e.shard, e.executionManager, e.logger),
		newMutableState,
	); err != nil {
		return nil, err
	}

	// the first batch created the new run, so apply the other batches of the page
	return e.applyImportPage(
		ctx,
		domainID,
		newExecution,
		importStart.parameters.GetSourceExecution(),
		importStart.batches[1:],
		importStart.sourceTaskList,
		constants.FirstEventID,
	)
}

// createImportRun creates the new run from the first batch. With a previous run, the previous run is closed
// and the new run replaces it as the current run.
// TODO: share the create mode and the close, persist and create steps with startWorkflowHelper. Start keeps
// its error handling after the shared steps.
func (e *historyEngineImpl) createImportRun(
	ctx context.Context,
	importStart *importStart,
	prevMutableState execution.MutableState,
) (*types.ImportWorkflowExecutionResponse, error) {
	domainID := importStart.domainEntry.GetInfo().ID
	newExecution := types.WorkflowExecution{
		WorkflowID: importStart.workflowID,
		RunID:      uuid.New(),
	}
	mutableState, err := e.newImportMutableState(importStart, newExecution)
	if err != nil {
		return nil, err
	}

	workflowSnapshot, workflowEventsSeq, err := mutableState.CloseTransactionAsSnapshot(
		e.timeSource.Now(),
		execution.TransactionPolicyActive,
	)
	if err != nil {
		return nil, err
	}
	if len(workflowEventsSeq) != 1 {
		return nil, &types.InternalServiceError{Message: "The import run must be created with exactly one batch of events."}
	}

	wfContext := execution.NewContext(domainID, newExecution, e.shard, e.executionManager, e.logger)
	historyBlob, err := wfContext.PersistStartWorkflowBatchEvents(ctx, workflowEventsSeq[0])
	if err != nil {
		return nil, err
	}

	createMode := persistence.CreateWorkflowModeBrandNew
	prevRunID := ""
	prevLastWriteVersion := int64(0)
	if prevMutableState != nil {
		prevInfo := prevMutableState.GetExecutionInfo()
		createMode = persistence.CreateWorkflowModeWorkflowIDReuse
		// the workflow ID reuse mode needs a completed run, and a corrupted run is not completed
		if prevInfo.State == persistence.WorkflowStateCorrupted {
			createMode = persistence.CreateWorkflowModeContinueAsNew
		}
		prevRunID = prevInfo.RunID
		prevLastWriteVersion, err = prevMutableState.GetLastWriteVersion()
		if err != nil {
			return nil, err
		}
	}

	if err := wfContext.CreateWorkflowExecution(
		ctx,
		workflowSnapshot,
		historyBlob,
		createMode,
		prevRunID,
		prevLastWriteVersion,
		persistence.CreateWorkflowRequestModeNew,
	); err != nil {
		return nil, err
	}

	// the first batch created the new run, so apply the other batches of the page
	return e.applyImportPage(
		ctx,
		domainID,
		newExecution,
		importStart.parameters.GetSourceExecution(),
		importStart.batches[1:],
		importStart.sourceTaskList,
		constants.FirstEventID,
	)
}

// newImportMutableState builds the mutable state of the new run from the first batch. The import values go
// into the start event, because the history is the same on every cluster and after every rebuild.
func (e *historyEngineImpl) newImportMutableState(
	importStart *importStart,
	newExecution types.WorkflowExecution,
) (execution.MutableState, error) {
	firstBatch := importStart.batches[0]
	domainName := importStart.domainEntry.GetInfo().Name

	rewriteImportStartEvent(firstBatch[0], importStart.parameters, newExecution.GetRunID(), e.timeSource.Now())
	// validate after the rewrite, so that the check uses the task list of the new run
	if err := e.validateImportEvents(firstBatch, domainName); err != nil {
		return nil, err
	}
	targetTaskList := firstBatch[0].WorkflowExecutionStartedEventAttributes.TaskList.GetName()
	rewriteImportEvents(firstBatch, importStart.version, importStart.sourceTaskList, targetTaskList)

	mutableState := execution.NewMutableStateBuilderWithVersionHistories(
		e.shard,
		e.logger,
		importStart.domainEntry,
		importStart.version,
	)
	stateBuilder := execution.NewStateBuilder(e.shard, e.logger, mutableState)
	if _, err := stateBuilder.ApplyEvents(
		importStart.domainEntry.GetInfo().ID,
		importStart.parameters.GetRequestID(),
		newExecution,
		firstBatch,
		nil,
	); err != nil {
		return nil, importApplyError(err)
	}

	// mark the run as an import in progress before the transaction closes, so that the import rules apply from
	// the first write
	execution.SetImportInProgress(mutableState, firstBatch[0].GetWorkflowExecutionStartedEventAttributes())
	return mutableState, nil
}

// continueImport writes a later page of an import. The page token identifies the run.
func (e *historyEngineImpl) continueImport(
	ctx context.Context,
	request *types.HistoryImportWorkflowExecutionRequest,
) (*types.ImportWorkflowExecutionResponse, error) {
	importRequest := request.GetRequest()
	token, err := deserializeImportPageToken(importRequest.GetPageToken(), request.GetDomainUUID(), importRequest.GetWorkflowID())
	if err != nil {
		return nil, err
	}

	batches, err := deserializeImportBatches(importRequest.GetHistoryBatches())
	if err != nil {
		return nil, err
	}

	workflowID := importRequest.GetWorkflowID()
	if _, err := e.getActiveDomainByWorkflow(ctx, token.DomainID, workflowID, token.RunID); err != nil {
		return nil, err
	}

	importExecution := types.WorkflowExecution{
		WorkflowID: workflowID,
		RunID:      token.RunID,
	}
	return e.applyImportPage(ctx, token.DomainID, importExecution, token.SourceExecution, batches, token.SourceTaskList, token.NextExpectedEventID)
}

// applyImportPage applies the batches to the run of the import, with the lock of the run.
func (e *historyEngineImpl) applyImportPage(
	ctx context.Context,
	domainID string,
	importExecution types.WorkflowExecution,
	sourceExecution *types.WorkflowExecution,
	batches [][]*types.HistoryEvent,
	sourceTaskList string,
	nextExpectedEventID int64,
) (_ *types.ImportWorkflowExecutionResponse, retError error) {
	wfContext, release, err := e.executionCache.GetOrCreateWorkflowExecution(ctx, domainID, importExecution)
	if err != nil {
		return nil, err
	}
	defer func() { release(retError) }()

	mutableState, err := wfContext.LoadWorkflowExecution(ctx)
	if err != nil {
		return nil, err
	}
	return e.applyImportBatches(ctx, wfContext, mutableState, sourceExecution, batches, sourceTaskList, nextExpectedEventID)
}

// applyImportBatches applies the batches that start at the next event ID of the run, and skips the batches
// that the run already has. When a batch starts after the next event ID, for example when this cluster does
// not have all the events yet after a failover, it applies no more batches. The response has the next event
// ID, and the client continues from it. The caller holds the lock of the run.
func (e *historyEngineImpl) applyImportBatches(
	ctx context.Context,
	wfContext execution.Context,
	mutableState execution.MutableState,
	sourceExecution *types.WorkflowExecution,
	batches [][]*types.HistoryEvent,
	sourceTaskList string,
	nextExpectedEventID int64,
) (*types.ImportWorkflowExecutionResponse, error) {
	if err := validateImportRun(mutableState, sourceExecution); err != nil {
		return nil, err
	}

	executionInfo := mutableState.GetExecutionInfo()
	if executionInfo.State != persistence.WorkflowStatePreparing {
		aborted, err := isImportAborted(ctx, mutableState, nextExpectedEventID, batches)
		if err != nil {
			return nil, err
		}
		if aborted {
			return nil, errImportAborted
		}
		// the import is complete, and the client sent the page again
		return newImportResponse(executionInfo, mutableState.GetNextEventID(), sourceTaskList)
	}

	startEvent, err := mutableState.GetStartEvent(ctx)
	if err != nil {
		return nil, err
	}
	importLastEventID := startEvent.GetWorkflowExecutionStartedEventAttributes().GetImportLastEventID()
	if err := validateImportBatches(batches, importLastEventID); err != nil {
		return nil, err
	}

	importExecution := types.WorkflowExecution{
		WorkflowID: executionInfo.WorkflowID,
		RunID:      executionInfo.RunID,
	}
	for _, batch := range batches {
		nextEventID := mutableState.GetNextEventID()
		firstEventID := batch[0].ID
		lastEventID := batch[len(batch)-1].ID
		if lastEventID < nextEventID {
			// the run already has the batch
			continue
		}
		if firstEventID > nextEventID {
			// gap before the batch
			break
		}
		if firstEventID != nextEventID {
			// the run has only a part of the batch
			return nil, errImportBatchMismatch
		}
		if executionInfo.CloseStatus != persistence.WorkflowCloseStatusNone {
			return nil, errImportBatchAfterClose
		}

		if err := e.validateImportEvents(batch, mutableState.GetDomainEntry().GetInfo().Name); err != nil {
			return nil, err
		}
		rewriteImportEvents(batch, mutableState.GetCurrentVersion(), sourceTaskList, executionInfo.TaskList)
		stateBuilder := execution.NewStateBuilder(e.shard, e.logger, mutableState)
		if _, err := stateBuilder.ApplyEvents(
			executionInfo.DomainID,
			uuid.New(),
			importExecution,
			batch,
			nil,
		); err != nil {
			return nil, importApplyError(err)
		}

		if err := wfContext.UpdateWorkflowExecutionAsActive(ctx, e.timeSource.Now()); err != nil {
			return nil, err
		}
	}

	return newImportResponse(executionInfo, mutableState.GetNextEventID(), sourceTaskList)
}

// isImportAborted returns true when the import of the run ended before it was complete. The run is a zombie,
// because another run replaced it, or the run ended with an import abort that is not part of the imported
// history.
func isImportAborted(
	ctx context.Context,
	mutableState execution.MutableState,
	nextExpectedEventID int64,
	batches [][]*types.HistoryEvent,
) (bool, error) {
	executionInfo := mutableState.GetExecutionInfo()
	if executionInfo.State == persistence.WorkflowStateZombie {
		return true, nil
	}
	if executionInfo.State != persistence.WorkflowStateCompleted {
		return false, nil
	}
	closeEvent, err := mutableState.GetCompletionEvent(ctx)
	if err != nil {
		return false, err
	}
	if !execution.IsImportAbortEvent(closeEvent) {
		return false, nil
	}
	// A terminate event that this cluster wrote to abort the import always has an ID at or above the next expected
	// event ID of any token the client has. So a terminate event with a lower ID came from a batch of the client.
	// The exported run was itself an import that was aborted, and its history ends with this terminate event.
	if closeEvent.ID < nextExpectedEventID {
		return false, nil
	}
	// the source history can also end with the abort of an import on the source cluster
	for _, batch := range batches {
		for _, event := range batch {
			if event.ID == closeEvent.ID {
				return !execution.IsImportAbortEvent(event), nil
			}
		}
	}
	return true, nil
}

func newImportResponse(
	executionInfo *persistence.WorkflowExecutionInfo,
	nextEventID int64,
	sourceTaskList string,
) (*types.ImportWorkflowExecutionResponse, error) {
	pageToken, err := serializeImportPageToken(&importPageToken{
		DomainID:            executionInfo.DomainID,
		WorkflowID:          executionInfo.WorkflowID,
		RunID:               executionInfo.RunID,
		NextExpectedEventID: nextEventID,
		SourceTaskList:      sourceTaskList,
		SourceExecution:     executionInfo.ImportSourceExecution,
	})
	if err != nil {
		return nil, err
	}
	return &types.ImportWorkflowExecutionResponse{
		Execution: &types.WorkflowExecution{
			WorkflowID: executionInfo.WorkflowID,
			RunID:      executionInfo.RunID,
		},
		PageToken:   pageToken,
		NextEventID: nextEventID,
	}, nil
}

func isSameExecution(a, b *types.WorkflowExecution) bool {
	return a.GetWorkflowID() == b.GetWorkflowID() && a.GetRunID() == b.GetRunID()
}

func (e *historyEngineImpl) newTaskRefresher() execution.MutableStateTaskRefresher {
	return execution.NewMutableStateTaskRefresher(
		e.shard.GetConfig(),
		e.shard.GetClusterMetadata(),
		e.shard.GetDomainCache(),
		e.shard.GetEventsCache(),
		e.shard.GetShardID(),
		e.logger,
	)
}

// rewriteImportStartEvent writes the import values into the start event. It sets every field, because the
// start event of a run that was itself imported already has import values that need to be replaced.
func rewriteImportStartEvent(
	startEvent *types.HistoryEvent,
	parameters *types.ImportWorkflowStartParameters,
	runID string,
	importTime time.Time,
) {
	attributes := startEvent.WorkflowExecutionStartedEventAttributes
	attributes.ImportSourceExecution = parameters.GetSourceExecution()
	attributes.ImportTimestamp = common.Int64Ptr(importTime.UnixNano())
	attributes.ImportLastEventID = common.Int64Ptr(parameters.GetImportLastEventID())
	attributes.RequestID = parameters.GetRequestID()
	// The runs of the source chain do not exist in this domain, so the new run is the first run of its chain.
	attributes.FirstExecutionRunID = runID
	attributes.OriginalExecutionRunID = runID
	attributes.PrevAutoResetPoints = nil
	// The isolation groups of the source cluster have no meaning here, and the new run uses the active
	// cluster of the domain.
	attributes.PartitionConfig = nil
	attributes.ActiveClusterSelectionPolicy = nil

	if parameters.WorkflowExecutionTimeoutSeconds != nil {
		attributes.ExecutionStartToCloseTimeoutSeconds = common.Int32Ptr(parameters.GetWorkflowExecutionTimeoutSeconds())
	}
	if attributes.GetExpirationTimestamp() != 0 {
		// the retry expiration starts again at the import
		attributes.ExpirationTimestamp = nil
		if interval := attributes.RetryPolicy.GetExpirationIntervalInSeconds(); interval > 0 {
			attributes.ExpirationTimestamp = common.Int64Ptr(importTime.Add(time.Duration(interval) * time.Second).UnixNano())
		}
	}
	if taskList := parameters.GetTaskList(); taskList != "" {
		attributes.TaskList = &types.TaskList{Name: taskList, Kind: types.TaskListKindNormal.Ptr()}
	}
}

// rewriteImportEvents gives the imported events the version and the task IDs of this cluster, and moves the
// pending work from the task list of the source run to the task list of the new run.
func rewriteImportEvents(
	events []*types.HistoryEvent,
	version int64,
	sourceTaskList string,
	targetTaskList string,
) {
	for _, event := range events {
		event.Version = version
		event.TaskID = constants.EmptyEventTaskID
		switch event.GetEventType() {
		case types.EventTypeDecisionTaskScheduled:
			// this also replaces the sticky task lists of the source workers
			if attributes := event.DecisionTaskScheduledEventAttributes; attributes != nil {
				attributes.TaskList = &types.TaskList{Name: targetTaskList, Kind: types.TaskListKindNormal.Ptr()}
			}
		case types.EventTypeActivityTaskScheduled:
			if attributes := event.ActivityTaskScheduledEventAttributes; attributes != nil && attributes.GetTaskList().GetName() == sourceTaskList {
				attributes.TaskList = &types.TaskList{Name: targetTaskList, Kind: attributes.GetTaskList().Kind}
			}
		}
	}
}
