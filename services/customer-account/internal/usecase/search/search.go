// Package search finds customers and logs who looked.
package search

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"zoikonex/customer-account/internal/domain/customer"
	dom "zoikonex/customer-account/internal/domain/search"
)

// ErrUnavailable: a service the search needs did not answer. A part of the
// result is never shown as the whole.
var ErrUnavailable = errors.New("the search cannot be used right now")

// Vault finds details without reading them. piivault.Client implements it.
type Vault interface {
	Search(ctx context.Context, tenantID, field, value, requestedBy string) ([]string, error)
}

// Holders finds whose SIM, line, order or bill something is, in the services
// that keep them. holders.Client implements it.
type Holders interface {
	Holders(ctx context.Context, tenantID, by, value string) ([]string, error)
}

type Usecase struct {
	repo    dom.Repository
	vault   Vault   // nil together with holders:
	holders Holders // only accounts and customer ids can be searched
	now     func() time.Time
}

func New(repo dom.Repository, vault Vault, holders Holders) *Usecase {
	return &Usecase{repo: repo, vault: vault, holders: holders, now: time.Now}
}

// Search returns the customers found and whether there are more. Nothing is
// returned unless the search was logged.
func (u *Usecase) Search(ctx context.Context, tenantID, actor string, q dom.Query) (found []customer.Customer, more bool, err error) {
	if q, err = q.Clean(); err != nil {
		return nil, false, err
	}
	n, err := u.repo.Since(ctx, tenantID, actor, u.now().Add(-time.Minute))
	if err != nil {
		return nil, false, err
	}
	if n >= dom.PerMinute {
		return nil, false, dom.ErrTooMany
	}
	found, err = u.find(ctx, tenantID, actor, q)
	if err != nil {
		return nil, false, err
	}
	if more = len(found) > dom.Limit; more {
		found = found[:dom.Limit]
	}
	ids := make([]string, len(found))
	for i := range found {
		ids[i] = found[i].CustomerID
	}
	if err := u.repo.Log(ctx, tenantID, actor, q, ids); err != nil {
		return nil, false, err
	}
	return found, more, nil
}

func (u *Usecase) find(ctx context.Context, tenantID, actor string, q dom.Query) ([]customer.Customer, error) {
	switch q.By {
	case dom.ByAccount:
		return u.repo.ByAccount(ctx, tenantID, q.Value)
	case dom.ByCustomer:
		return u.repo.ByIDs(ctx, tenantID, []string{strings.ToLower(q.Value)})
	}
	if u.vault == nil || u.holders == nil {
		return nil, ErrUnavailable
	}
	var found []customer.Customer
	if field := q.VaultField(); field != "" {
		tokens, err := u.vault.Search(ctx, tenantID, field, q.Value, actor)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		if len(tokens) > 0 {
			if found, err = u.repo.ByTokens(ctx, tenantID, tokens); err != nil {
				return nil, err
			}
		}
		if q.By != dom.ByPhone {
			return found, nil
		}
	}
	// A phone number may be the customer's line as well as their contact number.
	ids, err := u.holders.Holders(ctx, tenantID, q.By, q.Value)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	if q.By == dom.ByPhone {
		held, err := u.repo.HoldersOfLine(ctx, tenantID, dom.Digits(q.Value))
		if err != nil {
			return nil, err
		}
		ids = append(ids, held...)
	}
	ids = slices.DeleteFunc(ids, func(id string) bool {
		return slices.ContainsFunc(found, func(c customer.Customer) bool { return c.CustomerID == id })
	})
	if len(ids) == 0 {
		return found, nil
	}
	more, err := u.repo.ByIDs(ctx, tenantID, ids)
	return append(found, more...), err
}
