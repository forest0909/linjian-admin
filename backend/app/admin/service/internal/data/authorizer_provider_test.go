package data

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	khttp "github.com/go-kratos/kratos/v2/transport/http"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	authenticationV1 "go-wind-admin/api/gen/go/authentication/service/v1"
	permissionV1 "go-wind-admin/api/gen/go/permission/service/v1"
	"go-wind-admin/app/admin/service/internal/data/enttest"
	"go-wind-admin/pkg/constants"
	"go-wind-admin/pkg/middleware/auth"
	"go-wind-admin/third_party/go-utils/authorizer"
	"go-wind-admin/third_party/go-utils/trans"
	authzEngine "go-wind-admin/third_party/kratos-authz/engine"
	authz "go-wind-admin/third_party/kratos-authz/middleware"
	conf "go-wind-admin/third_party/kratos-bootstrap/api/gen/go/conf/v1"
	bLogger "go-wind-admin/third_party/kratos-bootstrap/logger"
)

func TestNewAuthorizerEngineConfig(t *testing.T) {
	cfg, err := NewAuthorizerEngineConfig(&conf.Bootstrap{Authz: &conf.Authorization{Type: "casbin"}})
	require.NoError(t, err)
	require.Equal(t, "casbin", cfg.Type)

	// 缺省、拼错、noop、opa 都必须报错，不能静默退回放行一切的 noop
	for _, bad := range []*conf.Bootstrap{
		nil,
		{},
		{Authz: &conf.Authorization{Type: ""}},
		{Authz: &conf.Authorization{Type: "noop"}},
		{Authz: &conf.Authorization{Type: "opa"}},
		{Authz: &conf.Authorization{Type: "casbn"}},
	} {
		_, err := NewAuthorizerEngineConfig(bad)
		require.Error(t, err, "config %v must be rejected", bad)
	}
}

type staticPolicyProvider struct{ data authorizer.PermissionDataMap }

func (p staticPolicyProvider) ProvideModels(string) authorizer.ModelDataMap { return nil }
func (p staticPolicyProvider) ProvidePolicies(context.Context) (authorizer.PermissionDataMap, error) {
	return p.data, nil
}

// TestAuthorizerChain_RoleEnforcement 走完整链路：策略从库里装（AuthorizerProvider），
// 请求经过认证中间件和 casbin 鉴权中间件。平台管理员放行全部接口；普通角色只放行绑定的
// 接口（含路径参数模板）；没有角色的用户一律 403。升级前签发、带 tid 的令牌载荷结果和
// 不带的完全一样。
func TestAuthorizerChain_RoleEnforcement(t *testing.T) {
	ec := enttest.NewEntClientForTest(t)
	ctx := enttest.NewSystemContext(context.Background())
	cli := ec.Client()

	usersAPI := cli.Api.Create().SetPath("/admin/v1/users").SetMethod("GET").SaveX(ctx)
	deleteRoleAPI := cli.Api.Create().SetPath("/admin/v1/roles/{id}").SetMethod("DELETE").SaveX(ctx)
	cli.Api.Create().SetPath("/admin/v1/users/{userId}/miniapp-bindings").SetMethod("GET").SaveX(ctx)
	cli.Api.Create().SetPath("/admin/v1/users").SetMethod("POST").SaveX(ctx)

	cli.Role.Create().SetCode(constants.PlatformAdminRoleCode).SetName("平台管理员").SaveX(ctx)
	editor := cli.Role.Create().SetCode("editor").SetName("editor").SaveX(ctx)
	perm := cli.Permission.Create().SetCode("editor:perm").SetName("editor").SaveX(ctx)
	cli.RolePermission.Create().SetRoleID(editor.ID).SetPermissionID(perm.ID).SaveX(ctx)
	cli.PermissionApi.Create().SetPermissionID(perm.ID).SetAPIID(usersAPI.ID).SaveX(ctx)
	cli.PermissionApi.Create().SetPermissionID(perm.ID).SetAPIID(deleteRoleAPI.ID).SaveX(ctx)

	provider := &AuthorizerProvider{log: bLogger.NewHelper(bLogger.NopLogger()), roleRepo: NewRoleRepoForTest(ec), apiRepo: NewApiRepoForTest(ec)}
	az := authorizer.NewAuthorizer(ctx, bLogger.NopLogger(), &authorizer.EngineConfig{Type: "casbin"}, provider)
	require.NoError(t, az.ResetPolicies(ctx))

	payloads := map[string]*authenticationV1.UserTokenPayload{
		"admin":         {UserId: 1, Roles: []string{constants.PlatformAdminRoleCode}},
		"editor":        {UserId: 2, Roles: []string{"editor"}},
		"legacy-editor": {UserId: 2, Roles: []string{"editor"}, TenantId: trans.Ptr(uint32(7))},
		"norole":        {UserId: 3},
	}
	checker := auth.NewAccessTokenCheckerFromFuncs(func(_ context.Context, token string, _ bool) (bool, *authenticationV1.UserTokenPayload) {
		p, ok := payloads[token]
		return ok, p
	}, nil)
	srv := khttp.NewServer(khttp.Middleware(
		auth.Server(auth.WithAccessTokenChecker(checker), auth.WithInjectMetadata(false)),
		authz.Server(az.Engine()),
	))
	ok := func(c khttp.Context) error {
		h := c.Middleware(func(context.Context, interface{}) (interface{}, error) { return "ok", nil })
		if _, err := h(c, nil); err != nil {
			return err
		}
		return c.String(http.StatusOK, "ok")
	}
	r := srv.Route("/")
	r.GET("/admin/v1/users", ok)
	r.POST("/admin/v1/users", ok)
	r.DELETE("/admin/v1/roles/{id}", ok)
	r.GET("/admin/v1/users/{user_id}/miniapp-bindings", ok)

	do := func(method, path, token string) int {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		return rec.Code
	}

	cases := []struct {
		method, path          string
		admin, editor, norole int
	}{
		{"GET", "/admin/v1/users", 200, 200, 403},
		{"DELETE", "/admin/v1/roles/5", 200, 200, 403},
		{"GET", "/admin/v1/users/9/miniapp-bindings", 200, 403, 403},
		{"POST", "/admin/v1/users", 200, 403, 403},
	}
	for _, c := range cases {
		require.Equal(t, c.admin, do(c.method, c.path, "admin"), "platform admin %s %s", c.method, c.path)
		require.Equal(t, c.editor, do(c.method, c.path, "editor"), "editor %s %s", c.method, c.path)
		require.Equal(t, c.editor, do(c.method, c.path, "legacy-editor"), "editor with legacy tid %s %s", c.method, c.path)
		require.Equal(t, c.norole, do(c.method, c.path, "norole"), "no role %s %s", c.method, c.path)
	}
}

