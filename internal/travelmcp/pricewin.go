package travelmcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/mcpbridge"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

const priceWinPageSize = 50

// A typical domestic search has more than 50 flight rows. Request a larger
// bounded snapshot and still honor short pages and totalOutbound.
const priceWinFlightPageSize = 100

func priceWinFlightLimit(schema any) int {
	properties := object(object(schema)["properties"])
	if upper := optionalInt(object(properties["limit"])["maximum"]); upper != nil && *upper > 0 {
		return min(*upper, priceWinFlightPageSize)
	}
	return priceWinFlightPageSize
}

// PriceWin may return fewer rows than requested, including on the initial
// snapshot. Advance by raw rows, before parsing, merging or local filtering.
// A repeated page is a partial result, not evidence that pagination finished.
type priceWinPager struct {
	offset int
	seen   map[[32]byte]bool
}

func (p *priceWinPager) advance(page map[string]any, key string) bool {
	if p.seen == nil {
		p.seen = make(map[[32]byte]bool)
	}
	rows := array(page[key])
	p.offset += len(rows)
	fresh := rows[:0]
	for _, row := range rows {
		raw, _ := json.Marshal(row)
		id := sha256.Sum256(raw)
		if p.seen[id] {
			continue
		}
		p.seen[id] = true
		fresh = append(fresh, row)
	}
	if len(fresh) < len(rows) {
		page[key] = fresh
	}
	return len(fresh) > 0
}

