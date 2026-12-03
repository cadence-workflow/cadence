package api

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIgnoreCallerCancellation(t *testing.T) {
	pollErr := errors.New("poll failed")

	t.Run("caller is gone", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		assert.NoError(t, ignoreCallerCancellation(ctx, pollErr))
	})

	t.Run("caller is still waiting", func(t *testing.T) {
		assert.Equal(t, pollErr, ignoreCallerCancellation(context.Background(), pollErr))
	})
}