// TestCasbinPlatformAdminWildcard 平台管理员的通配策略放行所有路径和方法。
func TestCasbinPlatformAdminWildcard(t *testing.T) {
	ctx := context.Background()
	a := authorizer.NewAuthorizer(ctx, bLogger.NopLogger(), &authorizer.EngineConfig{Type: "casbin"}, staticPolicyProvider{
		data: authorizer.PermissionDataMap{
			"platform:admin": {{Path: "/*", Method: "ANY"}},
		},
	})
	require.NoError(t, a.ResetPolicies(ctx))
	e := a.Engine()

	for _, c := range []struct{ method, path string }{
		{"GET", "/admin/v1/users"},
		{"DELETE", "/admin/v1/roles/{id}"},
		{"POST", "/admin/v1/apis/sync"},
	} {
		ok, err := e.IsAuthorized(ctx, "platform:admin", authzEngine.Action(c.method), authzEngine.Resource(c.path), "")
		require.NoError(t, err)
		require.True(t, ok, "%s %s", c.method, c.path)
	}
	ok, err := e.IsAuthorized(ctx, "other", "GET", "/admin/v1/users", "")
	require.NoError(t, err)
	require.False(t, ok, "通配策略只属于平台管理员角色")
}

// TestAuthorizerProviderDisabledApi 普通角色经权限点绑定一个接口：ON 可访问，
// 置 OFF 并重建策略后拒绝，再置回 ON 后恢复。此前策略装载不看接口状态，停用不生效。
func TestAuthorizerProviderDisabledApi(t *testing.T) {
	ec := enttest.NewEntClientForTest(t)
	ctx := enttest.NewSystemContext(context.Background())
	cli := ec.Client()

	api := cli.Api.Create().SetPath("/admin/v1/disable-probe").SetMethod("GET").SaveX(ctx)
	role := cli.Role.Create().SetCode("probe:operator").SetName("probe").SaveX(ctx)
	perm := cli.Permission.Create().SetCode("probe:view").SetName("probe").SaveX(ctx)
	cli.RolePermission.Create().SetRoleID(role.ID).SetPermissionID(perm.ID).SaveX(ctx)
	cli.PermissionApi.Create().SetPermissionID(perm.ID).SetAPIID(api.ID).SaveX(ctx)

	apiRepo := NewApiRepoForTest(ec)
	provider := &AuthorizerProvider{log: bLogger.NewHelper(bLogger.NopLogger()), roleRepo: NewRoleRepoForTest(ec), apiRepo: apiRepo}
	a := authorizer.NewAuthorizer(ctx, bLogger.NopLogger(), &authorizer.EngineConfig{Type: "casbin"}, provider)

	setStatus := func(st permissionV1.Api_Status) {
		require.NoError(t, apiRepo.Update(ctx, &permissionV1.UpdateApiRequest{
			Id: api.ID, Data: &permissionV1.Api{Status: st.Enum()},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"status"}},
		}))
		require.NoError(t, a.ResetPolicies(ctx))
	}
	allowed := func() bool {
		ok, err := a.Engine().IsAuthorized(ctx, authzEngine.Subject("probe:operator"), authzEngine.Action("GET"),
			authzEngine.Resource("/admin/v1/disable-probe"), "")
		require.NoError(t, err)
		return ok
	}

	require.NoError(t, a.ResetPolicies(ctx))
	require.True(t, allowed(), "ON：普通角色可访问")
	setStatus(permissionV1.Api_OFF)
	require.False(t, allowed(), "OFF：重建策略后必须拒绝")
	setStatus(permissionV1.Api_ON)
	require.True(t, allowed(), "重新启用后恢复访问")
}
