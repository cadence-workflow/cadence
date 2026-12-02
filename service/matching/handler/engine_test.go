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

package handler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/clientcommon"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/executorclient"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/client/history"
	"github.com/uber/cadence/client/matching"
	"github.com/uber/cadence/common/cache"
	"github.com/uber/cadence/common/client"
	"github.com/uber/cadence/common/clock"
	commonConfig "github.com/uber/cadence/common/config"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	commonerrors "github.com/uber/cadence/common/errors"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/membership"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	commonsemaphore "github.com/uber/cadence/common/semaphore"
	"github.com/uber/cadence/common/service"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/matching/config"
	"github.com/uber/cadence/service/matching/semaphore"
	"github.com/uber/cadence/service/matching/tasklist"
)

func mustNewIdentifier(t *testing.T, domainID, taskListName string, taskListType int) *tasklist.Identifier {
	t.Helper()
	id, err := tasklist.NewIdentifier(domainID, taskListName, taskListType)
	require.NoError(t, err)
	return id
}

// newMockManagerWithTaskListID returns a MockManager with TaskListID() stubbed to return id (AnyTimes).
func newMockManagerWithTaskListID(ctrl *gomock.Controller, id *tasklist.Identifier) *tasklist.MockManager {
	mgr := tasklist.NewMockManager(ctrl)
	mgr.EXPECT().TaskListID().Return(id).AnyTimes()
	return mgr
}

func TestGetTaskListsByDomain(t *testing.T) {
	defer goleak.VerifyNone(t)
	testCases := []struct {
		name           string
		mockSetup      func(*cache.MockDomainCache, map[tasklist.Identifier]*tasklist.MockManager, map[tasklist.Identifier]*tasklist.MockManager)
		returnAllKinds bool
		wantErr        bool
		want           *types.GetTaskListsByDomainResponse
	}{
		{
			name: "domain cache error",
			mockSetup: func(mockDomainCache *cache.MockDomainCache, mockTaskListManagers map[tasklist.Identifier]*tasklist.MockManager, mockStickyManagers map[tasklist.Identifier]*tasklist.MockManager) {
				mockDomainCache.EXPECT().GetDomainID("test-domain").Return("", errors.New("cache failure"))
			},
			wantErr: true,
		},
		{
			name: "success",
			mockSetup: func(mockDomainCache *cache.MockDomainCache, mockTaskListManagers map[tasklist.Identifier]*tasklist.MockManager, mockStickyManagers map[tasklist.Identifier]*tasklist.MockManager) {
				mockDomainCache.EXPECT().GetDomainID("test-domain").Return("test-domain-id", nil)
				for id, mockManager := range mockTaskListManagers {
					if id.GetDomainID() == "test-domain-id" {
						mockManager.EXPECT().GetTaskListKind().Return(types.TaskListKindNormal)
						mockManager.EXPECT().DescribeTaskList(false).Return(&types.DescribeTaskListResponse{
							Pollers: []*types.PollerInfo{
								{
									Identity: fmt.Sprintf("test-poller-%s", id.GetRoot()),
								},
							},
						})
					}
				}
				for id, mockManager := range mockStickyManagers {
					if id.GetDomainID() == "test-domain-id" {
						mockManager.EXPECT().GetTaskListKind().Return(types.TaskListKindSticky)
					}
				}
			},
			wantErr: false,
			want: &types.GetTaskListsByDomainResponse{
				DecisionTaskListMap: map[string]*types.DescribeTaskListResponse{
					"decision0": {
						Pollers: []*types.PollerInfo{
							{
								Identity: "test-poller-decision0",
							},
						},
					},
				},
				ActivityTaskListMap: map[string]*types.DescribeTaskListResponse{
					"activity0": {
						Pollers: []*types.PollerInfo{
							{
								Identity: "test-poller-activity0",
							},
						},
					},
				},
			},
		},
		{
			name:           "success - all kinds",
			returnAllKinds: true,
			mockSetup: func(mockDomainCache *cache.MockDomainCache, mockTaskListManagers map[tasklist.Identifier]*tasklist.MockManager, mockStickyManagers map[tasklist.Identifier]*tasklist.MockManager) {
				mockDomainCache.EXPECT().GetDomainID("test-domain").Return("test-domain-id", nil)
				for id, mockManager := range mockTaskListManagers {
					if id.GetDomainID() == "test-domain-id" {
						mockManager.EXPECT().DescribeTaskList(false).Return(&types.DescribeTaskListResponse{
							Pollers: []*types.PollerInfo{
								{
									Identity: fmt.Sprintf("test-poller-%s", id.GetRoot()),
								},
							},
						})
					}
				}
				for id, mockManager := range mockStickyManagers {
					if id.GetDomainID() == "test-domain-id" {
						mockManager.EXPECT().DescribeTaskList(false).Return(&types.DescribeTaskListResponse{
							Pollers: []*types.PollerInfo{
								{
									Identity: fmt.Sprintf("sticky-poller-%s", id.GetRoot()),
								},
							},
						})
					}
				}
			},
			wantErr: false,
			want: &types.GetTaskListsByDomainResponse{
				DecisionTaskListMap: map[string]*types.DescribeTaskListResponse{
					"decision0": {
						Pollers: []*types.PollerInfo{
							{
								Identity: "test-poller-decision0",
							},
						},
					},
					"sticky0": {
						Pollers: []*types.PollerInfo{
							{
								Identity: "sticky-poller-sticky0",
							},
						},
					},
				},
				ActivityTaskListMap: map[string]*types.DescribeTaskListResponse{
					"activity0": {
						Pollers: []*types.PollerInfo{
							{
								Identity: "test-poller-activity0",
							},
						},
					},
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			mockDomainCache := cache.NewMockDomainCache(mockCtrl)
			decisionTasklistID := mustNewIdentifier(t, "test-domain-id", "decision0", 0)
			activityTasklistID := mustNewIdentifier(t, "test-domain-id", "activity0", 1)
			otherDomainTasklistID := mustNewIdentifier(t, "other-domain-id", "other0", 0)
			stickyTasklistID := mustNewIdentifier(t, "test-domain-id", "sticky0", 0)
			mockDecisionTaskListManager := newMockManagerWithTaskListID(mockCtrl, decisionTasklistID)
			mockActivityTaskListManager := newMockManagerWithTaskListID(mockCtrl, activityTasklistID)
			mockOtherDomainTaskListManager := newMockManagerWithTaskListID(mockCtrl, otherDomainTasklistID)
			mockStickyManager := newMockManagerWithTaskListID(mockCtrl, stickyTasklistID)
			mockTaskListManagers := map[tasklist.Identifier]*tasklist.MockManager{
				*decisionTasklistID:    mockDecisionTaskListManager,
				*activityTasklistID:    mockActivityTaskListManager,
				*otherDomainTasklistID: mockOtherDomainTaskListManager,
			}
			mockStickyManagers := map[tasklist.Identifier]*tasklist.MockManager{
				*stickyTasklistID: mockStickyManager,
			}
			tc.mockSetup(mockDomainCache, mockTaskListManagers, mockStickyManagers)

			taskListRegistry := tasklist.NewTaskListRegistry(metrics.NewNoopMetricsClient(), commonConfig.DefaultNumMatchingShards)
			engine := &matchingEngineImpl{
				domainCache:      mockDomainCache,
				taskListRegistry: taskListRegistry,
				config: &config.Config{
					EnableReturnAllTaskListKinds: func(opts ...dynamicproperties.FilterOption) bool {
						return tc.returnAllKinds
					},
				},
			}
			taskListRegistry.Register(*decisionTasklistID, mockDecisionTaskListManager)
			taskListRegistry.Register(*activityTasklistID, mockActivityTaskListManager)
			taskListRegistry.Register(*otherDomainTasklistID, mockOtherDomainTaskListManager)
			taskListRegistry.Register(*stickyTasklistID, mockStickyManager)
			resp, err := engine.GetTaskListsByDomain(nil, &types.GetTaskListsByDomainRequest{Domain: "test-domain"})

			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, resp)
			}
		})
	}
}

func TestListTaskListPartitions(t *testing.T) {
	testCases := []struct {
		name      string
		req       *types.MatchingListTaskListPartitionsRequest
		mockSetup func(*cache.MockDomainCache, *matching.MockTaskListRouter)
		wantErr   bool
		want      *types.ListTaskListPartitionsResponse
	}{
		{
			name: "domain cache error",
			req: &types.MatchingListTaskListPartitionsRequest{
				Domain: "test-domain",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
				},
			},
			mockSetup: func(mockDomainCache *cache.MockDomainCache, mockRouter *matching.MockTaskListRouter) {
				mockDomainCache.EXPECT().GetDomainID("test-domain").Return("", errors.New("cache failure"))
			},
			wantErr: true,
		},
		{
			name: "invalid tasklist name",
			req: &types.MatchingListTaskListPartitionsRequest{
				Domain: "test-domain",
				TaskList: &types.TaskList{
					Name: "/__cadence_sys/invalid-tasklist-name",
				},
			},
			mockSetup: func(mockDomainCache *cache.MockDomainCache, mockRouter *matching.MockTaskListRouter) {
				mockDomainCache.EXPECT().GetDomainID("test-domain").Return("test-domain-id", nil)
			},
			wantErr: true,
		},
		{
			name: "success",
			req: &types.MatchingListTaskListPartitionsRequest{
				Domain: "test-domain",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
				},
			},
			mockSetup: func(mockDomainCache *cache.MockDomainCache, mockRouter *matching.MockTaskListRouter) {
				// activity tasklist
				mockDomainCache.EXPECT().GetDomainID("test-domain").Return("test-domain-id", nil)
				mockRouter.EXPECT().FromTaskList(matching.TaskListKey{DomainID: "test-domain-id", Name: "test-tasklist", Type: persistence.TaskListTypeActivity}).Return(membership.NewHostInfo("addr2"), nil)
				mockRouter.EXPECT().FromTaskList(matching.TaskListKey{DomainID: "test-domain-id", Name: "/__cadence_sys/test-tasklist/1", Type: persistence.TaskListTypeActivity}).Return(membership.HostInfo{}, errors.New("some error"))
				mockRouter.EXPECT().FromTaskList(matching.TaskListKey{DomainID: "test-domain-id", Name: "/__cadence_sys/test-tasklist/2", Type: persistence.TaskListTypeActivity}).Return(membership.NewHostInfo("addr3"), nil)
				// decision tasklist
				mockDomainCache.EXPECT().GetDomainID("test-domain").Return("test-domain-id", nil)
				mockRouter.EXPECT().FromTaskList(matching.TaskListKey{DomainID: "test-domain-id", Name: "test-tasklist", Type: persistence.TaskListTypeDecision}).Return(membership.NewHostInfo("addr0"), nil)
				mockRouter.EXPECT().FromTaskList(matching.TaskListKey{DomainID: "test-domain-id", Name: "/__cadence_sys/test-tasklist/1", Type: persistence.TaskListTypeDecision}).Return(membership.HostInfo{}, errors.New("some error"))
				mockRouter.EXPECT().FromTaskList(matching.TaskListKey{DomainID: "test-domain-id", Name: "/__cadence_sys/test-tasklist/2", Type: persistence.TaskListTypeDecision}).Return(membership.NewHostInfo("addr1"), nil)
			},
			wantErr: false,
			want: &types.ListTaskListPartitionsResponse{
				DecisionTaskListPartitions: []*types.TaskListPartitionMetadata{
					{
						Key:           "test-tasklist",
						OwnerHostName: "addr0",
					},
					{
						Key:           "/__cadence_sys/test-tasklist/1",
						OwnerHostName: "",
					},
					{
						Key:           "/__cadence_sys/test-tasklist/2",
						OwnerHostName: "addr1",
					},
				},
				ActivityTaskListPartitions: []*types.TaskListPartitionMetadata{
					{
						Key:           "test-tasklist",
						OwnerHostName: "addr2",
					},
					{
						Key:           "/__cadence_sys/test-tasklist/1",
						OwnerHostName: "",
					},
					{
						Key:           "/__cadence_sys/test-tasklist/2",
						OwnerHostName: "addr3",
					},
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			mockDomainCache := cache.NewMockDomainCache(mockCtrl)
			mockRouter := matching.NewMockTaskListRouter(mockCtrl)
			tc.mockSetup(mockDomainCache, mockRouter)

			engine := &matchingEngineImpl{
				domainCache:    mockDomainCache,
				taskListRouter: mockRouter,
				config: &config.Config{
					NumTasklistWritePartitions: dynamicproperties.GetIntPropertyFilteredByTaskListInfo(3),
				},
			}
			resp, err := engine.ListTaskListPartitions(nil, tc.req)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, resp)
			}
		})
	}
}

