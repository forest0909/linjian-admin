package data

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go-wind-admin/third_party/go-utils/mapper"
	"go-wind-admin/third_party/go-utils/trans"
	bLogger "go-wind-admin/third_party/kratos-bootstrap/logger"

	paginationV1 "go-wind-admin/third_party/go-crud/api/gen/go/pagination/v1"
	crudViewer "go-wind-admin/third_party/go-crud/viewer"

	authenticationV1 "go-wind-admin/api/gen/go/authentication/service/v1"
	internalMessageV1 "go-wind-admin/api/gen/go/internal_message/service/v1"
	"go-wind-admin/app/admin/service/internal/data/ent"
	entInternalMessageRecipient "go-wind-admin/app/admin/service/internal/data/ent/internalmessagerecipient"
	"go-wind-admin/app/admin/service/internal/data/enttest"

	"go-wind-admin/pkg/constants"
	"go-wind-admin/pkg/middleware/auth"
)

// newInternalMessageRecipientRepoSqlite 用 enttest helper 构造一个可直接做 CRUD 的
// InternalMessageRecipientRepo，逐字段复刻 NewInternalMessageRecipientRepo 的
// mapper/converter 初始化，再调用 init()。
func newInternalMessageRecipientRepoSqlite(t *testing.T) *InternalMessageRecipientRepo {
	t.Helper()
	repo := &InternalMessageRecipientRepo{
		entClient: enttest.NewEntClientForTest(t),
		log:       bLogger.NewHelper(bLogger.NopLogger()),
		mapper:    mapper.NewCopierMapper[internalMessageV1.InternalMessageRecipient, ent.InternalMessageRecipient](),
		statusConverter: mapper.NewEnumTypeConverter[internalMessageV1.InternalMessageRecipient_Status, entInternalMessageRecipient.Status](
			internalMessageV1.InternalMessageRecipient_Status_name, internalMessageV1.InternalMessageRecipient_Status_value,
		),
	}
	repo.init()
	return repo
}

func TestInternalMessageRecipientInboxListSqlite_StaysOwn(t *testing.T) {
	repo := newInternalMessageRecipientRepoSqlite(t)
	sysCtx := enttest.NewSystemContext(context.Background())
	for _, uid := range []uint32{11, 12} {
		_, err := repo.Create(sysCtx, &internalMessageV1.InternalMessageRecipient{
			MessageId:       trans.Ptr(uint32(1)),
			RecipientUserId: trans.Ptr(uid),
			Status:          internalMessageV1.InternalMessageRecipient_RECEIVED.Enum(),
		})
		require.NoError(t, err)
	}

	asUser := func(uid uint32) context.Context {
		return crudViewer.WithContext(context.Background(), crudViewer.NewUserContext(uint64(uid), 0, 0, "", nil))
	}

	inbox, err := repo.List(asUser(11), &paginationV1.PagingRequest{})
	require.NoError(t, err)
	require.Equal(t, uint64(1), inbox.GetTotal())
	require.Len(t, inbox.GetItems(), 1)
	require.Equal(t, uint32(11), inbox.GetItems()[0].GetRecipientUserId())

	// 调用方把 recipient_user_id 写成 B。归属谓词和这份条件是 AND，返回空表。
	specified, err := repo.List(asUser(11), &paginationV1.PagingRequest{
		FilteringType: &paginationV1.PagingRequest_Query{
			Query: `{"recipient_user_id":12}`,
		},
	})
	require.NoError(t, err)
	require.Equal(t, uint64(0), specified.GetTotal())
	require.Empty(t, specified.GetItems())

	admin := auth.NewContext(asUser(1), &authenticationV1.UserTokenPayload{
		UserId: 1,
		Roles:  []string{constants.PlatformAdminRoleCode},
	})
	all, err := repo.List(admin, &paginationV1.PagingRequest{})
	require.NoError(t, err)
	require.Len(t, all.GetItems(), 2)
}

