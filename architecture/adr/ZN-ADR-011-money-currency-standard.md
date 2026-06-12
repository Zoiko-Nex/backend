# ZN-ADR-011 — Money and Currency Standard

| Field            | Value                                                        |
|------------------|--------------------------------------------------------------|
| **ADR ID**       | ZN-ADR-011                                                   |
| **Title**        | Money and Currency Standard                                  |
| **Status**       | Accepted                                                     |
| **Date**         | 2026-06-12                                                   |
| **Deciders**     | Global CTO, Chief Architect, Backend Lead, Finance           |
| **Priority**     | P0 — Hard Gate                                               |
| **Supersedes**   | Partial ADR-005 (extends from Product Catalogue to platform) |

---

## Context

The Product Catalogue service already uses `BIGINT amount_minor_units` correctly following the informal ADR-005 convention. However, this rule was not formally signed, not platform-wide, and not CI-enforced. Other services that handle money — billing, payments, rating, settlement, tax — do not yet exist, and must not be built without a locked standard.

Floating-point representations of money are not acceptable in any context:
- `FLOAT` and `DOUBLE` in PostgreSQL accumulate rounding errors.
- `NUMERIC(18,4)` is legally defensible but introduces ambiguity in how to apply currency-specific exponents.
- Cross-currency operations without a locked FX snapshot create unreconcilable ledgers.

A single unambiguous standard, enforced by CI, is the only way to guarantee that invoice totals, tax amounts, payment captures, settlement amounts, and ledger postings agree.

---

## Decision

### 1. Integer Minor Units — Primary Storage Format

All monetary amounts in ZoikoNex are stored as **integer minor units** in their ISO 4217 smallest unit:

```sql
amount_minor_units  BIGINT NOT NULL,   -- e.g., 1999 = $19.99 USD
currency_code       CHAR(3) NOT NULL,  -- ISO 4217 alphabetic code
```

**Minor unit exponent by currency:**

| Currency | Code | Exponent | 1 unit = |
|---|---|---|---|
| US Dollar | USD | 2 | 100 minor units |
| Canadian Dollar | CAD | 2 | 100 minor units |
| British Pound | GBP | 2 | 100 minor units |
| Euro | EUR | 2 | 100 minor units |
| Jamaican Dollar | JMD | 2 | 100 minor units |
| Japanese Yen | JPY | 0 | 1 minor unit |
| Kuwaiti Dinar | KWD | 3 | 1000 minor units |

The currency exponent is looked up from the ISO 4217 data table at runtime. It is **never hardcoded as 2**.

### 2. Prohibited Representations

| Representation | Status |
|---|---|
| `FLOAT`, `FLOAT4`, `FLOAT8`, `REAL`, `DOUBLE PRECISION` for money | ❌ PROHIBITED |
| `DECIMAL`, `NUMERIC` without explicit rounding policy ID | ❌ PROHIBITED |
| Bare `amount` columns without currency code | ❌ PROHIBITED |
| Go `float32` or `float64` for monetary values | ❌ PROHIBITED |
| JSON `number` type for monetary values in API payloads | ❌ PROHIBITED — use string representation of minor units |

CI check `scripts/ci/check-money-types.sh` enforces this rule by scanning for prohibited Go types and PostgreSQL column types in all financial domain packages.

### 3. Go Money Type

The canonical Go type is defined in `packages/platform/money`:

```go
// Money represents an exact monetary value in minor units.
// Zero value is valid (represents 0 in an unset currency — use IsZero() to check).
type Money struct {
    MinorUnits   int64  // e.g. 1999 for $19.99
    CurrencyCode string // ISO 4217, e.g. "USD"
}

// Add two Money values of the same currency. Returns error if currencies differ.
func (m Money) Add(other Money) (Money, error)

// Subtract. Returns error if currencies differ or result would be negative
// (use IsNegative to check for credit scenarios).
func (m Money) Sub(other Money) (Money, error)

// Scale returns m * numerator / denominator using integer arithmetic with the
// specified rounding policy.
func (m Money) Scale(numerator, denominator int64, policy RoundingPolicy) Money

// ToDisplayString returns the human-readable form respecting currency exponent.
// e.g. USD 1999 → "19.99"
func (m Money) ToDisplayString() string
```

### 4. Mandatory Money Fields Per Context

**On every financial record (invoices, payments, charges, tax decisions, settlements):**

