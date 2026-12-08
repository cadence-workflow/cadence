package cadence

import (
	"context"
	"fmt"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	sharddistributorv1 "github.com/cadence-workflow/shard-manager/.gen/proto/sharddistributor/v1"
	"github.com/pborman/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"github.com/uber-go/tally"
	apiv1 "github.com/uber/cadence-idl/go/proto/api/v1"
	"go.uber.org/fx/fxtest"
	"go.uber.org/mock/gomock"

	matchingClient "github.com/uber/cadence/client/matching"
	"github.com/uber/cadence/common/archiver"
	"github.com/uber/cadence/common/archiver/provider"
	"github.com/uber/cadence/common/cluster"
	"github.com/uber/cadence/common/config"
	"github.com/uber/cadence/common/dynamicconfig"
	"github.com/uber/cadence/common/dynamicconfig/configstore"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/testlogger"
	"github.com/uber/cadence/common/membership"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/persistence"
	pt "github.com/uber/cadence/common/persistence/persistence-tests"
	"github.com/uber/cadence/common/persistence/sql/sqlplugin/sqlite"
	"github.com/uber/cadence/common/resource"
	"github.com/uber/cadence/common/rpc"
	"github.com/uber/cadence/common/service"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/testflags"

	_ "github.com/ncruces/go-sqlite3/driver" // register sqlite3 driver for tests
	_ "github.com/ncruces/go-sqlite3/embed"  // embed sqlite db for tests
)

type ServerSuite struct {
	*require.Assertions
	suite.Suite

	logger log.Logger
}

func TestServerSuite(t *testing.T) {
	suite.Run(t, new(ServerSuite))
}

func (s *ServerSuite) SetupTest() {
	s.Assertions = require.New(s.T())
	s.logger = testlogger.New(s.T())
}

/*
TestServerStartup tests the startup logic for the binary. When this fails, you should be able to reproduce by running "cadence-server start"
It uses SQLite, so it needs no database running.
*/
func (s *ServerSuite) TestServerStartup() {
	cfg, _ := loadDevelopmentConfig(s.T())

	lifecycle := fxtest.NewLifecycle(s.T())

	startServers(s.T(), cfg, dynamicconfig.NewNopCollection())

	timer := time.NewTimer(time.Second * 10)

	<-timer.C
	s.NoError(lifecycle.Stop(context.Background()))
}

