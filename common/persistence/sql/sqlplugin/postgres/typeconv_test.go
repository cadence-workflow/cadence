package postgres

import (
	"testing"
	"time"
)

func TestToPostgresDateTimeKeepsTheZeroTime(t *testing.T) {
	// a zone other than the local one, so the conversion runs on every host
	zero := time.Time{}.In(time.FixedZone("not-local", 3600))

	got := (&converter{}).ToPostgresDateTime(zero)

	if !got.Equal(time.Time{}) {
		t.Errorf("ToPostgresDateTime(zero time) = %v, want the zero time instant", got)
	}
}
