// Package monthlymail sends each brand's figures of the last month.
package monthlymail

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"strconv"
	"time"

	"github.com/zoiko/zoikonex/packages/platform/mailer"
	"github.com/zoiko/zoikonex/packages/platform/money"

	dom "zoikonex/reporting-regulatory/internal/domain/monthlymail"
	"zoikonex/reporting-regulatory/internal/domain/outbox"
)

type TxManager interface {
	WithinTransaction(ctx context.Context, fn func(ctx context.Context) error) error
}

// Usecase sends only when Figures and Mail are both set.
type Usecase struct {
	Repo    dom.Repository
	Outbox  outbox.Repository
	Tx      TxManager
	Figures dom.Figures
	Mail    mailer.Sender
	Now     func() time.Time
	Log     *slog.Logger
}

func (u *Usecase) Ready() bool { return u.Figures != nil && u.Mail != nil }

// View is what the console shows.
type View struct {
	// Ready is false while the server has no email or sign-in settings.
	Ready    bool          `json:"ready"`
	Settings *dom.Settings `json:"settings"`
	Mails    []dom.Mail    `json:"mails"`
}

func (u *Usecase) View(ctx context.Context, tenantID, brandID string) (*View, error) {
	s, err := u.Repo.Settings(ctx, tenantID, brandID)
	if err != nil {
		return nil, err
	}
	mails, err := u.Repo.Recent(ctx, tenantID, brandID)
	return &View{Ready: u.Ready(), Settings: s, Mails: append([]dom.Mail{}, mails...)}, err
}

func (u *Usecase) Save(ctx context.Context, s *dom.Settings) error {
	if err := s.Check(); err != nil {
		return err
	}
	return u.Tx.WithinTransaction(u.Repo.Scope(ctx, s.TenantID, s.BrandID), func(ctx context.Context) error {
		if err := u.Repo.SaveSettings(ctx, s); err != nil {
			return err
		}
		return u.emit(ctx, s, "reporting.monthly_mail.settings_changed.v1", map[string]any{"enabled": s.Enabled, "recipient_count": len(s.Recipients), "changed_by": s.UpdatedBy})
	})
}

// emit never names a recipient.
func (u *Usecase) emit(ctx context.Context, s *dom.Settings, event string, payload map[string]any) error {
	payload["tenant_id"], payload["brand_id"] = s.TenantID, s.BrandID
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return u.Outbox.Create(ctx, outbox.OutboxEntry{AggregateType: "MonthlyMail", AggregateID: s.BrandID, EventType: event, Payload: body})
}

