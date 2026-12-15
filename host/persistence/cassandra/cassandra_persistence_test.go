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

package cassandra

import (
	"testing"
	"time"

	"github.com/pborman/uuid"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/definition"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/persistence/nosql/nosqlplugin/cassandra/gocql"
	"github.com/uber/cadence/common/persistence/nosql/nosqlplugin/cassandra/gocql/public"
	pt "github.com/uber/cadence/common/persistence/persistence-tests"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/environment"
	"github.com/uber/cadence/service/history/config"
	"github.com/uber/cadence/service/history/constants"
	"github.com/uber/cadence/service/history/execution"
	"github.com/uber/cadence/service/history/shard"
	"github.com/uber/cadence/testflags"

	_ "github.com/uber/cadence/common/persistence/nosql/nosqlplugin/cassandra" // register cassandra plugin
)

func TestCassandraHistoryPersistence(t *testing.T) {
	s := new(pt.HistoryV2PersistenceSuite)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraMatchingPersistence(t *testing.T) {
	s := new(pt.MatchingPersistenceSuite)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraDomainPersistence(t *testing.T) {
	s := new(pt.MetadataPersistenceSuiteV2)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraShardPersistence(t *testing.T) {
	s := new(pt.ShardPersistenceSuite)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraAdminPersistence(t *testing.T) {
	s := new(pt.AdminPersistenceSuite)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraShardMigrationPersistence(t *testing.T) {
	s := new(pt.ShardPersistenceSuite)
	s.TestBase = CassandraTestBase(t, func(dc *persistence.DynamicConfiguration) {
		dc.ReadNoSQLShardFromDataBlob = dynamicproperties.GetBoolPropertyFn(true)
	})
	suite.Run(t, s)
}

func TestCassandraVisibilityPersistence(t *testing.T) {
	s := new(pt.DBVisibilityPersistenceSuite)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraExecutionManager(t *testing.T) {
	s := new(pt.ExecutionManagerSuite)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraExecutionManagerWithEventsV2(t *testing.T) {
	s := new(pt.ExecutionManagerSuiteForEventsV2)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraReappliedSignalIDsSurviveLegacyWrite(t *testing.T) {
	base := CassandraTestBase(t)
	defer base.TearDownWorkflowStore()

	ctx := t.Context()
	domainID := uuid.New()
	workflow := types.WorkflowExecution{WorkflowID: "legacy-writer", RunID: uuid.New()}
	sourceRunID := uuid.New()
	createdKey := definition.NewEventReappliedID(sourceRunID, 9, 2)
	updatedKey := definition.NewEventReappliedID(sourceRunID, 10, 2)
	ids := []string{definition.GenerateDeduplicationKey(createdKey), definition.GenerateDeduplicationKey(updatedKey)}
	versionHistories := persistence.NewVersionHistories(persistence.NewVersionHistory(
		[]byte("branch"), []*persistence.VersionHistoryItem{persistence.NewVersionHistoryItem(2, 2)},
	))
	_, err := base.ExecutionManager.CreateWorkflowExecution(ctx, &persistence.CreateWorkflowExecutionRequest{
		ShardID: common.Ptr(base.ShardInfo.ShardID),
		RangeID: base.ShardInfo.RangeID,
		Mode:    persistence.CreateWorkflowModeBrandNew,
		NewWorkflowSnapshot: persistence.WorkflowSnapshot{
			ExecutionInfo: &persistence.WorkflowExecutionInfo{
				DomainID:            domainID,
				WorkflowID:          workflow.WorkflowID,
				RunID:               workflow.RunID,
				FirstExecutionRunID: workflow.RunID,
				CreateRequestID:     uuid.New(),
				TaskList:            "initial",
				State:               persistence.WorkflowStateRunning,
				StartTimestamp:      time.Now().UTC(),
				NextEventID:         3,
				ReappliedSignalIDs:  ids[:1],
			},
			ExecutionStats:   &persistence.ExecutionStats{},
			VersionHistories: versionHistories,
		},
	})
	require.NoError(t, err)

	state, err := base.GetWorkflowExecutionInfo(ctx, domainID, workflow)
	require.NoError(t, err)
	require.Equal(t, ids[:1], state.ExecutionInfo.ReappliedSignalIDs)
	state.ExecutionInfo.ReappliedSignalIDs = ids
	_, err = base.ExecutionManager.UpdateWorkflowExecution(ctx, &persistence.UpdateWorkflowExecutionRequest{
		ShardID: common.Ptr(base.ShardInfo.ShardID),
		RangeID: base.ShardInfo.RangeID,
		Mode:    persistence.UpdateWorkflowModeUpdateCurrent,
		UpdateWorkflowMutation: persistence.WorkflowMutation{
			ExecutionInfo: state.ExecutionInfo, ExecutionStats: state.ExecutionStats,
			VersionHistories: versionHistories, Condition: 3,
		},
	})
	require.NoError(t, err)

	port, err := environment.GetCassandraPort()
	require.NoError(t, err)
	protoVersion, err := environment.GetCassandraProtoVersion()
	require.NoError(t, err)
	store := base.PersistenceConfig.DataStores[base.PersistenceConfig.DefaultStore]
	session, err := gocql.GetRegisteredClient().CreateSession(gocql.ClusterConfig{
		Hosts: environment.GetCassandraAddress(), Port: port, ProtoVersion: protoVersion,
		User: environment.GetCassandraUsername(), Password: environment.GetCassandraPassword(),
		AllowedAuthenticators: environment.GetCassandraAllowedAuthenticators(),
		Keyspace:              store.NoSQL.Keyspace,
		Consistency:           gocql.LocalQuorum, SerialConsistency: gocql.LocalSerial,
		Timeout: 10 * time.Second, ConnectTimeout: 2 * time.Second,
	})
	require.NoError(t, err)
	defer session.Close()

	// A pre-upgrade writer replaces the frozen execution UDT and never writes the separate IDs column.
	// These clustering values select the concrete workflow execution row.
	const legacyUpdate = `UPDATE executions
		SET execution = {domain_id: ?, workflow_id: ?, run_id: ?, task_list: ?, state: ?},
		    next_event_id = ?
		WHERE shard_id = ? AND type = 1 AND domain_id = ? AND workflow_id = ?
		    AND run_id = ? AND visibility_ts = ? AND task_id = -10
		IF next_event_id = ?`
	applied, err := session.Query(legacyUpdate,
		domainID, workflow.WorkflowID, workflow.RunID, "legacy", persistence.WorkflowStateRunning,
		int64(4), base.ShardInfo.ShardID, domainID, workflow.WorkflowID, workflow.RunID,
		time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC), int64(3),
	).WithContext(ctx).MapScanCAS(make(map[string]interface{}))
	require.NoError(t, err)
	require.True(t, applied)

	reloaded, err := base.GetWorkflowExecutionInfo(ctx, domainID, workflow)
	require.NoError(t, err)
	require.Equal(t, "legacy", reloaded.ExecutionInfo.TaskList)
	require.EqualValues(t, 4, reloaded.ExecutionInfo.NextEventID)

	testShard := shard.NewTestContext(t, base.Controller, base.ShardInfo, config.NewForTest())
	defer testShard.Finish(t)
	mutableState := execution.NewMutableStateBuilderWithEventV2(testShard, base.Logger, workflow.RunID, constants.TestLocalDomainEntry)
	mutableState.Load(ctx, reloaded)
	require.True(t, mutableState.IsResourceDuplicated(createdKey))
	require.True(t, mutableState.IsResourceDuplicated(updatedKey))
}

func TestCassandraQueuePersistence(t *testing.T) {
	s := new(pt.QueuePersistenceSuite)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraConfigStorePersistence(t *testing.T) {
	s := new(pt.ConfigStorePersistenceSuite)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraDomainAuditPersistence(t *testing.T) {
	s := new(pt.DomainAuditPersistenceSuite)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraHistoryTaskDLQPersistence(t *testing.T) {
	s := new(pt.HistoryTaskDLQPersistenceSuite)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraSemaphoreMetadataPersistence(t *testing.T) {
	s := new(pt.SemaphoreMetadataPersistenceSuite)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraSemaphoreTokenPersistence(t *testing.T) {
	s := new(pt.SemaphoreTokenPersistenceSuite)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

func TestCassandraSemaphoreTaskPersistence(t *testing.T) {
	s := new(pt.SemaphoreTaskPersistenceSuite)
	s.TestBase = CassandraTestBase(t)
	suite.Run(t, s)
}

// CassandraTestBase creates and sets up a TestBase backed by an external/public Cassandra.
// Optional dcOpts can be used to customize the DynamicConfiguration before the test base is set up.
func CassandraTestBase(t *testing.T, dcOpts ...func(*persistence.DynamicConfiguration)) *pt.TestBase {
	testflags.RequireCassandra(t)
	dc := *persistence.NewDefaultDynamicConfiguration()
	dc.EnableCassandraAllConsistencyLevelDelete = dynamicproperties.GetBoolPropertyFn(true)
	dc.EnableHistoryTaskDualWriteMode = dynamicproperties.GetBoolPropertyFn(true)
	dc.EnableWorkflowTimerTaskCleanup = dynamicproperties.GetBoolPropertyFn(true)
	for _, opt := range dcOpts {
		opt(&dc)
	}
	base := pt.NewTestBase(t, pt.TestBaseParams{
		PersistenceConfig:    pt.SimplePersistenceConfig(t, public.NewTestConfigWithPublicCassandra),
		DynamicConfiguration: &dc,
	})
	base.Setup()
	return base
}
