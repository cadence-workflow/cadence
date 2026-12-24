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

//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination interfaces_mock.go github.com/uber/cadence/service/matching/tasklist Manager
//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination interfaces_mock.go github.com/uber/cadence/service/matching/tasklist TaskListRegistry
//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination interfaces_mock.go github.com/uber/cadence/service/matching/tasklist TaskMatcher
//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination interfaces_mock.go github.com/uber/cadence/service/matching/tasklist Forwarder
//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination interfaces_mock.go github.com/uber/cadence/service/matching/tasklist TaskCompleter
//go:generate mockgen -package $GOPACKAGE -source $GOFILE -destination interfaces_mock.go github.com/uber/cadence/service/matching/tasklist ShardProcessor

package tasklist

import (
	"context"
	"time"

	smtypes "github.com/cadence-workflow/shard-manager/common/types"
	"github.com/cadence-workflow/shard-manager/service/sharddistributor/client/executorclient"

	"github.com/uber/cadence/common/types"
)

type (
	// TaskListRegistry is a registry of task list managers
	// it tracks all task list managers and provides a way to get them by identifier, domain ID, or task list name
	TaskListRegistry interface {
		// Register registers a manager for a given identifier.
		// we can override the manager for the same identifier if it is already registered
		// this case should be handled by the caller
		Register(id Identifier, mgr Manager)

		// Unregister unregisters a manager for a given identifier.
		// it returns true if the manager was unregistered, false if it was not found
		Unregister(mgr Manager) bool

		// AllManagers returns a list of all managers.
		AllManagers() []Manager

		ManagersByDomainID(domainID string) []Manager
		ManagersByTaskListName(name string) []Manager
		// ManagersByShard returns the managers of every task list that hashes to shardID, by name alone
		// or by domain ID and name. Check a task list's current shard before acting on it.
		ManagersByShard(shardID string) []Manager
		// ManagerByTaskListIdentifier returns a manager for a given identifier.
		// it returns the manager and true if it was found, false if it was not found
		ManagerByTaskListIdentifier(id Identifier) (Manager, bool)
	}

	Manager interface {
		Start(ctx context.Context) error
		Stop()
		// AddTask adds a task to the task list. This method will first attempt a synchronous
		// match with a poller. When that fails, task will be written to database and later
		// asynchronously matched with a poller
		AddTask(ctx context.Context, params AddTaskParams) (syncMatch bool, err error)
		// GetTask blocks waiting for a task Returns error when context deadline is exceeded
		// maxDispatchPerSecond is the max rate at which tasks are allowed to be dispatched
		// from this task list to pollers
		GetTask(ctx context.Context, maxDispatchPerSecond *float64) (*InternalTask, error)
		// DispatchTask dispatches a task to a poller. When there are no pollers to pick
		// up the task, this method will return error. Task will not be persisted to db
		DispatchTask(ctx context.Context, task *InternalTask, matchTimeout time.Duration) error
		// DispatchQueryTask will dispatch query to local or remote poller. If forwarded then result or error is returned,
		// if dispatched to local poller then nil and nil is returned.
		DispatchQueryTask(ctx context.Context, taskID string, request *types.MatchingQueryWorkflowRequest) (*types.MatchingQueryWorkflowResponse, error)
		CancelPoller(pollerID string)
		GetAllPollerInfo() []*types.PollerInfo
		HasPollerAfter(accessTime time.Time) bool
		// DescribeTaskList returns information about the target tasklist
		DescribeTaskList(includeTaskListStatus bool) *types.DescribeTaskListResponse
		String() string
		GetTaskListKind() types.TaskListKind
		TaskListID() *Identifier
		TaskListPartitionConfig() *types.TaskListPartitionConfig
		UpdateTaskListPartitionConfig(context.Context, *types.TaskListPartitionConfig) error
		RefreshTaskListPartitionConfig(context.Context, *types.TaskListPartitionConfig) error
		LoadBalancerHints() *types.LoadBalancerHints
		QueriesPerSecond() float64
		ReleaseBlockedPollers() error
	}

	TaskMatcher interface {
		DisconnectBlockedPollers()
		Offer(ctx context.Context, task *InternalTask) (bool, error)
		OfferOrTimeout(ctx context.Context, startT time.Time, task *InternalTask) (bool, error)
		OfferQuery(ctx context.Context, task *InternalTask) (*types.MatchingQueryWorkflowResponse, error)
		MustOffer(ctx context.Context, task *InternalTask, matchTimeout time.Duration) error
		Poll(ctx context.Context, isolationGroup string) (*InternalTask, error)
		PollForQuery(ctx context.Context) (*InternalTask, error)
		RefreshCancelContext()
	}

	Forwarder interface {
		ForwardTask(ctx context.Context, task *InternalTask) error
		ForwardQueryTask(ctx context.Context, task *InternalTask) (*types.MatchingQueryWorkflowResponse, error)
		ForwardPoll(ctx context.Context) (*InternalTask, error)
		AddReqTokenC() <-chan *ForwarderReqToken
		PollReqTokenC() <-chan *ForwarderReqToken
	}

	TaskCompleter interface {
		CompleteTaskIfStarted(ctx context.Context, task *InternalTask) error
	}

	ShardProcessor interface {
		Start(ctx context.Context) error
		Stop()
		GetShardReport() executorclient.ShardReport
		SetShardStatus(smtypes.ShardStatus)
	}
)
