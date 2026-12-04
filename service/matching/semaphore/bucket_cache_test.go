package semaphore

import (
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/uber/cadence/common/persistence"
	commonsemaphore "github.com/uber/cadence/common/semaphore"
)

// testTokenRange is the bucket the cache tests use: tokens 1 to 3.
//
// The helpers below read and write the cache without cacheMu, so call them only when no other
// goroutine is using the cache.
var testTokenRange = commonsemaphore.TokenRange{First: 1, Count: 3}

// The token states the tests start from and expect. The manager tests call the manager for
// "caller", so they use heldByCaller and heldByOther.
var (
	free         = tokenEntry{state: tokenFree}
	heldByA      = tokenEntry{state: tokenHeld, owner: "owner-a"}
	heldByB      = tokenEntry{state: tokenHeld, owner: "owner-b"}
	heldByCaller = tokenEntry{state: tokenHeld, owner: "caller"}
	heldByOther  = tokenEntry{state: tokenHeld, owner: "other-owner"}
	unavailable  = tokenEntry{state: tokenUnavailable}
)

// newCacheFromRows builds a cache over testTokenRange from rows.
func newCacheFromRows(rows ...*persistence.SemaphoreOwnership) *bucketCache {
	c, _ := newBucketCache(testTokenRange, rows)
	return c
}

// copyTokenByOwner returns a copy of the cache's tokenByOwner.
func copyTokenByOwner(c *bucketCache) map[string]int {
	return maps.Clone(c.tokenByOwner)
}

// tokensInState returns the tokens in state, in id order.
func tokensInState(c *bucketCache, state tokenState) []int {
	var ids []int
	for i, entry := range c.tokens {
		if entry.state == state {
			ids = append(ids, c.tokenRange.First+i)
		}
	}
	return ids
}

// getTokenEntry returns a copy of tokenID's entry.
func getTokenEntry(c *bucketCache, tokenID int) tokenEntry {
	return *c.lookupTokenLocked(tokenID)
}

// setTokenEntry sets tokenID's entry through updateTokenLocked, the code the cache's methods use.
func setTokenEntry(t *testing.T, c *bucketCache, tokenID int, entry tokenEntry) {
	t.Helper()
	require.True(t, c.tokenRange.Contains(tokenID))
	c.updateTokenLocked(tokenID, entry)
}

// assertCacheConsistent checks the cache's rules: tokens has one entry per token in the range, and
// tokenByOwner and freeCount match tokens.
func assertCacheConsistent(t *testing.T, c *bucketCache) {
	t.Helper()

	require.Len(t, c.tokens, c.tokenRange.Count, "one entry per token in the range")

	wantTokenByOwner := make(map[string]int)
	wantFreeCount := 0
	for i, entry := range c.tokens {
		tokenID := c.tokenRange.First + i
		switch entry.state {
		case tokenHeld:
			require.NotEmpty(t, entry.owner, "token %d: held with no owner", tokenID)
			require.NotContains(t, wantTokenByOwner, entry.owner, "owner %v holds two tokens", entry.owner)
			wantTokenByOwner[entry.owner] = tokenID
		case tokenFree:
			wantFreeCount++
		}
		if entry.state != tokenHeld {
			assert.Empty(t, entry.owner, "token %d: owner set on a token that is not held", tokenID)
		}
	}
	assert.Equal(t, wantTokenByOwner, c.tokenByOwner, "tokenByOwner must match the held tokens")
	assert.Equal(t, wantFreeCount, c.freeCount, "freeCount must match the free tokens")
}

// Tests the state each token gets from the rows of a load scan.
func TestNewBucketCache(t *testing.T) {
	tests := []struct {
		name            string
		tokenRange      commonsemaphore.TokenRange
		rows            []*persistence.SemaphoreOwnership
		wantFree        []int
		wantOwnerTokens map[string]int
		wantSkipped     skippedRows
	}{
		{
			name:            "no rows: every token is free",
			tokenRange:      testTokenRange,
			wantFree:        []int{1, 2, 3},
			wantOwnerTokens: map[string]int{},
		},
		{
			name:            "range not starting at 1: its tokens are free",
			tokenRange:      commonsemaphore.TokenRange{First: 11, Count: 2},
			wantFree:        []int{11, 12},
			wantOwnerTokens: map[string]int{},
		},
		{
			name:            "token row has a holder: held by that owner",
			tokenRange:      testTokenRange,
			rows:            []*persistence.SemaphoreOwnership{tokenRow(2, "owner-a"), tokenRow(3, "owner-b")},
			wantFree:        []int{1},
			wantOwnerTokens: map[string]int{"owner-a": 2, "owner-b": 3},
		},
		{
			name:            "token row is FREE: free",
			tokenRange:      testTokenRange,
			rows:            []*persistence.SemaphoreOwnership{tokenRow(2, "")},
			wantFree:        []int{1, 2, 3},
			wantOwnerTokens: map[string]int{},
		},
		{
			name:            "owner row or nil row: skipped",
			tokenRange:      testTokenRange,
			rows:            []*persistence.SemaphoreOwnership{ownerRow("owner-a", 2), nil},
			wantFree:        []int{1, 2, 3},
			wantOwnerTokens: map[string]int{},
			wantSkipped:     skippedRows{unreadable: 2},
		},
		{
			// The range comes from the metadata, not the rows.
			name:            "token rows outside the range: skipped, and they hold nothing",
			tokenRange:      testTokenRange,
			rows:            []*persistence.SemaphoreOwnership{tokenRow(0, "owner-a"), tokenRow(4, "owner-b")},
			wantFree:        []int{1, 2, 3},
			wantOwnerTokens: map[string]int{},
			wantSkipped:     skippedRows{outOfRange: 2},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c, skipped := newBucketCache(tc.tokenRange, tc.rows)

			assertCacheConsistent(t, c)
			assert.Equal(t, tc.wantFree, tokensInState(c, tokenFree))
			assert.Equal(t, tc.wantOwnerTokens, copyTokenByOwner(c))
			assert.Empty(t, tokensInState(c, tokenUnavailable))
			assert.Equal(t, tc.wantSkipped, skipped)
		})
	}
}

