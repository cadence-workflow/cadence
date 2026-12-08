package shardmanager

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFormatShardKey(t *testing.T) {
	assert.Equal(t, "0", FormatShardKey(0))
	assert.Equal(t, "42", FormatShardKey(42))
	assert.Equal(t, "16383", FormatShardKey(16383))
}

func TestParseShardKey(t *testing.T) {
	tests := []struct {
		name      string
		key       string
		numShards int
		want      int
		wantErr   string
	}{
		{name: "first shard", key: "0", numShards: 16, want: 0},
		{name: "middle shard", key: "8", numShards: 16, want: 8},
		{name: "last shard", key: "15", numShards: 16, want: 15},
		{name: "empty", key: "", numShards: 16, wantErr: `invalid shard key ""`},
		{name: "not a number", key: "x", numShards: 16, wantErr: `invalid shard key "x"`},
		{name: "leading zero", key: "01", numShards: 16, wantErr: "not in canonical form"},
		{name: "plus sign", key: "+1", numShards: 16, wantErr: "not in canonical form"},
		{name: "negative zero", key: "-0", numShards: 16, wantErr: "not in canonical form"},
		{name: "whitespace", key: " 1", numShards: 16, wantErr: `invalid shard key " 1"`},
		{name: "negative", key: "-1", numShards: 16, wantErr: "out of range [0, 16)"},
		{name: "equal to numShards", key: "16", numShards: 16, wantErr: "out of range [0, 16)"},
		{name: "above numShards", key: "100", numShards: 16, wantErr: "out of range [0, 16)"},
		{name: "overflow", key: "99999999999999999999", numShards: 16, wantErr: `invalid shard key "99999999999999999999"`},
		{name: "no shards", key: "0", numShards: 0, wantErr: "out of range [0, 0)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseShardKey(tt.key, tt.numShards)
			if tt.wantErr != "" {
				assert.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestShardKey_RoundTrip(t *testing.T) {
	const numShards = 16384
	for i := 0; i < numShards; i++ {
		got, err := ParseShardKey(FormatShardKey(i), numShards)
		require.NoError(t, err)
		require.Equal(t, i, got)
	}
}

func FuzzParseShardKey(f *testing.F) {
	for _, seed := range []string{"0", "1", "15", "16", "-1", "01", "+1", "-0", "", "x", " 1", "99999999999999999999"} {
		f.Add(seed, 16)
	}
	f.Fuzz(func(t *testing.T, key string, numShards int) {
		shardIndex, err := ParseShardKey(key, numShards)
		if err != nil {
			return
		}
		if shardIndex < 0 || shardIndex >= numShards {
			t.Fatalf("ParseShardKey(%q, %d) = %d, out of range", key, numShards, shardIndex)
		}
		if formatted := FormatShardKey(shardIndex); formatted != key {
			t.Fatalf("ParseShardKey(%q, %d) = %d, which formats to %q", key, numShards, shardIndex, formatted)
		}
	})
}
