package hotels

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestHotelVariantRatingAndVisibility(t *testing.T) {
	rows := []models.HotelResult{{Name: "A", Rating: 9, RatingScale: 10}, {Name: "B", Rating: 4.9, RatingScale: 5}, {Name: "C", Rating: 4.9}}
	rows = filterHotels(rows, HotelSearchOptions{MinRating: 8})
	sortHotels(rows, "rating", 0, 0)
	if len(rows) != 2 || rows[0].Name != "B" || rows[0].Rating != 4.9 || rows[0].RatingScale != 5 {
		t.Fatalf("rating scale was ignored or rewritten: %+v", rows)
	}
}

func TestHotelVariantRateTerms(t *testing.T) {
	yes, no := true, false
	base := models.RoomInventoryQuote{Provider: "seller", ProviderURL: "https://example.com/A", Source: "pricewin", RateID: "A", Currency: "EUR", NightlyPrice: 110.001, TaxesFeesIncluded: &yes, Refundable: &yes}
	for _, change := range []func(*models.RoomInventoryQuote){
		func(q *models.RoomInventoryQuote) { q.Source = "agoda" },
		func(q *models.RoomInventoryQuote) { q.ProviderURL = "https://example.com/a" },
		func(q *models.RoomInventoryQuote) { q.OccupancyAdults = 1 },
		func(q *models.RoomInventoryQuote) { q.OccupancyChildren = []int{6} },
		func(q *models.RoomInventoryQuote) { q.TaxesFeesIncluded = &no },
		func(q *models.RoomInventoryQuote) { q.Refundable = &no },
		func(q *models.RoomInventoryQuote) { q.NightlyPrice = 110.002 },
	} {
		other := base
		change(&other)
		if got := appendRoomInventoryOption([]models.RoomInventoryQuote{base}, other); len(got) != 2 {
			t.Fatalf("lost distinct rate: %+v", other)
		}
	}
}

func TestHotelVariantMonthlyDatesAndDisabledBooking(t *testing.T) {
	if !MonthlyStayEligible("2027-01-31", "2027-02-22") || MonthlyStayEligible("2027-01-31", "2027-02-21") || MonthlyOnlyProvider("flatio") {
		t.Fatal("incorrect calendar or mixed-provider gating")
	}
	t.Setenv("TRVL_NO_BROWSER_COOKIES", "1")
	t.Setenv("TRVL_NO_TIER2_CDP", "1")
	paths := countBlueground(t)
	orig := SearchBooking
	defer func() { SearchBooking = orig }()
	var booking atomic.Int32
	SearchBooking = func(context.Context, string, HotelSearchOptions) ([]models.HotelResult, error) {
		booking.Add(1)
		return nil, nil
	}
	for _, term := range []StayTerm{StayAuto, StayIncludeMonthly} {
		opts := HotelSearchOptions{Sources: []string{"blueground", "booking"}, CheckIn: "2027-01-31", CheckOut: "2027-02-21", StayTerm: term}
		res, err := SearchHotels(context.Background(), "Vienna", opts)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.ProviderStatuses) != 2 || !slices.ContainsFunc(res.ProviderStatuses, func(s models.ProviderStatus) bool {
			return s.ID == "blueground" && s.Status == models.StatusSkipped && s.Reason == "below_22_nights"
		}) ||
			!slices.ContainsFunc(res.ProviderStatuses, func(s models.ProviderStatus) bool { return s.ID == "booking" && s.Status == models.StatusNotConfigured }) {
			t.Fatalf("incomplete skipped-source status: %+v", res.ProviderStatuses)
		}
		opts.CheckOut = "2027-02-28"
		h := monthlyRow("anyplace", 123)
		h.MinStayNights = 30
		if rows, omitted := applyStayTerm([]models.HotelResult{h}, opts); len(rows) != 0 || omitted != 1 {
			t.Fatal("per-listing minimum ignored")
		}
	}
	if booking.Load() != 0 || len(paths()) != 0 {
		t.Fatalf("unexpected dispatch: booking=%d, blueground=%q", booking.Load(), paths())
	}
}

