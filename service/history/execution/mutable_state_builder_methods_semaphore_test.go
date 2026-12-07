package execution

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/constants"
	"github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/types"
)

func testSemaphoreInfo(initiatedID int64) *persistence.SemaphoreInfo {
	return &persistence.SemaphoreInfo{
		Version:         1,
		InitiatedID:     initiatedID,
		SemaphoreName:   "my-semaphore",
		OwnerID:         "wid:rid:2",
		TokenID:         7,
		AcquireDeadline: time.Unix(1700000000, 0).UTC(),
	}
}

func Test__GetSemaphoreInfo(t *testing.T) {
	initiatedEventID := int64(2)
	info := testSemaphoreInfo(initiatedEventID)
	t.Run("hold not found", func(t *testing.T) {
		mb := testMutableStateBuilder(t)
		_, ok := mb.GetSemaphoreInfo(initiatedEventID)
		assert.False(t, ok)
	})
	t.Run("hold found", func(t *testing.T) {
		mb := testMutableStateBuilder(t)
		mb.pendingSemaphoreInfoIDs[initiatedEventID] = info
		result, ok := mb.GetSemaphoreInfo(initiatedEventID)
		assert.True(t, ok)
		assert.Equal(t, info, result)
	})
}

func Test__GetSemaphoreInfoByName(t *testing.T) {
	t.Run("hold not found", func(t *testing.T) {
		mb := testMutableStateBuilder(t)
		mb.pendingSemaphoreInfoIDs[2] = testSemaphoreInfo(2)
		_, ok := mb.GetSemaphoreInfoByName("other-semaphore")
		assert.False(t, ok)
	})
	t.Run("hold found", func(t *testing.T) {
		mb := testMutableStateBuilder(t)
		info := testSemaphoreInfo(2)
		mb.pendingSemaphoreInfoIDs[2] = info
		result, ok := mb.GetSemaphoreInfoByName("my-semaphore")
		assert.True(t, ok)
		assert.Equal(t, info, result)
	})
}

func Test__GetPendingSemaphoreInfos(t *testing.T) {
	t.Run("no holds", func(t *testing.T) {
		mb := testMutableStateBuilder(t)
		assert.Empty(t, mb.GetPendingSemaphoreInfos())
	})
	t.Run("holds present", func(t *testing.T) {
		mb := testMutableStateBuilder(t)
		info := testSemaphoreInfo(2)
		mb.pendingSemaphoreInfoIDs[2] = info
		assert.Equal(t, map[int64]*persistence.SemaphoreInfo{2: info}, mb.GetPendingSemaphoreInfos())
	})
}

func Test__DeleteSemaphoreInfo(t *testing.T) {
	t.Run("hold found", func(t *testing.T) {
		mb := testMutableStateBuilder(t)
		info := testSemaphoreInfo(2)
		mb.pendingSemaphoreInfoIDs[2] = info
		mb.updateSemaphoreInfos[2] = info
		err := mb.DeleteSemaphoreInfo(2)
		assert.NoError(t, err)
		assert.NotContains(t, mb.pendingSemaphoreInfoIDs, int64(2))
		assert.NotContains(t, mb.updateSemaphoreInfos, int64(2))
		assert.Contains(t, mb.deleteSemaphoreInfos, int64(2))
	})
	// A missing id is logged as an inconsistency rather than returned as an error, and the id
	// is still queued for deletion so a row left behind by an earlier failure is cleaned up.
	t.Run("hold not found", func(t *testing.T) {
		mb := testMutableStateBuilder(t)
		err := mb.DeleteSemaphoreInfo(2)
		assert.NoError(t, err)
		assert.Contains(t, mb.deleteSemaphoreInfos, int64(2))
	})
}

// testSemaphoreMutableStateBuilder returns a builder for a running workflow whose next event id
// is 5, so an event appended immediately gets id 5.
func testSemaphoreMutableStateBuilder(t *testing.T) *mutableStateBuilder {
	mb := testMutableStateBuilder(t)
	mb.executionInfo = &persistence.WorkflowExecutionInfo{
		DomainID:    "domain-id",
		WorkflowID:  "wid",
		RunID:       "rid",
		NextEventID: 5,
	}
	mb.hBuilder = NewHistoryBuilder(mb)
	return mb
}

