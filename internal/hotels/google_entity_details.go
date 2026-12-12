package hotels

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// ValidGoogleEntityKey accepts only opaque Google Hotels entity envelopes.
// Native place IDs, KGMIDs, hexadecimal FIDs and hotel numbers are separate
// identifier families. Never substitute any of them for this RPC key.
func ValidGoogleEntityKey(key string) bool {
	if key == "" || len(key) > 2048 || models.IsGoogleHotelID(key) || strings.ContainsAny(key, "\r\n") {
		return false
	}
	enc := base64.RawURLEncoding
	if strings.HasSuffix(key, "=") {
		enc = base64.URLEncoding
	}
	raw, err := enc.Strict().DecodeString(key)
	if err != nil || len(raw) < 5 || raw[0] != 0x0a {
		return false
	}
	length, n := binary.Uvarint(raw[1:])
	return n > 0 && length >= 2 && length <= uint64(len(raw)-1-n) && (raw[1+n] == 0x08 || raw[1+n] == 0x10)
}

// GoogleEntityDetails reads a single dated RPC result by its original key.
func GoogleEntityDetails(ctx context.Context, entityKey string, opts HotelPriceOpts) (map[string]any, error) {
	return googleEntityDetails(ctx, DefaultClient(), entityKey, opts)
}

func googleEntityDetails(ctx context.Context, client *batchexec.Client, key string, opts HotelPriceOpts) (map[string]any, error) {
	// Empty keys route AtySUc to city search. Refuse before dispatch.
	if !ValidGoogleEntityKey(key) || opts.HotelID != "" && opts.HotelID != key {
		return nil, fmt.Errorf("expected the selected Google Hotels entity key from search")
	}
	if opts.Guests == 0 {
		opts.Guests = 2
	}
	if opts.Guests < 1 || opts.Guests > 12 {
		return nil, fmt.Errorf("Google Hotels requires 1–12 adults")
	}
	currency := strings.ToUpper(opts.Currency)
	if currency == "" || sources.RequestCurrency(ctx) == sources.RequestUSD {
		currency = sources.RequestUSD
	}
	if !bluegroundCurrencyRe.MatchString(currency) {
		return nil, fmt.Errorf("expected a three-letter currency")
	}
	search := HotelSearchOptions{
		CheckIn: opts.CheckIn, CheckOut: opts.CheckOut, Currency: currency,
		Guests: opts.Guests + len(opts.ChildrenAges), ChildrenAges: opts.ChildrenAges, Rooms: 1,
	}
	entries, err := googleRPCEntries(ctx, client, "hotels", search, key)
	if err != nil {
		return nil, err
	}
	return googleEntityResult(entries, key, search)
}

func googleEntityResult(entries [][]any, key string, opts HotelSearchOptions) (map[string]any, error) {
	if len(entries) != 1 {
		return nil, fmt.Errorf("%w: expected one Google Hotels entity", models.ErrParseFailed)
	}
	got := googleRPCText(entries[0], 20)
	if !ValidGoogleEntityKey(got) || strings.TrimRight(got, "=") != strings.TrimRight(key, "=") {
		return nil, fmt.Errorf("%w: Google Hotels did not confirm one matching entity", models.ErrParseFailed)
	}
	entry := entries[0]
	row := googleRPCRow(entry, opts)
	if row.Name == "" {
		return nil, models.ErrParseFailed
	}
	out := googleRPCMetadata(entry)
	out["entity_key"], out["name"], out["source_refs"] = key, row.Name, row.SourceRefs
	out["latitude"], out["longitude"] = row.Lat, row.Lon
	if row.Address != "" {
		out["address"] = row.Address
	}
	if phone := googleRPCText(entry, 2, 2, 0); phone != "" {
		out["phone"] = phone
	}
	if description := googleRPCText(entry, 11, 0); description != "" {
		out["description"] = description
	}
	if row.Stars > 0 {
		out["star_class"] = row.Stars
	}
	if row.Rating > 0 {
		out["rating"], out["rating_scale"] = row.Rating, row.RatingScale
	}
	if row.ReviewCount > 0 {
		out["review_count"] = row.ReviewCount
	}
	if len(row.Amenities) > 0 {
		out["amenities"] = row.Amenities
	}
	if len(row.SourceDetails) > 0 && len(row.SourceDetails[0].ImageURLs) > 0 {
		out["image_urls"] = row.SourceDetails[0].ImageURLs
	}
	if labels := googleEntityLabels(entry); len(labels) > 0 {
		out["amenity_labels"] = labels
	}
	out["reviews_status"] = "unavailable"
	if reviews := googleEntityReviews(entry); len(reviews) > 0 {
		out["reviews"], out["reviews_status"] = reviews, "sample"
	}
	out["requested_stay"] = map[string]any{
		"check_in": opts.CheckIn, "check_out": opts.CheckOut, "currency": opts.Currency,
		"adults": hotelAdults(opts), "children_ages": opts.ChildrenAges, "rooms": 1,
	}
	out["room_occupancy_verified"], out["stay_price_verified"] = false, false
	if !googleEntityWindow(entry, opts) {
		out["prices_status"] = "date_mismatch"
		return out, nil
	}
	currency := googleRPCText(entry, 6, 1, 3)
	if currency == "" {
		currency = opts.Currency
		out["price_currency_origin"] = "requested_only"
	} else {
		out["price_currency_origin"] = "provider"
	}
	out["price_dates_echoed"] = googleRPCAt(entry, 6, 1, 4) != nil
	if !bluegroundCurrencyRe.MatchString(currency) {
		out["prices_status"] = "currency_unknown"
		return out, nil
	}
	rates, terms := googleEntityRates(entry, currency, opts.CheckIn)
	if len(rates) == 0 {
		out["prices_status"] = "unavailable"
	} else {
		out["prices"], out["provider_terms"] = rates, terms
		out["prices_status"] = "nightly_partner_minima"
		out["price_note"] = "Each partner's lowest displayed nightly rate is provisional. Taxes, fees, full-party occupancy and availability require separate confirmation."
	}
	return out, nil
}

