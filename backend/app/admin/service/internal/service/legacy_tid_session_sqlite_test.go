package service

import (
	"context"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"go-wind-admin/third_party/go-utils/trans"
	bLogger "go-wind-admin/third_party/kratos-bootstrap/logger"

	authenticationV1 "go-wind-admin/api/gen/go/authentication/service/v1"

	pkgjwt "go-wind-admin/pkg/jwt"
)

// mintAdminSession 按升级前的方式签发一对管理端令牌并写进 Redis。tid 非 nil 时 access token
// 里带 tid 声明（升级前签发的令牌都带），nil 时和现在签发的一样。
func mintAdminSession(t *testing.T, e *authSvcEnv, jti string, tid *uint32) string {
	t.Helper()
	payload := &authenticationV1.UserTokenPayload{
		UserId:     authSvcTestUserID,
		Username:   trans.Ptr(authSvcTestUsername),
		Roles:      []string{"editor"},
		OrgUnitId:  trans.Ptr(uint32(3)),
		Jti:        trans.Ptr(jti),
		ClientType: authenticationV1.ClientType_admin.Enum(),
	}
	exp := time.Now().Add(time.Hour)
	claims := pkgjwt.NewUserTokenAuthClaims(payload, &exp)
	if tid != nil {
		(*claims)["tid"] = *tid
	}
	access, err := e.svc.authenticator.AdminAuthenticator.CreateIdentity(*claims)
	require.NoError(t, err)
	require.NoError(t, e.tokenCache.AddTokenPair(context.Background(), authenticationV1.ClientType_admin,
		authSvcTestUserID, jti, access, "refresh-"+jti, time.Hour, time.Hour))
	return access
}

// 升级前签发、带 tid 的 access token（不论 tid 是几）照常通过公共校验（REST 中间件的 token
// checker、导出路由、SSE 都经过），交给调用方的载荷和不带 tid 的令牌一样。
func TestLegacyTidAccessTokenAccepted(t *testing.T) {
	e := newAuthenticationServiceForTest(t)

	authenticate := func(token string) *authenticationV1.UserTokenPayload {
		resp, err := e.svc.authenticator.Authenticate(context.Background(), &authenticationV1.ValidateTokenRequest{
			Token: token, ClientType: authenticationV1.ClientType_admin, TokenCategory: authenticationV1.TokenCategory_ACCESS,
		})
		require.NoError(t, err)
		require.True(t, resp.GetIsValid())
		p := resp.GetPayload()
		require.NotNil(t, p)
		p.Jti = nil
		return p
	}

	want := authenticate(mintAdminSession(t, e, "jti-plain", nil))
	require.Nil(t, want.TenantId)
	require.Equal(t, []string{"editor"}, want.GetRoles())
	for i, tid := range []uint32{0, 7} {
		got := authenticate(mintAdminSession(t, e, "jti-legacy-"+strconv.Itoa(i), trans.Ptr(tid)))
		require.Equal(t, want.String(), got.String(), "tid=%d", tid)
	}
}

// SSE 握手：带 tid 的旧令牌和不带的一样能建立连接。
func TestLegacyTidSseHandshakeAccepted(t *testing.T) {
	e := newAuthenticationServiceForTest(t)
	im := &InternalMessageService{
		log:           bLogger.NewHelper(bLogger.NopLogger()),
		authenticator: e.svc.authenticator,
		clientType:    authenticationV1.ClientType_admin,
	}
	uid := strconv.FormatUint(uint64(authSvcTestUserID), 10)

	for i, tid := range []*uint32{nil, trans.Ptr(uint32(0)), trans.Ptr(uint32(7))} {
		at := mintAdminSession(t, e, "jti-sse-"+strconv.Itoa(i), tid)
		req := httptest.NewRequest("GET", "/events?stream="+uid, nil)
		require.NoError(t, im.HandleAuthorize(req, at), "case %d", i)
	}
}
