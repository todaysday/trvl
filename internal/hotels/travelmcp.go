package hotels

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func selectedHotelAuxTasks(tasks []hotelAuxTask, selected []string) []hotelAuxTask {
	out := make([]hotelAuxTask, 0, len(tasks))
	for _, task := range tasks {
		if sources.Allows(selected, task.id) || task.id == "external" && sources.AnyRuntime(selected) {
			out = append(out, task)
		}
	}
	return out
}

func bridgeHotelTasks(location string, opts HotelSearchOptions) []hotelAuxTask {
	var tasks []hotelAuxTask
	for _, id := range []string{"openbnb", "pricewin", "ghotels", "hotelscombined"} {
		if !sources.Allows(opts.Sources, id) || (len(opts.Sources) == 0 && (!travelmcp.Enabled(id))) {
			continue
		}
		timeout := 90 * time.Second
		if id == "hotelscombined" {
			timeout = 150 * time.Second
		}
		tasks = append(tasks, hotelAuxTask{id: id, name: id, timeout: timeout, run: func(ctx context.Context) hotelAuxOutcome {
			rows, status, metadata := travelmcp.SearchHotelsWithMetadata(ctx, id, bridgeHotelRequest(location, opts))
			return hotelAuxOutcome{results: rows, statuses: []models.ProviderStatus{status}, metadata: metadata}
		}})
	}
	return tasks
}

const bridgeResultGrace = time.Second

// MCP polling has its own longer budget. Every native provider still stops at
// the original short deadline, even when another task is waiting for a session.
func runHotelAuxWithin(ctx context.Context, fallback time.Duration, task hotelAuxTask) hotelAuxOutcome {
	budget := task.timeout
	if budget <= 0 {
		budget = fallback
	}
	parent := ctx
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	done := make(chan hotelAuxOutcome, 1)
	go func() { done <- task.run(ctx) }()
	select {
	case outcome := <-done:
		return outcome
	case <-ctx.Done():
		// A cooperative polling adapter returns its accumulated pages when
		// cancelled. Allow that bounded return to win over a synthetic empty.
		if task.timeout > 0 && parent.Err() == nil {
			timer := time.NewTimer(bridgeResultGrace)
			defer timer.Stop()
			select {
			case outcome := <-done:
				return outcome
			case <-timer.C:
			}
		}
		return hotelAuxOutcome{statuses: []models.ProviderStatus{hotelProviderStatusFromError(task.id, task.name, fmt.Errorf("provider budget exceeded: %w", ctx.Err()))}, breakerAction: hotelAuxBreakerFailure}
	}
}

// NativeHotelID returns only a native Google ID when provenance is available.
// Legacy rows without source_refs keep their previous behavior.
func NativeHotelID(h models.HotelResult) string {
	if len(h.SourceRefs) == 0 {
		return h.HotelID
	}
	for _, ref := range h.SourceRefs {
		if ref.Source == "google_hotels" && ref.ID != "" {
			return ref.ID
		}
	}
	return ""
}

