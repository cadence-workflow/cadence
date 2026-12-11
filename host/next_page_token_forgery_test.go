package host

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/pborman/uuid"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
)

func (s *IntegrationSuite) TestNextPageTokenForgery_CrossDomainHistoryLeak() {
	marker := "victim-secret-" + uuid.New()

	victimWorkflowID := s.RandomizeStr("npt-forgery-victim")
	wt := &types.WorkflowType{Name: "npt-forgery-workflow-type"}
	tl := &types.TaskList{Name: s.RandomizeStr("npt-forgery-tasklist")}

	startReq := &types.StartWorkflowExecutionRequest{
		RequestID:                           uuid.New(),
		Domain:                              s.DomainName,
		WorkflowID:                          victimWorkflowID,
		WorkflowType:                        wt,
		TaskList:                            tl,
		Input:                               []byte(marker),
		ExecutionStartToCloseTimeoutSeconds: common.Int32Ptr(100),
		TaskStartToCloseTimeoutSeconds:      common.Int32Ptr(10),
		Identity:                            "npt-forgery-test",
	}
	ctx, cancel := createContext()
	defer cancel()
	_, err := s.Engine.StartWorkflowExecution(ctx, startReq)
	s.Require().NoError(err)

	ctx2, cancel2 := createContext()
	defer cancel2()
	describeResp, err := s.AdminClient.DescribeWorkflowExecution(ctx2, &types.AdminDescribeWorkflowExecutionRequest{
		Domain: s.DomainName,
		Execution: &types.WorkflowExecution{
			WorkflowID: victimWorkflowID,
		},
	})
	s.Require().NoError(err)

	var ms persistence.WorkflowMutableState
	s.Require().NoError(json.Unmarshal([]byte(describeResp.GetMutableStateInDatabase()), &ms))

	victimBranchToken := ms.ExecutionInfo.BranchToken
	if ms.VersionHistories != nil {
		currentVH, err := ms.VersionHistories.GetCurrentVersionHistory()
		s.Require().NoError(err)
		victimBranchToken = currentVH.GetBranchToken()
	}
	victimNextEventID := ms.ExecutionInfo.NextEventID
	s.Require().NotEmpty(victimBranchToken)
	s.Require().Greater(victimNextEventID, int64(1))

	numShards := s.TestClusterConfig.HistoryConfig.NumHistoryShards
	victimShard := common.WorkflowIDToHistoryShard(victimWorkflowID, numShards)

	var attackerWorkflowID string
	for i := 0; i < 100000; i++ {
		candidate := fmt.Sprintf("npt-forgery-attacker-%d-%s", i, uuid.New())
		if common.WorkflowIDToHistoryShard(candidate, numShards) == victimShard {
			attackerWorkflowID = candidate
			break
		}
	}
	s.Require().NotEmpty(attackerWorkflowID, "failed to find attacker workflow ID in victim's shard")

	forgedToken := struct {
		RunID              string
		FirstEventID       int64
		NextEventID        int64
		IsWorkflowRunning  bool
		PersistenceToken   []byte
		TransientDecision  *types.TransientDecisionInfo
		BranchToken        []byte
		VersionHistoryItem *types.VersionHistoryItem
	}{
		RunID:             uuid.New(),
		FirstEventID:      1,
		NextEventID:       victimNextEventID,
		IsWorkflowRunning: false,
		BranchToken:       victimBranchToken,
	}
	forgedTokenBytes, err := json.Marshal(forgedToken)
	s.Require().NoError(err)

	ctx3, cancel3 := createContext()
	defer cancel3()
	histResp, err := s.Engine.GetWorkflowExecutionHistory(ctx3, &types.GetWorkflowExecutionHistoryRequest{
		Domain: s.ForeignDomainName,
		Execution: &types.WorkflowExecution{
			WorkflowID: attackerWorkflowID,
		},
		NextPageToken: forgedTokenBytes,
	})

	// A caller of one domain must not read the history of a workflow in another domain. The
	// NextPageToken comes from the client, so the frontend must reject a token whose branch is
	// not a branch of the requested workflow.
	leaked := false
	for _, event := range histResp.GetHistory().GetEvents() {
		if attrs := event.GetWorkflowExecutionStartedEventAttributes(); attrs != nil {
			if strings.Contains(string(attrs.Input), marker) {
				leaked = true
			}
		}
	}
	s.False(leaked, "history of a workflow in domain %v was read through domain %v", s.DomainName, s.ForeignDomainName)
	s.Error(err)
}

// A caller reads the history of its own workflow page by page with the NextPageToken that the
// frontend gave it.
func (s *IntegrationSuite) TestNextPageToken_OwnWorkflowHistoryPaging() {
	workflowID := s.RandomizeStr("npt-paging")
	ctx, cancel := createContext()
	defer cancel()
	_, err := s.Engine.StartWorkflowExecution(ctx, &types.StartWorkflowExecutionRequest{
		RequestID:                           uuid.New(),
		Domain:                              s.DomainName,
		WorkflowID:                          workflowID,
		WorkflowType:                        &types.WorkflowType{Name: "npt-paging-workflow-type"},
		TaskList:                            &types.TaskList{Name: s.RandomizeStr("npt-paging-tasklist")},
		ExecutionStartToCloseTimeoutSeconds: common.Int32Ptr(100),
		TaskStartToCloseTimeoutSeconds:      common.Int32Ptr(10),
		Identity:                            "npt-paging-test",
	})
	s.Require().NoError(err)

	// Each signal adds one batch to the history, so the history has more than one page.
	const signalCount = 3
	for i := 0; i < signalCount; i++ {
		err := s.Engine.SignalWorkflowExecution(ctx, &types.SignalWorkflowExecutionRequest{
			Domain:            s.DomainName,
			WorkflowExecution: &types.WorkflowExecution{WorkflowID: workflowID},
			SignalName:        fmt.Sprintf("signal-%d", i),
			Identity:          "npt-paging-test",
		})
		s.Require().NoError(err)
	}

	var eventIDs []int64
	var nextPageToken []byte
	pages := 0
	for {
		resp, err := s.Engine.GetWorkflowExecutionHistory(ctx, &types.GetWorkflowExecutionHistoryRequest{
			Domain:          s.DomainName,
			Execution:       &types.WorkflowExecution{WorkflowID: workflowID},
			MaximumPageSize: 1,
			NextPageToken:   nextPageToken,
		})
		s.Require().NoError(err)
		for _, event := range resp.GetHistory().GetEvents() {
			eventIDs = append(eventIDs, event.ID)
		}
		pages++
		nextPageToken = resp.NextPageToken
		if len(nextPageToken) == 0 {
			break
		}
		s.Require().Less(pages, 20, "history paging does not end")
	}

	s.Greater(pages, 1, "the history must have more than one page for this test")
	// WorkflowExecutionStarted, DecisionTaskScheduled, and one event for each signal.
	wantEventIDs := make([]int64, 0, signalCount+2)
	for id := int64(1); id <= signalCount+2; id++ {
		wantEventIDs = append(wantEventIDs, id)
	}
	s.Equal(wantEventIDs, eventIDs)
}
