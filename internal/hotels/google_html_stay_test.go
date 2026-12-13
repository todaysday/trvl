package hotels

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestGoogleHTMLStayRequest(t *testing.T) {
	// Independent wire fixtures pin the date, duration, occupancy and currency
	// fields. The second stay crosses leap day and has a UTF-8 query.
	for _, tc := range []struct {
		location, checkIn, checkOut, currency string
		guests, rooms                         int
		ages                                  []int
		adults, children, encoded             string
	}{
		{"Cebu City, Philippines", "2027-03-14", "2027-03-17", "USD", 2, 1, nil, "2", "",
			"CAESCgoCCAMKAggDEAEaOgocEhg6FkNlYnUgQ2l0eSwgUGhpbGlwcGluZXMaABIaEhQKBwjrDxADGA4SBwjrDxADGBEYAzICEAAqBwoFOgNVU0Q"},
		{"Zürich", "2028-02-28", "2028-03-01", "CHF", 5, 2, []int{0, 13}, "3", "0,13",
			"CAESGgoCCAMKAggDCgIIAwoECAIQAAoECAIQDRACGisKDRIJOgdaw7xyaWNoGgASGhIUCgcI7A8QAhgcEgcI7A8QAxgBGAIyAhACKgcKBToDQ0hG"},
	} {
		t.Run(tc.location, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				q := r.URL.Query()
				if r.Method != "GET" || q.Get("ts") != tc.encoded || q.Get("q") != tc.location ||
					q.Get("curr") != tc.currency || q.Get("currency") != tc.currency ||
					q.Get("dates") != tc.checkIn+","+tc.checkOut || q.Get("adults") != tc.adults ||
					q.Get("children_ages") != tc.children || q.Get("start") != "20" || q.Get("sort") != "8" {
					t.Errorf("wrong HTML request: %s %v", r.Method, q)
				}
				_, _ = w.Write(fakeHotelPageForStay(tc.currency, tc.checkIn, tc.checkOut, hotelWithPrice{"Test", 110}))
			}))
			defer srv.Close()
			opts := HotelSearchOptions{CheckIn: tc.checkIn, CheckOut: tc.checkOut, Guests: tc.guests,
				ChildrenAges: tc.ages, Rooms: tc.rooms, Currency: tc.currency}
			page, err := fetchHotelPageFull(context.Background(), batchexec.NewTestClient(srv.URL), tc.location, opts, 20, "8")
			if err != nil || len(page.Hotels) != 1 {
				t.Fatalf("HTML page: %v, %v", page, err)
			}
		})
	}
}

func TestGoogleHTMLStayWrongDatesAndCache(t *testing.T) {
	stubNoFX(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		// Google answered a March USD request with December EUR rates.
		_, _ = w.Write(fakeHotelPageForStay("EUR", "2026-12-19", "2026-12-20", hotelWithPrice{"Test", 110}))
	}))
	defer srv.Close()
	client, closeCache := batchexec.NewCachedTestClient(srv.URL)
	defer closeCache()
	opts := discoveryOptions()
	opts.Sort, opts.CenterLat, opts.CenterLon = "price", 60.17, 24.94
	opts.CheckIn, opts.CheckOut = "2027-03-14", "2027-03-17"
	for i := range 5 {
		switch i {
		case 2:
			opts.Currency = "EUR"
		case 3:
			opts.CheckOut = "2027-03-18"
		case 4:
			opts.Guests = 3
		}
		res, _, err := searchHotelsCall(context.Background(), client, "Test", opts)
		if err != nil || len(res.Hotels) != 1 || len(res.Hotels[0].Sources) != 1 {
			t.Fatalf("search: %v, %v", res, err)
		}
		h := res.Hotels[0]
		q := h.Sources[0]
		if q.CheckIn != "2026-12-19" || q.CheckOut != "2026-12-20" || q.Currency != "EUR" ||
			q.RequestedCheckIn != opts.CheckIn || q.RequestedCheckOut != opts.CheckOut ||
			q.MatchesRequest == nil || *q.MatchesRequest || !slices.Contains(q.Warnings, "dates_or_party_mismatch") ||
			slices.Contains(q.Warnings, models.PriceWarningCachedSearch) != (i == 1) ||
			h.Price != 0 || h.TotalPrice != 0 || len(searchPageRooms(&h, opts.Currency)) != 0 {
			t.Fatalf("mismatched quote reused in search %d: %+v", i, h)
		}
	}
	if calls.Load() != 4 {
		t.Fatalf("got %d requests, expected 4 distinct stays and one cache hit", calls.Load())
	}
}

func TestGoogleHTMLStayMissingEvidence(t *testing.T) {
	for _, missing := range []string{"dates", "check-out", "currency"} {
		t.Run(missing, func(t *testing.T) {
			opts := discoveryOptions()
			entry := googleRPCExample()
			params := googleRPCAt(entry, 6, 1).([]any)
			switch missing {
			case "dates":
				params[4] = nil
			case "check-out":
				params[4].([]any)[1] = nil
			case "currency":
				params[3] = nil
			}
			body := hybridHTML(t, map[string]any{"397419284": []any{entry}})
			rows := parseHotelsFromPageFull(string(body), "USD").Hotels
			prepareSearchHotelStayPrices(rows, opts)
			q := rows[0].Sources[0]
			if q.NightlyPrice != 0 || q.TotalPrice != 0 || !slices.Contains(q.Warnings, models.PriceWarningUnknownHotelUnit) ||
				(missing == "currency" && q.Currency != "") {
				t.Fatalf("invented price or currency: %+v", q)
			}
		})
	}
}

func TestGoogleHTMLStayPriceFallback(t *testing.T) {
	for _, dated := range []bool{true, false} {
		t.Run(map[bool]string{true: "foreign currency", false: "undated ad"}[dated], func(t *testing.T) {
			stubNoFX(t)
			opts := priceOpts()
			opts.Location, opts.Currency = "Hotel Sacher, Vienna", "USD"
			html := fakeHotelPageForStay("EUR", opts.CheckIn, opts.CheckOut, hotelWithPrice{"Hotel Sacher", 410})
			if !dated {
				ad := []any{"Hotel Sacher", nil, "€410", nil, nil, nil, nil}
				html = hybridHTML(t, map[string]any{"300000000": []any{nil, nil, []any{ad}}})
			}
			priceFallbackWorld(t, func(string) (parseResult, error) {
				page := parseHotelsFromPageFull(string(html), opts.Currency)
				h := &page.Hotels[0]
				h.HotelID, h.Lat, h.Lon = opts.HotelID, viennaLat, viennaLon
				return page, nil
			})
			res, err := GetHotelPricesWithOpts(context.Background(), opts)
			if !dated {
				if res != nil || !errors.Is(err, ErrPriceNoData) {
					t.Fatalf("ad became a partner price: %+v %v", res, err)
				}
				return
			}
			if err != nil || len(res.Providers) != 1 || res.Providers[0].Currency != "EUR" ||
				res.Providers[0].NightlyPrice != 410 || res.Providers[0].PriceConfidence != models.PriceConfidenceUnverified {
				t.Fatalf("fallback changed the original price: %+v %v", res, err)
			}
		})
	}
}
