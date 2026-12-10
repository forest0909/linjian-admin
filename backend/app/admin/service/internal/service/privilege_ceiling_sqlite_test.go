package service

import (
	"testing"

	"github.com/stretchr/testify/require"
	paginationV1 "go-wind-admin/third_party/go-crud/api/gen/go/pagination/v1"
	"go-wind-admin/third_party/go-utils/trans"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	adminV1 "go-wind-admin/api/gen/go/admin/service/v1"
	identityV1 "go-wind-admin/api/gen/go/identity/service/v1"
	permissionV1 "go-wind-admin/api/gen/go/permission/service/v1"
	"go-wind-admin/pkg/constants"
)

func (e *userServiceEnv) seedRoleWithPerms(t *testing.T, code string, perms []uint32) uint32 {
	t.Helper()
	require.NoError(t, e.svc.roleRepo.Create(e.ctx, &permissionV1.CreateRoleRequest{Data: &permissionV1.Role{
		Name: trans.Ptr("上限 " + code), Code: trans.Ptr(code),
		Status: permissionV1.Role_ON.Enum(), Type: permissionV1.Role_SYSTEM.Enum(),
		Permissions: perms,
	}}))
	resp, err := e.svc.roleRepo.List(e.ctx, &paginationV1.PagingRequest{NoPaging: trans.Ptr(true)})
	require.NoError(t, err)
	for _, it := range resp.GetItems() {
		if it.GetCode() == code {
			return it.GetId()
		}
	}
	t.Fatalf("role %s not found", code)
	return 0
}

// a1 F4：持有 user:edit 的人不能把超出自己权限的角色分给自己或别人。
func TestUserServiceSqlite_PrivilegeCeilingOnRoleAssignment(t *testing.T) {
	e := newUserServiceForTest(t)
	hrRole := e.seedRoleWithPerms(t, "CEIL_HR", []uint32{11, 22})
	subRole := e.seedRoleWithPerms(t, "CEIL_SUB", []uint32{11})
	bigRole := e.seedRoleWithPerms(t, "CEIL_BIG", []uint32{11, 22, 33})
	// 超级管理员角色的特权来自角色码，本身不挂权限点
	superRole := e.seedRoleWithPerms(t, constants.PlatformAdminRoleCode, nil)

	const hr = uint32(9101)
	e.registerOperator(hr)
	e.stub.roleIDsByUser = map[uint32][]uint32{hr: {hrRole}}
	hrOp := opCtx(e.ctx, hr, false)
	pw := trans.Ptr(encryptLoginPassword(t, constants.DefaultUserPassword))

	// Create：子集可以，超集和超级管理员角色不行
	_, err := e.svc.Create(hrOp, &identityV1.CreateUserRequest{Data: &identityV1.User{Username: trans.Ptr("ceil-a"), RoleIds: []uint32{subRole}}, Password: pw})
	require.NoError(t, err)
	_, err = e.svc.Create(hrOp, &identityV1.CreateUserRequest{Data: &identityV1.User{Username: trans.Ptr("ceil-b"), RoleIds: []uint32{bigRole}}, Password: pw})
	require.True(t, adminV1.IsForbidden(err), "超出操作人权限的角色应 403，got %v", err)
	_, err = e.svc.Create(hrOp, &identityV1.CreateUserRequest{Data: &identityV1.User{Username: trans.Ptr("ceil-c"), RoleIds: []uint32{superRole}}, Password: pw})
	require.True(t, adminV1.IsForbidden(err), "超级管理员角色只能由超级管理员分配，got %v", err)

	// Update：给自己加大角色 / 超级管理员角色都拒绝，且不落库
	before := len(e.stub.updates)
	e.stub.usersByID[hr] = &identityV1.User{Id: trans.Ptr(hr), Username: trans.Ptr("hr")}
	for _, rid := range []uint32{bigRole, superRole} {
		_, err = e.svc.Update(hrOp, &identityV1.UpdateUserRequest{
			Id: hr, Data: &identityV1.User{RoleIds: []uint32{hrRole, rid}},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"role_ids"}},
		})
		require.True(t, adminV1.IsForbidden(err), "自我抬权应 403，got %v", err)
	}
	require.Len(t, e.stub.updates, before, "被拒绝的更新不应写库")

	// 页面保存会带上目标用户原有的大角色：原样保留不算分配，只校验新加的
	const target = uint32(9102)
	e.stub.usersByID[target] = &identityV1.User{Id: trans.Ptr(target)}
	e.stub.roleIDsByUser[target] = []uint32{bigRole}
	_, err = e.svc.Update(hrOp, &identityV1.UpdateUserRequest{
		Id: target, Data: &identityV1.User{RoleIds: []uint32{bigRole, subRole}},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"role_ids"}},
	})
	require.NoError(t, err)

	// 超级管理员不受限
	_, err = e.svc.Create(opCtx(e.ctx, hr, true), &identityV1.CreateUserRequest{Data: &identityV1.User{Username: trans.Ptr("ceil-d"), RoleIds: []uint32{bigRole, superRole}}, Password: pw})
	require.NoError(t, err)
}

