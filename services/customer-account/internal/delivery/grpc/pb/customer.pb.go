package pb

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// ─── Party ────────────────────────────────────────────────────────────────────

// CreatePartyRequest — ZN-ADR-013: raw PII (name/DOB) is NEVER accepted here.
// The caller stores PII in the identity-tenancy PII vault first and passes the
// resulting opaque pii_token. DataResidencyRegion is mandatory (ZN-ADR-007).
type CreatePartyRequest struct {
	TenantId            string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandId             string `protobuf:"bytes,2,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	PartyType           string `protobuf:"bytes,3,opt,name=party_type,json=partyType,proto3" json:"party_type,omitempty"`
	PiiToken            string `protobuf:"bytes,4,opt,name=pii_token,json=piiToken,proto3" json:"pii_token,omitempty"`
	DataResidencyRegion string `protobuf:"bytes,5,opt,name=data_residency_region,json=dataResidencyRegion,proto3" json:"data_residency_region,omitempty"`
	JurisdictionCode    string `protobuf:"bytes,6,opt,name=jurisdiction_code,json=jurisdictionCode,proto3" json:"jurisdiction_code,omitempty"`
}

type CreatePartyResponse struct {
	PartyId   string                 `protobuf:"bytes,1,opt,name=party_id,json=partyId,proto3" json:"party_id,omitempty"`
	Status    string                 `protobuf:"bytes,2,opt,name=status,proto3" json:"status,omitempty"`
	CreatedAt *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
}

type GetPartyRequest struct {
	TenantId string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	PartyId  string `protobuf:"bytes,2,opt,name=party_id,json=partyId,proto3" json:"party_id,omitempty"`
}

// GetPartyResponse — returns only the vault reference, never raw PII.
// To read names/DOB, the caller resolves pii_token against the PII vault.
type GetPartyResponse struct {
	PartyId   string `protobuf:"bytes,1,opt,name=party_id,json=partyId,proto3" json:"party_id,omitempty"`
	TenantId  string `protobuf:"bytes,2,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandId   string `protobuf:"bytes,3,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	PartyType string `protobuf:"bytes,4,opt,name=party_type,json=partyType,proto3" json:"party_type,omitempty"`
	PiiToken  string `protobuf:"bytes,5,opt,name=pii_token,json=piiToken,proto3" json:"pii_token,omitempty"`
	Status    string `protobuf:"bytes,6,opt,name=status,proto3" json:"status,omitempty"`
}

// UpdatePartyRequest — the only mutable reference is the pii_token (when the
// vault re-keys or the subject updates their PII). Raw PII is never passed.
type UpdatePartyRequest struct {
	TenantId string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	PartyId  string `protobuf:"bytes,2,opt,name=party_id,json=partyId,proto3" json:"party_id,omitempty"`
	PiiToken string `protobuf:"bytes,3,opt,name=pii_token,json=piiToken,proto3" json:"pii_token,omitempty"`
}

type UpdatePartyResponse struct {
	PartyId   string                 `protobuf:"bytes,1,opt,name=party_id,json=partyId,proto3" json:"party_id,omitempty"`
	UpdatedAt *timestamppb.Timestamp `protobuf:"bytes,2,opt,name=updated_at,json=updatedAt,proto3" json:"updated_at,omitempty"`
}

type PartyServiceServer interface {
	CreateParty(context.Context, *CreatePartyRequest) (*CreatePartyResponse, error)
	GetParty(context.Context, *GetPartyRequest) (*GetPartyResponse, error)
	UpdateParty(context.Context, *UpdatePartyRequest) (*UpdatePartyResponse, error)
}

type UnimplementedPartyServiceServer struct{}

func (*UnimplementedPartyServiceServer) CreateParty(context.Context, *CreatePartyRequest) (*CreatePartyResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method CreateParty not implemented")
}
func (*UnimplementedPartyServiceServer) GetParty(context.Context, *GetPartyRequest) (*GetPartyResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method GetParty not implemented")
}
func (*UnimplementedPartyServiceServer) UpdateParty(context.Context, *UpdatePartyRequest) (*UpdatePartyResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method UpdateParty not implemented")
}

