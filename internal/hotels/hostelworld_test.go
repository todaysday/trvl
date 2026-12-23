package hotels

import (
	"math"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestHostelworldCitySelection(t *testing.T) {
	hits := []hostelworldCity{{1, "property", "Berlin", ""}, {26, "city", "Berlin, Germany", "Berlin, Germany"}, {11283, "city", "Berlin, New Hampshire, USA", "Berlin, New Hampshire, USA"}}
	for input, want := range map[string]string{"Berlin": "26", "Berlin, DE": "26", "Berlin, USA": "11283", "Berlin, France": "", "Ber": ""} {
		if got := hostelworldCityID(input, hits); got != want {
			t.Errorf("%s: %s want %s", input, got, want)
		}
	}
}

func TestHostelworldPartyInventory(t *testing.T) {
	opts := HotelSearchOptions{Guests: 2, Rooms: 1, CheckIn: "2027-03-10", CheckOut: "2027-03-15", Currency: "USD", SeparateUnverified: true, MinPrice: 55, MaxPrice: 60}
	p := hostelworldProperty{ID: 92198, Name: "Generator Paris", LowestAverageDormPricePerNight: &hostelworldPrice{Value: "29.94", Currency: "USD"}, LowestAveragePrivatePricePerNight: &hostelworldPrice{Value: "124.58", Currency: "USD"}}
	for _, mode := range []string{"", "both", "beds", "rooms"} {
		opts.HostelworldInventory = mode
		rows := models.MergeHotelResults(hostelworldRows([]hostelworldProperty{p}, "Paris", opts))
		prepareSearchHotelStayPrices(rows, opts)
		models.FinalizeHotelPriceTrust(rows, opts.Currency, time.Now(), nil)
		want := 2
		if mode == "beds" || mode == "rooms" {
			want = 1
		}
		if len(rows) != want {
			t.Fatalf("%s: got %d", mode, len(rows))
		}
		for _, h := range rows {
			if mode != "" && mode != "both" && h.HostelworldInventory != mode {
				t.Fatalf("requested %s, got %s", mode, h.HostelworldInventory)
			}
			nightly := map[string]float64{"beds": 59.88, "rooms": 124.58}[h.HostelworldInventory]
			if nightly == 0 || h.NightlyPrice != nightly || math.Abs(h.TotalPrice-5*nightly) > 1e-8 {
				t.Fatalf("%s: nightly %v, total %v", h.HostelworldInventory, h.NightlyPrice, h.TotalPrice)
			}
			if h.BookingURL == "" || NativeHotelID(h) != "" {
				t.Fatalf("expected a Hostelworld link and no native ID for %s", h.HostelworldInventory)
			}
		}
		var unknown []models.HotelResult
		matched, _, _ := partitionBudget(t.Context(), rows, opts, &unknown)
		if len(unknown) != 0 || mode == "rooms" && len(matched) != 0 || mode != "rooms" && (len(matched) != 1 || matched[0].HostelworldInventory != "beds") {
			t.Fatalf("%s: matches %d unknown %d", mode, len(matched), len(unknown))
		}
	}
}
