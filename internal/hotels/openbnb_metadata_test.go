package hotels

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/testutil"
)

func TestOpenBNBAlternativesUseSearchFiltersWithoutExactHits(t *testing.T) {
	const city = "OpenBNB fixture"
	seedGeoAt(t, city, 38.72, -9.14)
	googleErr := errors.New("Google fixture unavailable")
	previous := fetchHotelPageFullFn
	t.Cleanup(func() { fetchHotelPageFullFn = previous })
	fetchHotelPageFullFn = func(context.Context, *batchexec.Client, string, HotelSearchOptions, int, string) (parseResult, error) {
		return parseResult{}, googleErr
	}
	stay := func(id, name string, lat float64, total int) map[string]any {
		return map[string]any{"id": id, "name": name, "latitude": lat, "longitude": -9.14,
			"availability": map[string]any{"matchType": "partial_stay", "coveredRequestedNights": 2},
			"pricing":      map[string]any{"currency": "USD", "checkin": "2027-03-01", "checkout": "2027-03-03", "stayTotal": total}}
	}
	testutil.ConfigureMCPSource(t, "openbnb", map[string]func(map[string]any) any{
		"airbnb_search": func(map[string]any) any {
			return map[string]any{"searchResults": []any{
				stay("1", "First Flat", 38.72, 180),
				stay("2", "Different Brand", 38.72, 100),
				stay("3", "Distant Flat", 38.95, 100),
				stay("4", "Second Flat Adults Only", 38.72, 140),
				stay("5", "Overpriced Flat", 38.72, 220),
				stay("6", "Outlier Flat", 40.72, 100),
			}}
		},
	})
	for _, test := range []struct {
		name                 string
		google, explicitArea bool
		want                 []string
	}{
		{"only alternatives", false, false, []string{"1", "4"}},
		{"Google failed", true, false, []string{"1", "4"}},
		{"explicit area", false, true, []string{"1", "3", "4", "6"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			opts := HotelSearchOptions{Sources: []string{"openbnb"}, CheckIn: "2027-03-01", CheckOut: "2027-03-08", Currency: "USD",
				Guests: 2, Brand: "flat", MaxDistanceKm: 5, MaxPrice: 100, DiscoverPartialStays: true, Sort: "price"}
			if test.google {
				opts.Sources = append(opts.Sources, "google_hotels")
			}
			if test.explicitArea {
				opts.PlaceID, opts.MaxDistanceKm = "explicit-place", 0
			}
			result, err := SearchHotelsWithClient(context.Background(), batchexec.NewClient(), city, opts)
			if (test.google && !errors.Is(err, googleErr)) || (!test.google && err != nil) || result == nil || result.SearchMetadata == nil || len(result.Hotels) > 0 {
				t.Fatalf("empty exact result with metadata expected: %+v %v", result, err)
			}
			var ids []string
			for _, row := range result.SearchMetadata.Alternatives {
				ids = append(ids, row.HotelID)
				if row.HotelID == "4" && !row.AdultsOnly {
					t.Error("family policy lost the adults-only flag")
				}
			}
			if !slices.Equal(ids, test.want) {
				t.Fatalf("filtered alternatives %v, want %v in provider order", ids, test.want)
			}
		})
	}
}

func TestCloneHotelSearchResultOwnsAlternativeAndCoverage(t *testing.T) {
	covered := 2
	shared := &models.HotelSearchResult{SearchMetadata: &models.HotelSearchMetadata{
		Metadata: map[string]any{"auto_pagination": map[string]any{"pages": []any{map[string]any{"added_results": 3}}}},
		Alternatives: []models.HotelResult{{
			HotelID: "321", Sources: []models.PriceSource{{CoveredRequestedNights: &covered}},
			SourceDetails: []models.HotelSourceDetails{{RelaxedAmenities: []string{"pool"}}},
		}},
	}}
	first := cloneHotelSearchResult(shared).SearchMetadata
	first.Metadata["auto_pagination"].(map[string]any)["pages"].([]any)[0].(map[string]any)["added_results"] = 99
	first.Alternatives[0].HotelID = "changed"
	*first.Alternatives[0].Sources[0].CoveredRequestedNights = 8
	first.Alternatives[0].SourceDetails[0].RelaxedAmenities[0] = "wifi"
	second := cloneHotelSearchResult(shared).SearchMetadata
	if second.Metadata["auto_pagination"].(map[string]any)["pages"].([]any)[0].(map[string]any)["added_results"] != 3 ||
		second.Alternatives[0].HotelID != "321" || *second.Alternatives[0].Sources[0].CoveredRequestedNights != 2 ||
		second.Alternatives[0].SourceDetails[0].RelaxedAmenities[0] != "pool" {
		t.Fatalf("caller modified shared search state: %+v", second)
	}
}
