package flights

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/destinations"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

const bridgeResultGrace = time.Second

func usedFlightBridge(statuses []models.ProviderStatus) bool {
	for _, status := range statuses {
		if status.Status == models.StatusSkipped || status.Status == models.StatusDisabled || status.Status == models.StatusNotConfigured {
			continue
		}
		// Composed returns prefix both outbound and inbound status IDs.
		switch status.ID[strings.LastIndexByte(status.ID, ':')+1:] {
		case "pricewin", "virail", "go2trip":
			return true
		}
	}
	return false
}

// Independent MCP polling starts before native discovery so its source
// deadlines do not queue behind Google's I/O. Results keep declaration order.
func startBridgeFlightTasks(ctx context.Context, origin, destination, date string, opts SearchOptions) <-chan []providerOutcome {
	tasks := bridgeFlightTasks(origin, destination, date, opts)
	done := make(chan []providerOutcome, 1)
	go func() { done <- runProviderTasks(ctx, tasks, 3, perProviderTimeout) }()
	return done
}

// Keep native slots stable for existing merge code, while replacing excluded
// tasks with local skips before the breaker, goroutine, or network boundary.
func selectFlightTasks(tasks []providerTask, selected []string) []providerTask {
	for i, task := range tasks {
		if sources.Allows(selected, task.name) {
			continue
		}
		id := task.name
		tasks[i] = providerTask{name: id, local: true, run: func(context.Context) providerOutcome {
			return providerOutcome{status: models.ProviderStatus{ID: id, Name: id, Status: models.StatusSkipped, Reason: "not_selected"}}
		}}
	}
	return tasks
}

func bridgeFlightRequest(origin, destination, date string, opts SearchOptions) travelmcp.FlightRequest {
	return travelmcp.FlightRequest{Origin: origin, Destination: destination, Date: date,
		ReturnDate: opts.ReturnDate, Currency: opts.Currency, Adults: opts.Adults, CabinClass: opts.CabinClass.String()}
}

func bridgeFlightOutcome(rows []models.FlightResult, status models.ProviderStatus) providerOutcome {
	out := providerOutcome{flights: rows, status: status,
		succeeded: status.Status == models.StatusOK || status.Status == models.StatusCheckedNoHit}
	if len(rows) == 0 && status.Status != models.StatusOK && status.Status != models.StatusCheckedNoHit {
		message := status.Error
		if message == "" {
			message = status.FixHint
		}
		if message == "" {
			message = status.Status
		}
		out.err = fmt.Errorf("%s: %s", status.ID, message)
	}
	return out
}

func bridgeFlightTasks(origin, destination, date string, opts SearchOptions) []providerTask {
	var tasks []providerTask
	for _, id := range []string{"pricewin", "virail", "go2trip"} {
		if !sources.Allows(opts.Sources, id) || (len(opts.Sources) == 0 && !travelmcp.Enabled(id)) {
			continue
		}
		budget := 90 * time.Second
		if id == "pricewin" {
			// Include initialization, live polling and any extra result pages.
			// runProviderTasks keeps a final partial snapshot on timeout.
			budget = perProviderTimeout
		}
		tasks = append(tasks, providerTask{name: id, timeout: budget, run: func(ctx context.Context) providerOutcome {
			rows, status := travelmcp.SearchFlights(ctx, id, bridgeFlightRequest(origin, destination, date, opts))
			return bridgeFlightOutcome(rows, status)
		}})
	}
	return tasks
}

func searchBridgeNativeReturn(ctx context.Context, origin, destination, date string, opts SearchOptions) providerOutcome {
	if len(opts.Sources) == 0 && !travelmcp.Enabled("go2trip") {
		return providerOutcome{}
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	rows, status := travelmcp.SearchFlights(ctx, "go2trip", bridgeFlightRequest(origin, destination, date, opts))
	var native []models.FlightResult
	for _, row := range rows {
		if row.FareType == models.FareRoundTrip {
			native = append(native, row)
		}
	}
	normalizeFlightCurrencies(ctx, native, opts.Currency, destinations.ConvertCurrency)
	status.ID = "native_roundtrip:go2trip"
	status.Results = len(native)
	native = mergeFlightResults(native, nil, nil, opts)
	return bridgeFlightOutcome(native, status)
}

// Native providers may finish later than the independent return quote. Keep
// that completed quote even when the shared deadline also becomes ready.
func awaitBridgeNativeReturn(ctx context.Context, ready <-chan providerOutcome) providerOutcome {
	select {
	case outcome := <-ready:
		return outcome
	default:
	}
	select {
	case outcome := <-ready:
		return outcome
	case <-ctx.Done():
		select {
		case outcome := <-ready:
			return outcome
		default:
		}
		return providerOutcome{status: models.ProviderStatus{ID: "native_roundtrip:go2trip", Name: "go2trip", Status: models.StatusTimeout, Error: ctx.Err().Error()}}
	}
}

// A composed ticket exposes one selected quote per direction. Alternatives
// remain nested under that quote, retaining original currencies and references.
func composedLegQuote(f models.FlightResult, direction string) models.PriceSource {
	models.EnsureFlightSourceQuotes(&f)
	return models.PriceSource{Provider: f.Provider, Price: f.Price, Currency: f.Currency, PriceBasis: "per_person",
		BookingURL: f.BookingURL, SourceRefs: models.MergeSourceRefs(f.SourceRefs), FareType: f.FareType,
		Provenance: f.PriceProvenance, FlightLegs: taggedLegs(f.Legs, direction), SegmentSources: models.ClonePriceSources(f.Sources),
		AllInPrice: f.PriceForRanking(), AllInBreakdown: f.ComparableBreakdown, Warnings: append([]string(nil), f.Warnings...),
		CarryOnIncluded: f.CarryOnIncluded, CheckedBagsIncluded: f.CheckedBagsIncluded}
}