// Tests that pickFreeToken returns only free tokens, can return each of them, changes nothing, and
// reports none when no token is free.
func TestPickFreeToken(t *testing.T) {
	c := newCacheFromRows(tokenRow(2, "owner-a"))

	seen := map[int]bool{}
	for range 200 {
		tokenID, ok := c.pickFreeToken()
		require.True(t, ok)
		seen[tokenID] = true
	}
	assert.Equal(t, map[int]bool{1: true, 3: true}, seen, "only free tokens, and each of them")
	assert.Equal(t, []int{1, 3}, tokensInState(c, tokenFree), "picking changes nothing")

	setTokenEntry(t, c, 1, unavailable)
	setTokenEntry(t, c, 3, heldByB)
	_, ok := c.pickFreeToken()
	assert.False(t, ok, "no free token is left")
	assertCacheConsistent(t, c)

	// pickFreeToken returns the bucket's first token id plus the position. This guards against
	// accidentally returning position+1, which gives the right token id only in bucket 0.
	c, _ = newBucketCache(commonsemaphore.TokenRange{First: 11, Count: 3}, nil)
	setTokenEntry(t, c, 12, heldByA)
	seen = map[int]bool{}
	for range 200 {
		tokenID, ok := c.pickFreeToken()
		require.True(t, ok)
		seen[tokenID] = true
	}
	assert.Equal(t, map[int]bool{11: true, 13: true}, seen, "range not starting at 1")
	assertCacheConsistent(t, c)
}

// Tests each mark method from every start state of token 2.
func TestMarkToken(t *testing.T) {
	startStates := []struct {
		name  string
		entry tokenEntry
	}{
		{"free", free},
		{"heldByA", heldByA},
		{"heldByB", heldByB},
		{"unavailable", unavailable},
	}

	tests := []struct {
		name string
		mark func(c *bucketCache)
		want tokenEntry
	}{
		{
			name: "held by owner-a",
			mark: func(c *bucketCache) { c.markTokenHeld(2, "owner-a") },
			want: heldByA,
		},
		{
			name: "free",
			mark: func(c *bucketCache) { c.markTokenFree(2) },
			want: free,
		},
		{
			name: "unavailable",
			mark: func(c *bucketCache) { c.markTokenUnavailable(2) },
			want: unavailable,
		},
	}

	for _, tc := range tests {
		for _, start := range startStates {
			t.Run(tc.name+" from "+start.name, func(t *testing.T) {
				c := newCacheFromRows()
				setTokenEntry(t, c, 2, start.entry)

				tc.mark(c)

				assert.Equal(t, tc.want, getTokenEntry(c, 2))
				assertCacheConsistent(t, c)
				assert.Equal(t, free, getTokenEntry(c, 1), "token 1 is untouched")
				assert.Equal(t, free, getTokenEntry(c, 3), "token 3 is untouched")
			})
		}
	}
}

// Tests that when owner-a holds token 1 and is marked holding token 2, token 1 becomes unavailable:
// an owner holds one token, so token 1 is no longer owner-a's, but the database has not said it is
// free.
func TestMarkTokenHeldMarksTheOwnersPreviousTokenUnavailable(t *testing.T) {
	c := newCacheFromRows(tokenRow(1, "owner-a"))

	c.markTokenHeld(2, "owner-a")

	assert.Equal(t, map[string]int{"owner-a": 2}, copyTokenByOwner(c))
	assert.Equal(t, []int{1}, tokensInState(c, tokenUnavailable))
	assert.Equal(t, []int{3}, tokensInState(c, tokenFree))
	assertCacheConsistent(t, c)
}
