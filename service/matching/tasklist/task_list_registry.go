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

package tasklist

import (
	"sync"

	"github.com/uber/cadence/client/matching"
	"github.com/uber/cadence/common/metrics"
)

type taskListRegistryImpl struct {
	sync.RWMutex
	taskLists map[Identifier]Manager

	// task lists indexed by domain ID, task list name and the shards the task list hashes to
	// to quickly get all task lists for a domain, a task list name or a shard
	// they are always in sync with the taskLists map
	//
	// A task list is in two shards of taskListsByShard: the one it hashes to by domain ID and name, and the one
	// it hashes to by domain ID, name and task type. matching.hashTaskTypeForShardManager decides which of them
	// owns it, and it can change while the task list is loaded, so filing it under both keeps the index right
	// either way. Callers of ManagersByShard must check that a task list's current shard is the one they asked for.
	taskListsByDomainID     map[string]map[Identifier]Manager
	taskListsByTaskListName map[string]map[Identifier]Manager
	taskListsByShard        map[string]map[Identifier]Manager

	metricsClient metrics.Client
	// shardCount is the number of shards task lists hash to in taskListsByShard.
	shardCount int
}

func NewTaskListRegistry(metricsClient metrics.Client, shardCount int) TaskListRegistry {
	return &taskListRegistryImpl{
		taskLists:               make(map[Identifier]Manager),
		taskListsByDomainID:     make(map[string]map[Identifier]Manager),
		taskListsByTaskListName: make(map[string]map[Identifier]Manager),
		taskListsByShard:        make(map[string]map[Identifier]Manager),
		metricsClient:           metricsClient,
		shardCount:              shardCount,
	}
}

func (r *taskListRegistryImpl) Register(id Identifier, mgr Manager) {
	r.Lock()
	defer r.Unlock()

	// we can override the manager for the same identifier if it is already registered
	// this case should be handled by the caller
	r.taskLists[id] = mgr

	if _, ok := r.taskListsByDomainID[id.GetDomainID()]; !ok {
		r.taskListsByDomainID[id.GetDomainID()] = make(map[Identifier]Manager)
	}
	if _, ok := r.taskListsByTaskListName[id.GetName()]; !ok {
		r.taskListsByTaskListName[id.GetName()] = make(map[Identifier]Manager)
	}
	r.taskListsByDomainID[id.GetDomainID()][id] = mgr
	r.taskListsByTaskListName[id.GetName()][id] = mgr
	for _, shardID := range r.shardIDs(id) {
		if _, ok := r.taskListsByShard[shardID]; !ok {
			r.taskListsByShard[shardID] = make(map[Identifier]Manager)
		}
		r.taskListsByShard[shardID][id] = mgr
	}
	r.updateMetricsLocked()
}

func (r *taskListRegistryImpl) Unregister(mgr Manager) bool {
	id := mgr.TaskListID()
	r.Lock()
	defer r.Unlock()

	// we need to make sure we still hold the given `mgr` or we already replaced with a new one.
	currentTlMgr, ok := r.taskLists[*id]
	if ok && currentTlMgr == mgr {
		delete(r.taskLists, *id)

		delete(r.taskListsByDomainID[id.GetDomainID()], *id)
		if len(r.taskListsByDomainID[id.GetDomainID()]) == 0 {
			delete(r.taskListsByDomainID, id.GetDomainID())
		}

		delete(r.taskListsByTaskListName[id.GetName()], *id)
		if len(r.taskListsByTaskListName[id.GetName()]) == 0 {
			delete(r.taskListsByTaskListName, id.GetName())
		}

		for _, shardID := range r.shardIDs(*id) {
			delete(r.taskListsByShard[shardID], *id)
			if len(r.taskListsByShard[shardID]) == 0 {
				delete(r.taskListsByShard, shardID)
			}
		}

		r.updateMetricsLocked()
		return true
	}

	return false
}

func (r *taskListRegistryImpl) ManagerByTaskListIdentifier(id Identifier) (Manager, bool) {
	r.RLock()
	defer r.RUnlock()

	tlMgr, ok := r.taskLists[id]
	return tlMgr, ok
}

func (r *taskListRegistryImpl) AllManagers() []Manager {
	r.RLock()
	defer r.RUnlock()

	res := make([]Manager, 0, len(r.taskLists))
	for _, tlMgr := range r.taskLists {
		res = append(res, tlMgr)
	}
	return res
}

func (r *taskListRegistryImpl) ManagersByDomainID(domainID string) []Manager {
	r.RLock()
	defer r.RUnlock()

	var res []Manager
	for _, tlm := range r.taskListsByDomainID[domainID] {
		res = append(res, tlm)
	}
	return res
}

func (r *taskListRegistryImpl) ManagersByTaskListName(name string) []Manager {
	r.RLock()
	defer r.RUnlock()

	var res []Manager
	for _, tlm := range r.taskListsByTaskListName[name] {
		res = append(res, tlm)
	}
	return res
}

func (r *taskListRegistryImpl) ManagersByShard(shardID string) []Manager {
	r.RLock()
	defer r.RUnlock()

	var res []Manager
	for _, tlm := range r.taskListsByShard[shardID] {
		res = append(res, tlm)
	}
	return res
}

// shardIDs returns the shard the task list hashes to by domain ID and name and the one it hashes to by
// domain ID, name and task type. They can be the same shard.
func (r *taskListRegistryImpl) shardIDs(id Identifier) []string {
	domainShardID := matching.TaskListToShard(id.GetDomainID(), id.GetName(), r.shardCount)
	typeShardID := matching.TaskListWithTypeToShard(id.GetDomainID(), id.GetName(), id.GetType(), r.shardCount)
	return []string{domainShardID, typeShardID}
}

func (r *taskListRegistryImpl) updateMetricsLocked() {
	r.metricsClient.Scope(metrics.MatchingTaskListMgrScope).UpdateGauge(
		metrics.TaskListManagersGauge,
		float64(len(r.taskLists)),
	)
}
