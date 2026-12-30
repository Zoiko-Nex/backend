package mapper

import (
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/delivery/http/dto"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/domain/billing"
	"github.com/zoiko/zoikonex/services/billing-invoice/internal/repository/postgres"
)

// ToInvoiceResponse maps a domain invoice to a lean DTO.
// ADR-011: all amounts preserved in integer minor units.
// SECURITY: internal decision trails and tech metadata are explicitly excluded.
func ToInvoiceResponse(inv *billing.Invoice) dto.InvoiceResponse {
	res := dto.InvoiceResponse{
		ID:                  inv.InvoiceID,
		InvoiceNumber:       inv.InvoiceNumber,
		Status:              inv.Status,
		AccountID:           inv.AccountID,
		CustomerID:          inv.CustomerID,
		CurrencyCode:        inv.CurrencyCode,
		SubtotalMinorUnits:  inv.SubtotalMinorUnits,
		TaxAmountMinorUnits: inv.TaxAmountMinorUnits,
		TotalMinorUnits:     inv.TotalMinorUnits,
		IssueDate:           inv.IssueDate,
		DueDate:             inv.DueDate,
		IssuedAt:            inv.IssuedAt,
		LanguageCode:        inv.InvoiceLanguageCode,
		PaymentStatus:       inv.PaymentStatus,
		ClosedAt:            inv.ClosedAt,
	}

	if inv.FXRateID != "" {
		res.FXBaseCurrency = &inv.FXBaseCurrency
		res.FXTargetCurrency = &inv.FXTargetCurrency
		res.FXRateValue = &inv.FXRateValue
		res.FXRateTimestamp = inv.FXRateTimestamp
	}

	return res
}

// ToInvoiceLineItemsResponse maps repository line items to lean DTOs.
// Uses pre-allocation to prevent GC pressure and append doublings (ZN-ADR-011).
func ToInvoiceLineItemsResponse(items []*postgres.InvoiceLineItem) []dto.LineItemResponse {
	if items == nil {
		return nil
	}
	res := make([]dto.LineItemResponse, 0, len(items))
	for _, item := range items {
		res = append(res, dto.LineItemResponse{
			ID:                    item.LineItemID,
			ProductID:             item.ProductID,
			Description:           item.LineDescription,
			Quantity:              item.Quantity,
			QuantityUnit:          item.QuantityUnit,
			LineAmountMinorUnits:  item.LineAmountMinorUnits,
			TaxAmountMinorUnits:   item.TaxAmountMinorUnits,
			TotalAmountMinorUnits: item.TotalAmountMinorUnits,
			LineKind:              item.LineKind,
			SubscriptionID:        item.SubscriptionID,
			PeriodStart:           item.PeriodStart,
			PeriodEnd:             item.PeriodEnd,
		})
	}
	return res
}

// ToBillCycleResponse maps a domain bill cycle to a lean DTO.
func ToBillCycleResponse(bc *billing.BillCycle) dto.BillCycleResponse {
	return dto.BillCycleResponse{
		ID:               bc.BillCycleID,
		Status:           bc.Status,
		CycleType:        bc.CycleType,
		JurisdictionCode: bc.JurisdictionCode,
		StartAt:          bc.CycleStartAt,
		EndAt:            bc.CycleEndAt,
	}
}

// ToCorrectionNoteResponse maps credit/debit notes to lean DTOs.
// SECURITY: redlines internal agent IDs and SLAs from public view.
func ToCreditNoteResponse(cn *billing.CreditNote) dto.CorrectionNoteResponse {
	res := dto.CorrectionNoteResponse{
		ID:               cn.CreditNoteID,
		NoteNumber:       cn.CreditNoteNumber,
		InvoiceID:        cn.InvoiceID,
		Status:           cn.Status,
		ReasonCode:       cn.ReasonCode,
		AmountMinorUnits: cn.TotalCreditMinorUnits,
		CurrencyCode:     cn.CurrencyCode,
		IssuedAt:         cn.IssuedAt,
	}
	if cn.ReasonDescription != "" {
		res.ReasonDescription = &cn.ReasonDescription
	}
	return res
}

func ToDebitNoteResponse(dn *billing.DebitNote) dto.CorrectionNoteResponse {
	res := dto.CorrectionNoteResponse{
		ID:               dn.DebitNoteID,
		NoteNumber:       dn.DebitNoteNumber,
		InvoiceID:        dn.InvoiceID,
		Status:           dn.Status,
		ReasonCode:       dn.ReasonCode,
		AmountMinorUnits: dn.TotalDebitMinorUnits,
		CurrencyCode:     dn.CurrencyCode,
		IssuedAt:         dn.IssuedAt,
	}
	if dn.ReasonDescription != "" {
		res.ReasonDescription = &dn.ReasonDescription
	}
	return res
}
