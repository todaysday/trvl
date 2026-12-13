package hotels

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func hybridHTML(t *testing.T, entries ...map[string]any) []byte {
	t.Helper()
	var list []any
	for _, e := range entries {
		list = append(list, []any{nil, e})
	}
	body, err := json.Marshal([]any{[]any{[]any{[]any{nil, list}}}})
	if err != nil {
		t.Fatal(err)
	}
	return []byte(strings.Repeat(" ", 1024) + "AF_initDataCallback({key:'ds:0', data:" + string(body) + "});")
}

func TestGoogleHybridDatedPriceAndCache(t *testing.T) {
	var posts, gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			posts.Add(1)
			writeDiscoveryRPC(t, w, []any{googleRPCExample()})
			return
		}
		gets.Add(1)
		q := req.URL.Query()
		if q.Get("sort") != "8" || q.Get("dates") != "2027-09-10,2027-09-13" ||
			q.Get("curr") != "USD" || q.Get("ts") == "" ||
			q.Get("adults") != "2" || q.Get("rooms") != "1" || q.Get("currency") != "USD" {
			t.Errorf("incorrect HTML query: %v", q)
		}
		entry := googleRPCExample()
		googleRPCAt(entry, 6, 2, 1).([]any)[4] = 112.0
		other := googleRPCExample()
		other[1], other[9] = "Other", "/g/different"
		_, _ = w.Write(hybridHTML(t, map[string]any{"397419284": []any{entry}}, map[string]any{"397419284": []any{other}}))
	}))
	defer srv.Close()
	client, closeCache := batchexec.NewCachedTestClient(srv.URL)
	defer closeCache()
	opts := discoveryOptions()
	opts.Sort, opts.DefaultSort = "price", true
	fetch := func(cached bool) models.HotelResult {
		t.Helper()
		res, call, err := searchHotelsCall(context.Background(), client, "Example", opts)
		if err != nil || len(res.Hotels) != 1 || cached == call.answered() || !cached && len(call.events) != 2 {
			t.Fatalf("err=%v result=%+v events=%+v", err, res, call.events)
		}
		h := res.Hotels[0]
		if h.Price != 112 || h.NightlyPrice != 112 || h.TotalPrice != 336 || h.PriceDerived != "total_price" ||
			h.PriceBasis != models.PriceBasisLeadIn || h.PriceConfidence != models.PriceConfidenceUnverified ||
			len(h.SourceRefs) < 2 || h.SourceRefs[0].ID != googleRPCExampleKey ||
			slices.Contains(h.PriceWarnings, models.PriceWarningUnknownHotelUnit) ||
			!slices.Contains(h.PriceWarnings, "google_html_nightly_estimate") ||
			slices.Contains(h.PriceWarnings, models.PriceWarningCachedSearch) != cached {
			t.Fatalf("unexpected quote %+v", h)
		}
		return h
	}
	first, second := fetch(false), fetch(true)
	if !second.RetrievedAt.Equal(first.RetrievedAt) {
		t.Fatal("cache lost original observation")
	}
	opts.DefaultSort = false
	list, call, err := searchHotelsCall(context.Background(), client, "Example", opts)
	if err != nil || call.answered() || len(list.Hotels) != 2 || posts.Load() != 1 || gets.Load() != 1 {
		t.Fatalf("reusing the accompanying HTML page changed coverage or repeated a request: %+v %v", list, err)
	}
	opts.DefaultSort, opts.ForceRefresh = true, true
	fetch(false)
	if posts.Load() != 2 || gets.Load() != 2 {
		t.Fatal("force refresh must bypass both list caches")
	}
}

func TestGoogleHybridHTMLPrimaryRestoresUniqueReference(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		count.Add(1)
		if req.Method == http.MethodPost {
			writeDiscoveryRPC(t, w, []any{googleRPCExample()})
			return
		}
		ad := make([]any, 21)
		ad[0], ad[2], ad[16] = "Example Hotel", "USD 110", []any{40.70001, -73.9}
		_, _ = w.Write(hybridHTML(t, map[string]any{"300000000": []any{nil, nil, []any{ad}}}))
	}))
	defer srv.Close()
	opts := discoveryOptions()
	opts.Sort = "price"
	res, call, err := searchHotelsCall(context.Background(), batchexec.NewTestClient(srv.URL), "Test", opts)
	if err != nil || count.Load() != 2 || len(call.events) != 2 || len(res.Hotels) != 1 {
		t.Fatalf("HTML result %+v err %v calls %d", res, err, count.Load())
	}
	h := res.Hotels[0]
	if h.Price != 110 || len(h.SourceRefs) < 2 || h.SourceRefs[0].ID != googleRPCExampleKey || h.HotelID != googleRPCExample()[9] {
		t.Fatalf("lost HTML quote or RPC references: %+v", h)
	}
	if h.NightlyPrice != 0 || h.TotalPrice != 0 || h.PriceConfidence != models.PriceConfidenceUnverified ||
		!slices.Contains(h.PriceWarnings, models.PriceWarningUnknownHotelUnit) || len(searchPageRooms(&h, "USD")) != 0 {
		t.Fatalf("undated ad became a dated room quote: %+v", h)
	}
}

