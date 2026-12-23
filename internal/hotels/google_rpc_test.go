package hotels

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// Upstream request examples at the revision named in GOOGLE_HOTELS_LICENSE.txt.
// These are offline protocol tests. Production entity keys are validated before dispatch.
func TestGoogleRPCRequestGoldens(t *testing.T) {
	b, err := os.ReadFile("testdata/google_rpc_requests.json")
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]any
	if err := json.Unmarshal(b, &golden); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, query, key string
		opts             HotelSearchOptions
	}{
		{"minimal", "tokyo hotels", "", HotelSearchOptions{}},
		{"dates_only", "paris, france hotels", "", HotelSearchOptions{CheckIn: "2026-09-01", CheckOut: "2026-09-04"}},
		{"kitchen_sink", "new york hotels", "", HotelSearchOptions{
			CheckIn: "2026-07-22", CheckOut: "2026-07-26", Guests: 5, ChildrenAges: []int{7, 12}, Currency: "EUR",
			Sort: "price", Amenities: []string{"pool", "wifi"}, Brands: []string{"HILTON"}, Stars: 4, MinPrice: 100, MaxPrice: 300,
			MinRating: 8, FreeCancellation: true, EcoCertified: true, SpecialOffers: true,
		}},
		{"special_offers_no_rating", "london hotels", "", HotelSearchOptions{SpecialOffers: true}},
		{"price_max_only", "rome hotels", "", HotelSearchOptions{MaxPrice: 150}},
		{"four_seasons_bare_brand", "miami hotels", "", HotelSearchOptions{Brands: []string{"Four Seasons"}}},
		{"pinned_location", "hotels", "", HotelSearchOptions{CheckIn: "2026-09-01", CheckOut: "2026-09-04", GooglePin: &GooglePlacePin{KGMID: "/m/05qtj", FID: "0x479f8e1:0x8c92a1", Name: "Paris"}}},
		{"one_adult", "berlin hotels", "", HotelSearchOptions{Guests: 1}},
		{"sort_highest_rating", "sydney hotels", "", HotelSearchOptions{Sort: "rating", MinRating: 9}},
		{"relevance_sort_is_null", "oslo hotels", "", HotelSearchOptions{Sort: "recommended"}},
		{"vacation_rentals", "lake tahoe cabins", "", HotelSearchOptions{PropertyType: "vacation_rental"}},
		{"detail_mode", "hotels", "ChkI-example-entity-key", HotelSearchOptions{CheckIn: "2026-07-22", CheckOut: "2026-07-26"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Preserve upstream relevance fixtures; implicit searches now request price.
			if tc.opts.Sort == "" {
				tc.opts.Sort = "recommended"
			}
			payload, err := googleRPCPayload(tc.query, tc.opts, tc.key)
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
			want, _ := json.Marshal(golden[tc.name])
			if string(got) != string(want) {
				t.Fatalf("request %s, expected %s", got, want)
			}
			if tc.name == "minimal" {
				encoded, err := googleRPCEncode(payload)
				if err != nil || "f.req="+encoded != golden["_encoded_minimal_body"] {
					t.Fatalf("wrong envelope: %s, err=%v", encoded, err)
				}
			}
		})
	}
}

func TestGoogleRPCImplicitSortRequestsLowestPrice(t *testing.T) {
	if got := googleRPCSort(HotelSearchOptions{}); got != 3 {
		t.Fatalf("implicit RPC sort = %v, want price ascending", got)
	}
}