// Start looks for due emails at once and then every hour.
func (u *Usecase) Start(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		u.SendDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// SendDue sends what is due. One brand's trouble does not stop another's.
func (u *Usecase) SendDue(ctx context.Context) {
	month := dom.DueMonth(u.Now())
	if month == "" {
		return
	}
	all, err := u.Repo.Enabled(ctx)
	if err != nil {
		u.Log.Error("monthly emails not sent", slog.String("error", err.Error()))
		return
	}
	for i := range all {
		s := &all[i]
		if err := u.send(u.Repo.Scope(ctx, s.TenantID, s.BrandID), s, month); err != nil {
			u.Log.Error("a brand's monthly email is not sent; tried again in an hour", slog.String("alert", "MONTHLY_MAIL_NOT_SENT"),
				slog.String("tenant_id", s.TenantID), slog.String("brand_id", s.BrandID), slog.String("month", month), slog.String("error", err.Error()))
		}
	}
}

func (u *Usecase) send(ctx context.Context, s *dom.Settings, month string) error {
	due, err := u.Repo.Due(ctx, s, month, u.Now())
	if err != nil || len(due) == 0 {
		return err
	}
	m, err := u.Figures.Money(ctx, s.TenantID, s.BrandID, month)
	if err != nil {
		return fmt.Errorf("read the money: %w", err)
	}
	o, err := u.Figures.Orders(ctx, s.TenantID, s.BrandID, month)
	if err != nil {
		return fmt.Errorf("read the orders: %w", err)
	}
	file, err := pack(month, m, o)
	if err != nil {
		return err
	}
	var failed error
	for _, to := range due {
		mine, err := u.Repo.Claim(ctx, s, month, to, u.Now())
		if err != nil {
			return err
		}
		if !mine {
			continue
		}
		status, err := outcome(u.Mail.SendMessage(ctx, message(s, month, to, file)))
		if err != nil {
			failed = errors.Join(failed, err)
		}
		// Recorded even while the service stops, or the month could go twice.
		done := context.WithoutCancel(ctx)
		err = u.Tx.WithinTransaction(done, func(ctx context.Context) error {
			if err := u.Repo.Finish(ctx, s, month, to, status); err != nil {
				return err
			}
			return u.emit(ctx, s, "reporting.monthly_mail.attempted.v1", map[string]any{"month": month, "status": status})
		})
		if err != nil {
			return err
		}
	}
	return failed
}

// outcome keeps the mail server's code only: its text can repeat the address.
func outcome(err error) (string, error) {
	switch {
	case err == nil:
		return dom.Sent, nil
	case errors.Is(err, mailer.ErrRefused):
		return dom.Refused, fmt.Errorf("the mail server refused an address, code %d", mailer.ReplyCode(err))
	case errors.Is(err, mailer.ErrOutcomeUnknown):
		return dom.Unknown, mailer.ErrOutcomeUnknown
	}
	return dom.Failed, fmt.Errorf("the mail server did not take a message, code %d", mailer.ReplyCode(err))
}

func message(s *dom.Settings, month, to string, file []byte) mailer.Message {
	start, _ := time.Parse("2006-01", month)
	name := start.Format("January 2006")
	lines := []string{
		"The figures of " + s.BrandName + " for " + name + " are in the attached file: money and orders, one table each.",
		"They hold totals only, no customer's data. Months are counted in UTC, and the group's own lines are left out.",
		"You get this because an administrator added your address in the ZoikoNex console, under Figures.",
	}
	msg := mailer.Message{To: to, Subject: s.BrandName + ": figures for " + name,
		Attachment: &mailer.Attachment{Name: "figures-" + month + ".zip", ContentType: "application/zip", Body: file}}
	for _, l := range lines {
		msg.Text += l + "\n\n"
		msg.HTML += "<p>" + html.EscapeString(l) + "</p>"
	}
	return msg
}

// pack puts both tables in one file, since a message carries one. A month with
// nothing in it still has its headings.
func pack(month string, m []dom.Money, o []dom.Orders) ([]byte, error) {
	cash := [][]string{{"Month", "Currency", "Bills", "Billed", "Of that, tax", "Credit notes", "Debit notes", "Paid", "Paid back", "Written off"}}
	for _, x := range m {
		row := []string{x.Month, x.Currency, strconv.FormatInt(x.Bills, 10)}
		for _, v := range []int64{x.Billed, x.Tax, x.Credited, x.Debited, x.Paid, x.PaidBack, x.WrittenOff} {
			text, err := plain(v, x.Currency)
			if err != nil {
				return nil, err
			}
			row = append(row, text)
		}
		cash = append(cash, row)
	}
	orders := [][]string{{"Month", "Orders", "New lines"}}
	for _, x := range o {
		orders = append(orders, []string{x.Month, strconv.FormatInt(x.Orders, 10), strconv.FormatInt(x.NewLines, 10)})
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, t := range []struct {
		name string
		rows [][]string
	}{{"money-" + month + ".csv", cash}, {"orders-" + month + ".csv", orders}} {
		w, err := z.Create(t.name)
		if err != nil {
			return nil, err
		}
		if err := csv.NewWriter(w).WriteAll(t.rows); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// plain writes an amount as digits with the currency's own decimals.
func plain(units int64, currency string) (string, error) {
	v, err := money.New(units, currency)
	if err != nil {
		return "", err
	}
	sign := ""
	if units < 0 {
		sign, units = "-", -units
	}
	e := v.Exponent()
	digits := fmt.Sprintf("%0*d", e+1, units)
	if e == 0 {
		return sign + digits, nil
	}
	return sign + digits[:len(digits)-e] + "." + digits[len(digits)-e:], nil
}
