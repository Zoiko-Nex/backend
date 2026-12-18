# ZN-INT-IDD-001 Appendix B — Cross-cutting certification pack (X01–X09) for Nexus

| Field | Value |
|---|---|
| **Parent** | `ZN-INT-IDD-001` v0.18.0 (Nexus / MVNOC) |
| **Pack source** | `ZN-INT-MVNO-001` v2.0 §7, "X — Cross-cutting" |
| **Tenants in scope** | Zoiko Mobile USA, DriverX Mobile (`zcg-driverx-us`) — issue #79 |
| **Status** | Code-level evidence only. **No X test is certified.** |

## What this appendix is, and is not

ZN-INT-MVNO-001 §7 requires every applicable X test to pass before release,
and §7 says each **test record** must carry tenant, environment, spec version,
build SHA, fixture, expected/actual provider state, provider transaction id,
evidence link, reviewer and defect status.

This appendix is **not** those records. It maps each X test to the automated
tests that show ZoikoNex's own behaviour is correct, so that the certification
run against MVNOC starts from known-good code and only has to prove the
provider half. Nothing here can be cited as a pass under §7 or gate G2.

Every test below is in `services/integration-ecosystem`. "CI" means it runs on
every PR. "DB" means it runs only when `INTEGRATION_TEST_DSN` is set — **CI
does not set it today**, so DB tests are reviewed, not run (see the open item
at the end).

## Summary

| X | Scenario | ZoikoNex behaviour evidenced | Still needs |
|---|---|---|---|
| X01 | Tenant-leak attempt | ◐ CI | #71 platform two-tenant test (owner: Indra); run on both live tenants |
| X02 | Duplicate command | ◐ CI + DB | Run DB tests; first live write |
| X03 | Timeout after submit | ◐ CI | Observe a real Nexus timeout; settle by callback/query in UAT |
| X04 | Duplicate / out-of-order callbacks | ◐ CI + DB | MVNOC redelivery behaviour (open item 19) and port holds (item 20) |
| X05 | Callback forgery | ◐ CI + DB | MVNOC source IPs for the allowlist (item 13); auth header (item 14) |
| X06 | Provider outage and replay | ◐ CI | Exercise against MVNOC (G8); breaker per replica |
| X07 | Credential failure | ◐ CI | Password rotation done and verified (INT-LCM-005) |
| X08 | Inventory / usage / charging drift | ◐ CI + DB | `LEDGER_URL` / `LEDGER_SERVICE_TOKEN` deployed; real provider leg data |
| X09 | DR and alert escalation | ○ partial | On-call consumer of `integration.incident.*.v1`; DR drill (ops) |

◐ = our side evidenced, provider side not exercised. ○ = largely ops work, not code.

## X01 — Tenant-leak attempt

The rule: tenant A's identifiers, retries or credentials never reach tenant B's
data or Nexus account, even with valid ids.

| Path | Test | Run |
|---|---|---|
| Nexus tokens are per tenant and per environment | `adapter/nexus/token_test.go` `TestTokensAreNeverSharedBetweenTenants`, `TestSandboxAndProductionTokensAreSeparate`, `TestInvalidateOnlyAffectsTheNamedTenant` | CI |
| A connector cannot log in with another tenant's credential path | `usecase/onboarding/nexus_flow_test.go` `TestNexusLoginRefusesAForeignCredentialPath` | CI |
| Routing never crosses tenants | `usecase/providergateway/routing_test.go` `TestBrandRoutingNeverCrossesTenants` | CI |
| Canonical reads resolve only the caller's connector and mappings | `usecase/providergateway/provisioning_test.go` `TestTenantsResolveOnlyTheirOwnConnectorAndMappings`, `TestNoTenantResolvesNoConnector` | CI |
| **A callback on one tenant's endpoint never completes another's invocation**, even carrying its transaction id | `usecase/callback/receive_test.go` `TestUnitACallbackOnOneTenantsEndpointNeverCompletesAnothersInvocation`, `TestUnitMatchPendingIsScopedToItsTenant`, `TestUnitDedupDoesNotCrossTenants` | CI (new, 0.16.0) |
| Port-out validation is asked for the endpoint's tenant | `usecase/callback/receive_test.go` `TestUnitPortOutIsValidatedForTheEndpointsTenantAndAlwaysRecorded` | CI (new) |
| Idempotency keys are per tenant | `delivery/http/idempotency_mounting_test.go` `TestIdempotencyKeysAreScopedPerTenant` | CI |
| Result-code registry is per connector | `repository/postgres/resultcode_db_test.go` `TestResultCodeImportIsTenantScoped` | DB |

