package execution

import (
	"fmt"
	"time"

	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/persistence"
	commonsemaphore "github.com/uber/cadence/common/semaphore"
	"github.com/uber/cadence/common/types"
)

// GetSemaphoreInfo gets details about one hold this run has, granted or still waiting.
func (e *mutableStateBuilder) GetSemaphoreInfo(
	initiatedEventID int64,
) (*persistence.SemaphoreInfo, bool) {

	semaphoreInfo, ok := e.pendingSemaphoreInfoIDs[initiatedEventID]
	return semaphoreInfo, ok
}

// GetSemaphoreInfoByName gets the run's hold on semaphoreName, granted or still waiting.
func (e *mutableStateBuilder) GetSemaphoreInfoByName(
	semaphoreName string,
) (*persistence.SemaphoreInfo, bool) {

	for _, semaphoreInfo := range e.pendingSemaphoreInfoIDs {
		if semaphoreInfo.SemaphoreName == semaphoreName {
			return semaphoreInfo, true
		}
	}
	return nil, false
}

func (e *mutableStateBuilder) GetPendingSemaphoreInfos() map[int64]*persistence.SemaphoreInfo {
	return e.pendingSemaphoreInfoIDs
}

// DeleteSemaphoreInfo removes the hold started by initiatedEventID.
func (e *mutableStateBuilder) DeleteSemaphoreInfo(
	initiatedEventID int64,
) error {

	if _, ok := e.pendingSemaphoreInfoIDs[initiatedEventID]; ok {
		delete(e.pendingSemaphoreInfoIDs, initiatedEventID)
	} else {
		e.logError(
			fmt.Sprintf("unable to find semaphore hold event ID: %v in mutable state", initiatedEventID),
			tag.ErrorTypeInvalidMutableStateAction,
		)
		// log data inconsistency instead of returning an error
		e.logDataInconsistency()
	}

	delete(e.updateSemaphoreInfos, initiatedEventID)
	e.deleteSemaphoreInfos[initiatedEventID] = struct{}{}
	return nil
}

// AddSemaphoreAcquireInitiatedEvent records an acquire and starts its hold with no token yet.
// It refuses the acquire if the run already has a hold.
func (e *mutableStateBuilder) AddSemaphoreAcquireInitiatedEvent(
	decisionCompletedEventID int64,
	request *types.AcquireSemaphoreDecisionAttributes,
) (*types.HistoryEvent, *persistence.SemaphoreInfo, error) {

	opTag := tag.WorkflowActionSemaphoreAcquireInitiated
	if err := e.checkMutability(opTag); err != nil {
		return nil, nil, err
	}

	// Only the active side checks this. Replicate must accept whatever the active side recorded.
	if len(e.pendingSemaphoreInfoIDs) > 0 {
		e.logWarn(mutableStateInvalidHistoryActionMsg, opTag,
			tag.WorkflowEventID(e.GetNextEventID()),
			tag.ErrorTypeInvalidHistoryAction,
			tag.SemaphoreName(request.GetSemaphoreName()))
		return nil, nil, e.createCallerError(opTag)
	}

	event := e.hBuilder.AddSemaphoreAcquireInitiatedEvent(decisionCompletedEventID, request)
	semaphoreInfo, err := e.ReplicateSemaphoreAcquireInitiatedEvent(event)
	if err != nil {
		return nil, nil, err
	}
	return event, semaphoreInfo, nil
}

// ReplicateSemaphoreAcquireInitiatedEvent starts the hold and adds the transfer task that acquires its
// token and the timer task that ends the acquire at its deadline.
func (e *mutableStateBuilder) ReplicateSemaphoreAcquireInitiatedEvent(
	event *types.HistoryEvent,
) (*persistence.SemaphoreInfo, error) {

	attributes := event.SemaphoreAcquireInitiatedEventAttributes
	semaphoreInfo := &persistence.SemaphoreInfo{
		Version:       event.Version,
		InitiatedID:   event.ID,
		SemaphoreName: attributes.GetSemaphoreName(),
		OwnerID: commonsemaphore.Owner{
			WorkflowID: e.executionInfo.WorkflowID,
			RunID:      e.executionInfo.RunID,
			HoldID:     event.ID,
		}.String(),
		// Measured from the event's own timestamp, not the clock, so replay gets the same deadline.
		// Cut to milliseconds, which Cassandra keeps, so the stored value matches.
		AcquireDeadline: time.Unix(0, event.GetTimestamp()).
			Add(time.Duration(attributes.GetWaitTimeoutSeconds()) * time.Second).
			Truncate(time.Millisecond),
	}

	if e.pendingSemaphoreInfoIDs == nil {
		e.pendingSemaphoreInfoIDs = make(map[int64]*persistence.SemaphoreInfo)
	}
	e.pendingSemaphoreInfoIDs[semaphoreInfo.InitiatedID] = semaphoreInfo
	e.updateSemaphoreInfos[semaphoreInfo.InitiatedID] = semaphoreInfo

	if err := e.taskGenerator.GenerateAcquireSemaphoreTasks(semaphoreInfo.InitiatedID); err != nil {
		return nil, err
	}
	return semaphoreInfo, e.taskGenerator.GenerateSemaphoreAcquireTimeoutTasks(semaphoreInfo.InitiatedID)
}

