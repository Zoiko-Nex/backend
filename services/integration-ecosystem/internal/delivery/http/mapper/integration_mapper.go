package mapper

import (
	"zoikonex/integration-ecosystem/internal/delivery/http/dto"
	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/dlq"
)

func MapToConnectorResponse(c *connector.Connector) dto.ConnectorResponse {
	if c == nil {
		return dto.ConnectorResponse{}
	}
	return dto.ConnectorResponse{
		ConnectorID:         c.ConnectorID,
		ConnectorName:       c.ConnectorName,
		ConnectorType:       c.ConnectorType,
		ProviderName:        c.ProviderName,
		Status:              c.Status,
		BaseURL:             c.BaseURL,
		AuthType:            c.AuthType,
		TenancyMode:         c.TenancyMode,
		ContractingEntity:   c.ContractingEntity,
		CredentialScope:     c.CredentialScope,
		FundsFlowMode:       c.FundsFlowMode,
		MerchantOrPayeeRole: c.MerchantOrPayeeRole,
		RegulatedRole:       c.RegulatedRole,
		DataProcessingRole:  c.DataProcessingRole,
		RevenuePresentation: c.RevenuePresentation,
		ArrangementVersion:  c.ArrangementVersion,
		ScopeType:           c.ScopeType,
		UATMode:             c.UATMode,
		SuspendedFrom:       c.SuspendedFrom,
		APIVersion:          c.APIVersion,
		TimeoutMs:           c.TimeoutMs,
		RateLimitPerMinute:  c.RateLimitPerMinute,
		CertifiedAt:         c.CertifiedAt,
		CertifiedBy:         c.CertifiedBy,
		CreatedAt:           c.CreatedAt,
		UpdatedAt:           c.UpdatedAt,
	}
}

func MapToConnectorList(connectors []connector.Connector) []dto.ConnectorResponse {
	res := make([]dto.ConnectorResponse, len(connectors))
	for i := range connectors {
		res[i] = MapToConnectorResponse(&connectors[i])
	}
	return res
}

func MapToDLQRecordResponse(r *dlq.DLQRecord) dto.DLQRecordResponse {
	if r == nil {
		return dto.DLQRecordResponse{}
	}
	return dto.DLQRecordResponse{
		DLQID:         r.DLQID,
		ConnectorID:   r.ConnectorID,
		EventType:     r.EventType,
		PayloadJSON:   r.PayloadJSON,
		FailureReason: r.FailureReason,
		RetryCount:    r.RetryCount,
		Status:        r.Status,
		CreatedAt:     r.CreatedAt,
		UpdatedAt:     r.UpdatedAt,
	}
}

func MapToDLQRecordList(records []dlq.DLQRecord) []dto.DLQRecordResponse {
	res := make([]dto.DLQRecordResponse, len(records))
	for i := range records {
		res[i] = MapToDLQRecordResponse(&records[i])
	}
	return res
}
