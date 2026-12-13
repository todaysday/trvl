package flights

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/testutil"
)

func TestGoogleQuotaScopeAndLiveFallback(t *testing.T) {
	t.Setenv("TRVL_PREFETCH", "0")
	var google, pricewin atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		google.Add(1)
		w.Header().Set("Retry-After", "132")
		_, _ = w.Write([]byte(`[["wrb.fr",null,null,null,null,[13]]]`))
	}))
	defer server.Close()
	client := batchexec.NewTestClient(server.URL)
	departure := time.Now().UTC().AddDate(0, 0, 40)
	date := departure.Format(time.DateOnly)
	testutil.ConfigureMCPSource(t, "pricewin", map[string]func(map[string]any) any{"search_flights_live": func(args map[string]any) any {
		pricewin.Add(1)
		return map[string]any{"status": "completed", "outboundFlights": []any{map[string]any{
			"flightNumber": "PR2841", "agent": "Agoda", "price": 68, "currency": "USD", "duration": 80,
			"departure": map[string]any{"airport": "MNL", "time": "02:25", "date": date},
			"arrival":   map[string]any{"airport": "CEB", "time": "03:45", "date": date},
		}}}
	}})
	start := time.Now()
	opts := SearchOptions{Adults: 2, Currency: "USD", Sources: []string{"google_flights"}, NoHacks: true}
	solo, err := SearchFlightsWithClient(context.Background(), client, "MNL", "CEB", date, opts)
	if !errors.Is(err, models.ErrRateLimited) || solo == nil || solo.Success || solo.Completeness.State != models.CompletenessBlocked || pricewin.Load() != 0 {
		t.Fatalf("Google-only request did not preserve source scope: %+v, %v", solo, err)
	}
	st := solo.ProviderStatuses[0]
	if st.FixHintCode != "GOOGLE_COOLDOWN" || !strings.Contains(st.Error, "code 13") {
		t.Fatalf("no actionable cooldown: %+v", st)
	}
	retry, err := time.Parse(time.RFC3339, strings.TrimPrefix(st.FixHint, "Retry Google Flights after "))
	if err != nil || retry.Before(start.Add(132*time.Second)) || retry.After(time.Now().Add(133*time.Second)) {
		t.Fatalf("lost Retry-After: %+v, %v", st, err)
	}
	opts.ReturnDate = departure.AddDate(0, 0, 4).Format(time.DateOnly)
	rt, err := SearchFlightsWithClient(context.Background(), client, "MNL", "CEB", date, opts)
	if !errors.Is(err, models.ErrRateLimited) || rt == nil || rt.Success || strings.Contains(rt.Error, "60s") || rt.ProviderStatuses[0].FixHint != st.FixHint {
		t.Fatalf("inconsistent round trip cooldown: %+v, %v", rt, err)
	}
	opts.ReturnDate = ""
	opts.Sources = append(opts.Sources, "pricewin")
	mixed, err := SearchFlightsWithClient(context.Background(), client, "MNL", "CEB", date, opts)
	if err != nil || mixed == nil || !mixed.Success || mixed.Count != 1 || mixed.Completeness.State != models.CompletenessPartial {
		t.Fatalf("Google failure swallowed PriceWin result: %+v, %v", mixed, err)
	}
	if mixed.Flights[0].Provider != "pricewin" || mixed.Flights[0].Price != 34 || mixed.ProviderStatuses[0].FixHint != st.FixHint || google.Load() != 1 || pricewin.Load() != 1 {
		t.Fatalf("unexpected quote or extra requests: %+v, google=%d pricewin=%d", mixed, google.Load(), pricewin.Load())
	}
}

func TestSearchGoogleFlights_Code13OneUpstreamCall(t *testing.T) {
	const body = ")]}'\n\n[[\"wrb.fr\",null,null,null,null,[13]],[\"di\",34]]"
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	}))
	defer ts.Close()

	client := batchexec.NewTestClient(ts.URL)
	opts := SearchOptions{Adults: 1, Currency: "EUR"}
	_, err := searchGoogleFlightsWithClient(context.Background(), client, "AMS", "HEL", "2026-10-09", opts)
	if !errors.Is(err, models.ErrRateLimited) {
		t.Fatalf("first err = %v, want rate limited", err)
	}
	if !strings.Contains(err.Error(), "RPC code 13") || strings.Contains(err.Error(), "quota refusal") {
		t.Fatalf("first err = %q, want the wrb code", err)
	}

	_, err = searchGoogleFlightsWithClient(context.Background(), client, "AMS", "HEL", "2026-10-10", opts)
	if !errors.Is(err, models.ErrRateLimited) || !strings.Contains(err.Error(), "cooling down") {
		t.Fatalf("second err = %v, want cooling down", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", hits.Load())
	}
}

func TestSearchGoogleFlights_RateLimitEnvelopeArmsCooldown(t *testing.T) {
	body, err := os.ReadFile("testdata/google_flights_error_response.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}))
	defer ts.Close()

	client := batchexec.NewTestClient(ts.URL)
	opts := SearchOptions{Adults: 1, Currency: "EUR"}
	_, err = searchGoogleFlightsWithClient(context.Background(), client, "AMS", "HEL", "2026-10-09", opts)
	if !errors.Is(err, models.ErrRateLimited) {
		t.Fatalf("first err = %v", err)
	}
	if !strings.Contains(err.Error(), "quota refusal") {
		t.Fatalf("envelope err = %q, want it named a quota refusal", err)
	}
	if got := models.ClassifyProviderReason(err.Error()); got != models.ReasonRateLimited {
		t.Fatalf("envelope err reason = %q, want rate_limited", got)
	}
	_, err = searchGoogleFlightsWithClient(context.Background(), client, "HEL", "AMS", "2026-10-16", opts)
	if !strings.Contains(err.Error(), "cooling down") {
		t.Fatalf("second err = %v, want cooling down", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("upstream calls = %d, want 1", hits.Load())
	}
}

func TestGoogleDeclinedWithoutCooldown(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`[["wrb.fr",null,null,null,null,[9]]]`))
	}))
	defer srv.Close()
	client := batchexec.NewTestClient(srv.URL)
	opts := SearchOptions{Adults: 2, Currency: "USD", Sources: []string{"google_flights"}, NoHacks: true}
	date := time.Now().UTC().AddDate(0, 0, 41).Format(time.DateOnly)
	got, err := SearchFlightsWithClient(context.Background(), client, "MNL", "CEB", date, opts)
	if !errors.Is(err, batchexec.ErrDeclined) || errors.Is(err, models.ErrRateLimited) || got == nil || got.Success || len(got.ProviderStatuses) == 0 {
		t.Fatalf("wrong refusal %#v, %v", got, err)
	}
	st := got.ProviderStatuses[0]
	if st.Status != models.StatusFailed || st.FixHintCode != "GOOGLE_DECLINED" || !strings.Contains(st.Error, "code 9") || !client.GoogleCooldownUntil().IsZero() || hits.Load() != 1 {
		t.Fatalf("incorrect refusal, status %+v calls %d", st, hits.Load())
	}
	choices := GoogleSearchAlternatives(got.ProviderStatuses, opts)
	if len(choices) == 0 || choices[0] != "kiwi" {
		t.Fatalf("missing alternate request: %v", choices)
	}
	opts.Sources = append(opts.Sources, "kiwi")
	if len(GoogleSearchAlternatives(got.ProviderStatuses, opts)) > 0 {
		t.Fatal("repeated a mixed search")
	}
}
