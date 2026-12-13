package flights

import (
	"net/http"
	"path/filepath"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/providers"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func TestGoogleHealthFlights(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusTooManyRequests} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			srv := makeTestFlightServer(t, status, makeTestFlightBody(t))
			defer srv.Close()
			client, closeCache := batchexec.NewCachedTestClient(srv.URL)
			defer closeCache()
			ctx := travelmcp.WithGoogleHealth(t.Context())
			for range 2 {
				_, err := searchGoogleFlightsWithClient(ctx, client, "HEL", "NRT", "2027-06-15", SearchOptions{Adults: 2, Currency: "USD"})
				if (err == nil) != (status == http.StatusOK) {
					t.Fatalf("unexpected response %v", err)
				}
			}
			log, err := providers.ReadHealthLog(filepath.Join(home, ".trvl"), 0)
			if err != nil || len(log) != 1 || log[0].Provider != "google_flights" || log[0].Operation != "flights" {
				t.Fatalf("cached call or cooldown counted: %+v %v", log, err)
			}
			if status == http.StatusTooManyRequests {
				if log[0].ErrorClass != models.StatusRateLimited || log[0].Status != "error" {
					t.Fatalf("bad quota class: %+v", log)
				}
			} else if log[0].Status != "ok" || log[0].Results != 1 {
				t.Fatalf("missing fare: %+v", log)
			}
		})
	}
}