func TestGoogleHybridRecoversMissingRPCQuote(t *testing.T) {
	for _, reason := range []string{"google_price_missing", "google_currency_missing", "google_price_unparsed"} {
		t.Run(reason, func(t *testing.T) {
			opts := discoveryOptions()
			rpc := googleRPCExample()
			switch reason {
			case "google_price_missing":
				rpc[6].([]any)[2] = nil
			case "google_currency_missing":
				googleRPCAt(rpc, 6, 1).([]any)[3] = nil
			case "google_price_unparsed":
				googleRPCAt(rpc, 6, 2).([]any)[1] = "unrecognized"
			}
			if h := googleRPCRow(rpc, opts); h.Price != 0 || !slices.Contains(h.PriceWarnings, reason) {
				t.Fatalf("missing RPC diagnostic: %+v", h)
			}
			card := googleRPCExample()
			card[2] = nil // a shared identifier, without coordinates
			googleRPCAt(card, 6, 2).([]any)[1] = []any{"$112", nil, 112.25, nil, 112}
			body := strings.Repeat(" ", 1024) + directHTMLFixture(t, card)
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				calls.Add(1)
				if req.Method == http.MethodPost {
					writeDiscoveryRPC(t, w, []any{rpc})
					return
				}
				_, _ = w.Write([]byte(body))
			}))
			defer srv.Close()
			res, _, err := searchHotelsCall(t.Context(), batchexec.NewTestClient(srv.URL), "Example", opts)
			if err != nil || res == nil || len(res.Hotels) != 1 || calls.Load() != 2 {
				t.Fatalf("lookup: %+v err %v calls %d", res, err, calls.Load())
			}
			h := res.Hotels[0]
			if h.Price != 112.25 || h.NightlyPrice != 112.25 || h.TotalPrice != 336.75 || h.Currency != opts.Currency ||
				h.PriceBasis != models.PriceBasisLeadIn || h.PriceConfidence != models.PriceConfidenceUnverified ||
				len(h.Sources) != 1 || h.Sources[0].CheckIn != opts.CheckIn || h.Sources[0].CheckOut != opts.CheckOut ||
				h.Sources[0].RetrievedAt.IsZero() || h.HotelID != rpc[9] || len(h.Sources[0].SourceRefs) == 0 ||
				!slices.Equal(h.PriceWarnings, []string{"google_html_nightly_estimate"}) {
				t.Fatalf("invalid HTML recovery: %+v", h)
			}
		})
	}
}

func TestGoogleHybridMissingRPCRejectsUncertainQuote(t *testing.T) {
	opts := discoveryOptions()
	for _, tc := range []string{"RPC dates", "RPC currency", "HTML dates", "HTML currency", "ad", "different ID", "ambiguous"} {
		t.Run(tc, func(t *testing.T) {
			entry := googleRPCExample()
			entry[6].([]any)[2] = nil
			card := googleRPCExample()
			switch tc {
			case "RPC dates":
				googleRPCAt(entry, 6, 1, 4, 0).([]any)[2] = 8.0
			case "RPC currency":
				googleRPCAt(entry, 6, 1).([]any)[3] = "EUR"
			case "HTML dates":
				googleRPCAt(card, 6, 1, 4, 0).([]any)[2] = 8.0
			case "HTML currency":
				googleRPCAt(card, 6, 1).([]any)[3] = "EUR"
			case "different ID":
				card[9] = "/g/different"
			}
			rpc := parseResult{Hotels: []models.HotelResult{googleRPCRow(entry, opts)}}
			stampGoogleList(&rpc)
			page := parseHotelsFromPageFull(directHTMLFixture(t, card), opts.Currency)
			if tc == "ad" {
				ad := []any{"Example Hotel", "/travel/hotels/entity/" + googleRPCExampleKey, "USD 110", nil, nil, nil}
				page = parseHotelsFromPageFull(string(hybridHTML(t, map[string]any{"300000000": []any{nil, nil, []any{ad}}})), opts.Currency)
			}
			if tc == "ambiguous" {
				page.Hotels = append(page.Hotels, page.Hotels[0])
			}
			stampGoogleList(&page)
			joinGoogleLists(rpc.Hotels, page.Hotels, opts)
			h := rpc.Hotels[0]
			if h.Price != 0 || h.Sources[0].Price != 0 || !slices.Contains(h.PriceWarnings, "google_price_missing") {
				t.Fatalf("untrusted price: %+v", h)
			}
		})
	}
}

