package holders

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"zoikonex/customer-account/internal/domain/record"
)

// maxAccounts is how many of a customer's accounts payments are read for.
const maxAccounts = 10

// Fill reads what the customer has in the other services, all at once. A part
// that cannot be read is named in Missing; the others are still shown.
func (c Client) Fill(ctx context.Context, tenantID, customerID string, accounts []string, withFraud bool, r *record.Record) {
	base := "/v1/customer-records/"
	id := url.PathEscape(customerID)
	page := "?limit=" + strconv.Itoa(record.Shown)
	var mu sync.Mutex
	var wg sync.WaitGroup
	read := func(part string, fn func() error) {
		wg.Go(func() {
			if err := fn(); err != nil {
				mu.Lock()
				defer mu.Unlock()
				r.Missing = append(r.Missing, part)
			}
		})
	}
	read("orders", func() error {
		var out struct {
			Items []record.Order `json:"items"`
		}
		err := c.Orders.Do(ctx, http.MethodGet, tenantID, base+id+"/orders"+page, nil, &out)
		r.Orders = out.Items
		return err
	})
	read("lines", func() error {
		var out struct {
			Items []struct {
				record.Line
				ID    string `json:"id"`
				ICCID string `json:"iccid"`
			} `json:"items"`
		}
		err := c.Orders.Do(ctx, http.MethodGet, tenantID, base+id+"/sims"+page, nil, &out)
		for _, s := range out.Items {
			s.SIMID, s.SIM = s.ID, maskICCID(s.ICCID)
			r.Lines = append(r.Lines, s.Line)
		}
		return err
	})
	read("line changes", func() error {
		var out struct {
			Items []struct {
				record.LineAction
				ICCID    string `json:"iccid"`
				NewICCID string `json:"new_iccid"`
			} `json:"line_actions"`
		}
		err := c.Orders.Do(ctx, http.MethodGet, tenantID, base+id+"/line-actions", nil, &out)
		for _, a := range out.Items {
			a.SIM, a.NewSIM = maskICCID(a.ICCID), maskICCID(a.NewICCID)
			r.LineActions = append(r.LineActions, a.LineAction)
		}
		return err
	})
	read("shipments", func() error {
		list, err := c.shipments(ctx, tenantID, customerID)
		r.Shipments = list
		return err
	})
	read("bills", func() error {
		var out struct {
			Bills []record.Bill `json:"bills"`
			Plans []record.Plan `json:"plans"`
		}
		err := c.Billing.Do(ctx, http.MethodGet, tenantID, base+id, nil, &out)
		r.Bills, r.Plans = out.Bills, out.Plans
		return err
	})
	read("payments", func() error {
		for _, a := range accounts[:min(len(accounts), maxAccounts)] {
			var out struct {
				Data []record.Payment `json:"data"`
			}
			if err := c.Payments.Do(ctx, http.MethodGet, tenantID, base+"payments?page_size="+strconv.Itoa(record.Shown)+"&account_id="+url.QueryEscape(a), nil, &out); err != nil {
				r.Payments = nil
				return err
			}
			r.Payments = append(r.Payments, out.Data...)
		}
		newest(r.Payments, func(p record.Payment) time.Time { return p.CreatedAt })
		return nil
	})
	if withFraud {
		read("fraud", func() error {
			var out struct {
				Cases []record.FraudCase `json:"cases"`
			}
			err := c.Fraud.Do(ctx, http.MethodGet, tenantID, base+id+"/fraud-cases", nil, &out)
			r.Fraud = out.Cases
			return err
		})
	}
	wg.Wait()
	sort.Strings(r.Missing)
}

func newest[T any](list []T, at func(T) time.Time) {
	sort.SliceStable(list, func(i, j int) bool { return at(list[i]).After(at(list[j])) })
}

// maskICCID keeps the last four digits.
func maskICCID(s string) string {
	if len(s) <= 4 {
		return strings.Repeat("*", len(s))
	}
	return "***" + s[len(s)-4:]
}
