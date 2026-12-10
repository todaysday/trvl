package mcp

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
)

func TestDetailStoreSharedAcrossServers(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", filepath.Join(t.TempDir(), "details"))
	first, second := &Server{}, &Server{}
	entry := map[string]any{"category": "hotels", "check_in": "2027-02-01"}
	id := first.saveDetail(entry)
	if !regexp.MustCompile(`^d_[0-9a-f]{32}$`).MatchString(id) || first.saveDetail(entry) == id {
		t.Fatalf("unexpected or repeated detail id %q", id)
	}
	entry["category"] = "cars"
	got, ok := second.loadDetail(id)
	if !ok || got["category"] != "hotels" {
		t.Fatalf("cross-server detail read = %v, %v", got, ok)
	}
	got["category"] = "flights"
	again, ok := first.loadDetail(id)
	if !ok || again["category"] != "hotels" {
		t.Fatal("read mutated stored entry")
	}
	hc := "h_" + strings.Repeat("a", 64)
	if !detailcache.Put(hc, entry) {
		t.Fatal("HC write failed")
	}
	for _, bad := range []string{"", hc, "../" + id, id + ".json", strings.ToUpper(id)} {
		if _, ok := second.loadDetail(bad); ok {
			t.Errorf("accepted %q as a public detail ID", bad)
		}
	}
}

func TestDetailStoreReturnsEmptyIDOnFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TRVL_DETAIL_CACHE_DIR", path)
	s := &Server{}
	if id := s.saveDetail(map[string]any{"category": "hotels"}); id != "" {
		t.Fatalf("id advertised for failed write: %s", id)
	}
	t.Setenv("TRVL_DETAIL_CACHE_DIR", filepath.Join(t.TempDir(), "details"))
	for _, entry := range []map[string]any{nil, {}, {"blob": strings.Repeat("x", 64000)}} {
		if id := s.saveDetail(entry); id != "" {
			t.Errorf("id advertised for unusable entry: %s", id)
		}
	}
}

func TestSaveDetailsRetainsPositionsAcrossFailures(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", filepath.Join(t.TempDir(), "details"))
	s := &Server{}
	entries := []map[string]any{{"name": "first"}, nil, {"blob": strings.Repeat("x", 64_000)}, {"name": "last"}}
	ids := s.saveDetails(entries)
	if len(ids) != len(entries) || ids[1] != "" || ids[2] != "" || ids[0] == ids[3] {
		t.Fatalf("incorrect per-row detail IDs: %v", ids)
	}
	for _, i := range []int{0, 3} {
		got, ok := s.loadDetail(ids[i])
		if !ok || got["name"] != entries[i]["name"] {
			t.Errorf("row %d resolved to %v", i, got)
		}
	}
}
