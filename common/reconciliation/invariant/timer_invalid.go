// The MIT License (MIT)
//
// Copyright (c) 2017-2020 Uber Technologies Inc.
//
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

package invariant

import (
	"context"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/cache"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/reconciliation/entity"
	"github.com/uber/cadence/common/types"
)

var (
	// TaskTypeDeleteHistoryEvent is left out: it archives the run's history.
	timerTypesDeletableForMissingRun = map[int]bool{
		persistence.TaskTypeDecisionTimeout:         true,
		persistence.TaskTypeActivityTimeout:         true,
		persistence.TaskTypeUserTimer:               true,
		persistence.TaskTypeWorkflowTimeout:         true,
		persistence.TaskTypeActivityRetryTimer:      true,
		persistence.TaskTypeWorkflowBackoffTimer:    true,
		persistence.TaskTypeSemaphoreAcquireTimeout: true,
	}
	timerTypesDeletableForClosedRun = map[int]bool{
		persistence.TaskTypeUserTimer: true,
	}
)

type timerInvalid struct {
	pr    persistence.Retryer
	cache cache.DomainCache
}

// NewTimerInvalid returns a new timer invalid invariant
func NewTimerInvalid(
	pr persistence.Retryer, cache cache.DomainCache,
) Invariant {
	return &timerInvalid{
		pr:    pr,
		cache: cache,
	}
}

// Check checks if timer is scheduled for open execution
func (h *timerInvalid) Check(
	ctx context.Context,
	e interface{},
) CheckResult {
	if checkResult := validateCheckContext(ctx, h.Name()); checkResult != nil {
		return *checkResult
	}

	timer, ok := e.(*entity.Timer)

	if !ok {
		return CheckResult{
			CheckResultType: CheckResultTypeFailed,
			InvariantName:   h.Name(),
			Info:            "failed to check: expected timer entity",
		}
	}
	domainID := timer.DomainID
	domainName, err := h.cache.GetDomainName(timer.DomainID)
	if err != nil && !common.IsEntityNotExistsError(err) {
		return CheckResult{
			CheckResultType: CheckResultTypeFailed,
			InvariantName:   h.Name(),
			Info:            "failed to check: expected Domain Name",
		}
	}
	req := &persistence.GetWorkflowExecutionRequest{
		DomainID: domainID,
		Execution: types.WorkflowExecution{
			WorkflowID: timer.WorkflowID,
			RunID:      timer.RunID,
		},
		DomainName: domainName,
	}

	resp, err := h.pr.GetWorkflowExecution(ctx, req)

	if err != nil {
		switch err.(type) {
		case *types.EntityNotExistsError:
			if !timerTypesDeletableForMissingRun[timer.TaskType] {
				return CheckResult{
					CheckResultType: CheckResultTypeHealthy,
					InvariantName:   h.Name(),
				}
			}
			return CheckResult{
				CheckResultType: CheckResultTypeCorrupted,
				InvariantName:   h.Name(),
				Info:            "timer scheduled for non existing workflow",
			}
		default:
			return CheckResult{
				CheckResultType: CheckResultTypeFailed,
				InvariantName:   h.Name(),
				Info:            "failed to get workflow for timer",
			}
		}
	}

	if timerTypesDeletableForClosedRun[timer.TaskType] && isUserTimerInvalidForState(resp.State.ExecutionInfo.State) {
		return CheckResult{
			CheckResultType: CheckResultTypeCorrupted,
			InvariantName:   h.Name(),
			Info:            "timer scheduled for workflow in final state",
		}
	}

	return CheckResult{
		CheckResultType: CheckResultTypeHealthy,
		InvariantName:   h.Name(),
	}
}

func isUserTimerInvalidForState(state int) bool {
	switch state {
	case persistence.WorkflowStateCompleted, persistence.WorkflowStateCorrupted:
		return persistence.IsWorkflowStateFinal(state)
	default:
		return false
	}
}

// Fix will delete invalid timer
func (h *timerInvalid) Fix(
	ctx context.Context,
	e interface{},
) FixResult {

	if fixResult := validateFixContext(ctx, h.Name()); fixResult != nil {
		return *fixResult
	}

	fixResult, checkResult := checkBeforeFix(ctx, h, e)
	if fixResult != nil {
		return *fixResult
	}

	timer, _ := e.(*entity.Timer)
	req := persistence.CompleteHistoryTaskRequest{
		TaskCategory: persistence.HistoryTaskCategoryTimer,
		TaskKeys: []persistence.HistoryTaskKey{
			persistence.NewHistoryTaskKey(
				timer.VisibilityTimestamp,
				timer.TaskID,
			),
		},
	}

	if err := h.pr.CompleteHistoryTask(ctx, &req); err != nil {
		return FixResult{
			FixResultType: FixResultTypeFailed,
			InvariantName: h.Name(),
			Info:          err.Error(),
		}
	}

	return FixResult{
		FixResultType: FixResultTypeFixed,
		InvariantName: h.Name(),
		CheckResult:   *checkResult,
	}
}

func (h *timerInvalid) Name() Name {
	return TimerInvalid
}
