// harness_test.go —— 审计中间件测试的公共假件与进程内 server 挂具。
//
// 为什么需要这层挂具：登录和操作审计中间件的 Handle 均以 kratos 的
// *http.Transport（字段全部未导出、无包外构造器）为入参，包外无法直接构造。
// 这里走 kratos 官方的服务端构造路径：
//
//	khttp.NewServer(khttp.Middleware(Server(...)))  挂上被测中间件
//	srv.Route("/").Handle(...)                      注册与生成代码同形的路由
//	srv.ServeHTTP(recorder, request)                进程内直投，无 socket、无监听
//
// mux 匹配后由 server.filter 构造出携带真实 *http.Request 的 Transport，
// 路由 handler 形态与 protoc 生成的 *_http.pb.go 一致（SetOperation +
// ctx.Middleware），中间件因此按生产语义完整执行。
//
// 桩写入函数（write*Func）经 With* 选项注入，记录每次调用与字段供断言；
// 同时记录写入时 ctx 是否为系统 viewer——审计写入必须用系统身份。
package logging

import (
	"context"
	"errors"
	"io"
	"math/big"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	khttp "github.com/go-kratos/kratos/v2/transport/http"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	crudviewer "go-wind-admin/third_party/go-crud/viewer"
	authn "go-wind-admin/third_party/kratos-authn/engine"
	"google.golang.org/protobuf/types/known/timestamppb"

	auditV1 "go-wind-admin/api/gen/go/audit/service/v1"
	authenticationV1 "go-wind-admin/api/gen/go/authentication/service/v1"
	pkgjwt "go-wind-admin/pkg/jwt"
	"go-wind-admin/pkg/middleware/auth"
	"go-wind-admin/third_party/go-utils/trans"
)

// ---------------------------------------------------------------------------
// 写入桩：记录每条被落库的审计记录与调用上下文
// ---------------------------------------------------------------------------

// auditCallMeta 记录单次写入发生时的上下文特征。
type auditCallMeta struct {
	SystemContext bool // ctx 是否为系统 viewer（审计写入须用系统身份）
}

// auditCapture 以桩 write 函数身份记录每一条被落库的审计记录及其调用上下文。
type auditCapture struct {
	login         []*auditV1.LoginAuditLog
	operation     []*auditV1.OperationAuditLog
	loginMeta     []auditCallMeta
	operationMeta []auditCallMeta
}

// metaOf 提取写入时刻 ctx 的系统 viewer 状态。
func (c *auditCapture) metaOf(ctx context.Context) auditCallMeta {
	v, _ := crudviewer.FromContext(ctx)
	return auditCallMeta{
		SystemContext: v != nil && v.IsSystemContext(),
	}
}

// total 返回全部桩写入总数，用于"零写入"断言。
func (c *auditCapture) total() int {
	return len(c.login) + len(c.operation)
}

// ---------------------------------------------------------------------------
// 进程内 server 挂具
// ---------------------------------------------------------------------------

// auditServerEnv 封装一台进程内 kratos http server 与写入桩。
type auditServerEnv struct {
	t       *testing.T
	srv     *khttp.Server
	capture *auditCapture
}

// newAuditServer 构造挂具：登录和操作写入桩默认注入（后续 opts 可覆盖）。
func newAuditServer(t *testing.T, opts ...Option) *auditServerEnv {
	t.Helper()
	env := &auditServerEnv{t: t, capture: &auditCapture{}}
	all := []Option{
		WithWriteLoginLogFunc(func(ctx context.Context, d *auditV1.LoginAuditLog) error {
			env.capture.login = append(env.capture.login, d)
			env.capture.loginMeta = append(env.capture.loginMeta, env.capture.metaOf(ctx))
			return nil
		}),
		WithWriteOperationAuditLogFunc(func(ctx context.Context, d *auditV1.OperationAuditLog) error {
			env.capture.operation = append(env.capture.operation, d)
			env.capture.operationMeta = append(env.capture.operationMeta, env.capture.metaOf(ctx))
			return nil
		}),
	}
	all = append(all, opts...)
	env.srv = khttp.NewServer(khttp.Middleware(Server(all...)))
	router := env.srv.Route("/")
	handler := env.chainHandler()
	// 四种写方法 × 两种路径形态（带/不带数字段）注册同一 handler，
	// 供方法分支与路径数字段（ResourceId/TargetId 来源）断言复用。
	for _, m := range []string{
		nethttp.MethodPost, nethttp.MethodGet,
		nethttp.MethodPut, nethttp.MethodDelete,
	} {
		router.Handle(m, "/case", handler)
		router.Handle(m, "/case/{id}", handler)
	}
	return env
}