func Test__AddSemaphoreAcquireInitiatedEvent(t *testing.T) {
	t.Run("a closed run cannot start an acquire", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		mb.executionInfo.State = persistence.WorkflowStateCompleted
		_, _, err := mb.AddSemaphoreAcquireInitiatedEvent(4, &types.AcquireSemaphoreDecisionAttributes{SemaphoreName: "my-semaphore", WaitTimeoutSeconds: common.Int32Ptr(30)})
		assert.Equal(t, ErrWorkflowFinished, err)
		assert.Empty(t, mb.pendingSemaphoreInfoIDs)
	})
	t.Run("records the event and starts the hold", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		event, semaphoreInfo, err := mb.AddSemaphoreAcquireInitiatedEvent(4, &types.AcquireSemaphoreDecisionAttributes{
			SemaphoreName:      "my-semaphore",
			WaitTimeoutSeconds: common.Int32Ptr(30),
			Control:            []byte("acquire-id"),
		})
		require.NoError(t, err)

		assert.Equal(t, int64(5), event.ID, "the event takes NextEventID, since acquire events are never buffered")
		assert.Equal(t, types.EventTypeSemaphoreAcquireInitiated, event.GetEventType())
		assert.Equal(t, &types.SemaphoreAcquireInitiatedEventAttributes{
			SemaphoreName:                "my-semaphore",
			WaitTimeoutSeconds:           common.Int32Ptr(30),
			DecisionTaskCompletedEventID: 4,
			Control:                      []byte("acquire-id"),
		}, event.SemaphoreAcquireInitiatedEventAttributes)

		assert.Equal(t, int64(5), semaphoreInfo.InitiatedID)
		assert.Equal(t, semaphoreInfo, mb.pendingSemaphoreInfoIDs[5])
		assert.Equal(t, semaphoreInfo, mb.updateSemaphoreInfos[5])
	})
	t.Run("a run waiting for the semaphore cannot acquire it again", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		waiting := testSemaphoreInfo(2)
		waiting.TokenID = constants.NoSemaphoreTokenID
		mb.pendingSemaphoreInfoIDs[2] = waiting
		_, _, err := mb.AddSemaphoreAcquireInitiatedEvent(4, &types.AcquireSemaphoreDecisionAttributes{SemaphoreName: "my-semaphore", WaitTimeoutSeconds: common.Int32Ptr(30)})
		assert.IsType(t, &types.BadRequestError{}, err)
		assert.Len(t, mb.pendingSemaphoreInfoIDs, 1)
		assert.Equal(t, int64(5), mb.GetNextEventID(), "no event is written")
	})
	t.Run("a run holding the semaphore cannot acquire it again", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		mb.pendingSemaphoreInfoIDs[2] = testSemaphoreInfo(2)
		_, _, err := mb.AddSemaphoreAcquireInitiatedEvent(4, &types.AcquireSemaphoreDecisionAttributes{SemaphoreName: "my-semaphore", WaitTimeoutSeconds: common.Int32Ptr(30)})
		assert.IsType(t, &types.BadRequestError{}, err)
		assert.Len(t, mb.pendingSemaphoreInfoIDs, 1)
		assert.Equal(t, int64(5), mb.GetNextEventID(), "no event is written")
	})
	t.Run("a run holding a different semaphore cannot acquire this one", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		other := testSemaphoreInfo(2)
		other.SemaphoreName = "other-semaphore"
		mb.pendingSemaphoreInfoIDs[2] = other
		_, _, err := mb.AddSemaphoreAcquireInitiatedEvent(4, &types.AcquireSemaphoreDecisionAttributes{SemaphoreName: "my-semaphore", WaitTimeoutSeconds: common.Int32Ptr(30)})
		assert.IsType(t, &types.BadRequestError{}, err)
		assert.Len(t, mb.pendingSemaphoreInfoIDs, 1)
		assert.Equal(t, int64(5), mb.GetNextEventID(), "no event is written")
	})
	t.Run("a run waiting for a different semaphore cannot acquire this one", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		other := testSemaphoreInfo(2)
		other.SemaphoreName = "other-semaphore"
		other.TokenID = constants.NoSemaphoreTokenID
		mb.pendingSemaphoreInfoIDs[2] = other
		_, _, err := mb.AddSemaphoreAcquireInitiatedEvent(4, &types.AcquireSemaphoreDecisionAttributes{SemaphoreName: "my-semaphore", WaitTimeoutSeconds: common.Int32Ptr(30)})
		assert.IsType(t, &types.BadRequestError{}, err)
		assert.Len(t, mb.pendingSemaphoreInfoIDs, 1)
		assert.Equal(t, int64(5), mb.GetNextEventID(), "no event is written")
	})
	t.Run("a run that released its hold in the same decision can acquire another semaphore", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		other := testSemaphoreInfo(2)
		other.SemaphoreName = "other-semaphore"
		mb.pendingSemaphoreInfoIDs[2] = other
		_, err := mb.AddSemaphoreReleasedEvent(4, 2)
		require.NoError(t, err)

		_, semaphoreInfo, err := mb.AddSemaphoreAcquireInitiatedEvent(4, &types.AcquireSemaphoreDecisionAttributes{SemaphoreName: "my-semaphore", WaitTimeoutSeconds: common.Int32Ptr(30)})
		require.NoError(t, err)
		assert.Equal(t, map[int64]*persistence.SemaphoreInfo{semaphoreInfo.InitiatedID: semaphoreInfo}, mb.pendingSemaphoreInfoIDs)
	})
}

