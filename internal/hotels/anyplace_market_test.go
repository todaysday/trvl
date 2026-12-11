package hotels

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/time/rate"
)

// The main dated search connection supplies availability and actual source
// currency. A 22-night monthly comparison must reach it with the full lease.
func TestAnyplaceMarketSearch(t *testing.T) {
	freshHotelBreaker(t)
	t.Setenv("ANYPLACE_BUILD_ID", "")
	enabled, base, limiter := anyplaceEnabled, anyplaceBaseURL, anyplaceLimiter
	anyplaceEnabled, anyplaceLimiter = true, rate.NewLimiter(rate.Inf, 1)
	defer func() { anyplaceEnabled, anyplaceBaseURL, anyplaceLimiter = enabled, base, limiter }()
	for _, tc := range []struct {
		place, slug, fixture, id string
		rent                     float64
	}{
		{"San Francisco", "san-francisco", "sf", "11717", 6728},
		{"New York", "manhattan-new-york-city", "ny", "11743", 6202},
	} {
		t.Run(tc.place, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != http.MethodPost || r.URL.Path != "/api/graphql" {
					http.NotFound(w, r)
					return
				}
				var body struct{ Variables map[string]any }
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("invalid search request")
				}
				filter := rentalMap(body.Variables["filter"])
				if body.Variables["moveInDate"] != "2027-03-01" || body.Variables["moveOutDate"] != "2027-04-01" ||
					filter["moveOutDate"] != "2027-04-01" || filter["orderBy"] != "low_to_high" || r.Header.Get("preferred-currency") != "USD" {
					t.Errorf("monthly dates, source order or USD request lost: %+v", body.Variables)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"search": map[string]any{"results": map[string]any{
					"nodes": []any{anyplaceTestNativeNode(tc.id, tc.slug, tc.rent)}, "totalCount": 2,
					"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "next"},
				}}}})
			}))
			defer server.Close()
			anyplaceBaseURL = server.URL
			opts := stayOpts(StayAuto, "2027-03-01", "2027-03-23")
			opts.Currency = "USD"
			opts.Sources = []string{"anyplace"}
			opts.CenterLat, opts.CenterLon = 37.77, -122.4
			if tc.fixture == "ny" {
				opts.CenterLat, opts.CenterLon = 40.73, -73.93
			}
			result, err := SearchHotelsWithClient(t.Context(), offlineSearchClient(t), tc.place, opts)
			if err != nil {
				t.Fatal(err)
			}
			if calls.Load() != 1 || len(result.Hotels) != 1 {
				t.Fatalf("calls=%d hotels=%d statuses=%+v", calls.Load(), len(result.Hotels), result.ProviderStatuses)
			}
			h := result.Hotels[0]
			if h.Name == "" || h.Price != tc.rent || h.PriceBasis != models.PriceBasisMonthly || h.Currency != "USD" || h.MinStayNights != 30 || len(h.Sources) != 1 ||
				h.PriceConfidence != models.PriceConfidenceUnverified || !slices.Contains(h.PriceWarnings, "dated_monthly_rent_before_fees") ||
				slices.Contains(h.PriceWarnings, "currency_inferred_from_market") || h.Sources[0].NightlyPrice != 0 || h.Sources[0].TotalPrice != 0 ||
				h.MonthlyOption == nil || h.MonthlyOption.RentalCheckOut != "2027-04-01" ||
				!strings.HasPrefix(h.BookingURL, "https://www.anyplace.com/listings/"+tc.slug+"/") ||
				!strings.HasSuffix(h.BookingURL, tc.id) ||
				!slices.ContainsFunc(h.SourceRefs, func(ref models.SourceRef) bool { return ref.Source == "anyplace" && ref.ID == tc.id }) ||
				!slices.ContainsFunc(h.SourceRefs, func(ref models.SourceRef) bool { return ref.Source == "anyplace" && ref.URL == h.BookingURL }) {
				t.Fatalf("incorrect monthly quote or provenance: %+v", h)
			}
			if !slices.ContainsFunc(result.ProviderStatuses, func(st models.ProviderStatus) bool {
				return st.ID == "anyplace" && st.Status == models.StatusPartial && st.Reason == "page_limit"
			}) {
				t.Fatalf("missing limited coverage: %+v", result.ProviderStatuses)
			}
		})
	}
	for _, unsupported := range []string{"San Francisco, Spain", "San Francisco, Испания", "New York, UK"} {
		if _, err := SearchAnyplace(t.Context(), unsupported, HotelSearchOptions{}); !errors.Is(err, models.ErrNotApplicable) {
			t.Fatalf("unexpected market match for %s: %v", unsupported, err)
		}
	}
}

func TestAnyplaceMarketGuardrails(t *testing.T) {
	data, err := os.ReadFile("testdata/anyplace_sf.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, variant := range [][]byte{
		[]byte("<html></html>"),
		bytes.ReplaceAll(data, []byte("san-francisco"), []byte("manhattan-new-york-city")),
		bytes.ReplaceAll(data, []byte(`"code":"US"`), []byte(`"code":"CA"`)),
		bytes.ReplaceAll(data, []byte("baseMonthlyRate"), []byte("baseNightlyRate")),
		bytes.ReplaceAll(data, []byte("www.anyplace.com/listings/"), []byte("other.invalid/listings/")),
		bytes.ReplaceAll(data, []byte("urqlState"), []byte("unknown")),
	} {
		if _, err := parseAnyplaceMarket(variant, "san-francisco", HotelSearchOptions{}); !errors.Is(err, models.ErrParseFailed) {
			t.Fatalf("shape drift or cross-market listing treated as a valid result: %v", err)
		}
	}
	for _, opts := range []HotelSearchOptions{
		{Guests: 3},
		{CheckIn: "2026-12-10", CheckOut: "2027-01-10"},
		{CheckIn: "2027-03-01", CheckOut: "2028-04-01"},
	} {
		rows, err := parseAnyplaceMarket(data, "san-francisco", opts)
		if err != nil || len(rows) != 0 {
			t.Fatalf("ineligible rental %+v: %v", rows, err)
		}
	}
}