func TestCancelOutstandingPoll(t *testing.T) {
	testCases := []struct {
		name      string
		req       *types.CancelOutstandingPollRequest
		mockSetup func(mockCtrl *gomock.Controller, processor *tasklist.MockManager, executor *executorclient.MockExecutor[tasklist.ShardProcessor])
		wantErr   bool
	}{
		{
			name: "invalid tasklist name",
			req: &types.CancelOutstandingPollRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "/__cadence_sys/invalid-tasklist-name",
				},
				PollerID: "test-poller-id",
			},
			mockSetup: func(mockCtrl *gomock.Controller, mockManager *tasklist.MockManager, executor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
			},
			wantErr: true,
		},
		{
			name: "success",
			req: &types.CancelOutstandingPollRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
				},
				PollerID: "test-poller-id",
			},
			mockSetup: func(mockCtrl *gomock.Controller, mockManager *tasklist.MockManager, executor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
				executor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).Return(tasklist.NewMockShardProcessor(mockCtrl), nil)
				mockManager.EXPECT().CancelPoller("test-poller-id")
			},
			wantErr: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			tasklistID := mustNewIdentifier(t, "test-domain-id", "test-tasklist", 0)
			mockManager := newMockManagerWithTaskListID(mockCtrl, tasklistID)
			executor := executorclient.NewMockExecutor[tasklist.ShardProcessor](mockCtrl)
			tc.mockSetup(mockCtrl, mockManager, executor)
			taskListRegistry := tasklist.NewTaskListRegistry(metrics.NewNoopMetricsClient(), commonConfig.DefaultNumMatchingShards)
			engine := &matchingEngineImpl{
				taskListRegistry:       taskListRegistry,
				executor:               executor,
				metricsClient:          metrics.NewNoopMetricsClient(),
				taskListDifferentiator: newTestTaskListDifferentiator(false, false),
			}
			taskListRegistry.Register(*tasklistID, mockManager)
			hCtx := &handlerContext{Context: context.Background()}
			err := engine.CancelOutstandingPoll(hCtx, tc.req)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestErrIfShardOwnershipLost(t *testing.T) {
	taskListID := mustNewIdentifier(t, "test-domain-id", "test-tasklist", 0)

	newEngine := func(t *testing.T) (*matchingEngineImpl, *executorclient.MockExecutor[tasklist.ShardProcessor], *membership.MockResolver) {
		t.Helper()
		ctrl := gomock.NewController(t)
		executor := executorclient.NewMockExecutor[tasklist.ShardProcessor](ctrl)
		resolver := membership.NewMockResolver(ctrl)
		resolver.EXPECT().WhoAmI().Return(membership.NewDetailedHostInfo("self", "self", nil), nil).AnyTimes()

		engine := &matchingEngineImpl{
			executor:               executor,
			membershipResolver:     resolver,
			taskListRouter:         newTestTaskListRouter(resolver),
			metricsClient:          metrics.NewNoopMetricsClient(),
			taskListDifferentiator: newTestTaskListDifferentiator(false, false),
			shutdown:               make(chan struct{}),
			logger:                 log.NewNoop(),
		}
		return engine, executor, resolver
	}

	// checkOwnership computes the task list's shard the way getOrCreateTaskListManager does, then
	// checks ownership with it.
	checkOwnership := func(engine *matchingEngineImpl, taskListID *tasklist.Identifier) error {
		shard := engine.taskListDifferentiator.TaskListShard(taskListID.TaskListKey())
		return engine.errIfShardOwnershipLost(context.Background(), taskListID, shard)
	}

	assertTypedOwnershipErr := func(t *testing.T, err error, ownedBy, me string) {
		t.Helper()
		require.Error(t, err)
		var ownershipErr *commonerrors.TaskListNotOwnedByHostError
		require.ErrorAs(t, err, &ownershipErr)
		assert.Equal(t, ownedBy, ownershipErr.OwnedByIdentity)
		assert.Equal(t, me, ownershipErr.MyIdentity)
	}

	t.Run("not excluded from sd with shard process error", func(t *testing.T) {
		engine, executor, _ := newEngine(t)
		executor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).Return(nil, errors.New("sd lookup failed"))

		err := checkOwnership(engine, taskListID)
		require.Error(t, err)
		assert.ErrorContains(t, err, "failed to lookup ownership in SD")
	})

	t.Run("not excluded from sd with shard process not found returns ownership error", func(t *testing.T) {
		engine, executor, _ := newEngine(t)
		executor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).Return(nil, executorclient.ErrShardProcessNotFound)

		err := checkOwnership(engine, taskListID)
		assertTypedOwnershipErr(t, err, "not known", "self")
	})

	t.Run("not excluded from sd and shard no longer owned", func(t *testing.T) {
		engine, executor, _ := newEngine(t)
		executor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).Return(nil, nil)

		err := checkOwnership(engine, taskListID)
		assertTypedOwnershipErr(t, err, "not known", "self")
	})

	t.Run("not excluded from sd and shard is still owned by this host", func(t *testing.T) {
		engine, executor, _ := newEngine(t)
		executor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).
			Return(&tasklist.MockShardProcessor{}, nil). // not nil being returned because the shard is still owned by this host
			AnyTimes()

		err := checkOwnership(engine, taskListID)
		require.NoError(t, err)
	})

	t.Run("checks the shard process of the task list's shard", func(t *testing.T) {
		tests := []struct {
			name                 string
			shardTaskListsByHash bool
			wantShardID          string
		}{
			{
				name:                 "shard per task list",
				shardTaskListsByHash: false,
				wantShardID:          "test-tasklist",
			},
			{
				name:                 "shard by hash",
				shardTaskListsByHash: true,
				wantShardID:          "4347", // farm.Fingerprint64([]byte("test-domain-id/test-tasklist"))%8192
			},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				engine, executor, _ := newEngine(t)
				engine.taskListDifferentiator = newTestTaskListDifferentiator(false, tt.shardTaskListsByHash)
				executor.EXPECT().GetShardProcess(gomock.Any(), tt.wantShardID).Return(&tasklist.MockShardProcessor{}, nil)

				err := checkOwnership(engine, taskListID)
				require.NoError(t, err)
			})
		}
	})

	t.Run("matching engine is shutting down", func(t *testing.T) {
		engine, _, _ := newEngine(t)
		close(engine.shutdown)

		err := checkOwnership(engine, taskListID)
		assertTypedOwnershipErr(t, err, "not known", "self")
	})

	t.Run("excluded from sd, ringpop and owner has changed", func(t *testing.T) {
		engine, _, resolver := newEngine(t)
		engine.taskListDifferentiator = newTestTaskListDifferentiator(true, false)
		excludedID := mustNewIdentifier(t, "test-domain-id", "tasklist-550e8400-e29b-41d4-a716-446655440000", 0)
		resolver.EXPECT().Lookup(service.Matching, excludedID.GetName()).Return(membership.NewDetailedHostInfo("owner", "owner", nil), nil)

		err := checkOwnership(engine, excludedID)
		assertTypedOwnershipErr(t, err, "owner", "self")
	})

	t.Run("excluded from sd, ringpop and owner is the same", func(t *testing.T) {
		engine, _, resolver := newEngine(t)
		engine.taskListDifferentiator = newTestTaskListDifferentiator(true, false)
		excludedID := mustNewIdentifier(t, "test-domain-id", "tasklist-550e8400-e29b-41d4-a716-446655440000", 0)
		resolver.EXPECT().Lookup(service.Matching, excludedID.GetName()).Return(membership.NewDetailedHostInfo("self", "self", nil), nil)

		err := checkOwnership(engine, excludedID)
		require.NoError(t, err)
	})

	t.Run("non-excluded tasklist with uuid-like name and flag disabled still uses executor", func(t *testing.T) {
		engine, executor, _ := newEngine(t)
		engine.taskListDifferentiator = newTestTaskListDifferentiator(false, false)
		uuidID := mustNewIdentifier(t, "test-domain-id", "tasklist-550e8400-e29b-41d4-a716-446655440000", 0)
		executor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).Return(&tasklist.MockShardProcessor{}, nil)

		err := checkOwnership(engine, uuidID)
		require.NoError(t, err)
	})
}

func TestRespondQueryTaskCompleted(t *testing.T) {
	testCases := []struct {
		name         string
		req          *types.MatchingRespondQueryTaskCompletedRequest
		queryTaskMap map[string]chan *queryResult
		wantErr      bool
	}{
		{
			name: "success",
			req: &types.MatchingRespondQueryTaskCompletedRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
				},
				TaskID: "id-0",
			},
			queryTaskMap: map[string]chan *queryResult{
				"id-0": make(chan *queryResult, 1),
			},
			wantErr: false,
		},
		{
			name: "query task not found",
			req: &types.MatchingRespondQueryTaskCompletedRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
				},
				TaskID: "id-0",
			},
			queryTaskMap: map[string]chan *queryResult{},
			wantErr:      true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			engine := &matchingEngineImpl{
				lockableQueryTaskMap: lockableQueryTaskMap{
					queryTaskMap: tc.queryTaskMap,
				},
			}
			err := engine.RespondQueryTaskCompleted(&handlerContext{scope: metrics.NewNoopMetricsClient().Scope(0)}, tc.req)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestQueryWorkflow(t *testing.T) {
	testCases := []struct {
		name      string
		req       *types.MatchingQueryWorkflowRequest
		hCtx      *handlerContext
		mockSetup func(*tasklist.MockManager, *lockableQueryTaskMap, *gomock.Controller, *executorclient.MockExecutor[tasklist.ShardProcessor])
		wantErr   bool
		want      *types.MatchingQueryWorkflowResponse
	}{
		{
			name: "invalid tasklist name",
			req: &types.MatchingQueryWorkflowRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "/__cadence_sys/invalid-tasklist-name",
				},
			},
			mockSetup: func(mockManager *tasklist.MockManager, queryResultMap *lockableQueryTaskMap, mockCtrl *gomock.Controller, executor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
			},
			wantErr: true,
		},
		{
			name: "sticky worker unavailable",
			req: &types.MatchingQueryWorkflowRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
					Kind: types.TaskListKindSticky.Ptr(),
				},
			},
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, queryResultMap *lockableQueryTaskMap, mockCtrl *gomock.Controller, executor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
				executor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).Return(tasklist.NewMockShardProcessor(mockCtrl), nil)
				mockManager.EXPECT().HasPollerAfter(gomock.Any()).Return(false)
			},
			wantErr: true,
		},
		{
			name: "failed to dispatch query task",
			req: &types.MatchingQueryWorkflowRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
				},
			},
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, queryResultMap *lockableQueryTaskMap, mockCtrl *gomock.Controller, executor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
				executor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).Return(tasklist.NewMockShardProcessor(mockCtrl), nil)
				mockManager.EXPECT().DispatchQueryTask(gomock.Any(), gomock.Any(), gomock.Any()).Return(nil, errors.New("some error"))
			},
			wantErr: true,
		},
		{
			name: "success",
			req: &types.MatchingQueryWorkflowRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
				},
			},
			hCtx: &handlerContext{
				Context: func() context.Context {
					return context.Background()
				}(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, queryResultMap *lockableQueryTaskMap, mockCtrl *gomock.Controller, executor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
				executor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).Return(tasklist.NewMockShardProcessor(mockCtrl), nil)
				mockManager.EXPECT().DispatchQueryTask(gomock.Any(), gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, taskID string, request *types.MatchingQueryWorkflowRequest) (*types.MatchingQueryWorkflowResponse, error) {
					queryResChan, ok := queryResultMap.get(taskID)
					if !ok {
						return nil, errors.New("cannot find query result channel by taskID")
					}
					queryResChan <- &queryResult{workerResponse: &types.MatchingRespondQueryTaskCompletedRequest{
						TaskID: taskID,
						CompletedRequest: &types.RespondQueryTaskCompletedRequest{
							QueryResult: []byte("some result"),
						},
					}}
					return nil, nil
				})
				mockManager.EXPECT().TaskListPartitionConfig().Return(&types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				})
			},
			wantErr: false,
			want: &types.MatchingQueryWorkflowResponse{
				QueryResult: []byte("some result"),
				PartitionConfig: &types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				},
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			tasklistID := mustNewIdentifier(t, "test-domain-id", "test-tasklist", 0)
			mockManager := newMockManagerWithTaskListID(mockCtrl, tasklistID)
			executor := executorclient.NewMockExecutor[tasklist.ShardProcessor](mockCtrl)
			taskListRegistry := tasklist.NewTaskListRegistry(metrics.NewNoopMetricsClient(), commonConfig.DefaultNumMatchingShards)
			engine := &matchingEngineImpl{
				taskListRegistry:       taskListRegistry,
				timeSource:             clock.NewRealTimeSource(),
				lockableQueryTaskMap:   lockableQueryTaskMap{queryTaskMap: make(map[string]chan *queryResult)},
				executor:               executor,
				metricsClient:          metrics.NewNoopMetricsClient(),
				taskListDifferentiator: newTestTaskListDifferentiator(false, false),
			}
			taskListRegistry.Register(*tasklistID, mockManager)
			tc.mockSetup(mockManager, &engine.lockableQueryTaskMap, mockCtrl, executor)
			resp, err := engine.QueryWorkflow(tc.hCtx, tc.req)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, resp)
			}
		})
	}
}