func Test__ReplicateSemaphoreAcquireInitiatedEvent(t *testing.T) {
	// Sub-millisecond part, to check the deadline is cut to milliseconds.
	timestamp := time.Unix(1700000000, 123456789)
	event := &types.HistoryEvent{
		ID:        7,
		Version:   3,
		Timestamp: common.Int64Ptr(timestamp.UnixNano()),
		EventType: types.EventTypeSemaphoreAcquireInitiated.Ptr(),
		SemaphoreAcquireInitiatedEventAttributes: &types.SemaphoreAcquireInitiatedEventAttributes{
			SemaphoreName:      "my-semaphore",
			WaitTimeoutSeconds: common.Int32Ptr(30),
		},
	}

	t.Run("records the hold and adds its tasks", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)

		semaphoreInfo, err := mb.ReplicateSemaphoreAcquireInitiatedEvent(event)
		require.NoError(t, err)

		want := &persistence.SemaphoreInfo{
			Version:       3,
			InitiatedID:   7,
			SemaphoreName: "my-semaphore",
			OwnerID:       "3:wid:rid:7",
			// From the event timestamp, so replay gets the same deadline.
			AcquireDeadline: time.Unix(1700000030, 123000000),
		}
		assert.Equal(t, want, semaphoreInfo)
		assert.Equal(t, want, mb.pendingSemaphoreInfoIDs[7])
		assert.Equal(t, want, mb.updateSemaphoreInfos[7])
		// Replay creates the task too, so a standby cluster has one to check.
		assert.Equal(t, []persistence.Task{&persistence.AcquireSemaphoreTask{
			WorkflowIdentifier: persistence.WorkflowIdentifier{DomainID: "domain-id", WorkflowID: "wid", RunID: "rid"},
			TaskData:           persistence.TaskData{Version: 3},
			InitiatedID:        7,
		}}, mb.GetTransferTasks())
		assert.Equal(t, []persistence.Task{&persistence.SemaphoreAcquireTimeoutTask{
			WorkflowIdentifier: persistence.WorkflowIdentifier{DomainID: "domain-id", WorkflowID: "wid", RunID: "rid"},
			TaskData:           persistence.TaskData{Version: 3, VisibilityTimestamp: time.Unix(1700000030, 123000000)},
			EventID:            7,
		}}, mb.GetTimerTasks())
	})
	t.Run("accepts a second hold", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		mb.pendingSemaphoreInfoIDs[2] = testSemaphoreInfo(2)

		_, err := mb.ReplicateSemaphoreAcquireInitiatedEvent(event)
		require.NoError(t, err, "replication accepts whatever the active side recorded")
		assert.Len(t, mb.pendingSemaphoreInfoIDs, 2)
	})
	t.Run("holds not loaded", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		mb.pendingSemaphoreInfoIDs = nil

		_, err := mb.ReplicateSemaphoreAcquireInitiatedEvent(event)
		require.NoError(t, err)
		assert.Contains(t, mb.pendingSemaphoreInfoIDs, int64(7))
	})
}