// chainHandler 返回与 protoc 生成代码同形的路由 handler：
// 先按 X-Test-Operation 设置 operation，再把业务闭包挂进中间件链。
// 业务闭包按 X-Test-Error 返回错误（kratos 错误 / 普通错误）。
// X-Test-Reply-Username 模拟 handler 通过响应头回传用户名，
// 供登录审计在请求上下文没有用户名时回退。
func (e *auditServerEnv) chainHandler() func(ctx khttp.Context) error {
	return func(ctx khttp.Context) error {
		req := ctx.Request()
		if op := req.Header.Get("X-Test-Operation"); op != "" {
			khttp.SetOperation(ctx, op)
		}
		if v := req.Header.Get("X-Test-Reply-Username"); v != "" {
			ctx.Response().Header().Set("X-Audit-Username", v)
		}
		var innerErr error
		switch req.Header.Get("X-Test-Error") {
		case "kratos":
			innerErr = kerrors.New(403, "TEST_FORBIDDEN", "forbidden for test")
		case "plain":
			innerErr = errors.New("plain test error")
		}
		h := ctx.Middleware(func(c context.Context, reqIn interface{}) (interface{}, error) {
			// X-Test-Verified=1 模拟认证中间件验签通过：注入身份后经 CaptureVerifiedIdentity 交给外层审计。
			if req.Header.Get("X-Test-Verified") == "1" {
				c = auth.NewContext(c, testVerifiedPayload())
				return CaptureVerifiedIdentity()(func(context.Context, interface{}) (interface{}, error) {
					return nil, innerErr
				})(c, reqIn)
			}
			return nil, innerErr
		})
		_, _ = h(ctx, nil)
		return nil
	}
}

// fire 向进程内 server 直投一条请求（不走 socket），返回 recorder。
// headers 会原样设到请求头；remoteAddr 留空则用 httptest 默认（公网 192.0.2.1）。
func (e *auditServerEnv) fire(method, path string, headers map[string]string, body, remoteAddr string) *httptest.ResponseRecorder {
	e.t.Helper()
	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rdr)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if remoteAddr != "" {
		req.RemoteAddr = remoteAddr
	}
	rec := httptest.NewRecorder()
	e.srv.ServeHTTP(rec, req)
	return rec
}

// ---------------------------------------------------------------------------
// 测试数据构造
// ---------------------------------------------------------------------------

// testVerifiedPayload 模拟认证中间件验签后的身份。
func testVerifiedPayload() *authenticationV1.UserTokenPayload {
	return &authenticationV1.UserTokenPayload{
		UserId:   42,
		Username: trans.Ptr("alice"),
		ClientId: trans.Ptr("test-client-id"),
	}
}

// mintForgedToken 铸造一枚未经服务端签发的 JWT（任意密钥）。审计不得采信其中的身份。
func mintForgedToken(t *testing.T) string {
	t.Helper()
	claims := jwt.MapClaims{
		authn.ClaimFieldSubject: "admin",
		pkgjwt.ClaimFieldUserID: float64(1),
		"tid":                   float64(9),
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString([]byte("attacker-secret"))
	require.NoError(t, err)
	return tok
}

// ---------------------------------------------------------------------------
// 签名/哈希形状断言
// ---------------------------------------------------------------------------

// parseDERSig 按 auditutil.EncodeECDSADER 的格式（0x30 总长 0x02 rLen r 0x02 sLen s）拆出
// (r, s)，供 ecdsa.Verify 回验签名。
func parseDERSig(t *testing.T, der []byte) (r, s *big.Int) {
	t.Helper()
	require.NotNil(t, der)
	require.GreaterOrEqual(t, len(der), 8)
	require.Equal(t, byte(0x30), der[0])
	require.Equal(t, byte(len(der)-2), der[1])
	idx := 2
	require.Equal(t, byte(0x02), der[idx])
	rLen := int(der[idx+1])
	require.Positive(t, rLen)
	r = new(big.Int).SetBytes(der[idx+2 : idx+2+rLen])
	idx += 2 + rLen
	require.Equal(t, byte(0x02), der[idx])
	sLen := int(der[idx+1])
	require.Positive(t, sLen)
	s = new(big.Int).SetBytes(der[idx+2 : idx+2+sLen])
	idx += 2 + sLen
	require.Equal(t, len(der), idx)
	require.Positive(t, r.Sign())
	require.Positive(t, s.Sign())
	return r, s
}

// requireDERSig 断言签名为结构合法的 DER 序列（可拆出正的 r/s）。
// 声明式包装 parseDERSig，供仅关心形状的断言使用。
func requireDERSig(t *testing.T, sig []byte) {
	t.Helper()
	r, s := parseDERSig(t, sig)
	require.NotNil(t, r)
	require.NotNil(t, s)
}

// requireLogHashHex 断言 LogHash 为 64 位小写十六进制（SHA256）。
func requireLogHashHex(t *testing.T, hash string) {
	t.Helper()
	require.Len(t, hash, 64)
	for i := 0; i < len(hash); i++ {
		c := hash[i]
		require.True(t, (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'),
			"log_hash 必须为十六进制字符: %q", hash)
	}
}

// requireTimestampNearNow 断言时间戳落在当前时间 ±2 分钟内。
func requireTimestampNearNow(t *testing.T, ts *timestamppb.Timestamp) {
	t.Helper()
	require.NotNil(t, ts)
	now := time.Now().Unix()
	require.GreaterOrEqual(t, ts.Seconds, now-120)
	require.LessOrEqual(t, ts.Seconds, now+120)
}