// a1 F4：持有 role:edit 的人不能给角色勾自己没有的权限点，也不能用超级管理员角色码。
func TestRoleServiceSqlite_PrivilegeCeilingOnPermissions(t *testing.T) {
	e := newRoleGrantEnv(t)
	own := e.createFullRole(t, &permissionV1.Role{
		Name: trans.Ptr("操作人角色"), Code: trans.Ptr("CEIL_OWN"),
		Status: permissionV1.Role_ON.Enum(), Type: permissionV1.Role_TEMPLATE.Enum(),
		Permissions: []uint32{11, 22},
	})
	e.bindHolder(t, own)
	other := e.createFullRole(t, &permissionV1.Role{
		Name: trans.Ptr("别的角色"), Code: trans.Ptr("CEIL_OTHER"),
		Status: permissionV1.Role_ON.Enum(), Type: permissionV1.Role_TEMPLATE.Enum(),
		Permissions: []uint32{44},
	})
	op := opCtx(e.sys, roleGrantHolderID, false)

	mk := func(code string, perms []uint32) *permissionV1.CreateRoleRequest {
		return &permissionV1.CreateRoleRequest{Data: &permissionV1.Role{
			Name: trans.Ptr(code), Code: trans.Ptr(code), Status: permissionV1.Role_ON.Enum(),
			Type: permissionV1.Role_TEMPLATE.Enum(), Permissions: perms,
		}}
	}
	_, err := e.svc.Create(op, mk("CEIL_NEW_OK", []uint32{11}))
	require.NoError(t, err)
	_, err = e.svc.Create(op, mk("CEIL_NEW_BIG", []uint32{11, 33}))
	require.True(t, adminV1.IsForbidden(err), "got %v", err)
	_, err = e.svc.Create(op, mk(constants.PlatformAdminRoleCode, nil))
	require.True(t, adminV1.IsForbidden(err), "got %v", err)

	// 给自己的角色加权限点：拒绝
	_, err = e.svc.Update(op, &permissionV1.UpdateRoleRequest{
		Id: own, Data: &permissionV1.Role{Permissions: []uint32{11, 22, 33}},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"permissions"}},
	})
	require.True(t, adminV1.IsForbidden(err), "got %v", err)
	require.ElementsMatch(t, []uint32{11, 22}, e.mustGetRole(t, own).GetPermissions())

	// 把角色码改成超级管理员：拒绝
	_, err = e.svc.Update(op, &permissionV1.UpdateRoleRequest{
		Id: own, Data: &permissionV1.Role{Code: trans.Ptr(constants.PlatformAdminRoleCode)},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"code"}},
	})
	require.True(t, adminV1.IsForbidden(err), "got %v", err)

	// 别的角色已有 44（操作人没有）：原样保留、再加 11 可以
	_, err = e.svc.Update(op, &permissionV1.UpdateRoleRequest{
		Id: other, Data: &permissionV1.Role{Permissions: []uint32{44, 11}},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"permissions"}},
	})
	require.NoError(t, err)

	// 超级管理员不受限
	_, err = e.svc.Create(opCtx(e.sys, roleGrantHolderID, true), mk("CEIL_SUPER", []uint32{99}))
	require.NoError(t, err)
}

