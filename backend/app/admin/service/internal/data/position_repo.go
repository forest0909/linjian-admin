package data

import (
	"context"
	"time"

	"entgo.io/ent/dialect/sql"
	"go-wind-admin/third_party/kratos-bootstrap/bootstrap"
	bLogger "go-wind-admin/third_party/kratos-bootstrap/logger"

	paginationV1 "go-wind-admin/third_party/go-crud/api/gen/go/pagination/v1"
	entCrud "go-wind-admin/third_party/go-crud/entgo"

	"go-wind-admin/third_party/go-utils/copierutil"
	"go-wind-admin/third_party/go-utils/mapper"
	"go-wind-admin/third_party/go-utils/timeutil"

	"go-wind-admin/app/admin/service/internal/data/ent"
	"go-wind-admin/app/admin/service/internal/data/ent/position"
	"go-wind-admin/app/admin/service/internal/data/ent/predicate"

	identityV1 "go-wind-admin/api/gen/go/identity/service/v1"
)

type PositionRepo struct {
	entClient *entCrud.EntClient[*ent.Client]
	log       *bLogger.Helper

	mapper          *mapper.CopierMapper[identityV1.Position, ent.Position]
	statusConverter *mapper.EnumTypeConverter[identityV1.Position_Status, position.Status]
	typeConverter   *mapper.EnumTypeConverter[identityV1.Position_Type, position.Type]

	repository *entCrud.Repository[
		ent.PositionQuery, ent.PositionSelect,
		ent.PositionCreate, ent.PositionCreateBulk,
		ent.PositionUpdate, ent.PositionUpdateOne,
		ent.PositionDelete,
		predicate.Position,
		identityV1.Position, ent.Position,
	]
}

func NewPositionRepo(ctx *bootstrap.Context, entClient *entCrud.EntClient[*ent.Client]) *PositionRepo {
	repo := &PositionRepo{
		log:       ctx.NewLoggerHelper("position/repo/admin-service"),
		entClient: entClient,
		mapper:    mapper.NewCopierMapper[identityV1.Position, ent.Position](),
		statusConverter: mapper.NewEnumTypeConverter[identityV1.Position_Status, position.Status](
			identityV1.Position_Status_name, identityV1.Position_Status_value,
		),
		typeConverter: mapper.NewEnumTypeConverter[identityV1.Position_Type, position.Type](
			identityV1.Position_Type_name, identityV1.Position_Type_value,
		),
	}

	repo.init()

	return repo
}

func (r *PositionRepo) init() {
	r.repository = entCrud.NewRepository[
		ent.PositionQuery, ent.PositionSelect,
		ent.PositionCreate, ent.PositionCreateBulk,
		ent.PositionUpdate, ent.PositionUpdateOne,
		ent.PositionDelete,
		predicate.Position,
		identityV1.Position, ent.Position,
	](r.mapper)

	r.mapper.AppendConverters(copierutil.NewTimeStringConverterPair())
	r.mapper.AppendConverters(copierutil.NewTimeTimestamppbConverterPair())

	r.mapper.AppendConverters(r.statusConverter.NewConverterPair())
	r.mapper.AppendConverters(r.typeConverter.NewConverterPair())
}

// scopedQuery 岗位查询；ctx 用 WithDataScope 标记过时按调用者的数据范围过滤。
func (r *PositionRepo) scopedQuery(ctx context.Context) (*ent.PositionQuery, error) {
	builder := r.entClient.Client().Position.Query()
	scopeSel, err := positionScopeSelector(ctx)
	if err != nil {
		r.log.Errorf(ctx, "resolve data scope failed: %v", err)
		return nil, err
	}
	if scopeSel != nil {
		builder.Where(predicate.Position(scopeSel))
	}
	return builder, nil
}

func (r *PositionRepo) Count(ctx context.Context, req *paginationV1.PagingRequest) (int, error) {
	builder, err := r.scopedQuery(ctx)
	if err != nil {
		return 0, err
	}

	whereSelectors, _, _ := r.repository.BuildListSelectorWithPaging(builder, req)
	if len(whereSelectors) != 0 {
		builder.Modify(whereSelectors...)
	}

	count, err := builder.Count(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query position count failed: %s", err.Error())
		return 0, identityV1.ErrorInternalServerError("query count failed")
	}

	return count, nil
}

