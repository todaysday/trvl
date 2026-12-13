package batchexec

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestGoogleProductCooldown(t *testing.T) {
	for _, tt := range []struct {
		name, start, same, other string
		scope                    googleScope
	}{
		{"flights", FlightsURL, CalendarGridURL, HotelsURL, googleFlights},
		{"hotels", HotelsURL, "https://www.google.com/travel/hotels/Cebu?q=Cebu", FlightsURL, googleHotels},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					_, _ = w.Write([]byte(wrbCode13))
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()
			dir := t.TempDir()
			c := NewTestClient(srv.URL)
			c.refusalDir = dir
			if status, _, err := c.PostForm(t.Context(), tt.start, "q"); err != nil || status != http.StatusOK {
				t.Fatalf("first call: status %d, err %v", status, err)
			}
			if _, err := os.Stat(c.refusalPath(googleShared)); !os.IsNotExist(err) {
				t.Fatalf("unhinted RPC response set a shared cooldown: %v", err)
			}
			// Both the same client and a fresh process must observe the local
			// estimate. A hotel list request and its detail lookup share it.
			second := NewTestClient(srv.URL)
			second.refusalDir = dir
			for _, cl := range []*Client{c, second} {
				if _, _, err := cl.Get(t.Context(), tt.same); !errors.Is(err, ErrRefused) {
					t.Fatalf("second operation in the same product: %v", err)
				}
				if !cl.GoogleCooldownUntil().IsZero() {
					t.Fatal("product-specific estimate paused all Google products")
				}
				affected, free := cl.GoogleFlightsCooldownUntil(), cl.GoogleHotelsCooldownUntil()
				if tt.scope == googleHotels {
					affected, free = free, affected
				}
				if time.Until(affected) < 14*time.Minute || !free.IsZero() {
					t.Fatalf("incorrect deadlines: affected=%v, other=%v", affected, free)
				}
				if status, _, err := cl.PostForm(t.Context(), tt.other, "x"); err != nil || status != http.StatusOK {
					t.Fatalf("independent product: status %d, err %v", status, err)
				}
			}
			if calls.Load() != 3 {
				t.Fatalf("calls = %d, want 3", calls.Load())
			}
		})
	}
}

func TestGoogleExplicitLimitStaysShared(t *testing.T) {
	envelope, err := os.ReadFile("../flights/testdata/google_flights_error_response.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name         string
		code         int
		header, body string
	}{
		{"HTTP429", 429, "", ""},
		{"HTTP503WithRetryAfter", 503, "45", ""},
		{"retryHeader", 200, "45", wrbCode13},
		{"rateLimitObject", 200, "", string(envelope)},
		{"explicitQuota", 200, "", `[["wrb.fr",null,"{\"error\":{\"code\":429}}",null,null,[13]]]`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				count.Add(1)
				if tt.header != "" {
					w.Header().Set("Retry-After", tt.header)
				}
				w.WriteHeader(tt.code)
				_, _ = w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			a, b := NewTestClient(srv.URL), NewTestClient(srv.URL)
			dir := t.TempDir()
			a.refusalDir, b.refusalDir = dir, dir
			if _, _, err := a.PostForm(t.Context(), FlightsURL, "q"); err != nil {
				t.Fatal(err)
			}
			if _, _, err := b.PostForm(t.Context(), HotelsURL, "q"); !errors.Is(err, ErrRefused) {
				t.Fatalf("explicit limit did not reach Hotels: %v", err)
			}
			if count.Load() != 1 || a.GoogleCooldownUntil().IsZero() || !a.GoogleFlightsCooldownUntil().Equal(b.GoogleHotelsCooldownUntil()) {
				t.Fatalf("calls %d, shared=%v, hotels=%v", count.Load(), a.GoogleCooldownUntil(), b.GoogleHotelsCooldownUntil())
			}
		})
	}
}

func TestGoogleGlobalAndProductDeadlinesCoexist(t *testing.T) {
	c := NewTestClient("http://127.0.0.1:1")
	c.refusalDir = t.TempDir()
	c.armGoogleRefusal(googleFlights, 5*time.Minute)
	c.armGoogleRefusal(googleShared, time.Minute)
	if !c.GoogleFlightsCooldownUntil().After(c.GoogleHotelsCooldownUntil()) {
		t.Fatal("short shared deadline shortened the flight deadline")
	}
	second := NewTestClient("http://127.0.0.1:1")
	second.refusalDir = c.refusalDir
	second.armGoogleRefusal(googleShared, 8*time.Minute)
	if _, _, err := c.Get(t.Context(), ExploreURL); !errors.Is(err, ErrRefused) || !c.GoogleFlightsCooldownUntil().Equal(second.GoogleCooldownUntil()) {
		t.Fatalf("stale local deadline hid a longer shared one: %v", err)
	}
}

func TestGoogleHotelRPCNoFlightReferer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Referer"); got != "" {
			t.Errorf("unexpected hotel Referer %q", got)
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	c := NewTestClient(srv.URL)
	if _, _, err := c.PostForm(t.Context(), HotelsURL, "q"); err != nil {
		t.Fatal(err)
	}
}

func TestHotelPageCacheSharesNoCachePolicy(t *testing.T) {
	c, closeCache := NewCachedTestClient("http://127.0.0.1:1")
	t.Cleanup(closeCache)
	const key = "example"
	c.StoreHotelPage(key, []byte("first"))
	c.SetNoCache(true)
	if _, ok := c.CachedHotelPage(key); ok || c.CacheEnabled() {
		t.Fatal("cache read while disabled")
	}
	c.StoreHotelPage(key, []byte("second"))
	c.SetNoCache(false)
	if data, ok := c.CachedHotelPage(key); !ok || string(data) != "first" {
		t.Fatalf("cached data = %q, %v", data, ok)
	}
	if _, ok := c.getCached(HotelsURL, key); ok {
		t.Fatal("parsed page leaked into raw RPC cache")
	}
}