// Tests which grants AddSemaphoreAcquiredEvent records and which it refuses.
func Test__AddSemaphoreAcquiredEvent(t *testing.T) {
	errRefused := &types.InternalServiceError{Message: "add-semaphore-acquired-event operation failed"}

	tests := []struct {
		name           string
		holdTokenID    *int // nil means no hold is recorded
		workflowClosed bool
		grantTokenID   int32
		wantErr        error
		wantHoldToken  int
	}{
		{
			name:          "a hold still waiting gets the token",
			holdTokenID:   common.IntPtr(constants.NoSemaphoreTokenID),
			grantTokenID:  7,
			wantHoldToken: 7,
		},
		{
			name:          "a hold with a different token is refused",
			holdTokenID:   common.IntPtr(3),
			grantTokenID:  7,
			wantErr:       errRefused,
			wantHoldToken: 3,
		},
		{
			name:          "the same token granted again is refused",
			holdTokenID:   common.IntPtr(7),
			grantTokenID:  7,
			wantErr:       errRefused,
			wantHoldToken: 7,
		},
		{
			name:         "a grant with no matching hold is refused",
			grantTokenID: 7,
			wantErr:      errRefused,
		},
		{
			name:           "a closed run cannot record a grant",
			holdTokenID:    common.IntPtr(constants.NoSemaphoreTokenID),
			workflowClosed: true,
			grantTokenID:   7,
			wantErr:        ErrWorkflowFinished,
			wantHoldToken:  0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mb := testSemaphoreMutableStateBuilder(t)
			if tc.holdTokenID != nil {
				hold := testSemaphoreInfo(2)
				hold.TokenID = *tc.holdTokenID
				mb.pendingSemaphoreInfoIDs[2] = hold
			}
			if tc.workflowClosed {
				mb.executionInfo.State = persistence.WorkflowStateCompleted
			}

			event, err := mb.AddSemaphoreAcquiredEvent(2, tc.grantTokenID)

			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, err)
				assert.Nil(t, event)
				assert.Empty(t, mb.hBuilder.history, "a refused grant writes no event")
			} else {
				require.NoError(t, err)
				assert.Equal(t, types.EventTypeSemaphoreAcquired, event.GetEventType())
				assert.Equal(t, &types.SemaphoreAcquiredEventAttributes{
					TokenID:          tc.grantTokenID,
					InitiatedEventID: 2,
				}, event.SemaphoreAcquiredEventAttributes)
			}
			if tc.holdTokenID != nil {
				assert.Equal(t, tc.wantHoldToken, mb.pendingSemaphoreInfoIDs[2].TokenID)
			}
		})
	}
}

func Test__ReplicateSemaphoreAcquiredEvent(t *testing.T) {
	event := &types.HistoryEvent{
		ID:        9,
		Version:   4,
		EventType: types.EventTypeSemaphoreAcquired.Ptr(),
		SemaphoreAcquiredEventAttributes: &types.SemaphoreAcquiredEventAttributes{
			TokenID:          7,
			InitiatedEventID: 2,
		},
	}

	t.Run("the hold gets the granted token and is marked to be saved", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		hold := testSemaphoreInfo(2)
		hold.TokenID = constants.NoSemaphoreTokenID
		mb.pendingSemaphoreInfoIDs[2] = hold

		require.NoError(t, mb.ReplicateSemaphoreAcquiredEvent(event))
		assert.Equal(t, 7, mb.pendingSemaphoreInfoIDs[2].TokenID)
		assert.Equal(t, int64(4), mb.pendingSemaphoreInfoIDs[2].Version)
		assert.Equal(t, mb.pendingSemaphoreInfoIDs[2], mb.updateSemaphoreInfos[2])
	})
	t.Run("a hold that already has a token is overwritten with the granted token", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		hold := testSemaphoreInfo(2)
		hold.TokenID = 3
		mb.pendingSemaphoreInfoIDs[2] = hold

		require.NoError(t, mb.ReplicateSemaphoreAcquiredEvent(event))
		assert.Equal(t, 7, mb.pendingSemaphoreInfoIDs[2].TokenID)
	})
	t.Run("an event with no matching hold returns an error", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		assert.Equal(t, ErrMissingSemaphoreInfo, mb.ReplicateSemaphoreAcquiredEvent(event))
	})
}

