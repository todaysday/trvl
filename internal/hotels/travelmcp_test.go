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
	testutil.ConfigureMCPSource(t, "openbnb", map[string]func(map[string]any) any{"airbnb_search": func(map[string]any) any {
		close(started)
		return map[string]any{"listings": []any{}}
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
	result, err := SearchHotelsWithClient(context.Background(), batchexec.NewClient(), "Manila", HotelSearchOptions{Sources: []string{"google_hotels", "openbnb"}, CheckIn: "2027-07-11", CheckOut: "2027-07-13", Currency: "USD", CenterLat: 14.6, CenterLon: 121, MaxPages: 1})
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
	// An opaque entity key must never be passed to the native room page.
	h := models.HotelResult{HotelID: "/g/opaque_not_native", SourceRefs: []models.SourceRef{{Source: "google_hotels", Namespace: GoogleEntityNamespace, ID: "/g/opaque_not_native"}}}
	if NativeHotelID(h) != "" {
		t.Fatal("entity key sent as a Google place ID")
	}
	opts := HotelSearchOptions{}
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
	opts := HotelSearchOptions{Sources: []string{"openbnb"}, CheckIn: "2027-04-01", CheckOut: "2027-04-03", Currency: "USD", Guests: 2, CenterLat: 14.6, CenterLon: 121.0}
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