// TestServerStartupWithShardManager starts Cadence against a running Shard Manager. It checks that
// Shard Manager assigns a task list to matching, and that frontend routes a request for the task
// list through Shard Manager to matching. See CONTRIBUTING.md for how to run it.
func TestServerStartupWithShardManager(t *testing.T) {
	testflags.RequireShardManager(t)

	cfg, testBase := loadDevelopmentConfig(t)
	require.NotEmpty(t, cfg.ShardDistributorClient.HostPort, "shardDistributorClient.hostPort must be configured")
	require.Len(t, cfg.ShardDistributorMatchingConfig.Namespaces, 1, "shard-distributor-matching must have one namespace")
	namespace := cfg.ShardDistributorMatchingConfig.Namespaces[0].Namespace

	// Matching heartbeats to Shard Manager, and task lists are routed through it, only while they are
	// onboarded. Frontend reports healthy as soon as it has started, so the test can wait for it.
	dcClient := dynamicconfig.NewInMemoryClient()
	require.NoError(t, dcClient.UpdateValue(dynamicproperties.MatchingPercentageOnboardedToShardManager, 100))
	require.NoError(t, dcClient.UpdateValue(dynamicproperties.FrontendWarmupDuration, time.Duration(0)))
	dc := dynamicconfig.NewCollection(dcClient, testlogger.New(t))

	domainName := "shard-manager-startup-test"
	domainID := uuid.New()
	_, err := testBase.DomainManager.CreateDomain(context.Background(), &persistence.CreateDomainRequest{
		Info:   &persistence.DomainInfo{ID: domainID, Name: domainName, Status: persistence.DomainStatusRegistered},
		Config: &persistence.DomainConfig{Retention: 1},
		ReplicationConfig: &persistence.DomainReplicationConfig{
			ActiveClusterName: cfg.ClusterGroupMetadata.CurrentClusterName,
			Clusters:          []*persistence.ClusterReplicationConfig{{ClusterName: cfg.ClusterGroupMetadata.CurrentClusterName}},
		},
	})
	require.NoError(t, err)

	// Task list shards are created on first lookup in an ephemeral namespace, so use a new task list
	// each run. The shard ID is the key that the router and matching use for it: with the default
	// dynamic config the domain ID and name hash into one of NumMatchingShards shards.
	taskList := fmt.Sprintf("shard-manager-startup-test-%d", time.Now().UnixNano())
	shardID, onboarded := matchingClient.NewTaskListDifferentiator(
		metrics.NewNoopMetricsClient(),
		dc.GetBoolProperty(dynamicproperties.MatchingExcludeShortLivedTaskListsFromShardManager),
		dc.GetBoolProperty(dynamicproperties.MatchingShardTaskListsByHashForShardManager),
		dc.GetBoolProperty(dynamicproperties.MatchingHashDomainIDForShardManager),
		dc.GetIntProperty(dynamicproperties.MatchingPercentageOnboardedToShardManager),
		cfg.NumMatchingShards,
	).TaskListShard(domainID, taskList).ShardID()
	require.True(t, onboarded, "the task list should be onboarded to Shard Manager")

	servers := startServers(t, cfg, dc)
	frontend := servers[service.ShortName(service.Frontend)]
	frontendResource, ok := frontend.daemon.(resource.Resource)
	require.True(t, ok, "the frontend service should expose its resource")

	// Wait for frontend to finish starting, so the requests below and the cleanup do not race it.
	publicClient := apiv1.NewMetaAPIYARPCClient(frontendResource.GetDispatcher().ClientConfig(rpc.OutboundPublicClient))
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		resp, err := publicClient.Health(ctx, &apiv1.HealthRequest{})
		if assert.NoError(c, err, "frontend Health") {
			assert.True(c, resp.GetOk(), "frontend is not healthy: %s", resp.GetMessage())
		}
	}, 30*time.Second, 200*time.Millisecond, "frontend did not start")

	matchingRPC := cfg.Services[service.ShortName(service.Matching)].RPC
	matchingIP, err := rpc.GetListenIP(matchingRPC)
	require.NoError(t, err)
	wantMetadata := map[string]string{
		"hostIP":   matchingIP.String(),
		"tchannel": strconv.Itoa(int(matchingRPC.Port)),
		"grpc":     strconv.Itoa(int(matchingRPC.GRPCPort)),
	}

	// Ask Shard Manager directly, over frontend's shard distributor outbound, who owns the shard.
	shardDistributorClient := frontend.createShardDistributorClient(resource.Params{
		RPCFactory: frontend.rpcFactory,
		Logger:     frontend.logger,
	})
	require.NotNil(t, shardDistributorClient, "the shard distributor outbound must be gRPC with a stream outbound")
	var owner string
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		resp, err := shardDistributorClient.GetShardOwner(ctx, &sharddistributorv1.GetShardOwnerRequest{
			Namespace: namespace,
			ShardKey:  shardID,
		})
		if assert.NoError(c, err, "GetShardOwner") &&
			assert.Equal(c, wantMetadata, resp.GetMetadata(), "the owner should be the matching host") {
			owner = resp.GetOwner()
		}
	}, 60*time.Second, 500*time.Millisecond, "matching was not assigned the task list's shard by Shard Manager")
	require.NotEmpty(t, owner)

	// Frontend's task list router, built at startup, must resolve the task list through Shard
	// Manager. The test's peer provider has no members, so the hash ring cannot resolve it.
	wantAddress := net.JoinHostPort(wantMetadata["hostIP"], wantMetadata["tchannel"])
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		host, err := frontendResource.GetTaskListRouter().FromTaskList(domainID, taskList)
		if assert.NoError(c, err, "FromTaskList") {
			assert.Equal(c, wantAddress, host.GetAddress())
			assert.Equal(c, owner, host.Identity())
		}
	}, 30*time.Second, 500*time.Millisecond, "frontend's task list router did not resolve the task list to matching")

	// A request through frontend's matching client must reach matching, and matching must accept it as
	// the owner of the shard.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := frontendResource.GetMatchingClient().DescribeTaskList(ctx, &types.MatchingDescribeTaskListRequest{
			DomainUUID: domainID,
			DescRequest: &types.DescribeTaskListRequest{
				Domain:       domainName,
				TaskList:     &types.TaskList{Name: taskList, Kind: types.TaskListKindNormal.Ptr()},
				TaskListType: types.TaskListTypeDecision.Ptr(),
			},
		})
		assert.NoError(c, err, "DescribeTaskList")
	}, 30*time.Second, 500*time.Millisecond, "matching did not serve the task list through frontend's matching client")
	t.Logf("task list %q in shard %q is owned by executor %q at %s", taskList, shardID, owner, wantAddress)
}

