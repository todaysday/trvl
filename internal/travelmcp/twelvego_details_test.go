package travelmcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
)

func TestTwelveGoExactRecheckKeepsOneOriginalQuery(t *testing.T) {
	q := url.Values{"fromId": {"1p"}, "toId": {"2p"}, "people": {"2"}, "date": {"2027-01-01"}}
	o := twelveGoOption{Key: "a/+&%", Price: twelveGoMoney{Currency: "PHP", Value: 750}, Bookable: true, Departure: "2027-01-01 19:30:00", Arrival: "2027-01-02 07:00:00", Seats: ptr(4)}
	o.Class.Name = "CABIN FOR 2"
	b := o
	b.Class.Name = "Deck"
	b.Key = "deck"
	trip := twelveGoTrip{ID: "id", Modes: []string{"ferry"}, Options: []twelveGoOption{o, b}}
	req := GroundRequest{From: "A", To: "B", Adults: 2, Date: q.Get("date")}
	rows := mapTwelveGoWithQuery([]twelveGoTrip{trip}, req, "https://12go.asia/en/travel/a/b", q)
	if len(rows) != 1 || len(rows[0].SourceRefs) != 2 || !TwelveGoDetailSupported(rows[0].SourceRefs[0]) {
		t.Fatalf("missing refs %+v", rows)
	}
	var calls atomic.Int32
	trip.Options[0].Price.Value = 830
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != twelveGoSearchPath || r.URL.RawQuery != q.Encode() {
			t.Errorf("drifted query %q", r.URL)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"trips": []twelveGoTrip{trip}})
	}))
	defer srv.Close()
	ctx := WithTwelveGoRechecks(context.Background())
	c := twelveGoClient{base: srv.URL, http: srv.Client()}
	ref := rows[0].SourceRefs[0]
	got, err := c.recheck(ctx, ref)
	if err != nil || got["price"] != float64(830) || got["price_basis"] != "unverified" || got["party_available"] != true || got["class"] != "CABIN FOR 2" || got["cabin"] != nil || got["fare_checked"] != true || got["ticket_conditions_checked"] != false {
		t.Fatalf("bad recheck: %+v %v", got, err)
	}
	if _, err = c.recheck(ctx, rows[0].SourceRefs[1]); err != nil {
		t.Fatal(err)
	}
	for _, change := range []struct{ from, to string }{{"a%2F", "unknown"}, {"19%3A30", "19%3A45"}, {"CABIN", "DECK"}, {"12go.asia", "example.org"}, {"people=2", "people=2&people=3"}} {
		altered := ref
		altered.URL = strings.Replace(ref.URL, change.from, change.to, 1)
		if _, err := c.recheck(ctx, altered); err == nil {
			t.Errorf("accepted altered query: %+v", change)
		}
	}
	wrong := ref
	wrong.ID = "other-trip"
	if _, err = c.recheck(ctx, wrong); err == nil || calls.Load() != 1 {
		t.Fatalf("wrong trip or repeated requests: %d %v", calls.Load(), err)
	}
	if _, err = c.recheck(WithTwelveGoRechecks(context.Background()), ref); err != nil || calls.Load() != 2 {
		t.Fatal("reused old response between calls")
	}
}