// bridgeHotelRequest keeps total-party Guests compatible with accommodation
// criteria while sending explicit adult/child occupancy to independent MCPs.
func bridgeHotelRequest(location string, opts HotelSearchOptions) travelmcp.HotelRequest {
	filters := append([]string(nil), opts.Amenities...)
	if opts.MustHaveKitchen {
		filters = append(filters, "kitchen")
	}
	if opts.MustHaveWifi {
		filters = append(filters, "wifi")
	}
	if opts.MustHaveWorkspace {
		filters = append(filters, "dedicated_workspace")
	}
	if opts.MealPlan {
		// HotelsCombined can require breakfast in the fare. Connectors with
		// only a generic breakfast filter can still narrow the candidates.
		filters = append(filters, "breakfast", "free_breakfast")
	}
	return travelmcp.HotelRequest{
		PlaceID: opts.PlaceID, NELat: opts.NELat, NELng: opts.NELng, SWLat: opts.SWLat, SWLng: opts.SWLng,
		GuestFavorite: opts.GuestFavorite, Luxe: opts.Luxe, PrivateBathroom: opts.PrivateBathroom,
		HostLanguages: append([]string(nil), opts.HostLanguages...), MinReviewCount: opts.MinReviewCount,
		Infants: opts.Infants, Pets: opts.Pets, MaxTotalPrice: opts.MaxTotalPrice,
		DateFlexibilityDays: opts.DateFlexibilityDays, DiscoverPartialStays: opts.DiscoverPartialStays,
		MinPartialNights: opts.MinPartialNights, MaxPartialSearches: opts.MaxPartialSearches,
		Cursor: opts.Cursor, TargetResults: opts.TargetResults, SortOrder: opts.SortOrder,
		RoomType: opts.RoomType, EcoCertified: opts.EcoCertified,
		Brands: append([]string(nil), opts.Brands...), SpecialOffers: opts.SpecialOffers,
		Superhost: opts.Superhost, InstantBook: opts.InstantBook,
		Location: location, CheckIn: opts.CheckIn, CheckOut: opts.CheckOut,
		HotelName: opts.HotelName, Area: opts.Area,
		HotelsCombinedSites: append([]string(nil), opts.HotelsCombinedSites...), HotelsCombinedExcludedSites: append([]string(nil), opts.HotelsCombinedExcludedSites...),
		HotelsCombinedTypes: append([]string(nil), opts.HotelsCombinedTypes...), HotelsCombinedStyles: append([]string(nil), opts.HotelsCombinedStyles...), HotelsCombinedDeals: append([]string(nil), opts.HotelsCombinedDeals...),
		Adults: max(1, opts.Guests-len(opts.ChildrenAges)), ChildrenAges: append([]int(nil), opts.ChildrenAges...), Rooms: opts.Rooms, MaxPages: opts.MaxPages,
		Currency: opts.Currency, Sort: opts.Sort, PropertyType: opts.PropertyType,
		Amenities: filters, MinPrice: opts.MinPrice, MaxPrice: opts.MaxPrice,
		MinRating: opts.MinRating, Stars: opts.Stars, RefundableRequired: opts.RefundableRequired || opts.FreeCancellation,
		MinBedrooms: opts.MinBedrooms, MinBeds: opts.MinBeds, MinBathrooms: opts.MinBathrooms,
	}
}

// Enrichment uses source_refs rather than interpreting remote IDs as Google
// identifiers. Original offers remain available if a detail endpoint fails.
func enrichBridgeHotelResults(ctx context.Context, rows []models.HotelResult, location string, opts HotelSearchOptions) []models.HotelResult {
	limit := opts.EnrichRoomsLimit
	if limit <= 0 {
		limit = 5
	}
	limit = min(limit, 10, len(rows))
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for i := 0; i < limit; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			seen := map[string]bool{}
			for _, ref := range rows[i].SourceRefs {
				id := ref.Source
				if seen[id] || (id != "openbnb" && id != "ghotels" && id != "pricewin" && id != "hotelscombined") || !sources.Allows(opts.Sources, id) {
					continue
				}
				seen[id] = true
				timeout := 45 * time.Second
				if id == "hotelscombined" {
					timeout = 150 * time.Second
				}
				detailCtx, cancel := context.WithTimeout(ctx, timeout)
				enriched, err := travelmcp.EnrichHotel(detailCtx, id, rows[i], bridgeHotelRequest(location, opts))
				cancel()
				if err == nil {
					rows[i] = enriched
				} else {
					rows[i].PriceWarnings = append(rows[i].PriceWarnings, id+"_details_unavailable")
				}
			}
		}(i)
	}
	wg.Wait()
	return rows
}

func hotelSourcesAnswered(statuses []models.ProviderStatus, count int) bool {
	if count > 0 {
		return true
	}
	for _, status := range statuses {
		if status.Status == models.StatusOK || status.Status == models.StatusCheckedNoHit {
			return true
		}
	}
	return false
}