func TestGoogleHybridSkipsIneligibleMissingRPC(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("unexpected supplemental lookup")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	client := batchexec.NewTestClient(srv.URL)
	for _, tc := range []string{"RPC-only", "multiple pages", "no stay", "no currency", "no ID", "wrong dates", "wrong currency"} {
		t.Run(tc, func(t *testing.T) {
			opts := discoveryOptions()
			row := googleRPCExample()
			row[6].([]any)[2] = nil
			switch tc {
			case "RPC-only":
				opts.SpecialOffers = true
			case "multiple pages":
				opts.MaxPages = 2
			case "no stay":
				opts.CheckIn, opts.CheckOut = "", ""
			case "no currency":
				opts.Currency = ""
			case "no ID":
				row[9], row[20] = nil, nil
			case "wrong dates":
				opts.CheckIn = "2027-09-09"
			case "wrong currency":
				opts.Currency = "EUR"
			}
			page := parseResult{rpc: true, Hotels: []models.HotelResult{googleRPCRow(row, opts)}}
			stampGoogleList(&page)
			supplementGoogleList(t.Context(), client, "Example", opts, "", &page)
			if page.supplemented || page.supplementErr != nil {
				t.Fatalf("unexpected supplemental lookup: %v", page.supplementErr)
			}
		})
	}
}

func TestGoogleHybridRejectsUncertainMatches(t *testing.T) {
	opts := discoveryOptions()
	for _, name := range []string{"ambiguous RPC", "ambiguous HTML", "date mismatch", "currency mismatch", "missing dates", "conflicting ID", "different location", "name alone"} {
		t.Run(name, func(t *testing.T) {
			rpc := []models.HotelResult{googleRPCRow(googleRPCExample(), opts)}
			html := []models.HotelResult{{Name: rpc[0].Name, Lat: rpc[0].Lat, Lon: rpc[0].Lon, Price: 112, Currency: "USD", Sources: []models.PriceSource{{
				Price: 112, Currency: "USD", CheckIn: opts.CheckIn, CheckOut: opts.CheckOut,
			}}}}
			switch name {
			case "ambiguous RPC":
				rpc = append(rpc, rpc[0])
			case "ambiguous HTML":
				html = append(html, html[0])
			case "date mismatch":
				html[0].Sources[0].CheckOut = "2027-09-17"
			case "currency mismatch":
				html[0].Sources[0].Currency = "EUR"
			case "missing dates":
				html[0].Sources[0].CheckIn = ""
			case "conflicting ID":
				html[0].HotelID = "/g/conflict"
			case "different location":
				html[0].Lat += 0.1
			case "name alone":
				html[0].Lat = 0
			}
			joinGoogleLists(rpc, html, opts)
			if rpc[0].Price != 90 || !slices.Contains(rpc[0].Sources[0].Warnings, models.PriceWarningUnknownHotelUnit) {
				t.Fatal("changed an unverified amount")
			}
			if name != "date mismatch" && name != "currency mismatch" && name != "missing dates" && len(html[0].SourceRefs) > 0 {
				t.Fatal("gave an ID to an ambiguous row")
			}
		})
	}
}

func TestGoogleHybridStopsOnRefusalAndBoundsWait(t *testing.T) {
	for _, mode := range []string{"limited", "deadline", "filter"} {
		t.Run(mode, func(t *testing.T) {
			freshRateManager(t)
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				if r.Method == http.MethodPost {
					writeDiscoveryRPC(t, w, []any{googleRPCExample()})
					return
				}
				if mode == "deadline" {
					select {
					case <-r.Context().Done():
					case <-time.After(2 * time.Second):
					}
				}
				w.WriteHeader(http.StatusTooManyRequests)
			}))
			defer srv.Close()
			opts := discoveryOptions()
			opts.SpecialOffers = mode == "filter"
			ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
			defer cancel()
			page, err := fetchGoogleHotelPage(ctx, batchexec.NewTestClient(srv.URL), "Test", opts, 0, "")
			if err != nil || len(page.Hotels) != 1 || ctx.Err() != nil || page.Hotels[0].Price != 90 {
				t.Fatalf("lost original RPC page: %v %+v", err, page)
			}
			if mode == "filter" {
				if count.Load() != 1 || page.supplemented {
					t.Fatal("broadened RPC-only filter")
				}
				return
			}
			want := models.ErrRateLimited
			if mode == "deadline" {
				want = context.DeadlineExceeded
			}
			if count.Load() != 2 || !page.supplemented || !errors.Is(page.supplementErr, want) {
				t.Fatalf("err=%v calls=%d", page.supplementErr, count.Load())
			}
		})
	}
}

