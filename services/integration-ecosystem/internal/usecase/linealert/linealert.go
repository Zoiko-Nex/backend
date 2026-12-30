// Package linealert queues and sends the customer alerts for port-out and
// SIM-change requests (D08, backend #196). See the domain package for the rules.
package linealert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/domain/invocation"
	dom "zoikonex/integration-ecosystem/internal/domain/linealert"
	"zoikonex/integration-ecosystem/internal/repository/postgres"
	invocationUC "zoikonex/integration-ecosystem/internal/usecase/invocation"
)

// SMSOperation is the carrier operation an alert is sent with: Nexus admin
// SMS, which reaches a suspended line too. It is the only carrier these alerts
// support today (Zoiko Mobile USA and DriverX Mobile on MVNO-C).
const SMSOperation = "nexus_notification_sms"

// QueueInput is one request to alert the customer about.
type QueueInput struct {
	TenantID, BrandID, ConnectorID string
	RequestType                    string
	SourceRef                      string
	Decision                       string
	MSISDN, ICCID                  string
}

// Queue stores an alert to send. A request already queued is not queued twice.
type Queue struct{ repo dom.Repository }

func NewQueue(repo dom.Repository) *Queue { return &Queue{repo: repo} }

// Enqueue queues the alert. An error means the alert is not stored; the caller
// must then not let the request through.
func (q *Queue) Enqueue(ctx context.Context, in QueueInput) error {
	if !dom.ValidType(in.RequestType) {
		return dom.ErrInvalidType
	}
	msisdn, iccid := digits(in.MSISDN), digits(in.ICCID)
	if len(msisdn) == 11 && msisdn[0] == '1' {
		msisdn = msisdn[1:]
	}
	if len(msisdn) < 4 || len(msisdn) > 15 || len(iccid) < 4 || len(iccid) > 22 || strings.TrimSpace(in.SourceRef) == "" {
		return dom.ErrNoLine
	}
	_, err := q.repo.Enqueue(ctx, &dom.Alert{
		TenantID: in.TenantID, BrandID: in.BrandID, ConnectorID: in.ConnectorID, RequestType: in.RequestType,
		SourceRef: in.SourceRef, Decision: in.Decision, MSISDN: msisdn, ICCID: iccid,
		MSISDNLast4: dom.Last4(msisdn), CorrelationID: postgres.GetCorrelationID(ctx),
	})
	return err
}

// AlertPortOut queues the alert for a port-out validation received on a
// callback endpoint (implements callback.PortOutAlerts).
func (q *Queue) AlertPortOut(ctx context.Context, tenantID, connectorID, callbackID, decision, msisdn, iccid string) error {
	return q.Enqueue(ctx, QueueInput{TenantID: tenantID, ConnectorID: connectorID, RequestType: dom.TypePortOut,
		SourceRef: callbackID, Decision: decision, MSISDN: msisdn, ICCID: iccid})
}

// AlertSIMChange queues the alert for a SIM change about to be sent
// (implements invocation.SIMChangeAlerts).
func (q *Queue) AlertSIMChange(ctx context.Context, tenantID, brandID, connectorID, sourceRef, decision, msisdn, iccid string) error {
	return q.Enqueue(ctx, QueueInput{TenantID: tenantID, BrandID: brandID, ConnectorID: connectorID,
		RequestType: dom.TypeSIMChange, SourceRef: sourceRef, Decision: decision, MSISDN: msisdn, ICCID: iccid})
}

func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// IncidentRaiser opens an incident unless the same one is still open.
type IncidentRaiser interface {
	RaiseIncidentOnce(ctx context.Context, tenantID, partnerName, severity, title, description string) (bool, error)
}

// ContactFinder finds the verified email of the customer holding a line
// (customer-account). ErrNoContact when there is none.
type ContactFinder interface {
	AlertEmail(ctx context.Context, tenantID, msisdn string) (string, error)
}

// HoldChecker asks customer-account whether a line has a Safe Connections
// hold, in which case nothing at all is sent about it.
type HoldChecker interface {
	AlertWithheld(ctx context.Context, tenantID, msisdn string) (bool, error)
}

// ErrNoContact: the line's customer has no verified email.
var ErrNoContact = errors.New("the customer has no verified email")

// Mailer sends one email (packages/platform/mailer).
type Mailer interface {
	Send(ctx context.Context, to, subject, htmlBody, textBody string) error
}

