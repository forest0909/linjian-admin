package data

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"entgo.io/ent/dialect/sql"
	"go-wind-admin/third_party/kratos-bootstrap/bootstrap"
	bLogger "go-wind-admin/third_party/kratos-bootstrap/logger"

	paginationV1 "go-wind-admin/third_party/go-crud/api/gen/go/pagination/v1"
	entCrud "go-wind-admin/third_party/go-crud/entgo"

	"go-wind-admin/app/admin/service/internal/data/ent"
	"go-wind-admin/app/admin/service/internal/data/ent/predicate"
	"go-wind-admin/app/admin/service/internal/data/ent/task"

	"go-wind-admin/third_party/go-utils/copierutil"
	"go-wind-admin/third_party/go-utils/fieldmaskutil"
	"go-wind-admin/third_party/go-utils/mapper"

	taskV1 "go-wind-admin/api/gen/go/task/service/v1"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

type TaskRepo struct {
	entClient *entCrud.EntClient[*ent.Client]
	log       *bLogger.Helper

	mapper        *mapper.CopierMapper[taskV1.Task, ent.Task]
	typeConverter *mapper.EnumTypeConverter[taskV1.Task_Type, task.Type]

	repository *entCrud.Repository[
		ent.TaskQuery, ent.TaskSelect,
		ent.TaskCreate, ent.TaskCreateBulk,
		ent.TaskUpdate, ent.TaskUpdateOne,
		ent.TaskDelete,
		predicate.Task,
		taskV1.Task, ent.Task,
	]
}

func NewTaskRepo(ctx *bootstrap.Context, entClient *entCrud.EntClient[*ent.Client]) *TaskRepo {
	repo := &TaskRepo{
		log:           ctx.NewLoggerHelper("task/repo/admin-service"),
		entClient:     entClient,
		mapper:        mapper.NewCopierMapper[taskV1.Task, ent.Task](),
		typeConverter: mapper.NewEnumTypeConverter[taskV1.Task_Type, task.Type](taskV1.Task_Type_name, taskV1.Task_Type_value),
	}

	repo.init()

	return repo
}

func (r *TaskRepo) init() {
	r.repository = entCrud.NewRepository[
		ent.TaskQuery, ent.TaskSelect,
		ent.TaskCreate, ent.TaskCreateBulk,
		ent.TaskUpdate, ent.TaskUpdateOne,
		ent.TaskDelete,
		predicate.Task,
		taskV1.Task, ent.Task,
	](r.mapper)

	r.mapper.AppendConverters(copierutil.NewTimeStringConverterPair())
	r.mapper.AppendConverters(copierutil.NewTimeTimestamppbConverterPair())

	r.mapper.AppendConverters(r.typeConverter.NewConverterPair())
}

func (r *TaskRepo) Count(ctx context.Context, whereCond []func(s *sql.Selector)) (int, error) {
	builder := r.entClient.Client().Task.Query()
	if len(whereCond) != 0 {
		builder.Modify(whereCond...)
	}

	count, err := builder.Count(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query count failed: %s", err.Error())
		return 0, taskV1.ErrorInternalServerError("query count failed")
	}

	return count, nil
}

