package hotels

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

const entityTestKey = "ChYInb3Dn7D48odRGgovbS8wODBteGw4EAE"

func TestValidGoogleEntityKey(t *testing.T) {
	for _, key := range []string{entityTestKey, entityTestKey + "=", "ChoQ7p_Moej9_ubRARoNL2cvMTF5eWY2dGRkeRAC"} {
		if !ValidGoogleEntityKey(key) {
			t.Errorf("rejected entity key %q", key)
		}
	}
	for _, key := range []string{"", "/g/abc", "/m/abc", "ChIJaBc", "0xabc:0x123", "1234567", "https://www.google.com/travel", "not-an-entity", "ChkI-example-entity-key", entityTestKey + "\n", entityTestKey[:15], strings.Repeat("A", 2100)} {
		if ValidGoogleEntityKey(key) {
			t.Errorf("accepted non-entity reference %q", key)
		}
	}
}

func googleEntityTestEntry() []any {
	entry := make([]any, 48)
	entry[1], entry[9], entry[20] = "City Hotel", "0x123:0x456", entityTestKey
	entry[2] = []any{[]any{14.55, 121.02}, []any{[]any{[]any{"1 Main St"}}}, []any{"+1 555"}}
	entry[3] = []any{"4-star hotel", 4.0}
	entry[7] = []any{[]any{4.5, 11.0}, nil, nil, []any{
		[]any{[]any{[]any{"Great ", false}, []any{"wifi", true}}, []any{"https://example.com/avatar", 2.0, 2.0}, "Alice"},
		[]any{"Bob", 5.0, "Simple flat review with enough body text for a full paragraph."},
		[]any{[]any{[]any{"unknown", 0.0}}, []any{"https://example.org/avatar"}, "Ignore"},
	}}
	entry[10] = []any{[]any{[]any{"ignore", []any{[]any{"<b>Free Wi-Fi</b>"}, []any{"Pool &amp; spa"}, []any{"Free Wi-Fi"}}}}}
	entry[11] = []any{"Hotel description"}
	plan := func(price float64, cancel any) []any {
		return []any{nil, nil, cancel, nil, []any{nil, nil, nil, nil, price}}
	}
	p1 := []any{[]any{"One", 184.0, "/aclk?go"}, nil, []any{
		[]any{"Suite", nil, []any{plan(100, []any{true, "Dec 31", "11 PM"})}},
		[]any{"Double", nil, []any{plan(50, []any{false})}},
	}}
	p2 := []any{[]any{"Two", 180.0, "//example.com/other"}, []any{[]any{"Twin", nil, []any{plan(15, []any{true, "Dec 28", "11 PM"})}}}}
	headerOnly := []any{[]any{"No rates", 100.0, "/aclk?foo"}}
	entry[6] = []any{nil, []any{nil, nil, nil, "USD", []any{[]any{2027.0, 1.0, 1.0}, []any{2027.0, 1.0, 4.0}}}, []any{nil, nil, []any{headerOnly, p1, p2}}}
	return entry
}

