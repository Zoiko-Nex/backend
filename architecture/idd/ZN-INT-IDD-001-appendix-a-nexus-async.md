# ZN-INT-IDD-001 Appendix A — Nexus asynchronous notifications

Source: **MVNOC Nexus Async Document v1.6**, received 2026-10-21. Samples are
reproduced verbatim, **including the stray spaces** in some keys and values
(`" batchId"`, `" Partner0002"`, `" BatchCompleteNotification"`) — the receiver
must tolerate them, and its tests should use these bodies as they are.

Delay / resolution-required codes and their remedies are data:
`services/integration-ecosystem/reference-data/nexus/result-codes.json`
(`PORT` rows under `GENS-0047`).

## Notification types

| `requestType` | Trigger | Carries `partner-transaction-id` | Reply |
|---|---|---|---|
| `ActivateSubscriber` | Result of our activation | yes | ack |
| `PortinMsisdn` | Port-in progress / success / resolution required | yes | ack |
| `PortinWithChangeMsisdn` | Same, port with temporary MSISDN (`msisdn` is the ported number) | yes | ack |
| `UpdatePortin` | Result of an update-port request | yes | ack |
| `AutoRenewNotification` | Plan auto-renewed; one per product (voice/text/data) | no | ack |
| `UsageNotification` | Usage threshold reached on a "notify" product | no | ack |
| `PortoutValidation` | Another carrier wants one of our numbers | no | **result code** (synchronous) |
| `PortoutDeactivation` | Number ported out and deactivated | no | ack |
| `DeviceSwapNotification` | Subscriber changed device | no | ack |
| `RoamingNotification` | Subscriber started roaming | no | ack |
| `SMSReplyNotification` | Subscriber replied to an SMS we sent | no | ack |
| `BatchCompleteNotification` | Bulk activation batch completed | no (`batchId`) | ack |
| `BatchBillingCodeNotification` | Billing-code batch completed | no (`batchId`) | ack |

**ack** is `{"Timestamp": "202408090840Z", "message": "success"}` — timestamp
format `YYYYMMDDHHmmZ`, UTC.

Result entries use `result` (code), `resultMsg` (detail, for ports
`"<reason>-<TEXT>"`) and `status` (`SUCCESS`, `INPROGRESS`, `ResolutionRequired`).

## Samples

### ActivateSubscriber
```json
{
   "subscriber": {
       "msisdn": "1234567890",
       "iccid": "8901240180144139000",
       "imsi": "310240184413000",
       "accountId": "10546019000",
       "isMultiline": false,
       "result": [ { "result": "100", "status": "SUCCESS" } ]
   },
   "requestType": "ActivateSubscriber",
   "partner-transaction-id": "Test1234"
}
```

### PortinMsisdn — in progress, success, resolution required
```json
{
   "subscriber": {
      "msisdn": "9296787000",
       "iccid": "8901240180143580000",
       "imsi": "310240184358000",
       "result": [ { "result": "100", "resultMsg": "CONCURRENCE", "status": "INPROGRESS" } ]
   },
   "partner-transaction-id": " Partner0002",
   "requestType": "PortinMsisdn"
}
```
```json
{
   "subscriber": {
       "msisdn": "9296787000",
       "iccid": "8901240180143580000",
       "imsi": "310240184358000",
       "accountId": "10546019000",
       "isMultiline": false,
       "result": [ { "result": "100", "status": "SUCCESS" } ]
   },
   "requestType": "PortinMsisdn",
   "partner-transaction-id": "Partner0002"
}
```
```json
{
 "subscriber": {
   "msisdn": "3466289060",
   "iccid": "8901240387195097391",
   "imsi": "310240389509739",
   "accountId": "10557482542",
   "isMultiline": false,
   "result": [ { "result": "GENS-0047", "resultMsg": "8A-ACCOUNT_NUM_REQ_OR_INCORRECT", "status": "ResolutionRequired" } ]
 },
 "partner-transaction-id": "Partner0001",
 "requestType": "PortinMsisdn"
}
```

`PortinWithChangeMsisdn` and `UpdatePortin` use the same shape with their own
`requestType`. An `UpdatePortin` "success" can itself be `INPROGRESS` carrying a
due-date change: `"resultMsg": "PORTDUEDATECHANGENOTIFY-2025-04-17T19:24:00-07:00"`.

### AutoRenewNotification
```json
{
   "msisdn": "9899162000",
   "iccid": "890124000712058000",
   "imsi": "310240182058000",
   "accountId": "10540832921",
   "product": [
       {
           "productId": "NC_VODRILD_B",
           "messageCode": "Auto_Renewed",
           "usage": [
               {
                   "category": "VOICE",
                   "type": "DOMROAM",
                   "bucketValue": "1",
                   "bucketValueUnit": "MINUTE",
                   "bucketValueBefore": "0",
                   "bucketValueBeforeUnit": "MINUTE",
                   "renewalDateTime": "2024-07-31T03:03:15.000-07:00",
                   "autRenewalInfo": [ { "renewalInfo": [ { "autoRenew": true, "periodType": "M", "periodValue": 1, "renewalDay": "31" } ] } ]
               }
           ]
       }
   ],
   "requestType": "AutoRenewNotification"
}
```

