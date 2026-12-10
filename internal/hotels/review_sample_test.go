package hotels

import (
	"context"
	"errors"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestPropertyPageReviews(t *testing.T) {
	comment := []any{nil, "Alice", 5.0, "Plenty of natural light and a friendly receptionist.", "1 week ago"}
	room := []any{nil, "Superior", 2.0, "Deluxe room with breakfast and a view of the sea."}
	page := buildFakeDetailPage([]any{comment, comment, room,
		[]any{nil, "Bob", 4.0, "The pillows were much too soft for my liking.", "2 weeks ago"}})
	out := map[string]any{"name": "Grand"}
	propertyPageReviews(out, page, "/g/hotel")
	rows, _ := out["reviews"].([]models.HotelReview)
	if len(rows) != 2 || rows[0].Author != "Alice" || rows[1].Author != "Bob" || out["reviews_status"] != "sample" || out["name"] != "Grand" {
		t.Fatalf("missing or duplicated guest reviews: %+v", out)
	}
	for _, page := range []string{"", buildFakeDetailPage([]any{room, room})} {
		out := map[string]any{}
		propertyPageReviews(out, page, "/g/hotel")
		if len(out) != 0 {
			t.Errorf("treated property fields as reviews: %+v", out)
		}
	}
}

func TestGoogleReviewSampleRespectsSourceAndQuota(t *testing.T) {
	ctx, _ := sources.With(context.Background(), []string{"pricewin"})
	if _, err := GoogleReviewSample(ctx, "/g/hotel"); err == nil {
		t.Fatal("Google reviews outside selected source")
	}
	ctx = WithHotelSearchCache(context.Background())
	rememberGoogleListRefusal(ctx, models.ErrRateLimited)
	if _, err := GoogleReviewSample(ctx, "/g/hotel"); !errors.Is(err, models.ErrRateLimited) {
		t.Fatalf("did not respect earlier refusal: %v", err)
	}
}
