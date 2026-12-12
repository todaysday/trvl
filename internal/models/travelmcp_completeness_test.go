package models

import "testing"

func TestTravelMCPUnavailableSourcesCannotClaimExhaustive(t *testing.T) {
	for _, status := range []string{StatusNotConfigured, StatusNotAuthorized, StatusDisabled} {
		t.Run(status, func(t *testing.T) {
			got := ComputeCompleteness([]ProviderStatus{{ID: "go2trip", Status: status}})
			if got.State != CompletenessBlocked || got.Queried != 0 || got.MayClaimExhaustive() {
				t.Fatalf("an unqueried source claimed complete: %+v", got)
			}
		})
	}
	for _, statuses := range [][]ProviderStatus{
		{{ID: "native", Status: StatusSkipped, Reason: "route_not_served"}},
		{{ID: "native", Status: StatusOK, Results: 1}, {ID: "optional", Status: StatusNotConfigured}},
	} {
		if got := ComputeCompleteness(statuses); got.State != CompletenessComplete {
			t.Errorf("inactive optional sources changed successful native coverage: %+v", got)
		}
	}
}

func TestTravelMCPUnsupportedSourcesNeedAnActualAnswer(t *testing.T) {
	unsupported := ProviderStatus{ID: "openbnb", Status: StatusSkipped, Reason: ReasonUnsupported}
	for _, statuses := range [][]ProviderStatus{
		{unsupported},
		{unsupported, {ID: "google_hotels", Status: StatusSkipped, Reason: ReasonUnsupported}},
		{unsupported, {ID: "native", Status: StatusSkipped, Reason: "not_selected"}},
	} {
		if got := ComputeCompleteness(statuses); got.State != CompletenessBlocked || got.Queried != 0 || got.MayClaimExhaustive() {
			t.Errorf("unsupported-only request claimed complete: %+v", got)
		}
	}
	for _, statuses := range [][]ProviderStatus{
		{{ID: "native", Status: StatusSkipped, Reason: ReasonRouteNotServed}},
		{{ID: "native", Status: StatusSkipped, Reason: "not_selected"}},
		{unsupported, {ID: "native", Status: StatusCheckedNoHit}},
	} {
		if got := ComputeCompleteness(statuses); got.State != CompletenessComplete {
			t.Errorf("route/selection skip or definitive answer changed: %+v", got)
		}
	}
	if got := ComputeCompleteness([]ProviderStatus{{ID: "partial", Status: StatusPartial, Reason: ReasonUnsupported, Results: 2}}); got.State != CompletenessPartial {
		t.Errorf("partial answer became blocked: %+v", got)
	}
}
