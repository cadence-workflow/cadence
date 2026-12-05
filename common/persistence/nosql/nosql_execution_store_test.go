// Copyright (c) 2023 Uber Technologies, Inc.
//
// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in
// all copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
// THE SOFTWARE.

package nosql

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	commonconstants "github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/persistence/nosql/nosqlplugin"
	"github.com/uber/cadence/common/persistence/serialization"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/constants"
)

func TestCreateWorkflowExecution(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name          string
		setupMock     func(*nosqlplugin.MockDB, int) // Now accepts shard ID as parameter
		expectedResp  *persistence.CreateWorkflowExecutionResponse
		expectedError error
	}{
		{
			name: "success",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
				mockDB.EXPECT().
					InsertWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil)
			},
			expectedResp:  &persistence.CreateWorkflowExecutionResponse{},
			expectedError: nil,
		},
		{
			name: "ShardRangeIDNotMatch condition failure",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
				err := &nosqlplugin.WorkflowOperationConditionFailure{
					ShardRangeIDNotMatch: common.Int64Ptr(456),
				}
				mockDB.EXPECT().
					InsertWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(err)
			},
			expectedResp: nil, // No response expected on error
			expectedError: &persistence.ShardOwnershipLostError{
				ShardID: 123,
				Msg:     "Failed to create workflow execution.  Request RangeID: 123, Actual RangeID: 456",
			},
		},
		{
			name: "WorkflowExecutionAlreadyExists condition failure",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
				err := &nosqlplugin.WorkflowOperationConditionFailure{
					WorkflowExecutionAlreadyExists: &nosqlplugin.WorkflowExecutionAlreadyExists{
						OtherInfo:        "Workflow with ID already exists",
						CreateRequestID:  "existing-request-id",
						RunID:            "existing-run-id",
						State:            persistence.WorkflowStateCompleted,
						CloseStatus:      persistence.WorkflowCloseStatusCompleted,
						LastWriteVersion: 123,
					},
				}
				mockDB.EXPECT().
					InsertWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(err)
			},
			expectedResp: nil, // No response expected on error
			expectedError: &persistence.WorkflowExecutionAlreadyStartedError{
				Msg:              "Workflow with ID already exists",
				StartRequestID:   "existing-request-id",
				RunID:            "existing-run-id",
				State:            persistence.WorkflowStateCompleted,
				CloseStatus:      persistence.WorkflowCloseStatusCompleted,
				LastWriteVersion: 123,
			},
		},
		{
			name: "Unknown condition failure",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
				err := &nosqlplugin.WorkflowOperationConditionFailure{
					UnknownConditionFailureDetails: common.StringPtr("Unknown error occurred during operation"),
				}
				mockDB.EXPECT().
					InsertWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(err)
			},
			expectedResp: nil,
			expectedError: &persistence.ConditionFailedError{
				Msg: "Unknown error occurred during operation",
			},
		},
		{
			name: "Current workflow condition failure",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
				err := &nosqlplugin.WorkflowOperationConditionFailure{
					CurrentWorkflowConditionFailInfo: common.StringPtr("Current workflow condition failed"),
				}
				mockDB.EXPECT().
					InsertWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(err)
			},
			expectedResp: nil,
			expectedError: &persistence.CurrentWorkflowConditionFailedError{
				Msg: "Current workflow condition failed",
			},
		},
		{
			name: "Unexpected error type leading to unsupported condition failure",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
				// Simulate returning an unexpected error type from the mock
				unexpectedErr := errors.New("unexpected error type")
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true).AnyTimes()
				mockDB.EXPECT().
					InsertWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(unexpectedErr)
			},
			expectedResp:  nil,
			expectedError: fmt.Errorf("unsupported conditionFailureReason error"), // Expected generic error for unexpected conditions
		},
		{
			name: "Duplicate request error",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true).AnyTimes()
				mockDB.EXPECT().
					InsertWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&nosqlplugin.WorkflowOperationConditionFailure{
						DuplicateRequest: &nosqlplugin.DuplicateRequest{
							RequestType: persistence.WorkflowRequestTypeSignal,
							RunID:       "test-run-id",
						},
					})
			},
			expectedResp: nil,
			expectedError: &persistence.DuplicateRequestError{
				RequestType: persistence.WorkflowRequestTypeSignal,
				RunID:       "test-run-id",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			controller := gomock.NewController(t)

			mockDB := nosqlplugin.NewMockDB(controller)
			store := newTestNosqlExecutionStore(mockDB, log.NewNoop())
			shardID := testExecutionShardID

			tc.setupMock(mockDB, shardID)

			resp, err := store.CreateWorkflowExecution(ctx, newCreateWorkflowExecutionRequest())

			if diff := cmp.Diff(tc.expectedResp, resp); diff != "" {
				t.Errorf("CreateWorkflowExecution() response mismatch (-want +got):\n%s", diff)
			}
			if tc.expectedError != nil {
				require.ErrorAs(t, err, &tc.expectedError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestUpdateWorkflowExecution(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name          string
		setupMock     func(*nosqlplugin.MockDB, int)
		request       func() *persistence.InternalUpdateWorkflowExecutionRequest
		expectedError error
	}{
		{
			name: "success",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
				mockDB.EXPECT().
					UpdateWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), nil, gomock.Any(), gomock.Any()).
					Return(nil)
			},
			request:       newUpdateWorkflowExecutionRequest,
			expectedError: nil,
		},
		{
			name: "Success - UpdateWorkflowModeIgnoreCurrent",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
				mockDB.EXPECT().
					UpdateWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), nil, gomock.Any(), gomock.Any()).
					Return(nil)
			},
			request: func() *persistence.InternalUpdateWorkflowExecutionRequest {
				req := newUpdateWorkflowExecutionRequest()
				req.Mode = persistence.UpdateWorkflowModeIgnoreCurrent
				return req
			},
			expectedError: nil,
		},
		{
			name: "Duplicate request error",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
				mockDB.EXPECT().
					UpdateWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), nil, gomock.Any(), gomock.Any()).
					Return(&nosqlplugin.WorkflowOperationConditionFailure{
						DuplicateRequest: &nosqlplugin.DuplicateRequest{
							RequestType: persistence.WorkflowRequestTypeSignal,
							RunID:       "test-run-id",
						},
					})
			},
			request: newUpdateWorkflowExecutionRequest,
			expectedError: &persistence.DuplicateRequestError{
				RequestType: persistence.WorkflowRequestTypeSignal,
				RunID:       "test-run-id",
			},
		},
		{
			name: "UpdateWorkflowModeBypassCurrent - assertNotCurrentExecution failure",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
				mockDB.EXPECT().
					SelectCurrentWorkflow(gomock.Any(), shardID, constants.TestDomainID, constants.TestWorkflowID).
					Return(&nosqlplugin.CurrentWorkflowRow{
						RunID: constants.TestRunID,
					}, nil).
					Times(1)
				mockDB.EXPECT().
					UpdateWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), nil, gomock.Any(), gomock.Any()).
					Times(0)
			},
			request: func() *persistence.InternalUpdateWorkflowExecutionRequest {
				req := newUpdateWorkflowExecutionRequest()
				req.Mode = persistence.UpdateWorkflowModeBypassCurrent
				// BypassCurrent is invalid for CREATED/RUNNING workflows; set a terminal state so the
				// request passes ValidateUpdateWorkflowModeState and reaches assertNotCurrentExecution.
				req.UpdateWorkflowMutation.ExecutionInfo.State = persistence.WorkflowStateCompleted
				req.UpdateWorkflowMutation.ExecutionInfo.CloseStatus = persistence.WorkflowCloseStatusCompleted
				return req
			},
			expectedError: &persistence.ConditionFailedError{},
		},
		{
			name: "Unknown update mode",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
			},
			request: func() *persistence.InternalUpdateWorkflowExecutionRequest {
				req := newUpdateWorkflowExecutionRequest()
				req.Mode = -1
				return req
			},
			expectedError: &types.InternalServiceError{Message: "UpdateWorkflowExecution: unknown mode: -1"},
		},
		{
			name: "Bypass_current_execution_failure_due_to_assertNotCurrentExecution",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
				mockDB.EXPECT().
					SelectCurrentWorkflow(gomock.Any(), shardID, constants.TestDomainID, constants.TestWorkflowID).
					Return(&nosqlplugin.CurrentWorkflowRow{
						RunID: constants.TestRunID,
					}, nil).
					Times(1)
			},
			request: func() *persistence.InternalUpdateWorkflowExecutionRequest {
				req := newUpdateWorkflowExecutionRequest()
				req.Mode = persistence.UpdateWorkflowModeBypassCurrent
				// See comment above: ensure the request is valid for BypassCurrent.
				req.UpdateWorkflowMutation.ExecutionInfo.State = persistence.WorkflowStateCompleted
				req.UpdateWorkflowMutation.ExecutionInfo.CloseStatus = persistence.WorkflowCloseStatusCompleted
				return req
			},
			expectedError: &persistence.ConditionFailedError{},
		},
		{
			name: "Update with new snapshot (continue as new)",
			setupMock: func(mockDB *nosqlplugin.MockDB, shardID int) {
				// validate the NewWorkflowSnapshot's info is used to create the active cluster selection policy row
				info := newUpdateWorkflowExecutionRequestForContinueAsNew().NewWorkflowSnapshot.ExecutionInfo
				plcy := &nosqlplugin.ActiveClusterSelectionPolicyRow{
					ShardID:    shardID,
					DomainID:   info.DomainID,
					WorkflowID: info.WorkflowID,
					RunID:      info.RunID,
					Policy:     info.ActiveClusterSelectionPolicy,
				}
				mockDB.EXPECT().
					UpdateWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Not(nil), plcy, nil, gomock.Any(), gomock.Any()).
					Return(nil).Times(1)
			},
			request: func() *persistence.InternalUpdateWorkflowExecutionRequest {
				req := newUpdateWorkflowExecutionRequestForContinueAsNew()
				return req
			},
			expectedError: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			mockDB := nosqlplugin.NewMockDB(controller)
			mockTaskSerializer := serialization.NewMockTaskSerializer(controller)
			store := newTestNosqlExecutionStoreWithOptions(mockDB, log.NewNoop(), mockTaskSerializer, persistence.NewDefaultDynamicConfiguration())

			tc.setupMock(mockDB, 1)

			req := tc.request()
			err := store.UpdateWorkflowExecution(ctx, req)
			if tc.expectedError != nil {
				require.Error(t, err)
				require.IsType(t, tc.expectedError, err, "Error type does not match the expected one.")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestNosqlExecutionStore(t *testing.T) {
	ctx := context.Background()
	shardID := 1
	testCases := []struct {
		name          string
		setupMock     func(*gomock.Controller) *nosqlExecutionStore
		testFunc      func(*nosqlExecutionStore) error
		expectedError error
	}{
		{
			name: "CreateWorkflowExecution success",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					InsertWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil)
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				_, err := store.CreateWorkflowExecution(ctx, newCreateWorkflowExecutionRequest())
				return err
			},
			expectedError: nil,
		},
		{
			name: "CreateWorkflowExecution failure - workflow already exists",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					InsertWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&persistence.WorkflowExecutionAlreadyStartedError{}).Times(1)
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsTimeoutError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsThrottlingError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsDBUnavailableError(gomock.Any()).Return(false).AnyTimes()
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				_, err := store.CreateWorkflowExecution(ctx, newCreateWorkflowExecutionRequest())
				return err
			},
			expectedError: &persistence.WorkflowExecutionAlreadyStartedError{},
		},
		{
			name: "CreateWorkflowExecution failure - shard ownership lost",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					InsertWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&persistence.ShardOwnershipLostError{ShardID: shardID, Msg: "shard ownership lost"}).Times(1)
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsTimeoutError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsThrottlingError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsDBUnavailableError(gomock.Any()).Return(false).AnyTimes()
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				_, err := store.CreateWorkflowExecution(ctx, newCreateWorkflowExecutionRequest())
				return err
			},
			expectedError: &persistence.ShardOwnershipLostError{},
		},
		{
			name: "CreateWorkflowExecution failure - current workflow condition failed",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					InsertWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&persistence.CurrentWorkflowConditionFailedError{Msg: "current workflow condition failed"}).Times(1)
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsTimeoutError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsThrottlingError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsDBUnavailableError(gomock.Any()).Return(false).AnyTimes()
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				_, err := store.CreateWorkflowExecution(ctx, newCreateWorkflowExecutionRequest())
				return err
			},
			expectedError: &persistence.CurrentWorkflowConditionFailedError{},
		},
		{
			name: "CreateWorkflowExecution failure - generic internal service error",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					InsertWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&types.InternalServiceError{Message: "generic internal service error"}).Times(1)
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsTimeoutError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsThrottlingError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsDBUnavailableError(gomock.Any()).Return(false).AnyTimes()
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				_, err := store.CreateWorkflowExecution(ctx, newCreateWorkflowExecutionRequest())
				return err
			},
			expectedError: &types.InternalServiceError{},
		},
		{
			name: "CreateWorkflowExecution failure - duplicate request error",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					InsertWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&nosqlplugin.WorkflowOperationConditionFailure{
						DuplicateRequest: &nosqlplugin.DuplicateRequest{
							RunID: "abc",
						},
					}).Times(1)
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsTimeoutError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsThrottlingError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsDBUnavailableError(gomock.Any()).Return(false).AnyTimes()
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				_, err := store.CreateWorkflowExecution(ctx, newCreateWorkflowExecutionRequest())
				return err
			},
			expectedError: &persistence.DuplicateRequestError{},
		},
		{
			name: "GetWorkflowExecution success",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					SelectWorkflowExecution(ctx, shardID, gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&nosqlplugin.WorkflowExecution{}, nil).Times(1)
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				_, err := store.GetWorkflowExecution(ctx, newGetWorkflowExecutionRequest())
				return err
			},
			expectedError: nil,
		},
		{
			name: "GetWorkflowExecution failure - not found",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					SelectWorkflowExecution(ctx, shardID, gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil, &types.EntityNotExistsError{}).Times(1)
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true).AnyTimes()
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				_, err := store.GetWorkflowExecution(ctx, newGetWorkflowExecutionRequest())
				return err
			},
			expectedError: &types.EntityNotExistsError{},
		},
		{
			name: "UpdateWorkflowExecution success",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					UpdateWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Nil(), gomock.Any(), gomock.Any()).
					Return(nil).Times(1)
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				err := store.UpdateWorkflowExecution(ctx, newUpdateWorkflowExecutionRequest())
				return err
			},
			expectedError: nil,
		},
		{
			name: "UpdateWorkflowExecution failure - invalid update mode",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				// No operation expected on the DB due to invalid mode
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				request := newUpdateWorkflowExecutionRequest()
				request.Mode = persistence.UpdateWorkflowMode(-1)
				return store.UpdateWorkflowExecution(ctx, request)
			},
			expectedError: &types.InternalServiceError{},
		},
		{
			name: "UpdateWorkflowExecution failure - condition not met",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				conditionFailure := &nosqlplugin.WorkflowOperationConditionFailure{
					UnknownConditionFailureDetails: common.StringPtr("condition not met"),
				}
				mockDB.EXPECT().
					UpdateWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Nil(), gomock.Any(), gomock.Any()).
					Return(conditionFailure).Times(1)
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				return store.UpdateWorkflowExecution(ctx, newUpdateWorkflowExecutionRequest())
			},
			expectedError: &persistence.ConditionFailedError{},
		},
		{
			name: "UpdateWorkflowExecution failure - operational error",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					UpdateWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Nil(), gomock.Any(), gomock.Any()).
					Return(errors.New("database is unavailable")).Times(1)
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true).AnyTimes()
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				return store.UpdateWorkflowExecution(ctx, newUpdateWorkflowExecutionRequest())
			},
			expectedError: &types.InternalServiceError{Message: "database is unavailable"},
		},
		{
			name: "DeleteWorkflowExecution success",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					DeleteWorkflowExecution(ctx, shardID, gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil)
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				return store.DeleteWorkflowExecution(ctx, &persistence.DeleteWorkflowExecutionRequest{
					ShardID:    common.IntPtr(testExecutionShardID),
					DomainID:   "domainID",
					WorkflowID: "workflowID",
					RunID:      "runID",
				})
			},
			expectedError: nil,
		},
		{
			name: "DeleteWorkflowExecution failure - workflow does not exist",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					DeleteWorkflowExecution(ctx, shardID, gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&types.EntityNotExistsError{Message: "workflow does not exist"})
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true).AnyTimes()
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				return store.DeleteWorkflowExecution(ctx, &persistence.DeleteWorkflowExecutionRequest{
					ShardID:    common.IntPtr(testExecutionShardID),
					DomainID:   "domainID",
					WorkflowID: "workflowID",
					RunID:      "runID",
				})
			},
			expectedError: &types.EntityNotExistsError{Message: "workflow does not exist"},
		},
		{
			name: "DeleteCurrentWorkflowExecution success",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					DeleteCurrentWorkflow(ctx, shardID, gomock.Any(), gomock.Any(), gomock.Any()).
					Return(nil)
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				return store.DeleteCurrentWorkflowExecution(ctx, &persistence.DeleteCurrentWorkflowExecutionRequest{
					ShardID:    common.IntPtr(testExecutionShardID),
					DomainID:   "domainID",
					WorkflowID: "workflowID",
					RunID:      "runID",
				})
			},
			expectedError: nil,
		},
		{
			name: "DeleteCurrentWorkflowExecution failure - current workflow does not exist",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					DeleteCurrentWorkflow(ctx, shardID, gomock.Any(), gomock.Any(), gomock.Any()).
					Return(&types.EntityNotExistsError{Message: "current workflow does not exist"})
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true).AnyTimes()
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				return store.DeleteCurrentWorkflowExecution(ctx, &persistence.DeleteCurrentWorkflowExecutionRequest{
					ShardID:    common.IntPtr(testExecutionShardID),
					DomainID:   "domainID",
					WorkflowID: "workflowID",
					RunID:      "runID",
				})
			},
			expectedError: &types.EntityNotExistsError{Message: "current workflow does not exist"},
		},
		{
			name: "ListCurrentExecutions success",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					SelectAllCurrentWorkflows(ctx, shardID, gomock.Any(), gomock.Any()).
					Return([]*persistence.CurrentWorkflowExecution{}, nil, nil)
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				_, err := store.ListCurrentExecutions(ctx, &persistence.ListCurrentExecutionsRequest{ShardID: common.IntPtr(testExecutionShardID)})
				return err
			},
			expectedError: nil,
		},
		{
			name: "ListCurrentExecutions failure - database error",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					SelectAllCurrentWorkflows(ctx, shardID, gomock.Any(), gomock.Any()).
					Return(nil, nil, errors.New("database error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true).AnyTimes()
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				_, err := store.ListCurrentExecutions(ctx, &persistence.ListCurrentExecutionsRequest{ShardID: common.IntPtr(testExecutionShardID)})
				return err
			},
			expectedError: &types.InternalServiceError{Message: "database error"},
		},
		{
			name: "ListConcreteExecutions success - has executions",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				// Corrected return value type to match expected method signature
				executions := []*persistence.InternalListConcreteExecutionsEntity{
					{
						ExecutionInfo: &persistence.InternalWorkflowExecutionInfo{
							WorkflowID: "workflowID",
							RunID:      "runID",
						},
					},
				}
				mockDB.EXPECT().
					SelectAllWorkflowExecutions(ctx, shardID, gomock.Any(), gomock.Any()).
					Return(executions, nil, nil)
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				resp, err := store.ListConcreteExecutions(ctx, &persistence.ListConcreteExecutionsRequest{ShardID: common.IntPtr(testExecutionShardID)})
				if err != nil {
					return err
				}
				if len(resp.Executions) == 0 {
					return errors.New("expected to find executions")
				}
				return nil
			},
			expectedError: nil,
		},
		{
			name: "ListConcreteExecutions failure - database error",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					SelectAllWorkflowExecutions(ctx, shardID, gomock.Any(), gomock.Any()).
					Return(nil, nil, errors.New("database error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true).AnyTimes()
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				_, err := store.ListConcreteExecutions(ctx, &persistence.ListConcreteExecutionsRequest{ShardID: common.IntPtr(testExecutionShardID)})
				return err
			},
			expectedError: &types.InternalServiceError{Message: "database error"},
		},
		{
			name: "PutReplicationTaskToDLQ success",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				replicationTaskInfo := newInternalReplicationTaskInfo()

				mockDB.EXPECT().
					InsertReplicationDLQTask(ctx, shardID, "sourceCluster", &nosqlplugin.HistoryMigrationTask{
						Replication: &replicationTaskInfo,
						Task:        nil,
					}).Return(nil)

				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				taskInfo := newInternalReplicationTaskInfo()
				return store.PutReplicationTaskToDLQ(ctx, &persistence.InternalPutReplicationTaskToDLQRequest{
					ShardID:           common.IntPtr(testExecutionShardID),
					SourceClusterName: "sourceCluster",
					TaskInfo:          &taskInfo,
				})
			},
			expectedError: nil,
		},
		{
			name: "GetReplicationTasksFromDLQ success",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)

				nextPageToken := []byte("next-page-token")
				replicationTasks := []*nosqlplugin.HistoryMigrationTask{}
				mockDB.EXPECT().
					SelectReplicationDLQTasksOrderByTaskID(
						ctx,
						shardID,
						"sourceCluster",
						10,
						gomock.Any(),
						int64(0),
						int64(100),
					).Return(replicationTasks, nextPageToken, nil)
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				initialNextPageToken := []byte{}
				_, err := store.GetReplicationTasksFromDLQ(ctx, &persistence.GetReplicationTasksFromDLQRequest{
					ShardID:           common.IntPtr(testExecutionShardID),
					SourceClusterName: "sourceCluster",
					BatchSize:         10,
					NextPageToken:     initialNextPageToken,
					ReadLevel:         0,
					MaxReadLevel:      100,
				})

				return err
			},
			expectedError: nil,
		},
		{
			name: "GetReplicationTasksFromDLQ failure - invalid read levels",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				return newTestNosqlExecutionStore(nosqlplugin.NewMockDB(ctrl), log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				_, err := store.GetReplicationTasksFromDLQ(ctx, &persistence.GetReplicationTasksFromDLQRequest{
					ShardID:           common.IntPtr(testExecutionShardID),
					SourceClusterName: "sourceCluster",
					ReadLevel:         100,
					MaxReadLevel:      50,
					BatchSize:         10,
					NextPageToken:     []byte{},
				})
				return err
			},
			expectedError: &types.BadRequestError{Message: "ReadLevel cannot be higher than MaxReadLevel"},
		},
		{
			name: "GetReplicationDLQSize success",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					SelectReplicationDLQTasksCount(ctx, shardID, "sourceCluster").
					Return(int64(42), nil)
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				resp, err := store.GetReplicationDLQSize(ctx, &persistence.GetReplicationDLQSizeRequest{
					ShardID:           common.IntPtr(testExecutionShardID),
					SourceClusterName: "sourceCluster",
				})
				if err != nil {
					return err
				}
				if resp.Size != 42 {
					return errors.New("unexpected DLQ size")
				}
				return nil
			},
			expectedError: nil,
		},
		{
			name: "GetReplicationDLQSize failure - invalid source cluster name",
			setupMock: func(ctrl *gomock.Controller) *nosqlExecutionStore {
				mockDB := nosqlplugin.NewMockDB(ctrl)
				mockDB.EXPECT().
					SelectReplicationDLQTasksCount(ctx, shardID, "").
					Return(int64(0), nil)
				return newTestNosqlExecutionStore(mockDB, log.NewNoop())
			},
			testFunc: func(store *nosqlExecutionStore) error {
				_, err := store.GetReplicationDLQSize(ctx, &persistence.GetReplicationDLQSizeRequest{
					ShardID:           common.IntPtr(testExecutionShardID),
					SourceClusterName: "",
				})
				return err
			},
			expectedError: nil,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)

			store := tc.setupMock(ctrl)
			err := tc.testFunc(store)

			if tc.expectedError != nil {
				var expectedErrType error
				require.ErrorAs(t, err, &expectedErrType, "Expected error type does not match.")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestDeleteReplicationTaskFromDLQ(t *testing.T) {
	ctx := context.Background()
	shardID := 1

	tests := []struct {
		name          string
		sourceCluster string
		taskID        int64
		setupMock     func(*nosqlplugin.MockDB)
		expectedError error
	}{
		{
			name:          "success",
			sourceCluster: "sourceCluster",
			taskID:        1,
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().
					DeleteReplicationDLQTask(ctx, shardID, "sourceCluster", int64(1)).
					Return(nil)
			},
			expectedError: nil,
		},
		{
			name:          "database error",
			sourceCluster: "sourceCluster",
			taskID:        1,
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true).AnyTimes()
				mockDB.EXPECT().
					DeleteReplicationDLQTask(ctx, shardID, "sourceCluster", int64(1)).
					Return(errors.New("database error"))
			},
			expectedError: &types.InternalServiceError{Message: "database error"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			controller := gomock.NewController(t)

			mockDB := nosqlplugin.NewMockDB(controller)
			store := newTestNosqlExecutionStore(mockDB, log.NewNoop())

			tc.setupMock(mockDB)

			err := store.DeleteReplicationTaskFromDLQ(ctx, &persistence.DeleteReplicationTaskFromDLQRequest{
				ShardID:           common.IntPtr(testExecutionShardID),
				SourceClusterName: tc.sourceCluster,
				TaskID:            tc.taskID,
			})

			if tc.expectedError != nil {
				require.ErrorAs(t, err, &tc.expectedError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestRangeDeleteReplicationTaskFromDLQ(t *testing.T) {
	ctx := context.Background()
	shardID := 1

	tests := []struct {
		name             string
		sourceCluster    string
		inclusiveBeginID int64
		exclusiveEndID   int64
		setupMock        func(*nosqlplugin.MockDB)
		expectedError    error
	}{
		{
			name:             "success",
			sourceCluster:    "sourceCluster",
			inclusiveBeginID: 1,
			exclusiveEndID:   100,
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().
					RangeDeleteReplicationDLQTasks(ctx, shardID, "sourceCluster", int64(1), int64(100)).
					Return(nil)
			},
			expectedError: nil,
		},
		{
			name:             "database error",
			sourceCluster:    "sourceCluster",
			inclusiveBeginID: 1,
			exclusiveEndID:   100,
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true).AnyTimes()
				mockDB.EXPECT().
					RangeDeleteReplicationDLQTasks(ctx, shardID, "sourceCluster", int64(1), int64(100)).
					Return(errors.New("database error"))
			},
			expectedError: &types.InternalServiceError{Message: "database error"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			controller := gomock.NewController(t)

			mockDB := nosqlplugin.NewMockDB(controller)
			store := newTestNosqlExecutionStore(mockDB, log.NewNoop())

			tc.setupMock(mockDB)

			_, err := store.RangeDeleteReplicationTaskFromDLQ(ctx, &persistence.RangeDeleteReplicationTaskFromDLQRequest{
				ShardID:              common.IntPtr(testExecutionShardID),
				SourceClusterName:    tc.sourceCluster,
				InclusiveBeginTaskID: tc.inclusiveBeginID,
				ExclusiveEndTaskID:   tc.exclusiveEndID,
			})

			if tc.expectedError != nil {
				require.ErrorAs(t, err, &tc.expectedError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestCreateFailoverMarkerTasks(t *testing.T) {
	ctx := context.Background()
	shardID := 1

	tests := []struct {
		name          string
		rangeID       int64
		markers       []*persistence.FailoverMarkerTask
		setupMock     func(*nosqlplugin.MockDB, *serialization.MockTaskSerializer)
		expectedError error
	}{
		{
			name:    "success",
			rangeID: 123,
			markers: []*persistence.FailoverMarkerTask{
				{
					TaskData: persistence.TaskData{},
					DomainID: "testDomainID",
				},
			},
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockTaskSerializer.EXPECT().SerializeTask(persistence.HistoryTaskCategoryReplication, gomock.Any()).Return(persistence.DataBlob{
					Data:     []byte("1"),
					Encoding: commonconstants.EncodingTypeThriftRW,
				}, nil)
				mockDB.EXPECT().
					InsertReplicationTask(ctx, gomock.Any(), nosqlplugin.ShardCondition{ShardID: shardID, RangeID: 123}).
					Return(nil)
			},
			expectedError: nil,
		},
		{
			name:    "success with multiple markers",
			rangeID: 123,
			markers: []*persistence.FailoverMarkerTask{
				{
					TaskData: persistence.TaskData{},
					DomainID: "testDomainID1",
				},
				{
					TaskData: persistence.TaskData{},
					DomainID: "testDomainID2",
				},
			},
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockTaskSerializer.EXPECT().SerializeTask(persistence.HistoryTaskCategoryReplication, gomock.Any()).Return(persistence.DataBlob{
					Data:     []byte("1"),
					Encoding: commonconstants.EncodingTypeThriftRW,
				}, nil).Times(2)
				mockDB.EXPECT().
					InsertReplicationTask(ctx, gomock.Len(2), nosqlplugin.ShardCondition{ShardID: shardID, RangeID: 123}).
					Return(nil)
			},
			expectedError: nil,
		},
		{
			name:    "serialization error",
			rangeID: 123,
			markers: []*persistence.FailoverMarkerTask{
				{
					TaskData: persistence.TaskData{},
					DomainID: "testDomainID",
				},
			},
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockTaskSerializer.EXPECT().SerializeTask(persistence.HistoryTaskCategoryReplication, gomock.Any()).Return(persistence.DataBlob{}, errors.New("some error"))
			},
			expectedError: errors.New("some error"),
		},
		{
			name:    "CreateFailoverMarkerTasks failure - ShardOperationConditionFailure",
			rangeID: 123,
			markers: []*persistence.FailoverMarkerTask{
				{
					TaskData: persistence.TaskData{},
					DomainID: "testDomainID",
				},
			},
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockTaskSerializer.EXPECT().SerializeTask(persistence.HistoryTaskCategoryReplication, gomock.Any()).Return(persistence.DataBlob{
					Data:     []byte("1"),
					Encoding: commonconstants.EncodingTypeThriftRW,
				}, nil)
				conditionFailureErr := &nosqlplugin.ShardOperationConditionFailure{
					RangeID: 123,                      // Use direct int64 value
					Details: "Shard condition failed", // Use direct string value
				}
				mockDB.EXPECT().
					InsertReplicationTask(ctx, gomock.Any(), nosqlplugin.ShardCondition{ShardID: shardID, RangeID: 123}).
					Return(conditionFailureErr) // Simulate ShardOperationConditionFailure
			},
			expectedError: &persistence.ShardOwnershipLostError{
				ShardID: shardID,
				Msg:     "Failed to create workflow execution.  Request RangeID: 123, columns: (Shard condition failed)",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			controller := gomock.NewController(t)

			mockDB := nosqlplugin.NewMockDB(controller)
			mockTaskSerializer := serialization.NewMockTaskSerializer(controller)
			store := newTestNosqlExecutionStoreWithTaskSerializer(mockDB, log.NewNoop(), mockTaskSerializer)

			tc.setupMock(mockDB, mockTaskSerializer)

			err := store.CreateFailoverMarkerTasks(ctx, &persistence.CreateFailoverMarkersRequest{
				ShardID: common.IntPtr(testExecutionShardID),
				RangeID: tc.rangeID,
				Markers: tc.markers,
			})

			if tc.expectedError != nil {
				require.ErrorAs(t, err, &tc.expectedError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestCreateHistoryTasks(t *testing.T) {
	ctx := context.Background()
	shardID := 1

	domainA := "domainA"
	workflowA := "workflowA"
	runA := "runA"
	domainB := "domainB"
	workflowB := "workflowB"
	runB := "runB"

	newTransfer := func(domainID, workflowID, runID string, taskID int64) persistence.Task {
		return &persistence.DecisionTask{
			WorkflowIdentifier: persistence.WorkflowIdentifier{DomainID: domainID, WorkflowID: workflowID, RunID: runID},
			TaskData:           persistence.TaskData{TaskID: taskID},
			TaskList:           "tl",
			ScheduleID:         1,
		}
	}
	newTimer := func(domainID, workflowID, runID string, taskID int64) persistence.Task {
		return &persistence.UserTimerTask{
			WorkflowIdentifier: persistence.WorkflowIdentifier{DomainID: domainID, WorkflowID: workflowID, RunID: runID},
			TaskData:           persistence.TaskData{TaskID: taskID, VisibilityTimestamp: time.Unix(0, 100)},
			EventID:            7,
		}
	}

	t.Run("when tasks span multiple workflows it should prepare them by category with per-task owners", func(t *testing.T) {
		controller := gomock.NewController(t)
		mockDB := nosqlplugin.NewMockDB(controller)
		store := newTestNosqlExecutionStoreWithOptions(mockDB, log.NewNoop(), nil, persistence.NewDefaultDynamicConfiguration())

		now := time.Unix(0, 12345)

		var captured map[persistence.HistoryTaskCategory][]*nosqlplugin.HistoryMigrationTask
		var capturedTime time.Time
		mockDB.EXPECT().
			InsertHistoryTasks(ctx, gomock.Any(), gomock.Any(), nosqlplugin.ShardCondition{ShardID: shardID, RangeID: 99}).
			DoAndReturn(func(_ context.Context, tasksByCategory map[persistence.HistoryTaskCategory][]*nosqlplugin.HistoryMigrationTask, ts time.Time, _ nosqlplugin.ShardCondition) error {
				captured = tasksByCategory
				capturedTime = ts
				return nil
			})

		req := &persistence.CreateHistoryTasksRequest{
			ShardID: common.IntPtr(testExecutionShardID),
			RangeID: 99,
			TasksByCategory: map[persistence.HistoryTaskCategory][]persistence.Task{
				persistence.HistoryTaskCategoryTransfer: {
					newTransfer(domainA, workflowA, runA, 1),
					newTransfer(domainB, workflowB, runB, 2),
				},
				persistence.HistoryTaskCategoryTimer: {
					newTimer(domainA, workflowA, runA, 3),
				},
			},
			CurrentTimeStamp: now,
		}

		require.NoError(t, store.CreateHistoryTasks(ctx, req))
		require.Equal(t, now, capturedTime)

		transfers := captured[persistence.HistoryTaskCategoryTransfer]
		require.Len(t, transfers, 2)
		byTaskID := make(map[int64]*nosqlplugin.TransferTask)
		for _, tr := range transfers {
			byTaskID[tr.Transfer.TaskID] = tr.Transfer
		}
		require.Equal(t, domainA, byTaskID[1].DomainID)
		require.Equal(t, workflowA, byTaskID[1].WorkflowID)
		require.Equal(t, runA, byTaskID[1].RunID)
		require.Equal(t, domainB, byTaskID[2].DomainID)
		require.Equal(t, workflowB, byTaskID[2].WorkflowID)
		require.Equal(t, runB, byTaskID[2].RunID)

		timers := captured[persistence.HistoryTaskCategoryTimer]
		require.Len(t, timers, 1)
		require.Equal(t, int64(3), timers[0].Timer.TaskID)
		require.Equal(t, runA, timers[0].Timer.RunID)
	})

	t.Run("when visibility tasks are provided it should write them as blobs with their task IDs", func(t *testing.T) {
		controller := gomock.NewController(t)
		mockDB := nosqlplugin.NewMockDB(controller)
		parser, err := serialization.NewParser(persistence.NewDefaultDynamicConfiguration())
		require.NoError(t, err)
		taskSerializer := serialization.NewTaskSerializer(parser)
		store := newTestNosqlExecutionStoreWithOptions(mockDB, log.NewNoop(), taskSerializer, persistence.NewDefaultDynamicConfiguration())

		visibilityTask := &persistence.RecordWorkflowClosedTask{
			WorkflowIdentifier: persistence.WorkflowIdentifier{
				DomainID:   "8be8a310-7d20-483e-a5d2-48659dc47602",
				WorkflowID: workflowA,
				RunID:      "4be8a310-7d20-483e-a5d2-48659dc47609",
			},
			TaskData:     persistence.TaskData{TaskID: 5, Version: 1, VisibilityTimestamp: time.Unix(1, 0)},
			TaskCategory: persistence.HistoryTaskCategoryVisibility,
		}

		var captured map[persistence.HistoryTaskCategory][]*nosqlplugin.HistoryMigrationTask
		mockDB.EXPECT().
			InsertHistoryTasks(ctx, gomock.Any(), gomock.Any(), nosqlplugin.ShardCondition{ShardID: shardID, RangeID: 3}).
			DoAndReturn(func(_ context.Context, tasksByCategory map[persistence.HistoryTaskCategory][]*nosqlplugin.HistoryMigrationTask, _ time.Time, _ nosqlplugin.ShardCondition) error {
				captured = tasksByCategory
				return nil
			})

		require.NoError(t, store.CreateHistoryTasks(ctx, &persistence.CreateHistoryTasksRequest{
			ShardID: common.IntPtr(testExecutionShardID),
			RangeID: 3,
			TasksByCategory: map[persistence.HistoryTaskCategory][]persistence.Task{
				persistence.HistoryTaskCategoryVisibility: {visibilityTask},
			},
		}))

		visibilityTasks := captured[persistence.HistoryTaskCategoryVisibility]
		require.Len(t, visibilityTasks, 1)
		require.Equal(t, int64(5), visibilityTasks[0].TaskID)
		got, err := taskSerializer.DeserializeTask(persistence.HistoryTaskCategoryVisibility, visibilityTasks[0].Task)
		require.NoError(t, err)
		got.SetTaskID(visibilityTasks[0].TaskID)
		require.Equal(t, visibilityTask, got)
	})

	t.Run("when the request has no tasks it should not error", func(t *testing.T) {
		controller := gomock.NewController(t)
		mockDB := nosqlplugin.NewMockDB(controller)
		store := newTestNosqlExecutionStoreWithOptions(mockDB, log.NewNoop(), nil, persistence.NewDefaultDynamicConfiguration())
		mockDB.EXPECT().
			InsertHistoryTasks(ctx, gomock.Len(0), gomock.Any(), nosqlplugin.ShardCondition{ShardID: shardID, RangeID: 1}).
			Return(nil)
		require.NoError(t, store.CreateHistoryTasks(ctx, &persistence.CreateHistoryTasksRequest{
			ShardID: common.IntPtr(testExecutionShardID),
			RangeID: 1,
		}))
	})

	t.Run("when a category other than transfer, timer or visibility is provided it should return a BadRequestError without writing", func(t *testing.T) {
		controller := gomock.NewController(t)
		mockDB := nosqlplugin.NewMockDB(controller)
		store := newTestNosqlExecutionStoreWithOptions(mockDB, log.NewNoop(), nil, persistence.NewDefaultDynamicConfiguration())
		// InsertHistoryTasks must never be called for an unsupported category.

		err := store.CreateHistoryTasks(ctx, &persistence.CreateHistoryTasksRequest{
			ShardID: common.IntPtr(testExecutionShardID),
			RangeID: 1,
			TasksByCategory: map[persistence.HistoryTaskCategory][]persistence.Task{
				persistence.HistoryTaskCategoryReplication: {newTransfer(domainA, workflowA, runA, 1)},
			},
		})
		var badRequest *types.BadRequestError
		require.ErrorAs(t, err, &badRequest)
	})

	t.Run("when InsertHistoryTasks returns a shard condition failure it should return a ShardOwnershipLostError", func(t *testing.T) {
		controller := gomock.NewController(t)
		mockDB := nosqlplugin.NewMockDB(controller)
		store := newTestNosqlExecutionStoreWithOptions(mockDB, log.NewNoop(), nil, persistence.NewDefaultDynamicConfiguration())
		mockDB.EXPECT().
			InsertHistoryTasks(ctx, gomock.Any(), gomock.Any(), nosqlplugin.ShardCondition{ShardID: shardID, RangeID: 7}).
			Return(&nosqlplugin.ShardOperationConditionFailure{RangeID: 8, Details: "boom"})

		err := store.CreateHistoryTasks(ctx, &persistence.CreateHistoryTasksRequest{
			ShardID: common.IntPtr(testExecutionShardID),
			RangeID: 7,
			TasksByCategory: map[persistence.HistoryTaskCategory][]persistence.Task{
				persistence.HistoryTaskCategoryTransfer: {newTransfer(domainA, workflowA, runA, 1)},
			},
		})
		var shardLost *persistence.ShardOwnershipLostError
		require.ErrorAs(t, err, &shardLost)
		require.Equal(t, shardID, shardLost.ShardID)
	})

	t.Run("when InsertHistoryTasks returns a non-condition error it should return that error unchanged", func(t *testing.T) {
		controller := gomock.NewController(t)
		mockDB := nosqlplugin.NewMockDB(controller)
		store := newTestNosqlExecutionStoreWithOptions(mockDB, log.NewNoop(), nil, persistence.NewDefaultDynamicConfiguration())
		genericErr := errors.New("some generic db error")
		mockDB.EXPECT().
			InsertHistoryTasks(ctx, gomock.Any(), gomock.Any(), nosqlplugin.ShardCondition{ShardID: shardID, RangeID: 7}).
			Return(genericErr)

		err := store.CreateHistoryTasks(ctx, &persistence.CreateHistoryTasksRequest{
			ShardID: common.IntPtr(testExecutionShardID),
			RangeID: 7,
			TasksByCategory: map[persistence.HistoryTaskCategory][]persistence.Task{
				persistence.HistoryTaskCategoryTransfer: {newTransfer(domainA, workflowA, runA, 1)},
			},
		})
		require.ErrorContains(t, err, "some generic db error")
		var shardLost *persistence.ShardOwnershipLostError
		require.NotErrorAs(t, err, &shardLost)
	})
}

func TestIsWorkflowExecutionExists(t *testing.T) {
	ctx := context.Background()
	gomockController := gomock.NewController(t)

	mockDB := nosqlplugin.NewMockDB(gomockController)
	store := newTestNosqlExecutionStore(mockDB, log.NewNoop())

	domainID := "testDomainID"
	workflowID := "testWorkflowID"
	runID := "testRunID"

	tests := []struct {
		name           string
		setupMock      func()
		request        *persistence.IsWorkflowExecutionExistsRequest
		expectedExists bool
		expectedError  error
	}{
		{
			name: "Workflow Execution Exists",
			setupMock: func() {
				mockDB.EXPECT().IsWorkflowExecutionExists(ctx, testExecutionShardID, domainID, workflowID, runID).Return(true, nil)
			},
			request: &persistence.IsWorkflowExecutionExistsRequest{
				ShardID:    common.IntPtr(testExecutionShardID),
				DomainID:   domainID,
				WorkflowID: workflowID,
				RunID:      runID,
			},
			expectedExists: true,
			expectedError:  nil,
		},
		{
			name: "Workflow Execution Does Not Exist",
			setupMock: func() {
				mockDB.EXPECT().IsWorkflowExecutionExists(ctx, testExecutionShardID, domainID, workflowID, runID).Return(false, nil)
			},
			request: &persistence.IsWorkflowExecutionExistsRequest{
				ShardID:    common.IntPtr(testExecutionShardID),
				DomainID:   domainID,
				WorkflowID: workflowID,
				RunID:      runID,
			},
			expectedExists: false,
			expectedError:  nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.setupMock()

			response, err := store.IsWorkflowExecutionExists(ctx, tc.request)

			if tc.expectedError != nil {
				require.Error(t, err)
				// Optionally, further validate the error type or message
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.expectedExists, response.Exists)
			}
		})
	}
}

func TestConflictResolveWorkflowExecution(t *testing.T) {
	ctx := context.Background()
	gomockController := gomock.NewController(t)

	mockDB := nosqlplugin.NewMockDB(gomockController)
	mockTaskSerializer := serialization.NewMockTaskSerializer(gomockController)
	store := newTestNosqlExecutionStoreWithOptions(mockDB, log.NewNoop(), mockTaskSerializer, persistence.NewDefaultDynamicConfiguration())

	tests := []struct {
		name          string
		setupMocks    func()
		getRequest    func() *persistence.InternalConflictResolveWorkflowExecutionRequest
		expectedError error
	}{
		{
			name: "DB Error on Reset Execution Insertion",
			setupMocks: func() {
				mockDB.EXPECT().UpdateWorkflowExecutionWithTasks(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(fmt.Errorf("DB error")).Times(1)
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsTimeoutError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsThrottlingError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsDBUnavailableError(gomock.Any()).Return(false).AnyTimes()
			},
			getRequest: func() *persistence.InternalConflictResolveWorkflowExecutionRequest {
				return newConflictResolveRequest(persistence.ConflictResolveWorkflowModeUpdateCurrent)
			},
			expectedError: &types.InternalServiceError{Message: "DB error"},
		},
		{
			name: "Unknown Conflict Resolution Mode",
			setupMocks: func() {
			},
			getRequest: func() *persistence.InternalConflictResolveWorkflowExecutionRequest {
				req := newConflictResolveRequest(-1) // Intentionally using an invalid mode
				return req
			},
			expectedError: &types.InternalServiceError{Message: "ConflictResolveWorkflowExecution: unknown mode: -1"},
		},
		{
			name: "Error on Shard Condition Mismatch",
			setupMocks: func() {
				// Simulate shard condition mismatch error by returning a ShardOperationConditionFailure error from the mock
				conditionFailure := &nosqlplugin.ShardOperationConditionFailure{
					RangeID: 124, // Example mismatched RangeID to trigger the condition failure
				}
				mockDB.EXPECT().UpdateWorkflowExecutionWithTasks(
					gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(),
				).Return(conditionFailure).Times(1)
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsTimeoutError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsThrottlingError(gomock.Any()).Return(false).AnyTimes()
				mockDB.EXPECT().IsDBUnavailableError(gomock.Any()).Return(false).AnyTimes() // Ensure this call returns the simulated condition failure once
			},
			getRequest: func() *persistence.InternalConflictResolveWorkflowExecutionRequest {
				req := newConflictResolveRequest(persistence.ConflictResolveWorkflowModeUpdateCurrent)
				req.RangeID = 123 // Intentionally set to simulate the condition leading to a shard condition mismatch.
				return req
			},
			expectedError: &types.InternalServiceError{Message: "Shard error"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.setupMocks()

			req := tc.getRequest()
			err := store.ConflictResolveWorkflowExecution(ctx, req)

			if tc.expectedError != nil {
				require.Error(t, err)
				assert.IsType(t, tc.expectedError, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func newCreateWorkflowExecutionRequest() *persistence.InternalCreateWorkflowExecutionRequest {
	return &persistence.InternalCreateWorkflowExecutionRequest{
		ShardID:                  common.IntPtr(testExecutionShardID),
		RangeID:                  123,
		Mode:                     persistence.CreateWorkflowModeBrandNew,
		PreviousRunID:            "previous-run-id",
		PreviousLastWriteVersion: 456,
		NewWorkflowSnapshot:      getNewWorkflowSnapshot(),
	}
}

func newGetWorkflowExecutionRequest() *persistence.InternalGetWorkflowExecutionRequest {
	return &persistence.InternalGetWorkflowExecutionRequest{
		ShardID:  common.IntPtr(testExecutionShardID),
		DomainID: constants.TestDomainID,
		Execution: types.WorkflowExecution{
			WorkflowID: constants.TestWorkflowID,
			RunID:      constants.TestRunID,
		},
	}
}

func newUpdateWorkflowExecutionRequest() *persistence.InternalUpdateWorkflowExecutionRequest {
	return &persistence.InternalUpdateWorkflowExecutionRequest{
		ShardID: common.IntPtr(testExecutionShardID),
		RangeID: 123,
		UpdateWorkflowMutation: persistence.InternalWorkflowMutation{
			ExecutionInfo: &persistence.InternalWorkflowExecutionInfo{
				DomainID:    constants.TestDomainID,
				WorkflowID:  constants.TestWorkflowID,
				RunID:       constants.TestRunID,
				State:       persistence.WorkflowStateCreated,
				CloseStatus: persistence.WorkflowCloseStatusNone,
			},
			WorkflowRequests: []*persistence.WorkflowRequest{
				{
					RequestID:   constants.TestRequestID,
					Version:     1,
					RequestType: persistence.WorkflowRequestTypeStart,
				},
			},
		},
	}
}

func newUpdateWorkflowExecutionRequestForContinueAsNew() *persistence.InternalUpdateWorkflowExecutionRequest {
	return &persistence.InternalUpdateWorkflowExecutionRequest{
		ShardID: common.IntPtr(testExecutionShardID),
		RangeID: 123,
		Mode:    persistence.UpdateWorkflowModeUpdateCurrent,
		UpdateWorkflowMutation: persistence.InternalWorkflowMutation{
			ExecutionInfo: &persistence.InternalWorkflowExecutionInfo{
				DomainID:    constants.TestDomainID,
				WorkflowID:  constants.TestWorkflowID,
				RunID:       constants.TestRunID,
				State:       persistence.WorkflowStateCompleted,
				CloseStatus: persistence.WorkflowCloseStatusContinuedAsNew,
			},
			WorkflowRequests: []*persistence.WorkflowRequest{
				{
					RequestID:   constants.TestRequestID,
					Version:     1,
					RequestType: persistence.WorkflowRequestTypeStart,
				},
			},
		},
		NewWorkflowSnapshot: &persistence.InternalWorkflowSnapshot{
			VersionHistories: &persistence.DataBlob{},
			ExecutionInfo: &persistence.InternalWorkflowExecutionInfo{
				DomainID:   constants.TestDomainID,
				WorkflowID: constants.TestWorkflowID,
				RunID:      constants.TestRunID,
				ActiveClusterSelectionPolicy: &persistence.DataBlob{
					Encoding: "json",
					Data:     []byte(`{"policy": "abc"}`),
				},
			},
			WorkflowRequests: []*persistence.WorkflowRequest{
				{
					RequestID:   constants.TestRequestID,
					Version:     1,
					RequestType: persistence.WorkflowRequestTypeStart,
				},
			},
		},
	}
}

func getNewWorkflowSnapshot() persistence.InternalWorkflowSnapshot {
	return persistence.InternalWorkflowSnapshot{
		VersionHistories: &persistence.DataBlob{},
		ExecutionInfo: &persistence.InternalWorkflowExecutionInfo{
			DomainID:   constants.TestDomainID,
			WorkflowID: constants.TestWorkflowID,
			RunID:      constants.TestRunID,
		},
		WorkflowRequests: []*persistence.WorkflowRequest{
			{
				RequestID:   constants.TestRequestID,
				Version:     1,
				RequestType: persistence.WorkflowRequestTypeStart,
			},
		},
	}
}
func newTestNosqlExecutionStore(db nosqlplugin.DB, logger log.Logger) *nosqlExecutionStore {
	return newTestNosqlExecutionStoreWithOptions(db, logger, nil, nil)
}

func newInternalReplicationTaskInfo() persistence.InternalReplicationTaskInfo {
	var fixedCreationTime = time.Date(2024, time.April, 3, 14, 35, 44, 0, time.UTC)
	return persistence.InternalReplicationTaskInfo{
		DomainID:          "testDomainID",
		WorkflowID:        "testWorkflowID",
		RunID:             "testRunID",
		TaskID:            123,
		TaskType:          persistence.ReplicationTaskTypeHistory,
		FirstEventID:      1,
		NextEventID:       2,
		Version:           1,
		ScheduledID:       3,
		BranchToken:       []byte("branchToken"),
		NewRunBranchToken: []byte("newRunBranchToken"),
		CreationTime:      fixedCreationTime,
	}
}

func newConflictResolveRequest(mode persistence.ConflictResolveWorkflowMode) *persistence.InternalConflictResolveWorkflowExecutionRequest {
	return &persistence.InternalConflictResolveWorkflowExecutionRequest{
		ShardID: common.IntPtr(testExecutionShardID),
		Mode:    mode,
		RangeID: 123,
		CurrentWorkflowMutation: &persistence.InternalWorkflowMutation{
			ExecutionInfo: &persistence.InternalWorkflowExecutionInfo{
				DomainID:    "testDomainID",
				WorkflowID:  "testWorkflowID",
				RunID:       "currentRunID",
				State:       persistence.WorkflowStateCompleted,
				CloseStatus: persistence.WorkflowCloseStatusCompleted,
			},
		},
		ResetWorkflowSnapshot: persistence.InternalWorkflowSnapshot{
			ExecutionInfo: &persistence.InternalWorkflowExecutionInfo{
				DomainID:    "testDomainID",
				WorkflowID:  "testWorkflowID",
				RunID:       "resetRunID",
				State:       persistence.WorkflowStateRunning,
				CloseStatus: persistence.WorkflowCloseStatusNone,
			},
		},
		NewWorkflowSnapshot: nil,
	}
}

func TestRangeCompleteHistoryTask(t *testing.T) {
	ctx := context.Background()
	shardID := 1

	tests := []struct {
		name          string
		request       *persistence.RangeCompleteHistoryTaskRequest
		setupMock     func(*nosqlplugin.MockDB)
		expectedError error
	}{
		{
			name: "success - scheduled timer task",
			request: &persistence.RangeCompleteHistoryTaskRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryTimer,
				InclusiveMinTaskKey: persistence.NewHistoryTaskKey(time.Unix(0, 0), 0),
				ExclusiveMaxTaskKey: persistence.NewHistoryTaskKey(time.Unix(0, 0).Add(time.Minute), 0),
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().RangeDeleteTimerTasks(ctx, shardID, time.Unix(0, 0), time.Unix(0, 0).Add(time.Minute)).Return(nil)
			},
			expectedError: nil,
		},
		{
			name: "success - immediate transfer task",
			request: &persistence.RangeCompleteHistoryTaskRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryTransfer,
				InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
				ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().RangeDeleteTransferTasks(ctx, shardID, int64(100), int64(200)).Return(nil)
			},
			expectedError: nil,
		},
		{
			name: "success - immediate replication task",
			request: &persistence.RangeCompleteHistoryTaskRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryReplication,
				InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100), // this is ignored by replication task
				ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().RangeDeleteReplicationTasks(ctx, shardID, int64(200)).Return(nil)
			},
			expectedError: nil,
		},
		{
			name: "success - immediate visibility task",
			request: &persistence.RangeCompleteHistoryTaskRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryVisibility,
				InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
				ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().RangeDeleteVisibilityTasks(ctx, shardID, int64(100), int64(200)).Return(nil)
			},
			expectedError: nil,
		},
		{
			name: "database error on visibility task",
			request: &persistence.RangeCompleteHistoryTaskRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryVisibility,
				InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
				ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().RangeDeleteVisibilityTasks(ctx, shardID, int64(100), int64(200)).Return(errors.New("db error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true)
			},
			expectedError: errors.New("db error"),
		},
		{
			name: "unknown task category error",
			request: &persistence.RangeCompleteHistoryTaskRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategory{},
			},
			setupMock:     func(mockDB *nosqlplugin.MockDB) {},
			expectedError: &types.BadRequestError{},
		},
		{
			name: "database error on timer task",
			request: &persistence.RangeCompleteHistoryTaskRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryTimer,
				InclusiveMinTaskKey: persistence.NewHistoryTaskKey(time.Unix(0, 0), 0),
				ExclusiveMaxTaskKey: persistence.NewHistoryTaskKey(time.Unix(0, 0).Add(time.Minute), 0),
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().RangeDeleteTimerTasks(ctx, shardID, time.Unix(0, 0), time.Unix(0, 0).Add(time.Minute)).Return(errors.New("db error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true)
			},
			expectedError: errors.New("db error"),
		},
		{
			name: "database error on transfer task",
			request: &persistence.RangeCompleteHistoryTaskRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryTransfer,
				InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
				ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().RangeDeleteTransferTasks(ctx, shardID, int64(100), int64(200)).Return(errors.New("db error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true)
			},
			expectedError: errors.New("db error"),
		},
		{
			name: "database error on replication task",
			request: &persistence.RangeCompleteHistoryTaskRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryReplication,
				InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
				ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().RangeDeleteReplicationTasks(ctx, shardID, int64(200)).Return(errors.New("db error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true)
			},
			expectedError: errors.New("db error"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			defer controller.Finish()

			mockDB := nosqlplugin.NewMockDB(controller)
			store := newTestNosqlExecutionStore(mockDB, log.NewNoop())

			tc.setupMock(mockDB)

			_, err := store.RangeCompleteHistoryTask(ctx, tc.request)
			if tc.expectedError != nil {
				require.ErrorAs(t, err, &tc.expectedError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestGetHistoryTasks(t *testing.T) {
	ctx := context.Background()
	shardID := 1

	tests := []struct {
		name                             string
		request                          *persistence.GetHistoryTasksRequest
		readNoSQLHistoryTaskFromDataBlob bool
		setupMock                        func(*nosqlplugin.MockDB, *serialization.MockTaskSerializer)
		expectedError                    error
		expectedTasks                    []persistence.Task
	}{
		{
			name: "success - get immediate transfer tasks",
			request: &persistence.GetHistoryTasksRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryTransfer,
				InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
				ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
				PageSize:            10,
				NextPageToken:       []byte("next-page-token"),
			},
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockDB.EXPECT().SelectTransferTasksOrderByTaskID(ctx, shardID, 10, []byte("next-page-token"), int64(100), int64(200)).Return([]*nosqlplugin.HistoryMigrationTask{
					{
						Transfer: &persistence.TransferTaskInfo{
							DomainID:            "testDomainID",
							WorkflowID:          "testWorkflowID",
							RunID:               "testRunID",
							VisibilityTimestamp: time.Unix(0, 0),
							TaskID:              1,
							TaskType:            persistence.TransferTaskTypeDecisionTask,
							ScheduleID:          1,
							Version:             1,
							TaskList:            "testTaskList",
						},
						Task: &persistence.DataBlob{Data: []byte("task"), Encoding: "json"},
					},
				}, nil, nil)
			},
			expectedError: nil,
			expectedTasks: []persistence.Task{
				&persistence.DecisionTask{
					WorkflowIdentifier: persistence.WorkflowIdentifier{
						DomainID:   "testDomainID",
						WorkflowID: "testWorkflowID",
						RunID:      "testRunID",
					},
					TaskData: persistence.TaskData{
						TaskID:              1,
						Version:             1,
						VisibilityTimestamp: time.Unix(0, 0),
					},
					ScheduleID: 1,
					TaskList:   "testTaskList",
				},
			},
		},
		{
			name: "success - get immediate transfer tasks from data blob",
			request: &persistence.GetHistoryTasksRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryTransfer,
				InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
				ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
				PageSize:            10,
				NextPageToken:       []byte("next-page-token"),
			},
			readNoSQLHistoryTaskFromDataBlob: true,
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockDB.EXPECT().SelectTransferTasksOrderByTaskID(ctx, shardID, 10, []byte("next-page-token"), int64(100), int64(200)).Return([]*nosqlplugin.HistoryMigrationTask{
					{
						Task:   &persistence.DataBlob{Data: []byte("task"), Encoding: "json"},
						TaskID: 1,
					},
				}, nil, nil)
				mockTaskSerializer.EXPECT().DeserializeTask(persistence.HistoryTaskCategoryTransfer, gomock.Any()).Return(&persistence.DecisionTask{
					WorkflowIdentifier: persistence.WorkflowIdentifier{
						DomainID:   "testDomainID",
						WorkflowID: "testWorkflowID",
						RunID:      "testRunID",
					},
					TaskData: persistence.TaskData{
						TaskID:              1,
						Version:             1,
						VisibilityTimestamp: time.Unix(0, 0),
					},
					ScheduleID: 1,
					TaskList:   "testTaskList",
				}, nil)
			},
			expectedError: nil,
			expectedTasks: []persistence.Task{
				&persistence.DecisionTask{
					WorkflowIdentifier: persistence.WorkflowIdentifier{
						DomainID:   "testDomainID",
						WorkflowID: "testWorkflowID",
						RunID:      "testRunID",
					},
					TaskData: persistence.TaskData{
						TaskID:              1,
						Version:             1,
						VisibilityTimestamp: time.Unix(0, 0),
					},
					ScheduleID: 1,
					TaskList:   "testTaskList",
				},
			},
		},
		{
			name: "success - get scheduled timer tasks",
			request: &persistence.GetHistoryTasksRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryTimer,
				InclusiveMinTaskKey: persistence.NewHistoryTaskKey(time.Unix(0, 0), 0),
				ExclusiveMaxTaskKey: persistence.NewHistoryTaskKey(time.Unix(0, 0).Add(time.Minute), 0),
				PageSize:            10,
				NextPageToken:       []byte("next-page-token"),
			},
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockDB.EXPECT().SelectTimerTasksOrderByVisibilityTime(ctx, shardID, 10, []byte("next-page-token"), time.Unix(0, 0), time.Unix(0, 0).Add(time.Minute)).Return([]*nosqlplugin.HistoryMigrationTask{
					{
						Timer: &persistence.TimerTaskInfo{
							DomainID:            "testDomainID",
							WorkflowID:          "testWorkflowID",
							RunID:               "testRunID",
							VisibilityTimestamp: time.Unix(0, 0),
							TaskID:              1,
							TaskType:            persistence.TaskTypeUserTimer,
							Version:             1,
							EventID:             12,
						},
						Task: &persistence.DataBlob{Data: []byte("task"), Encoding: "json"},
					},
				}, nil, nil)
			},
			expectedError: nil,
			expectedTasks: []persistence.Task{
				&persistence.UserTimerTask{
					WorkflowIdentifier: persistence.WorkflowIdentifier{
						DomainID:   "testDomainID",
						WorkflowID: "testWorkflowID",
						RunID:      "testRunID",
					},
					TaskData: persistence.TaskData{
						TaskID:              1,
						Version:             1,
						VisibilityTimestamp: time.Unix(0, 0),
					},
					EventID: 12,
				},
			},
		},
		{
			name: "success - get scheduled timer tasks from data blob",
			request: &persistence.GetHistoryTasksRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryTimer,
				InclusiveMinTaskKey: persistence.NewHistoryTaskKey(time.Unix(0, 0), 0),
				ExclusiveMaxTaskKey: persistence.NewHistoryTaskKey(time.Unix(0, 0).Add(time.Minute), 0),
				PageSize:            10,
				NextPageToken:       []byte("next-page-token"),
			},
			readNoSQLHistoryTaskFromDataBlob: true,
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockDB.EXPECT().SelectTimerTasksOrderByVisibilityTime(ctx, shardID, 10, []byte("next-page-token"), time.Unix(0, 0), time.Unix(0, 0).Add(time.Minute)).Return([]*nosqlplugin.HistoryMigrationTask{
					{
						Task:          &persistence.DataBlob{Data: []byte("task"), Encoding: "json"},
						TaskID:        1,
						ScheduledTime: time.Unix(1, 1),
					},
				}, nil, nil)
				mockTaskSerializer.EXPECT().DeserializeTask(persistence.HistoryTaskCategoryTimer, gomock.Any()).Return(&persistence.UserTimerTask{
					WorkflowIdentifier: persistence.WorkflowIdentifier{
						DomainID:   "testDomainID",
						WorkflowID: "testWorkflowID",
						RunID:      "testRunID",
					},
					TaskData: persistence.TaskData{
						Version: 1,
					},
					EventID: 12,
				}, nil)
			},
			expectedError: nil,
			expectedTasks: []persistence.Task{
				&persistence.UserTimerTask{
					WorkflowIdentifier: persistence.WorkflowIdentifier{
						DomainID:   "testDomainID",
						WorkflowID: "testWorkflowID",
						RunID:      "testRunID",
					},
					TaskData: persistence.TaskData{
						TaskID:              1,
						Version:             1,
						VisibilityTimestamp: time.Unix(1, 1),
					},
					EventID: 12,
				},
			},
		},
		{
			name: "success - get immediate replication tasks",
			request: &persistence.GetHistoryTasksRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryReplication,
				InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
				ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
				PageSize:            10,
				NextPageToken:       []byte("next-page-token"),
			},
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockDB.EXPECT().SelectReplicationTasksOrderByTaskID(ctx, shardID, 10, []byte("next-page-token"), int64(100), int64(200)).Return([]*nosqlplugin.HistoryMigrationTask{
					{
						Replication: &persistence.InternalReplicationTaskInfo{
							DomainID:          "testDomainID",
							WorkflowID:        "testWorkflowID",
							RunID:             "testRunID",
							TaskID:            1,
							TaskType:          persistence.ReplicationTaskTypeHistory,
							Version:           1,
							ScheduledID:       3,
							FirstEventID:      1,
							NextEventID:       2,
							BranchToken:       []byte("branchToken"),
							NewRunBranchToken: []byte("newRunBranchToken"),
							CreationTime:      time.Unix(0, 0),
						},
						Task: &persistence.DataBlob{Data: []byte("task"), Encoding: "json"},
					},
				}, nil, nil)
			},
			expectedError: nil,
			expectedTasks: []persistence.Task{
				&persistence.HistoryReplicationTask{
					WorkflowIdentifier: persistence.WorkflowIdentifier{
						DomainID:   "testDomainID",
						WorkflowID: "testWorkflowID",
						RunID:      "testRunID",
					},
					TaskData: persistence.TaskData{
						TaskID:              1,
						Version:             1,
						VisibilityTimestamp: time.Unix(0, 0),
					},
					FirstEventID:      1,
					NextEventID:       2,
					BranchToken:       []byte("branchToken"),
					NewRunBranchToken: []byte("newRunBranchToken"),
				},
			},
		},
		{
			name: "success - get immediate replication tasks from data blob",
			request: &persistence.GetHistoryTasksRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryReplication,
				InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
				ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
				PageSize:            10,
				NextPageToken:       []byte("next-page-token"),
			},
			readNoSQLHistoryTaskFromDataBlob: true,
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockDB.EXPECT().SelectReplicationTasksOrderByTaskID(ctx, shardID, 10, []byte("next-page-token"), int64(100), int64(200)).Return([]*nosqlplugin.HistoryMigrationTask{
					{
						Task:   &persistence.DataBlob{Data: []byte("task"), Encoding: "json"},
						TaskID: 1,
					},
				}, nil, nil)
				mockTaskSerializer.EXPECT().DeserializeTask(persistence.HistoryTaskCategoryReplication, gomock.Any()).Return(&persistence.HistoryReplicationTask{
					WorkflowIdentifier: persistence.WorkflowIdentifier{
						DomainID:   "testDomainID",
						WorkflowID: "testWorkflowID",
						RunID:      "testRunID",
					},
					TaskData: persistence.TaskData{
						Version:             1,
						VisibilityTimestamp: time.Unix(0, 0),
					},
					FirstEventID:      1,
					NextEventID:       2,
					BranchToken:       []byte("branchToken"),
					NewRunBranchToken: []byte("newRunBranchToken"),
				}, nil)
			},
			expectedError: nil,
			expectedTasks: []persistence.Task{
				&persistence.HistoryReplicationTask{
					WorkflowIdentifier: persistence.WorkflowIdentifier{
						DomainID:   "testDomainID",
						WorkflowID: "testWorkflowID",
						RunID:      "testRunID",
					},
					TaskData: persistence.TaskData{
						TaskID:              1,
						Version:             1,
						VisibilityTimestamp: time.Unix(0, 0),
					},
					FirstEventID:      1,
					NextEventID:       2,
					BranchToken:       []byte("branchToken"),
					NewRunBranchToken: []byte("newRunBranchToken"),
				},
			},
		},
		{
			name: "database error on transfer task retrieval",
			request: &persistence.GetHistoryTasksRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategoryTransfer,
				PageSize:     10,
			},
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockDB.EXPECT().SelectTransferTasksOrderByTaskID(ctx, shardID, 10, gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil, errors.New("db error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true)
			},
			expectedError: errors.New("db error"),
		},
		{
			name: "database error on replication task retrieval",
			request: &persistence.GetHistoryTasksRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategoryReplication,
				PageSize:     10,
			},
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockDB.EXPECT().SelectReplicationTasksOrderByTaskID(ctx, shardID, 10, gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil, errors.New("db error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true)
			},
			expectedError: errors.New("db error"),
		},
		{
			name: "database error on timer task retrieval",
			request: &persistence.GetHistoryTasksRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategoryTimer,
				PageSize:     10,
			},
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockDB.EXPECT().SelectTimerTasksOrderByVisibilityTime(ctx, shardID, 10, gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil, errors.New("db error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true)
			},
			expectedError: errors.New("db error"),
		},
		{
			name: "success - get immediate visibility tasks always from data blob",
			request: &persistence.GetHistoryTasksRequest{
				ShardID:             common.IntPtr(testExecutionShardID),
				TaskCategory:        persistence.HistoryTaskCategoryVisibility,
				InclusiveMinTaskKey: persistence.NewImmediateTaskKey(100),
				ExclusiveMaxTaskKey: persistence.NewImmediateTaskKey(200),
				PageSize:            10,
				NextPageToken:       []byte("next-page-token"),
			},
			// visibility tasks are blob-only, so they are read from the blob even when this is off
			readNoSQLHistoryTaskFromDataBlob: false,
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockDB.EXPECT().SelectVisibilityTasksOrderByTaskID(ctx, shardID, 10, []byte("next-page-token"), int64(100), int64(200)).Return([]*nosqlplugin.HistoryMigrationTask{
					{
						Task:   &persistence.DataBlob{Data: []byte("task"), Encoding: "thriftrw"},
						TaskID: 7,
					},
				}, nil, nil)
				mockTaskSerializer.EXPECT().DeserializeTask(persistence.HistoryTaskCategoryVisibility, &persistence.DataBlob{Data: []byte("task"), Encoding: "thriftrw"}).Return(&persistence.RecordWorkflowStartedTask{
					WorkflowIdentifier: persistence.WorkflowIdentifier{
						DomainID:   "testDomainID",
						WorkflowID: "testWorkflowID",
						RunID:      "testRunID",
					},
					TaskData: persistence.TaskData{
						Version:             1,
						VisibilityTimestamp: time.Unix(0, 0),
					},
				}, nil)
			},
			expectedError: nil,
			expectedTasks: []persistence.Task{
				&persistence.RecordWorkflowStartedTask{
					WorkflowIdentifier: persistence.WorkflowIdentifier{
						DomainID:   "testDomainID",
						WorkflowID: "testWorkflowID",
						RunID:      "testRunID",
					},
					TaskData: persistence.TaskData{
						TaskID:              7,
						Version:             1,
						VisibilityTimestamp: time.Unix(0, 0),
					},
				},
			},
		},
		{
			name: "deserialize error on visibility task retrieval",
			request: &persistence.GetHistoryTasksRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategoryVisibility,
				PageSize:     10,
			},
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockDB.EXPECT().SelectVisibilityTasksOrderByTaskID(ctx, shardID, 10, gomock.Any(), gomock.Any(), gomock.Any()).Return([]*nosqlplugin.HistoryMigrationTask{
					{
						Task:   &persistence.DataBlob{Data: []byte("task"), Encoding: "thriftrw"},
						TaskID: 7,
					},
				}, nil, nil)
				mockTaskSerializer.EXPECT().DeserializeTask(persistence.HistoryTaskCategoryVisibility, gomock.Any()).Return(nil, errors.New("deserialize error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true)
			},
			expectedError: errors.New("deserialize error"),
		},
		{
			name: "database error on visibility task retrieval",
			request: &persistence.GetHistoryTasksRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategoryVisibility,
				PageSize:     10,
			},
			setupMock: func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {
				mockDB.EXPECT().SelectVisibilityTasksOrderByTaskID(ctx, shardID, 10, gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, nil, errors.New("db error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true)
			},
			expectedError: errors.New("db error"),
		},
		{
			name: "unknown task category error",
			request: &persistence.GetHistoryTasksRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategory{},
			},
			setupMock:     func(mockDB *nosqlplugin.MockDB, mockTaskSerializer *serialization.MockTaskSerializer) {},
			expectedError: &types.BadRequestError{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			defer controller.Finish()

			mockDB := nosqlplugin.NewMockDB(controller)
			mockTaskSerializer := serialization.NewMockTaskSerializer(controller)
			dc := persistence.NewDefaultDynamicConfiguration()
			dc.ReadNoSQLHistoryTaskFromDataBlob = func(...dynamicproperties.FilterOption) bool {
				return tc.readNoSQLHistoryTaskFromDataBlob
			}
			store := newTestNosqlExecutionStoreWithOptions(mockDB, log.NewNoop(), mockTaskSerializer, dc)

			tc.setupMock(mockDB, mockTaskSerializer)

			resp, err := store.GetHistoryTasks(ctx, tc.request)
			if tc.expectedError != nil {
				require.ErrorAs(t, err, &tc.expectedError)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.expectedTasks, resp.Tasks)
			}
		})
	}
}

func TestCompleteHistoryTask(t *testing.T) {
	ctx := context.Background()
	shardID := 1

	tests := []struct {
		name          string
		request       *persistence.CompleteHistoryTaskRequest
		setupMock     func(*nosqlplugin.MockDB)
		expectedError error
	}{
		{
			name: "success - complete scheduled timer task",
			request: &persistence.CompleteHistoryTaskRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategoryTimer,
				TaskKeys:     []persistence.HistoryTaskKey{persistence.NewHistoryTaskKey(time.Unix(10, 10), 1)},
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().DeleteTimerTask(ctx, shardID, []persistence.HistoryTaskKey{persistence.NewHistoryTaskKey(time.Unix(10, 10), 1)}).Return(nil)
			},
			expectedError: nil,
		},
		{
			name: "success - complete immediate transfer task",
			request: &persistence.CompleteHistoryTaskRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategoryTransfer,
				TaskKeys:     []persistence.HistoryTaskKey{persistence.NewImmediateTaskKey(2)},
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().DeleteTransferTask(ctx, shardID, []persistence.HistoryTaskKey{persistence.NewImmediateTaskKey(2)}).Return(nil)
			},
			expectedError: nil,
		},
		{
			name: "success - complete immediate replication task",
			request: &persistence.CompleteHistoryTaskRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategoryReplication,
				TaskKeys:     []persistence.HistoryTaskKey{persistence.NewImmediateTaskKey(3)},
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().DeleteReplicationTask(ctx, shardID, []persistence.HistoryTaskKey{persistence.NewImmediateTaskKey(3)}).Return(nil)
			},
			expectedError: nil,
		},
		{
			name: "success - complete immediate visibility task",
			request: &persistence.CompleteHistoryTaskRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategoryVisibility,
				TaskKeys:     []persistence.HistoryTaskKey{persistence.NewImmediateTaskKey(4)},
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().DeleteVisibilityTask(ctx, shardID, []persistence.HistoryTaskKey{persistence.NewImmediateTaskKey(4)}).Return(nil)
			},
			expectedError: nil,
		},
		{
			name: "delete visibility task error",
			request: &persistence.CompleteHistoryTaskRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategoryVisibility,
				TaskKeys:     []persistence.HistoryTaskKey{persistence.NewImmediateTaskKey(4)},
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().DeleteVisibilityTask(ctx, shardID, []persistence.HistoryTaskKey{persistence.NewImmediateTaskKey(4)}).Return(errors.New("db error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true)
			},
			expectedError: errors.New("db error"),
		},
		{
			name: "unknown task category type",
			request: &persistence.CompleteHistoryTaskRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategory{},
			},
			setupMock:     func(mockDB *nosqlplugin.MockDB) {},
			expectedError: &types.BadRequestError{},
		},
		{
			name: "delete timer task error",
			request: &persistence.CompleteHistoryTaskRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategoryTimer,
				TaskKeys:     []persistence.HistoryTaskKey{persistence.NewHistoryTaskKey(time.Unix(10, 10), 1)},
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().DeleteTimerTask(ctx, shardID, []persistence.HistoryTaskKey{persistence.NewHistoryTaskKey(time.Unix(10, 10), 1)}).Return(errors.New("db error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true)
			},
			expectedError: errors.New("db error"),
		},
		{
			name: "delete transfer task error",
			request: &persistence.CompleteHistoryTaskRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategoryTransfer,
				TaskKeys:     []persistence.HistoryTaskKey{persistence.NewImmediateTaskKey(2)},
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().DeleteTransferTask(ctx, shardID, []persistence.HistoryTaskKey{persistence.NewImmediateTaskKey(2)}).Return(errors.New("db error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true)
			},
			expectedError: errors.New("db error"),
		},
		{
			name: "delete replication task error",
			request: &persistence.CompleteHistoryTaskRequest{
				ShardID:      common.IntPtr(testExecutionShardID),
				TaskCategory: persistence.HistoryTaskCategoryReplication,
				TaskKeys:     []persistence.HistoryTaskKey{persistence.NewImmediateTaskKey(3)},
			},
			setupMock: func(mockDB *nosqlplugin.MockDB) {
				mockDB.EXPECT().DeleteReplicationTask(ctx, shardID, []persistence.HistoryTaskKey{persistence.NewImmediateTaskKey(3)}).Return(errors.New("db error"))
				mockDB.EXPECT().IsNotFoundError(gomock.Any()).Return(true)
			},
			expectedError: errors.New("db error"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			controller := gomock.NewController(t)
			defer controller.Finish()

			mockDB := nosqlplugin.NewMockDB(controller)
			store := newTestNosqlExecutionStoreWithOptions(mockDB, log.NewNoop(), nil, persistence.NewDefaultDynamicConfiguration())

			tc.setupMock(mockDB)

			err := store.CompleteHistoryTask(ctx, tc.request)
			if tc.expectedError != nil {
				require.ErrorAs(t, err, &tc.expectedError)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestResolveRequestShardID_missingReturnsBadRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockLogger := log.NewMockLogger(ctrl)
	mockLogger.EXPECT().
		Warn("execution persistence request missing shard ID", gomock.Any()).
		Times(1)

	shardID, err := resolveRequestShardID(nil, "GetWorkflowExecution", mockLogger)
	assert.Equal(t, 0, shardID)
	var badReq *types.BadRequestError
	require.ErrorAs(t, err, &badReq)
}

func TestGetWorkflowExecution_requiresRequestShardID(t *testing.T) {
	ctx := context.Background()
	ctrl := gomock.NewController(t)
	mockDB := nosqlplugin.NewMockDB(ctrl)
	store := newTestNosqlExecutionStore(mockDB, log.NewNoop())
	req := newGetWorkflowExecutionRequest()
	req.ShardID = nil

	_, err := store.GetWorkflowExecution(ctx, req)
	var badReq *types.BadRequestError
	require.ErrorAs(t, err, &badReq)
}

func TestGetWorkflowExecution_usesRequestShardID(t *testing.T) {
	ctx := context.Background()
	const requestShardID = 9

	ctrl := gomock.NewController(t)
	mockDB := nosqlplugin.NewMockDB(ctrl)
	mockDB.EXPECT().
		SelectWorkflowExecution(ctx, requestShardID, gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&nosqlplugin.WorkflowExecution{}, nil).
		Times(1)

	store := newTestNosqlExecutionStore(mockDB, log.NewNoop())
	req := newGetWorkflowExecutionRequest()
	req.ShardID = common.IntPtr(requestShardID)

	_, err := store.GetWorkflowExecution(ctx, req)
	require.NoError(t, err)
}

func TestConvertWorkflowConditionFailure(t *testing.T) {
	tests := []struct {
		name      string
		operation string
		failure   *nosqlplugin.WorkflowOperationConditionFailure
		want      error
	}{
		{
			name:      "unknown failure is not a shard ownership loss on create",
			operation: "create",
			failure:   &nosqlplugin.WorkflowOperationConditionFailure{UnknownConditionFailureDetails: common.StringPtr("details")},
			want:      &persistence.ConditionFailedError{Msg: "details"},
		},
		{
			name:      "unknown failure is not a shard ownership loss on update",
			operation: "update",
			failure:   &nosqlplugin.WorkflowOperationConditionFailure{UnknownConditionFailureDetails: common.StringPtr("details")},
			want:      &persistence.ConditionFailedError{Msg: "details"},
		},
		{
			name:      "range id mismatch on create",
			operation: "create",
			failure:   &nosqlplugin.WorkflowOperationConditionFailure{ShardRangeIDNotMatch: common.Int64Ptr(456)},
			want: &persistence.ShardOwnershipLostError{
				ShardID: 7,
				Msg:     "Failed to create workflow execution. Request RangeID: 123, Actual RangeID: 456",
			},
		},
		{
			name:      "range id mismatch on update",
			operation: "update",
			failure:   &nosqlplugin.WorkflowOperationConditionFailure{ShardRangeIDNotMatch: common.Int64Ptr(456)},
			want: &persistence.ShardOwnershipLostError{
				ShardID: 7,
				Msg:     "Failed to update workflow execution. Request RangeID: 123, Actual RangeID: 456",
			},
		},
		{
			name:      "current workflow condition failed",
			operation: "create",
			failure:   &nosqlplugin.WorkflowOperationConditionFailure{CurrentWorkflowConditionFailInfo: common.StringPtr("info")},
			want:      &persistence.CurrentWorkflowConditionFailedError{Msg: "info"},
		},
		{
			name:      "workflow already exists",
			operation: "create",
			failure: &nosqlplugin.WorkflowOperationConditionFailure{
				WorkflowExecutionAlreadyExists: &nosqlplugin.WorkflowExecutionAlreadyExists{
					RunID:            "run",
					CreateRequestID:  "req",
					State:            1,
					CloseStatus:      2,
					LastWriteVersion: 3,
					OtherInfo:        "other",
				},
			},
			want: &persistence.WorkflowExecutionAlreadyStartedError{
				Msg:              "other",
				StartRequestID:   "req",
				RunID:            "run",
				State:            1,
				CloseStatus:      2,
				LastWriteVersion: 3,
			},
		},
		{
			name:      "duplicate request",
			operation: "update",
			failure: &nosqlplugin.WorkflowOperationConditionFailure{
				DuplicateRequest: &nosqlplugin.DuplicateRequest{RequestType: persistence.WorkflowRequestTypeSignal, RunID: "run"},
			},
			want: &persistence.DuplicateRequestError{RequestType: persistence.WorkflowRequestTypeSignal, RunID: "run"},
		},
		{
			name:      "empty failure is a bug",
			operation: "create",
			failure:   &nosqlplugin.WorkflowOperationConditionFailure{},
			want:      fmt.Errorf("unsupported conditionFailureReason error"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			store := newTestNosqlExecutionStore(nosqlplugin.NewMockDB(ctrl), log.NewNoop())

			got := store.convertWorkflowConditionFailure(tc.operation, 7, 123, tc.failure)
			assert.Equal(t, tc.want, got)
		})
	}
}
