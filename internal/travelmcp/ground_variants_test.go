package travelmcp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestGroundModesAndTwelveGoOptions(t *testing.T) {
	t1 := twelveGoTrip{ID: "trip", Modes: []string{"avia", "avia"}, Options: []twelveGoOption{{Key: "A", Price: twelveGoMoney{Currency: "THB", Value: 25}, Bookable: true, Departure: "2027-05-01 08:00:00", Arrival: "2027-05-01 09:00:00"}}}
	req := GroundRequest{From: "A", To: "B", Date: "2027-05-01", Adults: 2}
	for _, modes := range [][]string{{"avia", "avia"}, {"FLIGHT", "Airplane"}, {"plane", ""}, {"mixed"}, {"avia", "unknown"}, nil} {
		t1.Modes = modes
		if rows := mapTwelveGo([]twelveGoTrip{t1}, req, ""); len(rows) != 0 {
			t.Errorf("unexpected ground match for %v", modes)
		}
	}
	t1.Modes = []string{"avia", "ferry"}
	extra := t1.Options[0]
	extra.Key = "B"
	extra.Class.Name = "cabin"
	t1.Options = append(t1.Options, extra)
	extra.Departure = "2027-05-01 08:30:00"
	t1.Options = append(t1.Options, extra)
	rows := mapTwelveGo([]twelveGoTrip{t1}, req, "")
	if len(rows) != 2 || len(rows[0].Sources) != 2 || rows[0].Sources[1].RateID != "B" || rows[0].Type != "mixed" || !rows[0].TransfersUnknown || len(rows[0].Legs) != 2 || rows[0].Legs[0].Type != "flight" || rows[0].Legs[1].Type != "ferry" {
		t.Fatalf("lost options %+v", rows)
	}
	resolved := models.ResolveGroundSources(rows)
	if resolved[0].Price != 0 || resolved[0].Sources[0].Price != 25 {
		t.Fatalf("unverified unit was ranked: %+v", resolved)
	}
	if got := groundMode(modes(map[string]any{"transport": []any{"carpool", "carsharing"}})); got != "carpool" {
		t.Errorf("unexpected Virail type %q", got)
	}
	if got := groundMode(modes(map[string]any{"transport": []any{"avia", "flight"}})); got != "" {
		t.Errorf("Virail flight in ground %q", got)
	}
}

func TestTwelveGoLocationMemoPerRequest(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `[{"id":"1p","name_en":"Bangkok","slug":"bangkok"}]`)
	}))
	defer srv.Close()
	c := twelveGoClient{base: srv.URL, http: srv.Client()}
	for i := 1; i <= 2; i++ {
		ctx := WithTwelveGoLocations(context.Background())
		var wg sync.WaitGroup
		for _, name := range []string{"Bangkok", "bangkok", " Bangkok "} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if p, err := c.place(ctx, name); err != nil || p.ID != "1p" {
					t.Errorf("lookup %v %v", p, err)
				}
			}()
		}
		wg.Wait()
		if int(calls.Load()) != i {
			t.Fatalf("after %d requests got %d queries", i, calls.Load())
		}
	}
}