func TestHotelVariantAgodaCityReuse(t *testing.T) {
	payload, err := os.ReadFile("testdata/agoda_search.json")
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/graphql/search" {
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	origURL, origEnabled := agodaBaseURL, agodaEnabled
	agodaBaseURL, agodaEnabled = srv.URL, true
	defer func() { agodaBaseURL, agodaEnabled = origURL, origEnabled }()
	t.Setenv("AGODA_CITY_ID", "9")
	ctx := WithHotelSearchCache(context.Background())
	opts := HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-03-04", Guests: 2, Currency: "EUR", Rooms: 1}
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			rows, err := SearchAgoda(ctx, "Berlin", opts)
			if err != nil || len(rows) != 3 {
				t.Errorf("Agoda rows=%d, err=%v", len(rows), err)
				return
			}
			rows[0].RoomTypes[0].Name = "changed"
		})
	}
	wg.Wait()
	filter := opts
	filter.MaxPrice = 0.01
	if rows, err := SearchAgoda(ctx, "Berlin", filter); err != nil || len(rows) != 0 {
		t.Fatalf("separate filter lost: %v, %d rows", err, len(rows))
	}
	rows, err := SearchAgoda(WithHotelSearchCache(ctx), "Berlin", opts)
	if err != nil || len(rows) != 3 || rows[0].RoomTypes[0].Name == "changed" || hits.Load() != 2 {
		t.Fatalf("expected isolated city pages per budget: hits=%d, rows=%d, err=%v", hits.Load(), len(rows), err)
	}
	t.Logf("5 concurrent city calls + 2 completed lookups = %d Agoda POST", hits.Load())
	for _, change := range []func(*HotelSearchOptions){
		func(o *HotelSearchOptions) { o.Rooms = 2 },
		func(o *HotelSearchOptions) { o.Guests = 3 },
		func(o *HotelSearchOptions) { o.ChildrenAges = []int{8} },
		func(o *HotelSearchOptions) { o.Currency = "USD" },
		func(o *HotelSearchOptions) { o.CheckOut = "2027-03-05" },
	} {
		next := opts
		change(&next)
		if _, err := SearchAgoda(ctx, "Berlin", next); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := SearchAgoda(WithHotelSearchCache(context.Background()), "Berlin", opts); err != nil || hits.Load() != 8 {
		t.Fatalf("wrong scope or wire key: hits=%d, err=%v", hits.Load(), err)
	}
}

