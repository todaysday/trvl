package hotels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/detailcache"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func discoveryOptions() HotelSearchOptions {
	return HotelSearchOptions{
		Sources: []string{"google_hotels"}, CheckIn: "2027-09-10", CheckOut: "2027-09-13",
		Guests: 2, Rooms: 1, Currency: "USD", CenterLat: 40.7, CenterLon: -73.9,
	}
}

func writeDiscoveryRPC(t *testing.T, w http.ResponseWriter, payload any) {
	t.Helper()
	data, err := json.Marshal(payload)
	if err != nil {
		t.Error(err)
	}
	if err := json.NewEncoder(w).Encode([]any{[]any{"wrb.fr", "AtySUc", string(data), nil, nil, nil, "1"}}); err != nil {
		t.Error(err)
	}
}

func TestGoogleDiscoveryDefaultAndDatedPriceCache(t *testing.T) {
	for _, rpc := range []bool{true, false} {
		name := "RPC"
		if !rpc {
			name = "HTML"
		}
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if rpc && r.Method == "POST" {
					if r.Method != "POST" || !strings.Contains(r.FormValue("f.req"), "AtySUc") {
						t.Errorf("wrong RPC request %v", r.URL)
					}
					writeDiscoveryRPC(t, w, []any{googleRPCExample()})
					return
				}
				if r.Method != "GET" || r.URL.Query().Get("sort") != "8" {
					t.Errorf("wrong HTML request %v", r.URL)
				}
				_, _ = w.Write(fakeHotelPageForStay("USD", "2027-09-10", "2027-09-13", hotelWithPrice{"Test", 90}))
			}))
			defer srv.Close()
			client, closeCache := batchexec.NewCachedTestClient(srv.URL)
			defer closeCache()
			opts := discoveryOptions()
			if !rpc {
				opts.Sort = "price"
				opts.CenterLat, opts.CenterLon = 60.17, 24.94
			}
			run := func(ctx context.Context, options HotelSearchOptions, expected int32, cached bool) models.HotelResult {
				t.Helper()
				res, call, err := searchHotelsCall(ctx, client, "Test", options)
				// Ordinary RPC discovery also asks for one dated HTML page.
				// The fixture's unrelated HTML row must not change the RPC price.
				if rpc {
					expected *= 2
				}
				if err != nil || res == nil || len(res.Hotels) != 1 || calls.Load() != expected {
					t.Fatalf("result=%+v err=%v count=%d expected %d", res, err, calls.Load(), expected)
				}
				if (res.ProviderStatuses[0].Reason == "google_filtered_batch") != rpc {
					t.Fatalf("wrong route %+v", res.ProviderStatuses)
				}
				row := res.Hotels[0]
				if row.RetrievedAt.IsZero() || len(row.Sources) != 1 || !row.RetrievedAt.Equal(row.Sources[0].RetrievedAt) || row.Price != 90 {
					t.Fatalf("missing evidence %+v", row)
				}
				if cached != slices.Contains(row.Sources[0].Warnings, models.PriceWarningCachedSearch) || cached == call.answered() || cached != (row.Freshness == models.FreshnessRecent) || row.Freshness != row.Sources[0].Freshness {
					t.Fatalf("cached=%t answered=%t quote=%+v", cached, call.answered(), row.Sources[0])
				}
				return row
			}
			ctx := context.Background()
			first := run(ctx, opts, 1, false)
			first.Sources[0].Price = 1
			second := run(ctx, opts, 1, true)
			if !second.RetrievedAt.Equal(first.RetrievedAt) || (!rpc && second.TotalPrice != 270) || (rpc && second.TotalPrice != 0) {
				t.Fatalf("price age or units changed: %+v", second)
			}
			fresh := opts
			fresh.ForceRefresh = true
			replaced := run(ctx, fresh, 2, false)
			if !run(ctx, opts, 2, true).RetrievedAt.Equal(replaced.RetrievedAt) {
				t.Fatal("force refresh did not replace the discovery page")
			}
			age := 0
			fresh.ForceRefresh = false
			fresh.MaxPriceAge = &age
			run(ctx, fresh, 3, false)
			forced, err := detailcache.WithPricePolicy(ctx, map[string]any{"force_refresh": true})
			if err != nil {
				t.Fatal(err)
			}
			run(forced, opts, 4, false)
			client.SetNoCache(true)
			run(ctx, opts, 5, false)
			run(ctx, opts, 6, false)
		})
	}
}

func TestGoogleDiscoveryFallbackRetainsFiltersAndStopsOnRefusal(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		payload   any
		filter    bool
		wantCalls int32
	}{
		{"ordinary shape changed", 200, []any{123}, false, 2},
		{"RPC only filter", 200, []any{123}, true, 1},
		{"quota", 429, nil, false, 1},
		{"block", 403, nil, false, 1},
		{"declined", 200, nil, false, 1},
		{"error envelope", 200, map[string]any{"error": map[string]any{"code": 400}}, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method == "GET" {
					if tc.wantCalls != 2 {
						t.Errorf("unexpected fallback on %s", tc.name)
					}
					_, _ = w.Write(fakeHotelPageForStay("USD", "2027-09-10", "2027-09-13", hotelWithPrice{"Test", 90}))
					return
				}
				if tc.status != 200 {
					w.WriteHeader(tc.status)
				} else if tc.payload == nil {
					_, _ = w.Write([]byte(strings.ReplaceAll(wrbStatusBody("9"), "yY52ce", "AtySUc")))
				} else {
					writeDiscoveryRPC(t, w, tc.payload)
				}
			}))
			defer srv.Close()
			opts := discoveryOptions()
			opts.CenterLat, opts.CenterLon = 60.17, 24.94
			opts.SpecialOffers = tc.filter
			res, call, err := searchHotelsCall(context.Background(), newTestClient(srv.URL), "Test", opts)
			if calls.Load() != tc.wantCalls || len(call.events) != int(tc.wantCalls) {
				t.Fatalf("calls=%d events=%d err=%v", calls.Load(), len(call.events), err)
			}
			if tc.wantCalls == 1 && err == nil {
				t.Fatal("refusal or failed filtered lookup was swallowed")
			}
			if tc.status == 429 && !errors.Is(err, models.ErrRateLimited) {
				t.Fatalf("lost HTTP 429: %v", err)
			}
			if tc.wantCalls == 2 && (err != nil || res.Count != 1 || res.Hotels[0].TotalPrice != 270 || res.ProviderStatuses[0].Reason == "google_filtered_batch") {
				t.Fatalf("fallback: %+v %v", res, err)
			}
		})
	}
}

