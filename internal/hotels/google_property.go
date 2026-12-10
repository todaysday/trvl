package hotels

import (
	"context"
	"errors"
	"fmt"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// GooglePropertyDetails reads the entity once for rooms, amenities and reviews, then
// gets the selected property's dated partner prices. A missing price must
// never turn into a new city search or a request to a different provider.
func GooglePropertyDetails(ctx context.Context, opts HotelPriceOpts) (map[string]any, error) {
	if err := sources.Require(ctx, "google_hotels"); err != nil {
		return nil, err
	}
	if !models.IsGoogleHotelID(opts.HotelID) {
		return nil, fmt.Errorf("Google hotel entity ID required")
	}
	if err := googleListRefusal(ctx); err != nil {
		return nil, err
	}
	out := map[string]any{}
	page, pageErr := googleEntityPage(ctx, RoomSearchOptions{
		HotelID: opts.HotelID, CheckIn: opts.CheckIn, CheckOut: opts.CheckOut, Currency: opts.Currency,
	})
	if pageErr != nil && (errors.Is(pageErr, models.ErrRateLimited) || ctx.Err() != nil) {
		return nil, pageErr
	}
	if page != "" {
		rooms, name := parseRoomsFromPage(page, opts.Currency)
		if name != "" {
			out["name"] = name
		}
		if len(rooms) > 0 {
			out["rooms"] = rooms
			// The page is dated, but only the partner RPC accepts the party.
			out["room_occupancy_verified"] = false
		}
		if amenities, _ := parseDetailAmenities(page); len(amenities) > 0 {
			out["amenities"] = amenities
		}
		propertyPageReviews(out, page, opts.HotelID)
	}

	prices, priceErr := hotelPricesRPC(ctx, opts)
	if prices != nil && len(prices.Providers) > 0 {
		out["prices"] = prices.Providers
	} else if len(out) == 0 {
		if priceErr == nil || isNoProviderPricesError(priceErr) {
			priceErr = ErrPriceNoData
		}
		return nil, errors.Join(pageErr, priceErr)
	} else {
		out["prices_status"] = "unavailable"
		if errors.Is(priceErr, models.ErrRateLimited) {
			out["prices_status"] = "rate_limited"
		}
	}
	if pageErr != nil {
		out["entity_status"] = "unavailable"
	}
	return out, nil
}

const propertyReviewLimit = 10

// The page can repeat the same review across several embedded sections.
// Its generic array parser can also match room descriptions with a rating.
// Only use dated comments as evidence on this mixed-content page.
func propertyPageReviews(out map[string]any, page, hotelID string) {
	sample, err := parseReviewsFromPage(page, hotelID, ReviewOptions{})
	if err != nil {
		return
	}
	if reviews := uniqueReviewSample(sample.Reviews, true); len(reviews) > 0 {
		out["reviews"] = reviews
		out["reviews_status"] = "sample"
	}
}

func uniqueReviewSample(rows []models.HotelReview, requireDate bool) []models.HotelReview {
	seen := make(map[models.HotelReview]bool)
	var reviews []models.HotelReview
	for _, r := range rows {
		if (!requireDate || r.Date != "") && r.Text != "" && !seen[r] {
			seen[r] = true
			reviews = append(reviews, r)
			if len(reviews) == propertyReviewLimit {
				break
			}
		}
	}
	return reviews
}

// GoogleReviewSample uses only the dedicated review RPC. The property lookup
// has already read the entity page, so the standalone review fallback would
// fetch that page a second time.
func GoogleReviewSample(ctx context.Context, hotelID string) (*models.HotelReviewResult, error) {
	if err := sources.Require(ctx, "google_hotels"); err != nil {
		return nil, err
	}
	if !models.IsGoogleHotelID(hotelID) {
		return nil, fmt.Errorf("Google hotel entity ID required")
	}
	if err := googleListRefusal(ctx); err != nil {
		return nil, err
	}
	page, err := getReviewsViaBatchExecute(ctx, DefaultClient(), hotelID, ReviewOptions{Limit: propertyReviewLimit, Sort: "newest"})
	if err == nil && page != nil {
		page.Reviews = uniqueReviewSample(page.Reviews, false)
		page.Count = len(page.Reviews)
	}
	return page, err
}
