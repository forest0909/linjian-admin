package data

import (
	"sort"

	"context"
	"time"

	"entgo.io/ent/dialect/sql"
	"go-wind-admin/third_party/kratos-bootstrap/bootstrap"
	bLogger "go-wind-admin/third_party/kratos-bootstrap/logger"

	paginationV1 "go-wind-admin/third_party/go-crud/api/gen/go/pagination/v1"
	entCrud "go-wind-admin/third_party/go-crud/entgo"

	"go-wind-admin/third_party/go-crud/viewer"

	"go-wind-admin/app/admin/service/internal/data/ent"
	"go-wind-admin/app/admin/service/internal/data/ent/operationauditlog"
	"go-wind-admin/app/admin/service/internal/data/ent/predicate"

	"go-wind-admin/third_party/go-utils/copierutil"
	"go-wind-admin/third_party/go-utils/mapper"

	adminV1 "go-wind-admin/api/gen/go/admin/service/v1"
	auditV1 "go-wind-admin/api/gen/go/audit/service/v1"
)

type OperationAuditLogRepo struct {
	entClient *entCrud.EntClient[*ent.Client]
	log       *bLogger.Helper

	mapper *mapper.CopierMapper[auditV1.OperationAuditLog, ent.OperationAuditLog]

	actionTypeConverter     *mapper.EnumTypeConverter[auditV1.OperationAuditLog_ActionType, operationauditlog.Action]
	sensitiveLevelConverter *mapper.EnumTypeConverter[auditV1.SensitiveLevel, operationauditlog.SensitiveLevel]

	repository *entCrud.Repository[
		ent.OperationAuditLogQuery, ent.OperationAuditLogSelect,
		ent.OperationAuditLogCreate, ent.OperationAuditLogCreateBulk,
		ent.OperationAuditLogUpdate, ent.OperationAuditLogUpdateOne,
		ent.OperationAuditLogDelete,
		predicate.OperationAuditLog, auditV1.OperationAuditLog, ent.OperationAuditLog,
	]
}

func NewOperationAuditLogRepo(ctx *bootstrap.Context, entClient *entCrud.EntClient[*ent.Client]) *OperationAuditLogRepo {
	repo := &OperationAuditLogRepo{
		log:       ctx.NewLoggerHelper("operation-audit-log/repo/admin-service"),
		entClient: entClient,
		mapper:    mapper.NewCopierMapper[auditV1.OperationAuditLog, ent.OperationAuditLog](),
		actionTypeConverter: mapper.NewEnumTypeConverter[auditV1.OperationAuditLog_ActionType, operationauditlog.Action](
			auditV1.OperationAuditLog_ActionType_name, auditV1.OperationAuditLog_ActionType_value,
		),
		sensitiveLevelConverter: mapper.NewEnumTypeConverter[auditV1.SensitiveLevel, operationauditlog.SensitiveLevel](
			auditV1.SensitiveLevel_name, auditV1.SensitiveLevel_value,
		),
	}

	repo.init()

	return repo
}

func (r *OperationAuditLogRepo) init() {
	r.repository = entCrud.NewRepository[
		ent.OperationAuditLogQuery, ent.OperationAuditLogSelect,
		ent.OperationAuditLogCreate, ent.OperationAuditLogCreateBulk,
		ent.OperationAuditLogUpdate, ent.OperationAuditLogUpdateOne,
		ent.OperationAuditLogDelete,
		predicate.OperationAuditLog, auditV1.OperationAuditLog, ent.OperationAuditLog,
	](r.mapper)

	r.mapper.AppendConverters(copierutil.NewTimeStringConverterPair())
	r.mapper.AppendConverters(copierutil.NewTimeTimestamppbConverterPair())

	r.mapper.AppendConverters(r.actionTypeConverter.NewConverterPair())
	r.mapper.AppendConverters(r.sensitiveLevelConverter.NewConverterPair())
}

func (r *OperationAuditLogRepo) Count(ctx context.Context, whereCond []func(s *sql.Selector)) (int, error) {
	builder := r.entClient.Client().OperationAuditLog.Query()
	if len(whereCond) != 0 {
		builder.Modify(whereCond...)
	}

	count, err := builder.Count(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query count failed: %s", err.Error())
		return 0, adminV1.ErrorInternalServerError("query count failed")
	}

	return count, nil
}

func (r *OperationAuditLogRepo) List(ctx context.Context, req *paginationV1.PagingRequest) (*auditV1.ListOperationAuditLogResponse, error) {
	if req == nil {
		return nil, adminV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().OperationAuditLog.Query()

	scopeSel, err := operatorScopeSelector(ctx)
	if err != nil {
		r.log.Errorf(ctx, "resolve data scope failed: %v", err)
		return nil, err
	}
	if scopeSel != nil {
		builder.Where(predicate.OperationAuditLog(scopeSel))
	}

	ret, err := r.repository.ListWithPaging(ctx, builder, builder.Clone(), req)
	if err != nil {
		return nil, err
	}
	if ret == nil {
		return &auditV1.ListOperationAuditLogResponse{Total: 0, Items: nil}, nil
	}

	return &auditV1.ListOperationAuditLogResponse{
		Total: ret.Total,
		Items: ret.Items,
	}, nil
}

func (r *OperationAuditLogRepo) IsExist(ctx context.Context, id uint32) (bool, error) {
	exist, err := r.entClient.Client().OperationAuditLog.Query().
		Where(operationauditlog.IDEQ(id)).
		Exist(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query exist failed: %s", err.Error())
		return false, adminV1.ErrorInternalServerError("query exist failed")
	}
	return exist, nil
}

func (r *OperationAuditLogRepo) Get(ctx context.Context, req *auditV1.GetOperationAuditLogRequest) (*auditV1.OperationAuditLog, error) {
	if req == nil {
		return nil, adminV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().OperationAuditLog.Query()

	var whereCond []func(s *sql.Selector)
	switch req.QueryBy.(type) {
	default:
	case *auditV1.GetOperationAuditLogRequest_Id:
		whereCond = append(whereCond, operationauditlog.IDEQ(req.GetId()))
	}

	scopeSel, err := operatorScopeSelector(ctx)
	if err != nil {
		r.log.Errorf(ctx, "resolve data scope failed: %v", err)
		return nil, err
	}
	if scopeSel != nil {
		whereCond = append(whereCond, scopeSel)
	}

	dto, err := r.repository.Get(ctx, builder, req.GetViewMask(), whereCond...)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, adminV1.ErrorNotFound("audit log not found")
		}
		r.log.Errorf(ctx, "query audit log failed: %v", err)
		return nil, err
	}

	return dto, err
}

