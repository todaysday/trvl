package mcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func getDetailsRequest(t *testing.T, s *Server, args map[string]any, status string) map[string]any {
	t.Helper()
	text, result, failed := callTool(t, s, "get_details", args)
	if failed || result["status"] != status {
		t.Fatalf("get_details(%+v) expected %s, got %+v (%s)", args, status, result, text)
	}
	return result
}

func TestGetDetailsStateless(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	old := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = old })
	in, out := futureDateAfter(30), futureDateAfter(33)
	gh := models.SourceRef{Source: "google_hotels", Namespace: googleEntityNS, ID: "ChYInb3Dn7D48odRGgovbS8wODBteGw4EAE"}
	pw := models.SourceRef{Source: "pricewin", Namespace: "booking", URL: directBookingURL}
	var google, booking atomic.Int32
	originalGoogle := googleEntityDetails
	t.Cleanup(func() { googleEntityDetails = originalGoogle })
	googleEntityDetails = func(ctx context.Context, key string, o hotels.HotelPriceOpts) (map[string]any, error) {
		if sources.ContextKey(ctx) != "google_hotels" || key != gh.ID || o.CheckIn != in || o.CheckOut != out || o.Guests != 3 || o.Currency != "USD" || !reflect.DeepEqual(o.ChildrenAges, []int{7, 11}) {
			t.Errorf("wrong RPC args %s %+v", key, o)
		}
		google.Add(1)
		return map[string]any{"description": gh.Source, "refundable": false, "reviews_status": "sample"}, nil
	}
	sourceHotelDetailsFunc = func(ctx context.Context, source, kind string, p map[string]any) (any, error) {
		if sources.ContextKey(ctx) != source || kind != "rooms" || p["check_in"] != in || p["check_out"] != out || p["currency"] != "USD" || p["adults"] != 3 || p["rooms"] != 1 || !reflect.DeepEqual(p["children_ages"], []int{7, 11}) {
			t.Errorf("wrong request for %s, scope=%s kind=%s params=%+v", source, sources.ContextKey(ctx), kind, p)
		}
		switch {
		case source == pw.Source && p["url"] == pw.URL && p["namespace"] == pw.Namespace:
			booking.Add(1)
		default:
			t.Errorf("unexpected detail request %q %+v", source, p)
		}
		return map[string]any{"description": source, "refundable": false}, nil
	}

	for _, tc := range []struct {
		nested                  bool
		selected                []string
		wantGoogle, wantBooking int32
	}{
		{true, []string{"google_hotels", "pricewin"}, 1, 1},
		{false, []string{"pricewin"}, 0, 1},
	} {
		google.Store(0)
		booking.Store(0)
		args := map[string]any{"category": "hotels", "check_in": in, "check_out": out, "adults": 3, "rooms": 1, "children_ages": []int{7, 11}}
		if tc.nested {
			args = map[string]any{"detail_params": args}
		}
		// The same property URL can carry different attribution parameters.
		otherLink := models.SourceRef{Source: "pricewin", Namespace: "Booking.com", URL: "https://www.booking.com/hotel/ph/seaview.html?aid=second"}
		args["source_refs"] = []models.SourceRef{pw, gh, pw, otherLink}
		args["sources"] = tc.selected
		result := getDetailsRequest(t, NewServer(), args, "ok")
		rows, _ := result["results"].([]any)
		if len(rows) != len(tc.selected) || google.Load() != tc.wantGoogle || booking.Load() != tc.wantBooking {
			t.Fatalf("selected %v: calls google_hotels=%d pricewin=%d rows=%+v", tc.selected, google.Load(), booking.Load(), rows)
		}
		seen := map[string]bool{}
		for _, raw := range rows {
			row, _ := raw.(map[string]any)
			ref, _ := row["source_ref"].(map[string]any)
			source, _ := ref["source"].(string)
			details, _ := row["details"].(map[string]any)
			if seen[source] || source == "" || row["status"] != "ok" || details["description"] != source || details["refundable"] != false {
				t.Fatalf("wrong or duplicate detail result %+v", row)
			}
			seen[source] = true
		}
	}
}

