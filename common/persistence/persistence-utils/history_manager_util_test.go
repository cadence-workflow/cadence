package persistenceutils

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uber/cadence/common/types"
)

func TestGetBranchesUsedNodeIDs(t *testing.T) {
	base := &types.HistoryBranch{
		TreeID:   "tree",
		BranchID: "A",
	}
	reset := &types.HistoryBranch{
		TreeID:   "tree",
		BranchID: "B",
		Ancestors: []*types.HistoryBranchRange{
			{BranchID: "A", BeginNodeID: 1, EndNodeID: 4},
		},
	}
	otherFork := &types.HistoryBranch{
		TreeID:   "tree",
		BranchID: "C",
		Ancestors: []*types.HistoryBranchRange{
			{BranchID: "A", BeginNodeID: 1, EndNodeID: 6},
		},
	}

	t.Run("deleting base keeps ancestor end from other forks", func(t *testing.T) {
		got := GetBranchesUsedNodeIDs([]*types.HistoryBranch{base, reset, otherFork}, "A")
		require.Equal(t, int64(6), got["A"])
		assert.Equal(t, HistoryBranchFullyInUseNodeID, got["B"])
		assert.Equal(t, HistoryBranchFullyInUseNodeID, got["C"])
	})

	t.Run("deleting forked branch marks live base as fully in use", func(t *testing.T) {
		got := GetBranchesUsedNodeIDs([]*types.HistoryBranch{base, reset}, "B")
		assert.Equal(t, HistoryBranchFullyInUseNodeID, got["A"])
		_, hasB := got["B"]
		assert.False(t, hasB)
	})
}

func TestGetBranchesMaxReferredNodeIDs(t *testing.T) {
	branches := []*types.HistoryBranch{
		{BranchID: "A"},
		{
			BranchID: "B",
			Ancestors: []*types.HistoryBranchRange{
				{BranchID: "A", EndNodeID: 4},
			},
		},
		{
			BranchID: "C",
			Ancestors: []*types.HistoryBranchRange{
				{BranchID: "A", EndNodeID: 6},
			},
		},
	}
	got := GetBranchesMaxReferredNodeIDs(branches)
	require.Equal(t, map[string]int64{"A": 6}, got)
}