func TestHotelVariantRoomReuseAndRecheck(t *testing.T) {
	base, err := sources.With(context.Background(), []string{"agoda"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithHotelSearchCache(base)
	old := agodaRoomLevelFn
	defer func() { agodaRoomLevelFn = old }()
	var calls atomic.Int32
	agodaRoomLevelFn = func(context.Context, RoomSearchOptions) ([]RoomType, string) {
		calls.Add(1)
		yes := true
		return []RoomType{{Name: "Suite", NightlyPrice: 100, Refundable: &yes, Source: "agoda", Provider: "Agoda", Currency: "USD", InventoryOptions: []models.RoomInventoryQuote{{Provider: "Agoda", Source: "agoda", OccupancyChildren: []int{3}}}}}, ""
	}
	opts := RoomSearchOptions{CheckIn: "2027-01-01", CheckOut: "2027-01-03", HotelID: "id1", Location: "Manila", Currency: "USD", Guests: 3, ChildrenAges: []int{3}}
	one, err := GetRoomAvailabilityWithOpts(ctx, opts)
	if err != nil || len(one.Rooms) != 1 {
		t.Fatalf("unexpected availability: %v,%+v", err, one)
	}
	*one.Rooms[0].Refundable = false
	one.Rooms[0].InventoryOptions[0].OccupancyChildren[0] = 9
	two, err := GetRoomAvailabilityWithOpts(ctx, opts)
	if err != nil || calls.Load() != 1 || !*two.Rooms[0].Refundable || two.Rooms[0].InventoryOptions[0].OccupancyChildren[0] != 3 || two.Rooms[0].Source != "agoda" {
		t.Fatalf("shared or missing room data, calls=%d, err=%v: %+v", calls.Load(), err, two)
	}
	_, err = GetRoomAvailabilityWithOpts(WithHotelSearchCache(base), opts)
	if err != nil || calls.Load() != 2 {
		t.Fatalf("explicit recheck reused an older operation: %v, calls=%d", err, calls.Load())
	}
	t.Log("two passes reuse one lookup; a new request performs a second lookup")
}

func TestHotelVariantGoogleFallbackIsolation(t *testing.T) {
	stubGoogleHotels(t, []models.HotelResult{{Name: "Suites", HotelID: "/g/abc", Price: 83, Currency: "USD"}})
	seedGeo(t, "Vienna")
	ctx := WithHotelSearchCache(context.Background())
	opts := HotelSearchOptions{CheckIn: "2027-01-01", CheckOut: "2027-01-03", Guests: 2, Currency: "USD", MaxPages: 1}
	orig := fetchHotelPageFullFn
	var calls atomic.Int32
	fetchHotelPageFullFn = func(ctx context.Context, client *batchexec.Client, location string, opts HotelSearchOptions, offset int, order string) (parseResult, error) {
		calls.Add(1)
		return orig(ctx, client, location, opts, offset, order)
	}
	defer func() { fetchHotelPageFullFn = orig }()
	for range 5 {
		res, _, err := googleFallbackSearch(ctx, "Vienna", opts)
		if err != nil || len(res.Hotels) != 1 || len(res.ProviderStatuses) != 1 || res.ProviderStatuses[0].ID != "google_hotels" {
			t.Fatalf("fallback dispatch: %v,%+v", err, res)
		}
		res.Hotels[0].Name = "caller copy"
	}
	if calls.Load() != 1 {
		t.Fatalf("Google pages fetched=%d", calls.Load())
	}
	t.Logf("5 identical Google fallbacks = %d page; auxiliary statuses = 0", calls.Load())
	opts.propertyQuery = "Suites, Vienna"
	first := hotelSearchKey("Vienna", opts)
	opts.propertyQuery = "Palace, Vienna"
	if hotelSearchKey("Vienna", opts) == first {
		t.Fatal("different properties in the same city shared a key")
	}
}

func TestHotelVariantTrivagoAdvertiserAndLinks(t *testing.T) {
	raw, err := parseTrivagoResponse(readTrivagoFixture(t, "trivago_accommodation_search.json"))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := parseTrivagoAccommodations(raw, "USD")
	if err != nil || len(rows) != 2 || rows[0].Sources[0].Seller != "Riu.com" || rows[0].Price != 223 || rows[1].Price != 168 || rows[1].Sources[0].Seller != "Hotels.com" || rows[0].SourceRefs[0].ID != "100-8007" {
		t.Fatalf("Trivago fixture lost terms: %v, %+v", err, rows)
	}
	legacy := trivagoAccommodation{Name: "Roma", BookingLinks: []trivagoBookingLink{{Provider: "A", Price: 110, Currency: "EUR", URL: "https://example.com/a"}, {Provider: "B", Price: 108, Currency: "EUR", URL: "https://example.com/b"}, {Provider: "C", Price: 1, Currency: "GBP", URL: "https://example.com/c"}}}
	h := mapTrivagoAccommodations([]trivagoAccommodation{legacy}, "EUR")[0]
	if h.Price != 108 || h.BookingURL != "https://example.com/b" || len(h.Sources) != 3 || h.Sources[2].Currency != "GBP" {
		t.Fatalf("legacy price disassociated from link: %+v", h)
	}
}
