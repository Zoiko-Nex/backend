package recurring

// MonthFigures are a brand's sums of one month (UTC) in one currency. Cancelled
// bills and voided notes are left out.
type MonthFigures struct {
	Month      string `json:"month"` // YYYY-MM
	Currency   string `json:"currency_code"`
	Bills      int64  `json:"bills"`
	Billed     int64  `json:"billed_minor_units"` // tax included
	Tax        int64  `json:"tax_minor_units"`
	Credited   int64  `json:"credited_minor_units"`
	Debited    int64  `json:"debited_minor_units"`
	Paid       int64  `json:"paid_minor_units"`
	PaidBack   int64  `json:"paid_back_minor_units"` // refunds and payments the bank took back
	WrittenOff int64  `json:"written_off_minor_units"`
}

// NowFigures are how a brand stands now in one currency.
type NowFigures struct {
	Currency    string `json:"currency_code"`
	Outstanding int64  `json:"outstanding_minor_units"`
	Overdue     int64  `json:"overdue_minor_units"`
	UnpaidBills int64  `json:"unpaid_bills"`
	Plans       int64  `json:"active_plans"`
	Monthly     int64  `json:"active_plans_minor_units"` // a month, before tax and offers
}

// Figures of a brand.
type Figures struct {
	Months []MonthFigures `json:"months"`
	Now    []NowFigures   `json:"now"`
	// InternalPlans are the group's own running plans. They and their bills are
	// in no other figure.
	InternalPlans int64 `json:"internal_plans"`
}
