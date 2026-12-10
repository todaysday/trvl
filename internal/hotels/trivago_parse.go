package hotels

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// parseTrivagoSuggestions extracts the first location's ns and id from a
// trivago-search-suggestions response.
func parseTrivagoSuggestions(raw json.RawMessage) (trivagoLocationRef, error) {
	// Try structured suggestions wrapper (new API format).
	var result trivagoSuggestionsResult
	if err := json.Unmarshal(raw, &result); err == nil && len(result.Suggestions) > 0 {
		s := result.Suggestions[0]
		if s.NS != 0 || s.ID != 0 {
			return trivagoLocationRef{NS: s.NS, ID: s.ID}, nil
		}
	}

	// Some responses embed suggestions in an outer object with a different key.
	var outer map[string]json.RawMessage
	if err := json.Unmarshal(raw, &outer); err != nil {
		return trivagoLocationRef{}, fmt.Errorf("unexpected suggestions format")
	}

	// Walk possible key names.
	for _, key := range []string{"suggestions", "results", "data", "items"} {
		if v, ok := outer[key]; ok {
			var arr []trivagoSuggestionEntry
			if err := json.Unmarshal(v, &arr); err == nil && len(arr) > 0 {
				s := arr[0]
				if s.NS != 0 || s.ID != 0 {
					return trivagoLocationRef{NS: s.NS, ID: s.ID}, nil
				}
			}
			// Try as raw array and look for ns/id keys.
			var rawArr []map[string]json.RawMessage
			if err := json.Unmarshal(v, &rawArr); err == nil && len(rawArr) > 0 {
				ref, err := extractNSIDFromMap(rawArr[0])
				if err == nil {
					return ref, nil
				}
			}
		}
	}

	return trivagoLocationRef{}, fmt.Errorf("no location ns/id found in suggestions")
}

// extractNSIDFromMap attempts to pull ns and id from a generic JSON object.
func extractNSIDFromMap(m map[string]json.RawMessage) (trivagoLocationRef, error) {
	var ref trivagoLocationRef
	var found bool

	for _, nsKey := range []string{"ns", "NS"} {
		if v, ok := m[nsKey]; ok {
			var n int
			if json.Unmarshal(v, &n) == nil {
				ref.NS = n
				found = true
				break
			}
		}
	}
	for _, idKey := range []string{"id", "ID"} {
		if v, ok := m[idKey]; ok {
			var n int
			if json.Unmarshal(v, &n) == nil {
				ref.ID = n
				found = true
				break
			}
		}
	}

	if !found {
		return trivagoLocationRef{}, fmt.Errorf("ns/id not found")
	}
	return ref, nil
}

// parseTrivagoAccommodations maps a trivago-accommodation-search response to
// a slice of HotelResult values, each tagged with a "trivago" PriceSource.
func parseTrivagoAccommodations(raw json.RawMessage, currency string) ([]models.HotelResult, error) {
	// Try the typed struct first.
	var result trivagoAccomResult
	if err := json.Unmarshal(raw, &result); err == nil && len(result.Accommodations) > 0 {
		return mapTrivagoAccommodations(result.Accommodations, currency), nil
	}

	// Accommodations might be at a different key.
	var outer map[string]json.RawMessage
	if err := json.Unmarshal(raw, &outer); err != nil {
		return nil, fmt.Errorf("unexpected accommodations format")
	}

	for _, key := range []string{"accommodations", "hotels", "results", "data"} {
		if v, ok := outer[key]; ok {
			var accoms []trivagoAccommodation
			if err := json.Unmarshal(v, &accoms); err == nil {
				return mapTrivagoAccommodations(accoms, currency), nil
			}
		}
	}

	// Return empty list if we genuinely got no hotels (e.g. obscure location).
	return nil, nil
}

