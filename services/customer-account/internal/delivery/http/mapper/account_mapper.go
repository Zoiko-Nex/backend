package mapper

import (
	"zoikonex/customer-account/internal/delivery/http/dto"
	"zoikonex/customer-account/internal/domain/account"
	"zoikonex/customer-account/internal/domain/customer"
	"zoikonex/customer-account/internal/domain/party"
)

func MapToPartyResponse(p *party.Party) dto.PartyResponse {
	if p == nil {
		return dto.PartyResponse{}
	}
	return dto.PartyResponse{
		PartyID:   p.PartyID,
		PartyType: p.PartyType,
		PIIToken:  p.PIIToken,
		Status:    p.Status,
		CreatedAt: p.CreatedAt,
		UpdatedAt: p.UpdatedAt,
	}
}

func MapToCustomerResponse(c *customer.Customer) dto.CustomerResponse {
	if c == nil {
		return dto.CustomerResponse{}
	}
	return dto.CustomerResponse{
		ID:              c.CustomerID,
		PartyID:         c.PartyID,
		MaskedName:      c.MaskedName,
		CustomerType:    c.CustomerType,
		Segment:         c.Segment,
		RiskLevel:       c.RiskLevel,
		LifecycleStatus: c.LifecycleStatus,
		KYCStatus:       c.KYCStatus,
		CreatedAt:       c.CreatedAt,
		UpdatedAt:       c.UpdatedAt,
		DeletedAt:       c.DeletedAt,
	}
}

func MapToCustomerList(customers []customer.Customer) []dto.CustomerResponse {
	res := make([]dto.CustomerResponse, len(customers))
	for i := range customers {
		res[i] = MapToCustomerResponse(&customers[i])
	}
	return res
}

func MapToAccountResponse(a *account.Account) dto.AccountResponse {
	if a == nil {
		return dto.AccountResponse{}
	}
	return dto.AccountResponse{
		ID:                      a.AccountID,
		CustomerID:              a.CustomerID,
		AccountNumber:           a.AccountNumber,
		AccountType:             a.AccountType,
		CurrencyCode:            a.CurrencyCode,
		Status:                  a.AccountStatus,
		JurisdictionCode:        a.JurisdictionCode,
		DataResidencyRegion:     a.DataResidencyRegion,
		CreditLimitMinorUnits:   a.CreditLimitMinorUnits,
		CreditLimitCurrencyCode: a.CreditLimitCurrencyCode,
		ParentAccountID:         a.ParentAccountID,
		CreatedAt:               a.CreatedAt,
		UpdatedAt:               a.UpdatedAt,
	}
}

func MapToAccountList(accounts []account.Account) []dto.AccountResponse {
	res := make([]dto.AccountResponse, len(accounts))
	for i := range accounts {
		res[i] = MapToAccountResponse(&accounts[i])
	}
	return res
}