**Not covered here:** the platform-wide two-tenant isolation test is #71
(owner: Indra) and is the release gate for every brand. This appendix does not
duplicate it.

## X02 — Duplicate command

The rule: one business command, one Nexus write, however often it is retried.
Nexus does not deduplicate (MVNOC, 2026-10-21), and the HTTP idempotency layer
replays only 2xx answers, so the gateway's per-key claim is what protects a
retry after `OUTCOME_UNKNOWN`, `PENDING` or a refusal.

| Path | Test | Run |
|---|---|---|
| A retry after `OUTCOME_UNKNOWN` is replayed, not re-sent | `nexus_flow_test.go` `TestNexusRetryAfterOutcomeUnknownIsReplayedNotResent` | CI (new) |
| A key reused for another subscriber is refused | `nexus_flow_test.go` `TestNexusKeyReusedForADifferentActivationIsRefused` | CI (new) |
| A duplicate while the first is with Nexus is told to query | `nexus_flow_test.go` `TestNexusDuplicateWhileTheFirstIsInFlightIsNotSent` | CI (new) |
| A key is freed only when nothing was sent | `nexus_flow_test.go` `TestNexusKeyIsFreedWhenNothingWasSent` | CI (new) |
| Writes are never retried, whatever is registered | `nexus_flow_test.go` `TestNexusWriteIsNeverRetriedEvenIfRegisteredRetryable`; `adapter/nexus/catalog_test.go` `TestOnlyReadsAreRetryable` | CI |
| Writes require a key; it is never sent as `partnerTransactionId`, which is fresh per request (corrected 2026-12-17: this row said the key travelled as the id, and cited `TestIdempotencyKeyTravelsAsPartnerTransactionID`, since replaced) | `adapter/nexus/adapter_test.go` `TestWritesRequireAnIdempotencyKey`, `TestIdempotencyKeyIsNotSentAsPartnerTransactionID`; `adapter/nexus/interpreter_test.go` `TestPrepareBodyStampsUniqueTransactionIDs`, `TestPrepareBodyReplacesASuppliedTransactionID`; `usecase/onboarding/nexus_flow_test.go` `TestNexusTransactionIDIsFreshAndNeverTheIdempotencyKey` | CI |
| HTTP layer replay and key/body mismatch | `delivery/http/idempotency_mounting_test.go` | CI |
| The SQL claim store, including concurrent claims | `usecase/invocation/idempotency_db_test.go` | DB |

## X03 — Timeout after submit

The rule (INT-API-016): if the request may have reached Nexus, the outcome is
`OUTCOME_UNKNOWN`, settled by callback, status query or reconciliation, never
by a retry or replay.

| Path | Test | Run |
|---|---|---|
| Transport timeout after Nexus received the write → `OUTCOME_UNKNOWN`, one attempt, no DLQ, transaction id on the ledger, operator told to query | `nexus_flow_test.go` `TestNexusWriteTimingOutAfterSubmitIsOutcomeUnknown` | CI (new) |
| Nexus's own timeout code (GENS-0403) on a write → `OUTCOME_UNKNOWN` | `nexus_flow_test.go` `TestNexusWriteIsNeverRetriedEvenIfRegisteredRetryable` | CI |
| Classifier: unknown code / 5xx / undecodable body on a write | `adapter/nexus/adapter_test.go` `TestUnknownResultCodeOnAWriteIsOutcomeUnknown`, `TestServerErrorOnAWriteIsOutcomeUnknownNotUnavailable`, `TestUndecodableBodyOnAWriteIsOutcomeUnknown` | CI |
| The caller leaving mid-call does not abandon a write already sent: Nexus's real answer is recorded, with its transaction id; a caller gone before dispatch sends nothing; an abandoned read is still on the ledger | `nexus_flow_test.go` `TestNexusActivationIsRecordedWhenTheCallerLeavesMidFlight`; `usecase/invocation/detach_test.go` `TestAWriteAlreadySentRunsToItsAnswerWhenTheCallerGoesAway`, `TestACallerGoneBeforeDispatchSendsNothing`, `TestAnAbandonedReadIsStillRecorded` | CI (0.18.0) |
| Unresolved `OUTCOME_UNKNOWN` writes surface as P1 reconciliation exceptions | `repository/postgres/reconciliation_legs_test.go`, `incidents_db_test.go` `TestPlatformLegFindsUnresolvedWritesAndStuckClaims` | DB |

**Open:** how long a `100 INPROGRESS` write may stay pending before alerting
depends on MVNOC's completion times (needs list, §0).

## X04 — Duplicate and out-of-order callbacks