func TestGetDetailsSearchRoundTrip(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	oldSearch, oldDetails := searchHotelsFunc, sourceHotelDetailsFunc
	t.Cleanup(func() { searchHotelsFunc, sourceHotelDetailsFunc = oldSearch, oldDetails })
	in, out := futureDateAfter(30), futureDateAfter(33)
	ref := models.SourceRef{Source: "pricewin", Namespace: "booking", URL: directBookingURL}
	var searches, fetches atomic.Int32
	searchHotelsFunc = func(context.Context, string, hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		searches.Add(1)
		h := models.HotelResult{Name: "Grand", HotelID: "hotel-1", SourceRefs: []models.SourceRef{ref}, Price: 125, Currency: "USD"}
		return &models.HotelSearchResult{Success: true, Count: 1, Hotels: []models.HotelResult{h}}, nil
	}
	sourceHotelDetailsFunc = func(_ context.Context, source, _ string, p map[string]any) (any, error) {
		fetches.Add(1)
		if source != ref.Source || p["url"] != ref.URL || p["check_in"] != in || p["check_out"] != out || p["adults"] != 3 || p["rooms"] != 2 || !reflect.DeepEqual(p["children_ages"], []int{6}) || p["currency"] != "USD" {
			t.Errorf("lost stay details: %s %+v", source, p)
		}
		return map[string]any{"description": "Grand"}, nil
	}
	args := map[string]any{
		"compact": false, "min_price": 0, "max_price": 10000, "location": "Cebu", "check_in": in, "check_out": out, "guests": 4, "children_ages": []int{6}, "rooms": 2, "sources": []string{ref.Source},
	}
	text, search, failed := callTool(t, NewServer(), "search_hotels", args)
	rows, _ := search["hotels"].([]any)
	if failed || len(rows) != 1 || search["detail_params"] == nil {
		t.Fatalf("search_hotels: %+v (%s)", search, text)
	}
	card := rows[0].(map[string]any)
	id := argString(card, "detail_id")
	if id == "" || card["source_refs"] == nil {
		t.Fatalf("missing detail handles: %+v", card)
	}
	// A new MCP process can use the ID without running another city search.
	byID := map[string]any{"detail_id": id}
	getDetailsRequest(t, NewServer(), byID, "ok")
	if searches.Load() != 1 || fetches.Load() != 1 {
		t.Fatalf("searches=%d detail requests=%d", searches.Load(), fetches.Load())
	}
	// Age just the referenced row. Original search data must still work.
	idle := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(filepath.Join(os.Getenv("TRVL_DETAIL_CACHE_DIR"), id), idle, idle); err != nil {
		t.Fatal(err)
	}
	getDetailsRequest(t, NewServer(), byID, "expired")
	if fetches.Load() != 1 {
		t.Fatal("unknown ID triggered a provider request")
	}
	getDetailsRequest(t, NewServer(), map[string]any{"detail_params": search["detail_params"], "source_refs": card["source_refs"]}, "ok")
	if searches.Load() != 1 || fetches.Load() != 2 {
		t.Fatalf("searches=%d detail requests=%d", searches.Load(), fetches.Load())
	}

	// A failed cache write must not hide a card or issue a broken ID.
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRVL_DETAIL_CACHE_DIR", blocked)
	text, search, failed = callTool(t, NewServer(), "search_hotels", args)
	rows, _ = search["hotels"].([]any)
	if failed || len(rows) != 1 || search["detail_params"] == nil {
		t.Fatalf("search without cache: %+v (%s)", search, text)
	}
	card = rows[0].(map[string]any)
	if card["detail_id"] != nil || card["source_refs"] == nil {
		t.Fatalf("bad detail handles after write failure: %+v", card)
	}
	getDetailsRequest(t, NewServer(), map[string]any{"detail_params": search["detail_params"], "source_refs": card["source_refs"]}, "ok")
	if searches.Load() != 2 || fetches.Load() != 3 {
		t.Fatalf("searches=%d detail requests=%d", searches.Load(), fetches.Load())
	}
}

