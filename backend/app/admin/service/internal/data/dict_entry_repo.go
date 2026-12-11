package data

import (
	"context"
	permissionV1 "go-wind-admin/api/gen/go/permission/service/v1"
	"strings"
	"time"

	"entgo.io/ent/dialect/sql"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	"go-wind-admin/third_party/kratos-bootstrap/bootstrap"
	bLogger "go-wind-admin/third_party/kratos-bootstrap/logger"

	paginationV1 "go-wind-admin/third_party/go-crud/api/gen/go/pagination/v1"
	entCrud "go-wind-admin/third_party/go-crud/entgo"

	"go-wind-admin/third_party/go-utils/copierutil"
	"go-wind-admin/third_party/go-utils/mapper"
	"go-wind-admin/third_party/go-utils/stringcase"

	"go-wind-admin/app/admin/service/internal/data/ent"
	"go-wind-admin/app/admin/service/internal/data/ent/dictentry"
	"go-wind-admin/app/admin/service/internal/data/ent/dicttype"
	"go-wind-admin/app/admin/service/internal/data/ent/predicate"

	dictV1 "go-wind-admin/api/gen/go/dict/service/v1"
)

type DictEntryRepo struct {
	entClient *entCrud.EntClient[*ent.Client]
	log       *bLogger.Helper

	mapper *mapper.CopierMapper[dictV1.DictEntry, ent.DictEntry]

	repository *entCrud.Repository[
		ent.DictEntryQuery, ent.DictEntrySelect,
		ent.DictEntryCreate, ent.DictEntryCreateBulk,
		ent.DictEntryUpdate, ent.DictEntryUpdateOne,
		ent.DictEntryDelete,
		predicate.DictEntry,
		dictV1.DictEntry, ent.DictEntry,
	]

	i18n *DictEntryI18nRepo
}

func NewDictEntryRepo(
	ctx *bootstrap.Context,
	entClient *entCrud.EntClient[*ent.Client],
	i18n *DictEntryI18nRepo,
) *DictEntryRepo {
	repo := &DictEntryRepo{
		log:       ctx.NewLoggerHelper("dict-entry/repo/admin-service"),
		entClient: entClient,
		mapper:    mapper.NewCopierMapper[dictV1.DictEntry, ent.DictEntry](),
		i18n:      i18n,
	}

	repo.init()

	return repo
}

func (r *DictEntryRepo) init() {
	r.repository = entCrud.NewRepository[
		ent.DictEntryQuery, ent.DictEntrySelect,
		ent.DictEntryCreate, ent.DictEntryCreateBulk,
		ent.DictEntryUpdate, ent.DictEntryUpdateOne,
		ent.DictEntryDelete,
		predicate.DictEntry,
		dictV1.DictEntry, ent.DictEntry,
	](r.mapper)

	r.mapper.AppendConverters(copierutil.NewTimeStringConverterPair())
	r.mapper.AppendConverters(copierutil.NewTimeTimestamppbConverterPair())
}

func (r *DictEntryRepo) Count(ctx context.Context, whereCond []func(s *sql.Selector)) (int, error) {
	builder := r.entClient.Client().DictEntry.Query()
	if len(whereCond) != 0 {
		builder.Modify(whereCond...)
	}

	count, err := builder.Count(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query count failed: %s", err.Error())
		return 0, dictV1.ErrorInternalServerError("query count failed")
	}

	return count, nil
}