// TestInternalMessageRecipientRepoSqlite_EnumReadback 对 status 枚举的全部 5 个取值
// 逐一显式建行，另建一行未指定 status 的行（该枚举无列默认，落 NULL）。断言：
//  1. ent 行侧：显式值经 converter 如实落库；未指定行的 status 为 NULL；
//  2. List 与 Get 读视图：显式行的 DTO status 如实呈现行内存储值（含显式指定的
//     零值 SENT——与"字段缺失"经 nil 语义区分）；未指定行的 DTO status 为 nil
//     （字段缺失如实缺失，不发生零值伪造）；
//  3. Create 返回的 DTO（同一 mapper）与上述读视图行为一致。
//
// 形态说明：实体侧 status 为可空指针枚举（schema Nillable），DTO 侧为可选指针
// 字段——两侧同为指针时，mapper 注册的枚举转换对（实体枚举名 → proto 枚举值）
// 在 copier 中逐字段命中并如实拷贝；行内 NULL 经 copier 的 nil 传播在 DTO 侧保持
// nil。本测试钉住该行为：若转换对被注销、或实体侧形态漂移为值型默认枚举
// （值↔指针不匹配会被 copier 丢弃并退化为零值——岗位仓 type 的历史缺陷形态），
// 读视图的退化（丢值或零值伪造）将被本测试捕获。
func TestInternalMessageRecipientRepoSqlite_EnumReadback(t *testing.T) {
	repo := newInternalMessageRecipientRepoSqlite(t)
	ctx := enttest.NewSystemContext(context.Background())

	// marker 经 RecipientUserId 落库并读回，用于在 List/Get 结果中定位各行。
	type enumCase struct {
		marker    uint32
		status    *internalMessageV1.InternalMessageRecipient_Status // nil=未指定 → 落 NULL
		wantNil   bool                                               // 未指定行：ent/DTO 侧 status 堆 nil
		wantProto internalMessageV1.InternalMessageRecipient_Status  // 显式行：读回期望
		wantEnt   entInternalMessageRecipient.Status
	}
	cases := []enumCase{}
	for _, s := range []struct {
		proto   internalMessageV1.InternalMessageRecipient_Status
		entWant entInternalMessageRecipient.Status
	}{
		{internalMessageV1.InternalMessageRecipient_SENT, entInternalMessageRecipient.StatusSent},
		{internalMessageV1.InternalMessageRecipient_RECEIVED, entInternalMessageRecipient.StatusReceived},
		{internalMessageV1.InternalMessageRecipient_READ, entInternalMessageRecipient.StatusRead},
		{internalMessageV1.InternalMessageRecipient_REVOKED, entInternalMessageRecipient.StatusRevoked},
		{internalMessageV1.InternalMessageRecipient_DELETED, entInternalMessageRecipient.StatusDeleted},
	} {
		cases = append(cases, enumCase{
			marker:    9000 + uint32(s.proto),
			status:    s.proto.Enum(),
			wantNil:   false,
			wantProto: s.proto,
			wantEnt:   s.entWant,
		})
	}
	// 未指定行：无列默认，落 NULL。
	cases = append(cases, enumCase{marker: 9999, status: nil, wantNil: true})

	for _, c := range cases {
		created, err := repo.Create(ctx, &internalMessageV1.InternalMessageRecipient{
			RecipientUserId: trans.Ptr(c.marker),
			Status:          c.status,
		})
		require.NoError(t, err, "行 %d 建行应成功", c.marker)

		// Create 返回的 DTO 走同一 mapper：读视图行为与 List/Get 一致。
		if c.wantNil {
			require.Nil(t, created.Status,
				"行 %d 的 Create 返回 DTO 应保持 status nil（行内 NULL）", c.marker)
		} else {
			require.NotNil(t, created.Status, "行 %d 的 Create 返回 DTO 的 status 应为非 nil", c.marker)
			require.Equal(t, c.wantProto, created.GetStatus(),
				"行 %d 的 Create 返回 DTO 的 status 应如实呈现行内存储值", c.marker)
		}
	}

	// —— ent 行侧：显式值经 converter 落库；未指定行为 NULL ——
	rows, err := repo.entClient.Client().InternalMessageRecipient.Query().All(ctx)
	require.NoError(t, err)
	require.Len(t, rows, len(cases), "应有 %d 行", len(cases))
	rowsByMarker := map[uint32]*ent.InternalMessageRecipient{}
	for _, row := range rows {
		rowsByMarker[*row.RecipientUserID] = row
	}
	ids := make(map[uint32]uint32, len(cases)) // marker → 行主键
	for _, c := range cases {
		row, ok := rowsByMarker[c.marker]
		require.True(t, ok, "行 %d 应存在", c.marker)
		ids[c.marker] = row.ID
		if c.wantNil {
			require.Nil(t, row.Status, "行 %d 未指定 status 应落 NULL", c.marker)
		} else {
			require.NotNil(t, row.Status, "行 %d 的 status 应经 converter 落库", c.marker)
			require.Equal(t, c.wantEnt, *row.Status, "行 %d 的 status 应经 converter 如实落库", c.marker)
		}
	}

	// —— List 读视图：显式行如实呈现、缺失行保持 nil ——
	listed, err := repo.List(ctx, &paginationV1.PagingRequest{})
	require.NoError(t, err)
	require.Len(t, listed.Items, len(cases), "List 应返回全部 %d 行", len(cases))
	itemsByMarker := map[uint32]*internalMessageV1.InternalMessageRecipient{}
	for _, item := range listed.Items {
		itemsByMarker[item.GetRecipientUserId()] = item
	}
	for _, c := range cases {
		item, ok := itemsByMarker[c.marker]
		require.True(t, ok, "行 %d 应出现在 List 结果中", c.marker)
		if c.wantNil {
			require.Nil(t, item.Status,
				"行 %d 的 status 读视图应保持 nil（行内 NULL、字段缺失如实缺失）", c.marker)
		} else {
			require.NotNil(t, item.Status, "行 %d 的 status 读视图应为非 nil", c.marker)
			require.Equal(t, c.wantProto, item.GetStatus(),
				"行 %d 的 status 读视图应如实呈现行内存储值", c.marker)
		}
	}

	// —— Get 读视图：按主键逐行读取，行为与 List 一致 ——
	for _, c := range cases {
		got, err := repo.Get(ctx, &internalMessageV1.GetInternalMessageRecipientRequest{
			QueryBy: &internalMessageV1.GetInternalMessageRecipientRequest_Id{Id: ids[c.marker]},
		})
		require.NoError(t, err, "行 %d 按主键读取应命中", c.marker)
		if c.wantNil {
			require.Nil(t, got.Status,
				"行 %d 的 Get 读视图应保持 nil（行内 NULL）", c.marker)
		} else {
			require.NotNil(t, got.Status, "行 %d 的 Get 读视图应为非 nil", c.marker)
			require.Equal(t, c.wantProto, got.GetStatus(),
				"行 %d 的 Get 读视图应如实呈现行内存储值", c.marker)
		}
	}
}

