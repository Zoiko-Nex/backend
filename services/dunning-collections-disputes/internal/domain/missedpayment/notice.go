package missedpayment

import (
	"fmt"
	"time"
)

// Messages the customer gets, named as customer-account names them.
const (
	WarnMessage      = "PAYMENT_WARNING"
	SuspendedMessage = "LINE_SUSPENDED"
	RestoredMessage  = "LINE_RESTORED"
	CancelledMessage = "LINE_CANCELLED"
)

// NoticeMessage is the message for a finished step.
var NoticeMessage = map[string]string{Suspend: SuspendedMessage, Restore: RestoredMessage, Cancel: CancelledMessage}

// NoticePeriod: a step older than this is not told any more. News that late
// would confuse the customer.
const NoticePeriod = 48 * time.Hour

const (
	NoticeAccepted = "ACCEPTED" // the mail server took it; whether it arrived is not known
	NoticeUnasked  = "NOT_ASKED"
	NoAnswer       = "NO_ANSWER"
)

// Notice asks for one message to the customer. Reference makes asking twice
// safe: the same one is never sent twice.
type Notice struct {
	Reference string
	Kind      string
	SuspendOn *time.Time
	CancelOn  *time.Time
}

// NoticeAnswer is how the message stands.
type NoticeAnswer struct {
	MessageID  string
	Status     string
	Reason     string
	AcceptedAt *time.Time
}

// Warning is what is known about the warning before a suspension.
type Warning struct {
	On        *time.Time // the day the customer was warned
	Round     int
	MessageID string
	Status    string
	Reason    string
	By        string // the person who warned the customer another way
	How       string
}

// notice is how long the customer has between the warning and the suspension.
func (s Schedule) notice() int { return s.SuspendDay - s.WarnDay }

// SuspendOn is the first day the line may be suspended. The customer always gets
// the full time after the warning, however late it was.
func (c *Case) SuspendOn(today time.Time) time.Time {
	from := today
	if c.Warning.On != nil {
		from = *c.Warning.On
	}
	on := c.on(c.SuspendDay)
	if late := from.AddDate(0, 0, c.notice()); late.After(on) {
		return late
	}
	return on
}

// WarnDue reports whether the customer must be warned now.
func (c *Case) WarnDue(today time.Time) bool {
	return c.Status == Open && c.PaidAt == nil && c.Warning.On == nil && !today.Before(c.on(c.WarnDay))
}

// ForgetWarning makes an earlier warning no longer count, so the customer is
// warned again with a new date.
func (c *Case) ForgetWarning() {
	if w := c.Warning; w.On != nil || w.MessageID != "" {
		c.Warning = Warning{Round: w.Round + 1}
	}
}

func (c *Case) WarningNotice(today time.Time) Notice {
	on := c.SuspendOn(today)
	return Notice{Reference: fmt.Sprintf("missed_payment:%s:warning:%d", c.ID, c.Warning.Round), Kind: WarnMessage, SuspendOn: &on}
}

func (c *Case) StepNotice(s *Step) Notice {
	n := Notice{Reference: "missed_payment_step:" + s.ID, Kind: NoticeMessage[s.Kind]}
	if s.Kind == Suspend {
		on := c.CancelOn()
		n.CancelOn = &on
	}
	return n
}