func (r *DictEntryRepo) List(ctx context.Context, req *paginationV1.PagingRequest) (*dictV1.ListDictEntryResponse, error) {
	if req == nil {
		return nil, dictV1.ErrorBadRequest("invalid parameter")
	}

	// 译文一次批量加载：逐条查的话，全量预加载字典（路由初始化在等它）会超时
	builder := r.entClient.Client().DictEntry.Query().WithDictType().WithI18ns()

	whereSelectors, _, err := r.repository.BuildListSelectorWithPaging(builder, req)
	if err != nil {
		r.log.Errorf(ctx, "parse list param error [%s]", err.Error())
		return nil, permissionV1.ErrorBadRequest("invalid query parameter")
	}

	entities, err := builder.All(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query dict entry list failed: %s", err.Error())
		return nil, permissionV1.ErrorInternalServerError("query dict entry list failed")
	}

	dtos := make([]*dictV1.DictEntry, 0, len(entities))
	for _, entity := range entities {
		dto := r.mapper.ToDTO(entity)
		if entity.Edges.DictType != nil {
			dto.TypeId = &entity.Edges.DictType.ID
			r.log.Debugf(ctx, "dict entry entity ID: %v", entity.Edges.DictType.ID)
		}
		dto.I18N = r.i18n.toDTOMap(entity.Edges.I18ns)
		dtos = append(dtos, dto)
	}

	count, err := r.Count(ctx, whereSelectors)
	if err != nil {
		return nil, err
	}

	return &dictV1.ListDictEntryResponse{
		Total: uint64(count),
		Items: dtos,
	}, nil
}

