package mapper

import (
	"zoikonex/order-management-provisioning/internal/delivery/http/dto"
	"zoikonex/order-management-provisioning/internal/domain/order"
	"zoikonex/order-management-provisioning/internal/domain/orderitem"
	"zoikonex/order-management-provisioning/internal/domain/provisioning"
	"zoikonex/order-management-provisioning/internal/domain/sim"
)

// MapToOrderResponse physically redlines TenantID, BrandID, and Saga telemetry (WorkflowID, CausationID).
func MapToOrderResponse(o *order.Order) *dto.OrderResponse {
	if o == nil {
		return nil
	}
	return &dto.OrderResponse{
		ID:               o.OrderID,
		Status:           o.Status,
		OrderType:        o.OrderType,
		CustomerID:       o.CustomerID,
		AccountID:        o.AccountID,
		SubscriberID:     o.SubscriberID,
		CatalogVersionID: o.CatalogVersionID,
		PolicyVersionID:  o.PolicyVersionID,
		JurisdictionCode: o.JurisdictionCode,
		CountryCode:      o.CountryCode,
		CurrencyCode:     o.CurrencyCode,
		FailureReason:    o.FailureReason,
		CreatedAt:        o.CreatedAt,
		UpdatedAt:        o.UpdatedAt,
		Version:          o.Version,
	}
}

// MapToOrderList handles high-volume order listings with O(1) allocation.
func MapToOrderList(orders []*order.Order) []*dto.OrderResponse {
	res := make([]*dto.OrderResponse, len(orders))
	for i := range orders {
		res[i] = MapToOrderResponse(orders[i])
	}
	return res
}

func MapToOrderItemResponse(item *orderitem.OrderItem) *dto.OrderItemResponse {
	if item == nil {
		return nil
	}
	return &dto.OrderItemResponse{
		ID:               item.OrderItemID,
		OrderID:          item.OrderID,
		ProductID:        item.ProductID,
		OfferID:          item.OfferID,
		Quantity:         item.Quantity,
		AmountMinorUnits: item.AmountMinorUnits,
		CurrencyCode:     item.CurrencyCode,
		CreatedAt:        item.CreatedAt,
	}
}

func MapToOrderItemList(items []*orderitem.OrderItem) []*dto.OrderItemResponse {
	res := make([]*dto.OrderItemResponse, len(items))
	for i := range items {
		res[i] = MapToOrderItemResponse(items[i])
	}
	return res
}

func MapToProvisioningResponse(p *provisioning.ProvisioningRecord) *dto.ProvisioningResponse {
	if p == nil {
		return nil
	}
	return &dto.ProvisioningResponse{
		ID:               p.ProvisioningID,
		OrderID:          p.OrderID,
		Status:           p.Status,
		NetworkIdentity:  p.NetworkIdentity,
		ServiceType:      p.ServiceType,
		JurisdictionCode: p.JurisdictionCode,
		CreatedAt:        p.CreatedAt,
		UpdatedAt:        p.UpdatedAt,
	}
}

func MapToSIMResponse(s *sim.SIMRecord) *dto.SIMResponse {
	if s == nil {
		return nil
	}
	return &dto.SIMResponse{
		ID:               s.SIMID,
		ICCID:            s.ICCID,
		EID:              s.EID,
		IMSI:             s.IMSI,
		MSISDN:           s.MSISDN,
		SIMType:          s.SIMType,
		Status:           s.Status,
		JurisdictionCode: s.JurisdictionCode,
		CustomerID:       s.AssignedCustomerID,
		AccountID:        s.AssignedAccountID,
		SubscriberID:     s.AssignedSubscriberID,
		OrderID:          s.OrderID,
		CreatedAt:        s.CreatedAt,
		UpdatedAt:        s.UpdatedAt,
	}
}

func MapToSIMList(sims []*sim.SIMRecord) []*dto.SIMResponse {
	res := make([]*dto.SIMResponse, len(sims))
	for i := range sims {
		res[i] = MapToSIMResponse(sims[i])
	}
	return res
}