func TestGetDetailsTransport(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	old := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = old })
	sourceHotelDetailsFunc = func(context.Context, string, string, map[string]any) (any, error) {
		t.Error("transport reference triggered a hotel lookup")
		return nil, travelmcp.ErrUnsupported
	}
	for category, source := range map[string]string{"flights": "go2trip", "ground": "12go", "cars": "skyscanner"} {
		ref := map[string]any{"source": source, "id": "fixture"}
		args := map[string]any{"category": category}
		if category == "flights" {
			args["source_ref"] = ref
		} else {
			args["source_refs"] = []any{ref}
		}
		getDetailsRequest(t, NewServer(), args, "unsupported")
		refs := []any{ref}
		id := NewServer().saveDetail(map[string]any{
			"detail_params": map[string]any{"category": category}, "source_refs": refs,
			"search_snapshot": map[string]any{"source_refs": refs, "name": source},
		})
		reply := getDetailsRequest(t, NewServer(), map[string]any{"detail_id": id}, "unsupported")
		snapshot, _ := reply["search_snapshot"].(map[string]any)
		if snapshot["name"] != source {
			t.Fatalf("lost %s snapshot: %+v", category, reply)
		}
	}
}

func TestGetDetailsStatus(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	old := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = old })
	var calls atomic.Int32
	sourceHotelDetailsFunc = func(_ context.Context, source, _ string, p map[string]any) (any, error) {
		calls.Add(1)
		switch source {

		case "openbnb":
			return nil, travelmcp.ErrUnsupported
		}
		return map[string]any{"description": "Grand"}, nil
	}
	oldGoogle := googleEntityDetails
	t.Cleanup(func() { googleEntityDetails = oldGoogle })
	googleEntityDetails = func(context.Context, string, hotels.HotelPriceOpts) (map[string]any, error) {
		calls.Add(1)
		return nil, errors.New("provider unavailable")
	}
	a := models.SourceRef{Source: "google_hotels", Namespace: googleEntityNS, ID: "ChYInb3Dn7D48odRGgovbS8wODBteGw4EAE"}
	b := models.SourceRef{Source: "google_hotels", Namespace: googleEntityNS, ID: "ChYImeqn5sP5xYFQGgovbS8wOXJ0bXZ2EAE"}
	c := models.SourceRef{Source: "pricewin", Namespace: "booking", URL: directBookingURL}
	d := models.SourceRef{Source: "openbnb", Namespace: "airbnb", ID: "123"}
	for _, tc := range []struct {
		refs   []models.SourceRef
		status string
		n      int32
	}{
		{[]models.SourceRef{a}, "error", 1},
		{[]models.SourceRef{a, c}, "partial", 2},
		{[]models.SourceRef{d}, "unsupported", 1},
		{[]models.SourceRef{{Source: "expedia", ID: "123"}}, "unsupported", 0},
		{[]models.SourceRef{a, b}, "ambiguous", 0},
	} {
		calls.Store(0)
		got := getDetailsRequest(t, NewServer(), map[string]any{
			"category": "hotels", "check_in": futureDateAfter(30), "check_out": futureDateAfter(33), "source_refs": tc.refs,
		}, tc.status)
		if calls.Load() != tc.n {
			t.Fatalf("status=%s calls=%d, expected %d", tc.status, calls.Load(), tc.n)
		}
		if tc.status == "error" || tc.status == "partial" {
			rows, _ := got["results"].([]any)
			var foundError bool
			for _, raw := range rows {
				row, _ := raw.(map[string]any)
				ref, _ := row["source_ref"].(map[string]any)
				if ref["source"] == a.Source && row["status"] == "error" && row["error"] != nil && row["details"] == nil {
					foundError = true
				}
			}
			if !foundError || len(rows) != len(tc.refs) {
				t.Fatalf("missing per-source outcome %+v", got)
			}
		}
	}
}

