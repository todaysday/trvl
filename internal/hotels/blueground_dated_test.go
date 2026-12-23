package hotels

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/time/rate"
)

// Public Athens listing fields reduced to the dated rent contract. baseRent is
// a different value and lower than the charge for the selected month.
const (
	bgAthens314 = `{"code":"314","path":"p/furnished-apartments/ath-314","baseRent":{"amount":2300,"currency":"EUR"},"rent":{"amount":3960,"currency":"EUR","minDuration":{"start":"2027-03-01","end":"2027-04-01"}}}`
	bgAthens813 = `{"code":"813","path":"p/furnished-apartments/ath-813","baseRent":{"amount":1220,"currency":"EUR"},"rent":{"amount":2150,"currency":"EUR","minDuration":{"start":"2027-03-01","end":"2027-04-01"}}}`
)

func bgCatalogue(page, total int, rows ...string) string {
	return fmt.Sprintf(`{"destination":{"cityCode":"ATH"},"totalItems":%d,"properties":{"main":[%s]}}`, total, strings.Join(rows, ","))
}

func bgServeDated(t *testing.T, first, second string) *atomic.Int64 {
	t.Helper()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		q := r.URL.Query()
		if r.URL.Path == "/furnished-apartments-athens-greece" && len(q) == 0 {
			fmt.Fprint(w, `<script>window.__INITIAL_STATE__={"configuration":{"initialData":{"location":{"marketCode":"ATH","placeId":"actual-source-place","bedrooms":[0,1,2,3,4]}}}};</script>`)
			return
		}
		if r.URL.Path != "/api/sp" || q.Get("currency") != "USD" || q.Get("marketCode") != "ATH" || q.Get("placeId") != "actual-source-place" ||
			q.Get("checkIn") != "2027-03-01" || q.Get("checkOut") != "2027-04-01" || q.Get("totalMonthly") != "true" {
			t.Errorf("unexpected request %v", r.URL)
			http.NotFound(w, r)
			return
		}
		switch q.Get("offset") {
		case "0":
			if first == "" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			fmt.Fprint(w, first)
		case "1":
			if second == "" {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			fmt.Fprint(w, second)
		default:
			fmt.Fprint(w, bgCatalogue(0, 2))
		}
	}))
	t.Cleanup(srv.Close)
	enabled, base, client, limiter := bluegroundEnabled, bluegroundBaseURL, bluegroundClient, bluegroundLimiter
	bluegroundEnabled, bluegroundBaseURL, bluegroundClient, bluegroundLimiter = true, srv.URL, srv.Client(), rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(func() {
		bluegroundEnabled, bluegroundBaseURL, bluegroundClient, bluegroundLimiter = enabled, base, client, limiter
	})
	return &calls
}

func TestBluegroundDatedSearchUsesOneCatalogueRequestPerPage(t *testing.T) {
	for _, tc := range []struct {
		name, second, reason string
		pages, calls, count  int
		lowest               float64
	}{
		{"explicit one page plus city metadata", "", "page_limit", 1, 2, 1, 3960},
		{"deduplicate and sort across pages", bgCatalogue(2, 2, bgAthens314, bgAthens813), "", 3, 4, 2, 2150},
		{"repeated listings", bgCatalogue(2, 2, bgAthens314), "catalogue_shortfall", 3, 3, 1, 3960},
		{"late error keeps dated results", "", "page_failed", 2, 3, 1, 3960},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := bgServeDated(t, bgCatalogue(0, 2, bgAthens314), tc.second)
			coverage := &hotelPageCoverage{}
			got, err := SearchBlueground(context.Background(), "Athens", HotelSearchOptions{
				CheckIn: "2027-03-01", CheckOut: "2027-03-23", StayTerm: StayAuto, Sort: "cheapest",
				MaxPages: tc.pages, pageCoverage: coverage,
			})
			if err != nil || int(requests.Load()) != tc.calls || len(got) != tc.count || coverage.reason != tc.reason {
				t.Fatalf("results=%d calls=%d coverage=%q error=%v", len(got), requests.Load(), coverage.reason, err)
			}
			h := got[0]
			if h.Price != tc.lowest || h.Currency != "EUR" || h.PriceBasis != models.PriceBasisMonthly || len(h.Sources) != 1 {
				t.Fatalf("wrong monthly price %+v", h)
			}
			s := h.Sources[0]
			if s.Price != h.Price || s.Currency != "EUR" ||
				s.PriceBasis != h.PriceBasis || s.TaxesFeesIncluded == nil || *s.TaxesFeesIncluded || strings.Contains(s.BookingURL, "?") {
				t.Fatalf("wrong offer %+v", s)
			}
		})
	}
}

