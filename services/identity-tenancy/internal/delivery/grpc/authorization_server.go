package grpc

import (
	"context"
	"errors"
	"strings"
	"time"

	"zoikonex/identity-tenancy/internal/delivery/grpc/pb"
	"zoikonex/identity-tenancy/internal/domain/authorization"
	authorizationUsecase "zoikonex/identity-tenancy/internal/usecase/authorization"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type authorizationServer struct {
	usecase       authorizationUsecase.AuthorizationUsecase
	policyHMACKey []byte
}

// NewAuthorizationServer creates a new gRPC authorization admin server.
// policyHMACKey is the HMAC-SHA256 secret used to sign access policy fingerprints.
// It must be injected from the service config (POLICY_HMAC_KEY env var); never hardcoded.
func NewAuthorizationServer(usecase authorizationUsecase.AuthorizationUsecase, policyHMACKey []byte) pb.AuthorizationAdminServiceServer {
	return &authorizationServer{usecase: usecase, policyHMACKey: policyHMACKey}
}

type accessEvaluatorServer struct {
	repo authorization.AccessPolicyRepository
}

func NewAccessEvaluatorServer(repo authorization.AccessPolicyRepository) pb.AccessEvaluatorServiceServer {
	return &accessEvaluatorServer{repo: repo}
}

func (s *authorizationServer) CreateRole(ctx context.Context, req *pb.CreateRoleRequest) (*pb.CreateRoleResponse, error) {
	info, err := ExtractContextInfo(ctx)
	if err != nil {
		return nil, err
	}

	roleID := uuid.NewString()
	err = s.usecase.CreateRole(ctx, roleID, info.TenantID, req.Name, req.Description)
	if errors.Is(err, authorization.ErrReservedRoleName) {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if err != nil {
		return nil, err
	}

	return &pb.CreateRoleResponse{
		RoleId:    roleID,
		Name:      req.Name,
		CreatedAt: timestamppb.New(time.Now().UTC()),
	}, nil
}

func (s *authorizationServer) MapAccessPolicy(ctx context.Context, req *pb.MapPolicyRequest) (*pb.MapPolicyResponse, error) {
	info, err := ExtractContextInfo(ctx)
	if err != nil {
		return nil, err
	}

	// This RPC authenticates nothing beyond the x-tenant-id header, so it may
	// not grant anything that reads as admin or platform authority once copied
	// into a token's roles claim. Wildcard and platform grants go through the
	// HTTP API (which checks the caller) or bootstrap, which calls the usecase.
	for _, r := range req.Rules {
		if strings.EqualFold(r.Effect, "allow") && authorization.IsPlatformLevelAction(r.ActionPattern) {
			return nil, status.Errorf(codes.PermissionDenied, "action %q cannot be granted over this API", r.ActionPattern)
		}
	}

	policyID := uuid.NewString()
	var rules []authorization.PolicyRule
	for _, r := range req.Rules {
		rules = append(rules, authorization.PolicyRule{
			Effect:          r.Effect,
			ActionPattern:   r.ActionPattern,
			ResourcePattern: r.ResourcePattern,
			ConditionJSON:   r.ConditionJson,
		})
	}

	err = s.usecase.CreatePolicy(ctx, policyID, info.TenantID, "Policy-"+req.SubjectId, req.SubjectType, req.SubjectId, rules, s.policyHMACKey)
	if err != nil {
		return nil, err
	}

	return &pb.MapPolicyResponse{
		PolicyId:  policyID,
		SubjectId: req.SubjectId,
		Status:    "Active",
		// The policy's HMAC is computed and stored by CreatePolicy but not
		// returned to this layer. Left empty rather than the constant
		// "hmac-sig-placeholder" this used to return.
	}, nil
}

func (s *authorizationServer) AssignUserToGroup(ctx context.Context, req *pb.GroupAssignmentRequest) (*pb.GroupAssignmentResponse, error) {
	info, err := ExtractContextInfo(ctx)
	if err != nil {
		return nil, err
	}
	// The group and user must both belong to the caller's tenant.
	if err := s.usecase.AddGroupMember(ctx, info.TenantID, req.GroupId, req.UserId); err != nil {
		if errors.Is(err, authorization.ErrGroupNotFound) || errors.Is(err, authorization.ErrMemberNotFound) {
			return nil, status.Error(codes.NotFound, err.Error())
		}
		if errors.Is(err, authorization.ErrGroupHumanOnly) {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		return nil, err
	}

	return &pb.GroupAssignmentResponse{
		Success: true,
	}, nil
}

func (s *accessEvaluatorServer) CheckAccess(ctx context.Context, req *pb.CheckAccessRequest) (*pb.CheckAccessResponse, error) {
	info, err := ExtractContextInfo(ctx)
	if err != nil {
		return nil, err
	}

	policies, err := s.repo.GetBySubject(ctx, info.TenantID, req.SubjectType, req.SubjectId)
	if err != nil {
		return nil, err
	}

	// authorization.Evaluate handles wildcard action_pattern/resource_pattern
	// matching and deny-overrides-allow — a strict Effect=="Allow" &&
	// ActionPattern==req.Action check here would silently fail every
	// wildcard grant (e.g. "billing:*" or "*") and never enforce a deny rule,
	// or an over-broad allow rule since resource_pattern was never compared.
	allowed := authorization.Evaluate(policies, req.Action, req.ResourceUrn)

	return &pb.CheckAccessResponse{
		Allowed:      allowed,
		EvaluationId: uuid.NewString(),
	}, nil
}

func (s *accessEvaluatorServer) BatchCheckAccess(ctx context.Context, req *pb.BatchCheckAccessRequest) (*pb.BatchCheckAccessResponse, error) {
	var results []*pb.CheckAccessResponse
	for _, check := range req.Checks {
		res, err := s.CheckAccess(ctx, &pb.CheckAccessRequest{
			SubjectId:   req.SubjectId,
			SubjectType: req.SubjectType,
			Action:      check.Action,
			ResourceUrn: check.ResourceUrn,
			Environment: check.Environment,
		})
		if err != nil {
			return nil, err
		}
		results = append(results, res)
	}

	return &pb.BatchCheckAccessResponse{
		Results: results,
	}, nil
}