// AddSemaphoreAcquiredEvent records that the acquire started by initiatedEventID was granted
// tokenID. The hold must exist and have no token yet.
func (e *mutableStateBuilder) AddSemaphoreAcquiredEvent(
	initiatedEventID int64,
	tokenID int32,
) (*types.HistoryEvent, error) {

	opTag := tag.WorkflowActionSemaphoreAcquired
	if err := e.checkMutability(opTag); err != nil {
		return nil, err
	}

	semaphoreInfo, ok := e.GetSemaphoreInfo(initiatedEventID)
	// Only a hold still waiting for its token can be granted. Callers check this first, so this
	// fires only on a caller bug. Refuse, so a bad grant never reaches history.
	if !ok || semaphoreInfo.HasToken() {
		e.logWarn(mutableStateInvalidHistoryActionMsg, opTag,
			tag.WorkflowEventID(e.GetNextEventID()),
			tag.ErrorTypeInvalidHistoryAction,
			tag.Bool(ok),
			tag.WorkflowInitiatedID(initiatedEventID))
		return nil, e.createInternalServerError(opTag)
	}

	event := e.hBuilder.AddSemaphoreAcquiredEvent(initiatedEventID, tokenID)
	if err := e.ReplicateSemaphoreAcquiredEvent(event); err != nil {
		return nil, err
	}
	return event, nil
}

// ReplicateSemaphoreAcquiredEvent saves the granted token on the hold and re-sends the activities
// and child workflows that were waiting for it.
func (e *mutableStateBuilder) ReplicateSemaphoreAcquiredEvent(
	event *types.HistoryEvent,
) error {

	attributes := event.SemaphoreAcquiredEventAttributes
	initiatedEventID := attributes.GetInitiatedEventID()

	semaphoreInfo, ok := e.GetSemaphoreInfo(initiatedEventID)
	if !ok {
		e.logError(
			"Unable to find semaphore hold",
			tag.ErrorTypeInvalidMutableStateAction,
			tag.WorkflowEventID(e.GetNextEventID()),
			tag.WorkflowInitiatedID(initiatedEventID),
		)
		return ErrMissingSemaphoreInfo
	}
	semaphoreInfo.Version = event.Version
	semaphoreInfo.TokenID = int(attributes.GetTokenID())
	e.updateSemaphoreInfos[initiatedEventID] = semaphoreInfo

	return e.taskGenerator.GenerateUnstartedWorkTasks(initiatedEventID)
}

// AddSemaphoreTokenLostEvent records that the hold started by initiatedEventID lost its token, and
// the cause. The hold must have a token.
func (e *mutableStateBuilder) AddSemaphoreTokenLostEvent(
	initiatedEventID int64,
	cause types.SemaphoreTokenLostCause,
) (*types.HistoryEvent, error) {

	opTag := tag.WorkflowActionSemaphoreTokenLost
	if err := e.checkMutability(opTag); err != nil {
		return nil, err
	}

	semaphoreInfo, ok := e.GetSemaphoreInfo(initiatedEventID)
	// Only a hold with a token can lose it.
	if !ok || !semaphoreInfo.HasToken() {
		e.logWarn(mutableStateInvalidHistoryActionMsg, opTag,
			tag.WorkflowEventID(e.GetNextEventID()),
			tag.ErrorTypeInvalidHistoryAction,
			tag.Bool(ok),
			tag.WorkflowInitiatedID(initiatedEventID))
		return nil, e.createInternalServerError(opTag)
	}

	event := e.hBuilder.AddSemaphoreTokenLostEvent(initiatedEventID, int32(semaphoreInfo.TokenID), cause)
	if err := e.ReplicateSemaphoreTokenLostEvent(event); err != nil {
		return nil, err
	}
	return event, nil
}

