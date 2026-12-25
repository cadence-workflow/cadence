package thrift

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/uber/cadence/common/types"
)

func FuzzHistoryEventReference(f *testing.F) {
	f.Add(false, "source-run", int64(9), int64(2))
	f.Add(false, "", int64(0), int64(0))
	f.Add(true, "", int64(0), int64(0))
	f.Add(false, "run::identifier", int64(-1), int64(1<<63-1))
	f.Fuzz(func(t *testing.T, absent bool, runID string, eventID, version int64) {
		var origin *types.HistoryEventReference
		if !absent {
			origin = &types.HistoryEventReference{RunID: runID, EventID: eventID, Version: version}
		}
		require.Equal(t, origin, ToHistoryEventReference(FromHistoryEventReference(origin)))
	})
}
