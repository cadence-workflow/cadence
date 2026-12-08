package accesscontrolled

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/uber/cadence/common"
	"github.com/uber/cadence/common/authorization"
	"github.com/uber/cadence/common/cache"
	"github.com/uber/cadence/common/config"
	"github.com/uber/cadence/common/metrics"
	"github.com/uber/cadence/common/resource"
	"github.com/uber/cadence/common/types"
	"github.com/uber/cadence/service/frontend/api"
	"github.com/uber/cadence/service/frontend/validate"
)

func TestTaskTokenAPIsAuthorizeByTokenDomain(t *testing.T) {
	serializer := common.NewJSONTaskTokenSerializer()
	token, err := serializer.Serialize(&common.TaskToken{DomainID: "domain-id"})
	require.NoError(t, err)
	queryToken, err := serializer.SerializeQueryTaskToken(&common.QueryTaskToken{DomainID: "domain-id"})
	require.NoError(t, err)

	calls := map[string]func(h api.Handler) error{
		"RecordActivityTaskHeartbeat": func(h api.Handler) error {
			_, err := h.RecordActivityTaskHeartbeat(context.Background(), &types.RecordActivityTaskHeartbeatRequest{TaskToken: token})
			return err
		},
		"RespondActivityTaskCompleted": func(h api.Handler) error {
			return h.RespondActivityTaskCompleted(context.Background(), &types.RespondActivityTaskCompletedRequest{TaskToken: token})
		},
		"RespondActivityTaskFailed": func(h api.Handler) error {
			return h.RespondActivityTaskFailed(context.Background(), &types.RespondActivityTaskFailedRequest{TaskToken: token})
		},
		"RespondActivityTaskCanceled": func(h api.Handler) error {
			return h.RespondActivityTaskCanceled(context.Background(), &types.RespondActivityTaskCanceledRequest{TaskToken: token})
		},
		"RespondDecisionTaskCompleted": func(h api.Handler) error {
			_, err := h.RespondDecisionTaskCompleted(context.Background(), &types.RespondDecisionTaskCompletedRequest{TaskToken: token})
			return err
		},
		"RespondDecisionTaskFailed": func(h api.Handler) error {
			return h.RespondDecisionTaskFailed(context.Background(), &types.RespondDecisionTaskFailedRequest{TaskToken: token})
		},
		"RespondQueryTaskCompleted": func(h api.Handler) error {
			return h.RespondQueryTaskCompleted(context.Background(), &types.RespondQueryTaskCompletedRequest{TaskToken: queryToken})
		},
	}

	for name, call := range calls {
		for _, allow := range []bool{true, false} {
			t.Run(name, func(t *testing.T) {
				ctrl := gomock.NewController(t)
				domainCache := cache.NewMockDomainCache(ctrl)
				domainCache.EXPECT().GetDomainName("domain-id").Return("my-domain", nil)
				res := resource.NewMockResource(ctrl)
				res.EXPECT().GetDomainCache().Return(domainCache).AnyTimes()
				res.EXPECT().GetMetricsClient().Return(metrics.NewNoopMetricsClient()).AnyTimes()

				decision := authorization.DecisionDeny
				if allow {
					decision = authorization.DecisionAllow
				}
				authorizer := authorization.NewMockAuthorizer(ctrl)
				authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any()).DoAndReturn(
					func(_ context.Context, attr *authorization.Attributes) (authorization.Result, error) {
						assert.Equal(t, name, attr.APIName)
						assert.Equal(t, "my-domain", attr.DomainName)
						assert.Equal(t, authorization.PermissionProcess, attr.Permission)
						return authorization.Result{Decision: decision}, nil
					})

				inner := api.NewMockHandler(ctrl)
				if allow {
					expectInnerCall(inner, name)
				}

				err := call(NewAPIHandler(inner, res, authorizer, config.Authorization{}))
				if allow {
					assert.NoError(t, err)
				} else {
					assert.ErrorIs(t, err, errUnauthorized)
				}
			})
		}
	}
}

func TestTaskTokenAPIsInvalidToken(t *testing.T) {
	ctrl := gomock.NewController(t)
	res := resource.NewMockResource(ctrl)
	res.EXPECT().GetMetricsClient().Return(metrics.NewNoopMetricsClient()).AnyTimes()
	// no authorizer call and no inner call are expected
	h := NewAPIHandler(api.NewMockHandler(ctrl), res, authorization.NewMockAuthorizer(ctrl), config.Authorization{})

	err := h.RespondActivityTaskCompleted(context.Background(), &types.RespondActivityTaskCompletedRequest{TaskToken: []byte("garbage")})
	assert.Error(t, err)
}

