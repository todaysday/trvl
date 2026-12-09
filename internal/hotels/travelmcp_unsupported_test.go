package hotels

import (
	"context"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestMCPHotelUnsupportedSelectionIsBlockedWithoutFallback(t *testing.T) {
	t.Setenv("TRVL_MCP_CONFIG", "")
	previous := fetchHotelPageFullFn
	t.Cleanup(func() { fetchHotelPageFullFn = previous })
	fetchHotelPageFullFn = func(context.Context, *batchexec.Client, string, HotelSearchOptions, int, string) (parseResult, error) {
		t.Error("unsupported selected sources widened to native Google")
		return parseResult{}, nil
	}
	opts := HotelSearchOptions{Sources: []string{"openbnb", "ghotels"}, Rooms: 2, Guests: 2,
		CheckIn: "2030-04-01", CheckOut: "2030-04-03", Currency: "USD", CenterLat: 14.6, CenterLon: 121}
	got, err := SearchHotelsWithClient(context.Background(), batchexec.NewClient(), "Manila", opts)
	if err != nil || got == nil || got.Success || got.Completeness.State != models.CompletenessBlocked || got.Completeness.MayClaimExhaustive() {
		t.Fatalf("unsupported selection became a complete empty search: %#v %v", got, err)
	}
	if len(got.ProviderStatuses) != 2 {
		t.Fatalf("lost selected-source explanations: %#v", got.ProviderStatuses)
	}
	for _, status := range got.ProviderStatuses {
		if status.Status != models.StatusSkipped || status.Reason != models.ReasonUnsupported {
			t.Errorf("capability limitation misclassified: %#v", status)
		}
	}
}
