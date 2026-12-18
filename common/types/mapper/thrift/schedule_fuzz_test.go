// Copyright (c) 2026 Uber Technologies, Inc.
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

package thrift

import (
	"testing"
	"time"

	fuzz "github.com/google/gofuzz"

	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/common/types/mapper/testutils"
)

func withThriftScheduleFuzzers() testutils.FuzzOption {
	return testutils.WithCustomFuncs(
		func(e *types.ScheduleOverlapPolicy, c fuzz.Continue) {
			*e = types.ScheduleOverlapPolicy(c.Intn(6))
		},
		func(e *types.ScheduleCatchUpPolicy, c fuzz.Continue) {
			*e = types.ScheduleCatchUpPolicy(c.Intn(4))
		},
		// Thrift stores schedule windows and retry durations in seconds. Generate
		// whole-second values so the fuzz test exercises mapping rather than
		// intentional sub-second truncation.
		func(d *time.Duration, c fuzz.Continue) {
			*d = time.Duration(c.Int63n(testutils.MaxDurationSeconds)) * time.Second
		},
	)
}

func TestScheduleMapperFuzz(t *testing.T) {
	tests := []struct {
		name string
		run  func(*testing.T)
	}{
		{"BackfillInfo", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromBackfillInfo, ToBackfillInfo, withThriftScheduleFuzzers())
		}},
		{"BackfillScheduleRequest", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromBackfillScheduleRequest, ToBackfillScheduleRequest, withThriftScheduleFuzzers())
		}},
		{"BackfillScheduleResponse", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromBackfillScheduleResponse, ToBackfillScheduleResponse, withThriftScheduleFuzzers())
		}},
		{"CreateScheduleRequest", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromCreateScheduleRequest, ToCreateScheduleRequest, withThriftScheduleFuzzers())
		}},
		{"CreateScheduleResponse", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromCreateScheduleResponse, ToCreateScheduleResponse, withThriftScheduleFuzzers())
		}},
		{"DeleteScheduleRequest", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromDeleteScheduleRequest, ToDeleteScheduleRequest, withThriftScheduleFuzzers())
		}},
		{"DeleteScheduleResponse", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromDeleteScheduleResponse, ToDeleteScheduleResponse, withThriftScheduleFuzzers())
		}},
		{"DescribeScheduleRequest", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromDescribeScheduleRequest, ToDescribeScheduleRequest, withThriftScheduleFuzzers())
		}},
		{"DescribeScheduleResponse", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromDescribeScheduleResponse, ToDescribeScheduleResponse, withThriftScheduleFuzzers())
		}},
		{"ListSchedulesRequest", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromListSchedulesRequest, ToListSchedulesRequest, withThriftScheduleFuzzers())
		}},
		{"ListSchedulesResponse", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromListSchedulesResponse, ToListSchedulesResponse, withThriftScheduleFuzzers())
		}},
		{"PauseScheduleRequest", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromPauseScheduleRequest, ToPauseScheduleRequest, withThriftScheduleFuzzers())
		}},
		{"PauseScheduleResponse", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromPauseScheduleResponse, ToPauseScheduleResponse, withThriftScheduleFuzzers())
		}},
		{"ScheduleAction", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromScheduleAction, ToScheduleAction, withThriftScheduleFuzzers())
		}},
		{"ScheduleCatchUpPolicy", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromScheduleCatchUpPolicy, ToScheduleCatchUpPolicy, withThriftScheduleFuzzers())
		}},
		{"ScheduleInfo", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromScheduleInfo, ToScheduleInfo, withThriftScheduleFuzzers())
		}},
		{"ScheduleListEntry", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromScheduleListEntry, ToScheduleListEntry, withThriftScheduleFuzzers())
		}},
		{"ScheduleOverlapPolicy", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromScheduleOverlapPolicy, ToScheduleOverlapPolicy, withThriftScheduleFuzzers())
		}},
		{"SchedulePauseInfo", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromSchedulePauseInfo, ToSchedulePauseInfo, withThriftScheduleFuzzers())
		}},
		{"SchedulePolicies", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromSchedulePolicies, ToSchedulePolicies, withThriftScheduleFuzzers())
		}},
		{"ScheduleSpec", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromScheduleSpec, ToScheduleSpec, withThriftScheduleFuzzers())
		}},
		{"ScheduleState", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromScheduleState, ToScheduleState, withThriftScheduleFuzzers())
		}},
		{"StartWorkflowAction", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromStartWorkflowAction, ToStartWorkflowAction, withThriftScheduleFuzzers())
		}},
		{"UnpauseScheduleRequest", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromUnpauseScheduleRequest, ToUnpauseScheduleRequest, withThriftScheduleFuzzers())
		}},
		{"UnpauseScheduleResponse", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromUnpauseScheduleResponse, ToUnpauseScheduleResponse, withThriftScheduleFuzzers())
		}},
		{"UpdateScheduleRequest", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromUpdateScheduleRequest, ToUpdateScheduleRequest, withThriftScheduleFuzzers())
		}},
		{"UpdateScheduleResponse", func(t *testing.T) {
			testutils.RunMapperFuzzTest(t, FromUpdateScheduleResponse, ToUpdateScheduleResponse, withThriftScheduleFuzzers())
		}},
	}

	for _, test := range tests {
		t.Run(test.name, test.run)
	}
}