// TestInternalMessageRecipientInboxWritesSqlite 钉住收件箱三个写口（标已读 / 改状态 / 从收件箱删除）
// 的归属：user_id 是别人的时候，别人的行碰不到。
//
// 为什么必须跑出来而不是读代码：读侧的同形洞（repo.List 的归属谓词）正是"看着有租户隔离、
// 其实同租户内换一个 id 就行"，而写侧后果更重——DeleteNotificationFromInbox 在 recipient_ids
// 为空时按用户维度**整箱删除**，换一个 id 就是清空别人的收件箱。
//
// 钉住之后有两种语义，都写死在下面，免得下次有人当成 bug 顺手"修"成另一种：
//   - 带 recipient_ids：条件缩成"我自己的行 ∩ 这些 id"= 空集，整个调用是空操作；
//   - recipient_ids 为空（"全部已读"/"清空"）：作用域缩回**调用者自己**的收件箱——越权意图
//     伤不到目标用户，但会作用在自己身上。选"缩回"而不是"报错"，是因为三端合法调用方传的
//     都是自己的 id，加一条错误码等于给 React 收件箱新增文案与分支。
//
// 系统上下文和平台管理员角色仍可按指定用户操作，普通用户不行。
func TestInternalMessageRecipientInboxWritesSqlite(t *testing.T) {
	// 每个子测试起一个干净库：断言读的是"另一个人的行有没有被动过"，共享库会互相污染。
	newEnv := func(t *testing.T) (*InternalMessageRecipientRepo, uint32, uint32) {
		t.Helper()

		repo := newInternalMessageRecipientRepoSqlite(t)
		sysCtx := enttest.NewSystemContext(context.Background())

		var ownID, otherID uint32
		for _, uid := range []uint32{201, 202} {
			created, err := repo.Create(sysCtx, &internalMessageV1.InternalMessageRecipient{
				MessageId:       trans.Ptr(uint32(101)),
				RecipientUserId: trans.Ptr(uid),
				Status:          internalMessageV1.InternalMessageRecipient_RECEIVED.Enum(),
			})
			require.NoError(t, err)
			if uid == 201 {
				ownID = created.GetId()
			} else {
				otherID = created.GetId()
			}
		}

		return repo, ownID, otherID
	}

	// statusOf 直读 ent 行，绕开三个被测写口自己。
	statusOf := func(t *testing.T, repo *InternalMessageRecipientRepo, recipientRowID uint32) (entInternalMessageRecipient.Status, bool) {
		t.Helper()

		sysCtx := enttest.NewSystemContext(context.Background())
		row, err := repo.entClient.Client().InternalMessageRecipient.Query().
			Where(entInternalMessageRecipient.IDEQ(recipientRowID)).Only(sysCtx)
		if ent.IsNotFound(err) {
			return "", false
		}
		require.NoError(t, err)
		require.NotNil(t, row.Status, "建行时显式写了 RECEIVED，读回应非空")

		return *row.Status, true
	}

	asUser := func(uid uint32) context.Context {
		return crudViewer.WithContext(context.Background(), crudViewer.NewUserContext(uint64(uid), 5, 0, "", nil))
	}

	t.Run("标已读碰不到别人的行", func(t *testing.T) {
		repo, ownID, otherID := newEnv(t)

		require.NoError(t, repo.MarkNotificationAsRead(asUser(201), &internalMessageV1.MarkNotificationAsReadRequest{
			UserId: 202, RecipientIds: []uint32{otherID},
		}))
		status, ok := statusOf(t, repo, otherID)
		require.True(t, ok, "别人的收件行不许被删，只许状态不变")
		require.Equal(t, entInternalMessageRecipient.StatusReceived, status,
			"带 recipient_ids 的跨用户标已读缩成空操作")
		own, _ := statusOf(t, repo, ownID)
		require.Equal(t, entInternalMessageRecipient.StatusReceived, own, "空操作不该顺手改自己的行")
	})

	t.Run("空 ids 的整箱操作缩回自己", func(t *testing.T) {
		repo, ownID, otherID := newEnv(t)

		require.NoError(t, repo.MarkNotificationAsRead(asUser(201), &internalMessageV1.MarkNotificationAsReadRequest{
			UserId: 202,
		}))
		other, _ := statusOf(t, repo, otherID)
		require.Equal(t, entInternalMessageRecipient.StatusReceived, other, "目标用户一行未动")
		own, _ := statusOf(t, repo, ownID)
		require.Equal(t, entInternalMessageRecipient.StatusRead, own,
			"作用域缩回调用者自己：这是钉定的后果，不是漏网")
	})

	t.Run("改状态碰不到别人的行", func(t *testing.T) {
		repo, _, otherID := newEnv(t)

		require.NoError(t, repo.MarkNotificationsStatus(asUser(201), &internalMessageV1.MarkNotificationsStatusRequest{
			UserId: 202, RecipientIds: []uint32{otherID},
			NewStatus: internalMessageV1.InternalMessageRecipient_READ,
		}))
		other, ok := statusOf(t, repo, otherID)
		require.True(t, ok)
		require.Equal(t, entInternalMessageRecipient.StatusReceived, other)
	})

	t.Run("删除碰不到别人的行", func(t *testing.T) {
		repo, _, otherID := newEnv(t)

		require.NoError(t, repo.DeleteNotificationFromInbox(asUser(201), &internalMessageV1.DeleteNotificationFromInboxRequest{
			UserId: 202, RecipientIds: []uint32{otherID},
		}))
		_, ok := statusOf(t, repo, otherID)
		require.True(t, ok, "带 id 的跨用户删除是空操作，行必须还在")
	})

	t.Run("空 ids 的清空删的是自己的箱", func(t *testing.T) {
		repo, ownID, otherID := newEnv(t)

		require.NoError(t, repo.DeleteNotificationFromInbox(asUser(201), &internalMessageV1.DeleteNotificationFromInboxRequest{
			UserId: 202,
		}))
		_, ok := statusOf(t, repo, otherID)
		require.True(t, ok, "想清空别人收件箱的调用一行都没删掉")
		_, ok = statusOf(t, repo, ownID)
		require.False(t, ok, "而「清空」被缩回成清空自己的收件箱")
	})

	t.Run("自己的行照常可写", func(t *testing.T) {
		repo, ownID, otherID := newEnv(t)

		require.NoError(t, repo.MarkNotificationAsRead(asUser(201), &internalMessageV1.MarkNotificationAsReadRequest{
			UserId: 201, RecipientIds: []uint32{ownID},
		}))
		own, _ := statusOf(t, repo, ownID)
		require.Equal(t, entInternalMessageRecipient.StatusRead, own, "合法调用方（传自己的 id）不受影响")
		other, _ := statusOf(t, repo, otherID)
		require.Equal(t, entInternalMessageRecipient.StatusReceived, other, "同租户另一个人的行仍不受影响")
	})

	t.Run("租户 0 的普通用户碰不到别人的行", func(t *testing.T) {
		repo, _, otherID := newEnv(t)

		require.NoError(t, repo.MarkNotificationAsRead(
			crudViewer.WithContext(context.Background(), crudViewer.NewUserContext(1, 0, 0, "", nil)),
			&internalMessageV1.MarkNotificationAsReadRequest{UserId: 202, RecipientIds: []uint32{otherID}},
		))
		other, _ := statusOf(t, repo, otherID)
		require.Equal(t, entInternalMessageRecipient.StatusReceived, other,
			"别人的收件行不随本人已读")
	})

	t.Run("系统上下文仍可代客", func(t *testing.T) {
		repo, _, otherID := newEnv(t)

		require.NoError(t, repo.MarkNotificationAsRead(
			enttest.NewSystemContext(context.Background()),
			&internalMessageV1.MarkNotificationAsReadRequest{UserId: 202, RecipientIds: []uint32{otherID}},
		))
		other, _ := statusOf(t, repo, otherID)
		require.Equal(t, entInternalMessageRecipient.StatusRead, other)
	})

	t.Run("平台管理员角色仍可代客", func(t *testing.T) {
		repo, _, otherID := newEnv(t)

		ctx := auth.NewContext(
			crudViewer.WithContext(context.Background(), crudViewer.NewUserContext(1, 0, 0, "", nil)),
			&authenticationV1.UserTokenPayload{UserId: 1, Roles: []string{constants.PlatformAdminRoleCode}},
		)
		require.NoError(t, repo.MarkNotificationAsRead(ctx, &internalMessageV1.MarkNotificationAsReadRequest{
			UserId: 202, RecipientIds: []uint32{otherID},
		}))
		other, _ := statusOf(t, repo, otherID)
		require.Equal(t, entInternalMessageRecipient.StatusRead, other,
			"用户详情页按指定用户看收件箱，只对平台管理员角色放开")
	})
}