func RegisterPartyServiceServer(s *grpc.Server, srv PartyServiceServer) {
	s.RegisterService(&_PartyService_serviceDesc, srv)
}

var _PartyService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.customer.v1.PartyService",
	HandlerType: (*PartyServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "CreateParty", Handler: _PartyService_CreateParty_Handler},
		{MethodName: "GetParty", Handler: _PartyService_GetParty_Handler},
		{MethodName: "UpdateParty", Handler: _PartyService_UpdateParty_Handler},
	},
	Streams: []grpc.StreamDesc{},
}

func _PartyService_CreateParty_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(CreatePartyRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(PartyServiceServer).CreateParty(ctx, in)
}
func _PartyService_GetParty_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetPartyRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(PartyServiceServer).GetParty(ctx, in)
}
func _PartyService_UpdateParty_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(UpdatePartyRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(PartyServiceServer).UpdateParty(ctx, in)
}

// ─── Customer ─────────────────────────────────────────────────────────────────

type CreateCustomerRequest struct {
	TenantId     string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandId      string `protobuf:"bytes,2,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	PartyId      string `protobuf:"bytes,3,opt,name=party_id,json=partyId,proto3" json:"party_id,omitempty"`
	CustomerType string `protobuf:"bytes,4,opt,name=customer_type,json=customerType,proto3" json:"customer_type,omitempty"`
	Segment      string `protobuf:"bytes,5,opt,name=segment,proto3" json:"segment,omitempty"`
}

type CreateCustomerResponse struct {
	CustomerId      string                 `protobuf:"bytes,1,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
	LifecycleStatus string                 `protobuf:"bytes,2,opt,name=lifecycle_status,json=lifecycleStatus,proto3" json:"lifecycle_status,omitempty"`
	CreatedAt       *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
}

type GetCustomerRequest struct {
	TenantId   string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	CustomerId string `protobuf:"bytes,2,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
}

type GetCustomerResponse struct {
	CustomerId      string `protobuf:"bytes,1,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
	PartyId         string `protobuf:"bytes,2,opt,name=party_id,json=partyId,proto3" json:"party_id,omitempty"`
	TenantId        string `protobuf:"bytes,3,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	CustomerType    string `protobuf:"bytes,4,opt,name=customer_type,json=customerType,proto3" json:"customer_type,omitempty"`
	LifecycleStatus string `protobuf:"bytes,5,opt,name=lifecycle_status,json=lifecycleStatus,proto3" json:"lifecycle_status,omitempty"`
	KycStatus       string `protobuf:"bytes,6,opt,name=kyc_status,json=kycStatus,proto3" json:"kyc_status,omitempty"`
}

type UpdateCustomerRequest struct {
	TenantId   string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	CustomerId string `protobuf:"bytes,2,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
	Action     string `protobuf:"bytes,3,opt,name=action,proto3" json:"action,omitempty"`
	Reason     string `protobuf:"bytes,4,opt,name=reason,proto3" json:"reason,omitempty"`
}

type UpdateCustomerResponse struct {
	CustomerId      string                 `protobuf:"bytes,1,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
	LifecycleStatus string                 `protobuf:"bytes,2,opt,name=lifecycle_status,json=lifecycleStatus,proto3" json:"lifecycle_status,omitempty"`
	UpdatedAt       *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=updated_at,json=updatedAt,proto3" json:"updated_at,omitempty"`
}

type CustomerServiceServer interface {
	CreateCustomer(context.Context, *CreateCustomerRequest) (*CreateCustomerResponse, error)
	GetCustomer(context.Context, *GetCustomerRequest) (*GetCustomerResponse, error)
	UpdateCustomer(context.Context, *UpdateCustomerRequest) (*UpdateCustomerResponse, error)
}

type UnimplementedCustomerServiceServer struct{}

func (*UnimplementedCustomerServiceServer) CreateCustomer(context.Context, *CreateCustomerRequest) (*CreateCustomerResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method CreateCustomer not implemented")
}
func (*UnimplementedCustomerServiceServer) GetCustomer(context.Context, *GetCustomerRequest) (*GetCustomerResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method GetCustomer not implemented")
}
func (*UnimplementedCustomerServiceServer) UpdateCustomer(context.Context, *UpdateCustomerRequest) (*UpdateCustomerResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method UpdateCustomer not implemented")
}

