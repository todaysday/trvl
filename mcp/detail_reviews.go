package mcp

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

var googleReviewSample = hotels.GoogleReviewSample

// Reviews are optional. Keep the successful property envelope on failure
// and never pass booking arguments to the independent OpenBNB reviews tool.
func enrichDetailReviews(ctx context.Context, ref models.SourceRef, details map[string]any) {
	source := strings.ToLower(ref.Source)
	if len(details) == 0 || source != "openbnb" && source != "google_hotels" {
		return
	}
	listing, _ := details["listing"].(map[string]any)
	if details["reviews_status"] != nil || details["reviews"] != nil || listing["reviews"] != nil {
		return
	}
	if !hotelDetailSupported(ref) || !sources.Selected(ctx, source) {
		details["reviews_status"] = "unsupported"
		return
	}
	if source == "google_hotels" && ref.Namespace == googleEntityNS {
		details["reviews_status"] = "unavailable"
		return
	}
	if source == "google_hotels" && details["prices_status"] == "rate_limited" {
		details["reviews_status"] = "rate_limited"
		return
	}
	ratings, _ := listing["ratings"].(map[string]any)
	if source == "openbnb" && argInt(ratings, "overallCount", -1) == 0 {
		details["reviews_status"] = "empty"
		return
	}
	ctx, err := sources.With(ctx, []string{source})
	if err != nil {
		details["reviews_status"] = "unsupported"
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	if err = ctx.Err(); err == nil {
		if source == "google_hotels" {
			err = addGoogleReviewSample(ctx, ref, details)
		} else {
			err = addOpenBNBReviewPage(ctx, ref, details)
		}
	}
	if err != nil {
		details["reviews_status"] = detailReviewFailure(err)
	}
}

func addGoogleReviewSample(ctx context.Context, ref models.SourceRef, details map[string]any) error {
	page, err := googleReviewSample(ctx, ref.ID)
	if err != nil {
		return err
	}
	if page == nil || !page.Success || len(page.Reviews) == 0 || page.HotelID != ref.ID {
		return models.ErrParseFailed
	}
	details["reviews"] = page.Reviews
	details["reviews_status"] = "sample"
	if page.Summary.TotalReviews > 0 && details["review_summary"] == nil {
		details["review_summary"] = page.Summary
	}
	return nil
}

func addOpenBNBReviewPage(ctx context.Context, ref models.SourceRef, details map[string]any) error {
	args := map[string]any{"offset": 0, "limit": 10, "sortingPreference": "MOST_RECENT"}
	if ref.ID != "" {
		args["id"] = ref.ID
	} else {
		args["url"] = ref.URL
	}
	raw, err := sourceHotelDetailsFunc(ctx, "openbnb", "reviews", args)
	// The bridge can return both a generic error and a structured failure.
	// Use the provider's own error code when available.
	page, _ := raw.(map[string]any)
	failure, _ := page["error"].(map[string]any)
	switch failure["code"] {
	case "RATE_LIMITED", "RETRY_AFTER_TOO_LONG":
		return models.ErrRateLimited
	case "TIMEOUT":
		return context.DeadlineExceeded
	}
	if page["status"] == "blocked" {
		return errors.New("OpenBNB blocked the review request")
	}
	if err != nil {
		return err
	}
	reviews, ok := page["reviews"].([]any)
	if !ok || page["status"] != nil && page["status"] != "ok" || checkHotelDetailIdentity(ref, page) != nil || argInt(page, "offset", 0) != 0 {
		return models.ErrParseFailed
	}
	// Keep pagination metadata with the reviews. The upstream cursor counts
	// raw rows and may differ from the number of usable comments returned.
	meta := make(map[string]any)
	for _, key := range []string{"total", "returned", "rawReturned", "offset", "limit", "nextOffset", "sortingPreference", "pageOrderVerified", "coverage", "parseDiagnostics", "reviewTags"} {
		if value, exists := page[key]; exists {
			meta[key] = value
		}
	}
	details["reviews"], details["review_page"] = reviews, meta
	details["reviews_status"] = "sample"
	if len(reviews) == 0 && argInt(page, "total", -1) == 0 {
		details["reviews_status"] = "empty"
	}
	return nil
}

// Report classified outcomes without forwarding raw provider diagnostics.
func detailReviewFailure(err error) string {
	switch {
	case errors.Is(err, travelmcp.ErrNotConfigured):
		return models.StatusNotConfigured
	case errors.Is(err, travelmcp.ErrDisabled):
		return models.StatusDisabled
	case errors.Is(err, travelmcp.ErrUnsupported):
		return models.ReasonUnsupported
	case errors.Is(err, models.ErrParseFailed):
		return "invalid_response"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	if reason := models.ClassifyProviderReason(err.Error()); reason != models.ReasonOther && reason != "" {
		return reason
	}
	return models.ClassifyProviderError(err)
}
