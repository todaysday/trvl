package hotels

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func sortedHotelOpts(order string) HotelSearchOptions {
	return HotelSearchOptions{Sort: order, CheckIn: "2027-04-17", CheckOut: "2027-04-20", Currency: "USD", Sources: []string{"google_hotels"}, MaxPages: 2, CenterLat: 39.62, CenterLon: 19.92}
}

func TestHotelVariantSortBeforePageCap(t *testing.T) {
	for _, tc := range []struct{ order, wire string }{
		{"price", "8"}, {"cheapest", "8"}, {"expensive", ""}, {"rating", "3"}, {"stars", ""}, {"distance", ""}, {"recommended", ""},
	} {
		t.Run(tc.order, func(t *testing.T) {
			var orders []string
			stubGooglePages(t, func(offset int, order string) (parseResult, error) {
				orders = append(orders, order)
				first := models.HotelResult{Name: "Hotel Central", Price: 135, Currency: "USD", Rating: 8, Stars: 3, Lat: 39.58, Lon: 19.94}
				best := models.HotelResult{Name: "Grand Marina", Price: 30, Currency: "USD", Rating: 4.9, RatingScale: 5, Stars: 5, Lat: 39.62, Lon: 19.92}
				if tc.order == "expensive" {
					best.Price = 250
				}
				if offset == 0 {
					return parseResult{Hotels: []models.HotelResult{first}, TotalAvailable: 104}, nil
				}
				return parseResult{Hotels: []models.HotelResult{first, best}, TotalAvailable: 104}, nil
			})
			res, err := SearchHotels(context.Background(), "Corfu", sortedHotelOpts(tc.order))
			if err != nil || len(orders) != 2 || orders[0] != tc.wire || orders[1] != tc.wire || len(res.Hotels) != 2 {
				t.Fatalf("sort %v, orders %q, error %v, result %+v", tc, orders, err, res)
			}
			want := "Grand Marina"
			if tc.order == "recommended" {
				want = "Hotel Central"
			}
			if res.Hotels[0].Name != want || res.Hotels[0].TotalPrice != 3*res.Hotels[0].NightlyPrice {
				t.Fatalf("first=%+v", res.Hotels[0])
			}
			st := googleRowOf(t, res.ProviderStatuses)
			if st.Status != models.StatusPartial || st.Reason != "page_limit" || res.Completeness.State != models.CompletenessPartial || !GoogleRadiusApplied(4, res.ProviderStatuses) {
				t.Fatalf("missing page cap: %+v", st)
			}
		})
	}
}

func TestHotelVariantQuotaStopsRunAndKeepsBest(t *testing.T) {
	calls := 0
	stubGooglePages(t, func(offset int, order string) (parseResult, error) {
		calls++
		if offset == pageSize {
			return parseResult{}, errGoogleQuota
		}
		return parseResult{Hotels: []models.HotelResult{{Name: "Big Bay", Price: 90, Currency: "USD"}, {Name: "Hotel Tiny", Price: 21, Currency: "USD"}}}, nil
	})
	res, err := SearchHotels(context.Background(), "Corfu", sortedHotelOpts(""))
	if err != nil || calls != 2 || res.Count != 2 || res.Hotels[0].Name != "Hotel Tiny" {
		t.Fatalf("calls %d results %+v error %v", calls, res, err)
	}
	if st := googleRowOf(t, res.ProviderStatuses); st.Status != models.StatusRateLimited || st.Results != 2 {
		t.Fatalf("status %+v", st)
	}
}

func TestHotelVariantReal429CountedOnce(t *testing.T) {
	old := HotelRateManager
	HotelRateManager = NewRateManager()
	t.Cleanup(func() { HotelRateManager = old })
	var calls atomic.Int64
	useTestDefaultClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("currency") != "USD" || r.URL.Query().Get("sort") != "8" {
			t.Errorf("bad query %v", r.URL.Query())
		}
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	for i := 0; i < 2; i++ {
		res, err := SearchHotels(context.Background(), "Corfu", sortedHotelOpts("price"))
		if !errors.Is(err, models.ErrRateLimited) || res == nil || res.Success || len(res.ProviderStatuses) != 1 || res.ProviderStatuses[0].Status != models.StatusRateLimited || !strings.Contains(res.ProviderStatuses[0].Error, "retry after") {
			t.Fatalf("no structured refusal: %+v, %v", res, err)
		}
	}
	if calls.Load() != 1 || HotelRateManager.stats["google"].recent429s != 1 {
		t.Fatalf("calls %d first 429 and cooldown counted: %+v", calls.Load(), HotelRateManager.stats["google"])
	}
}

