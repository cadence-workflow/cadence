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

package types

import (
	"reflect"
	"strings"
	"testing"
	"unsafe"

	"github.com/google/go-cmp/cmp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDataBlobDeepCopy(t *testing.T) {
	tests := []struct {
		name  string
		input *DataBlob
	}{
		{
			name:  "nil",
			input: nil,
		},
		{
			name:  "empty",
			input: &DataBlob{},
		},
		{
			name: "thrift ok",
			input: &DataBlob{
				EncodingType: EncodingTypeThriftRW.Ptr(),
				Data:         []byte("some thrift data"),
			},
		},
		{
			name: "json ok",
			input: &DataBlob{
				EncodingType: EncodingTypeJSON.Ptr(),
				Data:         []byte("some json data"),
			},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			got := tc.input.DeepCopy()
			assert.Equal(t, tc.input, got)
			if tc.input != nil && tc.input.Data != nil && identicalByteArray(tc.input.Data, got.Data) {
				t.Error("expected DeepCopy to return a new data slice")
			}
		})
	}
}

func TestActiveClustersConfigDeepCopy(t *testing.T) {
	normalConfig := &ActiveClusters{
		AttributeScopes: map[string]ClusterAttributeScope{
			"region": {
				ClusterAttributes: map[string]ActiveClusterInfo{
					"us-east-1": {
						ActiveClusterName: "us-east-1-cluster",
						FailoverVersion:   1,
					},
					"us-east-2": {
						ActiveClusterName: "us-east-2-cluster",
						FailoverVersion:   2,
					},
				},
			},
		},
	}

	tests := []struct {
		name   string
		input  *ActiveClusters
		expect *ActiveClusters
	}{
		{
			name:   "nil case",
			input:  nil,
			expect: nil,
		},
		{
			name:   "empty case with nil map",
			input:  &ActiveClusters{},
			expect: &ActiveClusters{},
		},
		{
			name: "empty case with empty map",
			input: &ActiveClusters{
				AttributeScopes: map[string]ClusterAttributeScope{},
			},
			expect: &ActiveClusters{
				AttributeScopes: map[string]ClusterAttributeScope{},
			},
		},
		{
			name:   "normal case",
			input:  normalConfig,
			expect: normalConfig,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			deepCopy := tc.input.DeepCopy()
			if diff := cmp.Diff(tc.expect, deepCopy); diff != "" {
				t.Errorf("DeepCopy() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// Todo (david.porter) delete this test and codegen this
func TestActiveClustersDeepCopyMutationIsolation(t *testing.T) {

	t.Run("modifying nested ClusterAttributes map in original should not affect copy", func(t *testing.T) {
		original := &ActiveClusters{
			AttributeScopes: map[string]ClusterAttributeScope{
				"region": {
					ClusterAttributes: map[string]ActiveClusterInfo{
						"us-east-1": {
							ActiveClusterName: "cluster1",
							FailoverVersion:   100,
						},
					},
				},
			},
		}

		copied := original.DeepCopy()

		assert.Equal(t, original, copied)

		scope := original.AttributeScopes["region"]
		scope.ClusterAttributes["us-west-1"] = ActiveClusterInfo{
			ActiveClusterName: "cluster2",
			FailoverVersion:   200,
		}
		original.AttributeScopes["region"] = scope

		assert.Len(t, original.AttributeScopes["region"].ClusterAttributes, 2)
		assert.Len(t, copied.AttributeScopes["region"].ClusterAttributes, 1)
		assert.Contains(t, original.AttributeScopes["region"].ClusterAttributes, "us-west-1")
		assert.NotContains(t, copied.AttributeScopes["region"].ClusterAttributes, "us-west-1")
	})
}

func TestIsActiveActiveDomain(t *testing.T) {
	tests := []struct {
		name           string
		activeClusters *DomainReplicationConfiguration
		want           bool
	}{
		{
			name:           "empty DomainReplicationConfiguration should return false",
			activeClusters: &DomainReplicationConfiguration{},
			want:           false,
		},
		{
			name:           "nil receiver should return false",
			activeClusters: nil,
			want:           false,
		},
		{
			name:           "empty ActiveClusters should return false",
			activeClusters: &DomainReplicationConfiguration{ActiveClusters: &ActiveClusters{}},
			want:           false,
		},
		{
			name: "ActiveClusters with only old format populated should return true",
			activeClusters: &DomainReplicationConfiguration{
				ActiveClusters: &ActiveClusters{
					AttributeScopes: map[string]ClusterAttributeScope{
						"region": {
							ClusterAttributes: map[string]ActiveClusterInfo{
								"us-east-1": {ActiveClusterName: "cluster1"},
							},
						},
					},
				},
			},
			want: true,
		},
		{
			name: "ActiveClusters with only new format populated should return true",
			activeClusters: &DomainReplicationConfiguration{
				ActiveClusters: &ActiveClusters{
					AttributeScopes: map[string]ClusterAttributeScope{
						"region": {ClusterAttributes: map[string]ActiveClusterInfo{
							"us-east-1": {ActiveClusterName: "cluster1"},
						}},
					},
				},
			},
			want: true,
		},
		{
			name: "ActiveClusters with both formats populated should return true",
			activeClusters: &DomainReplicationConfiguration{
				ActiveClusters: &ActiveClusters{
					AttributeScopes: map[string]ClusterAttributeScope{
						"region": {ClusterAttributes: map[string]ActiveClusterInfo{
							"us-east-1": {ActiveClusterName: "cluster1"},
						}},
					},
				},
			},
			want: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.activeClusters.IsActiveActive()
			assert.Equal(t, tt.want, got)
		})
	}
}

// identicalByteArray returns true if a and b are the same slice, false otherwise.
func identicalByteArray(a, b []byte) bool {
	return len(a) == len(b) && unsafe.SliceData(a) == unsafe.SliceData(b)
}

func TestFailureCategory(t *testing.T) {
	tests := []struct {
		name     string
		opts     *FailureOptions
		expected FailureCategory
	}{
		{name: "nil FailureOptions", opts: nil},
		{name: "empty FailureOptions", opts: &FailureOptions{}},
		{name: "nil category", opts: &FailureOptions{FailureCategory: nil}},
		{name: "explicitly set", opts: &FailureOptions{FailureCategory: FailureCategoryFatal.Ptr()}, expected: FailureCategoryFatal},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.expected, tc.opts.GetFailureCategory())
		})
	}
}

func TestActiveClusters_GetAllClusters(t *testing.T) {
	tests := []struct {
		name           string
		activeClusters *ActiveClusters
		want           []string
	}{
		{
			name:           "nil receiver should return empty slice",
			activeClusters: nil,
			want:           []string{},
		},
		{
			name:           "empty ActiveClusters should return empty slice",
			activeClusters: &ActiveClusters{},
			want:           []string{},
		},
		{
			name: "only old format populated should return attribute names from old format sorted",
			activeClusters: &ActiveClusters{
				AttributeScopes: map[string]ClusterAttributeScope{
					"region": {
						ClusterAttributes: map[string]ActiveClusterInfo{
							"us-west-1": {ActiveClusterName: "cluster2"},
							"us-east-1": {ActiveClusterName: "cluster1"},
							"eu-west-1": {ActiveClusterName: "cluster3"},
						},
					},
				},
			},
			want: []string{"eu-west-1", "us-east-1", "us-west-1"},
		},
		{
			name: "only new format populated should return attribute names from new format sorted",
			activeClusters: &ActiveClusters{
				AttributeScopes: map[string]ClusterAttributeScope{
					"region": {
						ClusterAttributes: map[string]ActiveClusterInfo{
							"ap-south-1": {ActiveClusterName: "cluster4"},
							"eu-north-1": {ActiveClusterName: "cluster5"},
						},
					},
				},
			},
			want: []string{"ap-south-1", "eu-north-1"},
		},
		{
			name: "both formats with different attribute names should return deduplicated sorted list",
			activeClusters: &ActiveClusters{
				AttributeScopes: map[string]ClusterAttributeScope{
					"region": {
						ClusterAttributes: map[string]ActiveClusterInfo{
							"us-east-1":  {ActiveClusterName: "cluster1"},
							"us-west-1":  {ActiveClusterName: "cluster2"},
							"eu-west-1":  {ActiveClusterName: "cluster3"},
							"ap-south-1": {ActiveClusterName: "cluster4"},
						},
					},
				},
			},
			want: []string{"ap-south-1", "eu-west-1", "us-east-1", "us-west-1"},
		},
		{
			name: "both formats with overlapping attribute names should return deduplicated sorted list",
			activeClusters: &ActiveClusters{
				AttributeScopes: map[string]ClusterAttributeScope{
					"region": {
						ClusterAttributes: map[string]ActiveClusterInfo{
							"us-east-1": {ActiveClusterName: "cluster1"},
							"us-west-1": {ActiveClusterName: "cluster2"},
							"eu-west-1": {ActiveClusterName: "cluster3"},
						},
					},
				},
			},
			want: []string{"eu-west-1", "us-east-1", "us-west-1"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.activeClusters.GetAllClusters()
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("GetAllClusters() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

func TestActiveClusters_GetFailoverVersionForAttribute(t *testing.T) {
	tests := []struct {
		name           string
		activeClusters *ActiveClusters
		scopeType      string
		attributeName  string
		expected       int64
		expectedErr    error
	}{
		{
			name: "normal value / success case - this should provide the failover version",
			activeClusters: &ActiveClusters{
				AttributeScopes: map[string]ClusterAttributeScope{
					"region": {
						ClusterAttributes: map[string]ActiveClusterInfo{
							"us-east-1": {
								ActiveClusterName: "cluster1",
								FailoverVersion:   100,
							},
							"us-west-2": {
								ActiveClusterName: "cluster2",
								FailoverVersion:   200,
							},
						},
					},
				},
			},
			scopeType:     "region",
			attributeName: "us-east-1",
			expected:      100,
		},
		{
			name: "normal value / success case for zero values",
			activeClusters: &ActiveClusters{
				AttributeScopes: map[string]ClusterAttributeScope{
					"region": {
						ClusterAttributes: map[string]ActiveClusterInfo{
							"us-east-1": {
								ActiveClusterName: "cluster1",
								FailoverVersion:   0,
							},
						},
					},
				},
			},
			scopeType:     "region",
			attributeName: "us-east-1",
			expected:      0,
		},
		{
			name:           "nil receiver should return an error",
			activeClusters: nil,
			scopeType:      "region",
			attributeName:  "us-east-1",
			expected:       -1,
			expectedErr: &ClusterAttributeNotFoundError{
				ScopeType:     "region",
				AttributeName: "us-east-1",
			},
		},
		{
			name:           "empty ActiveClusters should return an error",
			activeClusters: &ActiveClusters{},
			scopeType:      "region",
			attributeName:  "us-east-1",
			expected:       -1,
			expectedErr: &ClusterAttributeNotFoundError{
				ScopeType:     "region",
				AttributeName: "us-east-1",
			},
		},
		{
			name: "nil AttributeScopes should return an error",
			activeClusters: &ActiveClusters{
				AttributeScopes: nil,
			},
			scopeType:     "region",
			attributeName: "us-east-1",
			expected:      -1,
			expectedErr: &ClusterAttributeNotFoundError{
				ScopeType:     "region",
				AttributeName: "us-east-1",
			},
		},
		{
			name: "scopeType not found should return an error",
			activeClusters: &ActiveClusters{
				AttributeScopes: map[string]ClusterAttributeScope{
					"region": {
						ClusterAttributes: map[string]ActiveClusterInfo{
							"us-east-1": {
								ActiveClusterName: "cluster1",
								FailoverVersion:   100,
							},
						},
					},
				},
			},
			scopeType:     "datacenter",
			attributeName: "dc1",
			expected:      -1,
			expectedErr: &ClusterAttributeNotFoundError{
				ScopeType:     "datacenter",
				AttributeName: "dc1",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, gotErr := tt.activeClusters.GetFailoverVersionForAttribute(tt.scopeType, tt.attributeName)
			assert.Equal(t, tt.expected, got)
			assert.Equal(t, tt.expectedErr, gotErr)
		})
	}
}

func TestBadBinariesDeepCopy(t *testing.T) {
	tests := []struct {
		name  string
		input *BadBinaries
	}{
		{
			name:  "nil",
			input: nil,
		},
		{
			name:  "empty",
			input: &BadBinaries{},
		},
		{
			name: "multiple binaries",
			input: &BadBinaries{
				Binaries: map[string]*BadBinaryInfo{
					"bad1": {
						Reason:          "reason1",
						Operator:        "op1",
						CreatedTimeNano: func() *int64 { i := int64(111); return &i }(),
					},
					"bad2": {
						Reason:   "reason2",
						Operator: "op2",
					},
					"bad3": {
						Reason:          "reason3",
						Operator:        "op3",
						CreatedTimeNano: func() *int64 { i := int64(333); return &i }(),
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			copied := tt.input.DeepCopy()

			// Test for nil input
			if tt.input == nil {
				assert.Empty(t, copied.Binaries)
				return
			}

			// Verify values are equal
			assert.Equal(t, tt.input.Binaries, copied.Binaries, "values should be equal")

			// Verify maps are different pointers (if not nil)
			if tt.input.Binaries != nil {
				assert.True(t, &tt.input.Binaries != &copied.Binaries, "maps should have different memory addresses")

				// Verify each BadBinaryInfo is a different pointer
				for key, originalInfo := range tt.input.Binaries {
					copiedInfo := copied.Binaries[key]
					if originalInfo != nil {
						assert.NotNil(t, copiedInfo)
						assert.Equal(t, originalInfo.Reason, copiedInfo.Reason)
						assert.Equal(t, originalInfo.Operator, copiedInfo.Operator)
						assert.True(t, originalInfo != copiedInfo, "BadBinaryInfo should be different pointers")

						// Verify CreatedTimeNano is deep copied
						if originalInfo.CreatedTimeNano != nil {
							assert.NotNil(t, copiedInfo.CreatedTimeNano)
							assert.Equal(t, *originalInfo.CreatedTimeNano, *copiedInfo.CreatedTimeNano)
							assert.True(t, originalInfo.CreatedTimeNano != copiedInfo.CreatedTimeNano, "CreatedTimeNano pointers should be different")
						}
					}
				}

				// Verify modifications to original don't affect copy
				if len(tt.input.Binaries) > 0 {
					originalLen := len(copied.Binaries)
					tt.input.Binaries["new-bad"] = &BadBinaryInfo{Reason: "new-reason"}
					assert.Equal(t, originalLen, len(copied.Binaries), "modifying original should not affect copy")
					assert.NotContains(t, copied.Binaries, "new-bad")
				}
			}
		})
	}
}

func TestIsAConfigUpdateRequest(t *testing.T) {
	strPtr := func(s string) *string { return &s }
	int32Ptr := func(i int32) *int32 { return &i }
	archivalStatusPtr := func(s ArchivalStatus) *ArchivalStatus { return &s }

	tests := []struct {
		name     string
		request  *UpdateDomainRequest
		expected bool
	}{
		{
			name:     "when the request is empty it should return false",
			request:  &UpdateDomainRequest{},
			expected: false,
		},
		{
			name:     "when only failover fields are set it should return false",
			request:  &UpdateDomainRequest{ActiveClusterName: strPtr("cluster-b")},
			expected: false,
		},
		{
			name:     "when Description is set it should return true",
			request:  &UpdateDomainRequest{Description: strPtr("new desc")},
			expected: true,
		},
		{
			name:     "when OwnerEmail is set it should return true",
			request:  &UpdateDomainRequest{OwnerEmail: strPtr("owner@example.com")},
			expected: true,
		},
		{
			name:     "when Data is set it should return true",
			request:  &UpdateDomainRequest{Data: map[string]string{"k": "v"}},
			expected: true,
		},
		{
			name:     "when EmitMetric is set it should return true",
			request:  &UpdateDomainRequest{EmitMetric: func() *bool { b := true; return &b }()},
			expected: true,
		},
		{
			name:     "when WorkflowExecutionRetentionPeriodInDays is set it should return true",
			request:  &UpdateDomainRequest{WorkflowExecutionRetentionPeriodInDays: int32Ptr(7)},
			expected: true,
		},
		{
			name:     "when BadBinaries is set it should return true",
			request:  &UpdateDomainRequest{BadBinaries: &BadBinaries{}},
			expected: true,
		},
		{
			name:     "when HistoryArchivalStatus is set it should return true",
			request:  &UpdateDomainRequest{HistoryArchivalStatus: archivalStatusPtr(ArchivalStatusEnabled)},
			expected: true,
		},
		{
			name:     "when HistoryArchivalURI is set it should return true",
			request:  &UpdateDomainRequest{HistoryArchivalURI: strPtr("s3://bucket/history")},
			expected: true,
		},
		{
			name:     "when VisibilityArchivalStatus is set it should return true",
			request:  &UpdateDomainRequest{VisibilityArchivalStatus: archivalStatusPtr(ArchivalStatusEnabled)},
			expected: true,
		},
		{
			name:     "when VisibilityArchivalURI is set it should return true",
			request:  &UpdateDomainRequest{VisibilityArchivalURI: strPtr("s3://bucket/visibility")},
			expected: true,
		},
		{
			name:     "when DeleteBadBinary is set it should return true",
			request:  &UpdateDomainRequest{DeleteBadBinary: strPtr("checksum")},
			expected: true,
		},
		{
			name: "when both a failover field and Data are set it should return true",
			request: &UpdateDomainRequest{
				ActiveClusterName: strPtr("cluster-b"),
				Data:              map[string]string{"k": "v"},
			},
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.expected, tt.request.IsAConfigUpdateRequest())
		})
	}
}

func TestImportWorkflowExecutionTypes_Getters(t *testing.T) {
	execution := &WorkflowExecution{WorkflowID: "workflow-id", RunID: "run-id"}
	reusePolicy := WorkflowIDReusePolicyRejectDuplicate
	timeout := int32(10)
	startParameters := &ImportWorkflowStartParameters{
		SourceExecution:                 execution,
		ImportLastEventID:               5,
		RequestID:                       "request-id",
		WorkflowIDReusePolicy:           &reusePolicy,
		ForceRestart:                    true,
		TaskList:                        "task-list",
		WorkflowExecutionTimeoutSeconds: &timeout,
		ExportVersion:                   1,
	}
	assert.Equal(t, execution, startParameters.GetSourceExecution())
	assert.Equal(t, int64(5), startParameters.GetImportLastEventID())
	assert.Equal(t, "request-id", startParameters.GetRequestID())
	assert.Equal(t, reusePolicy, startParameters.GetWorkflowIDReusePolicy())
	assert.True(t, startParameters.GetForceRestart())
	assert.Equal(t, "task-list", startParameters.GetTaskList())
	assert.Equal(t, timeout, startParameters.GetWorkflowExecutionTimeoutSeconds())
	assert.Equal(t, int32(1), startParameters.GetExportVersion())

	var nilStartParameters *ImportWorkflowStartParameters
	assert.Nil(t, nilStartParameters.GetSourceExecution())
	assert.Zero(t, nilStartParameters.GetImportLastEventID())
	assert.Empty(t, nilStartParameters.GetRequestID())
	assert.Zero(t, nilStartParameters.GetWorkflowIDReusePolicy())
	assert.False(t, nilStartParameters.GetForceRestart())
	assert.Empty(t, nilStartParameters.GetTaskList())
	assert.Zero(t, nilStartParameters.GetWorkflowExecutionTimeoutSeconds())
	assert.Zero(t, nilStartParameters.GetExportVersion())

	importRequest := &ImportWorkflowExecutionRequest{
		Domain:          "domain",
		WorkflowID:      "workflow-id",
		HistoryBatches:  []*DataBlob{{Data: []byte("data")}},
		PageToken:       []byte("token"),
		StartParameters: startParameters,
	}
	assert.Equal(t, "domain", importRequest.GetDomain())
	assert.Equal(t, "workflow-id", importRequest.GetWorkflowID())
	assert.Equal(t, importRequest.HistoryBatches, importRequest.GetHistoryBatches())
	assert.Equal(t, []byte("token"), importRequest.GetPageToken())
	assert.Equal(t, startParameters, importRequest.GetStartParameters())

	var nilImportRequest *ImportWorkflowExecutionRequest
	assert.Empty(t, nilImportRequest.GetDomain())
	assert.Empty(t, nilImportRequest.GetWorkflowID())
	assert.Nil(t, nilImportRequest.GetHistoryBatches())
	assert.Nil(t, nilImportRequest.GetPageToken())
	assert.Nil(t, nilImportRequest.GetStartParameters())

	importResponse := &ImportWorkflowExecutionResponse{
		Execution:   execution,
		PageToken:   []byte("token"),
		NextEventID: 6,
	}
	assert.Equal(t, execution, importResponse.GetExecution())
	assert.Equal(t, []byte("token"), importResponse.GetPageToken())
	assert.Equal(t, int64(6), importResponse.GetNextEventID())

	var nilImportResponse *ImportWorkflowExecutionResponse
	assert.Nil(t, nilImportResponse.GetExecution())
	assert.Nil(t, nilImportResponse.GetPageToken())
	assert.Zero(t, nilImportResponse.GetNextEventID())

	completeRequest := &CompleteImportWorkflowExecutionRequest{
		Domain:     "domain",
		WorkflowID: "workflow-id",
		PageToken:  []byte("token"),
	}
	assert.Equal(t, "domain", completeRequest.GetDomain())
	assert.Equal(t, "workflow-id", completeRequest.GetWorkflowID())
	assert.Equal(t, []byte("token"), completeRequest.GetPageToken())

	var nilCompleteRequest *CompleteImportWorkflowExecutionRequest
	assert.Empty(t, nilCompleteRequest.GetDomain())
	assert.Empty(t, nilCompleteRequest.GetWorkflowID())
	assert.Nil(t, nilCompleteRequest.GetPageToken())

	completeResponse := &CompleteImportWorkflowExecutionResponse{Execution: execution}
	assert.Equal(t, execution, completeResponse.GetExecution())

	var nilCompleteResponse *CompleteImportWorkflowExecutionResponse
	assert.Nil(t, nilCompleteResponse.GetExecution())
}

func TestHistoryEvent_IsWorkflowCloseEventAndIsExportStopEvent(t *testing.T) {
	tests := map[string]struct {
		event         *HistoryEvent
		wantClose     bool
		wantExportEnd bool
	}{
		"completed":               {event: &HistoryEvent{EventType: EventTypeWorkflowExecutionCompleted.Ptr()}, wantClose: true, wantExportEnd: true},
		"failed":                  {event: &HistoryEvent{EventType: EventTypeWorkflowExecutionFailed.Ptr()}, wantClose: true, wantExportEnd: true},
		"timed out":               {event: &HistoryEvent{EventType: EventTypeWorkflowExecutionTimedOut.Ptr()}, wantClose: true, wantExportEnd: true},
		"canceled":                {event: &HistoryEvent{EventType: EventTypeWorkflowExecutionCanceled.Ptr()}, wantClose: true, wantExportEnd: true},
		"terminated":              {event: &HistoryEvent{EventType: EventTypeWorkflowExecutionTerminated.Ptr()}, wantClose: true, wantExportEnd: true},
		"continued as new":        {event: &HistoryEvent{EventType: EventTypeWorkflowExecutionContinuedAsNew.Ptr()}, wantClose: true, wantExportEnd: true},
		"decision task started":   {event: &HistoryEvent{EventType: EventTypeDecisionTaskStarted.Ptr()}, wantExportEnd: true},
		"decision task timed out": {event: &HistoryEvent{EventType: EventTypeDecisionTaskTimedOut.Ptr()}, wantExportEnd: true},
		"decision task failed":    {event: &HistoryEvent{EventType: EventTypeDecisionTaskFailed.Ptr()}, wantExportEnd: true},
		"decision task scheduled": {event: &HistoryEvent{EventType: EventTypeDecisionTaskScheduled.Ptr()}},
		"decision task completed": {event: &HistoryEvent{EventType: EventTypeDecisionTaskCompleted.Ptr()}},
		"workflow started":        {event: &HistoryEvent{EventType: EventTypeWorkflowExecutionStarted.Ptr()}},
		"activity task scheduled": {event: &HistoryEvent{EventType: EventTypeActivityTaskScheduled.Ptr()}},
		"nil event":               {event: nil},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.wantClose, tc.event.IsWorkflowCloseEvent())
			assert.Equal(t, tc.wantExportEnd, tc.event.IsExportStopEvent())
		})
	}
}

func TestHistoryEvent_HasAttributes(t *testing.T) {
	// the event types by name, until String has no name for the value
	eventTypes := map[string]EventType{}
	for i := EventType(0); !strings.HasPrefix(i.String(), "EventType("); i++ {
		eventTypes[i.String()] = i
	}

	// each attributes field of the event must have its event type, and the event type must need that field
	eventType := reflect.TypeOf(HistoryEvent{})
	attributeFields := 0
	for i := 0; i < eventType.NumField(); i++ {
		field := eventType.Field(i)
		name, ok := strings.CutSuffix(field.Name, "EventAttributes")
		if !ok {
			continue
		}
		attributeFields++
		t.Run(name, func(t *testing.T) {
			eventTypeValue, ok := eventTypes[name]
			require.True(t, ok, "no event type for the field %v", field.Name)

			event := &HistoryEvent{EventType: eventTypeValue.Ptr()}
			assert.False(t, event.HasAttributes(), "no attributes")

			reflect.ValueOf(event).Elem().Field(i).Set(reflect.New(field.Type.Elem()))
			assert.True(t, event.HasAttributes(), "has attributes")
		})
	}
	assert.Equal(t, len(eventTypes), attributeFields, "each event type must have an attributes field")

	tests := map[string]struct {
		event *HistoryEvent
	}{
		"no attributes: nil event": {event: nil},
		"no attributes: no event type": {
			event: &HistoryEvent{WorkflowExecutionStartedEventAttributes: &WorkflowExecutionStartedEventAttributes{}},
		},
		"no attributes: attributes of another event type": {
			event: &HistoryEvent{
				EventType:                               EventTypeActivityTaskScheduled.Ptr(),
				WorkflowExecutionStartedEventAttributes: &WorkflowExecutionStartedEventAttributes{},
			},
		},
		"no attributes: unknown event type": {event: &HistoryEvent{EventType: EventType(1000).Ptr()}},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assert.False(t, tc.event.HasAttributes())
		})
	}
}
