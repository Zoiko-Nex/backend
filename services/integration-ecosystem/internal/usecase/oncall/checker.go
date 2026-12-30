package oncall

import (
	"context"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	dom "zoikonex/integration-ecosystem/internal/domain/oncall"
)

const (
	batch = 20
	// stuck: a message still SENDING after this belongs to a replica that
	// stopped. It counts as not delivered, so the next person is told.
	stuck      = 2 * time.Minute
	rotaEvery  = time.Hour
	rotaAhead  = 24 * time.Hour
	pulseEvery = time.Minute
)

// IncidentRaiser opens an incident unless the same one is still open.
type IncidentRaiser interface {
	RaiseIncidentOnce(ctx context.Context, tenantID, partnerName, severity, title, description string) (bool, error)
}

// Pulse tells a monitor outside ZoikoNex that the checker is alive.
type Pulse func(ctx context.Context) error

// Ping calls the outside monitor. The address can hold a secret, so it is not
// repeated in the error.
func Ping(ctx context.Context, client *http.Client, address string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return errors.New("the monitor's address is not valid")
	}
	res, err := client.Do(req)
	if err != nil {
		return errors.New("the monitor did not answer")
	}
	_ = res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("the monitor answered HTTP %d", res.StatusCode)
	}
	return nil
}

// Checker finds incidents nobody has taken and tells the people on duty.
type Checker struct {
	*Service
	incidents IncidentRaiser
	siteURL   string
	pulse     Pulse // nil: nothing outside notices when this server stops
	logger    *slog.Logger
	lastRota  time.Time
	lastPulse time.Time
}

func NewChecker(s *Service, incidents IncidentRaiser, siteURL string, pulse Pulse, logger *slog.Logger) *Checker {
	return &Checker{Service: s, incidents: incidents, siteURL: strings.TrimRight(siteURL, "/"), pulse: pulse, logger: logger}
}

