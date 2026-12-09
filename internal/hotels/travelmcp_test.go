package hotels

import (
	"context"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/testutil"
)

func TestMCPHotelPollingStartsBeforeGoogleCompletes(t *testing.T) {
	started := make(chan struct{})
	testutil.ConfigureMCPSource(t, "ghotels", map[string]func(map[string]any) any{"search_hotels": func(map[string]any) any {
		close(started)
		return map[string]any{"results": []any{}}
	}})
	previous := fetchHotelPageFullFn
	t.Cleanup(func() { fetchHotelPageFullFn = previous })
	fetchHotelPageFullFn = func(context.Context, *batchexec.Client, string, HotelSearchOptions, int, string) (parseResult, error) {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Error("independent MCP polling waited for Google discovery")
		}
		return parseResult{}, nil
	}
	result, err := SearchHotelsWithClient(context.Background(), batchexec.NewClient(), "Manila", HotelSearchOptions{Sources: []string{"google_hotels", "ghotels"}, CheckIn: "2027-07-11", CheckOut: "2027-07-13", Currency: "USD", CenterLat: 14.6, CenterLon: 121, MaxPages: 1})
	if err != nil || result == nil || !result.Success {
		t.Fatalf("parallel polling: %#v %v", result, err)
	}
}

func TestMCPHotelSelectionSkipsNativeAndKeepsOpaqueReference(t *testing.T) {
	prev := fetchHotelPageFullFn
	t.Cleanup(func() { fetchHotelPageFullFn = prev })
	fetchHotelPageFullFn = func(context.Context, *batchexec.Client, string, HotelSearchOptions, int, string) (parseResult, error) {
		t.Error("unselected Google was called")
		return parseResult{}, nil
	}
	testutil.ConfigureMCPSource(t, "ghotels", map[string]func(map[string]any) any{"search_hotels": func(args map[string]any) any {
		if args["adults"] != float64(2) || args["children"] != float64(1) {
			t.Errorf("occupancy changed: %#v", args)
		}
		return map[string]any{"results": []any{map[string]any{"name": "Hotel Fixture", "entity_key": "/g/opaque_not_native", "latitude": 14.6, "longitude": 121.0, "price": map[string]any{"amount": 100, "currency": "USD", "check_in": "2027-04-01", "check_out": "2027-04-03"}}}}
	}})
	opts := HotelSearchOptions{Sources: []string{"ghotels"}, CheckIn: "2027-04-01", CheckOut: "2027-04-03", Currency: "USD", Guests: 3, ChildrenAges: []int{7}, Rooms: 1, CenterLat: 14.6, CenterLon: 121.0}
	result, err := SearchHotelsWithClient(context.Background(), batchexec.NewClient(), "Manila", opts)
	if err != nil || result == nil || len(result.Hotels) != 1 {
		t.Fatalf("search: %#v %v", result, err)
	}
	hotel := result.Hotels[0]
	if len(hotel.SourceRefs) != 1 || hotel.SourceRefs[0].ID != "/g/opaque_not_native" || NativeHotelID(hotel) != "" || hotel.BookingURL != "" {
		t.Fatalf("source identity was reinterpreted: %#v", hotel)
	}
	if len(result.ProviderStatuses) != 1 || result.ProviderStatuses[0].ID != "ghotels" {
		t.Fatalf("unselected provider statuses: %#v", result.ProviderStatuses)
	}
	opts.Sources = []string{"misspelled"}
	if _, err := SearchHotelsWithClient(context.Background(), batchexec.NewClient(), "Manila", opts); err == nil {
		t.Fatal("unknown source accepted")
	}
}

func TestMCPHotelTaskBudgetDoesNotShortenPollingOrExtendNative(t *testing.T) {
	tasks := []hotelAuxTask{
		{id: "native", name: "native", run: func(ctx context.Context) hotelAuxOutcome {
			<-ctx.Done()
			return hotelAuxOutcome{statuses: []models.ProviderStatus{{ID: "native", Status: models.StatusTimeout}}}
		}},
		{id: "mcp", name: "mcp", timeout: time.Second, run: func(ctx context.Context) hotelAuxOutcome {
			select {
			case <-time.After(30 * time.Millisecond):
				return hotelAuxOutcome{statuses: []models.ProviderStatus{{ID: "mcp", Status: models.StatusPartial, Results: 1}}, results: []models.HotelResult{{Name: "partial"}}}
			case <-ctx.Done():
				return hotelAuxOutcome{}
			}
		}},
	}
	outcomes := collectHotelAuxTasks(context.Background(), 5*time.Millisecond, tasks)
	if len(outcomes[0].statuses) != 1 || outcomes[0].statuses[0].Status != models.StatusTimeout {
		t.Fatalf("native deadline: %#v", outcomes[0])
	}
	if len(outcomes[1].results) != 1 || outcomes[1].statuses[0].Status != models.StatusPartial {
		t.Fatalf("polling prematurely stopped: %#v", outcomes[1])
	}
}

func TestMCPHotelDisabledSelectionIsNotSuccessfulEmpty(t *testing.T) {
	t.Setenv("TRVL_MCP_CONFIG", "")
	opts := HotelSearchOptions{Sources: []string{"ghotels"}, CheckIn: "2027-04-01", CheckOut: "2027-04-03", Currency: "USD", Guests: 2, CenterLat: 14.6, CenterLon: 121.0}
	r, err := SearchHotelsWithClient(context.Background(), batchexec.NewClient(), "Manila", opts)
	if err != nil || r.Success || len(r.ProviderStatuses) != 1 || r.ProviderStatuses[0].Status != models.StatusNotConfigured {
		t.Fatalf("disabled source: %#v %v", r, err)
	}
}

func TestMCPHotelCancellationRetainsAccumulatedPages(t *testing.T) {
	task := hotelAuxTask{id: "pricewin", timeout: 5 * time.Millisecond, run: func(ctx context.Context) hotelAuxOutcome {
		<-ctx.Done()
		time.Sleep(time.Millisecond)
		return hotelAuxOutcome{results: []models.HotelResult{{Name: "already received"}}, statuses: []models.ProviderStatus{{ID: "pricewin", Status: models.StatusPartial, Results: 1, Error: "poll deadline"}}}
	}}
	outcomes := collectHotelAuxTasks(context.Background(), time.Millisecond, []hotelAuxTask{task})
	if len(outcomes[0].results) != 1 || len(outcomes[0].statuses) != 1 || outcomes[0].statuses[0].Status != models.StatusPartial {
		t.Fatalf("deadline discarded pages: %#v", outcomes)
	}
}