func TestGoogleRPCRouteAndFilters(t *testing.T) {
	for _, opts := range []HotelSearchOptions{
		{}, {Sort: "rating"}, {Sort: "price", DefaultSort: true}, {Sort: "recommended"},
		{Sort: "review_count"}, {Sort: "review_count", SortOrder: "asc"}, {Brands: []string{"Hyatt"}},
		{SpecialOffers: true}, {PropertyType: "villa"}, {MustHaveWifi: true}, {MealPlan: true}, {Amenities: []string{"ev_charger"}},
	} {
		if !GoogleRPCSearch(opts) {
			t.Errorf("missing RPC route for %+v", opts)
		}
		opts.Rooms = 2
		if GoogleRPCSearch(opts) {
			t.Errorf("multiroom route used one-room RPC for %+v", opts)
		}
	}
	for _, opts := range []HotelSearchOptions{
		{Sort: "price"}, {Sort: "total_price"}, {Sort: "nightly_price"}, {MaxPages: 2}, {MaxPrice: 120},
		{Amenities: []string{"washer"}}, {Scope: SearchScopeProperty}, {googleLookup: true},
		{MaxDistanceKm: 5}, {PropertyType: "hostel"}, {Guests: 13},
	} {
		if GoogleRPCSearch(opts) {
			t.Errorf("wrong route for %+v", opts)
		}
	}
	for _, tc := range []struct {
		key, dir string
		want     any
	}{
		{"price", "asc", 3}, {"total_price", "asc", 3}, {"nightly_price", "asc", 3}, {"rating", "desc", 8}, {"review_count", "desc", 13},
		{"price", "desc", nil}, {"rating", "asc", nil}, {"review_count", "asc", nil}, {"stars", "desc", nil}, {"recommended", "", nil},
	} {
		if got := googleRPCSort(HotelSearchOptions{Sort: tc.key, SortOrder: tc.dir}); got != tc.want {
			t.Errorf("%s %s = %v, want %v", tc.key, tc.dir, got, tc.want)
		}
	}
	opts := HotelSearchOptions{Amenities: sources.ListAmenities("google_hotels"), MustHaveWifi: true, MealPlan: true}
	want := []int{1, 4, 5, 6, 7, 8, 9, 10, 11, 12, 15, 19, 22, 35, 40, 52, 53, 61}
	ids := googleRPCAmenityIDs(opts)
	slices.Sort(ids)
	if !slices.Equal(ids, want) {
		t.Errorf("wrong amenity IDs: %v", ids)
	}
	for _, bad := range []HotelSearchOptions{
		{Rooms: 2}, {Guests: 13}, {Guests: 1, ChildrenAges: []int{3}}, {Guests: 2, ChildrenAges: []int{-1}},
		{Guests: 2, ChildrenAges: []int{18}}, {Stars: 6}, {GooglePin: &GooglePlacePin{Name: "incomplete"}}, {Brands: []string{"unknown"}},
		{CheckIn: "2027-06-02", CheckOut: "2027-06-01"},
	} {
		if _, err := googleRPCPayload("hotels", bad, ""); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

const googleRPCExampleKey = "ChYInb3Dn7D48odRGgovbS8wODBteGw4EAE"

func googleRPCExample() []any {
	entry := make([]any, 26)
	entry[1] = "Example Hotel"
	entry[2] = []any{[]any{40.7, -73.9}, []any{[]any{1.0, "4.3"}, []any{2.0, "4.2"}, []any{3.0, "4.9"}}, []any{"3:00 PM", "11:00 AM"}, []any{"Park", nil, []any{[]any{0.0, "4 min"}}}}
	entry[3] = []any{"4-star hotel", 4.0}
	entry[5] = []any{"https://example.org/front.jpg", "https://example.org/lobby.jpg"}
	entry[6] = []any{nil, []any{[]any{350.0, 0.0}, nil, nil, "USD", []any{[]any{2027.0, 9.0, 10.0}, []any{2027.0, 9.0, 13.0}}}, []any{nil, []any{"$90", nil, 89.99, nil, 90.0}}}
	entry[7] = []any{[]any{4.2, 18.0}, []any{[]any{[]any{5.0, 50.0, 9.0}}}}
	entry[9] = "0x89c258f61de5cd2f:0x510fcbc303f0de9d"
	entry[10] = []any{[]any{true, 35.0}, []any{false, 6.0}, []any{true, 40.0}}
	entry[11] = []any{"Rooms with air conditioning. Pool is closed."}
	entry[12] = []any{"https://example.org/front.jpg"}
	entry[20] = googleRPCExampleKey
	entry[25] = "6376045022105150238"
	return entry
}

func TestGoogleRPCSearchIntegration(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		var envelope, payload []any
		if r.Method != http.MethodPost || json.Unmarshal([]byte(r.FormValue("f.req")), &envelope) != nil || googleRPCText(envelope, 0, 0, 0) != "AtySUc" || googleRPCText(envelope, 0, 0, 3) != "1" || json.Unmarshal([]byte(googleRPCText(envelope, 0, 0, 1)), &payload) != nil {
			t.Error("expected a Google Hotels search POST")
			w.WriteHeader(400)
			return
		}
		if googleRPCAt(payload, 2, 5) != nil || googleRPCNumber(payload, 1, 4, 0, 4) != 13 || googleRPCNumber(payload, 1, 4, 0, 7, 0, 0) != 37 || googleRPCNumber(payload, 1, 4, 0, 0, 0) != 35 || googleRPCNumber(payload, 1, 4, 5) != 1 || googleRPCNumber(payload, 1, 4, 4) != 8 {
			t.Errorf("missing list filters: %+v", payload)
		}
		if googleRPCNumber(payload, 1, 1, 0, 2, 0) != 0 || googleRPCNumber(payload, 1, 1, 0, 3, 0) != 13 || googleRPCNumber(payload, 1, 2, 1, 5, 1) != 2 {
			t.Errorf("lost party: %+v", payload)
		}
		duplicate := googleRPCExample()
		duplicate[9], duplicate[1] = nil, "Same key without FID"
		inner, _ := json.Marshal(map[string]any{"group": []any{googleRPCExample(), duplicate}})
		_, _ = w.Write([]byte(")]}'\n\n"))
		_ = json.NewEncoder(w).Encode([]any{[]any{"wrb.fr", "AtySUc", string(inner), nil, nil, nil, "1"}})
	}))
	defer srv.Close()
	opts := HotelSearchOptions{CheckIn: "2027-09-10", CheckOut: "2027-09-13", Currency: "USD", Guests: 4, ChildrenAges: []int{1, 16}, Rooms: 1,
		Sources: []string{"google_hotels"}, Sort: "review_count", Amenities: []string{"wifi"}, Brands: []string{"HYATT"}, SpecialOffers: true,
		MinRating: 8.3, CenterLat: 40.7, CenterLon: -73.9, MaxDistanceKm: 5, MaxPages: 3}
	result, err := SearchHotelsWithClient(context.Background(), batchexec.NewTestClient(srv.URL), "New York", opts)
	if err != nil || count.Load() != 1 || len(result.Hotels) != 1 {
		t.Fatalf("got %+v, err %v, calls %d", result, err, count.Load())
	}
	if len(result.ProviderStatuses) != 1 || result.ProviderStatuses[0].Reason != "google_filtered_batch" || GoogleRadiusApplied(opts.MaxDistanceKm, result.ProviderStatuses) {
		t.Fatalf("bad coverage %+v", result.ProviderStatuses)
	}
	h := result.Hotels[0]
	if h.Name != "Example Hotel" || h.Rating != 4.2 || h.RatingScale != 5 || h.ReviewCount != 18 || h.Stars != 4 || !slices.Equal(h.Amenities, []string{"air_conditioning", "wifi"}) {
		t.Fatalf("wrong listing %+v", h)
	}
	if h.Price != 90 || h.Currency != "USD" || h.NightlyPrice != 0 || h.TotalPrice != 0 || len(h.Sources) != 1 {
		t.Fatalf("misstated display price %+v", h)
	}
	q := h.Sources[0]
	if q.CheckIn != opts.CheckIn || q.CheckOut != opts.CheckOut || q.Adults == nil || *q.Adults != 2 || !slices.Equal(q.ChildrenAges, opts.ChildrenAges) || !slices.Contains(q.Warnings, models.PriceWarningUnknownHotelUnit) {
		t.Fatalf("wrong stay evidence %+v", q)
	}
	refs := map[string]string{}
	for _, ref := range h.SourceRefs {
		if ref.Source != "google_hotels" {
			t.Fatalf("secondary provider %+v", ref)
		}
		refs[ref.Namespace] = ref.ID
	}
	if refs[GoogleEntityNamespace] != googleRPCExampleKey || refs["google_kgmid"] != "/m/080mxl8" || refs["google_hotel_id"] != h.HotelID || refs["google_numeric_id"] != "6376045022105150238" {
		t.Fatalf("wrong refs %+v", refs)
	}
	if len(h.SourceDetails) != 1 || len(h.SourceDetails[0].ImageURLs) != 2 || h.ImageURL == "" {
		t.Fatalf("lost images %+v", h.SourceDetails)
	}
	var metadata map[string]any
	if err := json.Unmarshal(h.SourceDetails[0].Details, &metadata); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"check_in_time", "check_out_time", "rating_histogram", "rating_categories", "nearby"} {
		if metadata[key] == nil {
			t.Errorf("missing %s in %+v", key, metadata)
		}
	}
}

