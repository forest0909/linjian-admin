package jwt

import (
	"testing"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"go-wind-admin/third_party/go-utils/trans"
	authn "go-wind-admin/third_party/kratos-authn/engine"

	identityV1 "go-wind-admin/api/gen/go/identity/service/v1"
)

func TestNewUserTokenPayload(t *testing.T) {
	ou := uint32(42)
	uid := uint32(1)
	username := "test_user"
	roleCodes := []string{"admin"}
	client := "client_123"
	device := "device_1"
	ds := identityV1.DataScope(1)

	payload := NewUserTokenPayload(
		username, uid, &ou, roleCodes,
		&ds, &client, &device,
	)
	assert.NotNil(t, payload)
	assert.Equal(t, uid, payload.GetUserId())
	assert.Nil(t, payload.TenantId, "新令牌载荷不再携带租户")
	assert.Equal(t, username, payload.GetUsername())
	assert.Equal(t, client, payload.GetClientId())
	assert.Equal(t, device, payload.GetDeviceId())
	assert.Equal(t, []string{"admin"}, payload.GetRoles())
	if payload.DataScope != nil {
		assert.Equal(t, ds, payload.GetDataScope())
	}
	if payload.OrgUnitId != nil {
		assert.Equal(t, ou, payload.GetOrgUnitId())
	}
}

func TestNewUserTokenAuthClaims(t *testing.T) {
	ou := uint32(7)
	uid := uint32(3)
	username := "alice"
	roleCodes := []string{"editor"}
	client := "cli"
	device := "dev"
	ds := identityV1.DataScope(2)

	payload := NewUserTokenPayload(
		username, uid, &ou, roleCodes,
		&ds, &client, &device,
	)

	claims := NewUserTokenAuthClaims(payload, nil)
	assert.NotNil(t, claims)

	// subject
	assert.Equal(t, username, (*claims)[authn.ClaimFieldSubject])
	// numeric fields
	assert.Equal(t, uid, (*claims)[ClaimFieldUserID])
	assert.NotContains(t, *claims, "tid", "新令牌不再写 tid 声明")
	// client/device/roles
	assert.Equal(t, client, (*claims)[ClaimFieldClientID])
	assert.Equal(t, device, (*claims)[ClaimFieldDeviceID])
	assert.Equal(t, roleCodes, (*claims)[ClaimFieldRoleCodes])
	// data scope stored as string
	assert.Equal(t, ds.String(), (*claims)[ClaimFieldDataScope])
	// org unit
	assert.Equal(t, ou, (*claims)[ClaimFieldOrgUnitID])
}

func TestNewUserTokenPayloadWithClaims(t *testing.T) {
	user := identityV1.User{
		Id:       trans.Ptr(uint32(5)),
		Username: trans.Ptr("bob"),
		Roles:    []string{"viewer"},
	}

	client := "cid"
	device := "did"
	ds := identityV1.DataScope(3)
	ou := uint32(9)

	claims := &authn.AuthClaims{
		authn.ClaimFieldSubject: user.GetUsername(),
		ClaimFieldUserID:        user.GetId(),
		"tid":                   uint32(6), // 升级前签发的令牌带 tid，解析时忽略
		ClaimFieldClientID:      client,
		ClaimFieldDeviceID:      device,
		ClaimFieldRoleCodes:     user.Roles,
		ClaimFieldDataScope:     ds.String(),
		ClaimFieldOrgUnitID:     ou,
	}

	payload, err := NewUserTokenPayloadWithClaims(claims)
	assert.NoError(t, err)
	assert.NotNil(t, payload)
	assert.Equal(t, user.GetUsername(), payload.GetUsername())
	assert.Equal(t, user.GetId(), payload.GetUserId())
	assert.Nil(t, payload.TenantId, "旧令牌的 tid 声明被忽略")
	assert.Equal(t, client, payload.GetClientId())
	assert.Equal(t, device, payload.GetDeviceId())
	assert.Equal(t, user.Roles, payload.GetRoles())
	if payload.DataScope != nil {
		assert.Equal(t, ds, payload.GetDataScope())
	}
	if payload.OrgUnitId != nil {
		assert.Equal(t, ou, payload.GetOrgUnitId())
	}
}

