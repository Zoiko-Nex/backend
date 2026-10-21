package nexus

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"zoikonex/integration-ecosystem/internal/domain/guardrail"
	"zoikonex/integration-ecosystem/internal/domain/resultcode"
)

// Nexus asynchronous notifications (MVNOC Nexus Async Document v1.6,
// ZN-INT-IDD-001 Appendix A). This file is the only place their shapes appear.

// Notification is one parsed Nexus notification.
type Notification struct {
	RequestType           string
	ProviderTransactionID string
	BatchID               string
	Results               []resultcode.Result
	// Normalised is the body with keys and string values trimmed — the spec's
	// own samples carry stray spaces (" batchId", " Partner0002").
	Normalised map[string]any
	PortOut    *PortOutValidation
}

// PortOutValidation is the request another carrier makes, through Nexus, for
// one of our numbers. AccountPassword is HIGHLY_RESTRICTED: compared, never
// stored, logged or evented.
type PortOutValidation struct {
	MSISDN          string
	ICCID           string
	Name            string
	AccountNumber   string
	AccountPassword string
	ZIP             string
}

// Request types in the async spec v1.6.
const (
	RequestPortOutValidation = "PortoutValidation"
)

var knownRequestTypes = map[string]string{
	"ActivateSubscriber":           "activate_subscriber",
	"PortinMsisdn":                 "port_in",
	"PortinWithChangeMsisdn":       "port_in_with_change_msisdn",
	"UpdatePortin":                 "update_port_in",
	"AutoRenewNotification":        "auto_renewal",
	"UsageNotification":            "usage_threshold",
	"PortoutValidation":            "port_out_validation",
	"PortoutDeactivation":          "port_out_deactivation",
	"DeviceSwapNotification":       "device_swap",
	"RoamingNotification":          "roaming",
	"SMSReplyNotification":         "sms_reply",
	"BatchCompleteNotification":    "batch_activation_complete",
	"BatchBillingCodeNotification": "batch_billing_code_complete",
}

// ErrNotJSON is a notification body that is not a JSON object.
var ErrNotJSON = errors.New("notification is not a JSON object")

// ParseNotification reads a notification body.
func ParseNotification(body []byte) (Notification, error) {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(body)))
	dec.UseNumber()
	var root any
	if dec.Decode(&root) != nil {
		return Notification{}, ErrNotJSON
	}
	obj, ok := trimAll(root).(map[string]any)
	if !ok {
		return Notification{}, ErrNotJSON
	}
	n := Notification{
		RequestType:           firstString(obj, "requestType"),
		ProviderTransactionID: firstString(obj, "partner-transaction-id", "partnerTransactionId"),
		BatchID:               firstString(obj, "batchId"),
		Normalised:            obj,
	}
	n.Results, _ = ExtractResults(body)
	if n.RequestType == RequestPortOutValidation {
		sub, _ := obj["subscriber"].(map[string]any)
		port, _ := obj["port"].(map[string]any)
		addr, _ := port["ospSubscriberAddress"].(map[string]any)
		n.PortOut = &PortOutValidation{
			MSISDN:          firstString(sub, "msisdn"),
			ICCID:           firstString(sub, "iccid"),
			Name:            firstString(port, "name"),
			AccountNumber:   firstString(port, "ospAccountNumber"),
			AccountPassword: firstString(port, "ospAccountPassword"),
			ZIP:             firstString(addr, "zip"),
		}
	}
	return n, nil
}

// Known reports whether the request type is in the async spec.
func (n Notification) Known() bool { _, ok := knownRequestTypes[n.RequestType]; return ok }

// EventName is the canonical event published for a notification.
func (n Notification) EventName() string {
	if slug, ok := knownRequestTypes[n.RequestType]; ok {
		return "integration.nexus." + slug + ".received.v1"
	}
	return "integration.nexus.unknown_notification.received.v1"
}

// keep is a field allowlist: a key maps to nil (keep the value, provided it is
// not an object or array) or to the allowlist for the object — or for each
// object in the array — it holds.
type keep map[string]keep

var (
	resultFields     = keep{"result": nil, "resultMsg": nil, "status": nil}
	subscriberFields = keep{"msisdn": nil, "iccid": nil, "accountId": nil,
		"isMultiline": nil, "result": resultFields}
	// portFields answer one of our port requests.
	portFields = keep{"subscriber": subscriberFields, "requestType": nil,
		"partner-transaction-id": nil, "partnerTransactionId": nil}
	batchFields = keep{"batchId": nil, "completionDateTime": nil, "requestType": nil,
		"batchResults": keep{"totalSuccess": nil, "totalFailure": nil}}
)

