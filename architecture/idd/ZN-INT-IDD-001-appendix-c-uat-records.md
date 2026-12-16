# ZN-INT-IDD-001 Appendix C — UAT test records for Nexus

| Field | Value |
|---|---|
| **Parent** | `ZN-INT-IDD-001` v0.22.0 (Nexus / MVNOC) |
| **Record format** | `ZN-INT-MVNO-001` v2.0 §7 test record |
| **Environment** | Nexus production API, UAT on production: only registered test lines may be changed (`uat_mode = PRODUCTION_TEST_SUBSCRIBERS`) |
| **Spec version** | Nexus API v1, swagger received 2026-12-12 |
| **Test lines** | One registered test line per brand. Numbers are not written here (§10) |
| **Recorded** | 2026-12-16, from `integration.connector_invocations` |
| **Reviewer** | Not reviewed yet. The reviewer must be someone other than the tester |

## What a row means

Each row is the latest successful call of an operation certified on that
connector on 2026-12-16 (SIM change on DriverX Mobile the same day, after the spare SIM arrived). Every call is marked UAT in the call history.

- **Expected:** Nexus answers HTTP 200 with result code `00`, or for list and
  binary answers (result codes, eSIM QR) HTTP 200 with a body.
- **Build:** the backend commit that was deployed when the call was made.
- **Invocation:** the call's id in the platform's call history
  (`GET /v1/invocations` for the connector).
- **Fixture:** the captured answer in `services/integration-ecosystem/internal/adapter/nexus/testdata/`,
  where one exists.
- The plan change was confirmed by a subscriber lookup (plan `DXM0002`). After
  all changes the DriverX Mobile test line read ACTIVE on 2026-12-16, and calls
  and SMS were confirmed working on both test lines by a person with the phone.
- A row says what Nexus answered. It does not by itself prove the line's state
  changed; where that matters the reviewer should check the follow-up lookup.

## Zoiko Mobile USA

