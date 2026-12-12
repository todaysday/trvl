package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/spf13/cobra"
)

func TestCLISourcesValidatesBeforeCommandExecution(t *testing.T) {
	previous := append([]string(nil), cliSources...)
	t.Cleanup(func() { cliSources = previous })
	cmd := &cobra.Command{Use: "probe"}
	cmd.SetContext(context.Background())
	cliSources = []string{"missing-source"}
	if err := rootCmd.PersistentPreRunE(cmd, nil); err == nil || !strings.Contains(err.Error(), "valid sources") {
		t.Fatalf("unknown source accepted: %v", err)
	}
	cliSources = []string{"trvl.google_hotels", "pricewin"}
	if err := rootCmd.PersistentPreRunE(cmd, nil); err != nil {
		t.Fatal(err)
	}
	if got := sources.From(cmd.Context()); !reflect.DeepEqual(got, []string{"google_hotels", "pricewin"}) {
		t.Fatalf("CLI selection not propagated: %v", got)
	}
}

func TestCLIDetailsUsesOriginalSourceReferenceAndOnlyThatSource(t *testing.T) {
	previous := sourceDetailCall
	t.Cleanup(func() { sourceDetailCall = previous })
	ref := models.SourceRef{Source: "pricewin", ID: "opaque/+property==", Namespace: "booking", Kind: "property", URL: "https://booking.example/property?key=a%2Bb"}
	encoded, _ := json.Marshal(ref)
	var calls int
	sourceDetailCall = func(ctx context.Context, source, kind string, params map[string]any) (any, error) {
		calls++
		if source != "pricewin" || kind != "prices" || params["id"] != ref.ID || params["url"] != ref.URL || params["namespace"] != ref.Namespace || params["kind"] != ref.Kind {
			t.Fatalf("original reference was reinterpreted: %s %s %#v", source, kind, params)
		}
		if !reflect.DeepEqual(sources.From(ctx), []string{"pricewin"}) || params["adults"] != 3 || params["rooms"] != 2 {
			t.Fatalf("detail scope/party missing: %v %#v", sources.From(ctx), params)
		}
		return map[string]any{"original": map[string]any{"unknown_detail": "preserved"}}, nil
	}
	cmd := detailsCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs([]string{"--source-ref", string(encoded), "--checkin", "2030-01-21", "--checkout", "2030-01-25", "--adults", "3", "--rooms", "2"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if calls != 1 || !strings.Contains(out.String(), "unknown_detail") || !strings.Contains(out.String(), "opaque/+property==") {
		t.Fatalf("detail envelope lost: calls=%d output=%s", calls, out.String())
	}
}

func TestCLIDetailSelectionCannotWidenScopeOrMixIdentifiers(t *testing.T) {
	previous := sourceDetailCall
	t.Cleanup(func() { sourceDetailCall = previous })
	calls := 0
	sourceDetailCall = func(context.Context, string, string, map[string]any) (any, error) {
		calls++
		return nil, errors.New("must not be called")
	}
	for name, args := range map[string][]string{
		"outside scope":     {"id", "--source", "pricewin"},
		"mixed id":          {"other", "--source-ref", `{"source":"openbnb","id":"original"}`},
		"unknown source":    {"id", "--source", "missing-source"},
		"opaque native ref": {"--source-ref", `{"source":"google_hotels","id":"not-a-google-id"}`},
	} {
		t.Run(name, func(t *testing.T) {
			cmd := detailsCmd()
			ctx, _ := sources.With(context.Background(), []string{"openbnb", "google_hotels"})
			cmd.SetContext(ctx)
			cmd.SetOut(&bytes.Buffer{})
			cmd.SetErr(&bytes.Buffer{})
			cmd.SetArgs(args)
			if err := cmd.Execute(); err == nil {
				t.Fatal("invalid source/reference was accepted")
			}
		})
	}
	if calls != 0 {
		t.Fatalf("invalid requests reached a provider %d times", calls)
	}
}

func TestCLIReviewsPassesReviewParametersWithoutStayFields(t *testing.T) {
	previous := sourceDetailCall
	t.Cleanup(func() { sourceDetailCall = previous })
	sourceDetailCall = func(ctx context.Context, source, kind string, params map[string]any) (any, error) {
		if source != "openbnb" || kind != "reviews" || params["offset"] != 20 || params["sortingPreference"] != "MOST_RECENT" || params["query"] != "quiet" || params["tagName"] != "location" {
			t.Fatalf("review parameters missing: %#v", params)
		}
		for _, field := range []string{"adults", "rooms", "check_in", "check_out"} {
			if _, ok := params[field]; ok {
				t.Fatalf("stay field %q sent to review tool", field)
			}
		}
		return map[string]any{"reviews": []any{}}, nil
	}
	cmd := detailsCmd()
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetArgs([]string{"123", "--source", "openbnb", "--kind", "reviews", "--offset", "20", "--sorting-preference", "MOST_RECENT", "--query", "quiet", "--tag-name", "location"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
}

func TestCLINativeDetailUsesGoogleReferenceWithNarrowContext(t *testing.T) {
	cmd := pricesCmd()
	if err := cmd.Flags().Set("source-ref", `{"source":"google_hotels","id":"/g/native","namespace":"google_hotel_id"}`); err != nil {
		t.Fatal(err)
	}
	ctx, _ := sources.With(context.Background(), []string{"google_hotels", "trvl.google_hotels"})
	ctx, id, handled, err := routeSourceDetail(cmd, ctx, "prices", "", map[string]any{})
	if err != nil || handled || id != "/g/native" || !reflect.DeepEqual(sources.From(ctx), []string{"google_hotels"}) {
		t.Fatalf("native routing = %q handled=%v scope=%v err=%v", id, handled, sources.From(ctx), err)
	}
}

func TestCLINativeGoogleSelectionKeepsEntityType(t *testing.T) {
	ctx, err := sources.With(context.Background(), []string{"google_hotels"})
	if err != nil {
		t.Fatal(err)
	}
	const key = "ChYInb3Dn7D48odRGgovbS8wODBteGw4EAE"
	ref, explicit, err := detailSourceRef(pricesCmd(), ctx, key)
	if err != nil || !explicit || ref.Source != "google_hotels" || ref.ID != key || ref.Namespace != "google_entity_key" {
		t.Fatalf("wrong entity type: %+v %v", ref, err)
	}
}

func TestCLIRetiredHotelSourceRejected(t *testing.T) {
	for _, arg := range []struct{ flag, value string }{
		{"source", "ghotels"},
		{"source-ref", `{"source":"trvl.ghotels","namespace":"google_entity_key","id":"ChYInb3Dn7D48odRGgovbS8wODBteGw4EAE"}`},
	} {
		cmd := pricesCmd()
		if err := cmd.Flags().Set(arg.flag, arg.value); err != nil {
			t.Fatal(err)
		}
		if _, _, err := detailSourceRef(cmd, context.Background(), ""); err == nil || !strings.Contains(err.Error(), "unknown") {
			t.Errorf("accepted --%s %s: %v", arg.flag, arg.value, err)
		}
	}
}
