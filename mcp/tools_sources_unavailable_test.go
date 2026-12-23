package mcp

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

// Exercise the real domain pipelines: a missing MCP config must preserve
// machine-readable provider evidence and must not trigger native fan-out.
func TestMCPSourceUnavailableKeepsStructuredEvidence(t *testing.T) {
	t.Setenv("TRVL_MCP_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	t.Setenv("TRVL_NO_GEO", "1")
	cases := []struct {
		name, source string
		handler      ToolHandler
		args         map[string]any
	}{
		{"flights", "go2trip", handleSearchFlights, map[string]any{"origin": "HEL", "destination": "LHR", "departure_date": "2099-04-11"}},
		{"ground", "virail", handleSearchGround, map[string]any{"from": "Berlin", "to": "Prague", "date": "2099-04-11"}},
		{"hotels", "openbnb", handleSearchHotels, map[string]any{"min_price": 0, "max_price": 10000, "location": "Paris", "check_in": "2099-04-11", "check_out": "2099-04-13"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.args["sources"] = []any{tc.source}
			content, structured, err := NewServer().wrapHandler("search_"+tc.name, tc.handler)(context.Background(), tc.args, nil, nil, nil)
			if err != nil {
				t.Fatalf("provider outcome became a tool error: %v", err)
			}
			if len(content) == 0 || structured == nil {
				t.Fatal("missing explanatory content or structured outcome")
			}
			raw, err := json.Marshal(structured)
			if err != nil {
				t.Fatal(err)
			}
			var response struct {
				Success          bool                    `json:"success"`
				ProviderStatuses []models.ProviderStatus `json:"provider_statuses"`
				Completeness     models.Completeness     `json:"completeness"`
			}
			if err := json.Unmarshal(raw, &response); err != nil {
				t.Fatal(err)
			}
			if response.Success || response.Completeness.MayClaimExhaustive() {
				t.Fatalf("unverified inventory was presented as complete: %s", raw)
			}
			found := false
			for _, status := range response.ProviderStatuses {
				if status.ID == tc.source {
					found = true
					if status.Status != models.StatusNotConfigured {
						t.Fatalf("missing config status lost: %+v", status)
					}
				}
			}
			if !found {
				t.Fatalf("source evidence missing: %s", raw)
			}
		})
	}
}

func TestMCPSourceReferenceKindRoundTrip(t *testing.T) {
	ref, err := hotelSourceRef(map[string]any{"source_ref": map[string]any{
		"source": "pricewin", "id": "opaque-rate", "namespace": "booking", "kind": "rate",
	}})
	if err != nil || ref.Kind != "rate" || ref.ID != "opaque-rate" {
		t.Fatalf("source kind lost: %+v %v", ref, err)
	}
	properties := sourceReferenceSchema()["properties"].(map[string]any)
	if _, exists := properties["kind"]; !exists {
		t.Fatal("source ref output schema omitted kind")
	}
}

func TestMCPDetailRoomsKeepDistinctCancellationAndReferences(t *testing.T) {
	refundable, nonrefundable := true, false
	room := hotels.RoomType{Name: "Double", Provider: "pricewin", Currency: "EUR", Price: 100, Refundable: &nonrefundable, SourceRefs: []models.SourceRef{{Source: "pricewin", ID: "rate-basic", Kind: "rate"}}}
	flex := room
	flex.Refundable = &refundable
	flex.SourceRefs = []models.SourceRef{{Source: "pricewin", ID: "rate-flex", Kind: "rate"}}
	got := mergeDetailAndSearchInventoryRooms([]hotels.RoomType{room}, []hotels.RoomType{room, flex})
	if len(got) != 2 || got[1].SourceRefs[0].ID != "rate-flex" || got[1].Refundable == nil || !*got[1].Refundable {
		t.Fatalf("same price collapsed distinct room offers: %#v", got)
	}
}
