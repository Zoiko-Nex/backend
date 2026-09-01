// Package ledger reads the authoritative ledger for reconciliation — the third
// leg of INT-REC-001.
//
// It is an HTTP client, not a database query. finance-fabric-ledger owns
// finance.journal_entries, and P0-3 puts one owning domain behind every truth: a
// cross-schema read from here would make this service a second reader of someone
// else's source of truth, and the first schema change there would break
// reconciliation with no warning.
package ledger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"zoikonex/integration-ecosystem/internal/scheduler"
	recon "zoikonex/integration-ecosystem/internal/usecase/reconciliation"
)

// LegSource supplies the ledger leg.
type LegSource struct {
	baseURL string
	// token authenticates this service to the ledger.
	//
	// The reconciliation runner is a background process: there is no inbound
	// request and therefore no caller token to relay, which is how billing reaches
	// tax-jurisdiction. So it needs a credential of its own, and without one this
	// leg is simply unavailable — see Available.
	token  string
	client *http.Client
	logger *slog.Logger
}

// New builds the leg source. Either an empty baseURL or an empty token makes the
// leg unavailable rather than failing at read time.
func New(baseURL, token string, client *http.Client, logger *slog.Logger) *LegSource {
	if logger == nil {
		logger = slog.Default()
	}
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &LegSource{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		client:  client,
		logger:  logger,
	}
}

func (s *LegSource) Leg() recon.Leg { return recon.LegLedger }

// Available reports whether the ledger can be read at all.
//
// False when either the URL or the service token is unconfigured. That is the
// honest degradation the engine is built around: the run compares the two legs it
// has and is recorded INCOMPLETE_COVERAGE rather than MATCHED. Returning true and
// failing the fetch would turn a deployment that simply has not been given a
// token into a stream of failed reconciliation runs.
//
// It deliberately does not probe the service. A reachability check here would
// make coverage depend on a transient network condition, so a momentary blip
// would silently downgrade a three-way run to a two-way one — which is precisely
// the distinction the coverage field exists to preserve. A configured leg that
// cannot be read is an error, and Fetch reports it as one.
func (s *LegSource) Available(context.Context) bool {
	return s.baseURL != "" && s.token != ""
}

// ErrTruncated means the ledger returned a bounded window.
//
// Treated as a failure rather than accepted, because a reconciliation over a
// truncated window would report completeness against data it did not have. That
// is the same shape as the fabricated match: a real number answering a question
// nobody asked.
var ErrTruncated = errors.New("ledger returned a truncated window, so a completeness result over it would be wrong")

// Fetch reads journal entries posted in the period.
func (s *LegSource) Fetch(ctx context.Context, profile scheduler.ProfileDef, from, to time.Time) (recon.LegData, error) {
	endpoint := fmt.Sprintf("%s/v1/reconciliation/journal-entries?from=%s&to=%s",
		s.baseURL,
		url.QueryEscape(from.UTC().Format(time.RFC3339)),
		url.QueryEscape(to.UTC().Format(time.RFC3339)))

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return recon.LegData{}, fmt.Errorf("ledger: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.token)

	resp, err := s.client.Do(req)
	if err != nil {
		return recon.LegData{}, fmt.Errorf("ledger: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		// Distinguished because the remedy is different: a rejected service token
		// is an operator action, not a retry.
		return recon.LegData{}, fmt.Errorf("ledger: service token rejected (HTTP %d)", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return recon.LegData{}, fmt.Errorf("ledger: HTTP %d", resp.StatusCode)
	}

	var body struct {
		Entries []struct {
			JournalEntryID        string `json:"journal_entry_id"`
			EntryType             string `json:"entry_type"`
			SourceAggregateType   string `json:"source_aggregate_type"`
			SourceAggregateID     string `json:"source_aggregate_id"`
			TotalDebitMinorUnits  int64  `json:"total_debit_minor_units"`
			TotalCreditMinorUnits int64  `json:"total_credit_minor_units"`
			CurrencyCode          string `json:"currency_code"`
			CorrelationID         string `json:"correlation_id"`
			PostedAt              string `json:"posted_at"`
		} `json:"journal_entries"`
		Count     int  `json:"count"`
		Truncated bool `json:"truncated"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&body); err != nil {
		return recon.LegData{}, fmt.Errorf("ledger: decode: %w", err)
	}
	if body.Truncated {
		return recon.LegData{}, ErrTruncated
	}

	data := recon.LegData{Records: map[string]recon.Record{}}
	unkeyed := 0

	for _, entry := range body.Entries {
		data.RecordCount++

		// A ledger entry that balances is the normal case; one that does not is a
		// break in the ledger's own terms, and worth surfacing here because a
		// reconciler is the thing looking.
		if entry.TotalDebitMinorUnits != entry.TotalCreditMinorUnits {
			variance := entry.TotalDebitMinorUnits - entry.TotalCreditMinorUnits
			data.Exceptions = append(data.Exceptions, recon.Exception{
				Type:               recon.ExceptionValueMismatch,
				Materiality:        "P1",
				SubjectType:        "JournalEntry",
				SubjectReference:   entry.JournalEntryID,
				VarianceMinorUnits: &variance,
				CurrencyCode:       entry.CurrencyCode,
				Description:        "journal entry does not balance: debit and credit differ",
			})
		}

		if entry.CorrelationID == "" {
			// Without a correlation id there is nothing to match this entry to. It
			// counts toward completeness and is excluded from the comparison —
			// matching on the aggregate id instead would be matching on a value the
			// integration domain has never seen.
			unkeyed++
			continue
		}

		postedAt, _ := time.Parse(time.RFC3339, entry.PostedAt)
		amount := entry.TotalDebitMinorUnits
		data.Records[entry.CorrelationID] = recon.Record{
			Reference:         entry.CorrelationID,
			CorrelationID:     entry.CorrelationID,
			SubjectType:       "JournalEntry",
			ProviderReference: entry.SourceAggregateID,
			AmountMinorUnits:  &amount,
			CurrencyCode:      entry.CurrencyCode,
			OccurredAt:        postedAt,
		}
	}

	if unkeyed > 0 {
		// Reported rather than silently dropped: entries with no correlation id are
		// invisible to the comparison, and a reconciler that did not say so would
		// be presenting a partial match as a full one.
		s.logger.WarnContext(ctx, "ledger entries excluded from reconciliation for want of a correlation id",
			slog.String("profile_id", profile.ProfileID),
			slog.Int("excluded", unkeyed),
			slog.Int("total", data.RecordCount))
		data.Exceptions = append(data.Exceptions, recon.Exception{
			Type:             recon.ExceptionCountMismatch,
			Materiality:      "P3",
			SubjectType:      "JournalEntry",
			SubjectReference: fmt.Sprintf("profile:%s:unkeyed", profile.ProfileID),
			Description: fmt.Sprintf(
				"%d of %d ledger entries carry no correlation id and cannot be matched; "+
					"the comparison covers the remainder only",
				unkeyed, data.RecordCount),
		})
	}

	return data, nil
}

var _ recon.LegSource = (*LegSource)(nil)
