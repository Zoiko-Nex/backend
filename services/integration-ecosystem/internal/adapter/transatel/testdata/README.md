# Transatel adapter fixtures

## `spec/` — Transatel's published examples

Copied unchanged from the examples in the connectivity-management subscribers
spec, version 1.43 (retrieved 2026-12-16). `spec_test.go` runs them. They show
Transatel's documented shapes; they are **not** captures from our account, and
readiness does not count them (it counts only `.json` files directly in this
folder).

## Captures from our account — none yet

A capture is a record of what Transatel actually sent our UK account. Once
credentials and test SIMs exist, capture these here (test SIMs only, never
customer lines), masking MSISDN and ICCID to synthetic values (INT-DPR-006):

| Fixture | Call | Purpose |
|---|---|---|
| `subscriber_get_active.json` | lookup by SIM serial, live test line | confirms the field names on our account |
| `subscriber_get_suspended.json` | lookup, suspended test line | confirms the status value |
| `subscriber_get_by_msisdn.json` | lookup by MSISDN | confirms MSISDN lookup is permitted |
| `error_subscriber_not_found.json` | unknown SIM serial | the real status and title |
| `error_unauthorized.json` | expired token | 401 body |
| `activate_accepted.json` | activation of a test SIM | transaction id and status |
