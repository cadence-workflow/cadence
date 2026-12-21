// Copyright (c) 2020 Uber Technologies, Inc.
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

package execution

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"github.com/uber-go/tally"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common/cache"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/metrics/mocks"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/shard"
)

const (
	_testDomain = "testDomain"
)

func createTestConfig() *config.Config {
	return &config.Config{
		EnableShardIDMetrics:                  dynamicproperties.GetBoolPropertyFn(true),
		LargeShardHistoryBlobMetricThreshold:  dynamicproperties.GetIntPropertyFn(1024 * 1024 * 5),    // 5 MB
		BlobSizeLimitWarn:                     func(domainName string) int { return 1024 * 1024 * 5 }, // 5 MB
		LargeShardHistoryEventMetricThreshold: dynamicproperties.GetIntPropertyFn(1500),
		HistoryCountLimitWarn:                 func(domainName string) int { return 1500 },
		LargeShardHistorySizeMetricThreshold:  dynamicproperties.GetIntPropertyFn(1024 * 1024 * 2),    // 2 MB
		HistorySizeLimitWarn:                  func(domainName string) int { return 1024 * 1024 * 2 }, // 2 MB
		SampleLoggingRate:                     dynamicproperties.GetIntPropertyFn(100),
	}
}

func TestEmitLargeWorkflowShardIDStats(t *testing.T) {
	tests := []struct {
		name               string
		blobSize           int64
		oldHistoryCount    int64
		oldHistorySize     int64
		newHistoryCount    int64
		shardConfig        *config.Config
		stats              *persistence.ExecutionStats
		loggerExpectations func(logger *log.MockLogger)
		assertMetrics      func(t *testing.T, snapshot tally.Snapshot)
	}{
		{
			name:            "Blob size exceeds threshold",
			blobSize:        1024 * 1024 * 10, // 10 MB
			oldHistoryCount: 1000,
			oldHistorySize:  1024 * 500, // 0.5 MB
			newHistoryCount: 100,
			stats: &persistence.ExecutionStats{
				HistorySize: 0,
			},
			shardConfig: createTestConfig(),
			loggerExpectations: func(logger *log.MockLogger) {
				logger.EXPECT().SampleInfo("Workflow writing a large blob", 100, gomock.Any())
			},
			assertMetrics: func(t *testing.T, snapshot tally.Snapshot) {
				countersSnapshot := snapshot.Counters()

				require.Contains(t, countersSnapshot, "test.large_history_blob_count+domain=testDomain,operation=LargeExecutionBlobShard,shard_id=1")

				assert.Equal(t, int64(1), countersSnapshot["test.large_history_blob_count+domain=testDomain,operation=LargeExecutionBlobShard,shard_id=1"].Value())
			},
		},
		{
			name:            "History old size and old count already exceeds threshold",
			blobSize:        1024 * 1024 * 10, // 10 MB
			oldHistoryCount: 1500,
			oldHistorySize:  1024 * 1024 * 2, // 0.5 MB
			newHistoryCount: 2000,
			stats: &persistence.ExecutionStats{
				HistorySize: 1024 * 1024 * 3,
			},
			shardConfig: createTestConfig(),
			loggerExpectations: func(logger *log.MockLogger) {
				logger.EXPECT().SampleInfo("Workflow writing a large blob", 100, gomock.Any())
			},
			assertMetrics: func(t *testing.T, snapshot tally.Snapshot) {
				countersSnapshot := snapshot.Counters()

				require.NotContains(t, countersSnapshot, "test.large_history_event_count+domain=testDomain,operation=LargeExecutionCountShard,shard_id=1")
				require.NotContains(t, countersSnapshot, "test.large_history_size_count+domain=testDomain,operation=LargeExecutionSizeShard,shard_id=1")
			},
		},
		{
			name:            "History old size and old count already exceeds threshold",
			blobSize:        1024 * 1024 * 10, // 10 MB
			oldHistoryCount: 1500,
			oldHistorySize:  1024 * 1024 * 2, // 0.5 MB
			newHistoryCount: 2000,
			stats: &persistence.ExecutionStats{
				HistorySize: 1024 * 1024 * 3,
			},
			shardConfig: createTestConfig(),
			loggerExpectations: func(logger *log.MockLogger) {
				logger.EXPECT().SampleInfo("Workflow writing a large blob", 100, gomock.Any())
			},
			assertMetrics: func(t *testing.T, snapshot tally.Snapshot) {
				countersSnapshot := snapshot.Counters()

				require.NotContains(t, countersSnapshot, "test.large_history_event_count+domain=testDomain,operation=LargeExecutionCountShard,shard_id=1")
				require.NotContains(t, countersSnapshot, "test.large_history_size_count+domain=testDomain,operation=LargeExecutionSizeShard,shard_id=1")
			},
		},
		{
			name:            "History count and size within threshold",
			blobSize:        1024 * 500, // 0.5 MB
			oldHistoryCount: 500,
			oldHistorySize:  1024 * 1024, // 1 MB
			newHistoryCount: 800,
			stats:           &persistence.ExecutionStats{},
			shardConfig:     createTestConfig(),
		},
		{
			name:            "Metrics disabled",
			blobSize:        1024 * 1024 * 10, // 10 MB
			oldHistoryCount: 1000,
			oldHistorySize:  1024 * 1024 * 2, // 2 MB
			newHistoryCount: 2000,
			shardConfig: &config.Config{
				EnableShardIDMetrics: dynamicproperties.GetBoolPropertyFn(false),
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mockCtrl := gomock.NewController(t)
			defer mockCtrl.Finish()

			mockShard := shard.NewMockContext(mockCtrl)
			metricScope := tally.NewTestScope("test", make(map[string]string))
			mockMetricsClient := metrics.NewClient(metricScope, metrics.History, metrics.MigrationConfig{})
			mockLogger := log.NewMockLogger(gomock.NewController(t))
			mockDomainCache := cache.NewMockDomainCache(mockCtrl)
			context := &contextImpl{
				shard:         mockShard,
				metricsClient: mockMetricsClient,
				logger:        mockLogger,
				stats:         tc.stats,
			}
			mockShard.EXPECT().GetShardID().Return(1).AnyTimes()
			mockShard.EXPECT().GetDomainCache().Return(mockDomainCache).AnyTimes()
			mockDomainCache.EXPECT().GetDomainName(gomock.Any()).Return(_testDomain, nil).AnyTimes()
			mockShard.EXPECT().GetConfig().Return(tc.shardConfig).AnyTimes()

			if tc.loggerExpectations != nil {
				tc.loggerExpectations(mockLogger)
			}

			context.emitLargeWorkflowShardIDStats(tc.blobSize, tc.oldHistoryCount, tc.oldHistorySize, tc.newHistoryCount)

			if tc.assertMetrics != nil {
				tc.assertMetrics(t, metricScope.Snapshot())
			}
		})
	}
}

