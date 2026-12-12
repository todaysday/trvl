package hotels

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// RentalDetailOptions keeps the requested trip separate from the longer lease
// used by monthly comparisons. No quote is inferred from an advertised rent.
type RentalDetailOptions struct {
	CheckIn, CheckOut string
	RequestedCheckOut string // optional original checkout of a full-month alternative
	Adults, Rooms     int
	ChildrenAges      []int
	Infants, Pets     int
}

// RentalQuoteSupported advertises implemented public property quote routes.
// Coverage (fees, taxes, occupancy) is described by each returned stay_quote.
func RentalQuoteSupported(source string) bool {
	switch source {
	case "anyplace", "blueground", "flatio", "landing", "spotahome", "uniplaces":
		return true
	}
	return false
}

// RentalEstimateSupported identifies public cost calculations that do not
// establish a verified checkout total. Keep this separate from dated quotes.
func RentalEstimateSupported(source string) bool {
	return source == "housinganywhere" || source == "wunderflats"
}

func (o RentalDetailOptions) guests() int { return o.Adults + len(o.ChildrenAges) + o.Infants }

func (o RentalDetailOptions) normalized() (RentalDetailOptions, error) {
	if o.Adults == 0 {
		o.Adults = 2
	}
	if o.Rooms == 0 {
		o.Rooms = 1
	}
	if o.Adults < 1 || o.Rooms < 1 || o.Infants < 0 || o.Pets < 0 {
		return o, fmt.Errorf("rental guests and rooms must be positive; infant and pet counts cannot be negative")
	}
	for _, age := range o.ChildrenAges {
		if age < 0 || age > 17 {
			return o, fmt.Errorf("child ages must be 0-17")
		}
	}
	if o.RequestedCheckOut != "" && o.RequestedCheckOut != o.CheckOut &&
		(o.CheckOut == "" || MonthlyComparisonCheckOut(o.CheckIn, o.RequestedCheckOut) != o.CheckOut) {
		return o, fmt.Errorf("requested_check_out does not match this monthly lease")
	}
	if o.CheckIn == "" && o.CheckOut == "" {
		return o, nil
	}
	if err := models.ValidateDateRange(o.CheckIn, o.CheckOut); err != nil {
		return o, err
	}
	if o.CheckIn == o.CheckOut {
		return o, fmt.Errorf("check_out must follow check_in")
	}
	return o, nil
}

// RentalListingDetailsForStay reads only the chosen property. Dated lookups
// use the property's public calendar or quote endpoint, never a city search.
func RentalListingDetailsForStay(ctx context.Context, ref models.SourceRef, options RentalDetailOptions) (map[string]any, error) {
	if RentalListingKey(ref) == "" {
		return nil, fmt.Errorf("expected an original rental property link")
	}
	if err := sources.Require(ctx, ref.Source); err != nil {
		return nil, err
	}
	opts, err := options.normalized()
	if err != nil {
		return nil, err
	}
	requestedOut := opts.RequestedCheckOut
	if requestedOut == "" {
		requestedOut = opts.CheckOut
	}
	if MonthlyOnlyProvider(ref.Source) {
		if end := MonthlyComparisonCheckOut(opts.CheckIn, opts.CheckOut); end != "" {
			opts.CheckOut = end
		}
	}
	if ref.Source == "landing" {
		return rentalLandingDetails(ctx, ref, opts, requestedOut)
	}
	if ref.Source == "anyplace" && strings.Contains(ref.URL, "/listings/") {
		return rentalAnyplaceDetails(ctx, ref, opts, requestedOut)
	}
	requestURL := ref.URL
	if ref.Source == "flatio" && opts.CheckIn != "" {
		u, _ := url.Parse(requestURL)
		u.RawQuery = url.Values{"from": {opts.CheckIn}, "to": {opts.CheckOut}}.Encode()
		requestURL = u.String()
	}
	if ref.Source == "uniplaces" && opts.CheckIn != "" && opts.Rooms == 1 {
		u, _ := url.Parse(requestURL)
		u.RawQuery = url.Values{"move-in": {opts.CheckIn}, "move-out": {rentalInclusiveEnd(opts.CheckOut)}, "guests": {strconv.Itoa(opts.guests())}}.Encode()
		requestURL = u.String()
	}
	body, effective, err := rentalRead(ctx, ref, requestURL, "text/html,application/xhtml+xml")
	if err != nil {
		return nil, err
	}
	var facts map[string]any
	if ref.Source == "wunderflats" && wunderflatsGroupKey(effective) != "" {
		facts, err = parseWunderflatsGroup(ref, body, wunderflatsGroupKey(effective))
	} else {
		facts, err = parseRentalPage(ref, body)
	}
	if err != nil {
		return nil, err
	}
	rentalRequestedStay(facts, opts, requestedOut)
	if err := rentalPublishedTerms(facts, ref, body, opts); err != nil {
		facts["terms_error"] = err.Error()
	}
	if opts.CheckIn == "" || opts.Rooms > 1 || !RentalQuoteSupported(ref.Source) && !RentalEstimateSupported(ref.Source) {
		return facts, nil
	}
	switch ref.Source {
	case "flatio":
		err = rentalFlatioQuote(facts, ref, body, opts)
	case "blueground":
		err = rentalBluegroundQuote(ctx, facts, ref, body, opts)
	case "spotahome":
		err = rentalSpotahomeQuote(ctx, facts, ref, opts)
	case "housinganywhere":
		err = rentalHousingAnywhereQuote(ctx, facts, ref, opts)
	case "uniplaces":
		err = rentalUniplacesQuote(facts, ref, body, opts)
	case "wunderflats":
		err = rentalWunderflatsQuote(ctx, facts, ref, body, opts)
	}
	if err != nil {
		facts["quote_status"] = "error"
		facts["quote_error"] = err.Error()
	}
	return facts, nil
}

