package hotels

import (
	"context"
	"fmt"
	"net/url"
	"testing"

	"golang.org/x/time/rate"
)

func TestDefaultSearchBookingUsesRawOffsetsAndMaxPages(t *testing.T) {
	originalFetch, originalLimiter := bookingSearchPageFn, bookingSearchLimiter
	bookingSearchLimiter = rate.NewLimiter(rate.Inf, 1)
	defer func() {
		bookingSearchPageFn = originalFetch
		bookingSearchLimiter = originalLimiter
	}()

	var offsets []string
	bookingSearchPageFn = func(_ context.Context, rawURL string) (string, error) {
		parsed, err := url.Parse(rawURL)
		if err != nil {
			t.Fatal(err)
		}
		offsets = append(offsets, parsed.Query().Get("offset"))
		return bookingPageFixture(fmt.Sprintf("Hotel %d", len(offsets))), nil
	}

	coverage := &hotelPageCoverage{}
	got, err := defaultSearchBooking(context.Background(), "Berlin", HotelSearchOptions{MaxPages: 2, pageCoverage: coverage})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d hotels, want 2", len(got))
	}
	if fmt.Sprint(offsets) != "[ 25]" {
		t.Fatalf("offsets = %q, want first page then raw offset 25", offsets)
	}
	if coverage.reason != "page_limit" {
		t.Fatalf("coverage reason = %q, want page_limit", coverage.reason)
	}
}

func TestDefaultSearchBookingStopsOnRepeatedPage(t *testing.T) {
	originalFetch, originalLimiter := bookingSearchPageFn, bookingSearchLimiter
	bookingSearchLimiter = rate.NewLimiter(rate.Inf, 1)
	defer func() {
		bookingSearchPageFn = originalFetch
		bookingSearchLimiter = originalLimiter
	}()

	calls := 0
	bookingSearchPageFn = func(context.Context, string) (string, error) {
		calls++
		return bookingPageFixture("Same Hotel"), nil
	}
	coverage := &hotelPageCoverage{}
	got, err := defaultSearchBooking(context.Background(), "Berlin", HotelSearchOptions{MaxPages: 3, pageCoverage: coverage})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(got) != 1 {
		t.Fatalf("calls = %d, hotels = %d; want 2 and 1", calls, len(got))
	}
	if coverage.reason != "page_repeated" {
		t.Fatalf("coverage reason = %q, want page_repeated", coverage.reason)
	}
}

func bookingPageFixture(name string) string {
	return `<script data-capla-store-data="apollo">{"ROOT_QUERY":{"searchQueries":{"search":{"results":[{"basicPropertyData":{"id":"` + name + `","pageName":"` + name + `"},"displayName":{"text":"` + name + `"}}]}}}}</script>`
}
