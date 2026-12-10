package travelmcp

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestOpenBNBReviewCountDistinguishesUnknownFromZero(t *testing.T) {
	for _, tc := range []struct {
		raw  any
		want *int
	}{{nil, nil}, {0, ptr(0)}, {12, ptr(12)}} {
		row, ok := mapOpenBNB(map[string]any{"id": "12", "name": "Flat", "reviewCount": tc.raw}, hotelRequest())
		if !ok || !reflect.DeepEqual(row.SourceDetails[0].ReviewCount, tc.want) {
			t.Fatalf("review count %v lost in source details: %+v", tc.raw, row.SourceDetails)
		}
	}
}

func TestOpenBNBCommunityFiltersAndDatedAlternatives(t *testing.T) {
	req := hotelRequest()
	req.PlaceID = "place-123"
	req.NELat, req.NELng, req.SWLat, req.SWLng = ptr(5.0), ptr(-175.0), ptr(0.0), ptr(170.0)
	req.HostLanguages = []string{"en", "fil"}
	req.GuestFavorite, req.PrivateBathroom, req.Luxe = true, true, true
	req.Infants, req.Pets, req.MinReviewCount, req.MaxTotalPrice = 1, 2, 15, ptr(400.0)
	req.Amenities, req.MinRating = []string{"wifi", "pool"}, 9
	req.TargetResults, req.MaxPages = 10, 2
	req.DiscoverPartialStays, req.MinPartialNights, req.MaxPartialSearches, req.DateFlexibilityDays = true, 2, 3, 7
	req.Sort, req.SortOrder = "nights_covered", "asc"
	var calls atomic.Int32
	fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_search": func(args map[string]any) any {
		calls.Add(1)
		for k, want := range map[string]any{
			"placeId": "place-123", "ne_lat": 5.0, "ne_lng": -175.0, "sw_lat": 0.0, "sw_lng": 170.0,
			"hostLanguages": []any{"en", "fil"}, "guestFavorite": true, "luxe": true, "privateBathroom": true,
			"minReviewCount": 15.0, "minRating": 4.5, "infants": 1.0, "pets": 2.0, "maxTotalPrice": 400.0, "currency": "USD",
			"targetResults": 10.0, "maxPages": 2.0, "sortBy": "nights_covered", "sortOrder": "asc",
			"dateFlexibilityDays": 7.0, "discoverPartialStays": true, "minPartialNights": 2.0, "maxPartialSearches": 3.0,
		} {
			if !reflect.DeepEqual(args[k], want) {
				t.Errorf("wire %s: got %v want %v", k, args[k], want)
			}
		}
		stay := func(kind, in, out string, covered, price int) map[string]any {
			return map[string]any{
				"id": "100", "name": "Condo", "url": "https://www.airbnb.com/rooms/100",
				"pricing":      map[string]any{"checkin": in, "checkout": out, "datesMatchPrice": true, "currency": "USD", "stayTotal": price},
				"availability": map[string]any{"matchType": kind, "label": "Stay " + in, "coveredRequestedNights": covered},
				"amenityMatch": map[string]any{"status": "reported", "relaxed": []string{"pool"}, "notReportedRelaxed": []string{"wifi"}},
			}
		}
		return map[string]any{
			"searchResults": []any{
				stay("alternative_dates", "2027-01-26", "2027-01-30", 0, 180),
				stay("partial_stay", "2027-01-22", "2027-01-24", 2, 100),
				stay("exact_dates", req.CheckIn, req.CheckOut, 4, 320),
			},
			"autoPagination": map[string]any{"pagesFetched": 2, "nextCursor": "provider+", "stopReason": "page_limit"},
			"partialStayDiscovery": map[string]any{"completedSearches": 3, "unsearchedWindows": 2, "allWindowsSearched": false,
				"searches": []any{map[string]any{"checkin": "2027-01-22", "status": "completed", "searchUrl": "private"}}},
			"ratingFilter":       map[string]any{"minReviewCount": 15, "excludedResults": 2},
			"totalPriceFilter":   map[string]any{"applied": true, "maxTotalPrice": 400},
			"availabilityFilter": map[string]any{"partialStayResults": 1},
			"sorting":            map[string]any{"sortBy": "nights_covered", "sortOrder": "asc", "scope": "fetched_results"},
		}
	}})
	rows, st, meta := SearchHotelsWithMetadata(context.Background(), "openbnb", req)
	if calls.Load() != 1 || st.Status != models.StatusPartial || len(rows) != 1 || st.Results != 1 || meta == nil || len(meta.Alternatives) != 2 {
		t.Fatalf("search calls=%d rows=%+v status=%+v meta=%+v", calls.Load(), rows, st, meta)
	}
	if q := rows[0].Sources[0]; q.Availability != "exact_dates" || q.TotalPrice != 320 || q.Infants != 1 || q.Pets != 2 {
		t.Fatalf("lost dated quote or occupancy: %+v", q)
	}
	alt, partial := meta.Alternatives[0].Sources[0], meta.Alternatives[1].Sources[0]
	if alt.Availability != "alternative_dates" || alt.CoveredRequestedNights == nil || *alt.CoveredRequestedNights != 0 ||
		partial.Availability != "partial_stay" || partial.CoveredRequestedNights == nil || *partial.CoveredRequestedNights != 2 ||
		partial.AvailabilityLabel != "Stay 2027-01-22" || partial.NightlyPrice != 50 || partial.RequestedCheckIn != req.CheckIn {
		t.Fatalf("lost date coverage or price units: %+v %+v", alt, partial)
	}
	d := rows[0].SourceDetails[0]
	if d.AmenityMatchStatus != "reported" || !reflect.DeepEqual(d.RelaxedAmenities, []string{"pool"}) || len(d.Amenities)+len(rows[0].Amenities) > 0 {
		t.Fatalf("relaxation must not verify any amenities: %+v", d)
	}
	m := meta.Metadata
	if m["next_cursor"] != "provider+" || number(object(m["auto_pagination"])["pages_fetched"]) != 2 ||
		object(m["partial_stay_discovery"])["all_windows_searched"] != false ||
		number(object(m["rating_filter"])["excluded_results"]) != 2 || object(m["total_price_filter"])["applied"] != true ||
		number(object(m["availability_filter"])["partial_stay_results"]) != 1 || object(m["sorting"])["sort_by"] != "nights_covered" {
		t.Fatalf("metadata: %+v", m)
	}
	encoded, _ := json.Marshal(m)
	generic, _ := json.Marshal(st)
	if strings.Contains(string(encoded), "private") || strings.Contains(string(generic), "provider+") {
		t.Errorf("provider diagnostics in a public response: %s %s", encoded, generic)
	}
}