// storedFields is, per request type, everything this integration stores of a
// notification: the fields Appendix A shows it carrying, minus what must never
// be kept. A field not listed — including one MVNOC adds later, or a known one
// spelt differently — is dropped and only its path is recorded. Notably:
// port-out validations keep no account number, password, name or address; an
// SMS reply keeps a digest and length of its text, not the text; no IMSI is
// kept; and an MSISDN or ICCID is kept only as a keyed HMAC and last four
// digits (see pseudonymise).
var storedFields = map[string]keep{
	"ActivateSubscriber":     portFields,
	"PortinMsisdn":           portFields,
	"PortinWithChangeMsisdn": portFields,
	"UpdatePortin":           portFields,
	"AutoRenewNotification": {"msisdn": nil, "iccid": nil, "accountId": nil, "requestType": nil,
		"product": keep{"productId": nil, "messageCode": nil, "usage": keep{
			"category": nil, "type": nil, "bucketValue": nil, "bucketValueUnit": nil,
			"bucketValueBefore": nil, "bucketValueBeforeUnit": nil, "renewalDateTime": nil,
			"autRenewalInfo": keep{"renewalInfo": keep{"autoRenew": nil, "periodType": nil, "periodValue": nil, "renewalDay": nil}},
		}}},
	"UsageNotification": {"requestType": nil, "subscriberInfo": keep{
		"msisdn": nil, "iccid": nil, "accountId": nil, "isMultiline": nil, "subscriberStatus": nil,
		"product": keep{"productId": nil, "description": nil, "usage": keep{
			"limit": keep{"category": nil, "type": nil, "bucketValue": nil, "bucketValueUnit": nil,
				"thresholds": keep{"thresholdType": nil, "thresholdValue": nil, "behavior": nil}},
			"used": nil, "unit": nil, "remaining": nil, "remainingUnit": nil, "currentBehavior": nil,
		}},
	}},
	RequestPortOutValidation: {"subscriber": keep{"msisdn": nil, "iccid": nil}, "requestType": nil},
	"PortoutDeactivation": {"msisdn": nil, "iccid": nil, "newServiceProviderId": nil,
		"providerName": nil, "requestType": nil},
	"DeviceSwapNotification":       {"msisdn": nil, "iccid": nil, "imei": nil, "requestType": nil},
	"RoamingNotification":          {"msisdn": nil, "iccid": nil, "roamingCountry": nil, "timestamp": nil, "requestType": nil},
	"SMSReplyNotification":         {"msisdn": nil, "serviceGrade": nil, "shortCode": nil, "messageType": nil, "requestType": nil},
	"BatchCompleteNotification":    batchFields,
	"BatchBillingCodeNotification": batchFields,
}

// unknownTypeFields is what is kept of a notification type this integration
// does not know: how to route it, not what it says.
var unknownTypeFields = keep{"requestType": nil, "partner-transaction-id": nil, "partnerTransactionId": nil, "batchId": nil}

// Stored is the notification as it may be persisted: only allowlisted fields,
// plus "_omitted" — the paths of everything dropped, so a new field shows up
// without its value ever being stored. h keys subscriber identifiers; without
// it only their last four digits are kept.
func (n Notification) Stored(h *guardrail.Hasher) []byte {
	fields, ok := storedFields[n.RequestType]
	if !ok {
		fields = unknownTypeFields
	}
	var omitted []string
	out := project(n.Normalised, fields, "", &omitted)
	pseudonymise(out, h)
	if text, ok := n.Normalised["smsText"].(string); ok && n.RequestType == "SMSReplyNotification" {
		sum := sha256.Sum256([]byte(text))
		out["smsTextSha256"] = hex.EncodeToString(sum[:])
		out["smsTextLength"] = utf8.RuneCountInString(text)
	}
	if len(omitted) > 0 {
		sort.Strings(omitted)
		out["_omitted"] = slices.Compact(omitted)
	}
	body, _ := json.Marshal(out)
	return body
}

// EventPayload is the notification as other domains may see it: the stored
// projection, without the bookkeeping of what was dropped.
func (n Notification) EventPayload(h *guardrail.Hasher) map[string]any {
	var out map[string]any
	_ = json.Unmarshal(n.Stored(h), &out) // Stored always marshals a map
	delete(out, "_omitted")
	return out
}

// subscriberIdentifiers are the fields that name a subscriber, by the type the
// platform hashes them under.
var subscriberIdentifiers = map[string]guardrail.IdentifierType{
	"msisdn": guardrail.IdentifierMSISDN,
	"iccid":  guardrail.IdentifierICCID,
}

// pseudonymise replaces every MSISDN and ICCID, at any depth, with <field>Hmac
// and <field>Last4 — the form test subscribers and the invocation ledger use,
// so a notification can still be matched to a subscriber the platform knows.
// The space of phone numbers is small enough that a plain value, or a plain
// hash, would be read back by anyone holding the row or the event.
func pseudonymise(obj map[string]any, h *guardrail.Hasher) {
	for k, v := range obj {
		if t, ok := subscriberIdentifiers[k]; ok {
			delete(obj, k)
			raw, isString := v.(string)
			if !isString {
				continue
			}
			value := guardrail.Normalize(t, raw)
			if len(value) >= 4 {
				obj[k+"Last4"] = value[len(value)-4:]
			}
			if h != nil {
				if key, err := h.Key(guardrail.SubscriberRef{Type: t, Value: raw}); err == nil {
					obj[k+"Hmac"] = key.HMAC
				}
			}
			continue
		}
		switch t := v.(type) {
		case map[string]any:
			pseudonymise(t, h)
		case []any:
			for _, el := range t {
				if m, ok := el.(map[string]any); ok {
					pseudonymise(m, h)
				}
			}
		}
	}
}

