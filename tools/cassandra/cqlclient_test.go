// The MIT License (MIT)

// Copyright (c) 2017-2020 Uber Technologies Inc.

// Permission is hereby granted, free of charge, to any person obtaining a copy
// of this software and associated documentation files (the "Software"), to deal
// in the Software without restriction, including without limitation the rights
// to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
// copies of the Software, and to permit persons to whom the Software is
// furnished to do so, subject to the following conditions:
//
// The above copyright notice and this permission notice shall be included in all
// copies or substantial portions of the Software.
//
// THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
// IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
// FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
// AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
// LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
// OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
// SOFTWARE.

package cassandra

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common/config"
	"github.com/uber/cadence/common/persistence/nosql/nosqlplugin/cassandra/gocql"
)

func TestNewCQLClient(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctrl := gomock.NewController(t)
	mockClient := gocql.NewMockClient(ctrl)
	mockSession := gocql.NewMockSession(ctrl)
	cfg := configuration()
	expectedCfg := expectedConfig()

	mockClient.EXPECT().CreateSession(expectedCfg).Return(mockSession, nil).Times(1)

	cqlClient, err := newCQLClient(cfg, gocql.One, mockClient)
	require.NoError(t, err)

	cqlClientImpl, ok := cqlClient.(*CqlClientImpl)
	require.True(t, ok)

	assert.Equal(t, 333, cqlClientImpl.nReplicas)
	assert.Equal(t, cfg, cqlClientImpl.cfg)
	assert.Equal(t, mockSession, cqlClientImpl.session)
}

func TestNewCQLClient_Fail(t *testing.T) {
	defer goleak.VerifyNone(t)

	ctrl := gomock.NewController(t)
	mockClient := gocql.NewMockClient(ctrl)
	cfg := configuration()
	expectedCfg := expectedConfig()

	mockClient.EXPECT().CreateSession(expectedCfg).Return(nil, assert.AnError).Times(1)

	cqlClient, err := newCQLClient(cfg, gocql.One, mockClient)
	assert.ErrorIs(t, err, assert.AnError)
	assert.Nil(t, cqlClient)
}

func configuration() *CQLClientConfig {
	return &CQLClientConfig{
		Hosts:                 "testHost",
		Port:                  1234,
		User:                  "testUser",
		Password:              "testPassword",
		AllowedAuthenticators: []string{"testAuthenticator"},
		Keyspace:              "testKeyspace",
		Timeout:               111,
		ConnectTimeout:        222,
		NumReplicas:           333,
		ProtoVersion:          444,
		TLS:                   &config.TLS{Enabled: true},
	}
}

func expectedConfig() gocql.ClusterConfig {
	return gocql.ClusterConfig{
		Hosts:                 "testHost",
		Port:                  1234,
		User:                  "testUser",
		Password:              "testPassword",
		AllowedAuthenticators: []string{"testAuthenticator"},
		Keyspace:              "testKeyspace",
		TLS:                   &config.TLS{Enabled: true},
		Timeout:               111 * time.Second,
		ConnectTimeout:        222 * time.Second,
		ProtoVersion:          444,
		Consistency:           gocql.One,
	}
}