func RegisterCustomerServiceServer(s *grpc.Server, srv CustomerServiceServer) {
	s.RegisterService(&_CustomerService_serviceDesc, srv)
}

var _CustomerService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.customer.v1.CustomerService",
	HandlerType: (*CustomerServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "CreateCustomer", Handler: _CustomerService_CreateCustomer_Handler},
		{MethodName: "GetCustomer", Handler: _CustomerService_GetCustomer_Handler},
		{MethodName: "UpdateCustomer", Handler: _CustomerService_UpdateCustomer_Handler},
	},
	Streams: []grpc.StreamDesc{},
}

func _CustomerService_CreateCustomer_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(CreateCustomerRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(CustomerServiceServer).CreateCustomer(ctx, in)
}
func _CustomerService_GetCustomer_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetCustomerRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(CustomerServiceServer).GetCustomer(ctx, in)
}
func _CustomerService_UpdateCustomer_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(UpdateCustomerRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(CustomerServiceServer).UpdateCustomer(ctx, in)
}

// ─── Account ──────────────────────────────────────────────────────────────────

type CreateAccountRequest struct {
	TenantId      string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	BrandId       string `protobuf:"bytes,2,opt,name=brand_id,json=brandId,proto3" json:"brand_id,omitempty"`
	CustomerId    string `protobuf:"bytes,3,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
	AccountNumber string `protobuf:"bytes,4,opt,name=account_number,json=accountNumber,proto3" json:"account_number,omitempty"`
	AccountType   string `protobuf:"bytes,5,opt,name=account_type,json=accountType,proto3" json:"account_type,omitempty"`
	CurrencyCode  string `protobuf:"bytes,6,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	// ZN-ADR-011: credit limit in integer minor units (e.g. 100000 = $1000.00),
	// paired with a currency code. NEVER a float.
	CreditLimitMinorUnits   int64  `protobuf:"varint,7,opt,name=credit_limit_minor_units,json=creditLimitMinorUnits,proto3" json:"credit_limit_minor_units,omitempty"`
	CreditLimitCurrencyCode string `protobuf:"bytes,8,opt,name=credit_limit_currency_code,json=creditLimitCurrencyCode,proto3" json:"credit_limit_currency_code,omitempty"`
	ParentAccountId         string `protobuf:"bytes,9,opt,name=parent_account_id,json=parentAccountId,proto3" json:"parent_account_id,omitempty"`
}

type CreateAccountResponse struct {
	AccountId     string                 `protobuf:"bytes,1,opt,name=account_id,json=accountId,proto3" json:"account_id,omitempty"`
	AccountNumber string                 `protobuf:"bytes,2,opt,name=account_number,json=accountNumber,proto3" json:"account_number,omitempty"`
	AccountStatus string                 `protobuf:"bytes,3,opt,name=account_status,json=accountStatus,proto3" json:"account_status,omitempty"`
	CreatedAt     *timestamppb.Timestamp `protobuf:"bytes,4,opt,name=created_at,json=createdAt,proto3" json:"created_at,omitempty"`
}

type GetAccountRequest struct {
	TenantId  string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	AccountId string `protobuf:"bytes,2,opt,name=account_id,json=accountId,proto3" json:"account_id,omitempty"`
}