func TestHotelVariantParseErrorIsNotQuota(t *testing.T) {
	old := HotelRateManager
	HotelRateManager = NewRateManager()
	t.Cleanup(func() { HotelRateManager = old })
	stubGooglePages(t, func(offset int, order string) (parseResult, error) { return parseResult{}, models.ErrParseFailed })
	res, err := SearchHotels(context.Background(), "Corfu", sortedHotelOpts("rating"))
	if !errors.Is(err, models.ErrParseFailed) || res == nil || googleRowOf(t, res.ProviderStatuses).Status != models.StatusFailed || HotelRateManager.stats["google"].recent429s != 0 {
		t.Fatalf("parse failure was throttled: %+v %v", res, err)
	}
}

func TestHotelVariantExplicitPriceUsesDatedUnits(t *testing.T) {
	for _, tc := range []struct {
		total float64
		want  string
	}{{90, "dated"}, {300, "nightly"}} {
		rows := []models.HotelResult{
			{Name: "nightly", Price: 45, Currency: "USD", PriceBasis: models.PriceBasisRoomNightly, PriceConfidence: models.PriceConfidenceVerified},
			{Name: "dated", Price: tc.total, Currency: "USD", PriceBasis: models.PriceBasisRoomTotal, PriceConfidence: models.PriceConfidenceVerified},
			{Name: "missing", Currency: "USD"},
			{Name: "other", Price: 1, Currency: "XYZ", PriceBasis: models.PriceBasisRoomNightly},
		}
		opts := sortedHotelOpts("price")
		ensureComparableInTargetCurrency(rows, "USD")
		annotateMonthlyRows(rows, opts)
		for _, order := range []string{"price", "cheapest"} {
			sortHotels(rows, order, 0, 0)
			if rows[0].Name != tc.want || rows[2].Name != "other" || rows[3].Name != "missing" {
				t.Fatalf("%s wrong order: %+v", order, rows)
			}
		}
		opts.MaxPrice = 40
		filtered := filterHotels(rows, opts)
		for _, r := range filtered {
			if r.Name == "nightly" || r.Name == "dated" && tc.total == 300 {
				t.Fatalf("price cap ignored %+v", filtered)
			}
		}
		if tc.total == 90 && filtered[0].Name != "dated" {
			t.Fatalf("stay total used against nightly cap: %+v", filtered)
		}
	}
}

func TestHotelVariantBookingSortAndOccupancy(t *testing.T) {
	opts := sortedHotelOpts("price")
	opts.ChildrenAges = []int{7, 11}
	opts.Rooms = 2
	raw := buildBookingSearchURL("Corfu", opts.CheckIn, opts.CheckOut, opts.Currency, 3, 25, opts)
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("order") != "price" || q.Get("no_rooms") != "2" || q.Get("selected_currency") != "USD" || q.Get("group_children") != "2" || strings.Join(q["age"], ",") != "7,11" || q.Get("offset") != "25" {
		t.Fatal(q)
	}
}

func TestDatedStayDefaultRanksTotalsBeforeUnknownUnits(t *testing.T) {
	opts := sortedHotelOpts(DefaultDatedSort)
	opts.DefaultSort = true
	// USD 45 x 3 is the lowest advertised nightly rate, but its quoted
	// total includes extra charges. EUR 100 converts to USD 150.
	rows := []models.HotelResult{
		{Name: "missing"},
		{Name: "unknown unit", Price: 1, Currency: "USD"},
		{Name: "lower base", Price: 45, NightlyPrice: 45, TotalPrice: 210, Currency: "USD"},
		{Name: "unconverted", Price: 1, TotalPrice: 3, Currency: "XYZ"},
		{Name: "converted", Price: 100, ComparablePrice: 150, TotalPrice: 100, Currency: "EUR"},
		{Name: "lower total", Price: 48, NightlyPrice: 48, TotalPrice: 144, Currency: "USD"},
	}
	sortHotelSearch(rows, opts)
	for i, want := range []string{"lower total", "converted", "lower base", "unconverted", "unknown unit", "missing"} {
		if rows[i].Name != want {
			t.Fatalf("rank %d = %s, want %s", i, rows[i].Name, want)
		}
	}
}