func (c *Checker) Start(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		c.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick runs every part even when one fails, and reports itself alive only when
// none did.
func (c *Checker) Tick(ctx context.Context) {
	healthy := true
	do := func(what string, f func(context.Context) error) {
		if err := f(ctx); err != nil && ctx.Err() == nil {
			healthy = false
			c.logger.ErrorContext(ctx, "on-call: "+what, slog.String("error", err.Error()))
		}
	}
	if c.now().Sub(c.lastRota) >= rotaEvery {
		do("check the rota", c.checkRota)
	}
	do("open pages", func(ctx context.Context) error { _, err := c.repo.OpenPages(ctx); return err })
	do("acknowledge", c.repo.Acknowledge)
	do("find stopped messages", func(ctx context.Context) error { return c.repo.Abandon(ctx, c.now().Add(-stuck)) })
	do("move on after a failure", c.repo.HurryFailed)
	do("tell the next person", c.advance)
	do("send", c.deliver)
	if !healthy {
		return
	}
	do("record the run", c.repo.Beat)
	if c.pulse != nil && healthy && c.now().Sub(c.lastPulse) >= pulseEvery {
		if err := c.pulse(ctx); err != nil {
			c.logger.WarnContext(ctx, "on-call: the outside monitor was not reached", slog.String("error", err.Error()))
			return
		}
		c.lastPulse = c.now()
	}
}

// checkRota opens an incident when nobody is on duty at level 1 at some time
// in the next day.
func (c *Checker) checkRota(ctx context.Context) error {
	tenants, err := c.repo.EnabledTenants(ctx)
	if err != nil {
		return err
	}
	now := c.now()
	for _, t := range tenants {
		shifts, err := c.repo.Shifts(ctx, t, now, now.Add(rotaAhead))
		if err != nil {
			return err
		}
		gaps := dom.Gaps(shifts, now, now.Add(rotaAhead))
		if len(gaps) == 0 {
			continue
		}
		if _, err := c.incidents.RaiseIncidentOnce(ctx, t, "ZoikoNex", "P1", "Nobody is on call",
			fmt.Sprintf("Nobody is on duty at level 1 from %s to %s. Add a shift on the Incidents and On-call screen. Until then an incident goes to level 2, level 3 and then to everybody on the list.",
				gaps[0].From.UTC().Format("2006-01-02 15:04 UTC"), gaps[0].To.UTC().Format("2006-01-02 15:04 UTC"))); err != nil {
			return err
		}
	}
	c.lastRota = now
	return nil
}

func (c *Checker) advance(ctx context.Context) error {
	due, err := c.repo.DuePages(ctx, batch)
	if err != nil {
		return err
	}
	var errs []error
	for _, d := range due {
		errs = append(errs, c.step(ctx, d))
	}
	return errors.Join(errs...)
}

func (c *Checker) step(ctx context.Context, d dom.Due) error {
	set, err := c.repo.Settings(ctx, d.TenantID)
	if err != nil {
		return err
	}
	contacts, err := c.repo.Contacts(ctx, d.TenantID)
	if err != nil {
		return err
	}
	now := c.now()
	shifts, err := c.repo.Shifts(ctx, d.TenantID, now, now.Add(time.Minute))
	if err != nil {
		return err
	}
	working, err := c.working(ctx, d.TenantID)
	if err != nil {
		return err
	}
	step, to := dom.Next(d.Step, shifts, contacts, working, now)
	moved, err := c.repo.Step(ctx, d, step, dom.Wait(step, set.AckMinutes), to, working)
	if err != nil {
		return err
	}
	if moved && len(to) == 0 {
		c.logger.ErrorContext(ctx, "on-call: an incident is open and nobody can be reached",
			slog.String("tenant_id", d.TenantID), slog.String("incident_id", d.IncidentID))
	}
	return nil
}

func (c *Checker) deliver(ctx context.Context) error {
	for {
		out, err := c.repo.Claim(ctx, batch)
		if err != nil || len(out) == 0 {
			return err
		}
		errs := make([]error, len(out))
		var wg sync.WaitGroup
		for i, m := range out {
			wg.Add(1)
			go func() {
				defer wg.Done()
				status, ref, detail := c.send(ctx, m)
				errs[i] = c.repo.Finish(ctx, m.TenantID, m.MessageID, status, ref, detail)
			}()
		}
		wg.Wait()
		if err := errors.Join(errs...); err != nil {
			return err
		}
	}
}

func (c *Checker) send(ctx context.Context, m dom.Outgoing) (status, ref, detail string) {
	if m.Contact.Address(m.Channel) == "" {
		return dom.StatusFailed, "", "this person was removed or changed"
	}
	var err error
	switch {
	case m.Channel == dom.SMS && c.texter != nil:
		if ref, err = c.texter.Send(ctx, m.TenantID, m.Contact.Phone, c.text(m)); err != nil {
			if errors.Is(err, dom.ErrRefused) {
				return dom.StatusFailed, "", err.Error()
			}
			return dom.StatusUnknown, "", "no clear answer from the carrier"
		}
	case m.Channel == dom.Email && c.mailer != nil:
		subject, htmlBody, textBody := c.email(m)
		if err = c.mailer.Send(ctx, m.Contact.Email, subject, htmlBody, textBody); err != nil {
			// The mail server's words can repeat the address, so they are not kept.
			return dom.StatusFailed, "", "the mail server did not take it"
		}
	default:
		return dom.StatusFailed, "", "this deployment cannot send on that channel"
	}
	return dom.StatusSent, ref, ""
}

var trailingID = regexp.MustCompile(` \([0-9a-f-]{36}\)$`)

func (c *Checker) link() string {
	if c.siteURL == "" {
		return "open Incidents in the ZoikoNex console"
	}
	return c.siteURL + "/dashboards?tab=Incidents"
}

func (c *Checker) text(m dom.Outgoing) string {
	title := trailingID.ReplaceAllString(m.Title, "")
	if r := []rune(title); len(r) > 100 {
		title = string(r[:100])
	}
	return fmt.Sprintf("ZoikoNex %s, %s: %s. Take it within %d min: %s", m.Severity, m.Settings.TeamName, title, m.Settings.AckMinutes, c.link())
}

func (c *Checker) email(m dom.Outgoing) (subject, htmlBody, textBody string) {
	subject = fmt.Sprintf("%s incident, %s: %s", m.Severity, m.Settings.TeamName, trailingID.ReplaceAllString(m.Title, ""))
	who := fmt.Sprintf("You are on call at level %d.", m.Step)
	if m.Step > dom.Levels {
		who = "Nobody on duty has taken this, so everybody on the list is told."
	}
	lines := []string{
		m.Title,
		"Open since " + m.OpenedAt.UTC().Format("2006-01-02 15:04 UTC") + ".",
		m.Description,
		fmt.Sprintf("%s Sign in and press Take it within %d minutes, or the next person is told: %s", who, m.Settings.AckMinutes, c.link()),
	}
	if m.RecoveryName != "" {
		lines = append(lines, "Only "+m.RecoveryName+" decides on a rollback or on stopping sales.")
	}
	for _, l := range lines {
		htmlBody += "<p>" + html.EscapeString(l) + "</p>"
	}
	return subject, htmlBody, strings.Join(lines, "\n\n")
}