func TestEmitWorkflowHistoryStats(t *testing.T) {

	mockMetricsClient := new(mocks.Client)
	mockScope := new(mocks.Scope)

	mockMetricsClient.On("Scope", mock.Anything, mock.Anything).Return(mockScope)

	mockScope.On("RecordTimer", mock.Anything, mock.Anything).Return()
	mockScope.On("IntExponentialHistogram", mock.Anything, mock.Anything).Return()

	domainName := "testDomain"
	historySize := 2048
	historyCount := 150

	emitWorkflowHistoryStats(mockMetricsClient, domainName, historySize, historyCount)

	mockMetricsClient.AssertExpectations(t)
	mockScope.AssertExpectations(t)
}

func TestEmitWorkflowExecutionStats(t *testing.T) {
	tests := []struct {
		name        string
		domainName  string
		stats       *persistence.MutableStateStats
		historySize int64
		expectCalls bool
	}{
		{
			name:       "With valid stats",
			domainName: "testDomain",
			stats: &persistence.MutableStateStats{
				MutableStateSize: 1024,
				ActivityInfoSize: 256,
				TimerInfoSize:    128,
			},
			historySize: 2048,
			expectCalls: true,
		},
		{
			name:        "Nil stats",
			domainName:  "testDomain",
			stats:       nil,
			historySize: 2048,
			expectCalls: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {

			mockMetricsClient := new(mocks.Client)
			mockScope := new(mocks.Scope)

			if tc.expectCalls {
				mockMetricsClient.On("Scope", metrics.ExecutionSizeStatsScope, mock.Anything).Return(mockScope)
				mockMetricsClient.On("Scope", metrics.ExecutionCountStatsScope, mock.Anything).Return(mockScope)
				mockScope.On("RecordTimer", mock.AnythingOfType("metrics.MetricIdx"), mock.AnythingOfType("time.Duration")).Return().Times(14)
				mockScope.On("IntExponentialHistogram", mock.AnythingOfType("metrics.MetricIdx"), mock.AnythingOfType("int")).Return().Times(14)
			} else {
				mockScope.AssertNotCalled(t, "RecordTimer")
			}

			emitWorkflowExecutionStats(mockMetricsClient, tc.domainName, tc.stats, tc.historySize)

			mockMetricsClient.AssertExpectations(t)
			mockScope.AssertExpectations(t)
		})
	}
}

func TestEmitWorkflowCompletionStats(t *testing.T) {
	for _, isActive := range []bool{true, false} {
		t.Run(strconv.FormatBool(isActive), func(t *testing.T) {
			scope := tally.NewTestScope("test", map[string]string{})
			event := &types.HistoryEvent{EventType: types.EventTypeWorkflowExecutionFailed.Ptr()}

			mockShard := shard.NewMockContext(gomock.NewController(t))
			mockShard.EXPECT().GetMetricsClient().Return(metrics.NewClient(scope, metrics.History, metrics.MigrationConfig{})).AnyTimes()
			// go through NewContext so the test covers the real emit wiring
			c := NewContext("test-domain-id", types.WorkflowExecution{}, mockShard, nil, log.NewNoop()).(*contextImpl)

			c.emitWorkflowCompletionStatsFn("test-domain", "test-workflow-type", "test-workflow-id", "test-run-id", "test-tasklist", isActive, event)

			counters := scope.Snapshot().Counters()
			require.Len(t, counters, 1)
			for _, c := range counters {
				assert.Equal(t, "test.workflow_failed", c.Name())
				assert.Equal(t, int64(1), c.Value())
				assert.Equal(t, strconv.FormatBool(isActive), c.Tags()["is_active_cluster"])
			}
		})
	}
}