| Operation | Call (UTC) | Build | Answer | Nexus transaction | Time | Fixture | Invocation | Defect |
|---|---|---|---|---|---|---|---|---|
| `device_sim` | 2026-12-15 18:38 | `dcec36df` | HTTP 200, code 00 | `ZNKBMPYZ5KR3DLQT3NJZR5` | 1.4 s | - | `12039030-b1d0-4c6b-83b3-a344d18d24b8` | None |
| `esim_profile_summary` | 2026-12-15 18:00 | `5bf2ba33` | HTTP 200, code 00 | `ZNMQNZY7BI5DBG6A53OBQL` | 1.0 s | - | `7e7a6830-f8a2-4b11-aaf4-974e947b974c` | None |
| `esim_qr` | 2026-12-16 05:45 | `7fb77752` | HTTP 200, no code (list or binary body) | `ZNXPU3O7RDSJRLQYVZKUAP` | 0.2 s | - | `15a55874-f2ea-468c-b815-53ced5231daf` | None |
| `network_activation_footprint` | 2026-12-15 16:40 | `b82ea97e` | HTTP 200, code 00 | `ZNPCVWM23JMCN33QM5JR2U` | 0.1 s | - | `1d24f22f-168e-4994-abc9-9afa6d53ad68` | None |
| `network_activation_footprint_zip` | 2026-12-16 07:56 | `72751553` | HTTP 200, code 00 | none sent | 0.1 s | - | `88a63444-2d63-49bd-9cbe-064703ed69e3` | None |
| `network_coverage` | 2026-12-16 07:56 | `72751553` | HTTP 200, code 00 | `ZNCR2J52QCALDEPAEN2LQQ` | 0.7 s | - | `2c826622-c72f-4ec8-91c1-63f84fa5b5f9` | None |
| `result_codes` | 2026-12-16 05:33 | `7fb77752` | HTTP 200, no code (list or binary body) | none sent | 0.6 s | `result_codes_all.json` | `d6968164-737f-4028-a7e3-7280743a28e9` | None |
| `subscriber_deactivate` | 2026-12-15 18:15 | `5bf2ba33` | HTTP 200, code 00 | `ZN6LJWSREPX7GAQTBKL42E` | 1.9 s | - | `c30b8f61-2db0-455b-a3c0-bab36a6267b9` | None |
| `subscriber_hlr` | 2026-12-16 07:56 | `72751553` | HTTP 200, code 00 | `ZN2QYADP5FL7DBAZ7E3QQU` | 7.9 s | - | `25c4c20a-6898-441f-b5b6-f86d13ec8ecd` | #162, closed |
| `subscriber_information` | 2026-12-15 18:26 | `5bf2ba33` | HTTP 200, code 00 | `ZNAS2XBOGLUVMXKL6SISFI` | 1.2 s | `subscriber_information_success.json` | `f1844058-f3b1-47f0-ad88-b4a0cb45f9bb` | None |
| `subscriber_reactivate` | 2026-12-15 18:16 | `5bf2ba33` | HTTP 200, code 00 | `ZNFEW75AR6BPPJJ57QPI5Z` | 3.3 s | - | `757276ab-bf3a-4f73-87a6-7a9c9369b405` | None |
| `subscriber_restore` | 2026-12-15 17:52 | `5bf2ba33` | HTTP 200, code 00 | `ZNB4EUOCUBF2374UQ5D7QA` | 1.3 s | - | `afe399e1-f6ed-4c1c-98e0-2bacb3eba338` | None |
| `subscriber_sim` | 2026-12-15 17:47 | `5bf2ba33` | HTTP 200, code 00 | `ZNSFSBD5O7AAUWIWOHZBJ2` | 1.7 s | - | `2738da2a-120e-4652-a556-d0182db4333c` | None |
| `subscriber_suspend` | 2026-12-15 17:51 | `5bf2ba33` | HTTP 200, code 00 | `ZNAN4YBVS4FBS2YBFR7UJ6` | 2.0 s | - | `d7cdeb75-8736-4348-8fa3-2a78f34a358a` | None |
| `subscriber_usage` | 2026-12-15 18:00 | `5bf2ba33` | HTTP 200, code 00 | `ZNCCXZQH452UYKUSRLCXUX` | 1.6 s | - | `a7dc1045-b4ef-48f5-ad5b-11b9d0a46f60` | None |

## DriverX Mobile