func TestOpenBNBManualContinuationOnEmptyPage(t *testing.T) {
	req := hotelRequest()
	req.Cursor, req.MaxTotalPrice = "page-B", ptr(0.0)
	fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_search": func(args map[string]any) any {
		if args["cursor"] != req.Cursor || args["maxTotalPrice"] != 0.0 || args["targetResults"] != nil || args["maxPages"] != nil || args["discoverPartialStays"] != nil {
			t.Errorf("one page expected, retain zero budget: %+v", args)
		}
		return map[string]any{"searchResults": []any{}, "paginationInfo": map[string]any{"pageCursors": []string{"page-A", "page-B", "page-C"}}}
	}})
	rows, st, meta := SearchHotelsWithMetadata(context.Background(), "openbnb", req)
	if len(rows) != 0 || st.Status != models.StatusOK || meta == nil || meta.Metadata["next_cursor"] != "page-C" {
		t.Fatalf("lost continuation: %+v metadata=%+v", st, meta)
	}
}

func TestOpenBNBExplicitSortingAndContinuation(t *testing.T) {
	req := hotelRequest()
	req.TargetResults, req.Cursor = 23, "airbnb-token"
	for _, order := range []struct{ by, direction, want string }{
		{"nightly_price", "desc", "desc"}, {"total_price", "", "asc"}, {"total_price", "desc", "desc"},
		{"rating", "asc", "asc"}, {"review_count", "", "desc"}, {"nights_covered", "", "desc"}, {"recommended", "", ""},
	} {
		req.Sort, req.SortOrder = order.by, order.direction
		args := openBNBSearchArgs(req)
		if args["sortBy"] != order.by || text(args, "sortOrder") != order.want || args["cursor"] != req.Cursor || args["targetResults"] != 23 || args["maxTotalPrice"] != nil {
			t.Errorf("sort/continuation: %+v", args)
		}
	}
}

