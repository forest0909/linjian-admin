package data

import (
	"testing"

	kerrors "github.com/go-kratos/kratos/v2/errors"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	entCrud "go-wind-admin/third_party/go-crud/entgo"

	dictV1 "go-wind-admin/api/gen/go/dict/service/v1"
	permissionV1 "go-wind-admin/api/gen/go/permission/service/v1"
)

// TestValidateUpdateMask 只按每条原始路径的顶层段（第一个点之前）对照消息字段校验，
// proto 名和 JSON 名都认；嵌套段不校验；不改调用方的掩码。
func TestValidateUpdateMask(t *testing.T) {
	cases := []struct {
		name  string
		msg   proto.Message
		paths []string
		ok    bool
	}{
		{"菜单子路径 meta.title", &permissionV1.Menu{}, []string{"meta.title"}, true},
		{"父子路径并存", &permissionV1.Menu{}, []string{"meta", "meta.title", "path"}, true},
		{"顶层未知字段混在合法字段里", &permissionV1.Menu{}, []string{"meta.title", "tenant_id"}, false},
		{"顶层未知字段的子路径", &permissionV1.Menu{}, []string{"bogus.title"}, false},
		{"JSON 名", &permissionV1.Role{}, []string{"orgUnits", "fieldPermissions", "name"}, true},
		{"JSON 名写的未知字段", &permissionV1.Role{}, []string{"name", "tenantId"}, false},
		{"字典项 i18n", &dictV1.DictEntry{}, []string{"i18n", "numeric_value"}, true},
		{"空掩码", &permissionV1.Role{}, nil, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			mask := &fieldmaskpb.FieldMask{Paths: append([]string(nil), c.paths...)}
			err := entCrud.ValidateUpdateMask(c.msg, mask)
			if c.ok {
				require.NoError(t, err)
			} else {
				require.Equal(t, 400, kerrors.Code(err), "%v", err)
			}
			require.Equal(t, c.paths, mask.GetPaths(), "不应改调用方的掩码")
		})
	}

	// skipPaths 里的路径不参与校验（大小写不敏感）
	require.NoError(t, entCrud.ValidateUpdateMask(&permissionV1.Role{},
		&fieldmaskpb.FieldMask{Paths: []string{"name", "Password"}}, "password"))
}
