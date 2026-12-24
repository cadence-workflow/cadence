package elasticsearch

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"

	"github.com/olivere/elastic/v7"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common/definition"
	"github.com/uber/cadence/common/dynamicconfig/dynamicproperties"
	es "github.com/uber/cadence/common/elasticsearch"
	"github.com/uber/cadence/common/elasticsearch/client"
	"github.com/uber/cadence/common/log/testlogger"
	p "github.com/uber/cadence/common/persistence"
	"github.com/uber/cadence/common/service"
)

// errCaseInsensitiveUnsupported is the error Elasticsearch 6.x and 7.0-7.9 return for the probe query.
var errCaseInsensitiveUnsupported = &elastic.Error{
	Status: http.StatusBadRequest,
	Details: &elastic.ErrorDetails{
		Type:   "parsing_exception",
		Reason: "[wildcard] query does not support [case_insensitive]",
	},
}

func TestLikeQueryCaseInsensitiveSupport(t *testing.T) {
	const (
		domainID = "test-domain"
		likeSQL  = "WorkflowID LIKE 'order%'"
	)
	// Only the option is checked, not the exact wildcard value.
	const wildcard = `{"wildcard":{"WorkflowID":{"value":"order*`

	apis := map[string]struct {
		expect func(m *client.MockClient, body *string)
		call   func(v *esVisibilityStore) error
	}{
		"list": {
			expect: func(m *client.MockClient, body *string) {
				m.EXPECT().Search(gomock.Any(), testIndex, gomock.Any()).DoAndReturn(
					func(_ context.Context, _, query string) (*client.Response, error) {
						*body = query
						return &client.Response{Hits: &client.SearchHits{}}, nil
					}).Times(2)
			},
			call: func(v *esVisibilityStore) error {
				_, err := v.ListWorkflowExecutions(context.Background(), &p.ListWorkflowExecutionsByQueryRequest{
					DomainUUID: domainID, Query: likeSQL, PageSize: 10,
				})
				return err
			},
		},
		"scan": {
			expect: func(m *client.MockClient, body *string) {
				m.EXPECT().Scroll(gomock.Any(), testIndex, gomock.Any(), "").DoAndReturn(
					func(_ context.Context, _, query, _ string) (*client.Response, error) {
						*body = query
						return &client.Response{Hits: &client.SearchHits{}}, nil
					}).Times(2)
			},
			call: func(v *esVisibilityStore) error {
				_, err := v.ScanWorkflowExecutions(context.Background(), &p.ListWorkflowExecutionsByQueryRequest{
					DomainUUID: domainID, Query: likeSQL, PageSize: 10,
				})
				return err
			},
		},
		"count": {
			expect: func(m *client.MockClient, body *string) {
				m.EXPECT().Count(gomock.Any(), testIndex, gomock.Not(wildcardCaseInsensitiveProbe)).DoAndReturn(
					func(_ context.Context, _, query string) (int64, error) {
						*body = query
						return 0, nil
					}).Times(2)
			},
			call: func(v *esVisibilityStore) error {
				_, err := v.CountWorkflowExecutions(context.Background(), &p.CountWorkflowExecutionsRequest{
					DomainUUID: domainID, Query: likeSQL,
				})
				return err
			},
		},
	}
	clusters := map[string]struct {
		probeErr            error
		probes              int
		wantCaseInsensitive bool
		wantState           int32
	}{
		"cluster accepts case_insensitive": {
			probeErr:            nil,
			probes:              1,
			wantCaseInsensitive: true,
			wantState:           wildcardCaseInsensitiveSupported,
		},
		"cluster rejects case_insensitive": {
			probeErr:  errCaseInsensitiveUnsupported,
			probes:    1,
			wantState: wildcardCaseInsensitiveUnsupported,
		},
		"probe fails for another reason": {
			probeErr:            errors.New("connection refused"),
			probes:              2, // the result is not cached, so the next query probes again
			wantCaseInsensitive: true,
			wantState:           wildcardCaseInsensitiveUnknown,
		},
	}

	for apiName, api := range apis {
		for clusterName, cluster := range clusters {
			t.Run(apiName+"/"+clusterName, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				mockClient := client.NewMockClient(ctrl)
				mockClient.EXPECT().Count(gomock.Any(), testIndex, wildcardCaseInsensitiveProbe).
					Return(int64(0), cluster.probeErr).Times(cluster.probes)
				var body string
				api.expect(mockClient, &body)

				store := newWildcardTestStore(t, mockClient)
				for i := 0; i < 2; i++ {
					require.NoError(t, api.call(store))
					assert.Contains(t, body, wildcard)
					if cluster.wantCaseInsensitive {
						assert.Contains(t, body, `"case_insensitive":true`)
					} else {
						assert.NotContains(t, body, "case_insensitive")
					}
				}
				assert.Equal(t, cluster.wantState, store.wildcardCaseInsensitive.Load())
			})
		}
	}
}