type GetAccountResponse struct {
	AccountId               string `protobuf:"bytes,1,opt,name=account_id,json=accountId,proto3" json:"account_id,omitempty"`
	CustomerId              string `protobuf:"bytes,2,opt,name=customer_id,json=customerId,proto3" json:"customer_id,omitempty"`
	AccountNumber           string `protobuf:"bytes,3,opt,name=account_number,json=accountNumber,proto3" json:"account_number,omitempty"`
	AccountType             string `protobuf:"bytes,4,opt,name=account_type,json=accountType,proto3" json:"account_type,omitempty"`
	CurrencyCode            string `protobuf:"bytes,5,opt,name=currency_code,json=currencyCode,proto3" json:"currency_code,omitempty"`
	AccountStatus           string `protobuf:"bytes,6,opt,name=account_status,json=accountStatus,proto3" json:"account_status,omitempty"`
	ParentAccountId         string `protobuf:"bytes,7,opt,name=parent_account_id,json=parentAccountId,proto3" json:"parent_account_id,omitempty"`
	CreditLimitMinorUnits   int64  `protobuf:"varint,8,opt,name=credit_limit_minor_units,json=creditLimitMinorUnits,proto3" json:"credit_limit_minor_units,omitempty"`
	CreditLimitCurrencyCode string `protobuf:"bytes,9,opt,name=credit_limit_currency_code,json=creditLimitCurrencyCode,proto3" json:"credit_limit_currency_code,omitempty"`
}

type UpdateAccountRequest struct {
	TenantId  string `protobuf:"bytes,1,opt,name=tenant_id,json=tenantId,proto3" json:"tenant_id,omitempty"`
	AccountId string `protobuf:"bytes,2,opt,name=account_id,json=accountId,proto3" json:"account_id,omitempty"`
	Action    string `protobuf:"bytes,3,opt,name=action,proto3" json:"action,omitempty"`
	Reason    string `protobuf:"bytes,4,opt,name=reason,proto3" json:"reason,omitempty"`
}

type UpdateAccountResponse struct {
	AccountId     string                 `protobuf:"bytes,1,opt,name=account_id,json=accountId,proto3" json:"account_id,omitempty"`
	AccountStatus string                 `protobuf:"bytes,2,opt,name=account_status,json=accountStatus,proto3" json:"account_status,omitempty"`
	UpdatedAt     *timestamppb.Timestamp `protobuf:"bytes,3,opt,name=updated_at,json=updatedAt,proto3" json:"updated_at,omitempty"`
}

type AccountServiceServer interface {
	CreateAccount(context.Context, *CreateAccountRequest) (*CreateAccountResponse, error)
	GetAccount(context.Context, *GetAccountRequest) (*GetAccountResponse, error)
	UpdateAccount(context.Context, *UpdateAccountRequest) (*UpdateAccountResponse, error)
}

type UnimplementedAccountServiceServer struct{}

func (*UnimplementedAccountServiceServer) CreateAccount(context.Context, *CreateAccountRequest) (*CreateAccountResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method CreateAccount not implemented")
}
func (*UnimplementedAccountServiceServer) GetAccount(context.Context, *GetAccountRequest) (*GetAccountResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method GetAccount not implemented")
}
func (*UnimplementedAccountServiceServer) UpdateAccount(context.Context, *UpdateAccountRequest) (*UpdateAccountResponse, error) {
	return nil, grpc.Errorf(grpc.Code(nil), "method UpdateAccount not implemented")
}

func RegisterAccountServiceServer(s *grpc.Server, srv AccountServiceServer) {
	s.RegisterService(&_AccountService_serviceDesc, srv)
}

var _AccountService_serviceDesc = grpc.ServiceDesc{
	ServiceName: "zoikonex.customer.v1.AccountService",
	HandlerType: (*AccountServiceServer)(nil),
	Methods: []grpc.MethodDesc{
		{MethodName: "CreateAccount", Handler: _AccountService_CreateAccount_Handler},
		{MethodName: "GetAccount", Handler: _AccountService_GetAccount_Handler},
		{MethodName: "UpdateAccount", Handler: _AccountService_UpdateAccount_Handler},
	},
	Streams: []grpc.StreamDesc{},
}

func _AccountService_CreateAccount_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(CreateAccountRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(AccountServiceServer).CreateAccount(ctx, in)
}
func _AccountService_GetAccount_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(GetAccountRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(AccountServiceServer).GetAccount(ctx, in)
}
func _AccountService_UpdateAccount_Handler(srv interface{}, ctx context.Context, dec func(interface{}) error, _ grpc.UnaryServerInterceptor) (interface{}, error) {
	in := new(UpdateAccountRequest)
	if err := dec(in); err != nil {
		return nil, err
	}
	return srv.(AccountServiceServer).UpdateAccount(ctx, in)
}
