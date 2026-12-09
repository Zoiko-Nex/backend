package providercontract

import (
	"context"
	"log/slog"
	"strings"
)

// Site contact resolution for broadband orders (issue #69, stage 3).
//
// A supplier order names a primary site contact by value: given name, family
// name and email address. The canonical OrderSubmitRequest carries only an
// opaque CustomerContactRef, so the values are resolved upstream of the
// adapter, in-process, and handed to it alongside the request.
//
// Nothing here fetches anything. SiteContactResolver is the seam; whoever owns
// contact data implements it, and the gateway refuses an order when none is
// configured. The adapter never calls another service to fill the gap.

// SiteContact is a resolved primary site contact. It is personal data.
//
// It formats, logs and marshals as a redaction marker, so an accidental %v, a
// structured log attribute or a json.Marshal of a struct that embeds it cannot
// write the values anywhere. The adapter reads the fields directly to build the
// supplier body, and that body is the only place they appear.
type SiteContact struct {
	GivenName  string
	FamilyName string
	Email      string
}

const redactedContact = "[site contact redacted]"

// Validate requires every field the supplier needs. None is defaulted: an order
// placed against an invented contact reaches a real engineer with nobody to
// meet.
//
// The messages name the missing field, never a value.
func (c SiteContact) Validate() error {
	if strings.TrimSpace(c.GivenName) == "" {
		return invalid("the resolved site contact has no given name; the order was not sent")
	}
	if strings.TrimSpace(c.FamilyName) == "" {
		return invalid("the resolved site contact has no family name; the order was not sent")
	}
	email := strings.TrimSpace(c.Email)
	if email == "" {
		return invalid("the resolved site contact has no email address; the order was not sent")
	}
	// A shape check, not a deliverability check: one @ with something either
	// side, and no whitespace. Enough to refuse an obvious placeholder.
	at := strings.Index(email, "@")
	if at <= 0 || at != strings.LastIndex(email, "@") || at == len(email)-1 || strings.ContainsAny(email, " \t\r\n") {
		return invalid("the resolved site contact's email address is not a valid address; the order was not sent")
	}
	for _, v := range []string{c.GivenName, c.FamilyName} {
		if strings.ContainsAny(v, "\r\n") {
			return invalid("the resolved site contact has a line break in a name; the order was not sent")
		}
	}
	return nil
}

// String, GoString, LogValue and MarshalJSON all redact.
func (SiteContact) String() string       { return redactedContact }
func (SiteContact) GoString() string     { return redactedContact }
func (SiteContact) LogValue() slog.Value { return slog.StringValue(redactedContact) }
func (SiteContact) MarshalJSON() ([]byte, error) {
	return []byte(`"` + redactedContact + `"`), nil
}

// SiteContactResolver resolves a CustomerContactRef to the contact's values.
//
// Implemented by the integration that owns access to contact data. The tenant
// is the caller's, from ctx; an implementation must resolve within that tenant
// only. It must return the values as held, with nothing substituted: an empty
// field is reported empty, and the order is refused for it.
//
// Errors are reported to the caller as "could not be resolved" without their
// text, so an implementation may not rely on its error reaching the caller,
// and must not put contact values in it.
type SiteContactResolver interface {
	ResolveSiteContact(ctx context.Context, customerContactRef string) (SiteContact, error)
}

// OrderSubmission is what an adapter receives for broadband.order.submit: the
// canonical request plus the contact resolved for it.
//
// It exists only in memory between the gateway and the adapter. The contact is
// never written back onto the request, so the request can still be logged,
// fingerprinted or persisted without it.
type OrderSubmission struct {
	Request *OrderSubmitRequest
	Contact SiteContact
}

// Validate checks both halves.
func (s *OrderSubmission) Validate() error {
	if s == nil || s.Request == nil {
		return invalid("an order submission requires a request")
	}
	if err := s.Request.Validate(); err != nil {
		return err
	}
	return s.Contact.Validate()
}
