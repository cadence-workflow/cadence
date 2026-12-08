package shardmanager

import (
	"fmt"
	"strconv"
)

// FormatShardKey formats a shard index the way the shard manager names the shards of a fixed
// namespace: the decimal index, "0" to "N-1".
func FormatShardKey(shardIndex int) string {
	return strconv.Itoa(shardIndex)
}

// ParseShardKey parses a shard key of a fixed namespace with numShards shards
func ParseShardKey(key string, numShards int) (int, error) {
	shardIndex, err := strconv.Atoi(key)
	if err != nil {
		return 0, fmt.Errorf("invalid shard key %q: %w", key, err)
	}
	if FormatShardKey(shardIndex) != key {
		return 0, fmt.Errorf("invalid shard key %q: not in canonical form", key)
	}
	if shardIndex < 0 || shardIndex >= numShards {
		return 0, fmt.Errorf("invalid shard key %q: out of range [0, %d)", key, numShards)
	}
	return shardIndex, nil
}