func TestGoogleDiscoveryDeadlineAndAge(t *testing.T) {
	now := time.Now()
	opts := discoveryOptions()
	p := googleListPolicy(context.Background(), opts)
	if p.Fresh(now.Add(-10*time.Minute), now) || !p.Fresh(now.Add(-9*time.Minute), now) {
		t.Fatal("Google discovery must expire 10 minutes from observation")
	}
	old := fetchHotelPageFullFn
	t.Cleanup(func() { fetchHotelPageFullFn = old })
	var calls int
	fetchHotelPageFullFn = func(ctx context.Context, _ *batchexec.Client, _ string, _ HotelSearchOptions, _ int, _ string) (parseResult, error) {
		calls++
		d, ok := ctx.Deadline()
		if !ok || time.Until(d) > googleDiscoveryTimeout {
			t.Fatalf("missing Google budget: %v", d)
		}
		return parseResult{}, context.DeadlineExceeded
	}
	ctx := context.Background()
	res, err := SearchHotels(ctx, "Test", opts)
	if !errors.Is(err, context.DeadlineExceeded) || calls != 1 || res == nil || ctx.Err() != nil {
		t.Fatalf("timeout affected the caller or retried: %+v %v calls=%d", res, err, calls)
	}
}

func TestGoogleDiscoveryCacheAfterRefusal(t *testing.T) {
	freshRateManager(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			batch := make([]any, 20)
			for i := range batch {
				row := googleRPCExample()
				row[1], row[9] = fmt.Sprintf("Test %d", i), fmt.Sprintf("0x89c258f61de5cd2f:0x510fcbc303f0de%02x", i)
				row[20], row[25] = nil, fmt.Sprintf("%d", 6376045022105150238+int64(i))
				batch[i] = row
			}
			writeDiscoveryRPC(t, w, batch)
			return
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	client, closeCache := batchexec.NewCachedTestClient(srv.URL)
	defer closeCache()
	opts := discoveryOptions()
	ctx := WithHotelSearchCache(context.Background())
	fetch := func(o HotelSearchOptions) (parseResult, error) {
		return fetchGoogleHotelPage(ctx, client, "Test", o, 0, "")
	}
	first, err := fetch(opts)
	if err != nil || len(first.Hotels) != 20 {
		t.Fatalf("initial search: %+v %v", first, err)
	}
	key := googlePageKey("Test", opts, 0, "")
	data, ok := client.CachedHotelPage(key)
	if !ok {
		t.Fatal("page not cached")
	}
	t.Logf("RPC sample page record %d bytes", len(data))
	refresh := opts
	refresh.ForceRefresh = true
	_, refusal := fetch(refresh)
	if !errors.Is(refusal, models.ErrRateLimited) {
		t.Fatalf("force refresh failed to report real refusal %v", refusal)
	}
	rememberGoogleListRefusal(ctx, refusal)
	previous, err := fetch(opts)
	if err != nil || !previous.cached || !previous.Hotels[0].Sources[0].RetrievedAt.Equal(first.Hotels[0].Sources[0].RetrievedAt) {
		t.Fatalf("lost pre-refusal evidence %+v %v", previous, err)
	}
	for _, alter := range []func(*HotelSearchOptions){
		func(o *HotelSearchOptions) { o.CheckOut = "2027-09-15" },
		func(o *HotelSearchOptions) { o.Guests++ },
		func(o *HotelSearchOptions) { o.Currency = "JPY" },
		func(o *HotelSearchOptions) { o.Sort = "rating" },
		func(o *HotelSearchOptions) { o.Brands = []string{"HYATT"} },
		func(o *HotelSearchOptions) { o.ForceRefresh = true },
		func(o *HotelSearchOptions) { o.MaxPriceAge = new(int) },
		func(o *HotelSearchOptions) { o.googleLookup = true },
	} {
		changed := opts
		alter(&changed)
		if _, err := fetch(changed); !errors.Is(err, models.ErrRateLimited) {
			t.Fatalf("reused a different lookup %+v %v", changed, err)
		}
	}
	var old cachedGooglePage
	if err := json.Unmarshal(data, &old); err != nil {
		t.Fatal(err)
	}
	old.Observed = time.Now().Add(-601 * time.Second)
	out, _ := json.Marshal(old)
	client.StoreHotelPage(key, out)
	if _, err = fetch(opts); !errors.Is(err, models.ErrRateLimited) || calls.Load() != 2 {
		t.Fatalf("expired observation or network retry during quota: calls=%d err=%v", calls.Load(), err)
	}
}
