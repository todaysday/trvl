package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
	"github.com/spf13/cobra"
)

var sourceDetailCall = travelmcp.Details

func addSourceDetailFlags(cmd *cobra.Command) {
	cmd.Flags().String("source", "", "source that owns the original ID (must be allowed by --sources)")
	cmd.Flags().String("source-ref", "", "one source_refs JSON object from a search result")
	cmd.Flags().String("source-id", "", "original source ID, as an alternative to the positional argument")
	cmd.Flags().String("url", "", "original property or offer URL")
	cmd.Flags().String("namespace", "", "ID namespace from source_refs (e.g. booking or opentravel for PriceWin)")
}

func addSourceOccupancyFlags(cmd *cobra.Command) {
	cmd.Flags().Int("adults", 2, "number of adults in this quote")
	cmd.Flags().IntSlice("children-ages", nil, "child ages, comma-separated")
	cmd.Flags().Int("rooms", 1, "number of rooms in this quote")
}

func addSourceReviewFlags(cmd *cobra.Command) {
	cmd.Flags().Int("offset", 0, "source review pagination offset")
	cmd.Flags().String("cursor", "", "source review pagination cursor")
	cmd.Flags().String("sorting-preference", "", "source-specific review sort value")
	cmd.Flags().String("query", "", "source-specific review text filter")
	cmd.Flags().String("tag-name", "", "source-specific review tag filter")
}

// sourceDetailArgs keeps legacy positional use and also accepts an original
// ID/URL supplied only through source_refs, without guessing its namespace.
func sourceDetailArgs(cmd *cobra.Command, args []string) error {
	if err := cobra.MaximumNArgs(1)(cmd, args); err != nil {
		return err
	}
	if len(args) == 1 && args[0] != "" {
		return nil
	}
	for _, name := range []string{"source-ref", "source-id", "url"} {
		if value, _ := cmd.Flags().GetString(name); value != "" {
			return nil
		}
	}
	return fmt.Errorf("provide a source ID, --url, or --source-ref from a search result")
}

func firstDetailArgument(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return ""
}

func detailSourceRef(cmd *cobra.Command, ctx context.Context, id string) (models.SourceRef, bool, error) {
	var ref models.SourceRef
	raw, _ := cmd.Flags().GetString("source-ref")
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &ref); err != nil {
			return ref, false, fmt.Errorf("invalid --source-ref JSON: %w", err)
		}
	}
	explicit := raw != "" || len(sources.From(ctx)) > 0
	for _, field := range []struct {
		flag string
		to   *string
	}{{"source", &ref.Source}, {"source-id", &ref.ID}, {"url", &ref.URL}, {"namespace", &ref.Namespace}} {
		value, _ := cmd.Flags().GetString(field.flag)
		if value == "" {
			continue
		}
		explicit = true
		if *field.to != "" && *field.to != value {
			return ref, explicit, fmt.Errorf("--%s conflicts with --source-ref", field.flag)
		}
		*field.to = value
	}
	if id != "" {
		if ref.ID != "" && ref.ID != id {
			return ref, explicit, fmt.Errorf("positional ID conflicts with the source reference")
		}
		ref.ID = id
	}
	if ref.Source == "" {
		selected := sources.From(ctx)
		if len(selected) == 1 {
			ref.Source = selected[0]
		} else if raw != "" {
			return ref, explicit, fmt.Errorf("source reference needs its source; pass --source when it is absent")
		} else {
			ref.Source = "google_hotels"
		}
	}
	if strings.EqualFold(strings.TrimSpace(ref.Source), "ghotels") && (ref.Namespace == "ghotels" || ref.Namespace == "") {
		ref.Namespace = hotels.GoogleEntityNamespace
	}
	names, err := sources.Normalize([]string{ref.Source}, "")
	if err != nil {
		return ref, explicit, err
	}
	if len(names) != 1 {
		return ref, explicit, fmt.Errorf("details require one concrete source, not all")
	}
	ref.Source = names[0]
	// --sources normalizes the old alias before the positional ID is read.
	if ref.Source == "google_hotels" && ref.Namespace == "" && hotels.ValidGoogleEntityKey(ref.ID) {
		ref.Namespace = hotels.GoogleEntityNamespace
	}
	if err := sources.Require(ctx, ref.Source); err != nil {
		return ref, explicit, err
	}
	if ref.ID == "" && ref.URL == "" {
		return ref, explicit, fmt.Errorf("details require the original source ID or URL")
	}
	return ref, explicit, nil
}