// Invoker is the outbound gateway.
type Invoker interface {
	Invoke(ctx context.Context, req invocationUC.Request) (*invocationUC.Result, error)
}

// Sender sends queued alerts.
type Sender struct {
	repo      dom.Repository
	gateway   Invoker
	incidents IncidentRaiser
	logger    *slog.Logger
	now       func() time.Time
	batch     int
	contacts  ContactFinder // nil: no email fallback
	mailer    Mailer        // nil: no email fallback
	holds     HoldChecker   // nil: no Safe Connections check (customer-account not wired)
}

// WithHoldCheck makes every alert ask customer-account first whether the line
// has a Safe Connections hold (directive ZN-PC-004-F).
func (s *Sender) WithHoldCheck(h HoldChecker) *Sender {
	s.holds = h
	return s
}

// WithEmailFallback turns on the email fallback (D08 A3.3): when an SMS alert
// is not delivered, one email goes to the customer's verified address.
func (s *Sender) WithEmailFallback(contacts ContactFinder, mailer Mailer) *Sender {
	s.contacts, s.mailer = contacts, mailer
	return s
}

func NewSender(repo dom.Repository, gateway Invoker, incidents IncidentRaiser, logger *slog.Logger) *Sender {
	return &Sender{repo: repo, gateway: gateway, incidents: incidents, logger: logger, now: time.Now, batch: 20}
}