func TestBluegroundDatedSearchDistinguishesEmptyFromFailure(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		fail       bool
	}{
		{"no matching homes", bgCatalogue(0, 0), false},
		{"catalogue refused", "", true},
		{"no result list", `<script>window.__INITIAL_STATE__={}</script>`, true},
		{"wrong stay", bgCatalogue(0, 1, strings.Replace(bgAthens314, "2027-04-01", "2027-04-02", 1)), true},
		{"base rent alone", bgCatalogue(0, 1, strings.Replace(bgAthens314, "3960", "0", 1)), true},
		{"destination ignored", strings.Replace(bgCatalogue(0, 0), "ATH", "PAR", 1), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := bgServeDated(t, tc.body, "")
			got, err := SearchBlueground(context.Background(), "Athens", HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", MaxPages: 1})
			if len(got) > 0 || requests.Load() != 2 || (err != nil) != tc.fail {
				t.Fatalf("got %v requests=%d err=%v", got, requests.Load(), err)
			}
		})
	}
}

func TestBluegroundUndatedFloorDoesNotAssumeFirstCalendarOption(t *testing.T) {
	html := []byte(`<script>Blueground.pageData = {
      property: {"lowestRent":{"currency":"EUR","amount":3082},"bookingCalendar":{"options":[{"minStayMonths":3},{"minStayMonths":1}]}}
    }</script>`)
	p, c, m := parseBluegroundDetail(html)
	if p != 3082 || c != "EUR" || m != 0 {
		t.Fatalf("got %v %s minimum %d", p, c, m)
	}
}

// Reproduce the core price pipeline. Dated rentals and a shorter trip have
// different checkout dates. The longer option must retain its headline rent.
func TestBluegroundExtendedRentSurvivesHeadlineSelection(t *testing.T) {
	bgServeDated(t, bgCatalogue(0, 1, bgAthens314), "")
	opts := HotelSearchOptions{MaxPages: 1, CheckIn: "2027-03-01", CheckOut: "2027-03-23", StayTerm: StayAuto, Currency: "USD", Guests: 2, Rooms: 1}
	rows, err := SearchBlueground(context.Background(), "Athens", monthlyProviderOptions("blueground", opts))
	if err != nil {
		t.Fatal(err)
	}
	rows, _ = applyStayTerm(rows, opts)
	models.PrepareHotelStayPrices(rows, opts.CheckIn, opts.CheckOut, opts.Guests, nil, opts.Rooms)
	models.FinalizeHotelPriceTrust(rows, opts.Currency, time.Now(), func(amount float64, from, to string) (float64, bool) {
		if from == "EUR" && to == "USD" {
			return amount * 1.25, true
		}
		return 0, false
	})
	annotateMonthlyRows(rows, opts)
	if len(rows) != 1 {
		t.Fatalf("got %d rentals, want one", len(rows))
	}
	h := rows[0]
	if h.Price != 4950 || h.Currency != "USD" || h.MonthlyOption == nil ||
		h.MonthlyOption.ComparisonTotal != 4950 || h.MonthlyOption.RentalCheckOut != "2027-04-01" ||
		h.MonthlyOption.EffectiveNightlyPrice != 225 || h.Sources[0].Price != 3960 || h.Sources[0].Currency != "EUR" {
		t.Fatalf("lost or mispriced the longer rental: price=%v %s option=%+v source=%+v", h.Price, h.Currency, h.MonthlyOption, h.Sources)
	}
}