// review-a2 R1：数据范围也受授权上限约束。
func TestRoleServiceSqlite_PrivilegeCeilingOnDataScope(t *testing.T) {
	e := newRoleGrantEnv(t)
	own := e.createFullRole(t, &permissionV1.Role{
		Name: trans.Ptr("本部门及下级"), Code: trans.Ptr("SCOPE_OWN"),
		Status: permissionV1.Role_ON.Enum(), Type: permissionV1.Role_SYSTEM.Enum(),
		DataScope: identityV1.DataScope_UNIT_AND_CHILD.Enum(), Permissions: []uint32{11},
	})
	e.bindHolder(t, own)
	op := opCtx(e.sys, roleGrantHolderID, false)
	mask := func(p ...string) *fieldmaskpb.FieldMask { return &fieldmaskpb.FieldMask{Paths: p} }

	// 只改 data_scope 把自己的角色抬到 ALL：拒绝，库里不变
	_, err := e.svc.Update(op, &permissionV1.UpdateRoleRequest{
		Id: own, Data: &permissionV1.Role{DataScope: identityV1.DataScope_ALL.Enum()}, UpdateMask: mask("data_scope"),
	})
	require.True(t, adminV1.IsForbidden(err), "got %v", err)
	require.Equal(t, identityV1.DataScope_UNIT_AND_CHILD, e.mustGetRole(t, own).GetDataScope())

	// 自定义单元集无法比较宽窄：操作人不是 ALL 就拒绝
	_, err = e.svc.Update(op, &permissionV1.UpdateRoleRequest{
		Id: own, Data: &permissionV1.Role{DataScope: identityV1.DataScope_SELECTED_UNITS.Enum()}, UpdateMask: mask("data_scope"),
	})
	require.True(t, adminV1.IsForbidden(err), "got %v", err)

	// 收窄可以
	_, err = e.svc.Update(op, &permissionV1.UpdateRoleRequest{
		Id: own, Data: &permissionV1.Role{DataScope: identityV1.DataScope_UNIT_ONLY.Enum()}, UpdateMask: mask("data_scope"),
	})
	require.NoError(t, err)
	require.Equal(t, identityV1.DataScope_UNIT_ONLY, e.mustGetRole(t, own).GetDataScope())

	// 新建角色：显式 ALL 拒绝；不写范围时落 SELF，不是列默认的 ALL
	_, err = e.svc.Create(op, &permissionV1.CreateRoleRequest{Data: &permissionV1.Role{
		Name: trans.Ptr("all"), Code: trans.Ptr("SCOPE_NEW_ALL"), Status: permissionV1.Role_ON.Enum(),
		Type: permissionV1.Role_SYSTEM.Enum(), DataScope: identityV1.DataScope_ALL.Enum(),
	}})
	require.True(t, adminV1.IsForbidden(err), "got %v", err)
	_, err = e.svc.Create(op, &permissionV1.CreateRoleRequest{Data: &permissionV1.Role{
		Name: trans.Ptr("default"), Code: trans.Ptr("SCOPE_NEW_DEFAULT"), Status: permissionV1.Role_ON.Enum(),
		Type: permissionV1.Role_SYSTEM.Enum(),
	}})
	require.NoError(t, err)
	resp, err := e.svc.List(e.sys, &paginationV1.PagingRequest{NoPaging: trans.Ptr(true)})
	require.NoError(t, err)
	var found bool
	for _, it := range resp.GetItems() {
		if it.GetCode() == "SCOPE_NEW_DEFAULT" {
			found = true
			require.Equal(t, identityV1.DataScope_SELF, it.GetDataScope())
		}
	}
	require.True(t, found)

	// 超级管理员不受限
	_, err = e.svc.Update(opCtx(e.sys, roleGrantHolderID, true), &permissionV1.UpdateRoleRequest{
		Id: own, Data: &permissionV1.Role{DataScope: identityV1.DataScope_ALL.Enum()}, UpdateMask: mask("data_scope"),
	})
	require.NoError(t, err)
}

