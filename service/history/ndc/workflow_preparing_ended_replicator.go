//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination workflow_preparing_ended_replicator_mock.go

package ndc

import (
	"context"
	"errors"
	"time"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/execution"
	"github.com/uber/cadence/service/history/shard"
)

const (
	resendPreparingEndedMissingEventMessage  = "Resend missed events of workflow preparing ended"
	resendPreparingEndedHigherVersionMessage = "Resend events of workflow preparing ended due to a higher version received"
)

var errPreparingEndedMissingVersionHistory = &types.BadRequestError{Message: "workflow preparing ended task has no version history"}

type (
	// WorkflowPreparingEndedReplicator applies the end of the preparing phase of a run from a remote cluster
	WorkflowPreparingEndedReplicator interface {
		ReplicateWorkflowPreparingEnded(
			ctx context.Context,
			request *types.ReplicateWorkflowPreparingEndedRequest,
		) error
	}

	workflowPreparingEndedReplicatorImpl struct {
		executionCache execution.Cache
		taskRefresher  execution.MutableStateTaskRefresher
		timeSource     func() time.Time
		logger         log.Logger
	}
)

var _ WorkflowPreparingEndedReplicator = (*workflowPreparingEndedReplicatorImpl)(nil)

// NewWorkflowPreparingEndedReplicator creates a workflow preparing ended replicator
func NewWorkflowPreparingEndedReplicator(
	shard shard.Context,
	executionCache execution.Cache,
	logger log.Logger,
) WorkflowPreparingEndedReplicator {

	return &workflowPreparingEndedReplicatorImpl{
		executionCache: executionCache,
		taskRefresher: execution.NewMutableStateTaskRefresher(
			shard.GetConfig(),
			shard.GetClusterMetadata(),
			shard.GetDomainCache(),
			shard.GetEventsCache(),
			shard.GetShardID(),
			logger,
		),
		timeSource: shard.GetTimeSource().Now,
		logger:     logger.WithTags(tag.ComponentHistoryReplicator),
	}
}

func (r *workflowPreparingEndedReplicatorImpl) ReplicateWorkflowPreparingEnded(
	ctx context.Context,
	request *types.ReplicateWorkflowPreparingEndedRequest,
) (retError error) {

	// The source cluster sends this task when the preparing phase of a run ends. The end of the
	// phase is not an event, so this cluster gets the state from its own history.
	domainID := request.GetDomainID()
	workflowExecution := types.WorkflowExecution{
		WorkflowID: request.GetWorkflowID(),
		RunID:      request.GetRunID(),
	}

	wfContext, release, err := r.executionCache.GetOrCreateWorkflowExecution(ctx, domainID, workflowExecution)
	if err != nil {
		return err
	}
	defer func() { release(retError) }()

	mutableState, err := wfContext.LoadWorkflowExecution(ctx)
	if err != nil {
		var notExistsErr *types.EntityNotExistsError
		if !errors.As(err, &notExistsErr) {
			return err
		}
		// The history replication task that creates the run did not apply yet,
		// so resend the history from the start
		return newNDCRetryTaskErrorWithHint(
			resendPreparingEndedMissingEventMessage,
			domainID,
			workflowExecution.GetWorkflowID(),
			workflowExecution.GetRunID(),
			nil,
			nil,
			nil,
			nil,
		)
	}

	// The run is not an import in progress when this task applied before
	if !mutableState.GetExecutionInfo().ImportInProgress {
		return nil
	}

	shouldApply, err := r.shouldApply(
		domainID,
		workflowExecution.GetWorkflowID(),
		workflowExecution.GetRunID(),
		mutableState,
		request.GetVersionHistory(),
	)
	if err != nil || !shouldApply {
		return err
	}

	// a zombie is not the current run, also when it becomes completed
	updateMode := persistence.UpdateWorkflowModeUpdateCurrent
	if state, _ := mutableState.GetWorkflowStateCloseStatus(); state == persistence.WorkflowStateZombie {
		updateMode = persistence.UpdateWorkflowModeBypassCurrent
	}

	if err := endPreparing(mutableState); err != nil {
		return err
	}

	// The import generates no tasks while it is in progress, except visibility and replication
	// tasks, so generate the tasks of the run now
	if err := r.taskRefresher.RefreshTasks(
		ctx,
		mutableState.GetExecutionInfo().StartTimestamp,
		mutableState,
	); err != nil {
		return err
	}

	return wfContext.UpdateWorkflowExecutionWithNew(
		ctx,
		r.timeSource(),
		updateMode,
		nil, // no new workflow
		nil, // no new workflow
		execution.TransactionPolicyPassive,
		nil,
		persistence.CreateWorkflowRequestModeReplicated,
	)
}

