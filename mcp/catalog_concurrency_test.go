package mcp

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestCatalogIndependentOfBusySearchSlots(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TRVL_MCP_CONFIG", filepath.Join(t.TempDir(), "missing.json"))
	s := NewServer()
	// Occupy every search slot without calling any external source.
	for range cap(s.toolSem) {
		s.toolSem <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, name := range []string{"providers_list", "list_sources", "list_filters", "list_amenities", "all_tools_list", "list_providers", "provider_health"} {
		_, got, err := s.handlers[name](ctx, map[string]any{}, nil, nil, nil)
		if err != nil || got == nil {
			t.Fatalf("%s blocked behind searches: %v", name, err)
		}
	}
	_, got, err := s.handlers["travel"](ctx, map[string]any{"intent": "providers_list", "params": map[string]any{"category": "flights"}}, nil, nil, nil)
	if err != nil || got == nil {
		t.Fatalf("catalog through travel: %v", err)
	}
	if len(s.toolSem) != cap(s.toolSem) || len(s.catalogSem) != 0 {
		t.Fatalf("search slots %d, catalog slots %d", len(s.toolSem), len(s.catalogSem))
	}

	// The extra capacity must never let a search start.
	queued, stop := context.WithTimeout(ctx, 25*time.Millisecond)
	defer stop()
	search := s.wrapHandler("search_hotels", func(context.Context, map[string]any, ElicitFunc, SamplingFunc, ProgressFunc) ([]ContentBlock, any, error) {
		t.Fatal("search consumed a catalog slot")
		return nil, nil, nil
	})
	if _, _, err := search(queued, map[string]any{}, nil, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected search queue timeout, got %v", err)
	}
}

func TestCatalogQueueHonorsDeadlineAndDoesNotBlockSearch(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	s := NewServer()
	for range cap(s.catalogSem) {
		s.catalogSem <- struct{}{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if _, _, err := s.handlers["providers_list"](ctx, map[string]any{}, nil, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected catalog queue timeout, got %v", err)
	}
	search := s.wrapHandler("search_flights", func(context.Context, map[string]any, ElicitFunc, SamplingFunc, ProgressFunc) ([]ContentBlock, any, error) {
		return textContent("ok"), nil, nil
	})
	ctx, done := context.WithTimeout(context.Background(), time.Second)
	defer done()
	if _, _, err := search(ctx, nil, nil, nil, nil); err != nil {
		t.Fatalf("search blocked by catalog: %v", err)
	}
	<-s.catalogSem
	if _, _, err := s.handlers["providers_list"](ctx, map[string]any{}, nil, nil, nil); err != nil {
		t.Fatalf("catalog did not recover after timeout: %v", err)
	}
	if len(s.catalogSem) != cap(s.catalogSem)-1 || len(s.toolSem) != 0 {
		t.Fatal("unexpected semaphore occupancy")
	}
}