| Path | Test | Run |
|---|---|---|
| Redelivery: acknowledged again, applied and published once | `usecase/callback/receive_test.go` `TestUnitARedeliveryIsAcknowledgedButNotAppliedOrPublishedAgain`; `receive_db_test.go` `TestActivationCallbackCompletesThePendingInvocation` | CI (new) + DB |
| Callback before its invocation waits, then applies | `receive_test.go` `TestUnitACallbackBeforeItsInvocationIsAppliedWhenTheInvocationIsWritten`; `delivery_db_test.go` `TestCallbackBeforeItsInvocationIsAppliedWhenTheInvocationIsWritten`; `invocation/invoke_test.go` `TestInvoke_WritingTheLedgerAppliesWaitingCallbacks` | CI + DB |
| A late callback never overwrites a final outcome | `receive_test.go` `TestUnitALateCallbackNeverOverwritesAFinalOutcome` | CI (new) |
| A port held for resolution can still complete | `receive_test.go` `TestUnitAHeldPortCanStillComplete`; `delivery_db_test.go` `TestAHeldPortCanStillComplete` | CI (new) + DB |
| Unsolicited repeats count as redeliveries only within the window | `receive_test.go` `TestUnitAnUnsolicitedRepeatOutsideTheWindowIsANewNotification`; `domain/callback/callback_test.go` `TestDedupFor*`; `delivery_db_test.go` `TestIdenticalNotificationsAreRedeliveriesOnlyWithinTheWindow` | CI (new) + DB |
| Not stored or not published → not acknowledged, and the redelivery is processed afresh | `receive_test.go` `TestUnitNothingIsAcknowledgedThatWasNotStoredAndPublished` | CI (new) |

**Open:** the default `redelivery_window_seconds` (900 s) and the hold
assumption are ours until MVNOC answers open items 19 and 20.

## X05 — Callback forgery

Nexus signs nothing and sends no auth header, so a callback is believed only
if it carries the endpoint's URL secret **and** comes from an allowlisted
address (§7, Appendix A).

| Path | Test | Run |
|---|---|---|
| Wrong / missing token, foreign source, unknown or malformed endpoint, the stored hash used as id: refused before anything is parsed, stored or published; the refusal does not say which check failed | `receive_test.go` `TestUnitForgedCallbacksAreRefusedBeforeAnythingIsStored` | CI (new) |
| Token rules: constant-time, the stored hash is not a credential, token checked before source | `domain/callback/callback_test.go` `TestAuthenticate*` | CI (new) |
| A new endpoint refuses every source until MVNOC's addresses are listed | `callback_test.go` `TestAnEmptyEnforcedAllowlistRefusesEverySource` | CI (new) |
| IPv4 client on a dual-stack listener (`::ffff:a.b.c.d`) matches an IPv4 allowlist | `callback_test.go` `TestIPv4MappedSourceMatchesAnIPv4Allowlist` | CI (new) |
| Forwarded-header source parsing; the secret never reaches logs | `delivery/http/callback_source_test.go` | CI |
| A port-out is never approved without a validator, or without a record | `receive_test.go` `TestUnitAnApprovalThatCannotBeRecordedIsNotGiven`; `receive_db_test.go` `TestPortOutIsNeverApprovedWithoutAValidator`, `TestFallbackCanNeverBeAnApproval` | CI (new) + DB |

**Open:** MVNOC's callback source IPs (item 13). Until they are listed every
real callback is refused by design.

## X06 — Provider outage and replay