func (r *DictEntryRepo) Get(ctx context.Context, req *dictV1.GetDictEntryRequest) (*dictV1.DictEntry, error) {
	if req == nil {
		return nil, dictV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().DictEntry.Query()

	var whereCond []func(s *sql.Selector)
	switch req.QueryBy.(type) {
	default:
	case *dictV1.GetDictEntryRequest_Id:
		whereCond = append(whereCond, dictentry.IDEQ(req.GetId()))
	case *dictV1.GetDictEntryRequest_Value:
		builder.Where(dictentry.EntryValueEQ(req.GetValue()))
	}

	dto, err := r.repository.Get(ctx, builder, req.GetViewMask(), whereCond...)
	if err != nil {
		return nil, err
	}

	i18ns, err := r.i18n.ListByEntryID(ctx, dto.GetId())
	if err != nil {
		return nil, err
	}
	dto.I18N = i18ns

	return dto, err
}

func (r *DictEntryRepo) IsExist(ctx context.Context, id uint32) (bool, error) {
	exist, err := r.entClient.Client().DictEntry.Query().
		Where(dictentry.IDEQ(id)).
		Exist(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query exist failed: %s", err.Error())
		return false, dictV1.ErrorInternalServerError("query exist failed")
	}
	return exist, nil
}

func (r *DictEntryRepo) Create(ctx context.Context, req *dictV1.CreateDictEntryRequest) (err error) {
	if req == nil || req.Data == nil {
		return dictV1.ErrorBadRequest("invalid parameter")
	}
	if req.Data.EntryValue == nil {
		return dictV1.ErrorBadRequest("entry value is required")
	}
	if err = trimEntryValue(req.Data); err != nil {
		return err
	}

	var tx *ent.Tx
	tx, err = r.entClient.Client().Tx(ctx)
	if err != nil {
		r.log.Errorf(ctx, "start transaction failed: %s", err.Error())
		return dictV1.ErrorInternalServerError("start transaction failed")
	}
	var txCommitted bool
	defer finishEntTx(tx, &txCommitted, func(rollbackErr error) {
		r.log.Errorf(ctx, "transaction rollback failed: %s", rollbackErr.Error())
	})

	builder := tx.DictEntry.Create().
		SetEntryValue(req.Data.GetEntryValue()).
		SetNillableNumericValue(req.Data.NumericValue).
		SetNillableIsEnabled(req.Data.IsEnabled).
		SetNillableSortOrder(req.Data.SortOrder).
		SetNillableCreatedBy(req.Data.CreatedBy).
		SetCreatedAt(time.Now())

	// 此前条件写反（TypeId == nil 时才 Set），正常携带 TypeId 反而不落库。
	if req.Data.TypeId != nil {
		builder.SetDictTypeID(req.Data.GetTypeId())
	}

	if req.Data.Id != nil {
		builder.SetID(req.GetData().GetId())
	}

	if req.Data.TypeId != nil {
		if err = r.checkValueUnique(ctx, tx,
			dictentry.HasDictTypeWith(dicttype.IDEQ(req.Data.GetTypeId())),
			req.Data.GetEntryValue(),
		); err != nil {
			return err
		}
	}

	var entity *ent.DictEntry
	if entity, err = builder.Save(ctx); err != nil {
		if isDictEntryValueConflict(err) {
			r.log.Warnf(ctx, "insert dict entry: %s", err.Error())
			return errDictEntryValueDuplicate()
		}
		r.log.Errorf(ctx, "insert dict entry failed: %s", err.Error())
		return dictV1.ErrorInternalServerError("insert dict entry failed")
	}

	if len(req.Data.I18N) > 0 {
		if err = r.i18n.ReplaceByEntryID(
			ctx,
			tx,
			req.Data.GetCreatedBy(),
			entity.ID,
			req.Data.I18N,
		); err != nil {
			return err
		}
	}

	if commitErr := commitEntTx(tx, &txCommitted); commitErr != nil {
		r.log.Errorf(ctx, "transaction commit failed: %s", commitErr.Error())
		return dictV1.ErrorInternalServerError("transaction commit failed")
	}
	return nil
}

func (r *DictEntryRepo) Update(ctx context.Context, req *dictV1.UpdateDictEntryRequest) (err error) {
	if req == nil || req.Data == nil {
		return dictV1.ErrorBadRequest("invalid parameter")
	}
	if req.GetId() == 0 {
		return dictV1.ErrorBadRequest("id is required")
	}
	// 只在这次会写 entry_value 时修剪和校验（掩码里没有它时，请求体里的值不会写入）。
	if req.Data.EntryValue != nil && maskHasPath(req.GetUpdateMask(), dictentry.FieldEntryValue) {
		if err = trimEntryValue(req.Data); err != nil {
			return err
		}
	}

	// 掩码在选分支之前校验：allow_missing 的创建分支不用掩码，否则不存在的字段会被静默忽略。
	if err := entCrud.ValidateUpdateMask(req.Data, req.GetUpdateMask()); err != nil {
		return err
	}

	// 如果不存在则创建
	if req.GetAllowMissing() {
		var exist bool
		exist, err = r.IsExist(ctx, req.GetId())
		if err != nil {
			return err
		}
		if !exist {
			createReq := &dictV1.CreateDictEntryRequest{Data: req.Data}
			createReq.Data.CreatedBy = createReq.Data.UpdatedBy
			createReq.Data.UpdatedBy = nil
			return r.Create(ctx, createReq)
		}
	}

	var tx *ent.Tx
	tx, err = r.entClient.Client().Tx(ctx)
	if err != nil {
		r.log.Errorf(ctx, "start transaction failed: %s", err.Error())
		return dictV1.ErrorInternalServerError("start transaction failed")
	}
	var txCommitted bool
	defer finishEntTx(tx, &txCommitted, func(rollbackErr error) {
		r.log.Errorf(ctx, "transaction rollback failed: %s", rollbackErr.Error())
	})

	var hasI18n bool
	var i18n map[string]*dictV1.DictEntryI18N
	for n, p := range req.GetUpdateMask().GetPaths() {
		if strings.ToLower(p) == "i18n" {
			hasI18n = true
			req.GetUpdateMask().Paths = append(req.GetUpdateMask().GetPaths()[:n], req.GetUpdateMask().GetPaths()[n+1:]...)
			i18n = req.Data.I18N
			break
		}
	}

	// 只有这次真的会写 entry_value 时才查重：掩码为空时全部字段都写，否则看掩码里有没有它。
	// 字典项的类型在更新里改不了（没有写 type_id 的分支），按它现在的类型查。
	if req.Data.EntryValue != nil && maskHasPath(req.GetUpdateMask(), dictentry.FieldEntryValue) {
		if err = r.checkValueUnique(ctx, tx,
			dictentry.And(
				dictentry.IDNEQ(req.GetId()),
				dictentry.HasDictTypeWith(dicttype.HasEntriesWith(dictentry.IDEQ(req.GetId()))),
			),
			req.Data.GetEntryValue(),
		); err != nil {
			return err
		}
	}

	builder := tx.DictEntry.UpdateOneID(req.GetId())
	dto, err := r.repository.UpdateOne(ctx, builder, req.Data, req.GetUpdateMask(),
		func(dto *dictV1.DictEntry) {
			builder.
				SetNillableEntryValue(req.Data.EntryValue).
				SetNillableNumericValue(req.Data.NumericValue).
				SetNillableIsEnabled(req.Data.IsEnabled).
				SetNillableSortOrder(req.Data.SortOrder).
				SetNillableUpdatedBy(req.Data.UpdatedBy).
				SetUpdatedAt(time.Now())
		},
		func(s *sql.Selector) {
			s.Where(sql.EQ(dictentry.FieldID, req.GetId()))
		},
	)
	if err != nil {
		if isDictEntryValueConflict(err) {
			r.log.Warnf(ctx, "update dict entry: %s", err.Error())
			return errDictEntryValueDuplicate()
		}
		r.log.Errorf(ctx, "update dict entry failed: %s", err.Error())
		return dictV1.ErrorInternalServerError("update dict entry failed")
	}

	if hasI18n && len(i18n) > 0 {
		if err = r.i18n.ReplaceByEntryID(
			ctx,
			tx,
			req.Data.GetUpdatedBy(),
			dto.GetId(),
			i18n,
		); err != nil {
			return err
		}
	}

	if err != nil {
		return err
	}
	if commitErr := commitEntTx(tx, &txCommitted); commitErr != nil {
		r.log.Errorf(ctx, "transaction commit failed: %s", commitErr.Error())
		return dictV1.ErrorInternalServerError("transaction commit failed")
	}
	return nil
}

// dictEntryValueIndex 「同一字典类型下 entry_value 不重复」的唯一索引。
const dictEntryValueIndex = "uix_sys_dict_entries_type_id_entry_value"

func errDictEntryValueDuplicate() error {
	return dictV1.ErrorDictEntryValueDuplicate("dict entry value already exists in this dict type")
}

// isDictEntryValueConflict err 是不是撞了 dictEntryValueIndex。查重之后两个并发请求仍可能同时写进来，
// 后到的那个由数据库拦下。外键等其他约束错误不算。
// PostgreSQL 和 MySQL 的报错带索引名，SQLite 的报错带列名。
func isDictEntryValueConflict(err error) bool {
	if err == nil || !ent.IsConstraintError(err) {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, dictEntryValueIndex) ||
		strings.Contains(msg, dictentry.Table+"."+dictentry.FieldEntryValue)
}

// trimEntryValue 去掉 entry_value 首尾空白，去掉后为空返回 400。首尾空白的值总是录入错误；而且 MySQL 的
// utf8mb4_bin 比较时忽略结尾空格（PAD SPACE），PostgreSQL / SQLite 不忽略，不修剪的话 "MALE" 和 "MALE "
// 在不同数据库上一个算重复、一个不算。查重和写入都用修剪后的值。
func trimEntryValue(data *dictV1.DictEntry) error {
	v := strings.TrimSpace(data.GetEntryValue())
	if v == "" {
		return dictV1.ErrorBadRequest("entry value is empty")
	}
	data.EntryValue = &v
	return nil
}

// checkValueUnique 在 sameType 圈定的字典项（同一类型、排除自己）里找值相同的，找到就返回 409。
func (r *DictEntryRepo) checkValueUnique(ctx context.Context, tx *ent.Tx, sameType predicate.DictEntry, value string) error {
	exist, err := tx.DictEntry.Query().
		Where(sameType, dictentry.EntryValueEQ(value)).
		Exist(ctx)
	if err != nil {
		r.log.Errorf(ctx, "check dict entry value failed: %s", err.Error())
		return dictV1.ErrorInternalServerError("check dict entry value failed")
	}
	if exist {
		return errDictEntryValueDuplicate()
	}
	return nil
}

// maskHasPath 更新掩码会不会写 path：掩码为空表示全部字段都写；路径按 snake_case 比较（和仓储的归一化一致）。
func maskHasPath(mask *fieldmaskpb.FieldMask, path string) bool {
	if len(mask.GetPaths()) == 0 {
		return true
	}
	for _, p := range mask.GetPaths() {
		if stringcase.ToSnakeCase(p) == path {
			return true
		}
	}
	return false
}

func (r *DictEntryRepo) Delete(ctx context.Context, id uint32) error {
	if id == 0 {
		return dictV1.ErrorBadRequest("invalid parameter")
	}

	if err := r.entClient.Client().DictEntry.DeleteOneID(id).Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			return dictV1.ErrorNotFound("dict not found")
		}

		r.log.Errorf(ctx, "delete one data failed: %s", err.Error())

		return dictV1.ErrorInternalServerError("delete failed")
	}

	return nil
}

