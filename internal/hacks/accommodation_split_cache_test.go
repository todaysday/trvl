package hacks

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/preferences"
)

func TestDetectAccommodationSplitReusesEachStayWithinOneRun(t *testing.T) {
	in := AccommodationSplitInput{City: "Porto", CheckIn: "2027-07-01", CheckOut: "2027-07-09", Currency: "EUR", Guests: 3, MaxSplits: 3}
	var mu sync.Mutex
	calls := make(map[[2]string]int)
	search := func(ctx context.Context, city, start, end string, guests int, currency string, prefs *preferences.Preferences) *models.HotelResult {
		mu.Lock()
		calls[[2]string{start, end}]++
		mu.Unlock()
		if city != "Porto" || guests != 3 || currency != "EUR" {
			t.Errorf("request changed: %s %d %s", city, guests, currency)
		}
		// A three-night total is not a nightly cost. The cheapest split
		// has three short segments, each offered for 100 EUR.
		total := 100.0
		if start == in.CheckIn && end == in.CheckOut {
			total = 800
		} else if end >= addDays(start, 4) {
			total = 440
		}
		return &models.HotelResult{Name: "Hotel " + start, Price: total, Currency: "EUR", PriceBasis: models.PriceBasisRoomTotal}
	}
	for pass := 1; pass <= 2; pass++ {
		hacks := detectAccommodationSplit(context.Background(), in, search)
		if len(hacks) != 1 || hacks[0].Savings != 470 {
			t.Fatalf("pass %d: %+v", pass, hacks)
		}
		// Baseline + 5 prefixes + 5 suffixes + 6 inner segments.
		if len(calls) != 17 {
			t.Fatalf("distinct stays %d: %+v", len(calls), calls)
		}
		for key, n := range calls {
			if n != pass {
				t.Fatalf("%v requests %d, want %d", key, n, pass)
			}
		}
	}
}

func TestSplitHotelCacheCoalescesConcurrentMiss(t *testing.T) {
	var calls atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	search := cachedSplitHotelSearch(func(ctx context.Context, city, start, end string, guests int, currency string, prefs *preferences.Preferences) *models.HotelResult {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-release
		return nil
	})
	lookup := func() { _ = search(context.Background(), "Porto", "2027-01-01", "2027-01-04", 2, "EUR", nil) }
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(lookup)
	}
	<-started
	close(release)
	wg.Wait()
	lookup()
	if calls.Load() != 1 {
		t.Fatalf("duplicate segment search: %d", calls.Load())
	}
}