func TestWildcardDSLConcurrentUse(t *testing.T) {
	const (
		dsl  = `{"query":{"bool":{"must":[{"wildcard":{"WorkflowID":{"value":"order*","case_insensitive":true}}}]}}}`
		want = `{"query":{"bool":{"must":[{"wildcard":{"WorkflowID":{"value":"order*"}}}]}}}`
	)
	ctrl := gomock.NewController(t)
	mockClient := client.NewMockClient(ctrl)
	// Requests that arrive before the first probe returns may each probe once.
	mockClient.EXPECT().Count(gomock.Any(), testIndex, wildcardCaseInsensitiveProbe).
		Return(int64(0), errCaseInsensitiveUnsupported).MinTimes(1)
	store := newWildcardTestStore(t, mockClient)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				assert.Equal(t, want, store.wildcardDSL(context.Background(), dsl))
			}
		}()
	}
	wg.Wait()
	assert.Equal(t, wildcardCaseInsensitiveUnsupported, store.wildcardCaseInsensitive.Load())
}

func TestQueryWithoutLikeDoesNotProbe(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := client.NewMockClient(ctrl)
	mockClient.EXPECT().Count(gomock.Any(), testIndex, gomock.Not(wildcardCaseInsensitiveProbe)).Return(int64(3), nil)

	store := newWildcardTestStore(t, mockClient)
	resp, err := store.CountWorkflowExecutions(context.Background(), &p.CountWorkflowExecutionsRequest{
		DomainUUID: "test-domain", Query: "WorkflowID = 'order-1'",
	})
	require.NoError(t, err)
	assert.Equal(t, int64(3), resp.Count)
	assert.Equal(t, wildcardCaseInsensitiveUnknown, store.wildcardCaseInsensitive.Load())
}

func TestRemoveWildcardCaseInsensitive(t *testing.T) {
	tests := map[string]struct {
		dsl  string
		want string
	}{
		"no wildcard query": {
			dsl:  `{"query":{"match_phrase":{"WorkflowID":{"query":"order"}}}}`,
			want: `{"query":{"match_phrase":{"WorkflowID":{"query":"order"}}}}`,
		},
		"nested wildcard queries": {
			dsl:  `{"query":{"bool":{"must":[{"wildcard":{"WorkflowID":{"value":"a*","case_insensitive":true}}},{"bool":{"should":[{"wildcard":{"WorkflowType":{"value":"*b","case_insensitive":true}}}]}}]}},"from":0}`,
			want: `{"query":{"bool":{"must":[{"wildcard":{"WorkflowID":{"value":"a*"}}},{"bool":{"should":[{"wildcard":{"WorkflowType":{"value":"*b"}}}]}}]}},"from":0}`,
		},
		"values that look like the option are kept": {
			dsl:  `{"query":{"bool":{"must":[{"match_phrase":{"case_insensitive":{"query":"case_insensitive"}}},{"wildcard":{"WorkflowID":{"value":"case_insensitive*","case_insensitive":true}}}]}}}`,
			want: `{"query":{"bool":{"must":[{"match_phrase":{"case_insensitive":{"query":"case_insensitive"}}},{"wildcard":{"WorkflowID":{"value":"case_insensitive*"}}}]}}}`,
		},
		"invalid JSON is returned unchanged": {
			dsl:  `{"case_insensitive":`,
			want: `{"case_insensitive":`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, removeWildcardCaseInsensitive(tc.dsl))
		})
	}
}

func newWildcardTestStore(t *testing.T, c client.Client) *esVisibilityStore {
	config := &service.Config{
		ESIndexMaxResultWindow: dynamicproperties.GetIntPropertyFn(esIndexMaxResultWindow),
		ValidSearchAttributes:  dynamicproperties.GetMapPropertyFn(definition.GetDefaultIndexedKeys()),
	}
	esClient := &es.ESClient{Client: c, Logger: testlogger.New(t)}
	return NewElasticSearchVisibilityStore(esClient, testIndex, nil, config, testlogger.New(t)).(*esVisibilityStore)
}