// loadDevelopmentConfig loads config/development.yaml with persistence on new SQLite databases under
// the test's temporary directory.
func loadDevelopmentConfig(t *testing.T) (config.Config, *pt.TestBase) {
	env := "development"
	zone := ""
	rootDir := "../../../"
	configDir := constructPathIfNeed(rootDir, "config")

	t.Logf("Loading config; env=%v,zone=%v,configDir=%v\n", env, zone, configDir)

	var cfg config.Config
	require.NoError(t, config.Load(env, configDir, zone, &cfg), "Config file corrupted.")

	// set up sqlite persistence layer and apply schema to sqlite db
	dbDir := t.TempDir()
	metadata := cluster.GetTestClusterMetadata(true)
	testBase := pt.NewTestBase(t, pt.TestBaseParams{
		PersistenceConfig: pt.SimplePersistenceConfig(t, func() (config.DataStore, error) {
			store, err := sqlite.GetTestConfig()
			store.SQL.DatabaseName = filepath.Join(dbDir, filepath.Base(store.SQL.DatabaseName))
			return store, err
		}),
		ClusterMetadata: &metadata,
	})
	cfg.Persistence = testBase.PersistenceConfig
	testBase.Setup()
	t.Cleanup(testBase.PersistenceFactory.Close)

	t.Logf("config=\n%v\n", cfg.String())

	cfg.DynamicConfig.FileBased.Filepath = constructPathIfNeed(rootDir, cfg.DynamicConfig.FileBased.Filepath)

	require.NoError(t, cfg.ValidateAndFillDefaults(), "config validation failed")
	return cfg, testBase
}

// startServers starts every service but the shard distributor, keyed by short name, and stops them
// when the test ends. dc is used as both the dynamic config and the operational dynamic config.
func startServers(t *testing.T, cfg config.Config, dc *dynamicconfig.Collection) map[string]*server {
	logger := testlogger.New(t)

	// Shard distributor should be tested separately
	distributorShortName := service.ShortName(service.ShardDistributor)
	services := slices.DeleteFunc(service.ShortNames(service.List),
		func(s string) bool {
			return s == distributorShortName
		})

	servers := make(map[string]*server, len(services))
	for _, svc := range services {
		client := dynamicconfig.NewNopClient()
		operationalConfigStore := configstore.NewNopClient()
		rpcParams, err := rpc.NewParams(service.FullName(svc), &cfg, dc, logger, metrics.NewNoopMetricsClient())
		require.NoError(t, err)
		rpcFactory := rpc.NewFactory(logger, rpcParams)
		// Use noop archival for tests - archival is tested separately
		archivalMetadata := archiver.NewArchivalMetadata(
			dc,
			"",
			false,
			"",
			false,
			&archiver.ArchivalDomainDefaults{},
		)
		archiverProvider := provider.NewNoOpArchiverProvider()
		ctrl := gomock.NewController(t)
		mockPeerProvider := membership.NewMockPeerProvider(ctrl)
		mockPeerProvider.EXPECT().Start(gomock.Any()).Return(nil).AnyTimes()
		mockPeerProvider.EXPECT().Stop(gomock.Any()).Return(nil).AnyTimes()
		mockPeerProvider.EXPECT().Subscribe(gomock.Any(), gomock.Any()).Return(nil).AnyTimes()
		mockPeerProvider.EXPECT().WhoAmI().Return(membership.HostInfo{}, nil).AnyTimes()
		mockPeerProvider.EXPECT().GetMembers(gomock.Any()).Return([]membership.HostInfo{}, nil).AnyTimes()
		mockPeerProvider.EXPECT().SelfEvict().Return(nil).AnyTimes()
		server := newServer(svc, cfg, logger, testlogger.NewZap(t), client, dc, operationalConfigStore, dc, tally.NoopScope, metrics.NewNoopMetricsClient(), rpcFactory, mockPeerProvider, archivalMetadata, archiverProvider).(*server)
		servers[svc] = server
		server.Start()
		t.Cleanup(server.Stop)
	}
	return servers
}

func TestSettingGettingZonalIsolationGroupsFromIG(t *testing.T) {
	ctrl := gomock.NewController(t)
	client := dynamicconfig.NewMockClient(ctrl)
	client.EXPECT().GetListValue(dynamicproperties.AllIsolationGroups, gomock.Any()).Return([]interface{}{
		"zone-1", "zone-2",
	}, nil)

	dc := dynamicconfig.NewCollection(client, log.NewNoop())

	assert.NotPanics(t, func() {
		fn := getFromDynamicConfig(resource.Params{
			Logger: log.NewNoop(),
		}, dc)
		out := fn()
		assert.Equal(t, []string{"zone-1", "zone-2"}, out)
	})
}

func TestSettingGettingZonalIsolationGroupsFromIGError(t *testing.T) {
	ctrl := gomock.NewController(t)
	client := dynamicconfig.NewMockClient(ctrl)
	client.EXPECT().GetListValue(dynamicproperties.AllIsolationGroups, gomock.Any()).Return(nil, assert.AnError)
	dc := dynamicconfig.NewCollection(client, log.NewNoop())

	assert.NotPanics(t, func() {
		getFromDynamicConfig(resource.Params{
			Logger: log.NewNoop(),
		}, dc)()
	})
}