func (r *TaskRepo) List(ctx context.Context, req *paginationV1.PagingRequest) (*taskV1.ListTaskResponse, error) {
	if req == nil {
		return nil, taskV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().Task.Query()

	ret, err := r.repository.ListWithPaging(ctx, builder, builder.Clone(), req)
	if err != nil {
		return nil, err
	}
	if ret == nil {
		return &taskV1.ListTaskResponse{Total: 0, Items: nil}, nil
	}

	return &taskV1.ListTaskResponse{
		Total: ret.Total,
		Items: ret.Items,
	}, nil
}

func (r *TaskRepo) IsExist(ctx context.Context, id uint32) (bool, error) {
	exist, err := r.entClient.Client().Task.Query().
		Where(task.IDEQ(id)).
		Exist(ctx)
	if err != nil {
		r.log.Errorf(ctx, "query exist failed: %s", err.Error())
		return false, taskV1.ErrorInternalServerError("query exist failed")
	}
	return exist, nil
}

func (r *TaskRepo) Get(ctx context.Context, req *taskV1.GetTaskRequest) (*taskV1.Task, error) {
	if req == nil {
		return nil, taskV1.ErrorBadRequest("invalid parameter")
	}

	builder := r.entClient.Client().Task.Query()

	var whereCond []func(s *sql.Selector)
	switch req.QueryBy.(type) {
	default:
	case *taskV1.GetTaskRequest_Id:
		whereCond = append(whereCond, task.IDEQ(req.GetId()))

	case *taskV1.GetTaskRequest_TypeName:
		whereCond = append(whereCond, task.TypeNameEQ(req.GetTypeName()))
	}

	dto, err := r.repository.Get(ctx, builder, req.GetViewMask(), whereCond...)
	if err != nil {
		return nil, err
	}

	return dto, err
}

func (r *TaskRepo) Create(ctx context.Context, req *taskV1.CreateTaskRequest) (*taskV1.Task, error) {
	if req == nil || req.Data == nil {
		return nil, taskV1.ErrorBadRequest("invalid parameter")
	}

	payload, err := normalizeTaskPayload(req.Data.TaskPayload)
	if err != nil {
		return nil, err
	}

	builder := r.entClient.Client().Task.Create().
		SetNillableType(r.typeConverter.ToEntity(req.Data.Type)).
		SetNillableTypeName(req.Data.TypeName).
		SetNillableTaskPayload(payload).
		SetNillableCronSpec(req.Data.CronSpec).
		SetNillableEnable(req.Data.Enable).
		SetNillableRemark(req.Data.Remark).
		SetNillableCreatedBy(req.Data.CreatedBy).
		SetCreatedAt(time.Now())

	if req.Data.TaskOptions != nil {
		builder.SetTaskOptions(req.Data.TaskOptions)
	}

	if req.Data.Id != nil {
		builder.SetID(req.GetData().GetId())
	}

	t, err := builder.Save(ctx)
	if err != nil {
		// type_name 有唯一约束：重复创建同名任务属于用户可自行纠正的输入错误，
		// 返回 400 而非 500（读库预检查存在并发窗口，以约束冲突为准）。
		if ent.IsConstraintError(err) {
			r.log.Warnf(ctx, "insert task duplicated: %s", err.Error())
			return nil, taskV1.ErrorBadRequest("task type [%s] already exists, please use a different type or update the existing task", req.Data.GetTypeName())
		}
		r.log.Errorf(ctx, "insert task failed: %s", err.Error())
		return nil, taskV1.ErrorInternalServerError("insert task failed")
	}

	return r.mapper.ToDTO(t), nil
}

func (r *TaskRepo) Update(ctx context.Context, req *taskV1.UpdateTaskRequest) (*taskV1.Task, error) {
	if req == nil || req.Data == nil {
		return nil, taskV1.ErrorBadRequest("invalid parameter")
	}
	if req.GetId() == 0 {
		return nil, taskV1.ErrorBadRequest("id is required")
	}

	// 掩码在选分支之前校验：allow_missing 的创建分支不用掩码，否则不存在的字段会被静默忽略。
	if err := entCrud.ValidateUpdateMask(req.Data, req.GetUpdateMask()); err != nil {
		return nil, err
	}

	// 如果不存在则创建
	if req.GetAllowMissing() {
		exist, err := r.IsExist(ctx, req.GetId())
		if err != nil {
			return nil, err
		}
		if !exist {
			createReq := &taskV1.CreateTaskRequest{Data: req.Data}
			createReq.Data.CreatedBy = createReq.Data.UpdatedBy
			createReq.Data.UpdatedBy = nil
			return r.Create(ctx, createReq)
		}
	}

	// 载荷只在掩码包含 task_payload 时才参与校验：先在按掩码过滤后的副本上校验，
	// 被掩码排除的内容（哪怕是非法 JSON）不报错。回调里不能返回错误，所以要在调用前做。
	if err := validateMaskedTaskPayload(req.Data, req.UpdateMask); err != nil {
		return nil, err
	}

	builder := r.entClient.Client().Task.UpdateOneID(req.GetId())
	result, err := r.repository.UpdateOne(ctx, builder, req.Data, req.GetUpdateMask(),
		func(dto *taskV1.Task) {
			builder.
				SetNillableType(r.typeConverter.ToEntity(req.Data.Type)).
				SetNillableTypeName(req.Data.TypeName).
				SetNillableCronSpec(req.Data.CronSpec).
				SetNillableEnable(req.Data.Enable).
				SetNillableRemark(req.Data.Remark).
				SetNillableUpdatedBy(req.Data.UpdatedBy).
				SetUpdatedAt(time.Now())

			// dto 已按掩码过滤：没带载荷（或被掩码排除）时 TaskPayload 是 nil，不动库里的值；
			// 带了空载荷：清成 NULL（页面把已有载荷清空）。校验已在调用前做过。
			if dto.TaskPayload != nil {
				if payload, _ := normalizeTaskPayload(dto.TaskPayload); payload != nil {
					builder.SetTaskPayload(*payload)
				} else {
					builder.ClearTaskPayload()
				}
			}

			if req.Data.TaskOptions != nil {
				builder.SetTaskOptions(req.Data.TaskOptions)
			}
		},
		func(s *sql.Selector) {
			s.Where(sql.EQ(task.FieldID, req.GetId()))
		},
	)

	return result, err
}

func (r *TaskRepo) Delete(ctx context.Context, req *taskV1.DeleteTaskRequest) error {
	if req == nil {
		return taskV1.ErrorBadRequest("invalid parameter")
	}

	if err := r.entClient.Client().Task.DeleteOneID(req.GetId()).Exec(ctx); err != nil {
		if ent.IsNotFound(err) {
			return taskV1.ErrorNotFound("task not found")
		}

		r.log.Errorf(ctx, "delete one data failed: %s", err.Error())

		return taskV1.ErrorInternalServerError("delete failed")
	}

	return nil
}

// normalizeTaskPayload 规整任务载荷：task_payload 是 jsonb 列，空串不是合法 JSON，
// 直接写库会 500。nil 或空白视为没有载荷（返回 nil，存 NULL）；非空但不是合法 JSON 返回 400。
func normalizeTaskPayload(p *string) (*string, error) {
	if p == nil || strings.TrimSpace(*p) == "" {
		return nil, nil
	}
	if !json.Valid([]byte(*p)) {
		return nil, taskV1.ErrorBadRequest("task payload must be valid JSON")
	}
	return p, nil
}

// validateMaskedTaskPayload 在按 updateMask 过滤后的副本上校验载荷，规则同 UpdateOne 里的过滤。
// 掩码排除了载荷时不校验；过滤本身失败（如掩码路径非法）交给 UpdateOne 报错。
func validateMaskedTaskPayload(data *taskV1.Task, mask *fieldmaskpb.FieldMask) error {
	if data == nil || data.TaskPayload == nil {
		return nil
	}
	var filtered proto.Message = proto.Clone(data)
	var maskCopy *fieldmaskpb.FieldMask
	if mask != nil {
		maskCopy = proto.Clone(mask).(*fieldmaskpb.FieldMask)
	}
	if err := fieldmaskutil.FilterByFieldMask(&filtered, maskCopy); err != nil {
		return nil
	}
	_, err := normalizeTaskPayload(filtered.(*taskV1.Task).TaskPayload)
	return err
}