// shouldApply returns true when the local current branch contains all the events of the task
// version history. It returns a retry error when this cluster must get more events first.
func (r *workflowPreparingEndedReplicatorImpl) shouldApply(
	domainID string,
	workflowID string,
	runID string,
	mutableState execution.MutableState,
	incomingRawVersionHistory *types.VersionHistory,
) (bool, error) {

	if mutableState.GetVersionHistories() == nil {
		return false, &types.InternalServiceError{Message: "The workflow version histories is corrupted."}
	}
	incomingVersionHistory := persistence.NewVersionHistoryFromInternalType(incomingRawVersionHistory)
	if incomingVersionHistory == nil {
		return false, errPreparingEndedMissingVersionHistory
	}

	currentVersionHistory, err := mutableState.GetVersionHistories().GetCurrentVersionHistory()
	if err != nil {
		return false, err
	}
	lastLocalItem, err := currentVersionHistory.GetLastItem()
	if err != nil {
		return false, err
	}
	lastIncomingItem, err := incomingVersionHistory.GetLastItem()
	if err != nil {
		return false, err
	}
	lcaItem, err := currentVersionHistory.FindLCAItem(incomingVersionHistory)
	if err != nil {
		return false, err
	}

	// case 1: one version history is a superset of the other
	// case 1-1: the local version history has all the incoming events, apply the task
	// case 1-2: the local version history is behind, resend the missing events
	//
	// case 2: the local and the incoming version histories diverged
	// case 2-1: the local version history has the higher version, the incoming branch lost, discard the task
	// case 2-2: the incoming version history has the higher version, resend the incoming events
	if currentVersionHistory.IsLCAAppendable(lcaItem) || incomingVersionHistory.IsLCAAppendable(lcaItem) {
		if lastIncomingItem.EventID > lcaItem.EventID {
			// case 1-2
			return false, newNDCRetryTaskErrorWithHint(
				resendPreparingEndedMissingEventMessage,
				domainID,
				workflowID,
				runID,
				common.Int64Ptr(lcaItem.EventID),
				common.Int64Ptr(lcaItem.Version),
				nil,
				nil,
			)
		}
		// case 1-1
		return true, nil
	}

	if lastIncomingItem.Version > lastLocalItem.Version {
		// case 2-2
		return false, newNDCRetryTaskErrorWithHint(
			resendPreparingEndedHigherVersionMessage,
			domainID,
			workflowID,
			runID,
			common.Int64Ptr(lcaItem.EventID),
			common.Int64Ptr(lcaItem.Version),
			nil,
			nil,
		)
	}
	// case 2-1
	return false, nil
}

// endPreparing clears the import in progress flag and sets the state from the history of the run.
// An import in progress keeps its state when it gets the close event, so the close status tells
// if the history has the close event.
func endPreparing(mutableState execution.MutableState) error {
	executionInfo := mutableState.GetExecutionInfo()
	executionInfo.ImportInProgress = false

	state, closeStatus := mutableState.GetWorkflowStateCloseStatus()
	switch state {
	case persistence.WorkflowStatePreparing:
		if closeStatus != persistence.WorkflowCloseStatusNone {
			return mutableState.UpdateWorkflowStateCloseStatus(persistence.WorkflowStateCompleted, closeStatus)
		}
		newState := persistence.WorkflowStateCreated
		if mutableState.HasProcessedOrPendingDecision() {
			newState = persistence.WorkflowStateRunning
		}
		return mutableState.UpdateWorkflowStateCloseStatus(newState, persistence.WorkflowCloseStatusNone)

	case persistence.WorkflowStateZombie:
		// a zombie that is not closed stays a zombie, because it is not the current run
		if closeStatus != persistence.WorkflowCloseStatusNone {
			return mutableState.UpdateWorkflowStateCloseStatus(persistence.WorkflowStateCompleted, closeStatus)
		}
		return nil

	default:
		return &types.InternalServiceError{Message: "workflow import in progress is not preparing or a zombie"}
	}
}