func rentalRequestedStay(facts map[string]any, opts RentalDetailOptions, requestedOut string) {
	facts["availability_checked"] = false
	facts["stay_price_verified"] = false
	facts["room_occupancy_verified"] = false
	if opts.CheckIn == "" {
		return
	}
	facts["checked_stay"] = map[string]any{
		"rental_check_out": opts.CheckOut,
		"check_in":         opts.CheckIn, "check_out": opts.CheckOut, "requested_check_out": requestedOut,
		"adults": opts.Adults, "children_ages": opts.ChildrenAges, "infants": opts.Infants, "pets": opts.Pets,
		"rooms": opts.Rooms,
	}
	facts["quote_status"] = "unsupported"
	if opts.Rooms > 1 {
		facts["quote_notice"] = "This reference identifies one rental unit. A quote for multiple rooms or units is unsupported."
	}
}

func rentalCapacity(facts map[string]any, maxGuests int, opts RentalDetailOptions) bool {
	if maxGuests <= 0 {
		return true
	}
	facts["max_guest_count"] = maxGuests
	facts["room_occupancy_verified"] = true
	compatible := opts.guests() <= maxGuests
	facts["occupancy_matches_request"] = compatible
	if !compatible {
		facts["available"] = false
		facts["unavailable_reason"] = "The requested party exceeds the published capacity."
	}
	return compatible
}

func rentalSetTotal(facts map[string]any, opts RentalDetailOptions, total float64, currency string) bool {
	if total <= 0 || math.IsNaN(total) || math.IsInf(total, 0) || !bluegroundCurrencyRe.MatchString(currency) {
		return false
	}
	ci, _ := time.Parse(time.DateOnly, opts.CheckIn)
	co, _ := time.Parse(time.DateOnly, opts.CheckOut)
	nights := int(co.Sub(ci).Hours() / 24)
	if nights <= 0 {
		return false
	}
	facts["stay_quote"] = map[string]any{
		"check_in": opts.CheckIn, "check_out": opts.CheckOut, "nights": nights,
		"total_price": total, "nightly_price": total / float64(nights), "currency": currency,
		"price_basis": models.PriceBasisRoomTotal, "price_derived": "nightly_price",
		"taxes_included": nil, "fees_included": nil, "party_pricing_verified": false,
	}
	facts["stay_price_verified"] = true
	facts["quote_status"] = "ok"
	return true
}

func rentalRead(ctx context.Context, ref models.SourceRef, requestURL, accept string) ([]byte, *url.URL, error) {
	site := rentalSites[ref.Source]
	if err := site.limiter.Wait(ctx); err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, requestURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", site.userAgent)
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	resp, err := rentalDetailClient(ref).Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("%s property lookup returned HTTP %d", ref.Source, resp.StatusCode)
	}
	const maxPage = 16 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPage+1))
	if err != nil {
		return nil, nil, err
	}
	if len(body) > maxPage {
		return nil, nil, fmt.Errorf("rental listing exceeds the response size limit")
	}
	effective := req.URL
	if resp.Request != nil {
		effective = resp.Request.URL
	}
	return body, effective, nil
}

func rentalJSON(ctx context.Context, ref models.SourceRef, path string, params url.Values) (map[string]any, error) {
	u, _ := url.Parse(ref.URL)
	u.Path, u.RawPath, u.RawQuery = path, "", params.Encode()
	body, _, err := rentalRead(ctx, ref, u.String(), "application/json")
	if err != nil {
		return nil, err
	}
	var data map[string]any
	if json.Unmarshal(body, &data) != nil || data == nil {
		return nil, fmt.Errorf("%s returned an invalid quote", ref.Source)
	}
	return data, nil
}

func rentalNumber(value any) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case json.Number:
		n, _ := v.Float64()
		return n
	case string:
		n, _ := strconv.ParseFloat(v, 64)
		return n
	}
	return 0
}