// TestInternalMessageRecipientInboxWritesSqlite_TwoUsers A、B 各有一行。
// 普通用户 A 的三个写口碰不到 B；空 ids 只改或删 A。平台管理员和系统上下文可以按 B 操作，
// 包括空 ids 整箱删除。
func TestInternalMessageRecipientInboxWritesSqlite_TwoUsers(t *testing.T) {
	const userA uint32 = 31
	const userB uint32 = 32

	newEnv := func(t *testing.T) (*InternalMessageRecipientRepo, uint32, uint32) {
		t.Helper()
		repo := newInternalMessageRecipientRepoSqlite(t)
		sysCtx := enttest.NewSystemContext(context.Background())
		var idA, idB uint32
		for _, uid := range []uint32{userA, userB} {
			created, err := repo.Create(sysCtx, &internalMessageV1.InternalMessageRecipient{
				MessageId:       trans.Ptr(uint32(1)),
				RecipientUserId: trans.Ptr(uid),
				Status:          internalMessageV1.InternalMessageRecipient_RECEIVED.Enum(),
			})
			require.NoError(t, err)
			if uid == userA {
				idA = created.GetId()
			} else {
				idB = created.GetId()
			}
		}
		return repo, idA, idB
	}

	statusOf := func(t *testing.T, repo *InternalMessageRecipientRepo, recipientRowID uint32) (entInternalMessageRecipient.Status, bool) {
		t.Helper()
		sysCtx := enttest.NewSystemContext(context.Background())
		row, err := repo.entClient.Client().InternalMessageRecipient.Query().
			Where(entInternalMessageRecipient.IDEQ(recipientRowID)).Only(sysCtx)
		if ent.IsNotFound(err) {
			return "", false
		}
		require.NoError(t, err)
		require.NotNil(t, row.Status)
		return *row.Status, true
	}

	asOrdinaryA := crudViewer.WithContext(context.Background(), crudViewer.NewUserContext(uint64(userA), 0, 0, "", nil))
	asAdmin := auth.NewContext(asOrdinaryA, &authenticationV1.UserTokenPayload{
		UserId: userA,
		Roles:  []string{constants.PlatformAdminRoleCode},
	})
	asSystem := enttest.NewSystemContext(context.Background())

	t.Run("普通用户带对方id标已读", func(t *testing.T) {
		repo, idA, idB := newEnv(t)
		require.NoError(t, repo.MarkNotificationAsRead(asOrdinaryA, &internalMessageV1.MarkNotificationAsReadRequest{
			UserId: userB, RecipientIds: []uint32{idB},
		}))
		statusB, ok := statusOf(t, repo, idB)
		require.True(t, ok)
		require.Equal(t, entInternalMessageRecipient.StatusReceived, statusB)
		statusA, _ := statusOf(t, repo, idA)
		require.Equal(t, entInternalMessageRecipient.StatusReceived, statusA)
	})

	t.Run("普通用户空ids标已读只改自己", func(t *testing.T) {
		repo, idA, idB := newEnv(t)
		require.NoError(t, repo.MarkNotificationAsRead(asOrdinaryA, &internalMessageV1.MarkNotificationAsReadRequest{
			UserId: userB,
		}))
		statusB, ok := statusOf(t, repo, idB)
		require.True(t, ok)
		require.Equal(t, entInternalMessageRecipient.StatusReceived, statusB)
		statusA, ok := statusOf(t, repo, idA)
		require.True(t, ok)
		require.Equal(t, entInternalMessageRecipient.StatusRead, statusA)
	})

	t.Run("普通用户带对方id改状态", func(t *testing.T) {
		repo, _, idB := newEnv(t)
		require.NoError(t, repo.MarkNotificationsStatus(asOrdinaryA, &internalMessageV1.MarkNotificationsStatusRequest{
			UserId: userB, RecipientIds: []uint32{idB},
			NewStatus: internalMessageV1.InternalMessageRecipient_READ,
		}))
		statusB, ok := statusOf(t, repo, idB)
		require.True(t, ok)
		require.Equal(t, entInternalMessageRecipient.StatusReceived, statusB)
	})

	t.Run("普通用户空ids改状态只改自己", func(t *testing.T) {
		repo, idA, idB := newEnv(t)
		require.NoError(t, repo.MarkNotificationsStatus(asOrdinaryA, &internalMessageV1.MarkNotificationsStatusRequest{
			UserId:    userB,
			NewStatus: internalMessageV1.InternalMessageRecipient_READ,
		}))
		statusB, ok := statusOf(t, repo, idB)
		require.True(t, ok)
		require.Equal(t, entInternalMessageRecipient.StatusReceived, statusB)
		statusA, ok := statusOf(t, repo, idA)
		require.True(t, ok)
		require.Equal(t, entInternalMessageRecipient.StatusRead, statusA)
	})

	t.Run("普通用户带对方id删除", func(t *testing.T) {
		repo, idA, idB := newEnv(t)
		require.NoError(t, repo.DeleteNotificationFromInbox(asOrdinaryA, &internalMessageV1.DeleteNotificationFromInboxRequest{
			UserId: userB, RecipientIds: []uint32{idB},
		}))
		_, ok := statusOf(t, repo, idB)
		require.True(t, ok)
		_, ok = statusOf(t, repo, idA)
		require.True(t, ok)
	})

	t.Run("普通用户空ids删除只删自己", func(t *testing.T) {
		repo, idA, idB := newEnv(t)
		require.NoError(t, repo.DeleteNotificationFromInbox(asOrdinaryA, &internalMessageV1.DeleteNotificationFromInboxRequest{
			UserId: userB,
		}))
		_, ok := statusOf(t, repo, idB)
		require.True(t, ok)
		_, ok = statusOf(t, repo, idA)
		require.False(t, ok)
	})

	for _, actor := range []struct {
		name string
		ctx  context.Context
	}{
		{"平台管理员", asAdmin},
		{"系统上下文", asSystem},
	} {
		t.Run(actor.name+"按指定用户标已读", func(t *testing.T) {
			repo, idA, idB := newEnv(t)
			require.NoError(t, repo.MarkNotificationAsRead(actor.ctx, &internalMessageV1.MarkNotificationAsReadRequest{
				UserId: userB, RecipientIds: []uint32{idB},
			}))
			statusB, _ := statusOf(t, repo, idB)
			require.Equal(t, entInternalMessageRecipient.StatusRead, statusB)
			statusA, _ := statusOf(t, repo, idA)
			require.Equal(t, entInternalMessageRecipient.StatusReceived, statusA)
		})

		t.Run(actor.name+"空ids标已读只改指定用户", func(t *testing.T) {
			repo, idA, idB := newEnv(t)
			require.NoError(t, repo.MarkNotificationAsRead(actor.ctx, &internalMessageV1.MarkNotificationAsReadRequest{
				UserId: userB,
			}))
			statusB, _ := statusOf(t, repo, idB)
			require.Equal(t, entInternalMessageRecipient.StatusRead, statusB)
			statusA, _ := statusOf(t, repo, idA)
			require.Equal(t, entInternalMessageRecipient.StatusReceived, statusA)
		})

		t.Run(actor.name+"按指定用户改状态", func(t *testing.T) {
			repo, idA, idB := newEnv(t)
			require.NoError(t, repo.MarkNotificationsStatus(actor.ctx, &internalMessageV1.MarkNotificationsStatusRequest{
				UserId: userB, RecipientIds: []uint32{idB},
				NewStatus: internalMessageV1.InternalMessageRecipient_READ,
			}))
			statusB, _ := statusOf(t, repo, idB)
			require.Equal(t, entInternalMessageRecipient.StatusRead, statusB)
			statusA, _ := statusOf(t, repo, idA)
			require.Equal(t, entInternalMessageRecipient.StatusReceived, statusA)
		})

		t.Run(actor.name+"空ids改状态只改指定用户", func(t *testing.T) {
			repo, idA, idB := newEnv(t)
			require.NoError(t, repo.MarkNotificationsStatus(actor.ctx, &internalMessageV1.MarkNotificationsStatusRequest{
				UserId:    userB,
				NewStatus: internalMessageV1.InternalMessageRecipient_READ,
			}))
			statusB, _ := statusOf(t, repo, idB)
			require.Equal(t, entInternalMessageRecipient.StatusRead, statusB)
			statusA, _ := statusOf(t, repo, idA)
			require.Equal(t, entInternalMessageRecipient.StatusReceived, statusA)
		})

		t.Run(actor.name+"按指定用户删除", func(t *testing.T) {
			repo, idA, idB := newEnv(t)
			require.NoError(t, repo.DeleteNotificationFromInbox(actor.ctx, &internalMessageV1.DeleteNotificationFromInboxRequest{
				UserId: userB, RecipientIds: []uint32{idB},
			}))
			_, ok := statusOf(t, repo, idB)
			require.False(t, ok)
			_, ok = statusOf(t, repo, idA)
			require.True(t, ok)
		})

		t.Run(actor.name+"空ids整箱删除指定用户", func(t *testing.T) {
			repo, idA, idB := newEnv(t)
			require.NoError(t, repo.DeleteNotificationFromInbox(actor.ctx, &internalMessageV1.DeleteNotificationFromInboxRequest{
				UserId: userB,
			}))
			_, ok := statusOf(t, repo, idB)
			require.False(t, ok)
			_, ok = statusOf(t, repo, idA)
			require.True(t, ok)
		})
	}
}
