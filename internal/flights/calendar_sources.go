package flights

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

// CalendarSourceOptions extends explicit calendar discovery without changing
// the live CalendarOptions contract used by trip optimizers.
type CalendarSourceOptions struct {
	CalendarOptions
	Cabin string
}

// CalendarSourceResult separates stored observations from the live dates used
// by existing trip calculations. Count always counts live dates only.
type CalendarSourceResult struct {
	models.DateSearchResult
	StoredObservations []travelmcp.StoredFlightPrice `json:"stored_observations,omitempty"`
	StoredCount        int                           `json:"stored_count"`
	ProviderStatuses   []models.ProviderStatus       `json:"provider_statuses"`
	Completeness       models.Completeness           `json:"completeness"`
	DataKinds          map[string]string             `json:"data_kinds"`
	Notice             string                        `json:"notice"`
}

type calendarSourceCalls struct {
	live            func(context.Context, string, string, CalendarOptions) (*models.DateSearchResult, error)
	stored          func(context.Context, travelmcp.FlightCalendarRequest) ([]travelmcp.StoredFlightPrice, models.ProviderStatus)
	priceWinEnabled bool
}

// SearchCalendarSources is the explicit multi-source calendar operation. The
// existing SearchCalendar remains the live-only primitive for optimizers.
func SearchCalendarSources(ctx context.Context, origin, destination string, opts CalendarSourceOptions) (*CalendarSourceResult, error) {
	return searchCalendarSources(ctx, origin, destination, opts, calendarSourceCalls{
		live: SearchCalendar, stored: travelmcp.PriceWinFareCalendar, priceWinEnabled: travelmcp.Enabled("pricewin"),
	})
}

func searchCalendarSources(ctx context.Context, origin, destination string, opts CalendarSourceOptions, calls calendarSourceCalls) (*CalendarSourceResult, error) {
	ctx, selected, err := sources.Bind(ctx, nil, sources.Flights)
	if err != nil {
		return nil, err
	}
	opts.defaults()
	if opts.Cabin == "" {
		opts.Cabin = "economy"
	}
	cabin, err := models.ParseCabinClass(opts.Cabin)
	if err != nil {
		return nil, err
	}
	opts.Cabin = cabin.String()
	if err := models.ValidateDateRange(opts.FromDate, opts.ToDate); err != nil {
		return nil, err
	}
	result := &CalendarSourceResult{
		DateSearchResult: models.DateSearchResult{TripType: "one_way", DateRange: opts.FromDate + " to " + opts.ToDate, Dates: []models.DatePriceResult{}},
		DataKinds:        map[string]string{},
		Notice:           "dates and count describe live calendar prices. stored_observations and stored_count describe historical one-way fares for one adult, not availability or forecasts. Missing history is not sold out. Provider completeness describes retrieval of these different datasets, not exhaustive market coverage.",
	}
	if opts.RoundTrip {
		result.TripType = "round_trip"
	}
	ids := []string{"google_flights"}
	if len(selected) > 0 {
		ids = selected
	} else if calls.priceWinEnabled {
		ids = append(ids, "pricewin")
	}
	statuses := make([]models.ProviderStatus, len(ids))
	var live *models.DateSearchResult
	var stored []travelmcp.StoredFlightPrice
	var wg sync.WaitGroup
	for i, id := range ids {
		statuses[i] = models.ProviderStatus{ID: id, Name: id, Status: models.StatusSkipped, Reason: models.ReasonUnsupported}
		if id != "google_flights" && id != "pricewin" {
			statuses[i].Error = "This source has no verified calendar operation."
			continue
		}
		// A live calendar can use its existing per-day fallback. That
		// fallback must inherit only this source, never the other calendar
		// tasks or the unrestricted multi-provider flight search scope.
		providerCtx, _, err := sources.Bind(ctx, []string{id}, sources.Flights)
		if err != nil {
			statuses[i].Status, statuses[i].Error = models.StatusFailed, err.Error()
			continue
		}
		switch id {
		case "google_flights":
			result.DataKinds[id] = "live_calendar"
			if opts.Cabin != "economy" {
				statuses[i].Error = "The Google calendar adapter currently supports economy only."
				continue
			}
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				var err error
				live, err = calls.live(providerCtx, origin, destination, opts.CalendarOptions)
				s := models.ProviderStatus{ID: "google_flights", Name: "google_flights", Status: models.StatusOK}
				if err == nil && (live == nil || !live.Success) {
					err = fmt.Errorf("Google calendar did not return a successful price response")
				}
				var refusal *googleCalendarError
				if errors.As(err, &refusal) {
					s = refusal.status
				} else if err != nil {
					s.Status, s.Error = models.ClassifyProviderError(err), err.Error()
				}
				if live != nil {
					s.Results = len(live.Dates)
					if err != nil && s.Results > 0 {
						s.Status = models.StatusPartial
					}
				}
				statuses[i] = s
			}(i)
		case "pricewin":
			result.DataKinds[id] = "stored_observation"
			if opts.RoundTrip {
				statuses[i].Error = "PriceWin stores one-way observations; they cannot price a round trip."
				continue
			}
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				stored, statuses[i] = calls.stored(providerCtx, travelmcp.FlightCalendarRequest{
					Origin: origin, Destination: destination, FromDate: opts.FromDate, ToDate: opts.ToDate, Cabin: opts.Cabin,
				})
			}(i)
		}
	}
	wg.Wait()
	if live != nil {
		result.Dates = live.Dates
		if result.Dates == nil {
			result.Dates = []models.DatePriceResult{}
		}
	}
	result.Count = len(result.Dates)
	result.StoredObservations, result.StoredCount = stored, len(stored)
	result.ProviderStatuses = statuses
	result.Completeness = models.ComputeCompleteness(statuses)
	result.Success = result.Count > 0 || result.StoredCount > 0 || slices.ContainsFunc(statuses, func(s models.ProviderStatus) bool { return s.Status == models.StatusOK })
	if !result.Success {
		result.Error = "No selected calendar source completed. Inspect provider_statuses; no live or stored fare is established."
	}
	return result, nil
}