func googleEntityWindow(entry []any, opts HotelSearchOptions) bool {
	window := googleRPCAt(entry, 6, 1, 4)
	if window == nil {
		return true // detail responses can omit the window
	}
	for i, s := range []string{opts.CheckIn, opts.CheckOut} {
		d, err := time.Parse(time.DateOnly, s)
		if err != nil || googleRPCNumber(window, i, 0) != float64(d.Year()) || googleRPCNumber(window, i, 1) != float64(d.Month()) || googleRPCNumber(window, i, 2) != float64(d.Day()) {
			return false
		}
	}
	return true
}

// GoogleRoomKey keeps opaque entity references separate from place IDs.
// Conflicting references cannot choose a property on the user's behalf.
func GoogleRoomKey(ctx context.Context, h models.HotelResult, rooms int) string {
	if rooms > 1 || !sources.Selected(ctx, "google_hotels") {
		return ""
	}
	var key string
	for _, ref := range h.SourceRefs {
		if ref.Source != "google_hotels" || ref.Namespace != GoogleEntityNamespace || !ValidGoogleEntityKey(ref.ID) {
			continue
		}
		if key != "" && key != ref.ID {
			return ""
		}
		key = ref.ID
	}
	return key
}

// GoogleEntityRooms retains the room and cancellation terms belonging to
// each partner's minimum. The request's party and tax treatment are unverified.
func GoogleEntityRooms(detail map[string]any) []RoomType {
	prices, _ := detail["prices"].([]models.ProviderPrice)
	terms, _ := detail["provider_terms"].(map[string]any)
	refs, _ := detail["source_refs"].([]models.SourceRef)
	var rooms []RoomType
	for _, p := range prices {
		term, _ := terms[p.Provider].(map[string]any)
		name, _ := term["room_name"].(string)
		policy, _ := term["cancellation"].(map[string]any)
		description, _ := policy["description"].(string)
		var refundable *bool
		switch policy["kind"] {
		case "free", "free_until", "non_refundable":
			value := policy["kind"] != "non_refundable"
			refundable = &value
		}
		rooms = append(rooms, RoomType{
			Name: name, Source: "google_hotels", SourceRefs: refs, Provider: p.Provider, ProviderURL: p.ProviderURL,
			Price: p.Price, NightlyPrice: p.NightlyPrice, Currency: p.Currency, PriceBasis: p.PriceBasis,
			PriceScope: "per_room", PriceConfidence: models.PriceConfidenceUnverified, MatchConfidence: models.RoomInventoryMatchPropertyLevelOnly,
			Refundable: refundable, FreeCancellation: p.FreeCancellation, CancellationPolicy: description,
		})
	}
	return rooms
}