func TestGoogleRPCMissingPriceAndProtocolDrift(t *testing.T) {
	entry := googleRPCExample()
	entry[6].([]any)[2] = nil
	entry[3], entry[9] = nil, nil
	if len(googleRPCFind(entry)) != 1 {
		t.Fatal("lost starless hotel without a FID")
	}
	h := googleRPCRow(entry, HotelSearchOptions{})
	if h.Price != 0 || len(h.Sources) != 0 {
		t.Fatalf("reported the search ceiling as a price %+v", h)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]any{[]any{"wrb.fr", "AtySUc", "[123]", nil, nil, nil, "1"}})
	}))
	defer srv.Close()
	_, err := googleRPCSearchPage(context.Background(), batchexec.NewTestClient(srv.URL), "city", HotelSearchOptions{SpecialOffers: true})
	if !errors.Is(err, models.ErrParseFailed) {
		t.Fatalf("protocol drift was reported as zero results: %v", err)
	}
}

func TestGoogleRPCOrganicEntityKeyPreservesHTMLPrice(t *testing.T) {
	entry := googleRPCExample()
	list := []any{[]any{nil, map[string]any{"397419284": []any{entry}}}}
	data := []any{[]any{[]any{[]any{nil, list}}}}
	rows := tagHotelSource(extractOrganicHotels(data, "USD"), "google_hotels")
	if len(rows) != 1 || len(rows[0].SourceRefs) != 0 || NativeHotelID(rows[0]) != entry[9] {
		t.Fatalf("default HTML detail route changed: %+v", rows)
	}
	models.PrepareHotelStayPrices(rows, "2027-09-10", "2027-09-13", 2, nil, 1)
	if q := rows[0].Sources[0]; q.NightlyPrice != 90 || q.TotalPrice != 270 {
		t.Fatalf("changed HTML price basis: %+v", q)
	}
	entry[9] = nil
	if got := extractOrganicHotels(data, "USD"); len(got) != 1 || len(got[0].SourceRefs) == 0 || got[0].SourceRefs[0].ID != googleRPCExampleKey || NativeHotelID(got[0]) != "" {
		t.Fatalf("failed to preserve entity for an ID-less organic hotel: %+v", got)
	}
	entry[20] = "not-a-valid-key"
	if got := extractOrganicHotels(data, "USD"); len(got) != 1 || len(got[0].SourceRefs) != 0 || NativeHotelID(got[0]) != "" {
		t.Fatalf("invalid entity was exposed: %+v", got)
	}
}