// Tests which holds AddSemaphoreTokenLostEvent clears and which it refuses.
func Test__AddSemaphoreTokenLostEvent(t *testing.T) {
	errRefused := &types.InternalServiceError{Message: "add-semaphore-token-lost-event operation failed"}

	tests := []struct {
		name           string
		holdTokenID    *int // nil: no hold for event 2; NoSemaphoreTokenID: the hold has no token yet; >0: the hold has that token
		workflowClosed bool
		wantErr        error
	}{
		{
			name:        "the hold has a token: the loss is recorded and the token is cleared",
			holdTokenID: common.IntPtr(7),
		},
		{
			name:        "the hold has no token: refused",
			holdTokenID: common.IntPtr(constants.NoSemaphoreTokenID),
			wantErr:     errRefused,
		},
		{
			name:    "no hold for the initiated event: refused",
			wantErr: errRefused,
		},
		{
			name:           "the run is closed: refused",
			holdTokenID:    common.IntPtr(7),
			workflowClosed: true,
			wantErr:        ErrWorkflowFinished,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mb := testSemaphoreMutableStateBuilder(t)
			if tc.holdTokenID != nil {
				hold := testSemaphoreInfo(2)
				hold.TokenID = *tc.holdTokenID
				mb.pendingSemaphoreInfoIDs[2] = hold
			}
			if tc.workflowClosed {
				mb.executionInfo.State = persistence.WorkflowStateCompleted
			}

			event, err := mb.AddSemaphoreTokenLostEvent(2, types.SemaphoreTokenLostCauseNotHeld)

			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, err)
				assert.Nil(t, event)
				assert.Empty(t, mb.hBuilder.history, "a refused loss writes no event")
				if tc.holdTokenID != nil {
					assert.Equal(t, *tc.holdTokenID, mb.pendingSemaphoreInfoIDs[2].TokenID, "a refused loss keeps the hold as it was")
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, types.EventTypeSemaphoreTokenLost, event.GetEventType())
			assert.Equal(t, &types.SemaphoreTokenLostEventAttributes{
				Cause:            types.SemaphoreTokenLostCauseNotHeld.Ptr(),
				TokenID:          7,
				InitiatedEventID: 2,
			}, event.SemaphoreTokenLostEventAttributes)
			assert.Equal(t, 0, mb.pendingSemaphoreInfoIDs[2].TokenID)
		})
	}
}

func Test__ReplicateSemaphoreTokenLostEvent(t *testing.T) {
	event := &types.HistoryEvent{
		ID:        9,
		Version:   4,
		EventType: types.EventTypeSemaphoreTokenLost.Ptr(),
		SemaphoreTokenLostEventAttributes: &types.SemaphoreTokenLostEventAttributes{
			TokenID:          7,
			InitiatedEventID: 2,
		},
	}

	t.Run("clears the token and adds an acquire task", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		mb.pendingSemaphoreInfoIDs[2] = testSemaphoreInfo(2)

		require.NoError(t, mb.ReplicateSemaphoreTokenLostEvent(event))

		want := testSemaphoreInfo(2)
		want.Version = 4
		want.TokenID = constants.NoSemaphoreTokenID
		want.AcquireDeadline = time.Time{}
		assert.Equal(t, want, mb.pendingSemaphoreInfoIDs[2])
		assert.Equal(t, want, mb.updateSemaphoreInfos[2])
		assert.Equal(t, []persistence.Task{&persistence.AcquireSemaphoreTask{
			WorkflowIdentifier: persistence.WorkflowIdentifier{DomainID: "domain-id", WorkflowID: "wid", RunID: "rid"},
			TaskData:           persistence.TaskData{Version: 4},
			InitiatedID:        2,
		}}, mb.GetTransferTasks())
		assert.Empty(t, mb.GetTimerTasks())
	})
	t.Run("an event with no matching hold returns an error", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		assert.Equal(t, ErrMissingSemaphoreInfo, mb.ReplicateSemaphoreTokenLostEvent(event))
	})
}

