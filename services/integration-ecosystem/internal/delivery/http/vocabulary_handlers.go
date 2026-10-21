package http

import (
	"net/http"

	"zoikonex/integration-ecosystem/internal/domain/connector"
	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/onboarding"
)

// connectorVocabulary is every value the connector and activation APIs accept
// for their enumerated fields. Served from the same lists validation uses, so
// a console can never offer a value the API refuses.
type connectorVocabulary struct {
	ConnectorTypes       []string `json:"connector_types"`
	AuthTypes            []string `json:"auth_types"`
	TenancyModes         []string `json:"tenancy_modes"`
	CredentialScopes     []string `json:"credential_scopes"`
	RevenuePresentations []string `json:"revenue_presentations"`
	MerchantOrPayeeRoles []string `json:"merchant_or_payee_roles"`
	DataProcessingRoles  []string `json:"data_processing_roles"`
	UATModes             []string `json:"uat_modes"`
	ApprovalRoles        []string `json:"approval_roles"`
	Environments         []string `json:"environments"`
	// SubscriberIdentifierTypes are what a UAT test subscriber is registered by.
	SubscriberIdentifierTypes []string `json:"subscriber_identifier_types"`
}

func currentVocabulary() connectorVocabulary {
	return connectorVocabulary{
		ConnectorTypes:            connector.ConnectorTypes(),
		AuthTypes:                 connector.AuthTypes(),
		TenancyModes:              connector.TenancyModes(),
		CredentialScopes:          connector.CredentialScopes(),
		RevenuePresentations:      connector.RevenuePresentations(),
		MerchantOrPayeeRoles:      connector.MerchantOrPayeeRoles(),
		DataProcessingRoles:       connector.DataProcessingRoles(),
		UATModes:                  guardrail.UATModes(),
		ApprovalRoles:             onboarding.ApprovalRoles(),
		Environments:              onboarding.Environments(),
		SubscriberIdentifierTypes: guardrail.IdentifierTypes(),
	}
}

// GetConnectorVocabulary godoc
// GET /v1/connector-vocabulary
func (h *HTTPHandler) GetConnectorVocabulary(w http.ResponseWriter, _ *http.Request) {
	respond(w, http.StatusOK, currentVocabulary())
}