// Start runs the sender until ctx ends. Alerts are checked every few seconds,
// well inside the 60 s dispatch target.
func (s *Sender) Start(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		s.RunOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// RunOnce finishes abandoned sends, raises overdue alerts and sends what is
// queued.
func (s *Sender) RunOnce(ctx context.Context) {
	now := s.now()
	// A send claimed this long ago without an answer died mid-call.
	abandoned, err := s.repo.Abandoned(ctx, now.Add(-5*time.Minute))
	if err != nil {
		s.logger.ErrorContext(ctx, "line alerts: abandoned sends could not be read", slog.String("error", err.Error()))
	}
	for _, a := range abandoned {
		s.raise(ctx, a, "outcome unknown", "The sender stopped during the carrier call. The SMS may or may not have reached the customer and is not resent. Check with the customer.")
	}
	overdue, err := s.repo.Overdue(ctx, now.Add(-dom.DispatchTarget))
	if err != nil {
		s.logger.ErrorContext(ctx, "line alerts: overdue alerts could not be read", slog.String("error", err.Error()))
	}
	for _, a := range overdue {
		s.raise(ctx, a, "not sent within 60 seconds", "The alert is still queued after the 60 second target. Check the line alert sender and the carrier connector.")
	}
	claimed, err := s.repo.Claim(ctx, s.batch)
	if err != nil {
		s.logger.ErrorContext(ctx, "line alerts: queued alerts could not be claimed", slog.String("error", err.Error()))
		return
	}
	for _, a := range claimed {
		s.send(ctx, a)
	}
}

func (s *Sender) send(ctx context.Context, a dom.Alert) {
	ctx = context.WithValue(ctx, postgres.TenantIDKey, a.TenantID)
	if a.CorrelationID != "" {
		ctx = context.WithValue(ctx, postgres.CorrelationIDKey, a.CorrelationID)
	}
	if s.holds != nil {
		held, err := s.holds.AlertWithheld(ctx, a.TenantID, a.MSISDN)
		if err != nil {
			// Sending could alert an abuser; not sending leaves the customer
			// untold. Send nothing and hand it to a person.
			detail := "Not sent: whether the line has a Safe Connections hold could not be checked (" + err.Error() + ")."
			s.finish(ctx, a, dom.StatusFailed, "", detail)
			s.raise(ctx, a, "failed", detail)
			return
		}
		if held {
			s.finish(ctx, a, dom.StatusWithheld, "", "Withheld: protected case.")
			return
		}
	}
	status, invocationID, detail := s.dispatch(ctx, a)
	// The fallback runs before Finish, which clears the full number.
	fallback := ""
	if status != dom.StatusSent {
		fallback = s.emailFallback(ctx, a)
	}
	s.finish(ctx, a, status, invocationID, detail)
	if status != dom.StatusSent {
		s.raise(ctx, a, strings.ToLower(status), strings.TrimSuffix(detail, ".")+". "+fallback)
	}
}

func (s *Sender) finish(ctx context.Context, a dom.Alert, status, invocationID, detail string) {
	if err := s.repo.Finish(ctx, a.AlertID, status, invocationID, detail, s.now()); err != nil {
		s.logger.ErrorContext(ctx, "line alert could not be finished", slog.String("alert_id", a.AlertID),
			slog.String("status", status), slog.String("error", err.Error()))
	}
}

// emailFallback sends at most one email for an undelivered SMS alert and
// returns a sentence for the incident. The email is sent even when the SMS
// outcome is unknown: a second channel is not a duplicate SMS, and the
// customer must be told.
func (s *Sender) emailFallback(ctx context.Context, a dom.Alert) string {
	notAvailable := func(why string) string {
		if err := s.repo.FinishFallback(ctx, a.AlertID, dom.FallbackNotAvailable, why, s.now()); err != nil {
			s.logger.ErrorContext(ctx, "line alert email fallback not recorded", slog.String("alert_id", a.AlertID), slog.String("error", err.Error()))
		}
		return "No email was sent: " + why + "."
	}
	if s.contacts == nil || s.mailer == nil {
		return notAvailable("the email fallback is not set up (SMTP or customer-account lookup missing)")
	}
	es, err := s.repo.GetEmailSettings(ctx, a.ConnectorID)
	if err != nil {
		return notAvailable("the brand has not set the email text")
	}
	subject, body, err := es.Email(a.RequestType, a.MSISDNLast4)
	if err != nil {
		return notAvailable("the brand has not set the email text")
	}
	email, err := s.contacts.AlertEmail(ctx, a.TenantID, a.MSISDN)
	if errors.Is(err, ErrNoContact) {
		return notAvailable("the customer has no verified email")
	}
	if err != nil {
		return notAvailable("the customer's email could not be looked up")
	}
	claimed, err := s.repo.ClaimFallback(ctx, a.AlertID, s.now())
	if err != nil || !claimed {
		return "No email was sent: the fallback could not be claimed."
	}
	masked := dom.MaskEmail(email)
	status, detail := dom.FallbackSent, "email to "+masked
	if err := s.mailer.Send(ctx, email, subject, textToHTML(body), body); err != nil {
		status, detail = dom.FallbackFailed, "email to "+masked+" failed"
		s.logger.ErrorContext(ctx, "line alert email fallback failed", slog.String("alert_id", a.AlertID), slog.String("error", err.Error()))
	}
	if err := s.repo.FinishFallback(ctx, a.AlertID, status, detail, s.now()); err != nil {
		s.logger.ErrorContext(ctx, "line alert email fallback not recorded", slog.String("alert_id", a.AlertID), slog.String("error", err.Error()))
	}
	if status == dom.FallbackSent {
		return "An email was sent to " + masked + "."
	}
	return "The email to " + masked + " failed."
}

// textToHTML shows the brand's plain text as HTML, escaped, keeping lines.
func textToHTML(text string) string {
	return "<p>" + strings.ReplaceAll(html.EscapeString(text), "\n", "<br>") + "</p>"
}

// dispatch sends one alert once. The gateway call is made with no idempotency
// key, so a replay can never return an earlier alert's result; the gateway
// stamps its own partnerTransactionId.
func (s *Sender) dispatch(ctx context.Context, a dom.Alert) (status, invocationID, detail string) {
	settings, err := s.repo.GetSettings(ctx, a.ConnectorID)
	if err != nil {
		return dom.StatusFailed, "", err.Error()
	}
	msg, err := settings.Message(a.RequestType, a.MSISDNLast4)
	if err != nil {
		return dom.StatusFailed, "", err.Error()
	}
	return SendSMS(ctx, s.gateway, a.ConnectorID, SMS{MSISDN: a.MSISDN, ICCID: a.ICCID,
		Language: settings.Language, Message: msg, ServiceGrade: settings.ServiceGrade})
}

// SMS is one admin SMS, as the carrier takes it.
type SMS struct {
	MSISDN       string `json:"msisdn"`
	ICCID        string `json:"iccid"`
	Language     string `json:"language"`
	Message      string `json:"message"`
	ServiceGrade string `json:"serviceGrade"`
}

// SendSMS sends one admin SMS and says what is known of it.
func SendSMS(ctx context.Context, gateway Invoker, connectorID string, sms SMS) (status, invocationID, detail string) {
	body, err := json.Marshal(sms)
	if err != nil {
		return dom.StatusFailed, "", err.Error()
	}
	res, err := gateway.Invoke(ctx, invocationUC.Request{ConnectorID: connectorID, Operation: SMSOperation, Body: body})
	if res != nil {
		invocationID = res.InvocationID
	}
	switch {
	case res != nil && res.Outcome == invocation.OutcomeSuccess:
		return dom.StatusSent, invocationID, ""
	case res != nil && sentUnknown(res.Outcome):
		return dom.StatusUnknown, invocationID, "the carrier's answer is not known; the SMS is not resent"
	case res != nil:
		return dom.StatusFailed, invocationID, strings.TrimSpace(fmt.Sprintf("carrier refused: %s %s %s",
			res.Outcome, res.ProviderCode, res.ProviderMessage))
	case err != nil:
		// No ledger row: the gateway refused before sending (unknown
		// connector, missing operation, guardrail). Nothing left ZoikoNex.
		return dom.StatusFailed, "", "not sent: " + err.Error()
	default:
		return dom.StatusUnknown, "", "the gateway returned no result"
	}
}

func sentUnknown(outcome string) bool {
	switch outcome {
	case invocation.OutcomeTimeout, invocation.OutcomeTransportError, invocation.OutcomeOutcomeUnknown, invocation.OutcomePending:
		return true
	}
	return false
}

func (s *Sender) raise(ctx context.Context, a dom.Alert, what, detail string) {
	kind := "port-out"
	if a.RequestType == dom.TypeSIMChange {
		kind = "SIM-change"
	}
	title := fmt.Sprintf("Customer %s alert %s (line ending %s)", kind, what, a.MSISDNLast4)
	desc := fmt.Sprintf("Alert %s for a %s request on connector %s: %s The customer must be told about this request (47 CFR 64.2010, 52.37); contact them another way if needed, but first ask a Safe Connections handler whether the line is a protected case. Alerts: GET /v1/line-alerts.",
		a.AlertID, kind, a.ConnectorID, strings.TrimSuffix(detail, ".")+".")
	if s.incidents == nil {
		s.logger.ErrorContext(ctx, "line alert needs attention and no incident store is wired",
			slog.String("alert_id", a.AlertID), slog.String("title", title))
		return
	}
	if _, err := s.incidents.RaiseIncidentOnce(ctx, a.TenantID, "MVNO-C", "P2", title, desc); err != nil {
		s.logger.ErrorContext(ctx, "line alert incident could not be opened", slog.String("alert_id", a.AlertID),
			slog.String("error", err.Error()))
	}
}

// Settings reads and changes a connector's alert settings.
type Settings struct{ repo dom.Repository }

func NewSettings(repo dom.Repository) *Settings { return &Settings{repo: repo} }

func (s *Settings) Get(ctx context.Context, connectorID string) (*dom.Settings, error) {
	st, err := s.repo.GetSettings(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	if st.TenantID != postgres.GetTenantID(ctx) {
		return nil, dom.ErrNoSettings
	}
	return st, nil
}

// Put stores settings for a connector the caller's tenant owns (the caller
// checks ownership before calling).
func (s *Settings) Put(ctx context.Context, st *dom.Settings, actor string) error {
	if err := st.Validate(); err != nil {
		return err
	}
	st.TenantID, st.UpdatedBy = postgres.GetTenantID(ctx), actor
	if st.TenantID == "" {
		return errors.New("no tenant in the request")
	}
	return s.repo.PutSettings(ctx, st)
}

// GetEmail returns a connector's email fallback text.
func (s *Settings) GetEmail(ctx context.Context, connectorID string) (*dom.EmailSettings, error) {
	st, err := s.repo.GetEmailSettings(ctx, connectorID)
	if err != nil {
		return nil, err
	}
	if st.TenantID != postgres.GetTenantID(ctx) {
		return nil, dom.ErrNoEmailSettings
	}
	return st, nil
}

// PutEmail stores a connector's email fallback text (the caller checks
// ownership before calling).
func (s *Settings) PutEmail(ctx context.Context, st *dom.EmailSettings, actor string) error {
	if err := st.Validate(); err != nil {
		return err
	}
	st.TenantID, st.UpdatedBy = postgres.GetTenantID(ctx), actor
	if st.TenantID == "" {
		return errors.New("no tenant in the request")
	}
	return s.repo.PutEmailSettings(ctx, st)
}

// List returns the caller's alerts, newest first.
func (s *Settings) List(ctx context.Context, connectorID string, limit int) ([]dom.Alert, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	return s.repo.List(ctx, postgres.GetTenantID(ctx), connectorID, limit)
}