func TestGetDetailsMergedGallery(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	dir := t.TempDir()
	t.Setenv("TRVL_DETAIL_CACHE_DIR", dir)
	oldSearch, oldDetails := searchHotelsFunc, sourceHotelDetailsFunc
	t.Cleanup(func() { searchHotelsFunc, sourceHotelDetailsFunc = oldSearch, oldDetails })
	in, out := futureDateAfter(24), futureDateAfter(27)
	hc := models.SourceRef{Source: "hotelscombined", Namespace: "hotelscombined_hotel", ID: "321",
		URL: fmt.Sprintf("https://www.hotelscombined.com/hotels/Grand,City-p1-h321-details/%s/%s/2adults", in, out)}
	bnb := models.SourceRef{Source: "openbnb", Namespace: "airbnb", ID: "123", URL: "https://www.airbnb.com/rooms/123"}
	searchHotelsFunc = func(context.Context, string, hotels.HotelSearchOptions) (*models.HotelSearchResult, error) {
		row := models.HotelResult{
			Name: "Grand", HotelID: "hotel-1", SourceRefs: []models.SourceRef{hc, bnb}, Price: 100, Currency: "USD",
			ImageURL:      "https://img.example.com/cover.jpg",
			SourceDetails: []models.HotelSourceDetails{{Source: "hotelscombined", ImageURLs: []string{"https://gallery.example.com/preview.jpg"}}},
		}
		return &models.HotelSearchResult{Success: true, Count: 1, Hotels: []models.HotelResult{row}}, nil
	}
	text, search, failed := callTool(t, NewServer(), "search_hotels", map[string]any{
		"compact": false, "min_price": 0, "max_price": 10000, "location": "Cebu", "check_in": in, "check_out": out, "guests": 2, "rooms": 1,
	})
	rows, _ := search["hotels"].([]any)
	if failed || len(rows) != 1 {
		t.Fatalf("search failed: %s", text)
	}
	card := rows[0].(map[string]any)
	id := argString(card, "detail_id")
	if id == "" || card["source_details"] == nil {
		t.Fatalf("missing search fixture: %+v", card)
	}
	checkSnapshot := func() {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, id))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(data, []byte("gallery.example.com")) || bytes.Contains(data, []byte("photos")) || bytes.Contains(data, []byte("source_details")) || !bytes.Contains(data, []byte("Grand")) {
			t.Fatal("cached search snapshot missing or contains the gallery")
		}
	}
	checkSnapshot()

	for _, tc := range []struct {
		name           string
		count, padding int
		truncated      bool
	}{
		{"complete", 2, 0, false}, {"large", 100, 610, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hcCalls, bnbCalls, reviewCalls atomic.Int32
			photoURL := func(source string, i int) string {
				return fmt.Sprintf("https://gallery.example.com/%s/%d%s.jpg?width=800&quality=90", source, i, strings.Repeat("a", tc.padding))
			}
			sourceHotelDetailsFunc = func(ctx context.Context, source, kind string, p map[string]any) (any, error) {
				switch {
				case source == hc.Source && kind == "rooms":
					hcCalls.Add(1)
					photos := make([]string, tc.count)
					for i := range photos {
						photos[i] = photoURL(source, i)
					}
					return map[string]any{"hotel_id": hc.ID, "photos": photos, "policies": "Check-in after 15:00", "reviews": "Great location."}, nil
				case source == bnb.Source && kind == "rooms":
					bnbCalls.Add(1)
					photos := make([]any, tc.count)
					for i := range photos {
						photos[i] = map[string]any{"url": photoURL(source, i)}
					}
					return map[string]any{"listingId": bnb.ID, "listing": map[string]any{
						"photos": photos, "booking": map[string]any{"cancellationPolicy": map[string]any{"summary": "Free until Friday"}},
					}}, nil
				case source == bnb.Source && kind == "reviews":
					reviewCalls.Add(1)
					return map[string]any{"listingId": bnb.ID, "reviews": []any{map[string]any{"comments": "Quiet room."}}, "nextOffset": 3}, nil
				}
				t.Errorf("unexpected endpoint %s/%s", source, kind)
				return nil, travelmcp.ErrUnsupported
			}
			reply := callGroundTool(t, "get_details", map[string]any{"detail_id": id})
			body := reply.structured
			results, _ := body["results"].([]any)
			if reply.isError || body["status"] != "ok" || len(results) != 2 || reply.size >= replyBudget || (body["truncated"] == true) != tc.truncated {
				t.Fatalf("status=%v rows=%d bytes=%d truncated=%v error=%s", body["status"], len(results), reply.size, body["truncated"], reply.errText)
			}
			if hcCalls.Load() != 1 || bnbCalls.Load() != 1 || reviewCalls.Load() != 1 {
				t.Fatalf("calls HC=%d OpenBNB=%d reviews=%d", hcCalls.Load(), bnbCalls.Load(), reviewCalls.Load())
			}
			for _, v := range results {
				r := v.(map[string]any)
				ref := r["source_ref"].(map[string]any)
				source := argString(ref, "source")
				details, _ := r["details"].(map[string]any)
				photos, _ := details["photos"].([]any)
				switch source {
				case hc.Source:
					if details["policies"] != "Check-in after 15:00" || details["reviews"] != "Great location." {
						t.Fatal("lost HC policies or reviews")
					}
				case bnb.Source:
					listing, _ := details["listing"].(map[string]any)
					photos, _ = listing["photos"].([]any)
					booking, _ := listing["booking"].(map[string]any)
					policy, _ := booking["cancellationPolicy"].(map[string]any)
					reviews, _ := details["reviews"].([]any)
					page, _ := details["review_page"].(map[string]any)
					if policy["summary"] != "Free until Friday" || len(reviews) != 1 || reviews[0].(map[string]any)["comments"] != "Quiet room." || page["nextOffset"] != float64(3) {
						t.Fatal("lost OpenBNB cancellation terms, reviews or cursor")
					}
				default:
					t.Fatalf("unknown source %s", source)
				}
				if (r["truncated"] == true) != tc.truncated || len(photos) == 0 || (len(photos) < tc.count) != tc.truncated {
					t.Fatalf("%s photos=%d truncated=%v", source, len(photos), r["truncated"])
				}
				for i, item := range photos {
					value := item
					if source == bnb.Source {
						value = item.(map[string]any)["url"]
					}
					if value != photoURL(source, i) {
						t.Fatalf("%s photo %d incomplete or changed", source, i)
					}
				}
				t.Logf("%s photos=%d/%d, total reply=%d bytes", source, len(photos), tc.count, reply.size)
			}
			checkSnapshot()
		})
	}
}