| Operation | Call (UTC) | Build | Answer | Nexus transaction | Time | Fixture | Invocation | Defect |
|---|---|---|---|---|---|---|---|---|
| `device_sim` | 2026-12-15 18:38 | `dcec36df` | HTTP 200, code 00 | `ZNUDHR26RBPAQYBZ625MHW` | 1.1 s | - | `f45a3c08-e3a0-45a4-8a34-67ba57ce0c7f` | None |
| `esim_profile_summary` | 2026-12-16 06:37 | `83819281` | HTTP 200, code 00 | `ZNAUMT2BCLIE3I75Z3SAO6` | 1.2 s | - | `c4378aeb-bc07-4a28-bd27-f731640a6edb` | None |
| `esim_qr` | 2026-12-16 05:45 | `7fb77752` | HTTP 200, no code (list or binary body) | `ZNI44OCH75GYPB4FLJYTSJ` | 0.3 s | - | `366a6af0-d819-42f1-9ae9-93a6c14afb6d` | None |
| `network_activation_footprint` | 2026-12-16 06:37 | `83819281` | HTTP 200, code 00 | `ZNISD4DM4PNHS7LULZ3CZQ` | 0.1 s | - | `85f49122-5264-477b-99b5-4ac2ca8662c2` | None |
| `network_activation_footprint_zip` | 2026-12-16 06:37 | `83819281` | HTTP 200, code 00 | none sent | 0.0 s | - | `01569269-2d0e-4551-86cc-cd575806e3f9` | None |
| `network_coverage` | 2026-12-16 06:38 | `83819281` | HTTP 200, code 00 | `ZNZDWM7D5WHGV7ZFOVQ74D` | 0.7 s | - | `010b03b0-94dd-4dbf-96a2-a8b903456163` | None |
| `result_codes` | 2026-12-16 11:19 | `72751553` | HTTP 200, no code (list or binary body) | none sent | 0.4 s | `result_codes_all.json` | `a8b2358e-4e45-4b5a-bf41-a6dff9b3fda3` | None |
| `subscriber_deactivate` | 2026-12-15 18:40 | `dcec36df` | HTTP 200, code 00 | `ZNCXSTWLPZLOBVD2CQ6257` | 1.7 s | - | `413f27fb-afc2-4185-8532-e7f57cfc068f` | None |
| `subscriber_feature_add` | 2026-12-15 18:53 | `dcec36df` | HTTP 200, code 00 | `ZNXUFDQZVWQNS2EPLAFBTW` | 1.9 s | - | `bf79fff0-ca3a-4627-96cb-ecd1a75cdc2d` | None |
| `subscriber_hlr` | 2026-12-16 07:20 | `9fbdea74` | HTTP 200, code 00 | `ZNUWVVFFI5LS3GNYOQ4CPP` | 8.8 s | - | `59a4e3f7-d5a4-4614-9af9-d3ee19446c09` | #162, closed |
| `subscriber_information` | 2026-12-16 11:19 | `72751553` | HTTP 200, code 00 | `ZNWEOAXRCSQ5LNT6XUPAAK` | 1.3 s | `subscriber_information_success.json` | `6d9f4243-7cb7-4bd3-8382-2971e9f4297a` | None |
| `subscriber_plan_change` | 2026-12-16 06:32 | `83819281` | HTTP 200, code 00 | withheld (contains a line number) | 4.3 s | - | `51b6c74a-651c-450d-845b-21ff360fc62b` | None |
| `subscriber_reactivate` | 2026-12-15 18:40 | `dcec36df` | HTTP 200, code 00 | `ZN4VSDFAVY7YS6CBMYRA3U` | 3.2 s | - | `f57ccbd8-189f-4245-9189-9e75738b5329` | None |
| `subscriber_restore` | 2026-12-15 18:39 | `dcec36df` | HTTP 200, code 00 | `ZN6TZWKZAMJGGBHR3ZJVM7` | 1.9 s | - | `f0530575-c5b5-4aa4-a283-5e441d1cabb0` | None |
| `subscriber_sim` | 2026-12-15 18:39 | `dcec36df` | HTTP 200, code 00 | `ZNVBQ5725MZA2KUK4HVGV2` | 1.6 s | - | `1be63d3f-1243-41b2-b0bf-35d7f7535c62` | None |
| `subscriber_sim_change` | 2026-12-16 14:53 | `7378ba67` | HTTP 200, code 00 | `ZNNVFD5TRPYACSJSQCVGUB` | 2.6 s | - | `a43e1507-1bc2-4a41-8814-a733aa044b6a` | None |
| `subscriber_suspend` | 2026-12-15 18:39 | `dcec36df` | HTTP 200, code 00 | `ZNWLNZEFIRZUW2G5CABVER` | 1.5 s | - | `ad1ad4c6-ea18-472c-bf7a-e0e93554a8e1` | None |
| `subscriber_usage` | 2026-12-16 06:37 | `83819281` | HTTP 200, code 00 | `ZNFWLUDA3FUGAGM5TL764G` | 1.4 s | - | `a629ef35-107a-4144-9d0a-cf7580646cc0` | None |

## Not certified, and why

| Operation | Why |
|---|---|
| SIM change on Zoiko Mobile USA | Its only test line is kept unchanged; passed on DriverX Mobile. Spare eSIM registered |
| Number change | Would change a test line's number permanently |
| Port-in, port-out | Needs a number to port and MVNOC's port-in times |
| Device lookup by IMEI | Blocked before go-live on purpose |
| Plan change, feature add on Zoiko Mobile USA | Would change the brand's only test line; passed on DriverX Mobile |
| All other operations | Not called yet |