// Tests that replaying the history rebuilds the holds the Add methods recorded, as a standby
// cluster or a rebuild does.
func Test__SemaphoreEventsReplayToTheSameHolds(t *testing.T) {
	original := testSemaphoreMutableStateBuilder(t)
	acquireEvent, _, err := original.AddSemaphoreAcquireInitiatedEvent(4, &types.AcquireSemaphoreDecisionAttributes{SemaphoreName: "my-semaphore", WaitTimeoutSeconds: common.Int32Ptr(30)})
	require.NoError(t, err)
	_, err = original.AddSemaphoreAcquiredEvent(acquireEvent.ID, 3)
	require.NoError(t, err)
	// Grant events are buffered until the transaction closes, which flushes them and gives them IDs.
	require.NoError(t, original.FlushBufferedEvents())

	rebuilt := testSemaphoreMutableStateBuilder(t)
	// Replay runs later than the original write, so a hold that reads the clock would differ.
	rebuilt.timeSource.(clock.MockedTimeSource).Advance(time.Hour)
	// ApplyEvents adds each event to the version history, so the builder needs an empty one.
	rebuilt.versionHistories = persistence.NewVersionHistories(&persistence.VersionHistory{})
	info := original.executionInfo
	_, err = NewStateBuilder(rebuilt.shard, rebuilt.logger, rebuilt).ApplyEvents(
		info.DomainID, "request-id", types.WorkflowExecution{WorkflowID: info.WorkflowID, RunID: info.RunID}, original.hBuilder.history, nil)
	require.NoError(t, err)

	assert.Equal(t, original.pendingSemaphoreInfoIDs, rebuilt.pendingSemaphoreInfoIDs)
}

func Test__AddSemaphoreAcquireFailedEvent(t *testing.T) {
	errRefused := &types.InternalServiceError{Message: "add-semaphore-acquire-failed-event operation failed"}

	tests := []struct {
		name           string
		holdTokenID    *int // nil: no hold for event 2; NoSemaphoreTokenID: the hold has no token yet; >0: the hold has that token
		workflowClosed bool
		wantErr        error
	}{
		{
			name:        "the hold has no token yet: the failure is recorded and the hold is removed",
			holdTokenID: common.IntPtr(constants.NoSemaphoreTokenID),
		},
		{
			name:        "the hold already has a token: refused",
			holdTokenID: common.IntPtr(7),
			wantErr:     errRefused,
		},
		{
			name:    "no hold for the initiated event: refused",
			wantErr: errRefused,
		},
		{
			name:           "the run is closed: refused",
			holdTokenID:    common.IntPtr(constants.NoSemaphoreTokenID),
			workflowClosed: true,
			wantErr:        ErrWorkflowFinished,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mb := testSemaphoreMutableStateBuilder(t)
			if tc.holdTokenID != nil {
				hold := testSemaphoreInfo(2)
				hold.TokenID = *tc.holdTokenID
				mb.pendingSemaphoreInfoIDs[2] = hold
			}
			if tc.workflowClosed {
				mb.executionInfo.State = persistence.WorkflowStateCompleted
			}

			event, err := mb.AddSemaphoreAcquireFailedEvent(2, types.SemaphoreAcquireFailedCauseNotFound)

			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, err)
				assert.Nil(t, event)
				assert.Empty(t, mb.hBuilder.history, "a refused failure writes no event")
				if tc.holdTokenID != nil {
					assert.Contains(t, mb.pendingSemaphoreInfoIDs, int64(2), "a refused failure keeps the hold")
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, types.EventTypeSemaphoreAcquireFailed, event.GetEventType())
			assert.Equal(t, &types.SemaphoreAcquireFailedEventAttributes{
				Cause:            types.SemaphoreAcquireFailedCauseNotFound.Ptr(),
				InitiatedEventID: 2,
			}, event.SemaphoreAcquireFailedEventAttributes)
			assert.NotContains(t, mb.pendingSemaphoreInfoIDs, int64(2))
			assert.Contains(t, mb.deleteSemaphoreInfos, int64(2))
		})
	}
}