func (r *PositionRepo) List(ctx context.Context, req *paginationV1.PagingRequest) (*identityV1.ListPositionResponse, error) {
	if req == nil {
		return nil, identityV1.ErrorBadRequest("invalid parameter")
	}

	builder, err := r.scopedQuery(ctx)
	if err != nil {
		return nil, err
	}

	ret, err := r.repository.ListWithPaging(ctx, builder, builder.Clone(), req)
	if err != nil {
		return nil, err
	}
	if ret == nil {
		return &identityV1.ListPositionResponse{Total: 0, Items: nil}, nil
	}

	r.queryEnumsAndBackfill(ctx, ret.Items)

	return &identityV1.ListPositionResponse{
		Total: ret.Total,
		Items: ret.Items,
	}, nil
}

func (r *PositionRepo) IsExist(ctx context.Context, id uint32) (bool, error) {
	builder, err := r.scopedQuery(ctx)
	if err != nil {
		return false, err
	}
	exist, err := builder.
		Where(position.IDEQ(id)).
		Exist(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query exist failed: %s", err.Error())
		return false, identityV1.ErrorInternalServerError("query exist failed")
	}
	return exist, nil
}

func (r *PositionRepo) Get(ctx context.Context, req *identityV1.GetPositionRequest) (*identityV1.Position, error) {
	if req == nil {
		return nil, identityV1.ErrorBadRequest("invalid parameter")
	}

	builder, err := r.scopedQuery(ctx)
	if err != nil {
		return nil, err
	}

	var whereCond []func(s *sql.Selector)
	switch req.QueryBy.(type) {
	default:
	case *identityV1.GetPositionRequest_Id:
		whereCond = append(whereCond, position.IDEQ(req.GetId()))
	case *identityV1.GetPositionRequest_Name:
		whereCond = append(whereCond, position.NameEQ(req.GetName()))
	case *identityV1.GetPositionRequest_Code:
		whereCond = append(whereCond, position.CodeEQ(req.GetCode()))
	}

	dto, err := r.repository.Get(ctx, builder, req.GetViewMask(), whereCond...)
	if err != nil {
		if ent.IsNotFound(err) {
			return nil, identityV1.ErrorNotFound("position not found")
		}
		return nil, err
	}

	r.queryEnumsAndBackfill(ctx, []*identityV1.Position{dto})

	return dto, err
}

// queryEnumsAndBackfill 查询枚举列并回填 DTO 的 type 字段。
//
// 枚举转换机制注记：mapper 经 EnumTypeConverter.NewConverterPair 注册的
// 是**指针↔指针对**（*ent枚举 → *proto枚举）——实体侧可空指针枚举列
// （Optional+Nillable，如本仓 status）在 copier 的转换查表里精确命中、
// 读路径本就如实流通，无需回填。被丢弃的是**混合形态**：实体侧为值型
// 枚举列（带 Default 且无 Nillable，如本仓 type）而 DTO 侧为可选指针
// 字段——值型源与指针对键失配，copier 转而给 DTO 指针分配零值。故此处
// 只对 type 做二次查询回填（同型问题）。
func (r *PositionRepo) queryEnumsAndBackfill(ctx context.Context, items []*identityV1.Position) {
	if len(items) == 0 {
		return
	}
	builder, err := r.scopedQuery(ctx)
	if err != nil {
		return
	}
	entities, err := builder.
		Select(position.FieldID, position.FieldType).
		All(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query position enum columns failed: %s", err.Error())
		return
	}
	r.backfillEnumsFrom(items, entities)
}

func (r *PositionRepo) backfillEnumsFrom(items []*identityV1.Position, entities []*ent.Position) {
	if len(items) == 0 || len(entities) == 0 {
		return
	}
	types := make(map[uint32]position.Type, len(entities))
	for _, e := range entities {
		if e.Type != "" {
			types[e.ID] = e.Type
		}
	}
	for _, it := range items {
		if t, ok := types[it.GetId()]; ok {
			tv := t
			if p := r.typeConverter.ToDTO(&tv); p != nil {
				it.Type = p
			}
		}
	}
}

// ListPositionByIds 通过多个ID获取职位信息；ctx 用 WithDataScope 标记过时只返回范围内的岗位。
func (r *PositionRepo) ListPositionByIds(ctx context.Context, ids []uint32) ([]*identityV1.Position, error) {
	if len(ids) == 0 {
		return []*identityV1.Position{}, nil
	}

	builder, err := r.scopedQuery(ctx)
	if err != nil {
		return nil, err
	}
	entities, err := builder.
		Where(position.IDIn(ids...)).
		All(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query position by ids failed: %s", err.Error())
		return nil, identityV1.ErrorInternalServerError("query position by ids failed")
	}

	dtos := make([]*identityV1.Position, 0, len(entities))
	for _, entity := range entities {
		dto := r.mapper.ToDTO(entity)
		dtos = append(dtos, dto)
	}

	r.backfillEnumsFrom(dtos, entities)

	return dtos, nil
}

