package mcp

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestGoogleQuoteParty(t *testing.T) {
	savePrices, saveRooms, saveEntity := getHotelPricesWithOptsFunc, getRoomAvailabilityWithOptsFunc, googleEntityDetails
	t.Cleanup(func() {
		getHotelPricesWithOptsFunc, getRoomAvailabilityWithOptsFunc, googleEntityDetails = savePrices, saveRooms, saveEntity
	})
	var quoted []hotels.HotelPriceOpts
	var searched []hotels.RoomSearchOptions
	checkScope := func(ctx context.Context) {
		if !slices.Equal(sources.From(ctx), []string{"google_hotels"}) {
			t.Fatalf("detail call widened the requested scope to %v", sources.From(ctx))
		}
	}
	getHotelPricesWithOptsFunc = func(ctx context.Context, opts hotels.HotelPriceOpts) (*models.HotelPriceResult, error) {
		checkScope(ctx)
		quoted = append(quoted, opts)
		return &models.HotelPriceResult{Success: true}, nil
	}
	getRoomAvailabilityWithOptsFunc = func(ctx context.Context, opts hotels.RoomSearchOptions) (*hotels.RoomAvailability, error) {
		checkScope(ctx)
		searched = append(searched, opts)
		return &hotels.RoomAvailability{Success: true}, nil
	}
	googleEntityDetails = func(ctx context.Context, key string, opts hotels.HotelPriceOpts) (map[string]any, error) {
		checkScope(ctx)
		quoted = append(quoted, opts)
		return map[string]any{"entity_key": key}, nil
	}
	args := map[string]any{
		"source_ref": map[string]any{"source": "google_hotels", "id": "/g/example", "namespace": "google_hotel_id"},
		"check_in":   "2099-01-15", "check_out": "2099-01-17",
		"adults": 3.0, "children_ages": []any{0.0, 9.0}, "rooms": 1.0,
	}
	ctx := context.Background()
	if _, _, err := handleHotelPrices(ctx, args, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	args["rooms"] = 2
	if _, _, err := handleHotelRooms(ctx, args, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(searched) != 1 || searched[0].Guests != 5 || searched[0].Rooms != 2 || !slices.Equal(searched[0].ChildrenAges, []int{0, 9}) {
		t.Fatalf("room party = %+v", searched)
	}
	args["rooms"] = 1
	args["source_ref"] = map[string]any{"source": "google_hotels", "id": "ChYInb3Dn7D48odRGgovbS8wODBteGw4EAE"}
	if _, _, err := handleHotelPrices(ctx, args, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := handleHotelRooms(ctx, args, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(quoted) != 3 {
		t.Fatalf("got %d partner-price lookups", len(quoted))
	}
	for _, q := range quoted {
		if q.Guests != 3 || !slices.Equal(q.ChildrenAges, []int{0, 9}) {
			t.Fatalf("partner party = %+v", q)
		}
	}

	for _, ref := range []any{args["source_ref"], map[string]any{"source": "google_hotels", "id": "/g/example"}} {
		for _, bad := range []map[string]any{
			{"adults": 0}, {"adults": 1.5}, {"rooms": 0}, {"rooms": 2}, {"children_ages": []any{18}},
			{"children_ages": []any{nil}}, {"children_ages": []any{4.5}}, {"children_ages": "7"},
		} {
			invalid := maps.Clone(args)
			invalid["source_ref"] = ref
			maps.Copy(invalid, bad)
			if _, _, err := handleHotelPrices(ctx, invalid, nil, nil, nil); err == nil {
				t.Errorf("accepted invalid price request %+v", invalid)
			}
			if bad["rooms"] == 2 && ref.(map[string]any)["source"] == "google_hotels" {
				continue
			}
			if _, _, err := handleHotelRooms(ctx, invalid, nil, nil, nil); err == nil {
				t.Errorf("accepted invalid room request %+v", invalid)
			}
		}
	}
	if len(quoted) != 3 || len(searched) != 1 {
		t.Fatalf("invalid party reached provider: quotes=%d searches=%d", len(quoted), len(searched))
	}
}
