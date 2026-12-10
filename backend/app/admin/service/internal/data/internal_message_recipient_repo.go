package data

import (
	"context"
	"errors"
	"time"

	"entgo.io/ent/dialect/sql"
	"go-wind-admin/third_party/kratos-bootstrap/bootstrap"
	bLogger "go-wind-admin/third_party/kratos-bootstrap/logger"

	paginationV1 "go-wind-admin/third_party/go-crud/api/gen/go/pagination/v1"
	entCrud "go-wind-admin/third_party/go-crud/entgo"
	"go-wind-admin/third_party/go-crud/viewer"

	"go-wind-admin/third_party/go-utils/copierutil"
	"go-wind-admin/third_party/go-utils/mapper"
	"go-wind-admin/third_party/go-utils/timeutil"
	"go-wind-admin/third_party/go-utils/trans"

	"go-wind-admin/app/admin/service/internal/data/ent"
	"go-wind-admin/app/admin/service/internal/data/ent/internalmessage"
	"go-wind-admin/app/admin/service/internal/data/ent/internalmessagerecipient"
	"go-wind-admin/app/admin/service/internal/data/ent/predicate"

	internalMessageV1 "go-wind-admin/api/gen/go/internal_message/service/v1"

	"go-wind-admin/pkg/constants"
	"go-wind-admin/pkg/middleware/auth"
)

type InternalMessageRecipientRepo struct {
	entClient *entCrud.EntClient[*ent.Client]
	log       *bLogger.Helper

	mapper          *mapper.CopierMapper[internalMessageV1.InternalMessageRecipient, ent.InternalMessageRecipient]
	statusConverter *mapper.EnumTypeConverter[internalMessageV1.InternalMessageRecipient_Status, internalmessagerecipient.Status]

	repository *entCrud.Repository[
		ent.InternalMessageRecipientQuery, ent.InternalMessageRecipientSelect,
		ent.InternalMessageRecipientCreate, ent.InternalMessageRecipientCreateBulk,
		ent.InternalMessageRecipientUpdate, ent.InternalMessageRecipientUpdateOne,
		ent.InternalMessageRecipientDelete,
		predicate.InternalMessageRecipient,
		internalMessageV1.InternalMessageRecipient, ent.InternalMessageRecipient,
	]
}

func NewInternalMessageRecipientRepo(ctx *bootstrap.Context, entClient *entCrud.EntClient[*ent.Client]) *InternalMessageRecipientRepo {
	repo := &InternalMessageRecipientRepo{
		log:             ctx.NewLoggerHelper("internal-message-recipient/repo/admin-service"),
		entClient:       entClient,
		mapper:          mapper.NewCopierMapper[internalMessageV1.InternalMessageRecipient, ent.InternalMessageRecipient](),
		statusConverter: mapper.NewEnumTypeConverter[internalMessageV1.InternalMessageRecipient_Status, internalmessagerecipient.Status](internalMessageV1.InternalMessageRecipient_Status_name, internalMessageV1.InternalMessageRecipient_Status_value),
	}

	repo.init()

	return repo
}

func (r *InternalMessageRecipientRepo) init() {
	r.repository = entCrud.NewRepository[
		ent.InternalMessageRecipientQuery, ent.InternalMessageRecipientSelect,
		ent.InternalMessageRecipientCreate, ent.InternalMessageRecipientCreateBulk,
		ent.InternalMessageRecipientUpdate, ent.InternalMessageRecipientUpdateOne,
		ent.InternalMessageRecipientDelete,
		predicate.InternalMessageRecipient,
		internalMessageV1.InternalMessageRecipient, ent.InternalMessageRecipient,
	](r.mapper)

	r.mapper.AppendConverters(copierutil.NewTimeStringConverterPair())
	r.mapper.AppendConverters(copierutil.NewTimeTimestamppbConverterPair())

	r.mapper.AppendConverters(r.statusConverter.NewConverterPair())
}

// Count 不做收件人归属检查，只供系统上下文或内部任务使用；暴露给 HTTP 之前必须加 inboxRestrictToViewer。
func (r *InternalMessageRecipientRepo) Count(ctx context.Context, whereCond []func(s *sql.Selector)) (int, error) {
	builder := r.entClient.Client().InternalMessageRecipient.Query()
	if len(whereCond) != 0 {
		builder.Modify(whereCond...)
	}

	count, err := builder.Count(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query count failed: %s", err.Error())
		return 0, internalMessageV1.ErrorInternalServerError("query count failed")
	}

	return count, nil
}

