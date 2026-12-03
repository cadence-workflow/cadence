// Copyright (c) 2017 Uber Technologies, Inc.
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

package matching

import (
	"context"
	"errors"
	"time"

	"go.uber.org/yarpc"

	"github.com/uber/cadence/common"
	cadence_errors "github.com/uber/cadence/common/errors"
	"github.com/uber/cadence/common/future"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
)

const cancelOutstandingPollTimeout = 10 * time.Second

var _ Client = (*clientImpl)(nil)

type clientImpl struct {
	client       Client
	peerResolver PeerResolver
	loadBalancer LoadBalancer
	provider     PartitionConfigProvider
	pollTracker  PollTracker
	logger       log.Logger
}

// NewClient creates a new history service TChannel client.
// pollTracker is told about every poll in flight.
func NewClient(
	client Client,
	peerResolver PeerResolver,
	lb LoadBalancer,
	provider PartitionConfigProvider,
	pollTracker PollTracker,
	logger log.Logger,
) Client {
	return &clientImpl{
		client:       client,
		peerResolver: peerResolver,
		loadBalancer: lb,
		provider:     provider,
		pollTracker:  pollTracker,
		logger:       logger,
	}
}

func (c *clientImpl) AddActivityTask(
	ctx context.Context,
	request *types.AddActivityTaskRequest,
	opts ...yarpc.CallOption,
) (*types.AddActivityTaskResponse, error) {
	partition := c.loadBalancer.PickWritePartition(
		persistence.TaskListTypeActivity,
		request,
	)
	originalTaskList := request.TaskList
	request.TaskList = &types.TaskList{
		Name: partition,
		Kind: originalTaskList.Kind,
	}
	peer, err := c.peerResolver.FromTaskList(request.GetDomainUUID(), request.TaskList.GetName())
	if err != nil {
		return nil, err
	}
	resp, err := c.client.AddActivityTask(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	if err != nil {
		// ReadOnlyPartitionError indicates the partition is being drained - invalidate cache to force next request to route to root partition
		var readOnlyErr *types.ReadOnlyPartitionError
		if errors.As(err, &readOnlyErr) {
			c.provider.InvalidatePartitionCache(request.GetDomainUUID(), *originalTaskList, persistence.TaskListTypeActivity)
		}
		return nil, err
	}
	request.TaskList = originalTaskList
	c.provider.UpdatePartitionConfig(
		request.GetDomainUUID(),
		*request.TaskList,
		persistence.TaskListTypeActivity,
		resp.PartitionConfig,
	)
	return resp, nil
}

func (c *clientImpl) AddDecisionTask(
	ctx context.Context,
	request *types.AddDecisionTaskRequest,
	opts ...yarpc.CallOption,
) (*types.AddDecisionTaskResponse, error) {
	partition := c.loadBalancer.PickWritePartition(
		persistence.TaskListTypeDecision,
		request,
	)
	originalTaskList := request.TaskList
	request.TaskList = &types.TaskList{
		Name: partition,
		Kind: originalTaskList.Kind,
	}
	peer, err := c.peerResolver.FromTaskList(request.GetDomainUUID(), request.TaskList.GetName())
	if err != nil {
		return nil, err
	}
	resp, err := c.client.AddDecisionTask(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	if err != nil {
		// ReadOnlyPartitionError indicates the partition is being drained - invalidate cache to force next request to route to root partition
		var readOnlyErr *types.ReadOnlyPartitionError
		if errors.As(err, &readOnlyErr) {
			c.provider.InvalidatePartitionCache(request.GetDomainUUID(), *originalTaskList, persistence.TaskListTypeDecision)
		}
		return nil, err
	}
	request.TaskList = originalTaskList
	c.provider.UpdatePartitionConfig(
		request.GetDomainUUID(),
		*request.TaskList,
		persistence.TaskListTypeDecision,
		resp.PartitionConfig,
	)
	return resp, nil
}

func (c *clientImpl) PollForActivityTask(
	ctx context.Context,
	request *types.MatchingPollForActivityTaskRequest,
	opts ...yarpc.CallOption,
) (*types.MatchingPollForActivityTaskResponse, error) {
	partition := c.loadBalancer.PickReadPartition(
		persistence.TaskListTypeActivity,
		request,
		request.GetIsolationGroup(),
	)
	cancelRequest := &types.CancelOutstandingPollRequest{
		DomainUUID:   request.GetDomainUUID(),
		TaskListType: common.Int32Ptr(persistence.TaskListTypeActivity),
		TaskList:     &types.TaskList{Name: partition, Kind: request.PollRequest.TaskList.Kind},
		PollerID:     request.GetPollerID(),
	}
	done := c.pollTracker.PollStarted(cancelRequest)
	defer done()
	peer, err := c.peerResolver.FromTaskList(request.GetDomainUUID(), partition)
	if err != nil {
		return nil, err
	}
	originalTaskList := request.PollRequest.TaskList
	request.PollRequest.TaskList = &types.TaskList{
		Name: partition,
		Kind: originalTaskList.Kind,
	}
	resp, err := c.client.PollForActivityTask(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	request.PollRequest.TaskList = originalTaskList
	if err != nil {
		if isCallerGone(ctx) {
			c.cancelPoll(cancelRequest)
			return &types.MatchingPollForActivityTaskResponse{}, nil
		}
		return nil, cadence_errors.NewPeerHostnameError(err, peer)
	}

	c.provider.UpdatePartitionConfig(
		request.GetDomainUUID(),
		*request.PollRequest.GetTaskList(),
		persistence.TaskListTypeActivity,
		resp.PartitionConfig,
	)
	c.loadBalancer.UpdateWeight(
		persistence.TaskListTypeActivity,
		request,
		partition,
		resp.LoadBalancerHints,
	)
	return resp, nil
}

func (c *clientImpl) PollForDecisionTask(
	ctx context.Context,
	request *types.MatchingPollForDecisionTaskRequest,
	opts ...yarpc.CallOption,
) (*types.MatchingPollForDecisionTaskResponse, error) {
	partition := c.loadBalancer.PickReadPartition(
		persistence.TaskListTypeDecision,
		request,
		request.GetIsolationGroup(),
	)
	cancelRequest := &types.CancelOutstandingPollRequest{
		DomainUUID:   request.GetDomainUUID(),
		TaskListType: common.Int32Ptr(persistence.TaskListTypeDecision),
		TaskList:     &types.TaskList{Name: partition, Kind: request.PollRequest.TaskList.Kind},
		PollerID:     request.GetPollerID(),
	}
	done := c.pollTracker.PollStarted(cancelRequest)
	defer done()
	peer, err := c.peerResolver.FromTaskList(request.GetDomainUUID(), partition)
	if err != nil {
		return nil, err
	}
	originalTaskList := request.PollRequest.TaskList
	request.PollRequest.TaskList = &types.TaskList{
		Name: partition,
		Kind: originalTaskList.Kind,
	}
	resp, err := c.client.PollForDecisionTask(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	request.PollRequest.TaskList = originalTaskList
	if err != nil {
		if isCallerGone(ctx) {
			c.cancelPoll(cancelRequest)
			return &types.MatchingPollForDecisionTaskResponse{}, nil
		}
		return nil, cadence_errors.NewPeerHostnameError(err, peer)
	}
	c.provider.UpdatePartitionConfig(
		request.GetDomainUUID(),
		*request.PollRequest.GetTaskList(),
		persistence.TaskListTypeDecision,
		resp.PartitionConfig,
	)
	c.loadBalancer.UpdateWeight(
		persistence.TaskListTypeDecision,
		request,
		partition,
		resp.LoadBalancerHints,
	)
	return resp, nil
}

// isCallerGone tells whether the caller cancelled the poll, e.g. the worker closed its connection to frontend.
// The caller doesn't wait for the result, so the poll ends with an empty response rather than an error.
func isCallerGone(ctx context.Context) bool {
	return errors.Is(ctx.Err(), context.Canceled)
}

// cancelPoll tells matching that the poller is gone. Our rpc stack does not always propagate context
// cancellation to matching, so without it matching could dispatch a task to a poller which no longer exists.
func (c *clientImpl) cancelPoll(cancelRequest *types.CancelOutstandingPollRequest) {
	cancelCtx, cancel := context.WithTimeout(context.Background(), cancelOutstandingPollTimeout)
	defer cancel()
	if err := c.CancelOutstandingPoll(cancelCtx, cancelRequest); err != nil {
		c.logger.Warn("Failed to cancel outstanding poller.",
			tag.WorkflowDomainID(cancelRequest.GetDomainUUID()),
			tag.WorkflowTaskListName(cancelRequest.GetTaskList().GetName()),
			tag.Error(err),
		)
	}
}

func (c *clientImpl) QueryWorkflow(
	ctx context.Context,
	request *types.MatchingQueryWorkflowRequest,
	opts ...yarpc.CallOption,
) (*types.MatchingQueryWorkflowResponse, error) {
	partition := c.loadBalancer.PickReadPartition(
		persistence.TaskListTypeDecision,
		request,
		"",
	)
	originalTaskList := request.TaskList
	request.TaskList = &types.TaskList{
		Name: partition,
		Kind: originalTaskList.Kind,
	}
	peer, err := c.peerResolver.FromTaskList(request.GetDomainUUID(), request.TaskList.GetName())
	if err != nil {
		return nil, err
	}
	resp, err := c.client.QueryWorkflow(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	if err != nil {
		return nil, err
	}
	request.TaskList = originalTaskList
	c.provider.UpdatePartitionConfig(
		request.GetDomainUUID(),
		*request.TaskList,
		persistence.TaskListTypeDecision,
		resp.PartitionConfig,
	)
	return resp, nil
}

func (c *clientImpl) RespondQueryTaskCompleted(
	ctx context.Context,
	request *types.MatchingRespondQueryTaskCompletedRequest,
	opts ...yarpc.CallOption,
) error {
	peer, err := c.peerResolver.FromTaskList(request.GetDomainUUID(), request.TaskList.GetName())
	if err != nil {
		return err
	}
	err = c.client.RespondQueryTaskCompleted(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	if err != nil {
		return err
	}
	return nil
}

func (c *clientImpl) CancelOutstandingPoll(
	ctx context.Context,
	request *types.CancelOutstandingPollRequest,
	opts ...yarpc.CallOption,
) error {
	peer, err := c.peerResolver.FromTaskList(request.GetDomainUUID(), request.TaskList.GetName())
	if err != nil {
		return err
	}
	err = c.client.CancelOutstandingPoll(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	if err != nil {
		return err
	}
	return nil
}

func (c *clientImpl) DescribeTaskList(
	ctx context.Context,
	request *types.MatchingDescribeTaskListRequest,
	opts ...yarpc.CallOption,
) (*types.DescribeTaskListResponse, error) {
	peer, err := c.peerResolver.FromTaskList(request.GetDomainUUID(), request.DescRequest.TaskList.GetName())
	if err != nil {
		return nil, err
	}
	resp, err := c.client.DescribeTaskList(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *clientImpl) ListTaskListPartitions(
	ctx context.Context,
	request *types.MatchingListTaskListPartitionsRequest,
	opts ...yarpc.CallOption,
) (*types.ListTaskListPartitionsResponse, error) {
	// The request has no domain ID, only the domain name, so route without one. The receiving host
	// doesn't need to own the task list: it resolves the domain ID from its domain cache and looks
	// up each partition's owner through the router, so any matching host returns the same answer.
	peer, err := c.peerResolver.FromTaskList("", request.TaskList.GetName())
	if err != nil {
		return nil, err
	}
	resp, err := c.client.ListTaskListPartitions(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *clientImpl) GetTaskListsByDomain(
	ctx context.Context,
	request *types.GetTaskListsByDomainRequest,
	opts ...yarpc.CallOption,
) (*types.GetTaskListsByDomainResponse, error) {
	peers, err := c.peerResolver.GetAllPeers()
	if err != nil {
		return nil, err
	}

	var futures []future.Future
	for _, peer := range peers {
		future, settable := future.NewFuture()
		settable.Set(c.client.GetTaskListsByDomain(ctx, request, append(opts, yarpc.WithShardKey(peer))...))
		futures = append(futures, future)
	}

	decisionTaskListMap := make(map[string]*types.DescribeTaskListResponse)
	activityTaskListMap := make(map[string]*types.DescribeTaskListResponse)
	for i, future := range futures {
		var resp *types.GetTaskListsByDomainResponse
		if err = future.Get(ctx, &resp); err != nil {
			return nil, cadence_errors.NewPeerHostnameError(err, peers[i])
		}
		for name, tl := range resp.GetDecisionTaskListMap() {
			if _, ok := decisionTaskListMap[name]; !ok {
				decisionTaskListMap[name] = tl
			} else {
				decisionTaskListMap[name].Pollers = append(decisionTaskListMap[name].Pollers, tl.GetPollers()...)
			}
		}
		for name, tl := range resp.GetActivityTaskListMap() {
			if _, ok := activityTaskListMap[name]; !ok {
				activityTaskListMap[name] = tl
			} else {
				activityTaskListMap[name].Pollers = append(activityTaskListMap[name].Pollers, tl.GetPollers()...)
			}
		}
	}

	return &types.GetTaskListsByDomainResponse{
		DecisionTaskListMap: decisionTaskListMap,
		ActivityTaskListMap: activityTaskListMap,
	}, nil
}

func (c *clientImpl) AcquireSemaphore(
	ctx context.Context,
	request *types.AcquireSemaphoreRequest,
	opts ...yarpc.CallOption,
) (*types.AcquireSemaphoreResponse, error) {
	peer, err := c.peerResolver.FromSemaphoreBucket(request.GetDomainUUID(), request.GetSemaphoreName(), int(request.GetBucket()))
	if err != nil {
		return nil, err
	}
	resp, err := c.client.AcquireSemaphore(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *clientImpl) ReleaseSemaphore(
	ctx context.Context,
	request *types.ReleaseSemaphoreRequest,
	opts ...yarpc.CallOption,
) (*types.ReleaseSemaphoreResponse, error) {
	peer, err := c.peerResolver.FromSemaphoreBucket(request.GetDomainUUID(), request.GetSemaphoreName(), int(request.GetBucket()))
	if err != nil {
		return nil, err
	}
	resp, err := c.client.ReleaseSemaphore(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *clientImpl) GetSemaphoreTokenByOwner(
	ctx context.Context,
	request *types.GetSemaphoreTokenByOwnerRequest,
	opts ...yarpc.CallOption,
) (*types.GetSemaphoreTokenByOwnerResponse, error) {
	peer, err := c.peerResolver.FromSemaphoreBucket(request.GetDomainUUID(), request.GetSemaphoreName(), int(request.GetBucket()))
	if err != nil {
		return nil, err
	}
	resp, err := c.client.GetSemaphoreTokenByOwner(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *clientImpl) UpdateTaskListPartitionConfig(
	ctx context.Context,
	request *types.MatchingUpdateTaskListPartitionConfigRequest,
	opts ...yarpc.CallOption,
) (*types.MatchingUpdateTaskListPartitionConfigResponse, error) {
	peer, err := c.peerResolver.FromTaskList(request.DomainUUID, request.TaskList.GetName())
	if err != nil {
		return nil, err
	}
	resp, err := c.client.UpdateTaskListPartitionConfig(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (c *clientImpl) RefreshTaskListPartitionConfig(
	ctx context.Context,
	request *types.MatchingRefreshTaskListPartitionConfigRequest,
	opts ...yarpc.CallOption,
) (*types.MatchingRefreshTaskListPartitionConfigResponse, error) {
	peer, err := c.peerResolver.FromTaskList(request.DomainUUID, request.TaskList.GetName())
	if err != nil {
		return nil, err
	}
	resp, err := c.client.RefreshTaskListPartitionConfig(ctx, request, append(opts, yarpc.WithShardKey(peer))...)
	if err != nil {
		return nil, err
	}
	return resp, nil
}
