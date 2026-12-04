package gocql

import (
	"context"
	"time"

	"github.com/uber/cadence/common/backoff"
	"github.com/uber/cadence/common/log"
	"github.com/uber/cadence/common/log/tag"
)

const (
	defaultSessionCreationRetryInitialInterval    = time.Second
	defaultSessionCreationRetryExpirationInterval = 30 * time.Second
	// ThrottleRetry performs 1 initial attempt plus MaximumAttempts retries (4 total attempts).
	defaultSessionCreationRetryMaximumAttempts = 3
)

type retryableClient struct {
	Client
	throttleRetry *backoff.ThrottleRetry
	logger        log.Logger
}

// NewRetryableClient wraps a gocql.Client so CreateSession retries on failure
// with exponential backoff.
func NewRetryableClient(client Client, logger log.Logger, opts ...backoff.ThrottleRetryOption) Client {
	if logger == nil {
		logger = log.NewNoop()
	}

	policy := backoff.NewExponentialRetryPolicy(defaultSessionCreationRetryInitialInterval)
	policy.SetExpirationInterval(defaultSessionCreationRetryExpirationInterval)
	policy.SetMaximumAttempts(defaultSessionCreationRetryMaximumAttempts)

	retryOpts := []backoff.ThrottleRetryOption{
		backoff.WithRetryPolicy(policy),
		backoff.WithRetryableError(func(err error) bool { return true }),
	}
	retryOpts = append(retryOpts, opts...)

	return &retryableClient{
		Client:        client,
		throttleRetry: backoff.NewThrottleRetry(retryOpts...),
		logger:        logger,
	}
}

func (c *retryableClient) CreateSession(cfg ClusterConfig) (Session, error) {
	var session Session
	err := c.throttleRetry.Do(context.Background(), func(ctx context.Context) error {
		var createErr error
		session, createErr = c.Client.CreateSession(cfg)
		if createErr != nil {
			c.logger.Warn("failed to create cassandra session",
				tag.Attempt(int32(backoff.GetRetryCountFromContext(ctx)+1)),
				tag.Error(createErr),
			)
		}
		return createErr
	})
	if err != nil {
		return nil, err
	}
	return session, nil
}
