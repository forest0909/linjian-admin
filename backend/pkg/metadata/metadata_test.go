package metadata

import (
	"context"
	"encoding/base64"
	"testing"

	authenticationV1 "go-wind-admin/api/gen/go/authentication/service/v1"
	identityV1 "go-wind-admin/api/gen/go/identity/service/v1"

	"github.com/go-kratos/kratos/v2/metadata"
	"github.com/stretchr/testify/assert"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestNewContext_FromContext_RoundTrip(t *testing.T) {
	// 使用空的 OperatorMetadata 做回环测试
	info := &authenticationV1.OperatorMetadata{}
	b, _ := encodeOperatorMetadata(info)
	ctx2 := metadata.NewServerContext(context.Background(), metadata.Metadata{
		mdOperatorKey: []string{b},
	})

	_, err := FromContext(ctx2)
	assert.Equal(t, err, ErrNoOperatorHeader)
}

func TestFromContext_MissingOrInvalid(t *testing.T) {
	// 丢失 header
	got, err := FromContext(context.Background())
	assert.Error(t, err)
	assert.Nil(t, got)

	// 无效 base64
	ctx := metadata.AppendToClientContext(context.Background(), mdOperatorKey, "not-base64")
	got, err = FromContext(ctx)
	assert.Error(t, err)
	assert.Nil(t, got)

	// 有效 base64 但不是有效的 proto bytes
	bad := base64.RawStdEncoding.EncodeToString([]byte("not-proto-bytes"))
	ctx = metadata.AppendToClientContext(context.Background(), mdOperatorKey, bad)
	got, err = FromContext(ctx)
	assert.Error(t, err)
	assert.Nil(t, got)
}

func TestNewContext_FromContext_InvalidData(t *testing.T) {
	// 使用空的 OperatorMetadata 做回环测试
	info := &authenticationV1.OperatorMetadata{
		UserId:    uint64(123),
		OrgUnitId: uint64(789),
		DataScope: identityV1.DataScope_ALL,
		RoleIds:   []uint64{1},
	}
	b, _ := encodeOperatorMetadata(info)
	ctx2 := metadata.NewServerContext(context.Background(), metadata.Metadata{
		mdOperatorKey: []string{b},
	})

	got, err := FromContext(ctx2)
	assert.NoError(t, err)
	assert.NotNil(t, got)
	assert.Equal(t, info.UserId, got.UserId)
	assert.Equal(t, info.OrgUnitId, got.OrgUnitId)
	assert.Equal(t, info.DataScope, got.DataScope)
	assert.Equal(t, info.RoleIds, got.RoleIds)
}

func TestNewOperatorMetadataContext_WriteAndRead(t *testing.T) {
	info := &authenticationV1.OperatorMetadata{
		UserId:    uint64(123),
		OrgUnitId: uint64(789),
		DataScope: identityV1.DataScope_ALL,
		RoleIds:   []uint64{1},
	}
	ctx, err := NewContext(context.Background(), info)
	assert.NoError(t, err)

	md, ok := metadata.FromClientContext(ctx)
	assert.True(t, ok)

	op := md.Get(mdOperatorKey)
	assert.NotEmpty(t, op)

	got, err := decodeOperatorMetadata(op)
	assert.NoError(t, err)

	if assert.NotNil(t, got.UserId) {
		assert.Equal(t, info.UserId, got.UserId)
	}
	if assert.NotNil(t, got.OrgUnitId) {
		assert.Equal(t, info.OrgUnitId, got.OrgUnitId)
	}
	if assert.NotNil(t, got.DataScope) {
		assert.Equal(t, info.DataScope, got.DataScope)
	}
	if assert.NotNil(t, got.RoleIds) {
		assert.Equal(t, info.RoleIds, got.RoleIds)
	}
}

// 升级前编码的操作人元数据可能带字段 3（已删除的 tenant_id）。二进制 proto 解码时
// 把它当未知字段，其余字段照常读出。
func TestDecodeOperatorMetadata_LegacyTenantIDField(t *testing.T) {
	b, err := proto.Marshal(&authenticationV1.OperatorMetadata{UserId: 42, OrgUnitId: 9})
	assert.NoError(t, err)
	b = protowire.AppendTag(b, 3, protowire.VarintType)
	b = protowire.AppendVarint(b, 7)

	got, err := decodeOperatorMetadata(base64.RawStdEncoding.EncodeToString(b))
	assert.NoError(t, err)
	assert.Equal(t, uint64(42), got.GetUserId())
	assert.Equal(t, uint64(9), got.GetOrgUnitId())
}
