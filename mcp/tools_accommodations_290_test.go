package mcp

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestAccommodationCandidateLimitBounds(t *testing.T) {
	cases := []struct {
		name      string
		requested int
		available int
		want      int
	}{
		{"default when unset", 0, 20, 20},
		{"negative coerced to default", -3, 20, 20},
		{"honours explicit request", 3, 20, 3},
		{"all available", 50, 20, 20},
		{"allow ninth", 9, 20, 9},
		{"clamped to available", 8, 4, 4},
		{"no hotels means no lookups", 5, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := accommodationCandidateLimit(tc.requested, tc.available); got != tc.want {
				t.Fatalf("accommodationCandidateLimit(%d, %d) = %d, want %d", tc.requested, tc.available, got, tc.want)
			}
		})
	}
}

func TestHandleSearchAccommodationsCapsRoomLookupCallCount(t *testing.T) {
	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)

	origSearchHotels := searchHotelsFunc
	origRooms := getRoomAvailabilityWithOptsFunc
	t.Cleanup(func() {
		searchHotelsFunc = origSearchHotels
		getRoomAvailabilityWithOptsFunc = origRooms
	})

	// 20 Google properties, each carrying a hotel_id and no provider room
	// inventory, so every selected candidate must do a live room lookup.
	const available = 20
	searchHotelsFunc = func(_ context.Context, _ string, _ hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		out := make([]models.HotelResult, available)
		for i := range out {
			out[i] = models.HotelResult{
				Name:         fmt.Sprintf("Hotel %02d", i),
				HotelID:      fmt.Sprintf("/g/11test%02d", i),
				Price:        100 + float64(i),
				Currency:     "EUR",
				PropertyType: "hotel",
			}
		}
		return &models.HotelSearchResult{Success: true, Count: available, Hotels: out}, nil
	}

	run := func(t *testing.T, maxCandidates int, wantCap int) {
		var calls atomic.Int64
		getRoomAvailabilityWithOptsFunc = func(_ context.Context, _ hotels.RoomSearchOptions) (*hotels.RoomAvailability, error) {
			calls.Add(1)
			return &hotels.RoomAvailability{}, nil
		}
		args := map[string]any{
			"location":  "Paris",
			"check_in":  futureDateAfter(30),
			"check_out": futureDateAfter(32),
			"adults":    2,
			"currency":  "eur",
		}
		if maxCandidates > 0 {
			args["max_candidates"] = maxCandidates
		}
		if _, _, err := handleSearchAccommodations(context.Background(), args, nil, nil, nil); err != nil {
			t.Fatalf("handleSearchAccommodations: %v", err)
		}
		if got := int(calls.Load()); got != wantCap {
			t.Fatalf("room lookups = %d, want %d (cap must bound calls)", got, wantCap)
		}
	}

	t.Run("oversized request uses all properties", func(t *testing.T) { run(t, 50, 20) })
	t.Run("explicit cap remains 5 on no matches", func(t *testing.T) { run(t, 5, 5) })
	t.Run("default checks all", func(t *testing.T) { run(t, 0, 20) })
}

func TestAccommodationOslobDiscovery(t *testing.T) {
	rows := make([]models.HotelResult, 45)
	for i := range rows {
		rows[i] = models.HotelResult{Name: fmt.Sprintf("Oslob %02d", i), Price: 22, Currency: "USD", Sources: []models.PriceSource{{Provider: "trivago", Price: 22, NightlyPrice: 22, Currency: "USD", PriceBasis: models.PriceBasisRoomNightly}}}
	}
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	stubHotelSearch(t, rows)
	args := map[string]any{"min_price": 0, "max_price": 10000, "location": "Oslob", "check_in": futureDateAfter(30), "check_out": futureDateAfter(33), "adults": 2, "rooms": 1, "sources": []string{"trivago"}, "max_distance": 30}
	for _, strict := range []bool{false, true} {
		args["must_have_wifi"] = strict
		_, v, err := handleSearchAccommodations(t.Context(), args, nil, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		r := v.(accommodationSearchResponse)
		if r.CandidateCount != 45 || r.BookingReadyCount != 0 || r.MatchingCount != 0 || r.FinalTripCostReadyCount != 0 {
			t.Fatalf("candidates=%d matching=%d ready=%d", r.CandidateCount, r.MatchingCount, r.BookingReadyCount)
		}
		if strict {
			if len(r.Offers) > 0 || len(r.RejectedOffers) == 0 {
				t.Fatal("required amenity lost")
			}
		} else if len(r.Offers) == 0 || len(r.RejectedOffers) > 0 || r.Offers[0].CriteriaMatched || r.Offers[0].BookingReadyStatus || len(r.Offers[0].UnknownCriteria) == 0 {
			t.Fatal("expected unverified property prices without rejections")
		}
	}

	delete(args, "must_have_wifi")
	for _, scope := range [][]string{{"trivago"}, {"trivago", "pricewin", "hotelscombined"}, nil} {
		delete(args, "sources")
		if scope != nil {
			args["sources"] = scope
		}
		compact := len(scope) != 1
		args["compact"] = compact
		got := callGroundTool(t, "search_accommodations", args)
		seen := map[string]map[string]bool{"offers": {}, "candidates": {}}
		for step := 0; ; step++ {
			if compact {
				assertCompactLimits(t, got)
			} else {
				assertSearchResultUnder200K(t, got)
			}
			body := replyBody(t, got)
			if bodyInt(body, "matching_count") > 0 || bodyInt(body, "booking_ready_count") > 0 {
				t.Fatal("property estimate became a verified match")
			}
			if step > 12 || got.isError || body["page_unavailable"] == true {
				t.Fatalf("page %d: %v", step, got.errText)
			}
			for section, field := range map[string]string{"offers": "property_name", "candidates": "name"} {
				names := rowNames(body, section, field)
				if compact {
					for _, row := range compactSectionRows(got.userText, section) {
						names = append(names, row[field])
					}
				}
				for _, name := range names {
					if name == "" || seen[section][name] {
						t.Fatalf("duplicate or blank %s: %s", section, name)
					}
					seen[section][name] = true
				}
			}
			token := argString(body, "next_page_token")
			if token == "" {
				break
			}
			got = callGroundTool(t, "travel", map[string]any{"intent": "search_page", "params": map[string]any{"page_token": token}})
		}
		for section, names := range seen {
			if len(names) != len(rows) {
				t.Fatalf("compact=%v %s got %d want %d", compact, section, len(names), len(rows))
			}
		}
	}
}

func TestAccommodationDistinctPropertyEstimates(t *testing.T) {
	h := models.HotelResult{Name: "Cottages", SourceRefs: []models.SourceRef{{Source: "trivago", Namespace: "trivago_accommodation", ID: "1"}}}
	room := hotels.RoomType{Name: "Property lead-in rate", MatchConfidence: models.RoomInventoryMatchPropertyLevelOnly}
	a := offerIDForRoomGroup(h, room)
	h.SourceRefs[0].ID = "2"
	if a == offerIDForRoomGroup(h, room) {
		t.Fatal("different provider listings shared a rate ID")
	}
}