func (r *PositionRepo) Create(ctx context.Context, req *identityV1.CreatePositionRequest) error {
	if req == nil || req.Data == nil {
		return identityV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().Position.Create().
		SetName(req.Data.GetName()).
		SetCode(req.Data.GetCode()).
		SetOrgUnitID(req.Data.GetOrgUnitId()).
		SetReportsToPositionID(req.Data.GetReportsToPositionId()).
		SetNillableSortOrder(req.Data.SortOrder).
		SetNillableStatus(r.statusConverter.ToEntity(req.Data.Status)).
		SetNillableType(r.typeConverter.ToEntity(req.Data.Type)).
		SetNillableJobFamily(req.Data.JobFamily).
		SetNillableJobGrade(req.Data.JobGrade).
		SetNillableLevel(req.Data.Level).
		SetNillableIsKeyPosition(req.Data.IsKeyPosition).
		SetNillableHeadcount(req.Data.Headcount).
		SetNillableDescription(req.Data.Description).
		SetNillableRemark(req.Data.Remark).
		SetNillableStartAt(timeutil.TimestamppbToTime(req.Data.StartAt)).
		SetNillableEndAt(timeutil.TimestamppbToTime(req.Data.EndAt)).
		SetNillableCreatedBy(req.Data.CreatedBy).
		SetCreatedAt(time.Now())

	if req.Data.Id != nil {
		builder.SetID(req.GetData().GetId())
	}

	if err := builder.Exec(ctx); err != nil {
		r.log.Errorf(ctx, "insert position failed: %s", err.Error())
		return identityV1.ErrorInternalServerError("insert data failed")
	}

	return nil
}

func (r *PositionRepo) Update(ctx context.Context, req *identityV1.UpdatePositionRequest) error {
	if req == nil || req.Data == nil {
		return identityV1.ErrorBadRequest("invalid parameter")
	}
	if req.GetId() == 0 {
		return identityV1.ErrorBadRequest("id is required")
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
			createReq := &identityV1.CreatePositionRequest{Data: req.Data}
			createReq.Data.CreatedBy = createReq.Data.UpdatedBy
			createReq.Data.UpdatedBy = nil
			return r.Create(ctx, createReq)
		}
	}

	builder := r.entClient.Client().Position.Update()
	err := r.repository.UpdateX(ctx, builder, req.Data, req.GetUpdateMask(),
		func(dto *identityV1.Position) {
			builder.
				SetNillableName(req.Data.Name).
				SetNillableCode(req.Data.Code).
				SetNillableOrgUnitID(req.Data.OrgUnitId).
				SetNillableReportsToPositionID(req.Data.ReportsToPositionId).
				SetNillableSortOrder(req.Data.SortOrder).
				SetNillableStatus(r.statusConverter.ToEntity(req.Data.Status)).
				SetNillableType(r.typeConverter.ToEntity(req.Data.Type)).
				SetNillableJobFamily(req.Data.JobFamily).
				SetNillableJobGrade(req.Data.JobGrade).
				SetNillableLevel(req.Data.Level).
				SetNillableIsKeyPosition(req.Data.IsKeyPosition).
				SetNillableHeadcount(req.Data.Headcount).
				SetNillableDescription(req.Data.Description).
				SetNillableRemark(req.Data.Remark).
				SetNillableStartAt(timeutil.TimestamppbToTime(req.Data.StartAt)).
				SetNillableEndAt(timeutil.TimestamppbToTime(req.Data.EndAt)).
				SetNillableUpdatedBy(req.Data.UpdatedBy).
				SetUpdatedAt(time.Now())
		},
		func(s *sql.Selector) {
			s.Where(sql.EQ(position.FieldID, req.GetId()))
		},
	)

	return err
}

func (r *PositionRepo) Delete(ctx context.Context, req *identityV1.DeletePositionRequest) error {
	if req == nil {
		return identityV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().Position.Delete()

	var err error
	_, err = r.repository.Delete(ctx, builder, func(s *sql.Selector) {
		s.Where(sql.EQ(position.FieldID, req.GetId()))
	})
	if err != nil {
		r.log.Errorf(ctx, "delete position failed: %s", err.Error())
		return identityV1.ErrorInternalServerError("delete position failed")
	}

	return nil
}