func TestOpenBNBContinuationDoesNotLoop(t *testing.T) {
	for _, response := range []map[string]any{
		{"paginationInfo": map[string]any{"pageCursors": []any{"first", "second", "first"}}},
		{"paginationInfo": map[string]any{"pageCursors": []any{"first", "third"}}},
		{"autoPagination": map[string]any{"nextCursor": "second"}},
		{"autoPagination": map[string]any{"stopReason": "repeated_cursor"}, "paginationInfo": map[string]any{"pageCursors": []any{"second", "third"}}},
	} {
		if next := openBNBNextCursor(response, "second"); next != "" {
			t.Errorf("unsafe continuation %q for %+v", next, response)
		}
	}
}

func TestOpenBNBRejectsContradictoryDates(t *testing.T) {
	req := hotelRequest()
	for _, kind := range []string{"partial_stay", "alternative_dates", "exact_dates"} {
		row := map[string]any{"id": "100", "name": "Home", "availability": map[string]any{"matchType": kind},
			"pricing": map[string]any{"checkin": req.CheckIn, "checkout": "2027-01-20", "stayTotal": 250}}
		if _, ok := mapOpenBNB(row, req); ok {
			t.Errorf("invalid dates accepted for %s", kind)
		}
	}
}

func TestOpenBNBEnrichmentChecksInfantsAndPets(t *testing.T) {
	req := hotelRequest()
	req.Infants, req.Pets = 1, 2
	h := models.HotelResult{SourceRefs: []models.SourceRef{{Source: "openbnb", Namespace: "airbnb", ID: "100"}}}
	fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_listing_details": func(args map[string]any) any {
		if args["infants"] != 1.0 || args["pets"] != 2.0 {
			t.Errorf("lost occupancy: %+v", args)
		}
		return map[string]any{"listingId": "100", "listing": map[string]any{
			"booking": map[string]any{"source": "airbnb_dated_quote", "quoteStatus": "checked", "datesVerified": true, "requestedCheckin": req.CheckIn, "requestedCheckout": req.CheckOut,
				"guests": map[string]any{"adults": 2, "children": 0, "infants": 1, "pets": 0}, "available": true, "pricingStatus": "quoted",
				"pricing": map[string]any{"stayTotal": 180, "currency": "USD", "checkin": req.CheckIn, "checkout": req.CheckOut}}}}
	}})
	got, err := EnrichHotel(context.Background(), "openbnb", h, req)
	if err != nil || len(got.RoomTypes) != 0 || len(got.Sources) != 0 {
		t.Fatalf("accepted a quote for the wrong party: %+v %v", got, err)
	}
}

func TestOpenBNBIncompleteDiscoveryHidesRawErrors(t *testing.T) {
	req := hotelRequest()
	req.DiscoverPartialStays = true
	fixtureSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_search": func(args map[string]any) any {
		return map[string]any{
			"searchResults": []any{map[string]any{"id": "8", "name": "Home", "availability": map[string]any{"matchType": "partial_stay"},
				"pricing": map[string]any{"checkin": "2027-01-22", "checkout": "2027-01-24", "currency": "USD", "stayTotal": 100}}},
			"partialStayDiscovery": map[string]any{"failedSearches": 1, "searches": []any{map[string]any{"status": "failed", "error": "private diagnostic"}}},
		}
	}})
	rows, st, meta := SearchHotelsWithMetadata(context.Background(), "openbnb", req)
	if len(rows) != 0 || st.Status != models.StatusPartial || meta == nil || len(meta.Alternatives) != 1 {
		t.Fatalf("partial discovery: %+v %+v", rows, st)
	}
	data, _ := json.Marshal(meta)
	if strings.Contains(string(data)+st.Error, "private diagnostic") {
		t.Fatal("private diagnostic escaped")
	}
}