func (r *OperationAuditLogRepo) Create(ctx context.Context, req *auditV1.CreateOperationAuditLogRequest) error {
	if req == nil || req.Data == nil {
		return adminV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().OperationAuditLog.
		Create().
		SetNillableUserID(req.Data.UserId).
		SetNillableUsername(req.Data.Username).
		SetNillableResourceType(req.Data.ResourceType).
		SetNillableResourceID(req.Data.ResourceId).
		SetNillableAction(r.actionTypeConverter.ToEntity(req.Data.Action)).
		SetNillableBeforeData(req.Data.BeforeData).
		SetNillableAfterData(req.Data.AfterData).
		SetNillableSensitiveLevel(r.sensitiveLevelConverter.ToEntity(req.Data.SensitiveLevel)).
		SetNillableRequestID(req.Data.RequestId).
		SetNillableTraceID(req.Data.TraceId).
		SetNillableSuccess(req.Data.Success).
		SetNillableFailureReason(req.Data.FailureReason).
		SetNillableIPAddress(req.Data.IpAddress).
		SetGeoLocation(req.Data.GeoLocation).
		SetNillableLogHash(req.Data.LogHash).
		SetSignature(req.Data.Signature).
		SetCreatedAt(time.Now())

	if err := builder.Exec(ctx); err != nil {
		r.log.Errorf(ctx, "insert operation audit log failed: %s", err.Error())
		return adminV1.ErrorInternalServerError("insert operation audit log failed")
	}

	return nil
}

// AuditDigestStats 审计日报聚合统计。
type AuditDigestStats struct {
	Total      int64              // 昨日总操作数
	Failed     int64              // 失败操作数
	Users      int64              // 涉及用户数
	TopActions []AuditActionCount // 动作分布（全部动作类型，按次数降序）
}

// AuditActionCount 单个动作类型的计数。
type AuditActionCount struct {
	Action string
	Count  int64
}

// DigestStats 聚合 [from, to) 区间的操作审计统计（系统查看器；日报任务无请求上下文）。
func (r *OperationAuditLogRepo) DigestStats(ctx context.Context, from, to time.Time) (*AuditDigestStats, error) {
	sysCtx := viewer.WithSystemContext(ctx)
	client := r.entClient.Client().OperationAuditLog.Query().Where(
		operationauditlog.CreatedAtGTE(from),
		operationauditlog.CreatedAtLT(to),
	)

	stats := &AuditDigestStats{TopActions: make([]AuditActionCount, 0, 8)}

	total, err := client.Clone().Count(sysCtx)
	if err != nil {
		r.log.Errorf(ctx, "audit digest: count total failed: %s", err.Error())
		return nil, auditV1.ErrorInternalServerError("audit digest stats failed")
	}
	stats.Total = int64(total)
	if total == 0 {
		return stats, nil
	}

	failed, err := client.Clone().Where(operationauditlog.SuccessEQ(false)).Count(sysCtx)
	if err != nil {
		r.log.Errorf(ctx, "audit digest: count failed failed: %s", err.Error())
		return nil, auditV1.ErrorInternalServerError("audit digest stats failed")
	}
	stats.Failed = int64(failed)

	// 涉及用户数（去重 user_id）
	var userRows []struct {
		UserID uint32 `sql:"user_id"`
		Cnt    int    `sql:"cnt"`
	}
	if err = client.Clone().
		GroupBy(operationauditlog.FieldUserID).
		Aggregate(ent.As(ent.Count(), "cnt")).
		Scan(sysCtx, &userRows); err != nil {
		r.log.Errorf(ctx, "audit digest: count users failed: %s", err.Error())
		return nil, auditV1.ErrorInternalServerError("audit digest stats failed")
	}
	stats.Users = int64(len(userRows))

	// 动作分布
	var actionRows []struct {
		Action string `sql:"action"`
		Cnt    int    `sql:"cnt"`
	}
	if err = client.Clone().
		GroupBy(operationauditlog.FieldAction).
		Aggregate(ent.As(ent.Count(), "cnt")).
		Scan(sysCtx, &actionRows); err != nil {
		r.log.Errorf(ctx, "audit digest: group actions failed: %s", err.Error())
		return nil, auditV1.ErrorInternalServerError("audit digest stats failed")
	}
	for _, row := range actionRows {
		stats.TopActions = append(stats.TopActions, AuditActionCount{Action: row.Action, Count: int64(row.Cnt)})
	}
	sort.Slice(stats.TopActions, func(i, j int) bool { return stats.TopActions[i].Count > stats.TopActions[j].Count })

	return stats, nil
}