func expectInnerCall(m *api.MockHandler, name string) {
	switch name {
	case "RecordActivityTaskHeartbeat":
		m.EXPECT().RecordActivityTaskHeartbeat(gomock.Any(), gomock.Any()).Return(&types.RecordActivityTaskHeartbeatResponse{}, nil)
	case "RespondActivityTaskCompleted":
		m.EXPECT().RespondActivityTaskCompleted(gomock.Any(), gomock.Any()).Return(nil)
	case "RespondActivityTaskFailed":
		m.EXPECT().RespondActivityTaskFailed(gomock.Any(), gomock.Any()).Return(nil)
	case "RespondActivityTaskCanceled":
		m.EXPECT().RespondActivityTaskCanceled(gomock.Any(), gomock.Any()).Return(nil)
	case "RespondDecisionTaskCompleted":
		m.EXPECT().RespondDecisionTaskCompleted(gomock.Any(), gomock.Any()).Return(&types.RespondDecisionTaskCompletedResponse{}, nil)
	case "RespondDecisionTaskFailed":
		m.EXPECT().RespondDecisionTaskFailed(gomock.Any(), gomock.Any()).Return(nil)
	case "RespondQueryTaskCompleted":
		m.EXPECT().RespondQueryTaskCompleted(gomock.Any(), gomock.Any()).Return(nil)
	}
}

func TestTaskTokenAPIsNilRequest(t *testing.T) {
	ctrl := gomock.NewController(t)
	res := resource.NewMockResource(ctrl)
	res.EXPECT().GetMetricsClient().Return(metrics.NewNoopMetricsClient()).AnyTimes()
	h := NewAPIHandler(api.NewMockHandler(ctrl), res, authorization.NewMockAuthorizer(ctrl), config.Authorization{})
	ctx := context.Background()

	_, err := h.RecordActivityTaskHeartbeat(ctx, nil)
	assert.ErrorIs(t, err, validate.ErrRequestNotSet)
	_, err = h.RespondDecisionTaskCompleted(ctx, nil)
	assert.ErrorIs(t, err, validate.ErrRequestNotSet)
	assert.ErrorIs(t, h.RespondActivityTaskCompleted(ctx, nil), validate.ErrRequestNotSet)
	assert.ErrorIs(t, h.RespondActivityTaskFailed(ctx, nil), validate.ErrRequestNotSet)
	assert.ErrorIs(t, h.RespondActivityTaskCanceled(ctx, nil), validate.ErrRequestNotSet)
	assert.ErrorIs(t, h.RespondDecisionTaskFailed(ctx, nil), validate.ErrRequestNotSet)
	assert.ErrorIs(t, h.RespondQueryTaskCompleted(ctx, nil), validate.ErrRequestNotSet)
}

func TestListFailoverHistoryAuthorizesByFilterDomainID(t *testing.T) {
	req := &types.ListFailoverHistoryRequest{Filters: &types.ListFailoverHistoryRequestFilters{DomainID: "domain-id"}}

	for _, allow := range []bool{true, false} {
		ctrl := gomock.NewController(t)
		domainCache := cache.NewMockDomainCache(ctrl)
		domainCache.EXPECT().GetDomainName("domain-id").Return("my-domain", nil)
		res := resource.NewMockResource(ctrl)
		res.EXPECT().GetDomainCache().Return(domainCache).AnyTimes()
		res.EXPECT().GetMetricsClient().Return(metrics.NewNoopMetricsClient()).AnyTimes()

		decision := authorization.DecisionDeny
		if allow {
			decision = authorization.DecisionAllow
		}
		authorizer := authorization.NewMockAuthorizer(ctrl)
		authorizer.EXPECT().Authorize(gomock.Any(), gomock.Any()).DoAndReturn(
			func(_ context.Context, attr *authorization.Attributes) (authorization.Result, error) {
				assert.Equal(t, "ListFailoverHistory", attr.APIName)
				assert.Equal(t, "my-domain", attr.DomainName)
				assert.Equal(t, authorization.PermissionRead, attr.Permission)
				return authorization.Result{Decision: decision}, nil
			})
		inner := api.NewMockHandler(ctrl)
		if allow {
			inner.EXPECT().ListFailoverHistory(gomock.Any(), req).Return(&types.ListFailoverHistoryResponse{}, nil)
		}

		h := NewAPIHandler(inner, res, authorizer, config.Authorization{})
		_, err := h.ListFailoverHistory(context.Background(), req)
		if allow {
			assert.NoError(t, err)
		} else {
			assert.ErrorIs(t, err, errUnauthorized)
		}
	}
}

func TestListFailoverHistoryMissingDomainID(t *testing.T) {
	ctrl := gomock.NewController(t)
	res := resource.NewMockResource(ctrl)
	res.EXPECT().GetMetricsClient().Return(metrics.NewNoopMetricsClient()).AnyTimes()
	h := NewAPIHandler(api.NewMockHandler(ctrl), res, authorization.NewMockAuthorizer(ctrl), config.Authorization{})

	for _, req := range []*types.ListFailoverHistoryRequest{nil, {}, {Filters: &types.ListFailoverHistoryRequestFilters{}}} {
		_, err := h.ListFailoverHistory(context.Background(), req)
		var badReq *types.BadRequestError
		assert.ErrorAs(t, err, &badReq)
	}
}