// project copies the allowlisted part of obj. Paths are recorded without array
// indexes, so an omitted field is listed once however many elements carry it.
func project(obj map[string]any, fields keep, prefix string, omitted *[]string) map[string]any {
	out := make(map[string]any, len(fields))
	for k, v := range obj {
		path := prefix + k
		sub, listed := fields[k]
		if !listed {
			*omitted = append(*omitted, path)
			continue
		}
		switch t := v.(type) {
		case map[string]any:
			if sub == nil {
				*omitted = append(*omitted, path)
				continue
			}
			out[k] = project(t, sub, path+".", omitted)
		case []any:
			items := make([]any, 0, len(t))
			for _, el := range t {
				m, isObj := el.(map[string]any)
				switch {
				case isObj && sub != nil:
					items = append(items, project(m, sub, path+".", omitted))
				case !isObj && sub == nil:
					items = append(items, el)
				default:
					*omitted = append(*omitted, path)
				}
			}
			out[k] = items
		default:
			if sub != nil {
				// An object was expected; a bare value is not what was reviewed.
				*omitted = append(*omitted, path)
				continue
			}
			out[k] = v
		}
	}
	return out
}

// Ack is the reply the spec expects for every notification but port-out
// validation: {"Timestamp":"YYYYMMDDHHmmZ","message":"success"}.
func Ack(now time.Time) []byte {
	out, _ := json.Marshal(map[string]string{
		"Timestamp": now.UTC().Format("200601021504") + "Z",
		"message":   "success",
	})
	return out
}

// portOutDescriptions are the response codes the spec lists for port-out
// validation answers (Appendix A).
var portOutDescriptions = map[string]string{
	"1B": "WORK_LOAD", "1C": "NETWRK_SP_NOT_READY", "1E": "END_USER_NOT_READY",
	"1L": "FRM_TIME_NOT_MET", "1M": "REQ_DATE_LESS_PUB_INT", "1N": "DATE_AND_TIME_NOT_MET",
	"1P": "OTHER_REASON", "6A": "MDN_NOT_FOUND", "6B": "SAME_NEW_OLD_NET_SP",
	"6C": "CUST_INFO_NO_MATCH", "6D": "MDN_NOT_ACTIVE", "6E": "DUE_DATE_NO_MATCH",
	"6F": "DUE_TIME_NO_MATCH", "6H": "SYSTEM_OUTAGES", "6J": "HIGH_VOL",
	"6K": "ADMIN_NUMBER_NOT_PORTABLE", "6L": "REQ_REC_OUTSIDE_OF_BUS_HRS",
	"6M": "PORT_REQ_PEND_ANOTHER_LOC_PROV", "6N": "PORT_REQ_PEND_DUPLICATE_REQ",
	"6P": "MDN_HAS_SRV_PROV_PORT_PROTECT", "6R": "CARR_CANT_PROC_MULTI_LINE_REQ",
	"7A": "MDN_OK", "7B": "ILLEGIBLE_FAX", "7C": "PREPAY_MDN", "7D": "OUT_OF_SERVICE",
	"8A": "ACCOUNT_NUM_REQ_OR_INCORRECT", "8B": "SSN_TAX_ID_REQ_OR_INCORRECT",
	"8C": "PASS_PIN_REQ_OR_INCORRECT", "8D": "ZIP_CODE_REQ_OR_INCORRECT",
	"8E": "FIRST_NAME_REQ_OR_INCORRECT", "8F": "LAST_NAME_REQ_OR_INCORRECT",
	"8G": "BUSINESS_NAME_REQ_OR_INCORRECT",
}

// ValidPortOutCode reports whether a code is one the spec lists.
func ValidPortOutCode(code string) bool { _, ok := portOutDescriptions[code]; return ok }

// PortOutAnswer is the synchronous reply to a port-out validation. The spec
// shows only the approval ({"result":"7A","resultMsg":"MDN_OK","status":
// "SUCCESS"}); the status for any other code is not documented, and FAILURE is
// used until MVNOC confirms it (open item in ZN-INT-IDD-001 §13).
func PortOutAnswer(code string) []byte {
	status := "FAILURE"
	if code == "7A" {
		status = "SUCCESS"
	}
	out, _ := json.Marshal(map[string]any{"Result": map[string]string{
		"result": code, "resultMsg": portOutDescriptions[code], "status": status,
	}})
	return out
}

// trimAll trims every key and every string value, recursively.
func trimAll(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			out[strings.TrimSpace(k)] = trimAll(val)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i := range t {
			out[i] = trimAll(t[i])
		}
		return out
	case string:
		return strings.TrimSpace(t)
	default:
		return v
	}
}
