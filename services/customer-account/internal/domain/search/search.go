// Package search holds the rules for finding a customer (closure item 11).
package search

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	"zoikonex/customer-account/internal/domain/customer"
)

var (
	ErrInvalid = errors.New("invalid search")
	ErrTooMany = errors.New("too many searches: wait a minute")
)

const (
	ByName     = "NAME"
	ByEmail    = "EMAIL"
	ByPhone    = "PHONE"
	ByAccount  = "ACCOUNT"  // its number or id
	ByCustomer = "CUSTOMER" // its id
	BySIM      = "SIM"      // the ICCID
	ByOrder    = "ORDER"    // its id or the website's reference
	ByBill     = "BILL"     // the invoice number

	// Limit is the most customers one search shows.
	Limit = 20
	// PerMinute is how often one person may search, so the search cannot be used
	// to copy out the customer list.
	PerMinute = 30
)

// Query is one search.
type Query struct {
	By    string `json:"by"`
	Value string `json:"value"`
}

// VaultField is the vault's name for what is searched, "" when the vault is not needed.
func (q Query) VaultField() string {
	return map[string]string{ByName: "name", ByEmail: "email", ByPhone: "phone"}[q.By]
}

// Clean checks the query. Its messages never repeat the value.
func (q Query) Clean() (Query, error) {
	q.Value = strings.TrimSpace(q.Value)
	count := func(is func(rune) bool) (n int) {
		for _, r := range q.Value {
			if is(r) {
				n++
			}
		}
		return n
	}
	bad := ""
	switch n := count(unicode.IsDigit); {
	case !slices.Contains([]string{ByName, ByEmail, ByPhone, ByAccount, ByCustomer, BySIM, ByOrder, ByBill}, q.By):
		bad = "by must be NAME, EMAIL, PHONE, ACCOUNT, CUSTOMER, SIM, ORDER or BILL"
	case q.Value == "":
		bad = "nothing to search for"
	case len(q.Value) > 254:
		bad = "it is too long"
	case q.By == ByName && count(unicode.IsLetter) < 2:
		bad = "write at least one whole name"
	case q.By == ByEmail && !strings.Contains(q.Value, "@"):
		bad = "write the whole email address"
	case q.By == ByPhone && (n < 7 || n > 15):
		bad = "write the whole phone number"
	case q.By == BySIM && (n < 18 || n > 22):
		bad = "write the whole SIM number, 18 to 22 digits"
	}
	if bad != "" {
		return q, fmt.Errorf("%w: %s", ErrInvalid, bad)
	}
	return q, nil
}

// Digits keeps the digits of a number as typed.
func Digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
}

// Repository finds customers that are not erased, newest first, Limit+1 at most.
type Repository interface {
	// ByTokens finds those whose name or current contact has one of the vault tokens.
	ByTokens(ctx context.Context, tenantID string, tokens []string) ([]customer.Customer, error)
	// HoldersOfLine answers the ids of customers whose protected line this is.
	HoldersOfLine(ctx context.Context, tenantID, number string) ([]string, error)
	ByAccount(ctx context.Context, tenantID, numberOrID string) ([]customer.Customer, error)
	ByIDs(ctx context.Context, tenantID string, ids []string) ([]customer.Customer, error)
	// Since counts the person's searches from that time on.
	Since(ctx context.Context, tenantID, actor string, from time.Time) (int, error)
	Log(ctx context.Context, tenantID, actor string, q Query, customerIDs []string) error
}