func TestNewUserTokenPayloadWithJwtMapClaims(t *testing.T) {
	user := identityV1.User{
		Id:       trans.Ptr(uint32(10)),
		Username: trans.Ptr("eve"),
		Roles:    []string{"r1", "r2"},
	}

	client := "c1"
	device := "d1"
	ds := identityV1.DataScope(4)
	ou := uint32(21)

	// jwt.MapClaims uses float64 for numeric JSON numbers
	mapClaims := jwt.MapClaims{
		"sub":               user.GetUsername(),
		ClaimFieldUserID:    float64(user.GetId()),
		"tid":               float64(11), // 升级前签发的令牌带 tid，解析时忽略
		ClaimFieldClientID:  client,
		ClaimFieldDeviceID:  device,
		ClaimFieldDataScope: ds.String(),
		ClaimFieldOrgUnitID: float64(ou),
		ClaimFieldRoleCodes: []interface{}{"r1", "r2"},
	}

	payload, err := NewUserTokenPayloadWithJwtMapClaims(mapClaims)
	assert.NoError(t, err)
	assert.NotNil(t, payload)
	assert.Equal(t, user.GetUsername(), payload.GetUsername())
	assert.Equal(t, user.GetId(), payload.GetUserId())
	assert.Nil(t, payload.TenantId, "旧令牌的 tid 声明被忽略")
	assert.Equal(t, client, payload.GetClientId())
	assert.Equal(t, device, payload.GetDeviceId())
	assert.Equal(t, []string{"r1", "r2"}, payload.GetRoles())
	if payload.DataScope != nil {
		assert.Equal(t, ds, payload.GetDataScope())
	}
	if payload.OrgUnitId != nil {
		assert.Equal(t, ou, payload.GetOrgUnitId())
	}
}

// TestNewUserTokenDataScopesRoundTrip 验证多角色聚合数据范围（dss/dsu 轨道）
// 的 claims 序列化与解析往返一致性。
func TestNewUserTokenDataScopesRoundTrip(t *testing.T) {
	ou := uint32(7)
	uid := uint32(3)
	dsUnits := []uint64{7, 8}

	payload := NewUserTokenPayload(
		"bob", uid, &ou, []string{"editor"},
		nil, nil, nil,
	)
	payload.DataScopes = []identityV1.DataScope{
		identityV1.DataScope_SELF,
		identityV1.DataScope_UNIT_ONLY,
	}
	payload.DataScopeUnitIds = dsUnits

	claims := NewUserTokenAuthClaims(payload, nil)
	assert.NotNil(t, claims)

	parsed, err := NewUserTokenPayloadWithClaims(claims)
	assert.NoError(t, err)
	assert.NotNil(t, parsed)

	assert.ElementsMatch(t,
		[]identityV1.DataScope{
			identityV1.DataScope_SELF,
			identityV1.DataScope_UNIT_ONLY,
		},
		parsed.GetDataScopes())
	assert.ElementsMatch(t, dsUnits, parsed.GetDataScopeUnitIds())
}

// TestNewUserTokenPayloadWithClaimsLegacyDsFallback 验证旧令牌（仅单值 ds 声明，
// 无 dss）的解析回退：单值字段照常落位，repeated 字段保持为空，
// 由 viewer 构建侧 BuildDataScopes 做单元素回退。
func TestNewUserTokenPayloadWithClaimsLegacyDsFallback(t *testing.T) {
	claims := &authn.AuthClaims{}
	(*claims)[authn.ClaimFieldSubject] = "legacy"
	(*claims)[ClaimFieldUserID] = uint32(3)
	(*claims)["tid"] = uint32(4)
	(*claims)[ClaimFieldDataScope] = identityV1.DataScope_ALL.String()

	payload, err := NewUserTokenPayloadWithClaims(claims)
	assert.NoError(t, err)
	assert.NotNil(t, payload)
	assert.Equal(t, identityV1.DataScope_ALL, payload.GetDataScope())
	assert.Empty(t, payload.GetDataScopes())
	assert.Empty(t, payload.GetDataScopeUnitIds())
}