func TestWaitForQueryResult(t *testing.T) {
	testCases := []struct {
		name      string
		result    *queryResult
		mockSetup func(*client.MockVersionChecker)
		wantErr   bool
		assertErr func(*testing.T, error)
		want      *types.MatchingQueryWorkflowResponse
	}{
		{
			name: "internal error",
			result: &queryResult{
				internalError: errors.New("some error"),
			},
			mockSetup: func(mockVersionChecker *client.MockVersionChecker) {},
			assertErr: func(t *testing.T, err error) {
				assert.Equal(t, "some error", err.Error())
			},
			wantErr: true,
		},
		{
			name: "strong consistency query not supported",
			result: &queryResult{
				workerResponse: &types.MatchingRespondQueryTaskCompletedRequest{
					CompletedRequest: &types.RespondQueryTaskCompletedRequest{
						WorkerVersionInfo: &types.WorkerVersionInfo{
							Impl:           "uber-go",
							FeatureVersion: "1.0.0",
						},
					},
				},
			},
			mockSetup: func(mockVersionChecker *client.MockVersionChecker) {
				mockVersionChecker.EXPECT().SupportsConsistentQuery("uber-go", "1.0.0").Return(errors.New("version error"))
			},
			assertErr: func(t *testing.T, err error) {
				assert.Equal(t, "version error", err.Error())
			},
			wantErr: true,
		},
		{
			name: "success - query task completed",
			result: &queryResult{
				workerResponse: &types.MatchingRespondQueryTaskCompletedRequest{
					CompletedRequest: &types.RespondQueryTaskCompletedRequest{
						WorkerVersionInfo: &types.WorkerVersionInfo{
							Impl:           "uber-go",
							FeatureVersion: "1.0.0",
						},
						CompletedType: types.QueryTaskCompletedTypeCompleted.Ptr(),
						QueryResult:   []byte("some result"),
					},
				},
			},
			mockSetup: func(mockVersionChecker *client.MockVersionChecker) {
				mockVersionChecker.EXPECT().SupportsConsistentQuery("uber-go", "1.0.0").Return(nil)
			},
			wantErr: false,
			want: &types.MatchingQueryWorkflowResponse{
				QueryResult: []byte("some result"),
			},
		},
		{
			name: "query task failed",
			result: &queryResult{
				workerResponse: &types.MatchingRespondQueryTaskCompletedRequest{
					CompletedRequest: &types.RespondQueryTaskCompletedRequest{
						WorkerVersionInfo: &types.WorkerVersionInfo{
							Impl:           "uber-go",
							FeatureVersion: "1.0.0",
						},
						CompletedType: types.QueryTaskCompletedTypeFailed.Ptr(),
						ErrorMessage:  "query failed",
					},
				},
			},
			mockSetup: func(mockVersionChecker *client.MockVersionChecker) {
				mockVersionChecker.EXPECT().SupportsConsistentQuery("uber-go", "1.0.0").Return(nil)
			},
			assertErr: func(t *testing.T, err error) {
				var e *types.QueryFailedError
				assert.ErrorAs(t, err, &e)
				assert.Equal(t, "query failed", e.Message)
			},
			wantErr: true,
		},
		{
			name: "unknown query result",
			result: &queryResult{
				workerResponse: &types.MatchingRespondQueryTaskCompletedRequest{
					CompletedRequest: &types.RespondQueryTaskCompletedRequest{
						WorkerVersionInfo: &types.WorkerVersionInfo{
							Impl:           "uber-go",
							FeatureVersion: "1.0.0",
						},
						CompletedType: types.QueryTaskCompletedType(100).Ptr(),
					},
				},
			},
			mockSetup: func(mockVersionChecker *client.MockVersionChecker) {
				mockVersionChecker.EXPECT().SupportsConsistentQuery("uber-go", "1.0.0").Return(nil)
			},
			assertErr: func(t *testing.T, err error) {
				var e *types.InternalServiceError
				assert.ErrorAs(t, err, &e)
				assert.Equal(t, "unknown query completed type", e.Message)
			},
			wantErr: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			mockVersionChecker := client.NewMockVersionChecker(mockCtrl)
			tc.mockSetup(mockVersionChecker)
			engine := &matchingEngineImpl{
				versionChecker: mockVersionChecker,
			}
			hCtx := &handlerContext{
				Context: context.Background(),
			}
			ch := make(chan *queryResult, 1)
			ch <- tc.result
			resp, err := engine.waitForQueryResult(hCtx, true, ch)
			if tc.wantErr {
				require.Error(t, err)
				if tc.assertErr != nil {
					tc.assertErr(t, err)
				}
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, resp)
			}
		})
	}
}

func TestIsShuttingDown(t *testing.T) {
	wg := sync.WaitGroup{}
	wg.Add(0)
	mockCtrl := gomock.NewController(t)
	mockDomainCache := cache.NewMockDomainCache(gomock.NewController(t))
	mockDomainCache.EXPECT().RegisterDomainChangeCallback(service.Matching, gomock.Any(), gomock.Any(), gomock.Any()).Times(1)
	mockDomainCache.EXPECT().UnregisterDomainChangeCallback(service.Matching).Times(1)
	mockExecutor := executorclient.NewMockExecutor[tasklist.ShardProcessor](mockCtrl)
	mockExecutor.EXPECT().Start(gomock.Any())
	mockExecutor.EXPECT().Stop()
	e := matchingEngineImpl{
		domainCache:        mockDomainCache,
		shutdownCompletion: &wg,
		shutdown:           make(chan struct{}),
		executor:           mockExecutor,
		taskListRegistry:   tasklist.NewTaskListRegistry(metrics.NewNoopMetricsClient(), commonConfig.DefaultNumMatchingShards),
		semaphoreRegistry:  semaphore.NewSemaphoreRegistry(),
	}
	e.Start()
	assert.False(t, e.isShuttingDown())
	e.Stop()
	assert.True(t, e.isShuttingDown())
}

func TestGetTasklistsNotOwned(t *testing.T) {
	self := membership.NewDetailedHostInfo("", "10.0.0.1:7933", nil)
	otherHost := membership.NewDetailedHostInfo("", "10.0.0.2:7933", nil)

	newEngine := func(resolver membership.Resolver, taskListDifferentiator *matching.TaskListDifferentiator) *matchingEngineImpl {
		return &matchingEngineImpl{
			shutdown:               make(chan struct{}),
			membershipResolver:     resolver,
			taskListDifferentiator: taskListDifferentiator,
			taskListRegistry:       tasklist.NewTaskListRegistry(metrics.NewNoopMetricsClient(), commonConfig.DefaultNumMatchingShards),
			config:                 &config.Config{},
			logger:                 log.NewNoop(),
		}
	}

	t.Run("a task list the hash ring moved to another host is not owned", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		resolver := membership.NewMockResolver(ctrl)
		resolver.EXPECT().WhoAmI().Return(self, nil)

		movedTaskList := mustNewIdentifier(t, "domain-id-1", "moved", 0)
		movedManager := newMockManagerWithTaskListID(ctrl, movedTaskList)
		resolver.EXPECT().Lookup(service.Matching, movedTaskList.GetName()).Return(otherHost, nil)

		keptTaskList := mustNewIdentifier(t, "domain-id-2", "kept", 0)
		keptManager := newMockManagerWithTaskListID(ctrl, keptTaskList)
		resolver.EXPECT().Lookup(service.Matching, keptTaskList.GetName()).Return(self, nil)

		e := newEngine(resolver, newRingOnlyTaskListDifferentiator())
		e.taskListRegistry.Register(*movedTaskList, movedManager)
		e.taskListRegistry.Register(*keptTaskList, keptManager)

		notOwned, err := e.getNonOwnedTasklistsLocked()
		require.NoError(t, err)
		assert.Equal(t, []tasklist.Manager{movedManager}, notOwned)
	})

	t.Run("a task list onboarded to the shard distributor is left to the executor", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		// The resolver expects no Lookup: the hash ring doesn't decide who owns an onboarded task list.
		resolver := membership.NewMockResolver(ctrl)
		resolver.EXPECT().WhoAmI().Return(self, nil)

		onboardedTaskList := mustNewIdentifier(t, "domain-id-1", "onboarded", 0)
		onboardedManager := newMockManagerWithTaskListID(ctrl, onboardedTaskList)

		excludeShortLivedTaskLists := false
		shardTaskListsByHash := true
		e := newEngine(resolver, newTestTaskListDifferentiator(excludeShortLivedTaskLists, shardTaskListsByHash))
		e.taskListRegistry.Register(*onboardedTaskList, onboardedManager)

		notOwned, err := e.getNonOwnedTasklistsLocked()
		require.NoError(t, err)
		assert.Empty(t, notOwned)
	})
}

func TestShutDownTasklistsNotOwned(t *testing.T) {

	ctrl := gomock.NewController(t)
	resolver := membership.NewMockResolver(ctrl)

	resolver.EXPECT().WhoAmI().Return(membership.NewDetailedHostInfo("self", "host123", nil), nil)

	tl1 := mustNewIdentifier(t, "", "tl1", 0)
	tl2 := mustNewIdentifier(t, "", "tl2", 0)
	tl3 := mustNewIdentifier(t, "", "tl3", 0)

	tl1m := newMockManagerWithTaskListID(ctrl, tl1)
	tl2m := newMockManagerWithTaskListID(ctrl, tl2)
	tl3m := newMockManagerWithTaskListID(ctrl, tl3)

	resolver.EXPECT().Lookup(service.Matching, tl1.GetName()).Return(membership.NewDetailedHostInfo("", "host123", nil), nil)
	resolver.EXPECT().Lookup(service.Matching, tl2.GetName()).Return(membership.NewDetailedHostInfo("", "host456", nil), nil)
	resolver.EXPECT().Lookup(service.Matching, tl3.GetName()).Return(membership.NewDetailedHostInfo("", "host123", nil), nil)

	e := matchingEngineImpl{
		shutdown:               make(chan struct{}),
		membershipResolver:     resolver,
		taskListDifferentiator: newRingOnlyTaskListDifferentiator(),
		taskListRegistry:       tasklist.NewTaskListRegistry(metrics.NewNoopMetricsClient(), commonConfig.DefaultNumMatchingShards),
		config:                 &config.Config{},
		metricsClient:          metrics.NewNoopMetricsClient(),
		logger:                 log.NewNoop(),
	}
	e.taskListRegistry.Register(*tl1, tl1m)
	e.taskListRegistry.Register(*tl2, tl2m)
	e.taskListRegistry.Register(*tl3, tl3m)

	wg := sync.WaitGroup{}

	wg.Add(1)

	tl2m.EXPECT().String().AnyTimes()

	tl2m.EXPECT().Stop().Do(func() {
		wg.Done()
	})

	err := e.shutDownNonOwnedTasklists()
	wg.Wait()

	assert.NoError(t, err)
}

