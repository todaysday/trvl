package providers

import (
	"testing"
	"time"
)

func TestProviderTimeoutBreakdownPreservesHistory(t *testing.T) {
	dir := t.TempDir()
	writeHealthLog(t, dir, []HealthEntry{
		{Provider: "pricewin", Status: "ok", Results: 5},
		{Provider: "pricewin", Status: "partial", Results: 53, ErrorClass: "timeout"},
		{Provider: "pricewin", Status: "partial", Results: 10, Error: "pagination limit reached"},
		{Provider: "pricewin", Status: "timeout", Error: "deadline exceeded"},
		{Provider: "pricewin", Status: "error", ErrorClass: "partial", Results: 20, Error: "poll: context deadline exceeded"},
		{Provider: "pricewin", Status: "partial", Results: 12},
		{Provider: "pricewin", Status: "error", ErrorClass: "TLS_TIMEOUT", Error: "connection refused"},
		{Provider: "pricewin", Status: "partial", ErrorClass: "timeout"},
		{Provider: "google_hotels", Status: "timeout", Results: 7},
		{Provider: "google_hotels", Status: "partial", Results: 1, Error: "MCP tool poll_search_results failed: provider timeout"},
		{Provider: "google_hotels", Status: "partial", Results: 12, ErrorClass: "page_limit", Error: "context deadline exceeded"},
	})
	summary, err := ReadHealthSummary(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := summary["pricewin"]
	if p.TotalCalls != 8 || p.TimeoutCount != 1 || p.PartialCount != 5 || p.ErrorCount != 1 || p.SuccessCount != 1 ||
		p.UsableRate != 5.0/8 || p.SuccessRate != 1.0/8 || p.TotalResults != 100 || p.LastError != "connection refused" {
		t.Fatalf("legacy outcomes changed: %+v", p)
	}
	if p.TimeoutWithResultsCount != 2 || p.TimeoutWithoutResultsCount != 2 {
		t.Fatalf("wrong timeout breakdown: %+v", p)
	}
	if h := summary["google_hotels"]; h.TimeoutCount != 1 || h.TimeoutWithResultsCount != 2 || h.TimeoutWithoutResultsCount != 0 {
		t.Fatalf("wrong historical timeout breakdown: %+v", h)
	}
	rows := BuildStatusReport(nil, dir, time.Now())
	if len(rows) != 2 || rows[1].Provider != "pricewin" || rows[1].TimeoutWithResultsCount != 2 || rows[1].TimeoutWithoutResultsCount != 2 {
		t.Fatalf("status report dropped breakdown: %+v", rows)
	}
}