```sql
-- Primary charge amount
amount_minor_units     BIGINT  NOT NULL,
currency_code          CHAR(3) NOT NULL,
rounding_policy_id     VARCHAR(100) NOT NULL,

-- Breakdown (populated where applicable)
net_amount_minor_units BIGINT,
tax_amount_minor_units BIGINT,
gross_amount_minor_units BIGINT,

-- FX (populated only when cross-currency conversion occurred)
fx_rate_id             VARCHAR(255),
fx_rate_source         VARCHAR(100),
fx_rate_timestamp      TIMESTAMPTZ,
fx_base_currency       CHAR(3),
fx_target_currency     CHAR(3),
fx_rate_value          NUMERIC(24, 10)  -- FX rate stored as high-precision decimal (not used for arithmetic — display only)
```

The `fx_rate_value` column uses `NUMERIC` because it is a *ratio*, not an amount. All arithmetic is performed in minor units before and after conversion; the rate is stored for audit and reconstruction only.

### 5. Rounding Policy

Rounding behavior is governed by a named `rounding_policy_id` stored in the Jurisdiction Policy service. Policies include:

| Policy ID | Description |
|---|---|
| `HALF_UP` | Standard commercial rounding (round half up) |
| `HALF_EVEN` | Banker's rounding (round half to even) |
| `TRUNCATE` | Always truncate toward zero (used in some wholesale contexts) |
| `HALF_DOWN` | Round half toward zero |

The platform default is `HALF_UP`. Jurisdiction-specific overrides are declared in the Jurisdiction Policy service.

No service may hardcode a rounding policy. The policy ID must be stored alongside the computed amount to make the computation reproducible.

### 6. FX Conversion Policy

When billing currency differs from the source rate currency:

1. The FX rate is fetched from the configured FX provider at the time of billing (not at the time of usage).
2. The rate, source, and timestamp are stored as `fx_rate_id`, `fx_rate_source`, `fx_rate_timestamp`.
3. The original amount in the source currency is stored alongside the converted amount.
4. No FX conversion may occur inside the Rating path; only billing is permitted to convert currencies.
5. FX rates are cached with a maximum staleness of 4 hours.

### 7. API Representation of Money

In JSON API responses and event payloads, monetary amounts are represented as:

```json
{
  "amount_minor_units": 1999,
  "currency_code": "USD",
  "display_amount": "19.99",
  "rounding_policy_id": "HALF_UP"
}
```

`amount_minor_units` is a JSON integer. `display_amount` is a JSON string. Clients must use `amount_minor_units` for all computation and `display_amount` for rendering only.

---

## Rejected Alternatives

| Alternative | Reason Rejected |
|---|---|
| `DECIMAL(18,4)` throughout | Ambiguous exponent for JPY, KWD and similar; `NUMERIC` arithmetic in PostgreSQL still susceptible to implicit casts. |
| `float64` in Go | IEEE 754 representation errors accumulate; `0.1 + 0.2 ≠ 0.3`. Unacceptable in any financial computation. |
| Third-party `shopspring/decimal` library | Introduces external dependency; the platform money type covers ZoikoNex's specific needs cleanly. |
| Storing amounts in major units (e.g., `19.99`) as strings | Loses type safety; comparison and arithmetic require parsing. |

---

## Consequences

### Migration Impact
- `customer-account` — `credit_limit NUMERIC(18,4)` must be migrated to `credit_limit_minor_units BIGINT` + `credit_limit_currency_code CHAR(3)`.
- No other existing financial columns found; all new services start clean.

### Operational Impact
- FX rate provider integration required before any cross-currency invoice can be issued.
- Rounding policy service or table required before billing goes live.

---

## Implementation Rules

1. Every column storing a monetary amount must be named `*_minor_units` and typed `BIGINT`.
2. Every monetary column must be paired with a `*_currency_code CHAR(3)` column.
3. Every financial computation in Go must use the `Money` type from `packages/platform/money`.
4. CI `check-money-types.sh` must block `float32`, `float64` in any package under `internal/domain`, `internal/usecase` that contains money-related files.
5. `rounding_policy_id` must be stored on every computed amount.
6. FX rate fields must be stored whenever a currency conversion occurs.

---

## Definition of Done

- [ ] `packages/platform/money` package implemented with `Money`, `Add`, `Sub`, `Scale`, `ToDisplayString`.
- [ ] CI `check-money-types.sh` active and blocking float money usage.
- [ ] `credit_limit` column in `customer-account` migrated to `credit_limit_minor_units`.
- [ ] Reconciliation integration test: invoice totals match across USD, GBP, EUR, JMD with correct minor-unit exponents.
- [ ] FX snapshot fields present on billing invoice schema.
- [ ] Rounding policy ID stored on at least one computed amount end-to-end.
