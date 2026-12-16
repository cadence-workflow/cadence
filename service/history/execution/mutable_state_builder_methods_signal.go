// The MIT License (MIT)

// Copyright (c) 2017-2020 Uber Technologies Inc.

// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package execution

import (
	"fmt"

	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/definition"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
)

func (e *mutableStateBuilder) IsSignalRequested(
	requestID string,
) bool {

	if _, ok := e.pendingSignalRequestedIDs[requestID]; ok {
		return true
	}
	return false
}

// GetSignalInfo get details about a signal request that is currently in progress.
func (e *mutableStateBuilder) GetSignalInfo(
	initiatedEventID int64,
) (*persistence.SignalInfo, bool) {

	ri, ok := e.pendingSignalInfoIDs[initiatedEventID]
	return ri, ok
}

func (e *mutableStateBuilder) GetPendingSignalExternalInfos() map[int64]*persistence.SignalInfo {
	return e.pendingSignalInfoIDs

}

func (e *mutableStateBuilder) AddWorkflowExecutionSignaled(
	signalName string,
	input []byte,
	identity string,
	requestID string,
) (*types.HistoryEvent, error) {

	return e.addWorkflowExecutionSignaled(signalName, input, identity, requestID, nil)
}

func (e *mutableStateBuilder) AddReappliedWorkflowExecutionSignaled(
	event *types.HistoryEvent,
	sourceRunID string,
) (*types.HistoryEvent, error) {
	signal := event.GetWorkflowExecutionSignaledEventAttributes()
	origin := signal.GetOrigin()
	if origin == nil && e.config.EnableReappliedSignalOrigin() {
		origin = signalOrigin(event, sourceRunID)
	}
	reapplied, err := e.addWorkflowExecutionSignaled(signal.GetSignalName(), signal.GetInput(), signal.GetIdentity(), "", origin)
	if err == nil && origin == nil {
		// Retain the legacy, in-memory deduplication until all replication consumers support origins.
		id := definition.GenerateDeduplicationKey(SignalReapplyDedupID(event, sourceRunID))
		if _, exists := e.appliedEvents[id]; !exists {
			e.appliedEvents[id] = false
		}
	}
	return reapplied, err
}

func (e *mutableStateBuilder) addWorkflowExecutionSignaled(
	signalName string,
	input []byte,
	identity string,
	requestID string,
	origin *types.HistoryEventReference,
) (*types.HistoryEvent, error) {
	opTag := tag.WorkflowActionWorkflowSignaled
	if err := e.checkMutability(opTag); err != nil {
		return nil, err
	}

	event := e.hBuilder.AddWorkflowExecutionSignaledEvent(signalName, input, identity, requestID)
	event.WorkflowExecutionSignaledEventAttributes.Origin = origin
	if err := e.ReplicateWorkflowExecutionSignaled(event); err != nil {
		return nil, err
	}
	return event, nil
}

func (e *mutableStateBuilder) ReplicateWorkflowExecutionSignaled(
	event *types.HistoryEvent,
) error {

	// This also rebuilds the dedup set when history is replayed on another cluster.
	signal := event.WorkflowExecutionSignaledEventAttributes
	e.recordReappliedSignal(signal.Origin, event.ID == constants.BufferedEventID)

	e.executionInfo.SignalCount++
	e.insertWorkflowRequest(persistence.WorkflowRequest{
		RequestID:   signal.RequestID,
		Version:     event.Version,
		RequestType: persistence.WorkflowRequestTypeSignal,
	})
	return nil
}

// A buffered signal can be discarded at workflow close. Keep its key available for
// retries, and persist the key only after the signal survives trimming and gets an event ID.
func (e *mutableStateBuilder) recordReappliedSignal(origin *types.HistoryEventReference, buffered bool) {
	if origin == nil {
		return
	}
	key := definition.NewEventReappliedID(origin.RunID, origin.EventID, origin.Version)
	if buffered {
		if e.bufferedReappliedEvents == nil {
			e.bufferedReappliedEvents = make(map[string]struct{})
		}
		e.bufferedReappliedEvents[definition.GenerateDeduplicationKey(key)] = struct{}{}
		return
	}
	if e.appliedEvents[definition.GenerateDeduplicationKey(key)] {
		return
	}
	e.UpdateDuplicatedResource(key)
	e.executionInfo.AppliedSignalOrigins = append(e.executionInfo.AppliedSignalOrigins, *origin)
	e.appliedSignalOriginsAdded++
	e.metricsClient.IncCounter(metrics.HistoryReapplyEventsScope, metrics.AppliedSignalOriginRecordedCount)
}

// SignalReapplyDedupID identifies the original signal even after a reset copies it.
func SignalReapplyDedupID(event *types.HistoryEvent, sourceRunID string) definition.EventReappliedID {
	origin := signalOrigin(event, sourceRunID)
	return definition.NewEventReappliedID(origin.RunID, origin.EventID, origin.Version)
}

func signalOrigin(event *types.HistoryEvent, sourceRunID string) *types.HistoryEventReference {
	if signal := event.GetWorkflowExecutionSignaledEventAttributes(); signal != nil && signal.Origin != nil {
		return signal.Origin
	}
	return &types.HistoryEventReference{RunID: sourceRunID, EventID: event.ID, Version: event.Version}
}