// routeSourceDetail handles an explicitly selected remote source before any
// native lookup. Native calls receive a narrowed context when source selection
// was explicit; the historical unscoped CLI path keeps its existing fallbacks.
func routeSourceDetail(cmd *cobra.Command, ctx context.Context, kind, id string, params map[string]any) (context.Context, string, bool, error) {
	ref, explicit, err := detailSourceRef(cmd, ctx, id)
	if err != nil {
		return ctx, "", true, err
	}
	if explicit || ref.Source != "google_hotels" {
		ctx, err = sources.With(ctx, []string{ref.Source})
		if err != nil {
			return ctx, "", true, err
		}
	}
	if kind != "reviews" {
		adults, _ := cmd.Flags().GetInt("adults")
		rooms, _ := cmd.Flags().GetInt("rooms")
		ages, _ := cmd.Flags().GetIntSlice("children-ages")
		if adults < 1 || rooms < 1 {
			return ctx, "", true, fmt.Errorf("adults and rooms must be positive")
		}
		for _, age := range ages {
			if age < 0 || age > 17 {
				return ctx, "", true, fmt.Errorf("children ages must be between 0 and 17")
			}
		}
		params["adults"], params["rooms"], params["children_ages"] = adults, rooms, ages
	}
	if ref.Source == "google_hotels" {
		if ref.Namespace == hotels.GoogleEntityNamespace {
			if kind == "reviews" {
				return ctx, "", true, fmt.Errorf("use details --kind prices with dates for a Google review sample")
			}
			if params["rooms"] != 1 || !hotels.ValidGoogleEntityKey(ref.ID) {
				return ctx, "", true, fmt.Errorf("a Google entity key and one room are required")
			}
			in, _ := params["check_in"].(string)
			out, _ := params["check_out"].(string)
			if err := models.ValidateDateRange(in, out); err != nil {
				return ctx, "", true, err
			}
			currency, _ := params["currency"].(string)
			detail, err := hotels.GoogleEntityDetails(ctx, ref.ID, hotels.HotelPriceOpts{CheckIn: in, CheckOut: out, Currency: currency, Guests: params["adults"].(int), ChildrenAges: params["children_ages"].([]int)})
			if err != nil {
				return ctx, "", true, err
			}
			return ctx, "", true, models.FormatJSON(cmd.OutOrStdout(), map[string]any{"source_ref": ref, "details": detail})
		}
		rawRef, _ := cmd.Flags().GetString("source-ref")
		flagID, _ := cmd.Flags().GetString("source-id")
		requireID := kind != "rooms" || rawRef != "" || flagID != "" || cmd.Name() == "details"
		if explicit && ((ref.Namespace != "" && ref.Namespace != "google_hotel_id") ||
			(ref.ID != "" && requireID && !models.IsGoogleHotelID(ref.ID))) {
			return ctx, "", true, fmt.Errorf("google_hotels requires its original Google hotel ID")
		}
		if ref.ID == "" {
			return ctx, "", true, fmt.Errorf("native Google details require a hotel ID; a URL alone is insufficient")
		}
		return ctx, ref.ID, false, nil
	}
	params["id"], params["url"], params["namespace"] = ref.ID, ref.URL, ref.Namespace
	params["kind"] = ref.Kind
	result, err := sourceDetailCall(ctx, ref.Source, kind, params)
	if err != nil {
		return ctx, "", true, fmt.Errorf("%s %s: %w", ref.Source, kind, err)
	}
	return ctx, "", true, models.FormatJSON(cmd.OutOrStdout(), struct {
		SourceRef models.SourceRef `json:"source_ref"`
		Details   any              `json:"details"`
	}{ref, result})
}

func detailsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use: "details [source_id]", Short: "Fetch details through the source that owns an ID",
		Long: `Use --source or pass one source_refs object as --source-ref.
Remote responses retain their original JSON structure. Sources without a verified
detail tool report that limitation instead of sending the ID to another provider.

Examples:
  trvl details 12345 --source openbnb --kind reviews --limit 20
  trvl details --source-ref '{"source":"google_hotels","id":"ORIGINAL_ENTITY_KEY","namespace":hotels.GoogleEntityNamespace}' --checkin 2027-01-21 --checkout 2027-01-25
  trvl details opaque-offer-id --source go2trip`,
		Args: sourceDetailArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			kind, _ := cmd.Flags().GetString("kind")
			switch strings.ToLower(kind) {
			case "prices":
				return runPrices(cmd, args)
			case "rooms":
				return runRooms(cmd, args)
			case "reviews":
				return runReviews(cmd, args)
			default:
				return fmt.Errorf("kind must be prices, rooms or reviews")
			}
		},
	}
	addSourceDetailFlags(cmd)
	addSourceOccupancyFlags(cmd)
	addSourceReviewFlags(cmd)
	cmd.Flags().String("kind", "prices", "detail operation: prices, rooms or reviews")
	cmd.Flags().String("checkin", "", "check-in date for a hotel quote")
	cmd.Flags().String("checkout", "", "check-out date for a hotel quote")
	cmd.Flags().String("currency", "USD", "requested quote currency")
	cmd.Flags().String("location", "", "location hint for native hotel lookup")
	cmd.Flags().Int("limit", 10, "maximum number of reviews")
	cmd.Flags().String("sort", "newest", "native review sort: newest, highest, lowest")
	return cmd
}
