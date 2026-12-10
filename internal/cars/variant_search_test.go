package cars

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestProviderNormalizationDoesNotRepeatQueries(t *testing.T) {
	if got := normalizedProviders([]string{"SKYSCANNER,other", " Skyscanner ", "OTHER"}); !slices.Equal(got, []string{"skyscanner", "other"}) {
		t.Fatal(got)
	}
}

func TestCarSourceSelectionBeforeRequests(t *testing.T) {
	t.Setenv(skyscannerAPIKeyEnv, " ")
	if HasSkyscannerKey() {
		t.Fatal("blank configuration reported as configured")
	}
	t.Setenv(skyscannerAPIKeyEnv, "fixture")
	var creates, polls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/search/create":
			creates.Add(1)
			_, _ = w.Write([]byte(`{"sessionToken":"fixture"}`))
		case "/search/poll/fixture":
			polls.Add(1)
			_, _ = w.Write([]byte(`{"status":"complete","offers":[]}`))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	defer setSkyscannerBaseURLForTest(server.URL)()
	if !HasSkyscannerKey() || !slices.Equal(MarketedProviderNames(), sources.Valid(sources.Cars)) {
		t.Fatal("local catalog mismatch")
	}
	ctx := context.Background()
	hotelOnly, err := sources.With(ctx, []string{"booking"})
	if err != nil {
		t.Fatal(err)
	}
	base := SearchOptions{PickupLocation: "HEL", PickupDate: futureCarDate(20), DropoffDate: futureCarDate(23)}
	for _, tc := range []struct {
		ctx                  context.Context
		selection, providers []string
		fail                 bool
	}{
		{hotelOnly, nil, nil, false},
		{hotelOnly, []string{"all"}, nil, false},
		{hotelOnly, nil, []string{"skyscanner"}, true},
		{hotelOnly, []string{"skyscanner"}, nil, true},
		{ctx, []string{"db"}, nil, true},
		{ctx, []string{"skyscanner"}, []string{"skyscanner,other"}, true},
	} {
		opts := base
		opts.Sources, opts.Providers = tc.selection, tc.providers
		result, err := Search(tc.ctx, opts)
		if (err != nil) != tc.fail || !tc.fail && len(result.ProviderStatuses) != 0 {
			t.Fatalf("bad scope %v+%v, result=%v err=%v", tc.selection, tc.providers, result, err)
		}
	}
	if creates.Load() != 0 || polls.Load() != 0 {
		t.Fatalf("excluded selection performed I/O: %d creates, %d polls", creates.Load(), polls.Load())
	}
	base.Sources = []string{"Skyscanner", "trvl.skyscanner"}
	base.Providers = []string{"SKYSCANNER, skyscanner"}
	result, err := Search(ctx, base)
	if err != nil || len(result.ProviderStatuses) != 1 || creates.Load() != 1 || polls.Load() != 1 {
		t.Fatalf("expected one search, got %d creates, %d polls, %v", creates.Load(), polls.Load(), err)
	}
}
