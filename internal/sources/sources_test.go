package sources

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSourcesCanonicalScopeAndIsolation(t *testing.T) {
	ctx, err := With(context.Background(), []string{"trvl.ghotels", "pricewin", "ghotels", "virail"})
	if err != nil {
		t.Fatal(err)
	}
	_, hotels, err := Bind(ctx, nil, Hotels)
	if err != nil || !reflect.DeepEqual(hotels, []string{"ghotels", "pricewin"}) {
		t.Fatalf("hotel scope: %v %v", hotels, err)
	}
	_, flights, err := Bind(ctx, nil, Flights)
	if err != nil || !reflect.DeepEqual(flights, []string{"pricewin", "virail"}) {
		t.Fatalf("flight scope: %v %v", flights, err)
	}
	copy := From(ctx)
	copy[0] = "google_hotels"
	if Selected(ctx, "google_hotels") {
		t.Fatal("caller mutated scope")
	}
	if _, _, err := Bind(ctx, []string{"google_hotels"}, Hotels); err == nil {
		t.Fatal("explicit options widened parent scope")
	}
	narrowed, selected, err := Bind(ctx, []string{"ghotels"}, Hotels)
	if err != nil || !reflect.DeepEqual(selected, []string{"ghotels"}) || Selected(narrowed, "pricewin") {
		t.Fatal("narrowed options still allow another source")
	}
	_, all, err := Bind(ctx, []string{"all"}, Hotels)
	if err != nil || !reflect.DeepEqual(all, hotels) {
		t.Fatal("nested all widened scope")
	}
}

func TestSourcesEmptyCategoryNeverFansOut(t *testing.T) {
	ctx, _ := With(context.Background(), []string{"openbnb"})
	scoped, names, err := Bind(ctx, nil, Flights)
	if err != nil || len(names) == 0 || Allows(names, "google_flights") || Selected(scoped, "google_flights") {
		t.Fatal("hotel-only request expanded to default flights")
	}
	copied := CopyTo(context.Background(), scoped)
	if Selected(copied, "google_flights") {
		t.Fatal("shared pass lost scope")
	}
	for _, names := range [][]string{{"typo"}, {""}, {"all", "pricewin"}, {"apify"}} {
		if _, err := Normalize(names, ""); err == nil {
			t.Fatalf("accepted unavailable sources %v", names)
		}
	}
}

func TestSourceConfigurationSeparatesCachedRequests(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	t.Setenv("TRVL_MCP_CONFIG", path)
	if err := os.WriteFile(path, []byte(`{"mcpServers":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	old := ConfigurationKey()
	if err := os.WriteFile(path, []byte(`{"mcpServers":{"ghotels":{"url":"https://example.test/mcp","headers":{"Authorization":"secret"}}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got := ConfigurationKey(); got == old || len(got) != 32 {
		t.Fatalf("configuration key: %s", got)
	}
}
