package api

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/frontend/validate"
)

const (
	importTestDomain     = "test-domain"
	importTestDomainID   = "domain-id"
	importTestWorkflowID = "workflow-id"
)

func TestImportWorkflowExecution(t *testing.T) {
	validRequest := func() *types.ImportWorkflowExecutionRequest {
		return &types.ImportWorkflowExecutionRequest{
			Domain:     importTestDomain,
			WorkflowID: importTestWorkflowID,
			PageToken:  []byte("token"),
		}
	}
	importResponse := &types.ImportWorkflowExecutionResponse{
		Execution:   &types.WorkflowExecution{WorkflowID: importTestWorkflowID, RunID: "run-id"},
		PageToken:   []byte("next-token"),
		NextEventID: 5,
	}
	historyErr := &types.BadRequestError{Message: "history error"}
	domainErr := errors.New("domain error")

	tests := map[string]struct {
		request    *types.ImportWorkflowExecutionRequest
		setupMocks func(*mockDeps, *types.ImportWorkflowExecutionRequest)
		wantResp   *types.ImportWorkflowExecutionResponse
		wantErr    error
	}{
		"success: the history response is returned": {
			request: validRequest(),
			setupMocks: func(deps *mockDeps, request *types.ImportWorkflowExecutionRequest) {
				deps.mockDomainCache.EXPECT().GetDomainID(importTestDomain).Return(importTestDomainID, nil)
				deps.mockHistoryClient.EXPECT().ImportWorkflowExecution(gomock.Any(), &types.HistoryImportWorkflowExecutionRequest{
					DomainUUID: importTestDomainID,
					Request:    request,
				}).Return(importResponse, nil)
			},
			wantResp: importResponse,
		},
		"error: no request": {
			wantErr: validate.ErrRequestNotSet,
		},
		"error: no domain": {
			request: &types.ImportWorkflowExecutionRequest{WorkflowID: importTestWorkflowID},
			wantErr: validate.ErrDomainNotSet,
		},
		"error: no workflow ID": {
			request: &types.ImportWorkflowExecutionRequest{Domain: importTestDomain},
			wantErr: validate.ErrWorkflowIDNotSet,
		},
		"error: domain lookup fails": {
			request: validRequest(),
			setupMocks: func(deps *mockDeps, _ *types.ImportWorkflowExecutionRequest) {
				deps.mockDomainCache.EXPECT().GetDomainID(importTestDomain).Return("", domainErr)
			},
			wantErr: domainErr,
		},
		"error: history fails": {
			request: validRequest(),
			setupMocks: func(deps *mockDeps, _ *types.ImportWorkflowExecutionRequest) {
				deps.mockDomainCache.EXPECT().GetDomainID(importTestDomain).Return(importTestDomainID, nil)
				deps.mockHistoryClient.EXPECT().ImportWorkflowExecution(gomock.Any(), gomock.Any()).Return(nil, historyErr)
			},
			wantErr: historyErr,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			wh, deps := setupMocksForWorkflowHandler(t)
			if tc.setupMocks != nil {
				tc.setupMocks(deps, tc.request)
			}

			resp, err := wh.ImportWorkflowExecution(context.Background(), tc.request)
			assert.Equal(t, tc.wantErr, err)
			assert.Equal(t, tc.wantResp, resp)
		})
	}
}

func TestCompleteImportWorkflowExecution(t *testing.T) {
	validRequest := func() *types.CompleteImportWorkflowExecutionRequest {
		return &types.CompleteImportWorkflowExecutionRequest{
			Domain:     importTestDomain,
			WorkflowID: importTestWorkflowID,
			PageToken:  []byte("token"),
		}
	}
	completeResponse := &types.CompleteImportWorkflowExecutionResponse{
		Execution: &types.WorkflowExecution{WorkflowID: importTestWorkflowID, RunID: "run-id"},
	}
	historyErr := &types.BadRequestError{Message: "history error"}
	domainErr := errors.New("domain error")

	tests := map[string]struct {
		request    *types.CompleteImportWorkflowExecutionRequest
		setupMocks func(*mockDeps, *types.CompleteImportWorkflowExecutionRequest)
		wantResp   *types.CompleteImportWorkflowExecutionResponse
		wantErr    error
	}{
		"success: the history response is returned": {
			request: validRequest(),
			setupMocks: func(deps *mockDeps, request *types.CompleteImportWorkflowExecutionRequest) {
				deps.mockDomainCache.EXPECT().GetDomainID(importTestDomain).Return(importTestDomainID, nil)
				deps.mockHistoryClient.EXPECT().CompleteImportWorkflowExecution(gomock.Any(), &types.HistoryCompleteImportWorkflowExecutionRequest{
					DomainUUID: importTestDomainID,
					Request:    request,
				}).Return(completeResponse, nil)
			},
			wantResp: completeResponse,
		},
		"error: no request": {
			wantErr: validate.ErrRequestNotSet,
		},
		"error: no domain": {
			request: &types.CompleteImportWorkflowExecutionRequest{WorkflowID: importTestWorkflowID},
			wantErr: validate.ErrDomainNotSet,
		},
		"error: no workflow ID": {
			request: &types.CompleteImportWorkflowExecutionRequest{Domain: importTestDomain},
			wantErr: validate.ErrWorkflowIDNotSet,
		},
		"error: domain lookup fails": {
			request: validRequest(),
			setupMocks: func(deps *mockDeps, _ *types.CompleteImportWorkflowExecutionRequest) {
				deps.mockDomainCache.EXPECT().GetDomainID(importTestDomain).Return("", domainErr)
			},
			wantErr: domainErr,
		},
		"error: history fails": {
			request: validRequest(),
			setupMocks: func(deps *mockDeps, _ *types.CompleteImportWorkflowExecutionRequest) {
				deps.mockDomainCache.EXPECT().GetDomainID(importTestDomain).Return(importTestDomainID, nil)
				deps.mockHistoryClient.EXPECT().CompleteImportWorkflowExecution(gomock.Any(), gomock.Any()).Return(nil, historyErr)
			},
			wantErr: historyErr,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			wh, deps := setupMocksForWorkflowHandler(t)
			if tc.setupMocks != nil {
				tc.setupMocks(deps, tc.request)
			}

			resp, err := wh.CompleteImportWorkflowExecution(context.Background(), tc.request)
			assert.Equal(t, tc.wantErr, err)
			assert.Equal(t, tc.wantResp, resp)
		})
	}
}
