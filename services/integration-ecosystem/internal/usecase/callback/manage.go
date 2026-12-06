package callback

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	domcb "zoikonex/integration-ecosystem/internal/domain/callback"
	"zoikonex/integration-ecosystem/internal/domain/outbox"
)

// CreatedEndpoint is an endpoint with its secret, returned once at creation.
type CreatedEndpoint struct {
	Endpoint *domcb.Endpoint
	// Token is the URL secret. It is not stored and cannot be retrieved again;
	// losing it means creating a new endpoint, which retires this one.
	Token string
}

// CreateEndpoint creates a connector's callback endpoint, or with rotate
// replaces the active one. A rotation keeps every setting the patch does not
// change: rotating the secret must not also empty the allowlist.
func (u *Usecase) CreateEndpoint(ctx context.Context, connectorID, actor string, patch domcb.SettingsPatch, rotate bool) (*CreatedEndpoint, error) {
	base := domcb.DefaultSettings()
	if rotate {
		current, err := u.repo.ActiveEndpoint(ctx, connectorID)
		switch {
		case err == nil:
			base = current.Settings()
		case !errors.Is(err, domcb.ErrEndpointNotFound):
			return nil, err
		}
	}
	s := patch.Apply(base)
	if err := s.Validate(u.parser.ValidPortOutCode); err != nil {
		return nil, err
	}
	token, hash, err := domcb.NewToken()
	if err != nil {
		return nil, err
	}
	var ep *domcb.Endpoint
	err = u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		if ep, err = u.repo.CreateEndpoint(ctx, connectorID, actor, hash, s, rotate); err != nil {
			return err
		}
		return u.emitEndpoint(ctx, ep, "ConnectorCallbackEndpointCreated", actor)
	})
	if err != nil {
		return nil, err
	}
	return &CreatedEndpoint{Endpoint: ep, Token: token}, nil
}

// UpdateEndpoint changes the endpoint's settings; fields the patch leaves nil
// keep their value.
func (u *Usecase) UpdateEndpoint(ctx context.Context, connectorID, endpointID, actor string, patch domcb.SettingsPatch) (*domcb.Endpoint, error) {
	var ep *domcb.Endpoint
	err := u.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		current, err := u.repo.ActiveEndpoint(ctx, connectorID)
		if err != nil {
			return err
		}
		if current.CallbackEndpointID != endpointID {
			return domcb.ErrEndpointNotFound
		}
		s := patch.Apply(current.Settings())
		if err := s.Validate(u.parser.ValidPortOutCode); err != nil {
			return err
		}
		if ep, err = u.repo.UpdateEndpoint(ctx, connectorID, endpointID, actor, s); err != nil {
			return err
		}
		return u.emitEndpoint(ctx, ep, "ConnectorCallbackEndpointUpdated", actor)
	})
	return ep, err
}

func (u *Usecase) ActiveEndpoint(ctx context.Context, connectorID string) (*domcb.Endpoint, error) {
	return u.repo.ActiveEndpoint(ctx, connectorID)
}

func (u *Usecase) ListReceived(ctx context.Context, connectorID string, limit int) ([]domcb.Received, error) {
	return u.repo.ListReceived(ctx, connectorID, limit)
}

// ListRefusals lists the source addresses refused at the connector's
// endpoints despite presenting the secret.
func (u *Usecase) ListRefusals(ctx context.Context, connectorID string) ([]domcb.Refusal, error) {
	return u.repo.ListRefusals(ctx, connectorID)
}

func (u *Usecase) emitEndpoint(ctx context.Context, ep *domcb.Endpoint, eventType, actor string) error {
	payload, err := json.Marshal(map[string]any{
		"callback_endpoint_id":      ep.CallbackEndpointID,
		"connector_id":              ep.ConnectorID,
		"allowed_source_cidrs":      ep.AllowedSourceCIDRs,
		"enforce_source_allowlist":  ep.EnforceSourceAllowlist,
		"port_out_unavailable_code": ep.PortOutUnavailableCode,
		"redelivery_window_seconds": int(ep.RedeliveryWindow / time.Second),
		"actor":                     actor,
	})
	if err != nil {
		return err
	}
	return u.outbox.Create(ctx, &outbox.Outbox{
		AggregateType: "Connector", AggregateID: ep.ConnectorID,
		EventType: eventType, PayloadJSON: string(payload), Status: "PENDING",
	})
}

// HasPortOutValidator reports whether port-out validations can be decided, or
// only answered with the fallback.
func (u *Usecase) HasPortOutValidator() bool { return u.validator != nil }
