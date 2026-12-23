package host

import (
	"context"
	"flag"
	"testing"
	"time"

	"github.com/pborman/uuid"
	"github.com/stretchr/testify/require"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/types"
)

// TestStopAndStartHistoryHost stops a history host, checks that the other hosts take its shards and still run
// workflows, and starts the host again.
func TestStopAndStartHistoryHost(t *testing.T) {
	flag.Parse()
	clusterConfig, err := GetTestClusterConfig("testdata/integration_dynamic_membership_cluster.yaml")
	require.NoError(t, err)

	s := NewIntegrationBase(IntegrationBaseParams{
		PersistenceConfig: NewTestPersistenceConfig(t),
		TestClusterConfig: clusterConfig,
	})
	s.SetT(t)
	s.setupSuite()
	defer s.TearDownBaseSuite()

	hosts := s.TestCluster.host.(*cadenceImpl).HistoryHosts()
	numShards := clusterConfig.HistoryConfig.NumHistoryShards
	// ownedShards returns the shards each running host owns, keyed by host address.
	ownedShards := func(running []int) map[string][]int32 {
		owned := map[string][]int32{}
		for _, i := range running {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			resp, err := s.AdminClient.DescribeHistoryHost(ctx, &types.DescribeHistoryHostRequest{HostAddress: common.StringPtr(hosts[i].GetAddress())})
			cancel()
			if err != nil {
				return nil
			}
			owned[hosts[i].GetAddress()] = resp.ShardIDs
		}
		return owned
	}
	// waitForShards waits until the running hosts together own every shard. A shard that moved away may
	// stay open on its old owner for a while, so the hosts can own a shard twice.
	waitForShards := func(running []int) {
		require.Eventually(t, func() bool {
			owned := map[int32]bool{}
			for _, ids := range ownedShards(running) {
				for _, id := range ids {
					owned[id] = true
				}
			}
			return len(owned) == numShards
		}, 30*time.Second, 200*time.Millisecond)
	}
	waitForShards([]int{0, 1, 2})

	s.TestCluster.StopHistoryHost(0)
	waitForShards([]int{1, 2})

	// The workflow has no worker, so it completes by its execution timeout, which needs a history host to fire the timer.
	ctx, cancel := createContext()
	defer cancel()
	workflowID := "dynamic-membership-" + uuid.New()
	we, err := s.Engine.StartWorkflowExecution(ctx, &types.StartWorkflowExecutionRequest{
		RequestID:                           uuid.New(),
		Domain:                              s.DomainName,
		WorkflowID:                          workflowID,
		WorkflowType:                        &types.WorkflowType{Name: "workflow-type"},
		TaskList:                            &types.TaskList{Name: "task-list"},
		ExecutionStartToCloseTimeoutSeconds: common.Int32Ptr(2),
		TaskStartToCloseTimeoutSeconds:      common.Int32Ptr(1),
		Identity:                            "test",
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		resp, err := s.Engine.DescribeWorkflowExecution(ctx, &types.DescribeWorkflowExecutionRequest{
			Domain:    s.DomainName,
			Execution: &types.WorkflowExecution{WorkflowID: workflowID, RunID: we.RunID},
		})
		return err == nil && resp.WorkflowExecutionInfo.CloseStatus != nil
	}, 30*time.Second, 200*time.Millisecond)

	s.TestCluster.StartHistoryHost(0)
	waitForShards([]int{0, 1, 2})
	// hosts 1 and 2 alone can cover every shard, so wait until host 0 has taken some back
	require.Eventually(t, func() bool {
		return len(ownedShards([]int{0})[hosts[0].GetAddress()]) > 0
	}, 30*time.Second, 200*time.Millisecond, "the started host owns shards again")
}
