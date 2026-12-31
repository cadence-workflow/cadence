package asyncworkflowqueue

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uber/cadence/common/log/testlogger"
)

func TestAckTracker(t *testing.T) {
	const gap = int64(1 << 20)
	tests := []struct {
		name      string
		seedLevel int64 // 0 = no seeding
		read      []int64
		acks      []int64
		wantLevel []int64 // ack level returned after each ack
		wantBack  int64
	}{
		{
			name: "in-order acks", read: []int64{1, 2, 3}, acks: []int64{1, 2, 3},
			wantLevel: []int64{1, 2, 3}, wantBack: 0,
		},
		{
			name: "out-of-order acks advance only on prefix", read: []int64{1, 2, 3}, acks: []int64{3, 1, 2},
			wantLevel: []int64{0, 1, 3}, wantBack: 0,
		},
		{
			name: "sparse ids with 1<<20 gaps", read: []int64{5, gap + 7, 2*gap + 9}, acks: []int64{5, gap + 7, 2*gap + 9},
			wantLevel: []int64{5, gap + 7, 2*gap + 9}, wantBack: 0,
		},
		{
			name: "sparse ids out of order", read: []int64{5, gap + 7, 2*gap + 9}, acks: []int64{2*gap + 9, 5, gap + 7},
			wantLevel: []int64{4, 5, 2*gap + 9}, wantBack: 0,
		},
		{
			name: "duplicate ack does not double decrement", read: []int64{1, 2}, acks: []int64{2, 2},
			wantLevel: []int64{0, 0}, wantBack: 1,
		},
		{
			name: "ack of unknown id is ignored", read: []int64{1, 2}, acks: []int64{99},
			wantLevel: []int64{0}, wantBack: 2,
		},
		{
			name: "seeded then much larger id", seedLevel: 10, read: []int64{gap + 3}, acks: []int64{gap + 3},
			wantLevel: []int64{gap + 3}, wantBack: 0,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			a := newAckTracker(testlogger.New(t))
			if tc.seedLevel != 0 {
				a.SetAckLevel(tc.seedLevel)
				a.SetReadLevel(tc.seedLevel)
				assert.Equal(t, tc.seedLevel, a.GetAckLevel())
			}
			for _, id := range tc.read {
				require.NoError(t, a.ReadItem(id))
			}
			for i, id := range tc.acks {
				assert.Equal(t, tc.wantLevel[i], a.AckItem(id), "ack %d", id)
				assert.Equal(t, tc.wantLevel[i], a.GetAckLevel())
			}
			assert.Equal(t, tc.wantBack, a.GetBacklogCount())
		})
	}
}

func TestAckTracker_ReadItemAtOrBelowReadLevelErrors(t *testing.T) {
	a := newAckTracker(testlogger.New(t))
	require.NoError(t, a.ReadItem(10))
	assert.Error(t, a.ReadItem(10))
	assert.Error(t, a.ReadItem(9))
	assert.Equal(t, int64(10), a.GetReadLevel())
	assert.Equal(t, int64(1), a.GetBacklogCount())
	assert.Equal(t, int64(9), a.GetAckLevel())
}

func TestAckTracker_SetAckLevelRaisesReadLevel(t *testing.T) {
	a := newAckTracker(testlogger.New(t))
	a.SetAckLevel(7)
	assert.Equal(t, int64(7), a.GetReadLevel())
	a.SetAckLevel(3) // never lowers
	assert.Equal(t, int64(7), a.GetAckLevel())
}