| Path | Test | Run |
|---|---|---|
| Bare 503 after Nexus read the write → `OUTCOME_UNKNOWN`, not re-sent | `nexus_flow_test.go` `TestNexusWriteAnsweredWithABare5xxIsOutcomeUnknown` | CI (new) |
| Refused connection proves nothing was sent → `TRANSPORT_ERROR`, not unknown, not re-sent | `nexus_flow_test.go` `TestNexusWriteWithNoConnectionIsAKnownFailure` | CI (new) |
| Reads retry then dead-letter; writes never dead-letter | `invocation/invoke_test.go` `TestInvoke_RetryableOperationRetriesThenDeadLetters`, `TestInvoke_NonRetryableOperationIsAttemptedOnce` | CI |
| DLQ replay is reasoned, attributed and tenant-scoped | `usecase/dlq/dlq_governance_test.go` | CI |
| Rate limits hold across replicas and refuse before dispatch | `nexus_flow_test.go` `TestNexusRatePolicyRefusesBeforeDispatch`; `repository/postgres/guardrail_db_test.go` | CI + DB |
| Provider throttling raises a P1 | `scheduler/connector_alerts_test.go` | CI |
| A failing provider opens the breaker; suspended calls are refused before dispatch, retries stop, the key is freed | `usecase/invocation/breaker_test.go` `TestBreakerOpensOnProviderFailuresAndRefusesBeforeDispatch`, `TestTimeoutsOpenTheBreaker`, `TestRetriesStopWhenTheBreakerOpens`; `nexus_flow_test.go` `TestNexusCarrierTimeoutsSuspendTheConnectorAndFreeTheKey` | CI (0.17.0) |
| Only provider health counts: business refusals and 4xx never open it; interpreted answers count by class | `breaker_test.go` `TestClientErrorsNeverOpenTheBreaker`, `TestInterpretedAnswersCountByClassNotByStatus`, `TestTransientStatusesOpenTheBreaker` | CI (0.17.0) |
| Bulkhead caps in-flight calls per connector; one connector's breaker never suspends another | `breaker_test.go` `TestBulkheadRefusesOverTheConnectorLimit`, `TestBreakerIsPerConnector` | CI (0.17.0) |
| Breaker open raises a P1, a full bulkhead a P3 | `scheduler/connector_alerts_test.go` `TestConnectorAlertsFor_EachSignalItsOwnSeverity`; `incidents_db_test.go` `TestConnectorSignalsCountsEachSignal` | CI + DB |

**Open:** G8 — dependency failure and restart exercised against MVNOC; breaker
and bulkhead state are per replica.

## X07 — Credential failure

| Path | Test | Run |
|---|---|---|
| Password changed at Nexus: refused before any business request, login tried once, ledger row matches the G7 alert pattern, password not in the ledger | `nexus_flow_test.go` `TestNexusStaleCredentialIsRefusedBeforeDispatchAndAlertable` | CI (new) |
| Expired token → one re-login, call succeeds | `nexus_flow_test.go` `TestNexusOnboardingFlow` step 3 | CI |
| Login failure classification; rejected credential not retried; no leak | `adapter/nexus/token_test.go` | CI |
| Credential failure raises a P1 | `scheduler/connector_alerts_test.go` `TestConnectorAlertsFor_EachSignalItsOwnSeverity` | CI |

**Open:** both partner passwords rotated (INT-LCM-005, §4).

## X08 — Inventory / usage / charging drift

| Path | Test | Run |
|---|---|---|
| Three-leg reconciliation, coverage, materiality, currency | `usecase/reconciliation/engine_test.go` | CI |
| Runner: incomplete coverage is never a match; one incident per condition | `scheduler/reconciliation_runner_test.go` | CI |
| Ledger leg reads and pairs on `correlation_id` | `repository/ledger/ledger_test.go` | CI |
| Platform leg finds unresolved writes and stuck claims | `repository/postgres/reconciliation_legs_test.go`, `incidents_db_test.go` | DB |

**Open:** `LEDGER_URL` / `LEDGER_SERVICE_TOKEN` in the deployment (G6); usage
and charging drift need real Nexus usage data.

## X09 — Disaster recovery and alert escalation

| Path | Test | Run |
|---|---|---|
| Incidents raised once, worked to resolution, attributed | `repository/postgres/incidents_db_test.go`; `domain/incident/incident_test.go` | DB + CI |
| Incidents published as `integration.incident.*.v1` through the outbox | `incidents_db_test.go` `TestIncidentEventsAreWrittenToTheOutbox` | DB |
| A write interrupted by a process stop is never re-sent and is reported | `reconciliation_legs_test.go`, `incidents_db_test.go` `TestPlatformLegFindsUnresolvedWritesAndStuckClaims` | DB |

**Ops finding (0.18.0):** `deployments/docker-compose.production.yml` sets no
`stop_grace_period` on any service, so Docker sends SIGKILL 10 s after SIGTERM
while the service drains for 15 s. A provider call still running at 10 s is
killed; for a write that is a P1 unresolved claim. Owner: DevOps.

**Not code:** escalation needs an on-call consumer of the incident events
(platform/ops, needs list §0); DR is a restore drill under P1-13 and must be
run and recorded by operations.

## Open items for this appendix

1. **A database for CI.** About a third of the evidence above is DB-only and
   has never run in CI. A dev DSN or a CI Postgres service turns ◐ DB rows into
   run evidence. Owner: platform / DevOps.
2. **#71** two-tenant isolation (Indra) — completes X01.
3. **Ops and MVNOC items** already in IDD §13 (passwords, egress IP, callback
   IPs, redelivery behaviour) — needed before any X test can be run against
   the provider and recorded under §7.