func Test__ReplicateSemaphoreAcquireFailedEvent(t *testing.T) {
	mb := testSemaphoreMutableStateBuilder(t)
	hold := testSemaphoreInfo(2)
	hold.TokenID = constants.NoSemaphoreTokenID
	mb.pendingSemaphoreInfoIDs[2] = hold

	err := mb.ReplicateSemaphoreAcquireFailedEvent(&types.HistoryEvent{
		ID:        10,
		EventType: types.EventTypeSemaphoreAcquireFailed.Ptr(),
		SemaphoreAcquireFailedEventAttributes: &types.SemaphoreAcquireFailedEventAttributes{
			Cause:            types.SemaphoreAcquireFailedCauseNotFound.Ptr(),
			InitiatedEventID: 2,
		},
	})
	require.NoError(t, err)
	assert.NotContains(t, mb.pendingSemaphoreInfoIDs, int64(2))
	assert.Contains(t, mb.deleteSemaphoreInfos, int64(2))
}

// Tests which releases AddSemaphoreReleasedEvent records and which it refuses.
func Test__AddSemaphoreReleasedEvent(t *testing.T) {
	tests := []struct {
		name              string
		holdTokenID       *int // nil means no hold is recorded
		workflowCompleted bool
		wantErr           error
	}{
		{
			name:        "a granted hold is released with its token",
			holdTokenID: common.IntPtr(7),
		},
		{
			name:        "a hold still waiting is released with no token",
			holdTokenID: common.IntPtr(constants.NoSemaphoreTokenID),
		},
		{
			name:    "a release with no matching hold is refused",
			wantErr: &types.BadRequestError{Message: "invalid history builder state for action: add-semaphore-released-event"},
		},
		{
			name:              "a completed run cannot release",
			holdTokenID:       common.IntPtr(7),
			workflowCompleted: true,
			wantErr:           ErrWorkflowFinished,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mb := testSemaphoreMutableStateBuilder(t)
			if tc.holdTokenID != nil {
				hold := testSemaphoreInfo(2)
				hold.TokenID = *tc.holdTokenID
				mb.pendingSemaphoreInfoIDs[2] = hold
			}
			if tc.workflowCompleted {
				mb.executionInfo.State = persistence.WorkflowStateCompleted
			}

			event, err := mb.AddSemaphoreReleasedEvent(4, 2)

			if tc.wantErr != nil {
				assert.Equal(t, tc.wantErr, err)
				assert.Nil(t, event)
				assert.Empty(t, mb.hBuilder.history, "a refused release writes no event")
				assert.Empty(t, mb.deleteSemaphoreInfos, "a refused release deletes no hold")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, types.EventTypeSemaphoreReleased, event.GetEventType())
			assert.Equal(t, &types.SemaphoreReleasedEventAttributes{
				TokenID:                      int32(*tc.holdTokenID),
				InitiatedEventID:             2,
				DecisionTaskCompletedEventID: 4,
			}, event.SemaphoreReleasedEventAttributes)
			assert.NotContains(t, mb.pendingSemaphoreInfoIDs, int64(2))
			assert.Contains(t, mb.deleteSemaphoreInfos, int64(2))
		})
	}
}