func TestGoogleHybridDirectSponsoredLink(t *testing.T) {
	path := "/travel/hotels/entity/" + googleRPCExampleKey
	for _, u := range []string{path, "https://www.google.com" + path + "/prices?foo=1"} {
		h := parseSponsoredHotel([]any{"Test", u}, "USD")
		if !googleHasDetailRef(h) || h.SourceRefs[0].ID != googleRPCExampleKey {
			t.Fatalf("missing direct link %s", u)
		}
	}
	for _, u := range []string{"https://example.org" + path, "https://www.google.com/url?url=" + path, "https://www.google.com/travel/hotels/entity/invalid", "https://google.com@example.com" + path, "//example.com" + path} {
		if sponsoredEntity(u) != "" {
			t.Fatal("trusted non-entity link")
		}
	}
}

func TestGoogleHybridSupplementRefusalPreservesPrimary(t *testing.T) {
	freshRateManager(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method == http.MethodPost {
			writeDiscoveryRPC(t, w, []any{googleRPCExample()})
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	client, closeCache := batchexec.NewCachedTestClient(srv.URL)
	defer closeCache()
	ctx := WithHotelSearchCache(t.Context())
	res, call, err := searchHotelsCall(ctx, client, "Test", discoveryOptions())
	if err != nil || len(res.Hotels) != 1 || !call.answered() || !errors.Is(call.refusal(), models.ErrRateLimited) ||
		!errors.Is(googleListRefusal(ctx), models.ErrRateLimited) || res.Hotels[0].TotalPrice != 0 {
		t.Fatalf("lost original quote or rate limit, got %+v, err=%v, call=%+v", res, err, call)
	}
	row := googleRowOf(t, res.ProviderStatuses)
	if row.Status != models.StatusRateLimited || row.Results != 1 || row.CooldownScope != "google_shared" || row.RetryAt == "" {
		t.Fatalf("lost refusal status %+v", row)
	}
	cached, call, err := searchHotelsCall(ctx, client, "Test", discoveryOptions())
	if err != nil || len(cached.Hotels) != 1 || call.answered() || calls.Load() != 2 {
		t.Fatalf("repeated requests after refusal: %+v %v calls=%d", cached, err, calls.Load())
	}
	if hit := googleRowOf(t, cached.ProviderStatuses); hit.RetryAt != row.RetryAt || hit.Results != 1 || hit.FixHintCode != "GOOGLE_COOLDOWN" {
		t.Fatalf("missing refusal from cached partial answer %+v", hit)
	}
}

func TestGoogleHybridReusesDatedHTMLWithoutRedating(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method == http.MethodPost {
			writeDiscoveryRPC(t, w, []any{googleRPCExample()})
			return
		}
		_, _ = w.Write(hybridHTML(t, map[string]any{"397419284": []any{googleRPCExample()}}))
	}))
	defer srv.Close()
	client, closeCache := batchexec.NewCachedTestClient(srv.URL)
	defer closeCache()
	opts := discoveryOptions()
	opts.Sort = "price"
	first, _, err := searchHotelsCall(t.Context(), client, "Test", opts)
	if err != nil || len(first.Hotels) != 1 || calls.Load() != 1 {
		t.Fatal("a dated HTML row with a native ID needs no additional lookup")
	}
	opts.DefaultSort = true
	second, _, err := searchHotelsCall(t.Context(), client, "Test", opts)
	if err != nil || len(second.Hotels) != 1 || calls.Load() != 2 {
		t.Fatalf("err=%v second=%+v calls=%d", err, second, calls.Load())
	}
	h := second.Hotels[0]
	if !h.RetrievedAt.Equal(first.Hotels[0].RetrievedAt) || h.TotalPrice != 270 || h.Freshness != models.FreshnessRecent ||
		!slices.Contains(h.PriceWarnings, models.PriceWarningCachedSearch) {
		t.Fatalf("cached price must preserve origin and age: %+v", h)
	}
}
