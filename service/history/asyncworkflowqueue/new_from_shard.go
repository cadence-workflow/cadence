package asyncworkflowqueue

import (
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/shard"
)

// NewConsumerFromShard builds the per-shard queue consumer from the shard's resources.
// The active processor resolves the engine through shard.GetEngine on every call, so the consumer must be
// constructed after shard.SetEngine; nothing is read from the engine at construction time.
func NewConsumerFromShard(shard shard.Context, scheduler Scheduler, cfg *config.Config) Consumer {
	logger := shard.GetLogger()
	metricsClient := shard.GetMetricsClient()
	// Same shard tag as the consumer's own scope so processor and consumer counters line up.
	scope := metricsClient.Scope(metrics.AsyncWorkflowQueueConsumerScope, metrics.ShardIDTag(shard.GetShardID()))
	currentCluster := shard.GetClusterMetadata().GetCurrentClusterName()
	processor := NewProcessorWrapper(
		currentCluster,
		shard.GetActiveClusterManager(),
		NewActiveProcessor(shard.GetEngine, shard.GetTimeSource(), scope),
		NewForwardProcessor(shard.GetService().GetClientBean(), scope),
		logger,
	)
	return NewConsumer(ConsumerParams{
		ShardID:        shard.GetShardID(),
		CurrentCluster: currentCluster,
		RangeID:        shard.GetRangeID,
		Manager:        shard.GetService().GetAsyncWorkflowQueueManager(),
		Scheduler:      scheduler,
		Decoder:        NewDecoder(shard.GetDomainCache().GetDomainID),
		Processor:      processor,
		Enabled:        cfg.AsyncWorkflowQueueConsumerEnabled,
		PollInterval:   cfg.AsyncWorkflowQueuePollInterval,
		CommitInterval: cfg.AsyncWorkflowQueueCommitInterval,
		PageSize:       cfg.AsyncWorkflowQueuePageSize,
		TimeSource:     shard.GetTimeSource(),
		MetricsClient:  metricsClient,
		Logger:         logger,
	})
}
