package simulation

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecordedEvents(t *testing.T) {
	defer func(wasEnabled bool) {
		enabled, recording, recorded = wasEnabled, false, nil
	}(enabled)

	enabled = true
	LogEvents(E{EventName: "before recording"})
	StartRecording()
	LogEvents(E{EventName: "a"}, E{EventName: "b"})
	enabled = false
	LogEvents(E{EventName: "while disabled"})

	got := RecordedEvents()
	require.Len(t, got, 2)
	assert.Equal(t, "a", got[0].EventName)
	assert.Equal(t, "b", got[1].EventName)
	assert.False(t, got[0].EventTime.IsZero(), "LogEvents sets the event time")

	StartRecording()
	assert.Empty(t, RecordedEvents(), "StartRecording drops the events recorded before")
}
