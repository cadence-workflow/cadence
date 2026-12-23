package history

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	apiv1 "github.com/uber/cadence-idl/go/proto/api/v1"
	"go.uber.org/cadence/.gen/go/cadence/workflowserviceclient"
	"go.uber.org/cadence/client"
	"go.uber.org/cadence/compatibility"
	"go.uber.org/cadence/worker"
	"go.uber.org/yarpc"
	"go.uber.org/yarpc/transport/grpc"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
	"github.com/uber/cadence/common/log/testlogger"
	"github.com/uber/cadence/common/persistence"
	pt "github.com/uber/cadence/common/persistence/persistence-tests"
	"github.com/uber/cadence/common/service"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/host"
	"github.com/uber/cadence/service/history/simulation"
	"github.com/uber/cadence/simulation/history/workflow"

	_ "github.com/uber/cadence/common/persistence/nosql/nosqlplugin/cassandra" // register cassandra plugin for tests
)

const (
	defaultTestCase = "testdata/history_simulation_default.yaml"
)

type HistorySimulationSuite struct {
	*require.Assertions
	*host.IntegrationBase
	wfService workflowserviceclient.Interface
	wfClient  client.Client
	worker    worker.Worker
	taskList  string
}

func TestHistorySimulation(t *testing.T) {
	flag.Parse()

	confPath := os.Getenv("HISTORY_SIMULATION_CONFIG")
	if confPath == "" {
		confPath = defaultTestCase
	}
	clusterConfig, err := host.GetTestClusterConfig(confPath)
	if err != nil {
		t.Fatalf("failed creating cluster config from %s, err: %v", confPath, err)
	}
	testCluster := host.NewTestPersistenceConfig(t)

	s := new(HistorySimulationSuite)
	params := host.IntegrationBaseParams{
		PersistenceConfig: testCluster,
		TestClusterConfig: clusterConfig,
	}
	s.IntegrationBase = host.NewIntegrationBase(params)
	suite.Run(t, s)
}

func (s *HistorySimulationSuite) SetupSuite() {
	s.SetupLogger()
	// the history hosts run in this process, so the test checks their events itself
	simulation.StartRecording()

	s.Logger.Info("Running integration test against test cluster")
	clusterMetadata := host.NewClusterMetadata(s.T(), s.TestClusterConfig)
	dc := *persistence.NewDefaultDynamicConfiguration()
	dc.EnableCassandraAllConsistencyLevelDelete = dynamicproperties.GetBoolPropertyFn(true)
	dc.EnableHistoryTaskDualWriteMode = dynamicproperties.GetBoolPropertyFn(true)
	params := pt.TestBaseParams{
		PersistenceConfig:    s.PersistenceConfig,
		ClusterMetadata:      &clusterMetadata,
		DynamicConfiguration: &dc,
	}
	cluster, err := host.NewCluster(s.T(), s.TestClusterConfig, s.Logger, params)
	s.Require().NoError(err)
	s.TestCluster = cluster
	s.Engine = s.TestCluster.GetFrontendClient()
	s.AdminClient = s.TestCluster.GetAdminClient()

	s.DomainName = s.RandomizeStr("integration-test-domain")
	s.Require().NoError(s.RegisterDomain(s.DomainName, 1, types.ArchivalStatusDisabled, "", types.ArchivalStatusDisabled, "", nil))

	time.Sleep(2 * time.Second)

	s.wfService = s.buildServiceClient()
	s.wfClient = client.NewClient(s.wfService, s.DomainName, nil)

	s.taskList = "history-simulation-tasklist"
	s.worker = worker.New(s.wfService, s.DomainName, s.taskList, worker.Options{})
	workflow.RegisterWorker(s.worker)
	if err := s.worker.Start(); err != nil {
		s.Logger.Fatal("Error when start worker", tag.Error(err))
	} else {
		s.Logger.Info("Worker started")
	}
}

func (s *HistorySimulationSuite) buildServiceClient() workflowserviceclient.Interface {
	cadenceClientName := "cadence-client"
	hostPort := "127.0.0.1:7114" // use grpc port
	if host.TestFlags.FrontendAddr != "" {
		hostPort = host.TestFlags.FrontendAddr
	}
	ch := grpc.NewTransport(
		grpc.ServerMaxRecvMsgSize(32*1024*1024),
		grpc.ClientMaxRecvMsgSize(32*1024*1024),
	)

	dispatcher := yarpc.NewDispatcher(yarpc.Config{
		Name: cadenceClientName,
		Outbounds: yarpc.Outbounds{
			service.Frontend: {Unary: ch.NewSingleOutbound(hostPort)},
		},
	})
	if err := dispatcher.Start(); err != nil {
		s.Logger.Fatal("Failed to create outbound transport channel", tag.Error(err))
	}
	cc := dispatcher.ClientConfig(service.Frontend)
	return compatibility.NewThrift2ProtoAdapter(
		compatibility.AdapterClients{
			Domain:     apiv1.NewDomainAPIYARPCClient(cc),
			Workflow:   apiv1.NewWorkflowAPIYARPCClient(cc),
			Worker:     apiv1.NewWorkerAPIYARPCClient(cc),
			Visibility: apiv1.NewVisibilityAPIYARPCClient(cc),
			Schedule:   apiv1.NewScheduleAPIYARPCClient(cc),
		},
	)
}

// HandleStats turns off the IntegrationBase test time limits for every simulation scenario, because a simulation
// runs for minutes by design.
func (s *HistorySimulationSuite) HandleStats(string, *suite.SuiteInformation) {}

