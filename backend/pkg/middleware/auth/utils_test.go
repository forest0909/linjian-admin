package auth

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go-wind-admin/third_party/go-utils/trans"
	authz "go-wind-admin/third_party/kratos-authz/middleware"

	authenticationV1 "go-wind-admin/api/gen/go/authentication/service/v1"
)

// TestProcessAuthz_NoProject 鉴权不分域：声明里不带 project，令牌载荷里残留的
// tid（升级前签发）也不会带进去。引擎拿到空 project 时按通配符匹配。
func TestProcessAuthz_NoProject(t *testing.T) {
	for _, tid := range []*uint32{nil, trans.Ptr(uint32(0)), trans.Ptr(uint32(5))} {
		payload := &authenticationV1.UserTokenPayload{TenantId: tid, Roles: []string{"r1"}}
		ctx, err := processAuthz(context.Background(), &fakeTransporter{hdr: fakeHeader{}, op: "/fake.Test/Op"}, payload)
		require.NoError(t, err)

		claims, ok := authz.FromContext(ctx)
		require.True(t, ok)
		require.Nil(t, claims.Project)
		require.Equal(t, []string{"r1"}, *claims.Subjects)
	}
}

// 路由的路径模板保留 proto 的下划线（{user_id}），接口表来自 OpenAPI（{userId}）。
// 鉴权前要转成驼峰，否则多词路径参数的接口，非平台管理员永远 403。
func TestOpenAPIPathTemplate(t *testing.T) {
	cases := map[string]string{
		"/admin/v1/users/{user_id}/password":    "/admin/v1/users/{userId}/password",
		"/admin/v1/tasks/type-name/{type_name}": "/admin/v1/tasks/type-name/{typeName}",
		"/admin/v1/a/{first_id}/b/{second_id}":  "/admin/v1/a/{firstId}/b/{secondId}",
		"/admin/v1/users/{id}":                  "/admin/v1/users/{id}",
		"/admin/v1/user_profile/list":           "/admin/v1/user_profile/list",
		"":                                      "",
	}
	for in, want := range cases {
		require.Equal(t, want, openAPIPathTemplate(in), in)
	}
}
