package service

import (
	"context"

	paginationV1 "go-wind-admin/third_party/go-crud/api/gen/go/pagination/v1"
	"go-wind-admin/third_party/go-utils/aggregator"
	"go-wind-admin/third_party/go-utils/trans"
	"go-wind-admin/third_party/kratos-bootstrap/bootstrap"
	bLogger "go-wind-admin/third_party/kratos-bootstrap/logger"
	"google.golang.org/protobuf/types/known/emptypb"

	"go-wind-admin/app/admin/service/internal/data"

	adminV1 "go-wind-admin/api/gen/go/admin/service/v1"
	identityV1 "go-wind-admin/api/gen/go/identity/service/v1"

	"go-wind-admin/pkg/middleware/auth"
)

type PositionService struct {
	adminV1.PositionServiceHTTPServer

	log *bLogger.Helper

	positionRepo *data.PositionRepo
	orgUnitRepo  *data.OrgUnitRepo
}

func NewPositionService(
	ctx *bootstrap.Context,
	positionRepo *data.PositionRepo,
	orgUnitRepo *data.OrgUnitRepo,
) *PositionService {
	return &PositionService{
		log:          ctx.NewLoggerHelper("position/service/admin-service"),
		positionRepo: positionRepo,
		orgUnitRepo:  orgUnitRepo,
	}
}

func (s *PositionService) extractRelationIDs(
	positions []*identityV1.Position,
	orgUnitSet aggregator.ResourceMap[uint32, *identityV1.OrgUnit],
) {
	for _, p := range positions {
		if p.GetOrgUnitId() > 0 {
			orgUnitSet[p.GetOrgUnitId()] = nil
		}
	}
}

func (s *PositionService) fetchRelationInfo(
	ctx context.Context,
	orgUnitSet aggregator.ResourceMap[uint32, *identityV1.OrgUnit],
) error {
	if len(orgUnitSet) > 0 {
		orgUnitIds := make([]uint32, 0, len(orgUnitSet))
		for id := range orgUnitSet {
			orgUnitIds = append(orgUnitIds, id)
		}

		orgUnits, err := s.orgUnitRepo.ListOrgUnitsByIds(ctx, orgUnitIds)
		if err != nil {
			s.log.Errorf(context.Background(), "query orgUnits err: %v", err)
			return err
		}

		for _, orgUnit := range orgUnits {
			orgUnitSet[orgUnit.GetId()] = orgUnit
		}
	}

	return nil
}

func (s *PositionService) bindRelations(
	positions []*identityV1.Position,
	orgUnitSet aggregator.ResourceMap[uint32, *identityV1.OrgUnit],
) {
	aggregator.Populate(
		positions,
		orgUnitSet,
		func(ou *identityV1.Position) uint32 { return ou.GetOrgUnitId() },
		func(ou *identityV1.Position, org *identityV1.OrgUnit) {
			ou.OrgUnitName = org.Name
		},
	)
}

func (s *PositionService) enrichRelations(ctx context.Context, positions []*identityV1.Position) error {
	var orgUnitSet = make(aggregator.ResourceMap[uint32, *identityV1.OrgUnit])
	s.extractRelationIDs(positions, orgUnitSet)
	if err := s.fetchRelationInfo(ctx, orgUnitSet); err != nil {
		return err
	}
	s.bindRelations(positions, orgUnitSet)
	return nil
}

func (s *PositionService) List(ctx context.Context, req *paginationV1.PagingRequest) (*identityV1.ListPositionResponse, error) {
	resp, err := s.positionRepo.List(data.WithDataScope(ctx), req)
	if err != nil {
		return nil, err
	}

	_ = s.enrichRelations(ctx, resp.Items)

	return resp, nil
}

func (s *PositionService) Count(ctx context.Context, req *paginationV1.PagingRequest) (*identityV1.CountPositionResponse, error) {
	count, err := s.positionRepo.Count(data.WithDataScope(ctx), req)
	if err != nil {
		return nil, err
	}

	return &identityV1.CountPositionResponse{
		Count: uint64(count),
	}, nil
}

func (s *PositionService) Get(ctx context.Context, req *identityV1.GetPositionRequest) (*identityV1.Position, error) {
	resp, err := s.positionRepo.Get(data.WithDataScope(ctx), req)
	if err != nil {
		return nil, err
	}

	fakeItems := []*identityV1.Position{resp}
	_ = s.enrichRelations(ctx, fakeItems)

	return resp, nil
}

func (s *PositionService) Create(ctx context.Context, req *identityV1.CreatePositionRequest) (*emptypb.Empty, error) {
	if req.Data == nil {
		return nil, adminV1.ErrorBadRequest("invalid parameter")
	}

	// 获取操作人信息
	operator, err := auth.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	req.Data.CreatedBy = trans.Ptr(operator.UserId)

	if err = s.positionRepo.Create(ctx, req); err != nil {
		return nil, err
	}

	return &emptypb.Empty{}, nil
}

func (s *PositionService) Update(ctx context.Context, req *identityV1.UpdatePositionRequest) (*emptypb.Empty, error) {
	if req.Data == nil {
		return nil, adminV1.ErrorBadRequest("invalid parameter")
	}

	// 获取操作人信息
	operator, err := auth.FromContext(ctx)
	if err != nil {
		return nil, err
	}

	// 先按调用者的数据范围查目标（顺带校验范围本身：缺 viewer、无档位、NONE 在这里就拒绝，
	// 不管目标存不存在）。范围内存在就更新；越界与不存在同样 404，只有 allow_missing 且目标
	// 确实不存在（未过滤的存在性判断）时才进入仓储创建。
	inScope, err := s.positionInScope(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	if !inScope {
		if !req.GetAllowMissing() {
			return nil, identityV1.ErrorNotFound("position not found")
		}
		exist, eerr := s.positionRepo.IsExist(ctx, req.GetId())
		if eerr != nil {
			s.log.Errorf(ctx, "check position exists failed: %v", eerr)
			return nil, eerr
		}
		if exist {
			return nil, identityV1.ErrorNotFound("position not found")
		}
	}

	req.Data.Id = trans.Ptr(req.GetId())

	req.Data.UpdatedBy = trans.Ptr(operator.UserId)
	if req.UpdateMask != nil {
		req.UpdateMask.Paths = append(req.UpdateMask.Paths, "updated_by")
	}

	if err = s.positionRepo.Update(ctx, req); err != nil {
		return nil, err
	}

	return &emptypb.Empty{}, nil
}

// positionInScope 按调用者数据范围判断岗位是否可见（只查主键是否存在，不做展示回填）。
// 范围本身不合法（缺 viewer、无档位、NONE）时返回 403。
func (s *PositionService) positionInScope(ctx context.Context, id uint32) (bool, error) {
	return s.positionRepo.IsExist(data.WithDataScope(ctx), id)
}

func (s *PositionService) Delete(ctx context.Context, req *identityV1.DeletePositionRequest) (*emptypb.Empty, error) {
	inScope, err := s.positionInScope(ctx, req.GetId())
	if err != nil {
		return nil, err
	}
	if !inScope {
		return nil, identityV1.ErrorNotFound("position not found")
	}
	if err = s.positionRepo.Delete(ctx, req); err != nil {
		return nil, err
	}

	return &emptypb.Empty{}, nil
}