func TestGetDetailsMergedSources(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	old := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = old })
	var calls atomic.Int32
	sourceHotelDetailsFunc = func(_ context.Context, source, kind string, p map[string]any) (any, error) {
		calls.Add(1)
		if source != "pricewin" || kind != "rooms" || p["url"] != directBookingURL {
			t.Errorf("unexpected lookup %s/%s %+v", source, kind, p)
		}
		return map[string]any{"description": "Grand"}, nil
	}
	refs := []models.SourceRef{
		{Source: "pricewin", Namespace: "agoda"}, // this seller supplied neither property ID nor URL
		{Source: "pricewin", Namespace: "booking", URL: directBookingURL},
		{Source: "expedia", ID: "123"},
		{Source: "expedia", Kind: "quote", ID: "321"},
	}
	body := getDetailsRequest(t, NewServer(), map[string]any{
		"source_refs": refs, "check_in": futureDateAfter(24), "check_out": futureDateAfter(27),
	}, "partial")
	results, _ := body["results"].([]any)
	if calls.Load() != 1 || len(results) != 1 || !reflect.DeepEqual(body["unsupported_sources"], []any{"expedia"}) {
		t.Fatalf("one supported source, one unsupported: calls=%d reply=%+v", calls.Load(), body)
	}
}