// ReplicateSemaphoreTokenLostEvent clears the hold's token and deadline and adds a transfer task
// to acquire a new token. A re-acquire has no deadline, so the timeout task generator adds no timer.
func (e *mutableStateBuilder) ReplicateSemaphoreTokenLostEvent(
	event *types.HistoryEvent,
) error {

	initiatedEventID := event.SemaphoreTokenLostEventAttributes.GetInitiatedEventID()
	semaphoreInfo, ok := e.GetSemaphoreInfo(initiatedEventID)
	if !ok {
		e.logError(
			"Unable to find semaphore hold",
			tag.ErrorTypeInvalidMutableStateAction,
			tag.WorkflowEventID(e.GetNextEventID()),
			tag.WorkflowInitiatedID(initiatedEventID),
		)
		return ErrMissingSemaphoreInfo
	}
	semaphoreInfo.Version = event.Version
	semaphoreInfo.TokenID = constants.NoSemaphoreTokenID
	semaphoreInfo.AcquireDeadline = time.Time{}
	e.updateSemaphoreInfos[initiatedEventID] = semaphoreInfo

	if err := e.taskGenerator.GenerateAcquireSemaphoreTasks(initiatedEventID); err != nil {
		return err
	}
	return e.taskGenerator.GenerateSemaphoreAcquireTimeoutTasks(initiatedEventID)
}

// AddSemaphoreAcquireFailedEvent records that the hold's acquire failed and deletes the hold. The
// hold must have no token.
func (e *mutableStateBuilder) AddSemaphoreAcquireFailedEvent(
	initiatedEventID int64,
	cause types.SemaphoreAcquireFailedCause,
) (*types.HistoryEvent, error) {

	opTag := tag.WorkflowActionSemaphoreAcquireFailed
	if err := e.checkMutability(opTag); err != nil {
		return nil, err
	}

	semaphoreInfo, ok := e.GetSemaphoreInfo(initiatedEventID)
	// Callers check the hold first, so reaching this is a caller bug.
	if !ok || semaphoreInfo.HasToken() {
		e.logWarn(mutableStateInvalidHistoryActionMsg, opTag,
			tag.WorkflowEventID(e.GetNextEventID()),
			tag.ErrorTypeInvalidHistoryAction,
			tag.Bool(ok),
			tag.WorkflowInitiatedID(initiatedEventID))
		return nil, e.createInternalServerError(opTag)
	}

	event := e.hBuilder.AddSemaphoreAcquireFailedEvent(initiatedEventID, cause)
	if err := e.ReplicateSemaphoreAcquireFailedEvent(event); err != nil {
		return nil, err
	}
	return event, nil
}

// ReplicateSemaphoreAcquireFailedEvent deletes the hold and re-sends the tasks that were waiting for
// its token, since no grant will come. The hold has no token, so it adds no release task.
func (e *mutableStateBuilder) ReplicateSemaphoreAcquireFailedEvent(
	event *types.HistoryEvent,
) error {

	initiatedEventID := event.SemaphoreAcquireFailedEventAttributes.GetInitiatedEventID()
	if _, ok := e.GetSemaphoreInfo(initiatedEventID); ok {
		if err := e.taskGenerator.GenerateUnstartedWorkTasks(initiatedEventID); err != nil {
			return err
		}
	}
	return e.DeleteSemaphoreInfo(initiatedEventID)
}

// AddSemaphoreReleasedEvent releases the hold started by initiatedEventID. It refuses a missing hold.
func (e *mutableStateBuilder) AddSemaphoreReleasedEvent(
	decisionCompletedEventID int64,
	initiatedEventID int64,
) (*types.HistoryEvent, error) {

	opTag := tag.WorkflowActionSemaphoreReleased
	if err := e.checkMutability(opTag); err != nil {
		return nil, err
	}

	semaphoreInfo, ok := e.GetSemaphoreInfo(initiatedEventID)
	if !ok {
		e.logWarn(mutableStateInvalidHistoryActionMsg, opTag,
			tag.WorkflowEventID(e.GetNextEventID()),
			tag.ErrorTypeInvalidHistoryAction,
			tag.WorkflowInitiatedID(initiatedEventID))
		return nil, e.createCallerError(opTag)
	}

	event := e.hBuilder.AddSemaphoreReleasedEvent(decisionCompletedEventID, initiatedEventID, int32(semaphoreInfo.TokenID))
	if err := e.ReplicateSemaphoreReleasedEvent(event); err != nil {
		return nil, err
	}
	return event, nil
}

// ReplicateSemaphoreReleasedEvent removes the hold and adds the transfer task that frees its token in
// Matching. If the hold had no token, it also re-sends the tasks that were waiting for one, since no
// grant will come.
func (e *mutableStateBuilder) ReplicateSemaphoreReleasedEvent(
	event *types.HistoryEvent,
) error {

	initiatedEventID := event.SemaphoreReleasedEventAttributes.GetInitiatedEventID()
	if semaphoreInfo, ok := e.GetSemaphoreInfo(initiatedEventID); ok {
		if err := e.taskGenerator.GenerateReleaseSemaphoreTasks(initiatedEventID); err != nil {
			return err
		}
		if !semaphoreInfo.HasToken() {
			if err := e.taskGenerator.GenerateUnstartedWorkTasks(initiatedEventID); err != nil {
				return err
			}
		}
	}
	return e.DeleteSemaphoreInfo(initiatedEventID)
}