// review-a2 R1：给用户分配权限点相同、但数据范围更宽的角色同样拒绝。
func TestUserServiceSqlite_PrivilegeCeilingOnAssignedRoleDataScope(t *testing.T) {
	e := newUserServiceForTest(t)
	selfRole := e.seedRoleWithPerms(t, "SCOPE_SELF", []uint32{11})
	require.NoError(t, e.svc.roleRepo.Update(e.ctx, &permissionV1.UpdateRoleRequest{
		Id: selfRole, Data: &permissionV1.Role{Id: trans.Ptr(selfRole), DataScope: identityV1.DataScope_SELF.Enum()},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"data_scope"}},
	}))
	allRole := e.seedRoleWithPerms(t, "SCOPE_ALL", []uint32{11}) // 列默认 ALL

	const op = uint32(9201)
	e.registerOperator(op)
	e.stub.roleIDsByUser = map[uint32][]uint32{op: {selfRole}}
	ctx := opCtx(e.ctx, op, false)
	pw := trans.Ptr(encryptLoginPassword(t, constants.DefaultUserPassword))

	_, err := e.svc.Create(ctx, &identityV1.CreateUserRequest{Data: &identityV1.User{Username: trans.Ptr("scope-a"), RoleIds: []uint32{allRole}}, Password: pw})
	require.True(t, adminV1.IsForbidden(err), "got %v", err)
	_, err = e.svc.Create(ctx, &identityV1.CreateUserRequest{Data: &identityV1.User{Username: trans.Ptr("scope-b"), RoleIds: []uint32{selfRole}}, Password: pw})
	require.NoError(t, err)
}

// review-a2 round2 R1：范围保持 SELECTED_UNITS、只改 org_units，也不能加进操作人自己没有的单元。
func TestRoleServiceSqlite_PrivilegeCeilingOnSelectedUnits(t *testing.T) {
	e := newRoleGrantEnv(t)
	u11 := e.createOrgUnit(t, "单元11")
	u22 := e.createOrgUnit(t, "单元22")
	own := e.createFullRole(t, &permissionV1.Role{
		Name: trans.Ptr("自定义单元"), Code: trans.Ptr("UNITS_OWN"),
		Status: permissionV1.Role_ON.Enum(), Type: permissionV1.Role_SYSTEM.Enum(),
		DataScope: identityV1.DataScope_SELECTED_UNITS.Enum(), OrgUnits: []uint32{u11},
	})
	e.bindHolder(t, own)
	op := opCtx(e.sys, roleGrantHolderID, false)
	mask := &fieldmaskpb.FieldMask{Paths: []string{"org_units"}}

	// 给自己的角色加上没有的单元 22：拒绝，库里不变
	_, err := e.svc.Update(op, &permissionV1.UpdateRoleRequest{
		Id: own, Data: &permissionV1.Role{OrgUnits: []uint32{u11, u22}}, UpdateMask: mask,
	})
	require.True(t, adminV1.IsForbidden(err), "got %v", err)
	require.ElementsMatch(t, []uint32{u11}, e.mustGetRole(t, own).GetOrgUnits())

	// 另一个 SELECTED_UNITS 角色（已有 22，操作人没有）：原样保留 22、再加自己有的 11 可以
	other := e.createFullRole(t, &permissionV1.Role{
		Name: trans.Ptr("别的自定义单元"), Code: trans.Ptr("UNITS_OTHER"),
		Status: permissionV1.Role_ON.Enum(), Type: permissionV1.Role_SYSTEM.Enum(),
		DataScope: identityV1.DataScope_SELECTED_UNITS.Enum(), OrgUnits: []uint32{u22},
	})
	_, err = e.svc.Update(op, &permissionV1.UpdateRoleRequest{
		Id: other, Data: &permissionV1.Role{OrgUnits: []uint32{u22, u11}}, UpdateMask: mask,
	})
	require.NoError(t, err)

	// 收窄可以
	_, err = e.svc.Update(op, &permissionV1.UpdateRoleRequest{
		Id: other, Data: &permissionV1.Role{OrgUnits: []uint32{u11}}, UpdateMask: mask,
	})
	require.NoError(t, err)

	// 超级管理员不受限
	_, err = e.svc.Update(opCtx(e.sys, roleGrantHolderID, true), &permissionV1.UpdateRoleRequest{
		Id: own, Data: &permissionV1.Role{OrgUnits: []uint32{u11, u22}}, UpdateMask: mask,
	})
	require.NoError(t, err)
}