// IsExist 不做收件人归属检查，只供系统上下文或内部任务使用；暴露给 HTTP 之前必须加 inboxRestrictToViewer。
func (r *InternalMessageRecipientRepo) IsExist(ctx context.Context, id uint32) (bool, error) {
	exist, err := r.entClient.Client().InternalMessageRecipient.Query().
		Where(internalmessagerecipient.IDEQ(id)).
		Exist(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query exist failed: %s", err.Error())
		return false, internalMessageV1.ErrorInternalServerError("query exist failed")
	}
	return exist, nil
}

func (r *InternalMessageRecipientRepo) List(ctx context.Context, req *paginationV1.PagingRequest) (*internalMessageV1.ListUserInboxResponse, error) {
	if req == nil {
		return nil, internalMessageV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().InternalMessageRecipient.Query()

	// 收件箱按"我自己的"来读。查询条件来自调用方，不钉住 recipient_user_id 就能翻别人的收件记录。
	// 归属谓词和调用方条件是 AND。调用方若把 recipient_user_id 写成别人，交集是空表。
	if uid, restrict := inboxRestrictToViewer(ctx); restrict {
		builder.Where(internalmessagerecipient.RecipientUserIDEQ(uid))
	}

	ret, err := r.repository.ListWithPaging(ctx, builder, builder.Clone(), req)
	if err != nil {
		return nil, err
	}
	if ret == nil {
		return &internalMessageV1.ListUserInboxResponse{Total: 0, Items: nil}, nil
	}

	return &internalMessageV1.ListUserInboxResponse{
		Total: ret.Total,
		Items: ret.Items,
	}, nil
}

// Get 不做收件人归属检查，只供系统上下文或内部任务使用；暴露给 HTTP 之前必须加 inboxRestrictToViewer。
func (r *InternalMessageRecipientRepo) Get(ctx context.Context, req *internalMessageV1.GetInternalMessageRecipientRequest) (*internalMessageV1.InternalMessageRecipient, error) {
	if req == nil {
		return nil, internalMessageV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().InternalMessageRecipient.Query()

	var whereCond []func(s *sql.Selector)
	switch req.QueryBy.(type) {
	default:
	case *internalMessageV1.GetInternalMessageRecipientRequest_Id:
		whereCond = append(whereCond, internalmessagerecipient.IDEQ(req.GetId()))
	}

	dto, err := r.repository.Get(ctx, builder, req.GetViewMask(), whereCond...)
	if err != nil {
		return nil, err
	}

	return dto, err
}

// Create 落一条收件记录。
// 注意：DTO 上的 title/content 无对应列，本方法不写入——它们是 SSE 推送负载与
// 收件箱回填用的瞬态字段（写侧 internal_message_service.go 的 newMessageRecipient，
// 读侧 internal_message_recipient_service.go 的 ListUserInbox），两条路径都填得到值，
// 但不要指望 Create 把它们持久化。
func (r *InternalMessageRecipientRepo) Create(ctx context.Context, req *internalMessageV1.InternalMessageRecipient) (*internalMessageV1.InternalMessageRecipient, error) {
	if req == nil {
		return nil, internalMessageV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().InternalMessageRecipient.Create().
		SetNillableMessageID(req.MessageId).
		SetNillableRecipientUserID(req.RecipientUserId).
		SetNillableStatus(r.statusConverter.ToEntity(req.Status)).
		SetNillableReceivedAt(timeutil.TimestamppbToTime(req.ReceivedAt)).
		SetNillableReadAt(timeutil.TimestamppbToTime(req.ReadAt)).
		SetCreatedAt(time.Now())

	var err error
	var entity *ent.InternalMessageRecipient
	if entity, err = builder.Save(ctx); err != nil {
		r.log.Errorf(ctx, "insert internal message recipient failed: %s", err.Error())
		return nil, internalMessageV1.ErrorInternalServerError("insert internal message recipient failed")
	}

	return r.mapper.ToDTO(entity), nil
}

// recipientInsertBatchSize 批量插入收件记录的单批行数。
// 控制单条 INSERT 语句的大小，避免超过 max_allowed_packet 或单事务过大。
const recipientInsertBatchSize = 500

// CreateBulk 批量插入收件记录，超出单批上限时自动分批。
// 使用 ON CONFLICT (message_id, recipient_user_id) DO NOTHING：
// (message_id, recipient_user_id) 有唯一约束，asynq 广播任务重试时若某批已落库，
// 冲突行会被忽略而非报错回滚，保证幂等。upsert 模式下数据库不返回实体，
// 故本方法不返回创建结果，调用方（广播 handler）按入参数视为已投递并逐条推送 SSE。
// 部分批次因非冲突错误失败时跳过该批继续后续批次，聚合错误返回。
func (r *InternalMessageRecipientRepo) CreateBulk(ctx context.Context, reqs []*internalMessageV1.InternalMessageRecipient) error {
	if len(reqs) == 0 {
		return nil
	}

	var errs error
	for start := 0; start < len(reqs); start += recipientInsertBatchSize {
		end := min(start+recipientInsertBatchSize, len(reqs))

		builders := make([]*ent.InternalMessageRecipientCreate, 0, end-start)
		for _, req := range reqs[start:end] {
			builders = append(builders, r.entClient.Client().InternalMessageRecipient.Create().
				SetNillableMessageID(req.MessageId).
				SetNillableRecipientUserID(req.RecipientUserId).
				SetNillableStatus(r.statusConverter.ToEntity(req.Status)).
				SetNillableReceivedAt(timeutil.TimestamppbToTime(req.ReceivedAt)).
				SetNillableReadAt(timeutil.TimestamppbToTime(req.ReadAt)).
				SetCreatedAt(time.Now()))
		}

		// 唯一约束 (message_id, recipient_user_id) 冲突时忽略该行，不更新任何字段。
		// 见 schema/internal_message_recipient.go 的 Unique index 与 ent feature sql/upsert。
		err := r.entClient.Client().InternalMessageRecipient.CreateBulk(builders...).
			OnConflict(
				sql.ResolveWithIgnore(),
				sql.ConflictColumns(internalmessagerecipient.FieldMessageID, internalmessagerecipient.FieldRecipientUserID),
			).
			Exec(ctx)
		if err != nil {
			r.log.Errorf(ctx, "bulk insert internal message recipients failed: %s", err.Error())
			errs = errors.Join(errs, err)
		}
	}

	return errs
}

// IdsByMessageAndRecipients 按 (message_id, recipient_user_id) 回读收件记录主键。
//
// 为什么需要它：全员广播走 CreateBulk（ON CONFLICT DO NOTHING），upsert 路径不返回实体，
// 而三端通知面板要求 SSE 载荷带收件行主键——vue-element 的 handleSseNotification 第一行就是
// `if (!data.id || !data.messageId) return`。缺 id 会让整场广播在 ele 端不弹桌面通知、
// 未读数不涨、列表不插入，且不报任何错（与 P1 修掉的 encoding/json snake_case 缺陷同一形态）。
// 因此广播落库后按页回读一次主键再推送：一页一条 SELECT，代价可忽略。

func (r *InternalMessageRecipientRepo) IdsByMessageAndRecipients(ctx context.Context, messageID uint32, userIDs []uint32) (map[uint32]uint32, error) {
	if messageID == 0 || len(userIDs) == 0 {
		return nil, nil
	}

	entities, err := r.entClient.Client().InternalMessageRecipient.Query().
		Where(
			internalmessagerecipient.MessageIDEQ(messageID),
			internalmessagerecipient.RecipientUserIDIn(userIDs...),
		).
		All(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query internal message recipient ids failed: %s", err.Error())
		return nil, internalMessageV1.ErrorInternalServerError("query internal message recipient ids failed")
	}

	ids := make(map[uint32]uint32, len(entities))
	for _, e := range entities {
		if e.RecipientUserID == nil {
			continue
		}
		ids[*e.RecipientUserID] = e.ID
	}

	return ids, nil
}

// Update 不做收件人归属检查，只供系统上下文或内部任务使用；暴露给 HTTP 之前必须加 inboxRestrictToViewer。
func (r *InternalMessageRecipientRepo) Update(ctx context.Context, req *internalMessageV1.UpdateInternalMessageRecipientRequest) error {
	if req == nil || req.Data == nil {
		return internalMessageV1.ErrorBadRequest("invalid parameter")
	}
	if req.GetId() == 0 {
		return internalMessageV1.ErrorBadRequest("id is required")
	}

	// 掩码在选分支之前校验：allow_missing 的创建分支不用掩码，否则不存在的字段会被静默忽略。
	if err := entCrud.ValidateUpdateMask(req.Data, req.GetUpdateMask()); err != nil {
		return err
	}

	// 如果不存在则创建
	if req.GetAllowMissing() {
		exist, err := r.IsExist(ctx, req.GetId())
		if err != nil {
			return err
		}
		if !exist {
			req.Data.CreatedBy = req.Data.UpdatedBy
			req.Data.UpdatedBy = nil
			_, err = r.Create(ctx, req.Data)
			return err
		}
	}

	builder := r.entClient.Client().InternalMessageRecipient.Update()
	err := r.repository.UpdateX(ctx, builder, req.Data, req.GetUpdateMask(),
		func(dto *internalMessageV1.InternalMessageRecipient) {
			builder.
				SetNillableMessageID(req.Data.MessageId).
				SetNillableRecipientUserID(req.Data.RecipientUserId).
				SetNillableStatus(r.statusConverter.ToEntity(req.Data.Status)).
				SetNillableReceivedAt(timeutil.TimestamppbToTime(req.Data.ReceivedAt)).
				SetNillableReadAt(timeutil.TimestamppbToTime(req.Data.ReadAt)).
				SetUpdatedAt(time.Now())
		},
		func(s *sql.Selector) {
			s.Where(sql.EQ(internalmessagerecipient.FieldID, req.GetId()))
		},
	)

	return err
}

// Delete 不做收件人归属检查，只供系统上下文或内部任务使用；暴露给 HTTP 之前必须加 inboxRestrictToViewer。
func (r *InternalMessageRecipientRepo) Delete(ctx context.Context, id uint32) error {
	if id == 0 {
		return internalMessageV1.ErrorBadRequest("invalid parameter")
	}

	if err := r.entClient.Client().InternalMessageRecipient.DeleteOneID(id).Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			return internalMessageV1.ErrorNotFound("internal message recipient not found")
		}

		r.log.Errorf(ctx, "delete one data failed: %s", err.Error())

		return internalMessageV1.ErrorInternalServerError("delete failed")
	}

	return nil
}

// inboxRestrictToViewer 决定这次收件箱读写要不要钉在当前用户身上。
//
// 系统上下文不钉：广播和异步任务要按指定用户读写。
// 平台管理员角色不钉：用户详情页要按指定用户看收件箱。
// 其余登录用户一律钉住。
func inboxRestrictToViewer(ctx context.Context) (uint32, bool) {
	vc, ok := viewer.FromContext(ctx)
	if !ok || vc.IsSystemContext() || inboxCallerIsPlatformAdmin(ctx) {
		return 0, false
	}
	return uint32(vc.UserID()), true
}

func inboxCallerIsPlatformAdmin(ctx context.Context) bool {
	claims, err := auth.FromContext(ctx)
	if err != nil || claims == nil {
		return false
	}
	for _, role := range claims.GetRoles() {
		if role == constants.PlatformAdminRoleCode {
			return true
		}
	}
	return false
}

// inboxScopedUserID 把"这次写操作算谁的"从请求体收回服务端，与 List 的归属谓词同形。
//
// 三个收件箱写口的 user_id 来自请求体。DeleteNotificationFromInbox 在 recipient_ids
// 为空时按用户维度整箱清空，换一个 id 就是清空别人的收件箱。
func (r *InternalMessageRecipientRepo) inboxScopedUserID(ctx context.Context, reqUserID uint32) uint32 {
	if uid, restrict := inboxRestrictToViewer(ctx); restrict {
		return uid
	}
	return reqUserID
}

// MarkNotificationAsRead 将通知标记为已读。
// recipient_ids 为空表示"标记该用户全部未读"——前端"全部已读"入口只加载了当前页数据，
// 无法枚举全部 id，由服务端按用户维度兜底（status <> READ 的守卫保证已读记录不被重写）。
func (r *InternalMessageRecipientRepo) MarkNotificationAsRead(ctx context.Context, req *internalMessageV1.MarkNotificationAsReadRequest) error {
	userID := r.inboxScopedUserID(ctx, req.GetUserId())
	if userID == 0 {
		return internalMessageV1.ErrorBadRequest("invalid parameter")
	}

	now := time.Now()
	builder := r.entClient.Client().InternalMessageRecipient.Update().
		Where(
			internalmessagerecipient.RecipientUserIDEQ(userID),
			internalmessagerecipient.StatusNEQ(internalmessagerecipient.StatusRead),
		)
	if len(req.GetRecipientIds()) > 0 {
		builder = builder.Where(internalmessagerecipient.IDIn(req.GetRecipientIds()...))
	}
	_, err := builder.
		SetStatus(internalmessagerecipient.StatusRead).
		SetNillableReadAt(trans.Ptr(now)).
		SetNillableUpdatedAt(trans.Ptr(now)).
		Save(ctx)
	return err
}

// MarkNotificationsStatus 标记特定用户的某些或所有通知的状态。
// recipient_ids 为空表示该用户的全部通知，与标已读、清空收件箱的空 ids 语义一致。
func (r *InternalMessageRecipientRepo) MarkNotificationsStatus(ctx context.Context, req *internalMessageV1.MarkNotificationsStatusRequest) error {
	userID := r.inboxScopedUserID(ctx, req.GetUserId())
	if userID == 0 {
		return internalMessageV1.ErrorBadRequest("invalid parameter")
	}

	now := time.Now()
	var readAt *time.Time
	var receiveAt *time.Time
	switch req.GetNewStatus() {
	case internalMessageV1.InternalMessageRecipient_READ:
		readAt = trans.Ptr(now)
	case internalMessageV1.InternalMessageRecipient_RECEIVED:
		receiveAt = trans.Ptr(now)
	}

	status := r.statusConverter.ToEntity(trans.Ptr(req.GetNewStatus()))
	if status == nil {
		return internalMessageV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().InternalMessageRecipient.Update().
		Where(
			internalmessagerecipient.RecipientUserIDEQ(userID),
			internalmessagerecipient.StatusNEQ(*status),
		)
	if len(req.GetRecipientIds()) > 0 {
		builder = builder.Where(internalmessagerecipient.IDIn(req.GetRecipientIds()...))
	}
	_, err := builder.
		SetNillableStatus(status).
		SetNillableReadAt(readAt).
		SetNillableReceivedAt(receiveAt).
		SetNillableUpdatedAt(trans.Ptr(now)).
		Save(ctx)
	return err
}

// RevokeMessage 撤销某条消息
func (r *InternalMessageRecipientRepo) RevokeMessage(ctx context.Context, req *internalMessageV1.RevokeMessageRequest) error {
	_, err := r.entClient.Client().InternalMessageRecipient.Delete().
		Where(
			internalmessagerecipient.MessageIDEQ(req.GetMessageId()),
			internalmessagerecipient.RecipientUserIDEQ(req.GetUserId()),
		).
		Exec(ctx)
	return err
}

// RevokeMessageWithMessage 撤销消息。
// user_id == 0 为全局撤销：同一事务内删除消息本体与全部收件记录——两表各自删除无共享事务时，
// 半成功会留下指向已删除消息的幽灵收件记录；user_id > 0 为单用户撤销：仅删除该用户的收件记录，
// 消息本体与其他收件人不受影响（单条语句，无需事务）。
func (r *InternalMessageRecipientRepo) RevokeMessageWithMessage(ctx context.Context, req *internalMessageV1.RevokeMessageRequest) (err error) {
	if req == nil || req.GetMessageId() == 0 {
		return internalMessageV1.ErrorBadRequest("invalid parameter")
	}

	if req.GetUserId() > 0 {
		if _, err = r.entClient.Client().InternalMessageRecipient.Delete().
			Where(
				internalmessagerecipient.MessageIDEQ(req.GetMessageId()),
				internalmessagerecipient.RecipientUserIDEQ(req.GetUserId()),
			).
			Exec(ctx); err != nil {
			r.log.Errorf(ctx, "revoke recipients failed: %s", err.Error())
			return internalMessageV1.ErrorInternalServerError("revoke recipients failed")
		}
		return nil
	}

	var tx *ent.Tx
	tx, err = r.entClient.Client().Tx(ctx)
	if err != nil {
		r.log.Errorf(ctx, "start transaction failed: %s", err.Error())
		return internalMessageV1.ErrorInternalServerError("start transaction failed")
	}
	var txCommitted bool
	defer finishEntTx(tx, &txCommitted, func(rollbackErr error) {
		r.log.Errorf(ctx, "transaction rollback failed: %s", rollbackErr.Error())
	})

	var deleted int
	if deleted, err = tx.InternalMessage.Delete().
		Where(internalmessage.IDEQ(req.GetMessageId())).
		Exec(ctx); err != nil {
		r.log.Errorf(ctx, "delete message failed: %s", err.Error())
		return internalMessageV1.ErrorInternalServerError("delete message failed")
	}
	if deleted == 0 {
		err = internalMessageV1.ErrorNotFound("internal message not found")
		return err
	}

	if _, err = tx.InternalMessageRecipient.Delete().
		Where(internalmessagerecipient.MessageIDEQ(req.GetMessageId())).
		Exec(ctx); err != nil {
		r.log.Errorf(ctx, "revoke recipients failed: %s", err.Error())
		return internalMessageV1.ErrorInternalServerError("revoke recipients failed")
	}

	if commitErr := commitEntTx(tx, &txCommitted); commitErr != nil {
		r.log.Errorf(ctx, "transaction commit failed: %s", commitErr.Error())
		return internalMessageV1.ErrorInternalServerError("transaction commit failed")
	}
	return nil
}

// DeleteMessageWithRecipients 删除消息本体及其全部收件记录（同一事务）。
// 消息管理后台的删除入口走此方法，避免只删消息留下孤儿收件行
// （收件箱/通知弹窗会出现无标题的幽灵记录）。
func (r *InternalMessageRecipientRepo) DeleteMessageWithRecipients(ctx context.Context, messageID uint32) (err error) {
	if messageID == 0 {
		return internalMessageV1.ErrorBadRequest("invalid parameter")
	}

	var tx *ent.Tx
	tx, err = r.entClient.Client().Tx(ctx)
	if err != nil {
		r.log.Errorf(ctx, "start transaction failed: %s", err.Error())
		return internalMessageV1.ErrorInternalServerError("start transaction failed")
	}
	var txCommitted bool
	defer finishEntTx(tx, &txCommitted, func(rollbackErr error) {
		r.log.Errorf(ctx, "transaction rollback failed: %s", rollbackErr.Error())
	})

	var deleted int
	if deleted, err = tx.InternalMessage.Delete().
		Where(internalmessage.IDEQ(messageID)).
		Exec(ctx); err != nil {
		r.log.Errorf(ctx, "delete message failed: %s", err.Error())
		return internalMessageV1.ErrorInternalServerError("delete message failed")
	}
	if deleted == 0 {
		err = internalMessageV1.ErrorNotFound("internal message not found")
		return err
	}

	if _, err = tx.InternalMessageRecipient.Delete().
		Where(internalmessagerecipient.MessageIDEQ(messageID)).
		Exec(ctx); err != nil {
		r.log.Errorf(ctx, "delete recipients failed: %s", err.Error())
		return internalMessageV1.ErrorInternalServerError("delete recipients failed")
	}

	if commitErr := commitEntTx(tx, &txCommitted); commitErr != nil {
		r.log.Errorf(ctx, "transaction commit failed: %s", commitErr.Error())
		return internalMessageV1.ErrorInternalServerError("transaction commit failed")
	}
	return nil
}

// DeleteNotificationFromInbox 删除用户收件箱中的通知记录。
// recipient_ids 为空表示清空该用户收件箱（前端"清空"入口无法枚举全部ID，
// 与 MarkNotificationAsRead 的空 ids 语义保持一致）。
func (r *InternalMessageRecipientRepo) DeleteNotificationFromInbox(ctx context.Context, req *internalMessageV1.DeleteNotificationFromInboxRequest) error {
	userID := r.inboxScopedUserID(ctx, req.GetUserId())
	if userID == 0 {
		return internalMessageV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().InternalMessageRecipient.Delete().
		Where(internalmessagerecipient.RecipientUserIDEQ(userID))
	if len(req.GetRecipientIds()) > 0 {
		builder = builder.Where(internalmessagerecipient.IDIn(req.GetRecipientIds()...))
	}
	_, err := builder.Exec(ctx)
	return err
}