func TestUpdateTaskListPartitionConfig(t *testing.T) {
	testCases := []struct {
		name                 string
		req                  *types.MatchingUpdateTaskListPartitionConfigRequest
		enableAdaptiveScaler bool
		hCtx                 *handlerContext
		mockSetup            func(*tasklist.MockManager, *gomock.Controller, *executorclient.MockExecutor[tasklist.ShardProcessor])
		expectError          bool
		expectedError        string
	}{
		{
			name: "success",
			req: &types.MatchingUpdateTaskListPartitionConfigRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
				},
				TaskListType: types.TaskListTypeActivity.Ptr(),
				PartitionConfig: &types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				},
			},
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, ctrl *gomock.Controller, executor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
				executor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).Return(tasklist.NewMockShardProcessor(ctrl), nil)
				mockManager.EXPECT().UpdateTaskListPartitionConfig(gomock.Any(), &types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				}).Return(nil)
			},
			expectError: false,
		},
		{
			name: "tasklist manager error",
			req: &types.MatchingUpdateTaskListPartitionConfigRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
				},
				TaskListType: types.TaskListTypeActivity.Ptr(),
				PartitionConfig: &types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				},
			},
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, ctrl *gomock.Controller, executor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
				executor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).Return(tasklist.NewMockShardProcessor(ctrl), nil)
				mockManager.EXPECT().UpdateTaskListPartitionConfig(gomock.Any(), &types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				}).Return(errors.New("tasklist manager error"))
			},
			expectError:   true,
			expectedError: "tasklist manager error",
		},
		{
			name: "non root partition error",
			req: &types.MatchingUpdateTaskListPartitionConfigRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "/__cadence_sys/test-tasklist/1",
				},
				TaskListType: types.TaskListTypeActivity.Ptr(),
				PartitionConfig: &types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				},
			},
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, ctrl *gomock.Controller, executor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
			},
			expectError:   true,
			expectedError: "Only root partition's partition config can be updated.",
		},
		{
			name: "invalid tasklist name",
			req: &types.MatchingUpdateTaskListPartitionConfigRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "/__cadence_sys/test-tasklist",
				},
				TaskListType: types.TaskListTypeActivity.Ptr(),
				PartitionConfig: &types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				},
			},
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, ctrl *gomock.Controller, executor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
			},
			expectError:   true,
			expectedError: "invalid partitioned task list name /__cadence_sys/test-tasklist",
		},
		{
			name: "nil partition config",
			req: &types.MatchingUpdateTaskListPartitionConfigRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
				},
				TaskListType: types.TaskListTypeActivity.Ptr(),
			},
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, ctrl *gomock.Controller, executor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
			},
			expectError:   true,
			expectedError: "Task list partition config is not set in the request.",
		},
		{
			name: "invalid tasklist kind",
			req: &types.MatchingUpdateTaskListPartitionConfigRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
					Kind: types.TaskListKindSticky.Ptr(),
				},
				TaskListType: types.TaskListTypeActivity.Ptr(),
			},
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, ctrl *gomock.Controller, executor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
			},
			expectError:   true,
			expectedError: "Only normal tasklist's partition config can be updated.",
		},
		{
			name: "manual update not allowed",
			req: &types.MatchingUpdateTaskListPartitionConfigRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
					Kind: types.TaskListKindSticky.Ptr(),
				},
				TaskListType: types.TaskListTypeActivity.Ptr(),
			},
			enableAdaptiveScaler: true,
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, ctrl *gomock.Controller, executor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
			},
			expectError:   true,
			expectedError: "Manual update is not allowed because adaptive scaler is enabled.",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			mockDomainCache := cache.NewMockDomainCache(mockCtrl)
			mockDomainCache.EXPECT().GetDomainName(gomock.Any()).Return("test-domain", nil)
			tasklistID := mustNewIdentifier(t, "test-domain-id", "test-tasklist", 1)
			mockManager := newMockManagerWithTaskListID(mockCtrl, tasklistID)
			mockExecutor := executorclient.NewMockExecutor[tasklist.ShardProcessor](mockCtrl)
			tc.mockSetup(mockManager, mockCtrl, mockExecutor)
			taskListRegistry := tasklist.NewTaskListRegistry(metrics.NewNoopMetricsClient(), commonConfig.DefaultNumMatchingShards)
			engine := &matchingEngineImpl{
				taskListRegistry: taskListRegistry,
				timeSource:       clock.NewRealTimeSource(),
				domainCache:      mockDomainCache,
				metricsClient:    metrics.NewNoopMetricsClient(),
				config: &config.Config{
					EnableAdaptiveScaler: dynamicproperties.GetBoolPropertyFilteredByTaskListInfo(tc.enableAdaptiveScaler),
				},
				taskListDifferentiator: newTestTaskListDifferentiator(false, false),
				executor:               mockExecutor,
			}
			taskListRegistry.Register(*tasklistID, mockManager)
			_, err := engine.UpdateTaskListPartitionConfig(tc.hCtx, tc.req)
			if tc.expectError {
				assert.ErrorContains(t, err, tc.expectedError)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestRefreshTaskListPartitionConfig(t *testing.T) {
	testCases := []struct {
		name          string
		req           *types.MatchingRefreshTaskListPartitionConfigRequest
		hCtx          *handlerContext
		mockSetup     func(*tasklist.MockManager, *gomock.Controller, *executorclient.MockExecutor[tasklist.ShardProcessor])
		expectError   bool
		expectedError string
	}{
		{
			name: "success",
			req: &types.MatchingRefreshTaskListPartitionConfigRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "/__cadence_sys/test-tasklist/1",
				},
				TaskListType: types.TaskListTypeActivity.Ptr(),
				PartitionConfig: &types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				},
			},
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, mockCtrl *gomock.Controller, mockExecutor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
				mockExecutor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).Return(tasklist.NewMockShardProcessor(mockCtrl), nil)
				mockManager.EXPECT().RefreshTaskListPartitionConfig(gomock.Any(), &types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				}).Return(nil)
			},
			expectError: false,
		},
		{
			name: "tasklist manager error",
			req: &types.MatchingRefreshTaskListPartitionConfigRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "/__cadence_sys/test-tasklist/1",
				},
				TaskListType: types.TaskListTypeActivity.Ptr(),
				PartitionConfig: &types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				},
			},
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, mockCtrl *gomock.Controller, mockExecutor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
				mockExecutor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).Return(tasklist.NewMockShardProcessor(mockCtrl), nil)
				mockManager.EXPECT().RefreshTaskListPartitionConfig(gomock.Any(), &types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				}).Return(errors.New("tasklist manager error"))
			},
			expectError:   true,
			expectedError: "tasklist manager error",
		},
		{
			name: "invalid tasklist name",
			req: &types.MatchingRefreshTaskListPartitionConfigRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "/__cadence_sys/test-tasklist",
				},
				TaskListType: types.TaskListTypeActivity.Ptr(),
				PartitionConfig: &types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				},
			},
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, ctrl *gomock.Controller, mockExecutor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
			},
			expectError:   true,
			expectedError: "invalid partitioned task list name /__cadence_sys/test-tasklist",
		},
		{
			name: "invalid tasklist kind",
			req: &types.MatchingRefreshTaskListPartitionConfigRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
					Kind: types.TaskListKindSticky.Ptr(),
				},
				TaskListType: types.TaskListTypeActivity.Ptr(),
			},
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, mockCtrl *gomock.Controller, mockExecutor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
			},
			expectError:   true,
			expectedError: "Only normal tasklist's partition config can be updated.",
		},
		{
			name: "invalid request for root partition",
			req: &types.MatchingRefreshTaskListPartitionConfigRequest{
				DomainUUID: "test-domain-id",
				TaskList: &types.TaskList{
					Name: "test-tasklist",
				},
				TaskListType: types.TaskListTypeActivity.Ptr(),
				PartitionConfig: &types.TaskListPartitionConfig{
					Version: 1,
					ReadPartitions: map[int]*types.TaskListPartition{
						0: {},
					},
					WritePartitions: map[int]*types.TaskListPartition{
						0: {},
					},
				},
			},
			hCtx: &handlerContext{
				Context: context.Background(),
			},
			mockSetup: func(mockManager *tasklist.MockManager, ctrl *gomock.Controller, mockExecutor *executorclient.MockExecutor[tasklist.ShardProcessor]) {
			},
			expectError:   true,
			expectedError: "PartitionConfig must be nil for root partition.",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			tasklistID := mustNewIdentifier(t, "test-domain-id", "test-tasklist", 1)
			tasklistID2 := mustNewIdentifier(t, "test-domain-id", "/__cadence_sys/test-tasklist/1", 1)
			mockManager := newMockManagerWithTaskListID(mockCtrl, tasklistID)
			mockExecutor := executorclient.NewMockExecutor[tasklist.ShardProcessor](mockCtrl)
			tc.mockSetup(mockManager, mockCtrl, mockExecutor)
			taskListRegistry := tasklist.NewTaskListRegistry(metrics.NewNoopMetricsClient(), commonConfig.DefaultNumMatchingShards)
			engine := &matchingEngineImpl{
				taskListRegistry:       taskListRegistry,
				timeSource:             clock.NewRealTimeSource(),
				executor:               mockExecutor,
				metricsClient:          metrics.NewNoopMetricsClient(),
				taskListDifferentiator: newTestTaskListDifferentiator(false, false),
			}
			taskListRegistry.Register(*tasklistID, mockManager)
			taskListRegistry.Register(*tasklistID2, mockManager)
			_, err := engine.RefreshTaskListPartitionConfig(tc.hCtx, tc.req)
			if tc.expectError {
				assert.ErrorContains(t, err, tc.expectedError)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func Test_domainChangeCallback(t *testing.T) {
	mockCtrl := gomock.NewController(t)
	mockDomainCache := cache.NewMockDomainCache(mockCtrl)

	clusters := []string{"cluster0", "cluster1"}

	tlGlobalDecision1 := mustNewIdentifier(t, "global-domain-1-id", "global-domain-1", persistence.TaskListTypeDecision)
	tlGlobalActivity1 := mustNewIdentifier(t, "global-domain-1-id", "global-domain-1", persistence.TaskListTypeActivity)
	tlGlobalDecision2 := mustNewIdentifier(t, "global-domain-2-id", "global-domain-2", persistence.TaskListTypeDecision)
	tlGlobalActivity2 := mustNewIdentifier(t, "global-domain-2-id", "global-domain-2", persistence.TaskListTypeActivity)
	tlGlobalSticky2 := mustNewIdentifier(t, "global-domain-2-id", "sticky-global-domain-2", persistence.TaskListTypeDecision)
	tlGlobalActivity3 := mustNewIdentifier(t, "global-domain-3-id", "global-domain-3", persistence.TaskListTypeActivity)
	tlGlobalDecision3 := mustNewIdentifier(t, "global-domain-3-id", "global-domain-3", persistence.TaskListTypeDecision)
	tlGlobalSticky3 := mustNewIdentifier(t, "global-domain-3-id", "sticky-global-domain-3", persistence.TaskListTypeDecision)
	tlLocalDecision1 := mustNewIdentifier(t, "local-domain-1-id", "local-domain-1", persistence.TaskListTypeDecision)
	tlLocalActivity1 := mustNewIdentifier(t, "local-domain-1-id", "local-domain-1", persistence.TaskListTypeActivity)
	tlActiveActiveDecision1 := mustNewIdentifier(t, "active-active-domain-1-id", "active-active-domain-1", persistence.TaskListTypeDecision)
	tlActiveActiveActivity1 := mustNewIdentifier(t, "active-active-domain-1-id", "active-active-domain-1", persistence.TaskListTypeActivity)

	newNormalManager := func(id *tasklist.Identifier) *tasklist.MockManager {
		mgr := newMockManagerWithTaskListID(mockCtrl, id)
		mgr.EXPECT().GetTaskListKind().Return(types.TaskListKindNormal).AnyTimes()
		mgr.EXPECT().DescribeTaskList(gomock.Any()).Return(&types.DescribeTaskListResponse{}).AnyTimes()
		return mgr
	}
	newStickyManager := func(id *tasklist.Identifier) *tasklist.MockManager {
		mgr := newMockManagerWithTaskListID(mockCtrl, id)
		mgr.EXPECT().GetTaskListKind().Return(types.TaskListKindSticky).AnyTimes()
		mgr.EXPECT().DescribeTaskList(gomock.Any()).Return(&types.DescribeTaskListResponse{}).AnyTimes()
		return mgr
	}

	mockGlobalDecision1 := newNormalManager(tlGlobalDecision1)
	mockGlobalActivity1 := newNormalManager(tlGlobalActivity1)
	mockGlobalDecision2 := newNormalManager(tlGlobalDecision2)
	mockGlobalActivity2 := newNormalManager(tlGlobalActivity2)
	mockGlobalSticky2 := newStickyManager(tlGlobalSticky2)
	mockGlobalDecision3 := newNormalManager(tlGlobalDecision3)
	mockGlobalActivity3 := newNormalManager(tlGlobalActivity3)
	mockGlobalSticky3 := newStickyManager(tlGlobalSticky3)
	mockLocalDecision1 := newNormalManager(tlLocalDecision1)
	mockLocalActivity1 := newNormalManager(tlLocalActivity1)
	mockActiveActiveDecision1 := newNormalManager(tlActiveActiveDecision1)
	mockActiveActiveActivity1 := newNormalManager(tlActiveActiveActivity1)

	mockExecutor := executorclient.NewMockExecutor[tasklist.ShardProcessor](mockCtrl)
	mockExecutor.EXPECT().GetShardProcess(gomock.Any(), gomock.Any()).Return(tasklist.NewMockShardProcessor(mockCtrl), nil).AnyTimes()

	engine := &matchingEngineImpl{
		domainCache:                 mockDomainCache,
		failoverNotificationVersion: 1,
		config:                      defaultTestConfig(),
		logger:                      log.NewNoop(),
		taskListRegistry:            tasklist.NewTaskListRegistry(metrics.NewNoopMetricsClient(), commonConfig.DefaultNumMatchingShards),
		executor:                    mockExecutor,
		metricsClient:               metrics.NewNoopMetricsClient(),
		taskListDifferentiator:      newTestTaskListDifferentiator(false, false),
	}
	engine.taskListRegistry.Register(*tlGlobalDecision1, mockGlobalDecision1)
	engine.taskListRegistry.Register(*tlGlobalActivity1, mockGlobalActivity1)
	engine.taskListRegistry.Register(*tlGlobalDecision2, mockGlobalDecision2)
	engine.taskListRegistry.Register(*tlGlobalActivity2, mockGlobalActivity2)
	engine.taskListRegistry.Register(*tlGlobalSticky2, mockGlobalSticky2)
	engine.taskListRegistry.Register(*tlGlobalDecision3, mockGlobalDecision3)
	engine.taskListRegistry.Register(*tlGlobalActivity3, mockGlobalActivity3)
	engine.taskListRegistry.Register(*tlGlobalSticky3, mockGlobalSticky3)
	engine.taskListRegistry.Register(*tlLocalDecision1, mockLocalDecision1)
	engine.taskListRegistry.Register(*tlLocalActivity1, mockLocalActivity1)
	engine.taskListRegistry.Register(*tlActiveActiveDecision1, mockActiveActiveDecision1)
	engine.taskListRegistry.Register(*tlActiveActiveActivity1, mockActiveActiveActivity1)

	// Eligible for failover handling is defined by isDomainEligibleToDisconnectPollers.
	mockGlobalDecision1.EXPECT().ReleaseBlockedPollers().Times(0)       // global-domain-1 has failover version 0 (<= current 1), so not eligible.
	mockGlobalActivity1.EXPECT().ReleaseBlockedPollers().Times(0)       // global-domain-1 has failover version 0 (<= current 1), so not eligible.
	mockGlobalDecision2.EXPECT().ReleaseBlockedPollers().Times(1)       // global-domain-2 is global, non-active-active, and version 4 > 1.
	mockGlobalActivity2.EXPECT().ReleaseBlockedPollers().Times(1)       // global-domain-2 is global, non-active-active, and version 4 > 1.
	mockGlobalSticky2.EXPECT().ReleaseBlockedPollers().Times(1)         // sticky task list under eligible global-domain-2.
	mockGlobalDecision3.EXPECT().ReleaseBlockedPollers().Times(1)       // global-domain-3 is eligible.
	mockGlobalActivity3.EXPECT().ReleaseBlockedPollers().Times(1)       // global-domain-3 is eligible.
	mockGlobalSticky3.EXPECT().ReleaseBlockedPollers().Times(1)         // sticky task list under eligible global-domain-3.
	mockLocalDecision1.EXPECT().ReleaseBlockedPollers().Times(0)        // local domains are not eligible.
	mockLocalActivity1.EXPECT().ReleaseBlockedPollers().Times(0)        // local domains are not eligible.
	mockActiveActiveDecision1.EXPECT().ReleaseBlockedPollers().Times(0) // active-active domains are not eligible.
	mockActiveActiveActivity1.EXPECT().ReleaseBlockedPollers().Times(0) // active-active domains are not eligible.

	domains := []*cache.DomainCacheEntry{
		cache.NewDomainCacheEntryForTest(
			&persistence.DomainInfo{Name: "global-domain-1", ID: "global-domain-1-id"},
			nil,
			true,
			&persistence.DomainReplicationConfig{ActiveClusterName: clusters[0], Clusters: []*persistence.ClusterReplicationConfig{{ClusterName: "cluster0"}, {ClusterName: "cluster1"}}},
			0,
			nil,
			0,
			0,
			6,
		),
		cache.NewDomainCacheEntryForTest(
			&persistence.DomainInfo{Name: "global-domain-2", ID: "global-domain-2-id"},
			nil,
			true,
			&persistence.DomainReplicationConfig{ActiveClusterName: clusters[1], Clusters: []*persistence.ClusterReplicationConfig{{ClusterName: "cluster0"}, {ClusterName: "cluster1"}}},
			0,
			nil,
			4,
			0,
			4,
		),
		cache.NewDomainCacheEntryForTest(
			&persistence.DomainInfo{Name: "global-domain-3", ID: "global-domain-3-id"},
			nil,
			true,
			&persistence.DomainReplicationConfig{ActiveClusterName: clusters[1], Clusters: []*persistence.ClusterReplicationConfig{{ClusterName: "cluster0"}, {ClusterName: "cluster1"}}},
			0,
			nil,
			5,
			0,
			5,
		),
		cache.NewDomainCacheEntryForTest(
			&persistence.DomainInfo{Name: "local-domain-1", ID: "local-domain-1-id"},
			nil,
			false,
			nil,
			0,
			nil,
			0,
			0,
			3,
		),
		cache.NewDomainCacheEntryForTest(
			&persistence.DomainInfo{Name: "active-active-domain-1", ID: "active-active-domain-1-id"},
			nil,
			true,
			&persistence.DomainReplicationConfig{ActiveClusters: &types.ActiveClusters{
				AttributeScopes: map[string]types.ClusterAttributeScope{
					"region": {
						ClusterAttributes: map[string]types.ActiveClusterInfo{
							"us-west": {
								ActiveClusterName: "cluster0",
								FailoverVersion:   1,
							},
						},
					},
				},
			}},
			0,
			nil,
			0,
			0,
			2,
		),
	}

	engine.domainChangeCallback(domains)

	assert.Equal(t, int64(5), engine.failoverNotificationVersion, "5 is the highest failover notification version in the fixtures (global-domain-3)")
}

func Test_registerDomainFailoverCallback(t *testing.T) {
	ctrl := gomock.NewController(t)

	mockDomainCache := cache.NewMockDomainCache(ctrl)

	// Capture the registered catchUpFn
	var registeredCatchUpFn func(cache.DomainCache, cache.PrepareCallbackFn, cache.CallbackFn)
	mockDomainCache.EXPECT().RegisterDomainChangeCallback(
		service.Matching, // id of the callback
		gomock.Any(),     // catchUpFn
		gomock.Any(),     // lockTaskProcessingForDomainUpdate
		gomock.Any(),     // domainChangeCB
	).Do(func(_ string, catchUpFn, _, _ interface{}) {
		if fn, ok := catchUpFn.(cache.CatchUpFn); ok {
			registeredCatchUpFn = fn
		} else {
			t.Fatalf("Failed to convert catchUpFn to cache.CatchUpFn: got type %T", catchUpFn)
		}
	}).Times(1)

	engine := &matchingEngineImpl{
		domainCache:                 mockDomainCache,
		failoverNotificationVersion: 0,
		config:                      defaultTestConfig(),
		logger:                      log.NewNoop(),
		taskListRegistry:            tasklist.NewTaskListRegistry(metrics.NewNoopMetricsClient(), commonConfig.DefaultNumMatchingShards),
		metricsClient:               metrics.NewNoopMetricsClient(),
	}

	engine.registerDomainFailoverCallback()

	t.Run("catchUpFn - No failoverNotificationVersion updates", func(t *testing.T) {
		mockDomainCache.EXPECT().GetAllDomain().Return(map[string]*cache.DomainCacheEntry{
			"uuid-domain1": cache.NewDomainCacheEntryForTest(
				&persistence.DomainInfo{ID: "uuid-domain1", Name: "domain1"},
				nil,
				true,
				&persistence.DomainReplicationConfig{ActiveClusterName: "A"},
				0,
				nil,
				0,
				0,
				1,
			),
			"uuid-domain2": cache.NewDomainCacheEntryForTest(
				&persistence.DomainInfo{ID: "uuid-domain2", Name: "domain2"},
				nil,
				true,
				&persistence.DomainReplicationConfig{ActiveClusterName: "A"},
				0,
				nil,
				0,
				0,
				4,
			),
		})

		prepareCalled := false
		callbackCalled := false
		prepare := func() { prepareCalled = true }
		callback := func([]*cache.DomainCacheEntry) { callbackCalled = true }

		if registeredCatchUpFn != nil {
			registeredCatchUpFn(mockDomainCache, prepare, callback)
			assert.False(t, prepareCalled, "prepareCallback should not be called")
			assert.False(t, callbackCalled, "callback should not be called")
		} else {
			assert.Fail(t, "catchUpFn was not registered")
		}

		assert.Equal(t, int64(0), engine.failoverNotificationVersion)
	})

	t.Run("catchUpFn - No failoverNotificationVersion updates", func(t *testing.T) {
		mockDomainCache.EXPECT().GetAllDomain().Return(map[string]*cache.DomainCacheEntry{
			"uuid-domain1": cache.NewDomainCacheEntryForTest(
				&persistence.DomainInfo{ID: "uuid-domain1", Name: "domain1"},
				nil,
				true,
				&persistence.DomainReplicationConfig{ActiveClusterName: "A"},
				0,
				nil,
				3,
				0,
				3,
			),
			"uuid-domain2": cache.NewDomainCacheEntryForTest(
				&persistence.DomainInfo{ID: "uuid-domain2", Name: "domain2"},
				nil,
				true,
				&persistence.DomainReplicationConfig{ActiveClusterName: "A"},
				0,
				nil,
				2,
				0,
				4,
			),
		})

		prepareCalled := false
		callbackCalled := false
		prepare := func() { prepareCalled = true }
		callback := func([]*cache.DomainCacheEntry) { callbackCalled = true }

		if registeredCatchUpFn != nil {
			registeredCatchUpFn(mockDomainCache, prepare, callback)
			assert.False(t, prepareCalled, "prepareCallback should not be called")
			assert.False(t, callbackCalled, "callback should not be called")
		} else {
			assert.Fail(t, "catchUpFn was not registered")
		}

		assert.Equal(t, int64(3), engine.failoverNotificationVersion)
	})

}

func TestRefreshWorkflowTasks(t *testing.T) {
	testCases := []struct {
		name              string
		ctx               context.Context
		domainID          string
		workflowExecution *types.WorkflowExecution
		mockSetup         func(*history.MockClient)
		wantErr           bool
		assertErr         func(*testing.T, error)
	}{
		{
			name:     "success",
			ctx:      context.Background(),
			domainID: "test-domain-id",
			workflowExecution: &types.WorkflowExecution{
				WorkflowID: "test-workflow-id",
				RunID:      "test-run-id",
			},
			mockSetup: func(mockHistoryService *history.MockClient) {
				mockHistoryService.EXPECT().RefreshWorkflowTasks(
					gomock.Any(),
					&types.HistoryRefreshWorkflowTasksRequest{
						DomainUIID: "test-domain-id",
						Request: &types.RefreshWorkflowTasksRequest{
							Execution: &types.WorkflowExecution{
								WorkflowID: "test-workflow-id",
								RunID:      "test-run-id",
							},
						},
					},
				).Return(nil)
			},
			wantErr: false,
		},
		{
			name:     "entity not exists error - returns nil",
			ctx:      context.Background(),
			domainID: "test-domain-id",
			workflowExecution: &types.WorkflowExecution{
				WorkflowID: "test-workflow-id",
				RunID:      "test-run-id",
			},
			mockSetup: func(mockHistoryService *history.MockClient) {
				mockHistoryService.EXPECT().RefreshWorkflowTasks(
					gomock.Any(),
					gomock.Any(),
				).Return(&types.EntityNotExistsError{Message: "workflow not found"})
			},
			wantErr: false,
		},
		{
			name:     "internal service error",
			ctx:      context.Background(),
			domainID: "test-domain-id",
			workflowExecution: &types.WorkflowExecution{
				WorkflowID: "test-workflow-id",
				RunID:      "test-run-id",
			},
			mockSetup: func(mockHistoryService *history.MockClient) {
				mockHistoryService.EXPECT().RefreshWorkflowTasks(
					gomock.Any(),
					gomock.Any(),
				).Return(&types.InternalServiceError{Message: "internal error"})
			},
			wantErr: true,
			assertErr: func(t *testing.T, err error) {
				var serviceErr *types.InternalServiceError
				assert.ErrorAs(t, err, &serviceErr)
				assert.Equal(t, "internal error", serviceErr.Message)
			},
		},
		{
			name:     "generic error propagated",
			ctx:      context.Background(),
			domainID: "test-domain-id",
			workflowExecution: &types.WorkflowExecution{
				WorkflowID: "test-workflow-id",
				RunID:      "test-run-id",
			},
			mockSetup: func(mockHistoryService *history.MockClient) {
				mockHistoryService.EXPECT().RefreshWorkflowTasks(
					gomock.Any(),
					gomock.Any(),
				).Return(errors.New("some error"))
			},
			wantErr: true,
			assertErr: func(t *testing.T, err error) {
				assert.Equal(t, "some error", err.Error())
			},
		},
		{
			name:     "workflow execution already completed error",
			ctx:      context.Background(),
			domainID: "test-domain-id",
			workflowExecution: &types.WorkflowExecution{
				WorkflowID: "test-workflow-id",
				RunID:      "test-run-id",
			},
			mockSetup: func(mockHistoryService *history.MockClient) {
				mockHistoryService.EXPECT().RefreshWorkflowTasks(
					gomock.Any(),
					gomock.Any(),
				).Return(&types.WorkflowExecutionAlreadyCompletedError{Message: "workflow already completed"})
			},
			wantErr: true,
			assertErr: func(t *testing.T, err error) {
				var completedErr *types.WorkflowExecutionAlreadyCompletedError
				assert.ErrorAs(t, err, &completedErr)
				assert.Equal(t, "workflow already completed", completedErr.Message)
			},
		},
		{
			name:     "context canceled",
			ctx:      func() context.Context { ctx, cancel := context.WithCancel(context.Background()); cancel(); return ctx }(),
			domainID: "test-domain-id",
			workflowExecution: &types.WorkflowExecution{
				WorkflowID: "test-workflow-id",
				RunID:      "test-run-id",
			},
			mockSetup: func(mockHistoryService *history.MockClient) {
				mockHistoryService.EXPECT().RefreshWorkflowTasks(
					gomock.Any(),
					gomock.Any(),
				).Return(context.Canceled)
			},
			wantErr: true,
			assertErr: func(t *testing.T, err error) {
				assert.Equal(t, context.Canceled, err)
			},
		},
		{
			name:     "empty domain id",
			ctx:      context.Background(),
			domainID: "",
			workflowExecution: &types.WorkflowExecution{
				WorkflowID: "test-workflow-id",
				RunID:      "test-run-id",
			},
			mockSetup: func(mockHistoryService *history.MockClient) {
				mockHistoryService.EXPECT().RefreshWorkflowTasks(
					gomock.Any(),
					&types.HistoryRefreshWorkflowTasksRequest{
						DomainUIID: "",
						Request: &types.RefreshWorkflowTasksRequest{
							Execution: &types.WorkflowExecution{
								WorkflowID: "test-workflow-id",
								RunID:      "test-run-id",
							},
						},
					},
				).Return(nil)
			},
			wantErr: false,
		},
		{
			name:              "nil workflow execution",
			ctx:               context.Background(),
			domainID:          "test-domain-id",
			workflowExecution: nil,
			mockSetup: func(mockHistoryService *history.MockClient) {
				mockHistoryService.EXPECT().RefreshWorkflowTasks(
					gomock.Any(),
					&types.HistoryRefreshWorkflowTasksRequest{
						DomainUIID: "test-domain-id",
						Request: &types.RefreshWorkflowTasksRequest{
							Execution: nil,
						},
					},
				).Return(nil)
			},
			wantErr: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			mockHistoryService := history.NewMockClient(mockCtrl)
			tc.mockSetup(mockHistoryService)

			engine := &matchingEngineImpl{
				historyService: mockHistoryService,
			}

			err := engine.refreshWorkflowTasks(tc.ctx, tc.domainID, tc.workflowExecution)

			if tc.wantErr {
				require.Error(t, err)
				if tc.assertErr != nil {
					tc.assertErr(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestSetupExecutorWithEmptyConfig(t *testing.T) {
	// When no shard-distributor namespaces are configured, setupExecutor must
	// succeed and install a no-op executor so the matching service falls back
	// to local hash-ring assignment.
	registry := tasklist.NewTaskListRegistry(metrics.NewNoopMetricsClient(), commonConfig.DefaultNumMatchingShards)
	engine := &matchingEngineImpl{
		taskListRegistry:               registry,
		logger:                         log.NewNoop(),
		timeSource:                     clock.NewRealTimeSource(),
		ShardDistributorMatchingConfig: clientcommon.Config{}, // empty – no namespaces
		config:                         &config.Config{},
	}

	// Must not panic or fatal; executor must be set afterward.
	engine.setupExecutor(nil)

	require.NotNil(t, engine.executor)
	require.NotNil(t, engine.taskListsFactory)

	// The no-op executor owns no shards, so any lookup falls back to local
	// hash-ring ownership by returning ErrShardProcessNotFound.
	_, err := engine.executor.GetShardProcess(context.Background(), "any-shard")
	assert.ErrorIs(t, err, executorclient.ErrShardProcessNotFound)
}

const (
	testSemaphoreDomainID = "domain-id-1"
	testSemaphoreName     = "sem-1"
)

var (
	testSelfHost  = membership.NewHostInfo("self:1234")
	testOtherHost = membership.NewHostInfo("other:1234")
	// built through the encoder rather than written out, so it is canonical the same way a real owner id is
	testSemaphoreOwnerID = commonsemaphore.Owner{WorkflowID: "wf-1", RunID: "run-1", HoldID: 7}.String()
)

// newSemaphoreMetadata returns the test semaphore's metadata, readable any number of times.
func newSemaphoreMetadata(t *testing.T) persistence.SemaphoreMetadataManager {
	t.Helper()
	md := persistence.NewMockSemaphoreMetadataManager(gomock.NewController(t))
	md.EXPECT().GetSemaphore(gomock.Any(), &persistence.GetSemaphoreRequest{
		DomainID:      testSemaphoreDomainID,
		SemaphoreName: testSemaphoreName,
	}).AnyTimes().Return(&persistence.GetSemaphoreResponse{Semaphore: &persistence.SemaphoreMetadata{
		DomainID:      testSemaphoreDomainID,
		SemaphoreName: testSemaphoreName,
		Size:          6,
		BucketSize:    2,
	}}, nil)
	return md
}

// newSemaphoreTasks returns a task store that accepts every claim, ack level save and delete of
// finished tasks.
func newSemaphoreTasks(t *testing.T) persistence.SemaphoreTaskManager {
	t.Helper()
	tasks := persistence.NewMockSemaphoreTaskManager(gomock.NewController(t))
	tasks.EXPECT().ClaimSemaphoreTaskBucket(gomock.Any(), gomock.Any()).AnyTimes().
		Return(&persistence.ClaimSemaphoreTaskBucketResponse{RangeID: 1}, nil)
	expectAckLevelSavesAndDeletes(tasks)
	return tasks
}

// expectAckLevelSavesAndDeletes accepts any number of ack level saves and deletes of finished
// tasks.
func expectAckLevelSavesAndDeletes(tasks *persistence.MockSemaphoreTaskManager) {
	tasks.EXPECT().UpdateSemaphoreTaskBucketState(gomock.Any(), gomock.Any()).AnyTimes().
		Return(&persistence.UpdateSemaphoreTaskBucketStateResponse{}, nil)
	tasks.EXPECT().RangeCompleteSemaphoreTasks(gomock.Any(), gomock.Any()).AnyTimes().
		Return(&persistence.RangeCompleteSemaphoreTasksResponse{}, nil)
}

// mustNewSemaphoreIdentifier returns the id of one bucket of the test semaphore.
func mustNewSemaphoreIdentifier(t *testing.T, bucket int) semaphore.Identifier {
	t.Helper()
	id, err := semaphore.NewIdentifier(testSemaphoreDomainID, testSemaphoreName, bucket)
	require.NoError(t, err)
	return id
}

// newEngineWithSemaphores returns an engine with semaphores enabled and every bucket owned by bucketOwner, plus its mock token store.
func newEngineWithSemaphores(t *testing.T, bucketOwner membership.HostInfo) (*matchingEngineImpl, *persistence.MockSemaphoreTokenManager) {
	t.Helper()
	ctrl := gomock.NewController(t)

	domainCache := cache.NewMockDomainCache(ctrl)
	domainCache.EXPECT().GetDomainName(testSemaphoreDomainID).Return(testDomain, nil).AnyTimes()

	resolver := membership.NewMockResolver(ctrl)
	resolver.EXPECT().WhoAmI().Return(testSelfHost, nil).AnyTimes()
	resolver.EXPECT().Lookup(service.Matching, gomock.Any()).Return(bucketOwner, nil).AnyTimes()

	tokens := persistence.NewMockSemaphoreTokenManager(ctrl)

	engine := &matchingEngineImpl{
		semaphoreRegistry:        semaphore.NewSemaphoreRegistry(),
		semaphoreTokenManager:    tokens,
		semaphoreMetadataManager: newSemaphoreMetadata(t),
		semaphoreTaskManager:     newSemaphoreTasks(t),
		historyService:           history.NewMockClient(ctrl),
		domainCache:              domainCache,
		membershipResolver:       resolver,
		taskListRouter:           newTestTaskListRouter(resolver),
		metricsClient:            metrics.NewNoopMetricsClient(),
		logger:                   log.NewNoop(),
		// A clock that only moves when a test moves it, so no bucket is evicted mid-test.
		timeSource: clock.NewMockedTimeSource(),
		config: &config.Config{
			EnableDistributedSemaphore:     func(string) bool { return true },
			SemaphoreIdleTime:              func(string) time.Duration { return time.Minute },
			SemaphoreUpdateAckInterval:     func(string) time.Duration { return time.Minute },
			RecordSemaphoreAcquiredTimeout: func(string) time.Duration { return time.Second },
		},
	}

	// Every loaded bucket runs an idle clock, so unload whatever the test left behind.
	t.Cleanup(func() {
		for _, mgr := range engine.semaphoreRegistry.AllManagers() {
			mgr.Stop()
		}
	})
	return engine, tokens
}

// newUnstartedSemaphoreManager returns a bucket manager that has not been started.
func newUnstartedSemaphoreManager(t *testing.T, id semaphore.Identifier, tokens persistence.SemaphoreTokenManager) semaphore.Manager {
	t.Helper()
	mgr, err := semaphore.NewManager(semaphore.ManagerParams{
		ID:             id,
		Tokens:         tokens,
		Metadata:       newSemaphoreMetadata(t),
		Tasks:          newSemaphoreTasks(t),
		HistoryService: history.NewMockClient(gomock.NewController(t)),
		Logger:         log.NewNoop(),
		Cfg: &config.Config{
			SemaphoreIdleTime:              func(string) time.Duration { return time.Minute },
			SemaphoreUpdateAckInterval:     func(string) time.Duration { return time.Minute },
			RecordSemaphoreAcquiredTimeout: func(string) time.Duration { return time.Second },
		},
		DomainName: testDomain,
		OnStopFn:   func(semaphore.Manager) {},
		TimeSource: clock.NewMockedTimeSource(),
	})
	require.NoError(t, err)
	t.Cleanup(mgr.Stop)
	return mgr
}

// registerSemaphoreManager puts mgr in the engine's registry the way a request does.
func registerSemaphoreManager(t *testing.T, e *matchingEngineImpl, mgr semaphore.Manager) {
	t.Helper()
	got, err := e.semaphoreRegistry.GetOrCreate(mgr.Identifier(), func() (semaphore.Manager, error) {
		return mgr, nil
	})
	require.NoError(t, err)
	require.Same(t, mgr, got, "the bucket was already held by another manager")
}

// expectBucketLoad expects exactly one bucket load, returning rows. With no rows, every token is free.
func expectBucketLoad(m *persistence.MockSemaphoreTokenManager, rows ...*persistence.SemaphoreOwnership) {
	m.EXPECT().ScanSemaphoreBucket(gomock.Any(), gomock.Any()).Times(1).
		Return(&persistence.ScanSemaphoreBucketResponse{Ownerships: rows}, nil)
}

// newAcquireSemaphoreRequest returns a request for bucket 0 of the test semaphore.
func newAcquireSemaphoreRequest(ownerID string) *types.AcquireSemaphoreRequest {
	return &types.AcquireSemaphoreRequest{
		DomainUUID:    testSemaphoreDomainID,
		SemaphoreName: testSemaphoreName,
		OwnerID:       ownerID,
	}
}

func TestGetOrCreateSemaphoreManager(t *testing.T) {
	t.Run("registered manager never started: next request starts it", func(t *testing.T) {
		// A request that panics after registering leaves the manager unstarted, and only the next request can start it.
		e, m := newEngineWithSemaphores(t, testSelfHost)
		id := mustNewSemaphoreIdentifier(t, 0)
		// fails if the request does not start the manager
		expectBucketLoad(m)

		unstarted := newUnstartedSemaphoreManager(t, id, m)
		registerSemaphoreManager(t, e, unstarted)

		got, err := e.getOrCreateSemaphoreManager(id)
		require.NoError(t, err)
		assert.Same(t, unstarted, got, "the registered manager is the one that gets started")
	})

	t.Run("bucket owned by another host: error names the owner, nothing loaded", func(t *testing.T) {
		e, m := newEngineWithSemaphores(t, testOtherHost)
		m.EXPECT().ScanSemaphoreBucket(gomock.Any(), gomock.Any()).Times(0)

		mgr, err := e.getOrCreateSemaphoreManager(mustNewSemaphoreIdentifier(t, 0))
		assert.Nil(t, mgr)

		var notOwned *commonerrors.SemaphoreNotOwnedByHostError
		require.ErrorAs(t, err, &notOwned)
		assert.Equal(t, testOtherHost.Identity(), notOwned.OwnedByIdentity)
		assert.Equal(t, testSelfHost.Identity(), notOwned.MyIdentity)
		assert.Empty(t, e.semaphoreRegistry.AllManagers(), "a bucket owned elsewhere must not be loaded here")
	})

	t.Run("engine shutting down: error names no owner, nothing loaded", func(t *testing.T) {
		// No new buckets: loading one now would scan a partition this host is about to stop
		// serving.
		e, m := newEngineWithSemaphores(t, testSelfHost)
		m.EXPECT().ScanSemaphoreBucket(gomock.Any(), gomock.Any()).Times(0)
		e.shutdown = make(chan struct{})
		close(e.shutdown)

		mgr, err := e.getOrCreateSemaphoreManager(mustNewSemaphoreIdentifier(t, 0))
		assert.Nil(t, mgr)

		var notOwned *commonerrors.SemaphoreNotOwnedByHostError
		require.ErrorAs(t, err, &notOwned)
		assert.Equal(t, "not known", notOwned.OwnedByIdentity, "the next owner is not settled yet")
	})

	t.Run("load fails: manager not left registered, next request retries", func(t *testing.T) {
		// A failed load stops the manager, and Stop unregisters it. A stopped manager left in the
		// registry would answer ErrNotReady to every later request until the host restarted.
		e, m := newEngineWithSemaphores(t, testSelfHost)
		id := mustNewSemaphoreIdentifier(t, 0)

		scanErr := errors.New("cassandra unavailable")
		m.EXPECT().ScanSemaphoreBucket(gomock.Any(), gomock.Any()).Times(1).Return(nil, scanErr)

		mgr, err := e.getOrCreateSemaphoreManager(id)
		require.ErrorIs(t, err, scanErr)
		assert.Nil(t, mgr)
		assert.Empty(t, e.semaphoreRegistry.AllManagers(), "a manager that cannot start must not stay registered")

		// So the next request builds a new manager and loads again.
		expectBucketLoad(m)
		retry, err := e.getOrCreateSemaphoreManager(id)
		require.NoError(t, err)
		assert.NotNil(t, retry)
	})

	t.Run("domain lookup fails: its error is returned", func(t *testing.T) {
		// The failure comes back as itself. The name is only needed to read the flag, so
		// failing to resolve it says nothing about the bucket.
		ctrl := gomock.NewController(t)
		domainCache := cache.NewMockDomainCache(ctrl)
		lookupErr := errors.New("domain not found")
		domainCache.EXPECT().GetDomainName(gomock.Any()).Return("", lookupErr)

		e := &matchingEngineImpl{
			semaphoreRegistry: semaphore.NewSemaphoreRegistry(),
			domainCache:       domainCache,
			metricsClient:     metrics.NewNoopMetricsClient(),
			logger:            log.NewNoop(),
			config:            &config.Config{},
		}

		_, err := e.getOrCreateSemaphoreManager(mustNewSemaphoreIdentifier(t, 0))
		assert.ErrorIs(t, err, lookupErr)
	})
}

func TestUnloadSemaphoreManager(t *testing.T) {
	// Unloading takes a manager out of the registry and stops it, so the next request builds a
	// fresh one instead of finding the retired manager.
	e, m := newEngineWithSemaphores(t, testSelfHost)
	expectBucketLoad(m)
	id := mustNewSemaphoreIdentifier(t, 0)

	mgr, err := e.getOrCreateSemaphoreManager(id)
	require.NoError(t, err)

	e.unloadSemaphoreManager(mgr)
	assert.Empty(t, e.semaphoreRegistry.AllManagers())

	_, err = mgr.Acquire(context.Background(), "owner-1", nil)
	assert.ErrorIs(t, err, semaphore.ErrNotReady, "an unloaded manager must stop serving")

	expectBucketLoad(m)
	fresh, err := e.getOrCreateSemaphoreManager(id)
	require.NoError(t, err)
	assert.NotSame(t, mgr, fresh)
}

func TestStopSemaphoreManagers(t *testing.T) {
	// Shutdown reaches every bucket, not just the task lists beside them. A manager left running
	// holds its slice of the partition and keeps answering after the host has given up its work.
	e, m := newEngineWithSemaphores(t, testSelfHost)
	m.EXPECT().ScanSemaphoreBucket(gomock.Any(), gomock.Any()).AnyTimes().
		Return(&persistence.ScanSemaphoreBucketResponse{}, nil)
	e.domainCache.(*cache.MockDomainCache).EXPECT().UnregisterDomainChangeCallback(service.Matching)
	e.shutdown = make(chan struct{})
	e.shutdownCompletion = &sync.WaitGroup{}
	e.taskListRegistry = tasklist.NewTaskListRegistry(metrics.NewNoopMetricsClient(), commonConfig.DefaultNumMatchingShards)
	e.executor = executorclient.NewNoopExecutor[tasklist.ShardProcessor]()

	managers := make([]semaphore.Manager, 0, 3)
	for i := range 3 {
		mgr, err := e.getOrCreateSemaphoreManager(mustNewSemaphoreIdentifier(t, i))
		require.NoError(t, err)
		managers = append(managers, mgr)
	}

	e.Stop()

	// Refusing to serve is the only thing Stop is observable through.
	for i, mgr := range managers {
		_, err := mgr.Acquire(context.Background(), "owner-1", nil)
		assert.ErrorIs(t, err, semaphore.ErrNotReady, "manager %d was left running", i)
	}
}

func TestAcquireSemaphore(t *testing.T) {
	deadline := time.Unix(1767258000, 0)
	testCases := []struct {
		name               string
		req                *types.AcquireSemaphoreRequest
		bucketLoaded       bool
		semaphoresDisabled bool
		mockSetup          func(*persistence.MockSemaphoreTokenManager)
		tasksSetup         func(*testing.T, *persistence.MockSemaphoreTaskManager)
		wantErr            bool
		assertErr          func(*testing.T, error)
		want               *types.AcquireSemaphoreResponse
	}{
		{
			name: "success - one token is free, acquired",
			req:  newAcquireSemaphoreRequest(testSemaphoreOwnerID),
			mockSetup: func(m *persistence.MockSemaphoreTokenManager) {
				// Bucket 0 owns tokens 1 and 2, and another owner holds token 2.
				expectBucketLoad(m, []*persistence.SemaphoreOwnership{
					{RowType: persistence.SemaphoreRowTypeToken, TokenID: 1},
					{RowType: persistence.SemaphoreRowTypeToken, TokenID: 2, Holder: "owner-2"},
					{RowType: persistence.SemaphoreRowTypeOwner, OwnerID: "owner-2", HeldToken: 2},
				}...)
				m.EXPECT().GrantSemaphoreToken(gomock.Any(), gomock.Any()).Times(1).Return(
					&persistence.GrantSemaphoreTokenResponse{Outcome: persistence.SemaphoreGrantApplied}, nil)
			},
			want: &types.AcquireSemaphoreResponse{Outcome: types.SemaphoreAcquireOutcomeAcquired, TokenID: 1},
		},
		{
			name: "success - bucket is full, queued with the deadline",
			req: func() *types.AcquireSemaphoreRequest {
				req := newAcquireSemaphoreRequest(testSemaphoreOwnerID)
				req.AcquireDeadline = &deadline
				return req
			}(),
			mockSetup: func(m *persistence.MockSemaphoreTokenManager) {
				// Bucket 0 owns tokens 1 and 2, and other owners hold both.
				expectBucketLoad(m, []*persistence.SemaphoreOwnership{
					{RowType: persistence.SemaphoreRowTypeToken, TokenID: 1, Holder: "owner-1"},
					{RowType: persistence.SemaphoreRowTypeOwner, OwnerID: "owner-1", HeldToken: 1},
					{RowType: persistence.SemaphoreRowTypeToken, TokenID: 2, Holder: "owner-2"},
					{RowType: persistence.SemaphoreRowTypeOwner, OwnerID: "owner-2", HeldToken: 2},
				}...)
			},
			tasksSetup: func(t *testing.T, tasks *persistence.MockSemaphoreTaskManager) {
				tasks.EXPECT().CreateSemaphoreTasks(gomock.Any(), gomock.Any()).Times(1).DoAndReturn(
					func(_ context.Context, req *persistence.CreateSemaphoreTasksRequest) (*persistence.CreateSemaphoreTasksResponse, error) {
						require.Len(t, req.Tasks, 1)
						assert.Equal(t, "wf-1", req.Tasks[0].WorkflowID)
						assert.Equal(t, "run-1", req.Tasks[0].RunID)
						assert.Equal(t, int64(7), req.Tasks[0].HoldID)
						assert.Equal(t, &deadline, req.Tasks[0].AcquireDeadline)
						return &persistence.CreateSemaphoreTasksResponse{}, nil
					})
				tasks.EXPECT().GetSemaphoreTasks(gomock.Any(), gomock.Any()).AnyTimes().
					Return(&persistence.GetSemaphoreTasksResponse{}, nil)
			},
			want: &types.AcquireSemaphoreResponse{Outcome: types.SemaphoreAcquireOutcomeQueued},
		},
		{
			name:               "failure - semaphores disabled for the domain, no store call",
			req:                newAcquireSemaphoreRequest(testSemaphoreOwnerID),
			semaphoresDisabled: true,
			mockSetup:          func(*persistence.MockSemaphoreTokenManager) {},
			wantErr:            true,
			assertErr:          func(t *testing.T, err error) { assert.ErrorIs(t, err, ErrSemaphoreDisabled) },
		},
		{
			name:               "failure - semaphores disabled after the bucket loaded, no grant",
			req:                newAcquireSemaphoreRequest(testSemaphoreOwnerID),
			bucketLoaded:       true,
			semaphoresDisabled: true,
			mockSetup: func(m *persistence.MockSemaphoreTokenManager) {
				expectBucketLoad(m)
			},
			wantErr:   true,
			assertErr: func(t *testing.T, err error) { assert.ErrorIs(t, err, ErrSemaphoreDisabled) },
		},
		{
			name:      "failure - undecodable owner id, no store call",
			req:       newAcquireSemaphoreRequest("not-an-owner-id"),
			mockSetup: func(*persistence.MockSemaphoreTokenManager) {},
			wantErr:   true,
			assertErr: func(t *testing.T, err error) { assert.IsType(t, &types.BadRequestError{}, err) },
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			e, m := newEngineWithSemaphores(t, testSelfHost)
			tc.mockSetup(m)
			if tc.tasksSetup != nil {
				tasks := persistence.NewMockSemaphoreTaskManager(gomock.NewController(t))
				tasks.EXPECT().ClaimSemaphoreTaskBucket(gomock.Any(), gomock.Any()).
					Return(&persistence.ClaimSemaphoreTaskBucketResponse{RangeID: 1}, nil)
				expectAckLevelSavesAndDeletes(tasks)
				tc.tasksSetup(t, tasks)
				e.semaphoreTaskManager = tasks
			}
			if tc.bucketLoaded {
				_, err := e.getOrCreateSemaphoreManager(mustNewSemaphoreIdentifier(t, 0))
				require.NoError(t, err)
			}
			if tc.semaphoresDisabled {
				e.config.EnableDistributedSemaphore = func(string) bool { return false }
			}

			resp, err := e.AcquireSemaphore(&handlerContext{Context: context.Background()}, tc.req)
			if tc.wantErr {
				require.Error(t, err)
				if tc.assertErr != nil {
					tc.assertErr(t, err)
				}
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, resp)
			}
		})
	}
}

// newReleaseSemaphoreRequest returns a release for bucket 0 of the test semaphore.
func newReleaseSemaphoreRequest(ownerID string) *types.ReleaseSemaphoreRequest {
	return &types.ReleaseSemaphoreRequest{
		DomainUUID:    testSemaphoreDomainID,
		SemaphoreName: testSemaphoreName,
		OwnerID:       ownerID,
	}
}

func TestReleaseSemaphore(t *testing.T) {
	testCases := []struct {
		name               string
		req                *types.ReleaseSemaphoreRequest
		semaphoresDisabled bool
		mockSetup          func(*persistence.MockSemaphoreTokenManager)
		wantErr            bool
		assertErr          func(*testing.T, error)
	}{
		{
			name:               "success - semaphores disabled for the domain, still releases",
			req:                newReleaseSemaphoreRequest(testSemaphoreOwnerID),
			semaphoresDisabled: true,
			mockSetup: func(m *persistence.MockSemaphoreTokenManager) {
				// The owner holds nothing, so the release succeeds.
				expectBucketLoad(m)
				m.EXPECT().GetSemaphoreOwnershipByOwner(gomock.Any(), gomock.Any()).Times(1).Return(
					nil, &types.EntityNotExistsError{Message: "not found"})
			},
		},
		{
			name: "failure - owner row read error is returned",
			req:  newReleaseSemaphoreRequest(testSemaphoreOwnerID),
			mockSetup: func(m *persistence.MockSemaphoreTokenManager) {
				// Every token is free, so no token is cached for the owner and Release reads the owner row.
				expectBucketLoad(m)
				m.EXPECT().GetSemaphoreOwnershipByOwner(gomock.Any(), gomock.Any()).Times(1).Return(nil, assert.AnError)
			},
			wantErr:   true,
			assertErr: func(t *testing.T, err error) { assert.ErrorIs(t, err, assert.AnError) },
		},
		{
			name:      "failure - undecodable owner id, no store call",
			req:       newReleaseSemaphoreRequest("not-an-owner-id"),
			mockSetup: func(*persistence.MockSemaphoreTokenManager) {},
			wantErr:   true,
			assertErr: func(t *testing.T, err error) { assert.IsType(t, &types.BadRequestError{}, err) },
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			e, m := newEngineWithSemaphores(t, testSelfHost)
			if tc.semaphoresDisabled {
				e.config.EnableDistributedSemaphore = func(string) bool { return false }
			}
			tc.mockSetup(m)

			_, err := e.ReleaseSemaphore(&handlerContext{Context: context.Background()}, tc.req)
			if tc.wantErr {
				require.Error(t, err)
				if tc.assertErr != nil {
					tc.assertErr(t, err)
				}
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// newGetSemaphoreTokenByOwnerRequest returns a token lookup for bucket 0 of the test semaphore.
func newGetSemaphoreTokenByOwnerRequest(ownerID string) *types.GetSemaphoreTokenByOwnerRequest {
	return &types.GetSemaphoreTokenByOwnerRequest{
		DomainUUID:    testSemaphoreDomainID,
		SemaphoreName: testSemaphoreName,
		OwnerID:       ownerID,
	}
}

func TestGetSemaphoreTokenByOwner(t *testing.T) {
	notFound := &types.EntityNotExistsError{Message: "not found"}

	testCases := []struct {
		name               string
		req                *types.GetSemaphoreTokenByOwnerRequest
		semaphoresDisabled bool
		mockSetup          func(*persistence.MockSemaphoreTokenManager)
		wantErr            bool
		assertErr          func(*testing.T, error)
		want               *types.GetSemaphoreTokenByOwnerResponse
	}{
		{
			name: "success - returns the owner's token",
			req:  newGetSemaphoreTokenByOwnerRequest(testSemaphoreOwnerID),
			mockSetup: func(m *persistence.MockSemaphoreTokenManager) {
				// Bucket 0 owns tokens 1 and 2, and the owner holds token 2.
				rows := []*persistence.SemaphoreOwnership{
					{RowType: persistence.SemaphoreRowTypeToken, TokenID: 1},
					{RowType: persistence.SemaphoreRowTypeToken, TokenID: 2, Holder: testSemaphoreOwnerID},
					{RowType: persistence.SemaphoreRowTypeOwner, OwnerID: testSemaphoreOwnerID, HeldToken: 2},
				}
				expectBucketLoad(m, rows...)
			},
			want: &types.GetSemaphoreTokenByOwnerResponse{TokenID: 2},
		},
		{
			name: "success - owner holds no token, returns 0",
			req:  newGetSemaphoreTokenByOwnerRequest(testSemaphoreOwnerID),
			mockSetup: func(m *persistence.MockSemaphoreTokenManager) {
				expectBucketLoad(m)
				m.EXPECT().GetSemaphoreOwnershipByOwner(gomock.Any(), gomock.Any()).Times(1).Return(nil, notFound)
			},
			want: &types.GetSemaphoreTokenByOwnerResponse{},
		},
		{
			name:               "success - semaphores disabled for the domain, still answers",
			req:                newGetSemaphoreTokenByOwnerRequest(testSemaphoreOwnerID),
			semaphoresDisabled: true,
			mockSetup: func(m *persistence.MockSemaphoreTokenManager) {
				expectBucketLoad(m)
				m.EXPECT().GetSemaphoreOwnershipByOwner(gomock.Any(), gomock.Any()).Times(1).Return(nil, notFound)
			},
			want: &types.GetSemaphoreTokenByOwnerResponse{},
		},
		{
			name: "failure - owner row read error is returned",
			req:  newGetSemaphoreTokenByOwnerRequest(testSemaphoreOwnerID),
			mockSetup: func(m *persistence.MockSemaphoreTokenManager) {
				// Every token is free, so no token is cached for the owner and it reads the owner row.
				expectBucketLoad(m)
				m.EXPECT().GetSemaphoreOwnershipByOwner(gomock.Any(), gomock.Any()).Times(1).Return(nil, assert.AnError)
			},
			wantErr:   true,
			assertErr: func(t *testing.T, err error) { assert.ErrorIs(t, err, assert.AnError) },
		},
		{
			name:      "failure - undecodable owner id, no store call",
			req:       newGetSemaphoreTokenByOwnerRequest("not-an-owner-id"),
			mockSetup: func(*persistence.MockSemaphoreTokenManager) {},
			wantErr:   true,
			assertErr: func(t *testing.T, err error) { assert.IsType(t, &types.BadRequestError{}, err) },
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			e, m := newEngineWithSemaphores(t, testSelfHost)
			if tc.semaphoresDisabled {
				e.config.EnableDistributedSemaphore = func(string) bool { return false }
			}
			tc.mockSetup(m)

			resp, err := e.GetSemaphoreTokenByOwner(&handlerContext{Context: context.Background()}, tc.req)
			if tc.wantErr {
				require.Error(t, err)
				if tc.assertErr != nil {
					tc.assertErr(t, err)
				}
			} else {
				require.NoError(t, err)
				assert.Equal(t, tc.want, resp)
			}
		})
	}
}

func newTestTaskListDifferentiator(excludeShortLivedTaskLists, shardTaskListsByHash bool) *matching.TaskListDifferentiator {
	return matching.NewTaskListDifferentiator(
		metrics.NewNoopMetricsClient(),
		dynamicproperties.GetBoolPropertyFn(excludeShortLivedTaskLists),
		dynamicproperties.GetBoolPropertyFn(shardTaskListsByHash),
		dynamicproperties.GetBoolPropertyFn(false),
		dynamicproperties.GetIntPropertyFn(100),
		commonConfig.DefaultNumMatchingShards,
	)
}

// newRingOnlyTaskListDifferentiator returns a differentiator that onboards no task list to the shard
// distributor, so the hash ring owns every task list.
func newRingOnlyTaskListDifferentiator() *matching.TaskListDifferentiator {
	return matching.NewTaskListDifferentiator(
		metrics.NewNoopMetricsClient(),
		dynamicproperties.GetBoolPropertyFn(false),
		dynamicproperties.GetBoolPropertyFn(false),
		dynamicproperties.GetBoolPropertyFn(false),
		dynamicproperties.GetIntPropertyFn(0),
		commonConfig.DefaultNumMatchingShards,
	)
}

// newTestTaskListRouter returns a router that looks up every task list on the resolver's hash ring.
func newTestTaskListRouter(resolver membership.Resolver) matching.TaskListRouter {
	return matching.NewTaskListRouter(resolver, newRingOnlyTaskListDifferentiator(), nil, log.NewNoop(), metrics.NoopScope)
}
