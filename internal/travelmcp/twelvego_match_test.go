package travelmcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// A reduced tripsV2 fixture. The fare key can recur on a different sailing
// and the enclosing trip ID can change without a change to the departure.
func ferryFixture(t *testing.T) twelveGoTrip {
	t.Helper()
	var trip twelveGoTrip
	err := json.Unmarshal([]byte(`{
		"id":"group-A","vehclasses":["ferry"],"from":{"id":67617},"to":{"id":11488},
		"operators":[{"id":7472,"name":"Starlite Ferries"}],
		"travel_options":[{"trip_key":"cabin","is_multi_pax":false,"is_bookable":true,
			"class":{"id":3527,"name":"Cabin for 2"},"price":{"value":4292,"fxcode":"PHP"},
			"dep_time":"2026-12-23 07:30:00","arr_time":"2026-12-23 17:30:00","available_seats":2}]
	}`), &trip)
	if err != nil {
		t.Fatal(err)
	}
	return trip
}

func ferryReference(t *testing.T, trip twelveGoTrip) models.SourceRef {
	t.Helper()
	req := GroundRequest{From: "Batangas", To: "Caticlan", Date: "2026-12-23", Adults: 2}
	q := url.Values{"fromId": {"709p"}, "toId": {"740p"}, "date": {req.Date}, "people": {"2"}}
	rows := models.ResolveGroundSources(mapTwelveGoWithQuery([]twelveGoTrip{trip}, req, "", q))
	if len(rows) != 1 || len(rows[0].Sources) != 1 || len(rows[0].SourceRefs) != 1 {
		t.Fatalf("missing cabin offer: %+v", rows)
	}
	s := rows[0].Sources[0]
	if rows[0].Price != 4292 || s.PriceBasis != "per_person" || s.Cabin != "" || s.Passengers == nil || *s.Passengers != 2 {
		t.Fatalf("wrong unit or private occupancy inferred: %+v", s)
	}
	return rows[0].SourceRefs[0]
}

func TestTwelveGoRegroupedFare(t *testing.T) {
	ref := ferryReference(t, ferryFixture(t))
	fresh, evening := ferryFixture(t), ferryFixture(t)
	fresh.ID = "group-B"
	fresh.Options[0].Departure = "2026-12-23 07:30"
	fresh.Options[0].Class.Name = "CABIN  for 2"
	fresh.Options[0].Price.Value = 4293.25
	evening.ID = "group-C"
	evening.Options[0].Departure = "2026-12-23 19:30:00"
	evening.Options[0].Arrival = "2026-12-24 05:30:00"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "date=2026-12-23&fromId=709p&people=2&toId=740p" {
			t.Errorf("changed the dated query: %s", r.URL)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"trips": []twelveGoTrip{evening, fresh}})
	}))
	defer srv.Close()
	got, err := (twelveGoClient{base: srv.URL, http: srv.Client()}).recheck(context.Background(), ref)
	if err != nil || got["original_trip_id"] != ref.ID || got["trip_id"] != fresh.ID || got["party_fare"] != 8586.50 ||
		got["price_basis"] != "per_person" || got["currency"] != "PHP" || got["final_price_verified"] != false ||
		got["party_available"] != true || got["cabin"] != nil || got["match_method"] == nil {
		t.Fatalf("regrouped quote: %+v, %v", got, err)
	}
}

func TestTwelveGoRecheckGuards(t *testing.T) {
	ref := ferryReference(t, ferryFixture(t))
	_, key, ok := twelveGoDetailQuery(ref)
	if !ok || key.Get("route") == "" {
		t.Fatal("missing stable route identity")
	}
	for name, mutate := range map[string]func(*twelveGoTrip){
		"from":             func(s *twelveGoTrip) { s.From.ID++ },
		"to":               func(s *twelveGoTrip) { s.To.ID++ },
		"operator":         func(s *twelveGoTrip) { s.Operators[0].ID++ },
		"missing operator": func(s *twelveGoTrip) { s.Operators = nil },
		"class":            func(s *twelveGoTrip) { s.Options[0].Class.ID++ },
		"label":            func(s *twelveGoTrip) { s.Options[0].Class.Name = "Shared cabin" },
		"other key":        func(s *twelveGoTrip) { s.Options[0].Key = "other" },
		"evening":          func(s *twelveGoTrip) { s.Options[0].Departure = "2026-12-23 19:30:00" },
		"arrival":          func(s *twelveGoTrip) { s.Options[0].Arrival = "2026-12-23 17:30:01" },
		"mode":             func(s *twelveGoTrip) { s.Modes = []string{"bus"} },
		"multiple legs":    func(s *twelveGoTrip) { s.Modes = append(s.Modes, "ferry") },
		"no id":            func(s *twelveGoTrip) { s.ID = "" },
	} {
		t.Run(name, func(t *testing.T) {
			fresh := ferryFixture(t)
			fresh.ID = "group-B"
			mutate(&fresh)
			if _, _, err := matchTwelveGoFare([]twelveGoTrip{fresh}, ref.ID, key); err == nil {
				t.Fatal("substituted a different offer")
			}
		})
	}
	fresh, original := ferryFixture(t), ferryFixture(t)
	fresh.ID = "group-B"
	original.Options[0].Key = "other"
	for _, trips := range [][]twelveGoTrip{{fresh, fresh}, {original, fresh}} {
		if _, _, err := matchTwelveGoFare(trips, ref.ID, key); err == nil {
			t.Fatal("ambiguous or replaced original offer")
		}
	}
	for _, suffix := range []string{"&route=invalid", "&extra=bad"} {
		changed := ref
		changed.URL += suffix
		if TwelveGoDetailSupported(changed) {
			t.Fatal("unexpected metadata accepted")
		}
	}
	bad := ref
	bad.URL = strings.Replace(ref.URL, "route=ferry.", "route=bad.", 1)
	if TwelveGoDetailSupported(bad) {
		t.Fatal("invalid route identity accepted")
	}
}

func TestTwelveGoUnitEvidence(t *testing.T) {
	for _, tc := range []struct {
		mode, label string
		multi       *bool
		want        string
	}{
		{"ferry", "Tourist Class", ptr(false), "per_person"},
		{"bus", "Roro Bus", ptr(false), "per_person"},
		{"train", "Second Class", ptr(false), "per_person"},
		{"ferry", "Cabin for 2", nil, "unverified"},
		{"ferry", "Cabin for 2", ptr(true), "unverified"},
		{"charter", "VIP", ptr(false), "unverified"},
		{"taxi", "Sedan", ptr(true), "unverified"},
		{"ferry", "Private Cabin For 2 (per cabin)", ptr(true), "per_cabin"},
		{"ferry", "Family (per group)", ptr(true), "group_total"},
	} {
		trip := ferryFixture(t)
		trip.Modes = []string{tc.mode}
		o := trip.Options[0]
		o.Class.Name = tc.label
		o.MultiPax = tc.multi
		unit, _, _ := twelveGoFareTerms(trip, o)
		if unit != tc.want {
			t.Errorf("%s %s got %s want %s", tc.mode, tc.label, unit, tc.want)
		}
	}
}
