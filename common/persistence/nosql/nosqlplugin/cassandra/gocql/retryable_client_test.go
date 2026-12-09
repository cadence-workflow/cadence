package gocql

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common/backoff"
	"github.com/uber/cadence/common/clock"
	"github.com/uber/cadence/common/log/testlogger"
)

func TestRetryableClient_SuccessFirstAttempt(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctrl := gomock.NewController(t)
	mockClient := NewMockClient(ctrl)
	mockSession := NewMockSession(ctrl)
	mockClock := clock.NewMockedTimeSource()

	cfg := ClusterConfig{Hosts: "127.0.0.1", Port: 9042}
	mockClient.EXPECT().CreateSession(cfg).Return(mockSession, nil).Times(1)

	client := NewRetryableClient(mockClient, testlogger.New(t), backoff.WithClock(mockClock))
	session, err := client.CreateSession(cfg)
	require.NoError(t, err)
	assert.Equal(t, mockSession, session)
}

func TestRetryableClient_RetryThenSuccess(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctrl := gomock.NewController(t)
	mockClient := NewMockClient(ctrl)
	mockSession := NewMockSession(ctrl)
	mockClock := clock.NewMockedTimeSource()

	cfg := ClusterConfig{Hosts: "127.0.0.1", Port: 9042}
	gomock.InOrder(
		mockClient.EXPECT().CreateSession(cfg).Return(nil, assert.AnError),
		mockClient.EXPECT().CreateSession(cfg).Return(nil, assert.AnError),
		mockClient.EXPECT().CreateSession(cfg).Return(mockSession, nil),
	)

	go func() {
		mockClock.BlockUntil(1)
		mockClock.Advance(defaultSessionCreationRetryInitialInterval)
		mockClock.BlockUntil(1)
		mockClock.Advance(2 * defaultSessionCreationRetryInitialInterval)
	}()

	client := NewRetryableClient(mockClient, testlogger.New(t), backoff.WithClock(mockClock))
	session, err := client.CreateSession(cfg)
	require.NoError(t, err)
	assert.Equal(t, mockSession, session)
}

func TestRetryableClient_RetryExhausted(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctrl := gomock.NewController(t)
	mockClient := NewMockClient(ctrl)
	mockClock := clock.NewMockedTimeSource()

	cfg := ClusterConfig{Hosts: "127.0.0.1", Port: 9042}
	// ThrottleRetry runs 1 initial attempt + defaultSessionCreationRetryMaximumAttempts retries.
	mockClient.EXPECT().CreateSession(cfg).Return(nil, assert.AnError).Times(defaultSessionCreationRetryMaximumAttempts + 1)

	go func() {
		nextAdvance := defaultSessionCreationRetryInitialInterval
		for i := 0; i < defaultSessionCreationRetryMaximumAttempts; i++ {
			mockClock.BlockUntil(1)
			mockClock.Advance(nextAdvance)
			nextAdvance *= 2
		}
	}()

	client := NewRetryableClient(mockClient, testlogger.New(t), backoff.WithClock(mockClock))
	session, err := client.CreateSession(cfg)
	assert.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, session)
}

func TestRetryableClient_ExpirationStopsRetries(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctrl := gomock.NewController(t)
	mockClient := NewMockClient(ctrl)
	mockClock := clock.NewMockedTimeSource()

	cfg := ClusterConfig{Hosts: "127.0.0.1", Port: 9042}
	mockClient.EXPECT().CreateSession(cfg).DoAndReturn(func(ClusterConfig) (Session, error) {
		mockClock.Advance(defaultSessionCreationRetryExpirationInterval)
		return nil, assert.AnError
	}).Times(1)

	client := NewRetryableClient(mockClient, testlogger.New(t), backoff.WithClock(mockClock))
	session, err := client.CreateSession(cfg)
	assert.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, session)
}

func TestRetryableClient_NilLogger(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctrl := gomock.NewController(t)
	mockClient := NewMockClient(ctrl)
	mockSession := NewMockSession(ctrl)
	mockClock := clock.NewMockedTimeSource()

	cfg := ClusterConfig{Hosts: "127.0.0.1", Port: 9042}
	gomock.InOrder(
		mockClient.EXPECT().CreateSession(cfg).Return(nil, assert.AnError),
		mockClient.EXPECT().CreateSession(cfg).Return(mockSession, nil),
	)

	go func() {
		mockClock.BlockUntil(1)
		mockClock.Advance(defaultSessionCreationRetryInitialInterval)
	}()

	client := NewRetryableClient(mockClient, nil, backoff.WithClock(mockClock))
	session, err := client.CreateSession(cfg)
	require.NoError(t, err)
	assert.Equal(t, mockSession, session)
}

func TestRetryableClient_DelegatesErrorCheckers(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := NewMockClient(ctrl)

	mockClient.EXPECT().IsNotFoundError(assert.AnError).Return(true)
	mockClient.EXPECT().IsTimeoutError(assert.AnError).Return(true)
	mockClient.EXPECT().IsThrottlingError(assert.AnError).Return(true)
	mockClient.EXPECT().IsDBUnavailableError(assert.AnError).Return(true)
	mockClient.EXPECT().IsCassandraConsistencyError(assert.AnError).Return(true)
	mockClient.EXPECT().IsSchemaElementExistsError(assert.AnError).Return(true)

	client := NewRetryableClient(mockClient, testlogger.New(t))
	assert.True(t, client.IsNotFoundError(assert.AnError))
	assert.True(t, client.IsTimeoutError(assert.AnError))
	assert.True(t, client.IsThrottlingError(assert.AnError))
	assert.True(t, client.IsDBUnavailableError(assert.AnError))
	assert.True(t, client.IsCassandraConsistencyError(assert.AnError))
	assert.True(t, client.IsSchemaElementExistsError(assert.AnError))
}
