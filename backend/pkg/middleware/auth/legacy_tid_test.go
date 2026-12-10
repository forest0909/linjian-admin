package auth

import (
	"testing"

	"github.com/stretchr/testify/require"

	authenticationV1 "go-wind-admin/api/gen/go/authentication/service/v1"
	"go-wind-admin/third_party/go-crud/viewer"
	"go-wind-admin/third_party/go-utils/trans"
	authzMw "go-wind-admin/third_party/kratos-authz/middleware"
)

// 升级前签发的令牌载荷可能带 tid（任意值）。中间件照常放行，注入的 viewer 和鉴权声明
// 与不带 tid 的载荷完全一样。
func TestServer_AcceptsLegacyTidPayload(t *testing.T) {
	run := func(tid *uint32) viewer.Context {
		payload := &authenticationV1.UserTokenPayload{UserId: 77, OrgUnitId: trans.Ptr(uint32(5)), Roles: []string{"r1"}, TenantId: tid}
		reached, ctx, err := runAuthMiddleware(t, newTransportCtx("Bearer legacy"), nil, validChecker(payload))
		require.NoError(t, err)
		require.True(t, reached)

		claims, ok := authzMw.FromContext(ctx)
		require.True(t, ok)
		require.Equal(t, []string{"r1"}, *claims.Subjects)
		require.Nil(t, claims.Project, "tid 不进入鉴权声明")

		vc, ok := viewer.FromContext(ctx)
		require.True(t, ok)
		return vc
	}

	want := run(nil)
	for _, tid := range []uint32{0, 7} {
		got := run(trans.Ptr(tid))
		require.Equal(t, want, got, "tid=%d", tid)
	}
	require.Equal(t, uint64(77), want.UserID())
	require.Equal(t, uint64(5), want.OrgUnitID())
}
