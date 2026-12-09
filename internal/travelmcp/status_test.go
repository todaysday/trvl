package travelmcp

import (
	"context"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestTravelMCPUnsupportedMultiroomReportsCapabilityWithoutConnecting(t *testing.T) {
	t.Setenv("TRVL_MCP_CONFIG", "")
	for _, source := range []string{"openbnb", "ghotels"} {
		rows, status := SearchHotels(context.Background(), source, HotelRequest{Rooms: 2})
		if len(rows) != 0 || status.Status != models.StatusSkipped || status.Reason != models.ReasonUnsupported {
			t.Errorf("unsupported options became a searched empty market or configuration error: %#v", status)
		}
	}
}
