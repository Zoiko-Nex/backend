package nexus

import (
	"context"
	"errors"
	"os"
	"testing"

	pc "zoikonex/integration-ecosystem/internal/domain/providercontract"
)

func TestUsageReadNeedsBothIdentifiers(t *testing.T) {
	a := New(nil)
	_, err := a.Build(context.Background(), pc.OpSubscriberUsage, &pc.SubscriberUsageRequest{Subscriber: pc.SubscriberRef{MSISDN: "5553335555"}})
	var ce *pc.Error
	if !errors.As(err, &ce) || ce.Code != pc.ErrCodeInvalidRequest {
		t.Fatalf("msisdn only: %v", err)
	}
	call, err := a.Build(context.Background(), pc.OpSubscriberUsage, &pc.SubscriberUsageRequest{
		Subscriber: pc.SubscriberRef{MSISDN: "5553335555", ICCID: "89012401871155566664"}})
	if err != nil || call.OperationName != opSubscriberUsage {
		t.Fatalf("%+v %v", call, err)
	}
}

// The fixture is the live DriverX answer of 2026-12-18 with placeholder
// identifiers, plus one bucket whose scope and unit Nexus has never sent.
func TestUsageIsReadInCanonicalTerms(t *testing.T) {
	body, err := os.ReadFile("testdata/subscriber_usage_success.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := parse(t, New(nil), pc.OpSubscriberUsage, 200, string(body))
	if err != nil {
		t.Fatal(err)
	}
	u := got.(*pc.SubscriberUsageResponse)
	if u.Subscriber.MSISDN != "5553335555" || len(u.Buckets) != 7 || u.ReadAt.IsZero() {
		t.Fatalf("%+v", u)
	}
	byRef := map[string]pc.UsageBucket{}
	for _, b := range u.Buckets {
		byRef[b.ProviderReference] = b
	}
	roamData := byRef["NC_DIR_B"]
	if roamData.Category != pc.UsageData || roamData.Scope != pc.ScopeInternationalRoaming ||
		roamData.Limit != (pc.Quantity{Amount: "6", Unit: "GB"}) || roamData.Used != (pc.Quantity{Amount: "511.857", Unit: "MB"}) ||
		roamData.Remaining != (pc.Quantity{Amount: "5.5", Unit: "GB"}) || roamData.AutoRenew || roamData.ExpiresAt == nil || roamData.Blocked {
		t.Fatalf("international roaming data %+v", roamData)
	}
	homeData := byRef["NC_DO_B"]
	if homeData.Scope != pc.ScopeHome || !homeData.AutoRenew || homeData.ExpiresAt != nil || homeData.Used.Amount != "0" {
		t.Fatalf("home data %+v", homeData)
	}
	sms := byRef["NC_SODRILD_B"]
	if sms.Category != pc.UsageSMS || sms.Scope != pc.ScopeHomeAndDomesticRoam || sms.Used != (pc.Quantity{Amount: "1", Unit: "MESSAGE"}) {
		t.Fatalf("sms %+v", sms)
	}
	unknown := byRef["TEST_UNKNOWN"]
	if unknown.Scope != pc.ScopeUnmapped || unknown.Used.Unit != pc.ScopeUnmapped {
		t.Fatalf("an unknown scope or unit must be UNMAPPED, not guessed: %+v", unknown)
	}
}