func (e *mutableStateBuilder) AddExternalWorkflowExecutionSignaled(
	initiatedID int64,
	domain string,
	workflowID string,
	runID string,
	control []byte,
) (*types.HistoryEvent, error) {

	opTag := tag.WorkflowActionExternalWorkflowSignalRequested
	if err := e.checkMutability(opTag); err != nil {
		return nil, err
	}

	_, ok := e.GetSignalInfo(initiatedID)
	if !ok {
		e.logWarn(mutableStateInvalidHistoryActionMsg, opTag,
			tag.WorkflowEventID(e.GetNextEventID()),
			tag.ErrorTypeInvalidHistoryAction,
			tag.WorkflowInitiatedID(initiatedID))
		return nil, e.createInternalServerError(opTag)
	}

	event := e.hBuilder.AddExternalWorkflowExecutionSignaled(initiatedID, domain, workflowID, runID, control)
	if err := e.ReplicateExternalWorkflowExecutionSignaled(event); err != nil {
		return nil, err
	}
	return event, nil
}

func (e *mutableStateBuilder) ReplicateExternalWorkflowExecutionSignaled(
	event *types.HistoryEvent,
) error {

	initiatedID := event.ExternalWorkflowExecutionSignaledEventAttributes.GetInitiatedEventID()

	return e.DeletePendingSignal(initiatedID)
}

func (e *mutableStateBuilder) AddSignalExternalWorkflowExecutionFailedEvent(
	decisionTaskCompletedEventID int64,
	initiatedID int64,
	domain string,
	workflowID string,
	runID string,
	control []byte,
	cause types.SignalExternalWorkflowExecutionFailedCause,
) (*types.HistoryEvent, error) {

	opTag := tag.WorkflowActionExternalWorkflowSignalFailed
	if err := e.checkMutability(opTag); err != nil {
		return nil, err
	}

	_, ok := e.GetSignalInfo(initiatedID)
	if !ok {
		e.logWarn(mutableStateInvalidHistoryActionMsg, opTag,
			tag.WorkflowEventID(e.GetNextEventID()),
			tag.ErrorTypeInvalidHistoryAction,
			tag.WorkflowInitiatedID(initiatedID))
		return nil, e.createInternalServerError(opTag)
	}

	event := e.hBuilder.AddSignalExternalWorkflowExecutionFailedEvent(decisionTaskCompletedEventID, initiatedID, domain,
		workflowID, runID, control, cause)
	if err := e.ReplicateSignalExternalWorkflowExecutionFailedEvent(event); err != nil {
		return nil, err
	}
	return event, nil
}

func (e *mutableStateBuilder) ReplicateSignalExternalWorkflowExecutionFailedEvent(
	event *types.HistoryEvent,
) error {

	initiatedID := event.SignalExternalWorkflowExecutionFailedEventAttributes.GetInitiatedEventID()

	return e.DeletePendingSignal(initiatedID)
}

func (e *mutableStateBuilder) AddSignalRequested(
	requestID string,
) {

	if e.pendingSignalRequestedIDs == nil {
		e.pendingSignalRequestedIDs = make(map[string]struct{})
	}
	if e.updateSignalRequestedIDs == nil {
		e.updateSignalRequestedIDs = make(map[string]struct{})
	}
	e.pendingSignalRequestedIDs[requestID] = struct{}{} // add requestID to set
	e.updateSignalRequestedIDs[requestID] = struct{}{}
}

func (e *mutableStateBuilder) DeleteSignalRequested(
	requestID string,
) {

	delete(e.pendingSignalRequestedIDs, requestID)
	delete(e.updateSignalRequestedIDs, requestID)
	e.deleteSignalRequestedIDs[requestID] = struct{}{}
}

func (e *mutableStateBuilder) AddSignalExternalWorkflowExecutionInitiatedEvent(
	decisionCompletedEventID int64,
	signalRequestID string,
	request *types.SignalExternalWorkflowExecutionDecisionAttributes,
) (*types.HistoryEvent, *persistence.SignalInfo, error) {

	opTag := tag.WorkflowActionExternalWorkflowSignalInitiated
	if err := e.checkMutability(opTag); err != nil {
		return nil, nil, err
	}

	event := e.hBuilder.AddSignalExternalWorkflowExecutionInitiatedEvent(decisionCompletedEventID, request)
	si, err := e.ReplicateSignalExternalWorkflowExecutionInitiatedEvent(decisionCompletedEventID, event, signalRequestID)
	if err != nil {
		return nil, nil, err
	}
	return event, si, nil
}

func (e *mutableStateBuilder) ReplicateSignalExternalWorkflowExecutionInitiatedEvent(
	firstEventID int64,
	event *types.HistoryEvent,
	signalRequestID string,
) (*persistence.SignalInfo, error) {

	// TODO: Consider also writing signalRequestID to history event
	initiatedEventID := event.ID
	attributes := event.SignalExternalWorkflowExecutionInitiatedEventAttributes
	si := &persistence.SignalInfo{
		Version:               event.Version,
		InitiatedEventBatchID: firstEventID,
		InitiatedID:           initiatedEventID,
		SignalRequestID:       signalRequestID,
		SignalName:            attributes.GetSignalName(),
		Input:                 attributes.Input,
		Control:               attributes.Control,
	}

	e.pendingSignalInfoIDs[si.InitiatedID] = si
	e.updateSignalInfos[si.InitiatedID] = si

	return si, e.taskGenerator.GenerateSignalExternalTasks(event)
}

// DeletePendingSignal deletes details about a SignalInfo
func (e *mutableStateBuilder) DeletePendingSignal(
	initiatedEventID int64,
) error {

	if _, ok := e.pendingSignalInfoIDs[initiatedEventID]; ok {
		delete(e.pendingSignalInfoIDs, initiatedEventID)
	} else {
		e.logError(
			fmt.Sprintf("unable to find signal external workflow event ID: %v in mutable state", initiatedEventID),
			tag.ErrorTypeInvalidMutableStateAction,
		)
		// log data inconsistency instead of returning an error
		e.logDataInconsistency()
	}

	delete(e.updateSignalInfos, initiatedEventID)
	e.deleteSignalInfos[initiatedEventID] = struct{}{}
	return nil
}