// SetupLogger logs at info level in every simulation scenario, because at debug level a shard chaos scenario
// writes about 4 GB of logs. The simulation events don't go through the logger, so the test still gets all of them.
func (s *HistorySimulationSuite) SetupLogger() {
	z := testlogger.NewZap(s.T()).WithOptions(zap.IncreaseLevel(zapcore.InfoLevel))
	s.Logger = log.NewLogger(z, log.WithSampleFunc(func(int) bool { return true }))
}

func (s *HistorySimulationSuite) SetupTest() {
	s.Assertions = require.New(s.T())
}

func (s *HistorySimulationSuite) TearDownSuite() {
	s.worker.Stop()
	// Sleep for a while to ensure all metrics are emitted/scraped by prometheus
	time.Sleep(5 * time.Second)
	s.TearDownBaseSuite()
}

func (s *HistorySimulationSuite) getSimulationConfig() host.HistorySimulationConfig {
	cfg := s.TestClusterConfig.HistoryConfig.SimulationConfig

	if cfg.NumWorkflows == 0 {
		cfg.NumWorkflows = 100
	}

	if cfg.Timeout == 0 {
		cfg.Timeout = 5 * time.Minute
	}

	if cfg.SleepAfterAllWorkflows == 0 {
		cfg.SleepAfterAllWorkflows = 120 * time.Second
	}

	if cfg.WorkflowTimeout == 0 {
		cfg.WorkflowTimeout = 120 * time.Second
	}

	// a zero interval would make newChaosSchedule loop forever
	s.Require().True(cfg.Chaos.Duration == 0 || cfg.Chaos.ActionInterval > 0, "chaos needs a positive actioninterval")
	seed, err := chaosSeed(cfg.Chaos.Seed)
	s.Require().NoError(err, "invalid HISTORY_SIMULATION_CHAOS_SEED")
	cfg.Chaos.Seed = seed

	return cfg
}

func (s *HistorySimulationSuite) TestHistorySimulation() {

	cfg := s.getSimulationConfig()

	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout)
	chaosDone := make(chan struct{})
	// cancel also stops the chaos. Wait for it, so that a failed test doesn't tear down the cluster under it.
	defer func() {
		cancel()
		<-chaosDone
	}()
	go func() {
		defer close(chaosDone)
		if cfg.Chaos.Duration > 0 {
			s.runChaos(ctx, cfg.Chaos)
		}
	}()

	var runs []client.WorkflowRun
	for i := 0; i < cfg.NumWorkflows; i++ {
		workflowOptions := client.StartWorkflowOptions{
			TaskList:                        s.taskList,
			ExecutionStartToCloseTimeout:    cfg.WorkflowTimeout,
			DecisionTaskStartToCloseTimeout: 5 * time.Second,
		}
		we, err := s.wfClient.ExecuteWorkflow(ctx, workflowOptions, workflow.SimulationWorkflow, cfg.NumWorkflowSleeps, cfg.WorkflowLeftoverTimer)
		// fail the test instead of exiting, so the suite tears down and the test still checks the events
		s.NoError(err, "failed to start a workflow")
		s.NotNil(we)
		s.True(we.GetRunID() != "")
		s.Logger.Info("successfully start a workflow", tag.WorkflowID(we.GetID()), tag.WorkflowRunID(we.GetRunID()))
		runs = append(runs, we)
		time.Sleep(cfg.SleepBetweenWorkflowStarts)
	}
	<-chaosDone
	var notCompleted []string
	for _, we := range runs {
		if err := we.Get(ctx, nil); err != nil {
			notCompleted = append(notCompleted, fmt.Sprintf("%s: %v", we.GetID(), err))
		}
	}

	time.Sleep(cfg.SleepAfterAllWorkflows)
	// lost tasks first, because they are the usual cause of workflows that did not complete
	s.checkLostTasks(cfg)
	s.Assert().Empty(notCompleted, "workflows did not complete")
}

// checkLostTasks fails the test if a task due before the last event never ran, and prints the timelines of the first
// lostTaskTimelines lost tasks. With chaos the cutoff is lostTaskChaosMargin earlier, because a shard that moved in
// the last seconds may still be loading, and its due tasks are still in flight.
func (s *HistorySimulationSuite) checkLostTasks(cfg host.HistorySimulationConfig) {
	events := simulation.RecordedEvents()
	var cutoff time.Time
	for _, e := range events {
		if e.EventTime.After(cutoff) {
			cutoff = e.EventTime
		}
	}
	if cfg.Chaos.Duration > 0 {
		cutoff = cutoff.Add(-lostTaskChaosMargin)
	}
	lost := findLostTasks(events, cutoff)
	if len(lost) == 0 {
		return
	}

	var b strings.Builder
	fmt.Fprintf(&b, "LOST TASKS: %d tasks were due before %s but never ran.\n", len(lost), cutoff.UTC().Format(time.RFC3339))
	if cfg.Chaos.Duration > 0 {
		fmt.Fprintf(&b, "Chaos seed: %d. Run again with HISTORY_SIMULATION_CHAOS_SEED=%d for the same host stops and starts.\n",
			cfg.Chaos.Seed, cfg.Chaos.Seed)
	}
	fmt.Fprintf(&b, "Timelines of the first %d (times are UTC):\n", lostTaskTimelines)
	for _, t := range lost[:min(lostTaskTimelines, len(lost))] {
		b.WriteString(lostTaskTimeline(events, t))
	}
	s.Assert().Fail(b.String())
}
