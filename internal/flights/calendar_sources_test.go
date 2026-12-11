package flights

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func TestCalendarSourcesKeepStoredPricesOutsideLiveDates(t *testing.T) {
	for _, selected := range [][]string{{"pricewin"}, {"google_flights", "pricewin"}} {
		ctx, _ := sources.With(context.Background(), selected)
		liveCalls, storedCalls := 0, 0
		out, err := searchCalendarSources(ctx, "MNL", "CEB", CalendarSourceOptions{CalendarOptions: CalendarOptions{FromDate: "2027-02-01", ToDate: "2027-02-28"}}, calendarSourceCalls{
			live: func(context.Context, string, string, CalendarOptions) (*models.DateSearchResult, error) {
				liveCalls++
				return &models.DateSearchResult{Success: true, Dates: []models.DatePriceResult{{Date: "2027-02-02", Price: 100, Currency: "USD"}}}, nil
			},
			stored: func(context.Context, travelmcp.FlightCalendarRequest) ([]travelmcp.StoredFlightPrice, models.ProviderStatus) {
				storedCalls++
				return []travelmcp.StoredFlightPrice{{Date: "2027-02-02", Price: 5, Currency: "USD", DataKind: "stored_observation"}}, models.ProviderStatus{ID: "pricewin", Status: models.StatusOK, Results: 1}
			},
		})
		wantLive := len(selected) - 1
		if err != nil || liveCalls != wantLive || storedCalls != 1 || out.Count != wantLive || out.StoredCount != 1 || !out.Success {
			t.Fatalf("selected=%v result=%+v live=%d stored=%d err=%v", selected, out, liveCalls, storedCalls, err)
		}
		if wantLive > 0 && out.Dates[0].Price != 100 {
			t.Fatal("cheap historical observation replaced a current price")
		}
	}
}

func TestCalendarSourcesNoBroadSearchForUnsupportedCalendar(t *testing.T) {
	for _, tc := range []struct {
		source    string
		roundTrip bool
	}{{"kiwi", false}, {"pricewin", true}} {
		ctx, _ := sources.With(context.Background(), []string{tc.source})
		out, err := searchCalendarSources(ctx, "MNL", "CEB", CalendarSourceOptions{CalendarOptions: CalendarOptions{FromDate: "2027-02-01", ToDate: "2027-02-28", RoundTrip: tc.roundTrip, TripLength: 7}}, calendarSourceCalls{
			live: func(context.Context, string, string, CalendarOptions) (*models.DateSearchResult, error) {
				t.Fatal("unexpected Google search")
				return nil, nil
			},
			stored: func(context.Context, travelmcp.FlightCalendarRequest) ([]travelmcp.StoredFlightPrice, models.ProviderStatus) {
				t.Fatal("unexpected stored query")
				return nil, models.ProviderStatus{}
			},
		})
		if err != nil || out.Success || out.ProviderStatuses[0].Reason != models.ReasonUnsupported {
			t.Fatalf("unsupported calendar became empty success: %+v %v", out, err)
		}
	}
}

func TestCalendarSourcesPreservesStoredHistoryWhenLiveFails(t *testing.T) {
	out, err := searchCalendarSources(context.Background(), "MNL", "CEB", CalendarSourceOptions{CalendarOptions: CalendarOptions{FromDate: "2027-02-01", ToDate: "2027-02-28"}}, calendarSourceCalls{
		priceWinEnabled: true,
		live: func(context.Context, string, string, CalendarOptions) (*models.DateSearchResult, error) {
			return nil, errors.New("provider offline")
		},
		stored: func(context.Context, travelmcp.FlightCalendarRequest) ([]travelmcp.StoredFlightPrice, models.ProviderStatus) {
			return []travelmcp.StoredFlightPrice{{Date: "2027-02-02", Price: 50}}, models.ProviderStatus{ID: "pricewin", Status: models.StatusOK, Results: 1}
		},
	})
	if err != nil || !out.Success || out.Count != 0 || out.StoredCount != 1 || len(out.ProviderStatuses) != 2 || out.ProviderStatuses[0].Status != models.StatusFailed {
		t.Fatalf("partial historical result lost or live price invented: %+v %v", out, err)
	}
}

func TestCalendarSourcesIsolateNestedSearchScope(t *testing.T) {
	for _, selected := range [][]string{nil, {"google_flights", "pricewin"}} {
		ctx, err := sources.With(context.Background(), selected)
		if err != nil {
			t.Fatal(err)
		}
		out, err := searchCalendarSources(ctx, "MNL", "CEB", CalendarSourceOptions{CalendarOptions: CalendarOptions{
			FromDate: "2027-02-01", ToDate: "2027-02-02",
		}}, calendarSourceCalls{
			priceWinEnabled: true,
			live: func(ctx context.Context, _, _ string, _ CalendarOptions) (*models.DateSearchResult, error) {
				// SearchCalendar's existing SearchDates fallback eventually
				// inherits this scope in SearchFlightsWithClient.
				_, inherited, err := sources.Bind(ctx, nil, sources.Flights)
				if err != nil || !slices.Equal(inherited, []string{"google_flights"}) || sources.Selected(ctx, "pricewin") {
					t.Errorf("Google calendar could repeat other providers: %v %v", inherited, err)
				}
				return &models.DateSearchResult{Success: true}, nil
			},
			stored: func(ctx context.Context, _ travelmcp.FlightCalendarRequest) ([]travelmcp.StoredFlightPrice, models.ProviderStatus) {
				if !slices.Equal(sources.From(ctx), []string{"pricewin"}) || sources.Selected(ctx, "google_flights") {
					t.Errorf("stored calendar has broad scope: %v", sources.From(ctx))
				}
				return nil, models.ProviderStatus{ID: "pricewin", Status: models.StatusOK}
			},
		})
		if err != nil || !out.Success || len(out.ProviderStatuses) != 2 || !slices.Equal(sources.From(ctx), selected) {
			t.Fatalf("result=%+v parent=%v err=%v", out, sources.From(ctx), err)
		}
	}
}

func TestCalendarSourcesCanonicalCabinAndSingleDay(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"Economy", "economy"}, {" coach ", "economy"}, {"premium economy", "premium_economy"},
	} {
		liveCalls, storedCalls := 0, 0
		out, err := searchCalendarSources(context.Background(), "MNL", "CEB", CalendarSourceOptions{
			CalendarOptions: CalendarOptions{FromDate: "2027-02-01", ToDate: "2027-02-01"}, Cabin: tc.input,
		}, calendarSourceCalls{
			priceWinEnabled: true,
			live: func(context.Context, string, string, CalendarOptions) (*models.DateSearchResult, error) {
				liveCalls++
				return &models.DateSearchResult{Success: true}, nil
			},
			stored: func(_ context.Context, req travelmcp.FlightCalendarRequest) ([]travelmcp.StoredFlightPrice, models.ProviderStatus) {
				storedCalls++
				if req.Cabin != tc.want || req.FromDate != req.ToDate {
					t.Errorf("noncanonical cabin or changed inclusive day: %+v", req)
				}
				return nil, models.ProviderStatus{ID: "pricewin", Status: models.StatusOK}
			},
		})
		wantLive := 0
		if tc.want == "economy" {
			wantLive = 1
		}
		if err != nil || !out.Success || liveCalls != wantLive || storedCalls != 1 {
			t.Fatalf("cabin=%s result=%+v live=%d stored=%d err=%v", tc.input, out, liveCalls, storedCalls, err)
		}
	}
}
