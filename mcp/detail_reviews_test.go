package mcp

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func TestEnrichDetailReviewsOpenBNB(t *testing.T) {
	old := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = old })
	for _, ref := range []models.SourceRef{
		{Source: "openbnb", ID: "123", Namespace: "airbnb"},
		{Source: "openbnb", URL: "https://www.airbnb.com/rooms/123"},
	} {
		want := map[string]any{"offset": 0, "limit": 10, "sortingPreference": "MOST_RECENT"}
		if ref.ID != "" {
			want["id"] = ref.ID
		} else {
			want["url"] = ref.URL
		}
		reviews := []any{map[string]any{"id": "1234", "comments": "Quiet.", "response": "Thanks!"}}
		calls := 0
		sourceHotelDetailsFunc = func(ctx context.Context, source, kind string, args map[string]any) (any, error) {
			calls++
			if source != "openbnb" || sources.ContextKey(ctx) != source || kind != "reviews" || !reflect.DeepEqual(args, want) {
				t.Fatalf("unexpected request: %s %s %+v", source, kind, args)
			}
			return map[string]any{
				"status": "ok", "listingId": "123", "reviews": reviews, "offset": 0,
				"returned": 1, "nextOffset": 3, "total": 31, "coverage": map[string]any{"stopReason": "page_limit"},
			}, nil
		}
		details := map[string]any{"listingId": "123", "photos": []string{"photo"}}
		enrichDetailReviews(context.Background(), ref, details)
		enrichDetailReviews(context.Background(), ref, details)
		page, _ := details["review_page"].(map[string]any)
		if calls != 1 || !reflect.DeepEqual(details["reviews"], reviews) || details["reviews_status"] != "sample" ||
			page["nextOffset"] != 3 || page["coverage"] == nil || details["photos"] == nil {
			t.Fatalf("lost details, repeated call or changed upstream cursor: calls=%d %+v", calls, details)
		}
	}
}

func TestEnrichDetailReviewsGoogle(t *testing.T) {
	old := googleReviewSample
	t.Cleanup(func() { googleReviewSample = old })
	calls := 0
	googleReviewSample = func(ctx context.Context, id string) (*models.HotelReviewResult, error) {
		calls++
		if id != "/g/hotel" || sources.ContextKey(ctx) != "google_hotels" {
			t.Fatalf("wrong Google request: %s %s", id, sources.ContextKey(ctx))
		}
		return &models.HotelReviewResult{
			Success: true, HotelID: id, Reviews: []models.HotelReview{{Text: "Quiet.", Rating: 5}},
			Summary: models.ReviewSummary{TotalReviews: 46, AverageRating: 4.5},
		}, nil
	}
	ref := models.SourceRef{Source: "google_hotels", ID: "/g/hotel"}
	details := map[string]any{"name": "Grand"}
	enrichDetailReviews(context.Background(), ref, details)
	enrichDetailReviews(context.Background(), ref, details)
	if calls != 1 || details["reviews_status"] != "sample" || details["reviews"] == nil || details["review_summary"] == nil {
		t.Fatalf("calls=%d %+v", calls, details)
	}
}

func TestEnrichDetailReviewsNoExtraLookup(t *testing.T) {
	old, oldGoogle := sourceHotelDetailsFunc, googleReviewSample
	t.Cleanup(func() { sourceHotelDetailsFunc, googleReviewSample = old, oldGoogle })
	sourceHotelDetailsFunc = func(context.Context, string, string, map[string]any) (any, error) {
		t.Fatal("unexpected bridge call")
		return nil, nil
	}
	googleReviewSample = func(context.Context, string) (*models.HotelReviewResult, error) {
		t.Fatal("unexpected Google call")
		return nil, nil
	}
	ctx := context.Background()
	pricewin, _ := sources.With(ctx, []string{"pricewin"})
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	airbnb := models.SourceRef{Source: "openbnb", ID: "123"}
	google := models.SourceRef{Source: "google_hotels", ID: "/g/hotel"}
	for _, tc := range []struct {
		ctx     context.Context
		ref     models.SourceRef
		details map[string]any
		status  any
	}{
		{ctx, airbnb, map[string]any{"listing": map[string]any{"reviews": []any{"guest"}}}, nil},
		{ctx, google, map[string]any{"reviews": []models.HotelReview{{Text: "Good"}}}, nil},
		{ctx, google, map[string]any{"prices_status": "rate_limited"}, "rate_limited"},
		{ctx, airbnb, map[string]any{"listing": map[string]any{"ratings": map[string]any{"overallCount": 0}}}, "empty"},
		{pricewin, airbnb, map[string]any{"name": "Grand"}, "unsupported"},
		{ctx, models.SourceRef{Source: "ghotels", ID: "123"}, map[string]any{"name": "Grand"}, nil},
		{canceled, google, map[string]any{"name": "Grand"}, "canceled"},
	} {
		enrichDetailReviews(tc.ctx, tc.ref, tc.details)
		if tc.details["reviews_status"] != tc.status {
			t.Errorf("wrong status for %+v: %+v", tc.ref, tc.details)
		}
	}
}

func TestEnrichDetailReviewsPartialFailure(t *testing.T) {
	old := sourceHotelDetailsFunc
	t.Cleanup(func() { sourceHotelDetailsFunc = old })
	for _, tc := range []struct {
		page   map[string]any
		err    error
		status string
	}{
		{nil, travelmcp.ErrNotConfigured, "not_configured"},
		{nil, context.DeadlineExceeded, "timeout"},
		{nil, models.ErrRateLimited, "rate_limited"},
		{map[string]any{"status": "error", "error": map[string]any{"code": "RATE_LIMITED"}}, errors.New("source search failed"), "rate_limited"},
		{map[string]any{"status": "blocked", "reviews": []any{}}, nil, "blocked"},
		{map[string]any{"listingId": "999", "reviews": []any{"wrong property"}}, nil, "invalid_response"},
	} {
		calls := 0
		sourceHotelDetailsFunc = func(context.Context, string, string, map[string]any) (any, error) {
			calls++
			return tc.page, tc.err
		}
		details := map[string]any{"price": 75}
		ref := models.SourceRef{Source: "openbnb", ID: "123"}
		enrichDetailReviews(context.Background(), ref, details)
		enrichDetailReviews(context.Background(), ref, details)
		if calls != 1 || details["price"] != 75 || details["reviews_status"] != tc.status || details["reviews"] != nil {
			t.Errorf("expected %q, got %+v in %d calls", tc.status, details, calls)
		}
	}
}