func TestGoogleEntityDetailsOneOriginalRPC(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var envelope, payload []any
		if r.Method != http.MethodPost || json.Unmarshal([]byte(r.FormValue("f.req")), &envelope) != nil || googleRPCText(envelope, 0, 0, 0) != "AtySUc" || json.Unmarshal([]byte(googleRPCText(envelope, 0, 0, 1)), &payload) != nil {
			t.Errorf("unexpected property request %s", r.URL)
			http.Error(w, "wrong method", 400)
			return
		}
		if googleRPCText(payload, 2, 5) != entityTestKey || googleRPCText(payload, 1, 4, 0, 6) != "USD" || googleRPCNumber(payload, 1, 1, 0, 2, 0) != 2 || googleRPCNumber(payload, 1, 1, 0, 2, 1) != 12 || googleRPCNumber(payload, 1, 2, 1, 1, 2) != 3 {
			t.Errorf("wrong key, currency, child age bucket or dates: %v", payload)
		}
		inner, _ := json.Marshal([]any{googleEntityTestEntry()})
		_, _ = w.Write([]byte(")]}'\n\n"))
		_ = json.NewEncoder(w).Encode([]any{[]any{"wrb.fr", "AtySUc", string(inner), nil, nil, nil, "1"}})
	}))
	defer server.Close()
	client := newTestClient(server.URL)
	opts := HotelPriceOpts{CheckIn: "2027-01-01", CheckOut: "2027-01-04", Guests: 2, ChildrenAges: []int{6}, Currency: "EUR"}
	ctx := sources.WithUSDQuotes(context.Background())
	out, err := googleEntityDetails(ctx, client, entityTestKey, opts)
	if err != nil || calls.Load() != 1 {
		t.Fatalf("wanted only one direct RPC: %v, calls=%d", err, calls.Load())
	}
	if out["entity_key"] != entityTestKey || out["address"] != "1 Main St" || out["name"] != "City Hotel" || out["phone"] != "+1 555" || out["description"] != "Hotel description" || out["room_occupancy_verified"] != false || out["stay_price_verified"] != false {
		t.Fatalf("lost property fields: %+v", out)
	}
	prices, _ := out["prices"].([]models.ProviderPrice)
	if len(prices) != 2 || prices[0].Price != 15 || prices[0].ProviderURL != "" || prices[0].Currency != "USD" || prices[0].FreeCancellation == nil || !*prices[0].FreeCancellation || prices[1].Price != 50 || prices[1].ProviderURL != "https://www.google.com/aclk?go" || prices[1].LinkDurability != "expiring" || prices[1].FreeCancellation != nil || prices[1].TotalPrice != 0 {
		t.Fatalf("mismatched partner prices or terms: %+v", prices)
	}
	terms := out["provider_terms"].(map[string]any)
	one, two := terms["One"].(map[string]any), terms["Two"].(map[string]any)
	if two["cancellation"].(map[string]any)["free_until"] != "2026-12-28" || one["cancellation"].(map[string]any)["kind"] != "non_refundable" || one["room_name"] != "Double" {
		t.Fatalf("mixed cheaper rate with unrelated terms: %+v", terms)
	}
	reviews := out["reviews"].([]map[string]any)
	if out["reviews_status"] != "sample" || len(reviews) != 2 || reviews[0]["text"] != "Great wifi" || reviews[0]["rating"] != nil || reviews[0]["author"] != "Alice" || reviews[1]["rating"] != 5.0 {
		t.Fatalf("bad sample: %+v", reviews)
	}
	if labels := out["amenity_labels"].([]string); strings.Join(labels, ",") != "Free Wi-Fi,Pool & spa" {
		t.Fatalf("bad labels %+v", labels)
	}
	restricted, err := sources.With(ctx, []string{"booking"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := googleEntityDetails(restricted, client, entityTestKey, opts); err == nil {
		t.Fatal("ignored source scope")
	}
	for _, key := range []string{"", "/g/abc", "0x1:0x2", "123"} {
		if _, err := googleEntityDetails(ctx, client, key, opts); err == nil {
			t.Fatalf("accepted %q", key)
		}
	}
	for _, other := range []string{"/g/abc", "0x123:0x456", "ChYImeqn5sP5xYFQGgovbS8wOXJ0bXZ2EAE"} {
		opts.HotelID = other
		if _, err := googleEntityDetails(ctx, client, entityTestKey, opts); err == nil {
			t.Fatalf("accepted conflicting hotel ID %q", other)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("invalid refs or source scope sent another request")
	}
}

func TestGoogleEntityDetailsRejectMismatchedEvidence(t *testing.T) {
	entry := googleEntityTestEntry()
	opts := HotelSearchOptions{CheckIn: "2027-01-01", CheckOut: "2027-01-05", Currency: "USD", Guests: 2}
	for _, entries := range [][][]any{nil, {entry, entry}, {{nil, "no key"}}} {
		if _, err := googleEntityResult(entries, entityTestKey, opts); !errors.Is(err, models.ErrParseFailed) {
			t.Fatalf("accepted %d unmatched entities", len(entries))
		}
	}
	for _, bad := range []string{"ChYImeqn5sP5xYFQGgovbS8wOXJ0bXZ2EAE", entityTestKey + "==", "0x123:0x456"} {
		entry[20] = bad
		if _, err := googleEntityResult([][]any{entry}, entityTestKey, opts); !errors.Is(err, models.ErrParseFailed) {
			t.Fatalf("accepted wrong identifier %q", bad)
		}
	}
	entry[20] = entityTestKey
	out, err := googleEntityResult([][]any{entry}, entityTestKey, opts)
	if err != nil || out["prices"] != nil || out["prices_status"] != "date_mismatch" || out["name"] != "City Hotel" {
		t.Fatalf("wrong-window quote survived or static facts lost: %+v %v", out, err)
	}
	entry[6].([]any)[1] = nil
	out, err = googleEntityResult([][]any{entry}, entityTestKey, opts)
	if err != nil || out["price_currency_origin"] != "requested_only" || out["price_dates_echoed"] != false {
		t.Fatalf("assumptions lost: %+v %v", out, err)
	}
}

func TestGoogleEntityCancellationUsesStayYear(t *testing.T) {
	for _, tc := range []struct{ date, want string }{{"Dec 30", "2026-12-30"}, {"December 31, 2026", "2026-12-31"}, {"Jan 1", "2027-01-01"}, {"Feb 30", ""}, {"Yesterday", ""}} {
		if got := googleEntityDeadline(tc.date, "2027-01-02"); got != tc.want {
			t.Errorf("deadline %q = %q, want %q", tc.date, got, tc.want)
		}
	}
}

func TestGoogleEntityRoomLookupKeepsPriceAndTerms(t *testing.T) {
	var calls atomic.Int32
	useTestDefaultClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var envelope, payload []any
		if r.Method != http.MethodPost || json.Unmarshal([]byte(r.FormValue("f.req")), &envelope) != nil ||
			json.Unmarshal([]byte(googleRPCText(envelope, 0, 0, 1)), &payload) != nil || googleRPCText(payload, 2, 5) != entityTestKey {
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(400)
			return
		}
		inner, _ := json.Marshal([]any{googleEntityTestEntry()})
		_, _ = w.Write([]byte(")]}'\n\n"))
		_ = json.NewEncoder(w).Encode([]any{[]any{"wrb.fr", "AtySUc", string(inner), nil, nil, nil, "1"}})
	}))
	ctx, err := sources.With(WithHotelSearchCache(context.Background()), []string{"google_hotels"})
	if err != nil {
		t.Fatal(err)
	}
	refs := []models.SourceRef{{Source: "google_hotels", Namespace: GoogleEntityNamespace, ID: entityTestKey}}
	h := models.HotelResult{HotelID: entityTestKey, SourceRefs: refs}
	if NativeHotelID(h) != "" || GoogleRoomKey(ctx, h, 2) != "" || GoogleRoomKey(ctx, h, 1) != entityTestKey {
		t.Fatal("lost entity-only ID or unsupported room count")
	}
	opts := RoomSearchOptions{GoogleEntityKey: GoogleRoomKey(ctx, h, 1), CheckIn: "2027-01-01", CheckOut: "2027-01-04", Guests: 3, ChildrenAges: []int{6}, Rooms: 1, Currency: "USD"}
	for range 2 {
		av, err := GetRoomAvailabilityWithOpts(ctx, opts)
		if err != nil || len(av.Rooms) != 2 || av.Name != "City Hotel" || av.HotelID != entityTestKey {
			t.Fatalf("missing entity prices: %+v %v", av, err)
		}
		r := av.Rooms[1]
		if r.Name != "Double" || r.Provider != "One" || r.NightlyPrice != 50 || r.Refundable == nil || *r.Refundable || r.CancellationPolicy != "Non-refundable" ||
			r.PriceConfidence != models.PriceConfidenceUnverified || roomTypeToModelRoom(r).PriceConfidence != models.PriceConfidenceUnverified || hasVerifiedRoom(av.Rooms) {
			t.Fatalf("misrepresented Google minima: %+v", r)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("expected one lookup across both passes, got %d", calls.Load())
	}
}
