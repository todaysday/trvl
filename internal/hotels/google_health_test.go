package hotels

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/providers"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func TestGoogleHealthHotelBatch(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			writeDiscoveryRPC(t, w, []any{googleRPCExample()})
			return
		}
		_, _ = w.Write(fakeHotelPageWithPrices(hotelWithPrice{"Test", 90}))
	}))
	defer srv.Close()
	client, closeCache := batchexec.NewCachedTestClient(srv.URL)
	defer closeCache()
	ctx := travelmcp.WithGoogleHealth(t.Context())
	opts := discoveryOptions()
	for range 2 {
		res, _, err := searchHotelsCall(ctx, client, "Test", opts)
		if err != nil || len(res.Hotels) != 1 {
			t.Fatalf("hotels: %v %v", res, err)
		}
	}
	log, err := providers.ReadHealthLog(filepath.Join(home, ".trvl"), 0)
	if err != nil || len(log) != 1 || log[0].Provider != "google_hotels" || log[0].Results != 1 || log[0].Status != "partial" {
		t.Fatalf("expected one network search, got %+v %v", log, err)
	}
}