func TestGetDetailsOpenBNBStatic(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	old := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = old })
	in, out := futureDateAfter(27), futureDateAfter(30)
	for _, ref := range []models.SourceRef{
		{Source: "openbnb", ID: "123"},
		{Source: "openbnb", URL: "https://www.airbnb.com/rooms/123"},
		{Source: "openbnb", URL: "https://www.airbnb.co.uk/rooms/plus/123?check_in=" + in + "&check_out=" + out + "&adults=4&children=2&pets=1&infants=1&currency=EUR"},
	} {
		var calls, reviewCalls atomic.Int32
		photos := []any{map[string]any{"url": "https://photos.example.com/living.jpg"}, map[string]any{"url": "https://photos.example.com/kitchen.jpg"}}
		sourceHotelDetailsFunc = func(_ context.Context, source, kind string, p map[string]any) (any, error) {
			if source != "openbnb" {
				t.Errorf("unexpected source %s", source)
			}
			for _, key := range []string{"check_in", "check_out", "adults", "children_ages", "infants", "pets"} {
				if _, ok := p[key]; ok {
					t.Errorf("unexpected override %s=%v", key, p[key])
				}
			}
			if kind == "reviews" {
				reviewCalls.Add(1)
				return map[string]any{"listingId": "123", "reviews": []any{map[string]any{"comments": "Quiet."}}, "nextOffset": 4}, nil
			}
			calls.Add(1)
			if kind != "rooms" || p["currency"] != "USD" || p["id"] != ref.ID || p["url"] != ref.URL {
				t.Errorf("wrong details request %s %+v", kind, p)
			}
			return map[string]any{"listingId": "123", "listing": map[string]any{"photos": photos}}, nil
		}
		reply := getDetailsRequest(t, NewServer(), map[string]any{"source_ref": ref}, "ok")
		results, _ := reply["results"].([]any)
		if len(results) != 1 || calls.Load() != 1 || reviewCalls.Load() != 1 {
			t.Fatalf("unexpected requests for %+v", ref)
		}
		details := results[0].(map[string]any)["details"].(map[string]any)
		listing, _ := details["listing"].(map[string]any)
		page, _ := details["review_page"].(map[string]any)
		if !reflect.DeepEqual(listing["photos"], photos) || details["reviews_status"] != "sample" || page["nextOffset"] != float64(4) {
			t.Fatalf("missing gallery or reviews %+v", details)
		}
	}
}

func TestGetDetailsOpenBNBGuests(t *testing.T) {
	t.Setenv(smartToolModeEnv, "core")
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	old := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = old })
	var calls atomic.Int32
	in, out := futureDateAfter(27), futureDateAfter(30)
	sourceHotelDetailsFunc = func(_ context.Context, source, kind string, p map[string]any) (any, error) {
		calls.Add(1)
		if source != "openbnb" || kind != "rooms" || p["check_in"] != in || p["check_out"] != out || p["adults"] != 3 || p["currency"] != "USD" || p["infants"] != 1 || p["pets"] != 0 || !reflect.DeepEqual(p["children_ages"], []int{7}) {
			t.Errorf("unexpected request %s/%s %+v", source, kind, p)
		}
		return map[string]any{"listingId": "123", "reviews": []any{}}, nil
	}
	s := NewServer()
	ref := models.SourceRef{Source: "openbnb", URL: "https://www.airbnb.com/rooms/123?pets=2"}
	getDetailsRequest(t, s, map[string]any{"source_ref": ref, "detail_params": map[string]any{"check_in": in, "check_out": out, "adults": 3, "children_ages": []int{7}, "infants": 1, "pets": 2}, "pets": 0}, "ok")
	for _, input := range []map[string]any{
		{"check_in": in}, {"check_out": out}, {"infants": -1}, {"pets": 0.5}, {"pets": nil}, {"infants": "2"}, {"infants": 1 << 53},
		{"source_ref": models.SourceRef{Source: "openbnb", URL: "https://www.airbnb.com/rooms/123?check_out=" + out}},
		{"source_ref": models.SourceRef{Source: "google_hotels", ID: "ChYInb3Dn7D48odRGgovbS8wODBteGw4EAE"}},
	} {
		if input["source_ref"] == nil {
			input["source_ref"] = ref
		}
		if text, _, failed := callTool(t, s, "get_details", input); !failed {
			t.Fatalf("expected input error for %+v: %s", input, text)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("unexpected provider requests %d", calls.Load())
	}
}