### UsageNotification
```json
{
   "subscriberInfo": [
       {
           "msisdn": "5094389890",
           "iccid": "8901240187130335000",
           "imsi": "310240183033000",
           "accountId": "10540606000",
           "isMultiline": false,
           "subscriberStatus": "Active",
           "product": [
               {
                   "productId": "NC_DO_B",
                   "description": "thr1024kbps",
                   "usage": [
                       {
                           "limit": {
                               "category": "DATA", "type": "HOME", "bucketValue": "1.0", "bucketValueUnit": "MB",
                               "thresholds": [ { "thresholdType": "Tier3", "thresholdValue": "1.0", "behavior": "thr1024kbps" } ]
                           },
                           "used": "1.017", "unit": "MB", "remaining": "-17.0", "remainingUnit": "KB",
                           "currentBehavior": "thr1024kbps"
                       }
                   ]
               }
           ]
       }
   ],
   "requestType": "UsageNotification"
}
```
Usage quantities arrive as decimal strings. They are quantities, not money, but
they must still be parsed exactly (no float) before they reach mediation.

### PortoutValidation — synchronous, answered with a result code
```json
{
   "subscriber": { "msisdn": "9098964000", "iccid": "8901240187144820000" },
   "port": {
       "name": "FRANK NAPI",
       "ospAccountNumber": "1067387",
       "ospAccountPassword": "9710",
       "ospSubscriberAddress": { "street1": "BANDERA ST", "city": "MONTCLAIR", "state": "CA", "zip": "91763" }
   },
   "requestType": "PortoutValidation"
}
```
Reply:
```json
{ "Result": { "result": "7A", "resultMsg": "MDN_OK", "status": "SUCCESS" } }
```
`ospAccountPassword` is a customer secret (HIGHLY_RESTRICTED): never logged,
never stored in an event, compared and discarded.

Port-out validation response codes (what **we** answer):

| Code | Meaning | | Code | Meaning |
|---|---|---|---|---|
| 1B | WORK_LOAD | | 6L | REQ_REC_OUTSIDE_OF_BUS_HRS |
| 1C | NETWRK_SP_NOT_READY | | 6M | PORT_REQ_PEND_ANOTHER_LOC_PROV |
| 1E | END_USER_NOT_READY | | 6N | PORT_REQ_PEND_DUPLICATE_REQ |
| 1L | FRM_TIME_NOT_MET | | 6P | MDN_HAS_SRV_PROV_PORT_PROTECT |
| 1M | REQ_DATE_LESS_PUB_INT | | 6R | CARR_CANT_PROC_MULTI_LINE_REQ |
| 1N | DATE_AND_TIME_NOT_MET | | 7A | MDN_OK |
| 1P | OTHER_REASON | | 7B | ILLEGIBLE_FAX |
| 6A | MDN_NOT_FOUND | | 7C | PREPAY_MDN |
| 6B | SAME_NEW_OLD_NET_SP | | 7D | OUT_OF_SERVICE |
| 6C | CUST_INFO_NO_MATCH | | 8A | ACCOUNT_NUM_REQ_OR_INCORRECT |
| 6D | MDN_NOT_ACTIVE | | 8B | SSN_TAX_ID_REQ_OR_INCORRECT |
| 6E | DUE_DATE_NO_MATCH | | 8C | PASS_PIN_REQ_OR_INCORRECT |
| 6F | DUE_TIME_NO_MATCH | | 8D | ZIP_CODE_REQ_OR_INCORRECT |
| 6H | SYSTEM_OUTAGES | | 8E | FIRST_NAME_REQ_OR_INCORRECT |
| 6J | HIGH_VOL | | 8F | LAST_NAME_REQ_OR_INCORRECT |
| 6K | ADMIN_NUMBER_NOT_PORTABLE | | 8G | BUSINESS_NAME_REQ_OR_INCORRECT |

### PortoutDeactivation
```json
{
   "msisdn": "6165703000",
   "iccid": "8901240007144760200",
   "imsi": "310240000476020",
   "newServiceProviderId": "6214",
   "providerName": "AT&T Mobility",
   "requestType": "PortoutDeactivation"
}
```

### DeviceSwapNotification
```json
{ "msisdn": "9163066000", "iccid": "8901240007138419284", "imei": "868950000329739", "requestType": "DeviceSwapNotification" }
```

### RoamingNotification
```json
{ "msisdn": "4156200068", "iccid": "8901240180118313000", "roamingCountry": "CN", "timestamp": "2024-08-01T20:59:00-07:00", "requestType":"RoamingNotification" }
```

### SMSReplyNotification
```json
{ "msisdn": "4158089000", "serviceGrade": "SG11191", "shortCode": "1119", "messageType": "REST", "smsText": "EasyTouch U-100 Insulin Syringe with Needle, 31G 1cc 5/16-Inch (8mm)", "requestType": "SMSReplyNotification" }
```
`smsText` is subscriber content (RESTRICTED).

### BatchCompleteNotification / BatchBillingCodeNotification
```json
{
   " batchId": 928,
   "completionDateTime": "2026-01-30T02:25:20",
   " batchResults": { " totalSuccess": 5, " totalFailure": 0 },
   "requestType": " BatchCompleteNotification"
}
```
```json
{
   " batchId": 4,
   "completionDateTime": "2026-04-23T21:20:41",
   " batchResults": { " totalSuccess": 5, " totalFailure": 0 },
   "requestType": "BatchBillingCodeNotification"
}
```
`completionDateTime` carries no zone. ⛔ Confirm with MVNOC which zone it is in.