func (r *DictEntryRepo) BatchDelete(ctx context.Context, ids []uint32) error {
	if len(ids) == 0 {
		return dictV1.ErrorBadRequest("invalid parameter")
	}

	if _, err := r.entClient.Client().DictEntry.Delete().
		Where(dictentry.IDIn(ids...)).
		Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			return dictV1.ErrorNotFound("dict not found")
		}

		r.log.Errorf(ctx, "delete one data failed: %s", err.Error())

		return dictV1.ErrorInternalServerError("delete failed")
	}

	return nil
}

func (r *DictEntryRepo) ListByTypeCode(ctx context.Context, req *dictV1.ListDictEntryByTypeCodeRequest) (*dictV1.ListDictEntryByTypeCodeResponse, error) {
	if req == nil {
		return nil, dictV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().DictEntry.Query().
		WithDictType().
		Where(
			dictentry.HasDictTypeWith(
				dicttype.TypeCodeEQ(req.GetTypeCode()),
			),
			dictentry.IsEnabledEQ(true),
		).
		Order(ent.Asc(dictentry.FieldSortOrder))

	entities, err := builder.All(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query dict entry by type code failed: %s", err.Error())
		return nil, dictV1.ErrorInternalServerError("query dict entry by type code failed")
	}

	// 与通用 List 一致：回填 TypeId（该路径全部行都经 HasDictTypeWith 过滤、
	// 必有父类型边；守卫保持与通用路径同形）。
	var dtos []*dictV1.DictEntry
	for _, entity := range entities {
		dto := r.mapper.ToDTO(entity)
		if entity.Edges.DictType != nil {
			dto.TypeId = &entity.Edges.DictType.ID
		}
		dtos = append(dtos, dto)
	}

	if req.GetLocal() != "" {
		var i18n *dictV1.DictEntryI18N
		for _, item := range dtos {
			i18n, err = r.i18n.GetByEntryIDAndLangCode(ctx, item.GetId(), req.GetLocal())
			if err != nil {
				return nil, err
			}
			item.I18N = map[string]*dictV1.DictEntryI18N{
				req.GetLocal(): i18n,
			}
		}
	} else {
		var i18ns map[string]*dictV1.DictEntryI18N
		for _, item := range dtos {
			i18ns, err = r.i18n.ListByEntryID(ctx, item.GetId())
			if err != nil {
				return nil, err
			}
			item.I18N = i18ns
		}
	}

	return &dictV1.ListDictEntryByTypeCodeResponse{
		Items: dtos,
	}, nil
}