// sanitizeBookingURL returns rawURL if it has an http or https scheme, or ""
// if it is empty, has an unexpected scheme (e.g. javascript:, data:), or is
// not a valid URL. This prevents a malicious MCP response from injecting
// non-HTTP URLs into booking links that a client might follow.
func sanitizeBookingURL(rawURL string) string {
	if rawURL == "" {
		return ""
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	return rawURL
}

// trivagoParsePrice extracts a numeric value from a formatted price string
// like "€211" or "$150" or "£89". Delegates to the shared parsePriceString
// in parse.go, discarding the currency return (which is handled separately).
func trivagoParsePrice(s string) float64 {
	amount, _ := parsePriceString(s)
	return amount
}

// parseRatingString converts a Trivago rating string like "8.4" to a float.
// Trivago scores are 0-10, the same scale as Google ratings (normalized in
// parseOrganicHotel), the result summary and min_rating, so the value passes
// through unchanged.
func parseRatingString(s string) float64 {
	if s == "" {
		return 0
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return v
}

// mapTrivagoAccommodations converts trivago API accommodation records to the
// canonical HotelResult model. Handles both the new API format (accommodation_name,
// price_per_night, review_rating) and the legacy format (name, price.amount,
// rating, bookingLinks).
func mapTrivagoAccommodations(accoms []trivagoAccommodation, defaultCurrency string) []models.HotelResult {
	results := make([]models.HotelResult, 0, len(accoms))

	for _, a := range accoms {
		// Determine hotel name — new API uses accommodation_name, legacy uses name.
		hotelName := a.AccommodationName
		if hotelName == "" {
			hotelName = a.Name
		}
		if hotelName == "" {
			continue
		}

		// Keep each seller's price, currency and URL together. The card's
		// headline is independent of the order in which links appeared.
		quotes, headline := trivagoQuotes(a, defaultCurrency)

		// Determine rating.
		rating := a.Rating
		if rating == 0 && a.ReviewRating != "" {
			rating = parseRatingString(a.ReviewRating)
		}

		// Determine stars.
		stars := a.Stars
		if stars == 0 {
			stars = a.HotelRating
		}

		// Determine review count.
		reviewCount := int(a.ReviewCount)

		// Determine address.
		address := a.Address
		if address == "" && a.CountryCity != "" {
			address = a.CountryCity
		}

		h := models.HotelResult{
			Name:         hotelName,
			Rating:       rating,
			ReviewCount:  reviewCount,
			Stars:        stars,
			Price:        headline.Price,
			Currency:     headline.Currency,
			PriceBasis:   headline.PriceBasis,
			NightlyPrice: headline.NightlyPrice,
			TotalPrice:   headline.TotalPrice,
			PriceDerived: headline.PriceDerived,
			ImageURL:     sanitizeBookingURL(a.MainImage),
			Address:      address,
			Lat:          a.Lat,
			Lon:          a.Lon,
			BookingURL:   headline.BookingURL,
			Sources:      quotes,
		}
		if a.AccommodationID != "" {
			h.SourceRefs = []models.SourceRef{{Source: "trivago", Namespace: "trivago_accommodation", ID: a.AccommodationID, URL: sanitizeBookingURL(a.AccommodationURL)}}
		}
		if rating > 0 {
			h.RatingScale = 10
		}
		for _, value := range strings.Split(a.TopAmenities, ",") {
			if amenity := strings.TrimSpace(value); amenity != "" {
				h.Amenities = append(h.Amenities, amenity)
			}
		}
		// Never turn a stay total into an additional competing nightly quote.
		// A published total can differ from the rounded nightly rate × nights.
		if a.PricePerStay != "" || a.Advertisers != "" {
			payload, _ := json.Marshal(map[string]string{"price_per_stay": a.PricePerStay, "price_per_night": a.PricePerNight, "currency": headline.Currency, "advertisers": a.Advertisers})
			detail := models.HotelSourceDetails{Source: "trivago", Details: payload, Amenities: h.Amenities}
			if rating > 0 {
				detail.Rating, detail.RatingScale, detail.ReviewCount = &h.Rating, &h.RatingScale, &h.ReviewCount
			}
			h.SourceDetails = []models.HotelSourceDetails{detail}
		}

		results = append(results, h)
	}

	return results
}

func trivagoQuotes(a trivagoAccommodation, currency string) ([]models.PriceSource, models.PriceSource) {
	// The current response has one row per seller. Its top-level price, if
	// present too, is a summary of the deals, not a distinct offer.
	if deals := trivagoDealQuotes(a, currency); len(deals) > 0 {
		return deals, deals[0]
	}
	url := sanitizeBookingURL(a.BookingURL)
	if url == "" {
		url = sanitizeBookingURL(a.AccommodationURL)
	}
	price := a.Price.Amount
	if a.Price.Currency != "" {
		currency = a.Price.Currency
	}
	if a.Currency != "" {
		currency = a.Currency
	}
	if a.PricePerNight != "" {
		price = trivagoParsePrice(a.PricePerNight)
	}
	base := models.PriceSource{Provider: "trivago", Price: price, Currency: strings.ToUpper(currency), BookingURL: url, CheckIn: a.Arrival, CheckOut: a.Departure}
	if seller := strings.TrimSpace(a.Advertisers); !strings.ContainsAny(seller, ",;|") {
		base.Seller = seller
	}
	if perStay := trivagoParsePrice(a.PricePerStay); perStay > 0 {
		base.TotalPrice = perStay
		base.Price, base.PriceBasis = perStay, models.PriceBasisRoomTotal
	}
	if a.PricePerNight != "" && price > 0 {
		base.NightlyPrice = price
		base.Price, base.PriceBasis = price, models.PriceBasisRoomNightly
	}
	best := base
	quotes := make([]models.PriceSource, 0, len(a.BookingLinks)+1)
	for _, link := range a.BookingLinks {
		if link.Price <= 0 {
			continue
		}
		q := models.PriceSource{Provider: "trivago", Seller: link.Provider, Price: link.Price, Currency: base.Currency, BookingURL: sanitizeBookingURL(link.URL), CheckIn: a.Arrival, CheckOut: a.Departure}
		if link.Currency != "" {
			q.Currency = strings.ToUpper(link.Currency)
		}
		quotes = append(quotes, q)
		if best.Price <= 0 || q.Currency == best.Currency && (q.Price < best.Price || q.Price == best.Price && best.BookingURL == "") {
			best = q
		}
	}
	// An anonymous summary amount equal to a listed seller's price carries
	// no new offer. Preserve a stand-alone amount or a separate booking link.
	keepBase := len(quotes) == 0 || base.Seller != "" || a.BookingURL != "" || a.PricePerNight != ""
	if !keepBase && base.Price > 0 {
		keepBase = true
		for _, q := range quotes {
			if q.Price == base.Price && q.Currency == base.Currency {
				keepBase = false
				break
			}
		}
	}
	if keepBase {
		quotes = append(quotes, base)
	}
	return quotes, best
}

func trivagoDealQuotes(a trivagoAccommodation, preferred string) []models.PriceSource {
	quotes := make([]models.PriceSource, 0, len(a.Deals))
	best := 0
	for _, raw := range a.Deals {
		var d trivagoDeal
		if json.Unmarshal(raw, &d) != nil {
			continue
		}
		q := models.PriceSource{
			Provider: "trivago", Seller: strings.TrimSpace(d.Advertiser),
			Currency: strings.ToUpper(strings.TrimSpace(d.Currency)), BookingURL: sanitizeBookingURL(d.URL),
			CheckIn: a.Arrival, CheckOut: a.Departure,
			NightlyPrice: trivagoDealAmount(d.PricePerNight), TotalPrice: trivagoDealAmount(d.PricePerStay),
		}
		if q.Currency == "" {
			q.Currency = strings.ToUpper(strings.TrimSpace(a.Currency))
		}
		switch {
		case q.NightlyPrice > 0:
			q.Price, q.PriceBasis = q.NightlyPrice, models.PriceBasisRoomNightly
		case q.TotalPrice > 0:
			q.Price, q.PriceBasis = q.TotalPrice, models.PriceBasisRoomTotal
		default:
			continue
		}
		q.NightlyPrice, q.TotalPrice, q.PriceDerived = models.CompleteRoomPrices(q.NightlyPrice, q.TotalPrice, q.PriceBasis, "", q.CheckIn, q.CheckOut)
		for _, attribute := range d.PriceAttributes {
			label := strings.TrimSpace(attribute.Name)
			switch attribute.ID {
			case "breakfastIncluded":
				q.Board = "breakfast_included"
			case "roomOnly":
				q.Board = "room_only"
			case "nonRefundable", "freeCancellation":
				refundable := attribute.ID == "freeCancellation"
				q.Refundable, q.CancellationPolicy = &refundable, label
			default:
				// Additional perks such as no prepayment apply to this seller
				// alone. Do not infer a cancellation policy from them.
				if label != "" {
					q.Amenities = append(q.Amenities, label)
				}
			}
		}
		if len(quotes) > 0 && trivagoBetterDeal(q, quotes[best], preferred) {
			best = len(quotes)
		}
		quotes = append(quotes, q)
	}
	// Downstream headline selection is stable when rounded nightly rates
	// tie. Keep the lower actual stay total first in that case.
	if best > 0 {
		quotes[0], quotes[best] = quotes[best], quotes[0]
	}
	return quotes
}

func trivagoDealAmount(value string) float64 {
	if strings.Contains(value, "-") {
		return 0
	}
	amount := trivagoParsePrice(value)
	if amount > 0 && !math.IsInf(amount, 0) {
		return amount
	}
	return 0
}

func trivagoBetterDeal(q, best models.PriceSource, preferred string) bool {
	if q.Currency != best.Currency {
		return best.Currency == "" || strings.EqualFold(q.Currency, preferred)
	}
	if q.TotalPrice > 0 && best.TotalPrice > 0 {
		return q.TotalPrice < best.TotalPrice
	}
	return q.NightlyPrice > 0 && best.NightlyPrice > 0 && q.NightlyPrice < best.NightlyPrice
}