func pausePoll(ctx context.Context) error {
	t := time.NewTimer(time.Second)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func priceWinFailed(m map[string]any) bool {
	switch text(m, "status") {
	case "error", "failed", "timeout":
		return true
	}
	return false
}

func settled(m map[string]any) bool {
	return text(m, "status") == "completed" || priceWinFailed(m)
}

// A terminal failure can carry usable partial rows. Defer that error until
// the mapper has preserved those rows, then report partial completeness.
func priceWinPayload(r mcpbridge.Result) (map[string]any, error) {
	m, err := payload(r)
	if m != nil && priceWinFailed(m) {
		return m, nil
	}
	return m, err
}

// A completed PriceWin page may include a failed supplier. Preserve an
// explicit timeout across pages even when another supplier also failed.
func sourceFailures(m map[string]any, prior error) error {
	for key, value := range m {
		if !strings.HasSuffix(strings.ToLower(key), "status") {
			continue
		}
		switch strings.ToLower(stringValue(value)) {
		case "timeout":
			return errors.New("PriceWin upstream timeout")
		case "error", "failed":
			if prior == nil {
				prior = errors.New("some PriceWin upstream sources failed")
			}
		}
	}
	return prior
}

func searchPriceWinHotels(ctx context.Context, c *mcpbridge.Client, req HotelRequest) ([]models.HotelResult, error) {
	start, err := time.Parse("2006-01-02", req.CheckIn)
	if err != nil {
		return nil, errors.New("invalid check-in date")
	}
	end, err := time.Parse("2006-01-02", req.CheckOut)
	if err != nil || !end.After(start) {
		return nil, errors.New("invalid check-out date")
	}
	nights := int(end.Sub(start).Hours() / 24)
	args := map[string]any{"city": req.Location, "checkIn": req.CheckIn, "checkOut": req.CheckOut, "adults": req.Adults, "rooms": req.Rooms,
		"children": len(req.ChildrenAges), "priceCurrency": req.Currency, "language": "en"}
	if name := strings.TrimSpace(req.HotelName); name != "" {
		args["hotelName"] = name
	}
	if area := strings.TrimSpace(req.Area); area != "" {
		args["area"] = area
	}
	if len(req.ChildrenAges) > 0 {
		args["childAges"] = req.ChildrenAges
	}
	// PriceWin's budget is for the whole party and stay, not a nightly price.
	if req.MinPrice > 0 {
		args["priceMin"] = req.MinPrice * float64(nights)
	}
	if req.MaxPrice > 0 {
		args["priceMax"] = req.MaxPrice * float64(nights)
	}
	if codes := sources.AmenityValues("pricewin", req.Amenities); len(codes) > 0 {
		args["amenities"] = codes
	}
	r, err := c.Call(ctx, "search_hotels_live", args)
	if err != nil {
		return nil, err
	}
	m, err := priceWinPayload(r)
	if err != nil {
		return nil, err
	}
	session := text(m, "sessionId")
	var results []models.HotelResult
	var parseErr error
	for {
		if _, ok := m["hotels"]; ok {
			items, e := mapPriceWinHotels(m, req)
			if priceWinFailed(m) {
				// A failure snapshot can omit rows already received. Keep both
				// batches; the existing hotel pipeline owns deduplication.
				results = append(results, items...)
			} else {
				results = items
			}
			parseErr = e
		}
		if settled(m) {
			break
		}
		if session == "" {
			return results, errors.New("PriceWin returned neither completed results nor a session ID")
		}
		if err := pausePoll(ctx); err != nil {
			return results, err
		}
		r, err = c.Call(ctx, "poll_search_results", map[string]any{"sessionId": session, "nights": nights, "offset": 0, "limit": priceWinPageSize})
		if err != nil {
			return results, err
		}
		m, err = priceWinPayload(r)
		if err != nil {
			return results, err
		}
	}
	if m == nil {
		return results, models.ErrParseFailed
	}
	failure := sourceFailures(m, nil)
	if priceWinFailed(m) {
		return results, failure
	}
	var pager priceWinPager
	pager.advance(m, "hotels")
	more, _ := m["hasMore"].(bool)
	pageLimit := 20
	if req.MaxPages > 0 {
		pageLimit = min(req.MaxPages, pageLimit)
	}
	for page := 1; more && page < pageLimit; page++ {
		if session == "" {
			return results, errors.New("PriceWin pagination requires its session ID")
		}
		r, err = c.Call(ctx, "poll_search_results", map[string]any{"sessionId": session, "nights": nights, "offset": pager.offset, "limit": priceWinPageSize})
		if err != nil {
			return results, err
		}
		next, e := priceWinPayload(r)
		if e != nil {
			return results, e
		}
		failure = sourceFailures(next, failure)
		if !pager.advance(next, "hotels") {
			if failure != nil {
				return results, failure
			}
			return results, errors.New("PriceWin hotel pagination stalled; ranked only the received results")
		}
		// Direct listings may be repeated on every page. Keep them once.
		delete(next, "opentravelResults")
		delete(next, "opentravelIndicativeResults")
		items, e := mapPriceWinHotels(next, req)
		if e != nil {
			parseErr = e
		}
		results = append(results, items...)
		if priceWinFailed(next) {
			return results, failure
		}
		if !settled(next) {
			return results, errors.New("PriceWin pagination returned an incomplete page")
		}
		more, _ = next["hasMore"].(bool)
	}
	if more {
		return results, errors.New("PriceWin hotel pagination limit reached; ranked only the received results")
	}
	if failure != nil {
		return results, failure
	}
	return results, parseErr
}

func priceWinStay(q *models.PriceSource, m map[string]any, req HotelRequest) {
	datedQuote(q, req)
	if text(m, "checkIn") != "" || text(m, "checkOut") != "" {
		q.CheckIn, q.CheckOut = text(m, "checkIn"), text(m, "checkOut")
	}
	completeHotelOffer(q, "entire_party", 0, q.Price)
}

var priceWinHotelAmount = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
var priceWinSellerLink = regexp.MustCompile(`^https://(www\.)?price\.win/go/[A-Za-z0-9_-]+$`)

// PriceWin can list a seller in urls without any matching prices entry.
// Keep the link for inspection without creating a quote or a property ID.
func priceWinUnpricedLinks(h *models.HotelResult, row map[string]any) {
	links := maps.Clone(object(row["urls"]))
	if links == nil {
		links = make(map[string]any)
	}
	for seller, raw := range object(row["prices"]) {
		if _, ok := links[seller]; !ok {
			links[seller] = object(raw)["url"]
		}
	}
	for _, seller := range slices.Sorted(maps.Keys(links)) {
		u := link(links[seller])
		if strings.TrimSpace(seller) == "" || !(priceWinSellerLink.MatchString(u) || PriceWinComparisonURL(u)) {
			continue
		}
		h.SourceRefs = append(h.SourceRefs, models.SourceRef{Source: "pricewin", Namespace: seller, URL: u, Kind: "seller_link"})
		if h.BookingURL == "" {
			h.BookingURL = u
		}
	}
}

func mapPriceWinHotels(m map[string]any, req HotelRequest) ([]models.HotelResult, error) {
	rows, err := requireArray(m, "hotels")
	if err != nil {
		return nil, err
	}
	var hotels []models.HotelResult
	for _, value := range rows {
		row := object(value)
		if text(row, "name") == "" {
			continue
		}
		h := models.HotelResult{Name: text(row, "name"), HotelID: text(row, "id"), Address: text(row, "location"), ImageURL: link(row["imageUrl"]),
			Stars: int(number(row["stars"])), Rating: number(row["rating"]), RatingScale: number(row["ratingScale"]), ReviewCount: int(number(row["reviewCount"])), HeadlineProvider: "pricewin"}
		if h.HotelID != "" {
			h.SourceRefs = []models.SourceRef{{Source: "pricewin", Namespace: "pricewin", ID: h.HotelID, Kind: "aggregate"}}
		}
		prices := object(row["prices"])
		var invalidAmount, missingCurrency bool
		for _, seller := range slices.Sorted(maps.Keys(prices)) {
			p := object(prices[seller])
			amount := number(p["price"])
			if s, ok := p["price"].(string); ok && priceWinHotelAmount.MatchString(s) {
				amount = number(json.Number(s))
			}
			currency, _ := p["currency"].(string)
			currency = strings.TrimSpace(currency)
			if amount <= 0 || currency == "" {
				invalidAmount = invalidAmount || amount <= 0
				missingCurrency = missingCurrency || currency == ""
				continue
			}
			q := quote("pricewin", seller, text(p, "id"), link(p["url"]), amount, currency, "room_total")
			priceWinStay(&q, m, req)
			q.RateID = text(p, "rateId")
			q.TaxesFeesIncluded = boolean(p["taxesFeesIncluded"])
			q.Refundable = boolean(p["refundable"])
			q.CancellationPolicy = text(p, "cancellationPolicy")
			// A PriceWin row/offer ID is not a seller's physical-property ID.
			// Keep the original seller URL for detail routing and namespace any
			// opaque offer ID within PriceWin to avoid false cross-source merges.
			q.SourceRefs = []models.SourceRef{sourceRef("pricewin", seller, "", q.BookingURL)}
			if offerID := text(p, "id"); offerID != "" {
				q.SourceRefs = append(q.SourceRefs, models.SourceRef{Source: "pricewin", Namespace: "pricewin_" + seller, ID: offerID, URL: q.BookingURL, Kind: "quote"})
			}
			h.Sources = append(h.Sources, q)
			h.SourceRefs = append(h.SourceRefs, q.SourceRefs...)
			// The headline stays in the source's original currency and basis.
			if h.Price == 0 || h.Currency == currency && amount < h.Price || h.Currency != req.Currency && currency == req.Currency {
				h.NightlyPrice, h.TotalPrice, h.PriceScope, h.PriceDerived = q.NightlyPrice, q.TotalPrice, q.PriceScope, q.PriceDerived
				h.Price = amount
				h.Currency = currency
				h.BookingURL = q.BookingURL
				h.PriceBasis = q.PriceBasis
			}
		}
		images := []string{}
		if h.ImageURL != "" {
			images = append(images, h.ImageURL)
		}
		h.SourceDetails = []models.HotelSourceDetails{facts("pricewin", row, h.Rating, h.RatingScale, h.ReviewCount, images, nil)}
		if len(h.Sources) == 0 {
			h.PriceProvenance = models.PriceUnavailable
			h.PriceWarnings = []string{models.PriceWarningNoUsableQuote}
			if len(prices) == 0 {
				h.PriceWarnings = append(h.PriceWarnings, "pricewin_prices_missing")
			}
			if invalidAmount {
				h.PriceWarnings = append(h.PriceWarnings, "pricewin_invalid_amount")
			}
			if missingCurrency {
				h.PriceWarnings = append(h.PriceWarnings, "pricewin_currency_missing")
			}
			priceWinUnpricedLinks(&h, row)
		}
		hotels = append(hotels, h)
	}
	for _, key := range []string{"opentravelResults", "opentravelIndicativeResults"} {
		for _, value := range array(m[key]) {
			row := object(value)
			id := text(row, "propertyId")
			if id == "" || text(row, "name") == "" {
				continue
			}
			q := quote("pricewin", "OpenTravel", id, "", number(row["totalForStay"]), text(row, "currency"), "room_total")
			priceWinStay(&q, m, req)
			q.SourceRefs = []models.SourceRef{sourceRef("pricewin", "opentravel", id, "")}
			if text(row, "priceType") == "indicative" || key == "opentravelIndicativeResults" {
				q.Provenance = models.PriceEstimated
				q.Warnings = []string{"indicative_not_verified_availability"}
			}
			hotels = append(hotels, models.HotelResult{Name: text(row, "name"), HotelID: id, Address: text(row, "address"), ImageURL: link(row["mainImageUrl"]),
				Price: q.Price, Currency: q.Currency, PriceBasis: q.PriceBasis, HeadlineProvider: "pricewin",
				NightlyPrice: q.NightlyPrice, TotalPrice: q.TotalPrice, PriceScope: q.PriceScope, PriceDerived: q.PriceDerived, PriceProvenance: q.Provenance, Sources: []models.PriceSource{q}, SourceRefs: q.SourceRefs, PriceWarnings: q.Warnings})
		}
	}
	if len(rows) > 0 && len(hotels) == 0 {
		return nil, models.ErrParseFailed
	}
	return hotels, nil
}

func searchPriceWinFlights(ctx context.Context, c *mcpbridge.Client, req FlightRequest) ([]models.FlightResult, error) {
	if req.ReturnDate != "" {
		return nil, fmt.Errorf("%w: PriceWin prices two separate one-way directions; use the existing round-trip composer", ErrUnsupported)
	}
	args := map[string]any{"origin": req.Origin, "destination": req.Destination, "departureDate": req.Date, "adults": req.Adults, "cabin": req.CabinClass, "language": "en"}
	r, err := c.Call(ctx, "search_flights_live", args)
	if err != nil {
		return nil, err
	}
	m, err := priceWinPayload(r)
	if err != nil {
		return nil, err
	}
	session := text(m, "sessionId")
	var flights []models.FlightResult
	var parseErr error
	limit := priceWinFlightPageSize
	if poll := c.Tools()["poll_flight_results"]; poll != nil {
		limit = priceWinFlightLimit(poll.InputSchema)
	}
	firstPoll := true
	for {
		if _, ok := m["outboundFlights"]; ok {
			items, e := mapPriceWinFlights(m, req)
			if priceWinFailed(m) {
				// Preserve earlier offers even when the terminal failure has
				// an empty or incomplete snapshot.
				flights = append(flights, items...)
			} else if len(items) > 0 || settled(m) {
				// A processing poll can be empty while the next sites load.
				// Keep the previous snapshot for a subsequent timeout.
				flights = items
			}
			parseErr = e
		}
		if settled(m) {
			break
		}
		if session == "" {
			return flights, errors.New("PriceWin flight search has no session ID")
		}
		// Ask for the initial snapshot immediately when the start response
		// was only a session ID. Keep the normal cadence between polls.
		if !firstPoll || len(flights) > 0 {
			if err := pausePoll(ctx); err != nil {
				return flights, err
			}
		}
		firstPoll = false
		r, err = c.Call(ctx, "poll_flight_results", map[string]any{"sessionId": session, "offset": 0, "limit": limit})
		if err != nil {
			return flights, err
		}
		m, err = priceWinPayload(r)
		if err != nil {
			return flights, err
		}
	}
	failure := sourceFailures(m, nil)
	if priceWinFailed(m) {
		return flights, failure
	}
	total := int(number(m["totalOutbound"]))
	var pager priceWinPager
	pager.advance(m, "outboundFlights")
	for page := 1; pager.offset < total && page < 20; page++ {
		if session == "" {
			return flights, errors.New("PriceWin flight pagination requires its session ID")
		}
		r, err = c.Call(ctx, "poll_flight_results", map[string]any{"sessionId": session, "offset": pager.offset, "limit": limit})
		if err != nil {
			return flights, err
		}
		next, e := priceWinPayload(r)
		if e != nil {
			return flights, e
		}
		failure = sourceFailures(next, failure)
		if !pager.advance(next, "outboundFlights") {
			if failure != nil {
				return flights, failure
			}
			return flights, errors.New("PriceWin flight pagination stalled; ranked only the received results")
		}
		total = max(total, int(number(next["totalOutbound"])))
		items, e := mapPriceWinFlights(next, req)
		if e != nil {
			parseErr = e
		}
		flights = append(flights, items...)
		if priceWinFailed(next) {
			return flights, failure
		}
		if !settled(next) {
			return flights, errors.New("PriceWin flight pagination returned an incomplete page")
		}
	}
	if pager.offset < total {
		return flights, errors.New("PriceWin flight pagination limit reached; ranked only the received results")
	}
	if failure != nil {
		return flights, failure
	}
	return flights, parseErr
}

func dateTime(date, clock string) string {
	if strings.Contains(clock, "T") {
		return clock
	}
	if date == "" || clock == "" {
		return ""
	}
	return date + "T" + clock
}

func mapPriceWinFlights(m map[string]any, req FlightRequest) ([]models.FlightResult, error) {
	rows, err := requireArray(m, "outboundFlights")
	if err != nil {
		return nil, err
	}
	var flights []models.FlightResult
	for _, value := range rows {
		row := object(value)
		f := models.FlightResult{Provider: "pricewin", Duration: int(number(row["duration"])), Stops: int(number(row["stops"])), BookingURL: link(row["bookingUrl"])}
		for _, v := range array(row["legs"]) {
			leg := object(v)
			f.Legs = append(f.Legs, models.FlightLeg{DepartureAirport: models.AirportInfo{Code: text(leg, "departureAirport")}, ArrivalAirport: models.AirportInfo{Code: text(leg, "arrivalAirport")},
				DepartureTime: dateTime(text(leg, "departureDate"), text(leg, "departureTime")), ArrivalTime: dateTime(text(leg, "arrivalDate"), text(leg, "arrivalTime")),
				FlightNumber: text(leg, "flightNumber"), Airline: text(leg, "airline"), AirlineCode: flightAirlineCode(text(leg, "airlineCode"), text(leg, "flightNumber")), Duration: int(number(leg["duration"]))})
		}
		if len(f.Legs) == 0 {
			dep, arr := object(row["departure"]), object(row["arrival"])
			f.Legs = []models.FlightLeg{{DepartureAirport: models.AirportInfo{Code: text(dep, "airport"), Name: text(dep, "city")}, ArrivalAirport: models.AirportInfo{Code: text(arr, "airport"), Name: text(arr, "city")},
				DepartureTime: dateTime(text(dep, "date"), text(dep, "time")), ArrivalTime: dateTime(text(arr, "date"), text(arr, "time")), Airline: text(row, "airline"), FlightNumber: text(row, "flightNumber"), Duration: f.Duration}}
			if f.Stops > 0 {
				f.Warnings = append(f.Warnings, "intermediate_segments_not_supplied")
			}
		}
		if len(f.Legs) == 1 && f.Legs[0].AirlineCode == "" {
			f.Legs[0].AirlineCode = flightAirlineCode(text(row, "airlineCode"), f.Legs[0].FlightNumber)
		}
		if f.Legs[0].DepartureAirport.Code == "" || f.Legs[len(f.Legs)-1].ArrivalAirport.Code == "" {
			continue
		}
		offers := array(row["offers"])
		if len(offers) == 0 {
			offers = []any{row}
		}
		for _, v := range offers {
			o := object(v)
			q := quote("pricewin", first(text(o, "agent"), text(row, "agent")), first(text(o, "id"), text(row, "id")), link(o["bookingUrl"]), number(o["price"]), text(o, "currency"), "group_total")
			q.Passengers = ptr(req.Adults)
			q.Cabin = first(text(row, "cabin"), req.CabinClass)
			q.FlightLegs = append([]models.FlightLeg(nil), f.Legs...)
			q.CarryOnIncluded = boolean(o["carryOnIncluded"])
			q.CheckedBagsIncluded = optionalInt(o["checkedBagsIncluded"])
			q.Warnings = append([]string(nil), f.Warnings...)
			q.RateID = text(o, "rateId")
			if q.Price <= 0 || q.Currency == "" {
				continue
			}
			perPerson := number(o["pricePerTraveler"])
			if perPerson <= 0 {
				perPerson = q.Price / float64(req.Adults)
			}
			f.Sources = append(f.Sources, q)
			f.SourceRefs = append(f.SourceRefs, q.SourceRefs...)
			if f.Price == 0 || f.Currency == q.Currency && perPerson < f.Price {
				f.Price = perPerson
				f.Currency = q.Currency
				f.BookingURL = q.BookingURL
				f.CarryOnIncluded = q.CarryOnIncluded
				f.CheckedBagsIncluded = q.CheckedBagsIncluded
			}
		}
		if f.Price == 0 {
			f.PriceProvenance = models.PriceUnavailable
		}
		flights = append(flights, f)
	}
	return flights, checkArrayParse(len(rows), len(flights))
}