// Tests which buffered events AddSemaphoreReleasedEvent deletes.
func Test__AddSemaphoreReleasedEvent_BufferedEvents(t *testing.T) {
	// Buffered events. The test releases the hold started by event 2.
	acquired := &types.HistoryEvent{
		ID:                               constants.BufferedEventID,
		EventType:                        types.EventTypeSemaphoreAcquired.Ptr(),
		SemaphoreAcquiredEventAttributes: &types.SemaphoreAcquiredEventAttributes{InitiatedEventID: 2, TokenID: 9},
	}
	tokenLost := &types.HistoryEvent{
		ID:                                constants.BufferedEventID,
		EventType:                         types.EventTypeSemaphoreTokenLost.Ptr(),
		SemaphoreTokenLostEventAttributes: &types.SemaphoreTokenLostEventAttributes{InitiatedEventID: 2, TokenID: 9},
	}
	acquiredAgain := &types.HistoryEvent{
		ID:                               constants.BufferedEventID,
		EventType:                        types.EventTypeSemaphoreAcquired.Ptr(),
		SemaphoreAcquiredEventAttributes: &types.SemaphoreAcquiredEventAttributes{InitiatedEventID: 2, TokenID: 5},
	}
	otherHoldAcquired := &types.HistoryEvent{
		ID:                               constants.BufferedEventID,
		EventType:                        types.EventTypeSemaphoreAcquired.Ptr(),
		SemaphoreAcquiredEventAttributes: &types.SemaphoreAcquiredEventAttributes{InitiatedEventID: 3, TokenID: 4},
	}
	signaled := &types.HistoryEvent{
		ID:        constants.BufferedEventID,
		EventType: types.EventTypeWorkflowExecutionSignaled.Ptr(),
	}

	tests := []struct {
		name                     string
		bufferedEvents           []*types.HistoryEvent
		updateBufferedEvents     []*types.HistoryEvent
		history                  []*types.HistoryEvent
		wantBufferedEvents       []*types.HistoryEvent
		wantUpdateBufferedEvents []*types.HistoryEvent
		wantHistory              []*types.HistoryEvent // without the SemaphoreReleased event
	}{
		{
			name:               "all of the hold's events are deleted, other events are kept",
			bufferedEvents:     []*types.HistoryEvent{acquired, signaled, tokenLost, otherHoldAcquired, acquiredAgain},
			wantBufferedEvents: []*types.HistoryEvent{signaled, otherHoldAcquired},
		},
		{
			name:                     "the hold's events are deleted from each of the three lists",
			bufferedEvents:           []*types.HistoryEvent{acquired},
			updateBufferedEvents:     []*types.HistoryEvent{tokenLost},
			history:                  []*types.HistoryEvent{acquiredAgain},
			wantBufferedEvents:       []*types.HistoryEvent{},
			wantUpdateBufferedEvents: []*types.HistoryEvent{},
			wantHistory:              []*types.HistoryEvent{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mb := testSemaphoreMutableStateBuilder(t)
			mb.pendingSemaphoreInfoIDs[2] = testSemaphoreInfo(2)
			mb.bufferedEvents = tc.bufferedEvents
			mb.updateBufferedEvents = tc.updateBufferedEvents
			mb.hBuilder.history = tc.history

			event, err := mb.AddSemaphoreReleasedEvent(4, 2)

			require.NoError(t, err)
			assert.Equal(t, tc.wantBufferedEvents, mb.bufferedEvents)
			assert.Equal(t, tc.wantUpdateBufferedEvents, mb.updateBufferedEvents)
			assert.Equal(t, append(tc.wantHistory, event), mb.hBuilder.history)
		})
	}
}

func Test__ReplicateSemaphoreReleasedEvent(t *testing.T) {
	event := &types.HistoryEvent{
		ID:        10,
		Version:   3,
		EventType: types.EventTypeSemaphoreReleased.Ptr(),
		SemaphoreReleasedEventAttributes: &types.SemaphoreReleasedEventAttributes{
			TokenID:          7,
			InitiatedEventID: 2,
		},
	}

	t.Run("deletes the hold and adds the release task", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)
		mb.pendingSemaphoreInfoIDs[2] = testSemaphoreInfo(2)

		require.NoError(t, mb.ReplicateSemaphoreReleasedEvent(event))

		assert.NotContains(t, mb.pendingSemaphoreInfoIDs, int64(2))
		assert.Contains(t, mb.deleteSemaphoreInfos, int64(2))
		assert.Equal(t, []persistence.Task{&persistence.ReleaseSemaphoreTask{
			WorkflowIdentifier: persistence.WorkflowIdentifier{DomainID: "domain-id", WorkflowID: "wid", RunID: "rid"},
			TaskData:           persistence.TaskData{Version: 1},
			InitiatedID:        2,
			SemaphoreName:      "my-semaphore",
		}}, mb.GetTransferTasks())
	})
	t.Run("hold missing from a broken mutable state: replay succeeds and adds no release task", func(t *testing.T) {
		mb := testSemaphoreMutableStateBuilder(t)

		require.NoError(t, mb.ReplicateSemaphoreReleasedEvent(event))

		assert.Empty(t, mb.GetTransferTasks())
	})
}
