package travelmcp

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func photoURLs(value any) []string {
	var urls []string
	for _, v := range array(value) {
		if u := link(object(v)["url"]); u != "" {
			urls = append(urls, u)
		}
	}
	return urls
}

// Keep the original structured envelope for source-specific information that
// the common hotel/room model does not express, including missing/false values.
func retainDetailEnvelope(h *models.HotelResult, source string, value map[string]any) {
	if raw, err := json.Marshal(value); err == nil {
		h.SourceDetails = append(h.SourceDetails, models.HotelSourceDetails{Source: source, Details: raw})
	}
}

func enrichOpenBNB(h models.HotelResult, m map[string]any, req HotelRequest) (models.HotelResult, error) {
	listing := object(m["listing"])
	if listing == nil || text(m, "listingId") == "" {
		return h, models.ErrParseFailed
	}
	id := text(m, "listingId")
	matched := false
	for _, ref := range h.SourceRefs {
		if ref.Source == "openbnb" && ref.ID == id {
			matched = true
		}
	}
	if !matched {
		return h, fmt.Errorf("OpenBNB detail returned a different listing ID")
	}
	u := link(m["listingUrl"])
	refs := []models.SourceRef{sourceRef("openbnb", "airbnb", id, u)}
	var amenities []string
	for _, group := range array(listing["amenities"]) {
		for _, item := range array(object(group)["amenities"]) {
			a := object(item)
			if available := boolean(a["available"]); available != nil && *available && text(a, "title") != "" {
				amenities = append(amenities, text(a, "title"))
			}
		}
	}
	images := photoURLs(listing["photos"])
	detail := facts("openbnb", listing, 0, 5, 0, images, amenities)
	h.SourceDetails = append(h.SourceDetails, detail)
	if h.Description == "" {
		h.Description = detail.Description
	}
	if h.ImageURL == "" && len(images) > 0 {
		h.ImageURL = images[0]
	}
	h.Amenities = append(h.Amenities, amenities...)
	if typ := text(listing, "buildingType"); typ != "" {
		h.PropertyType = typ
	}
	booking := object(listing["booking"])
	verified := boolean(booking["datesVerified"])
	validContext := text(booking, "source") == "airbnb_dated_quote" && text(booking, "quoteStatus") == "checked" && verified != nil && *verified &&
		text(booking, "requestedCheckin") == req.CheckIn && text(booking, "requestedCheckout") == req.CheckOut &&
		openBNBStayMatches(booking, req)
	if !validContext {
		h.PriceWarnings = append(h.PriceWarnings, "openbnb_dated_quote_not_verified")
		return h, nil
	}
	available := boolean(booking["available"])
	if available == nil {
		h.PriceWarnings = append(h.PriceWarnings, "openbnb_availability_unknown")
		return h, nil
	}
	if !*available {
		for i := range h.Sources {
			q := &h.Sources[i]
			if q.Provider == "openbnb" && q.CheckIn == req.CheckIn && q.CheckOut == req.CheckOut && q.Adults != nil && *q.Adults == req.Adults {
				q.Availability = "unavailable"
				q.Warnings = append(q.Warnings, "latest_dated_quote_unavailable")
			}
		}
		rooms := h.RoomTypes[:0]
		for _, room := range h.RoomTypes {
			if room.Source == "openbnb" && room.CheckIn == req.CheckIn && room.CheckOut == req.CheckOut && room.Adults != nil && *room.Adults == req.Adults {
				continue
			}
			rooms = append(rooms, room)
		}
		h.RoomTypes = rooms
		h.PriceWarnings = append(h.PriceWarnings, "openbnb_requested_stay_unavailable")
		return h, nil
	}
	pricing := object(booking["pricing"])
	if text(booking, "pricingStatus") != "quoted" || pricing["datesMatchPrice"] == false || text(pricing, "checkin") != req.CheckIn || text(pricing, "checkout") != req.CheckOut {
		h.PriceWarnings = append(h.PriceWarnings, "openbnb_quote_has_no_matching_price")
		return h, nil
	}
	currency := text(pricing, "currency")
	for _, code := range []string{req.Currency, text(booking, "currency"), text(booking, "requestedCurrency"), text(pricing, "requestedCurrency")} {
		if pricing["currencyMatchesRequest"] == false || (code != "" && code != currency) {
			h.PriceWarnings = append(h.PriceWarnings, "openbnb_quote_currency_mismatch")
			return h, nil
		}
	}
	amount, basis := number(pricing["stayTotal"]), models.PriceBasisRoomTotal
	if amount <= 0 {
		amount, basis = number(pricing["displayedNightlyRate"]), models.PriceBasisRoomNightly
	}
	if amount <= 0 || currency == "" {
		h.PriceWarnings = append(h.PriceWarnings, "openbnb_quote_has_no_usable_price")
		return h, nil
	}
	q := quote("openbnb", "Airbnb", id, u, amount, currency, basis)
	datedQuote(&q, req)
	q.Infants, q.Pets = req.Infants, req.Pets
	completeHotelOffer(&q, "entire_party", number(pricing["displayedNightlyRate"]), number(pricing["stayTotal"]))
	q.SourceRefs, q.Availability, q.PriceConfidence = refs, "available", models.PriceConfidenceRoomLevel
	q.CancellationPolicy = text(object(booking["cancellationPolicy"]), "summary")
	q.Warnings = append(stringsList(pricing["notes"]), stringsList(booking["notes"])...)
	if checked, err := time.Parse(time.RFC3339Nano, text(booking, "checkedAt")); err == nil {
		q.RetrievedAt = checked
	}
	q.ChargeStatus, q.TaxesFeesIncluded = openBNBCharges(pricing)
	h.Sources = append(h.Sources, q)
	room := models.Room{Name: first(text(listing, "title"), h.Name), Source: "openbnb", Provider: "Airbnb", ProviderURL: u, SourceRefs: refs,
		Price: amount, Currency: q.Currency, PriceBasis: basis, PriceConfidence: q.PriceConfidence, MaxGuests: int(number(listing["personCapacity"])),
		CheckIn: q.CheckIn, CheckOut: q.CheckOut, RequestedCheckIn: q.RequestedCheckIn, RequestedCheckOut: q.RequestedCheckOut,
		Adults: q.Adults, ChildrenAges: q.ChildrenAges, Rooms: q.Rooms, TaxesFeesIncluded: q.TaxesFeesIncluded, CancellationPolicy: q.CancellationPolicy,
		ChargeStatus: q.ChargeStatus, Description: detail.Description, Amenities: amenities}
	room.NightlyPrice, room.TotalPrice, room.PriceScope, room.PriceDerived = q.NightlyPrice, q.TotalPrice, q.PriceScope, q.PriceDerived
	h.RoomTypes = append(h.RoomTypes, room)
	return h, nil
}

func enrichOpenTravel(h models.HotelResult, m map[string]any, req HotelRequest) (models.HotelResult, error) {
	property := object(m["property"])
	id := text(property, "propertyId")
	matched := false
	for _, ref := range h.SourceRefs {
		if ref.Source == "pricewin" && ref.Namespace == "opentravel" && ref.ID == id && id != "" {
			matched = true
		}
	}
	if !matched {
		return h, fmt.Errorf("OpenTravel detail returned a different property ID")
	}
	rows, err := requireArray(m, "roomTypes")
	if err != nil {
		return h, err
	}
	images, amenities := stringsList(property["photos"]), stringsList(property["facilities"])
	h.SourceDetails = append(h.SourceDetails, facts("pricewin", property, 0, 0, 0, images, amenities))
	if h.Description == "" {
		h.Description = text(property, "description")
	}
	if h.Address == "" {
		h.Address = text(property, "address")
	}
	propertyRefs := []models.SourceRef{sourceRef("pricewin", "opentravel", id, link(m["bookingUrl"]))}
	validContext := text(m, "checkIn") == req.CheckIn && text(m, "checkOut") == req.CheckOut && int(number(m["adults"])) == req.Adults
	for _, v := range rows {
		row := object(v)
		amount, currency := number(row["totalPrice"]), text(row, "currency")
		if text(row, "id") == "" || text(row, "title") == "" || amount <= 0 || currency == "" {
			continue
		}
		q := quote("pricewin", "OpenTravel", id, link(m["bookingUrl"]), amount, currency, models.PriceBasisRoomTotal)
		datedQuote(&q, req)
		q.SourceRefs = append(propertyRefs, models.SourceRef{Source: "pricewin", Namespace: "opentravel_room", ID: text(row, "id"), Kind: "room"})
		q.RateID = text(row, "ratePlanId")
		q.CheckIn, q.CheckOut = text(m, "checkIn"), text(m, "checkOut")
		q.Adults = ptr(int(number(m["adults"])))
		completeHotelOffer(&q, "per_room", 0, amount)
		if validContext && number(row["availableCount"]) > 0 && number(row["adultsMax"]) >= float64(req.Adults) && number(row["childrenMax"]) >= float64(len(req.ChildrenAges)) {
			q.Availability, q.PriceConfidence = "available", models.PriceConfidenceRoomLevel
		} else {
			q.Warnings = append(q.Warnings, "room_context_or_availability_not_confirmed")
			q.Availability = "unknown"
		}
		if len(req.ChildrenAges) > 0 {
			q.Warnings = append(q.Warnings, "source_prices_child_count_without_ages")
		}
		h.Sources = append(h.Sources, q)
		h.RoomTypes = append(h.RoomTypes, models.Room{Name: text(row, "title"), Source: "pricewin", Provider: "OpenTravel", ProviderURL: q.BookingURL,
			SourceRefs: q.SourceRefs, RateID: q.RateID, Price: amount, TotalPrice: amount, NightlyPrice: q.NightlyPrice, PriceScope: q.PriceScope, PriceDerived: q.PriceDerived, Currency: currency, PriceBasis: q.PriceBasis, PriceConfidence: q.PriceConfidence,
			CheckIn: q.CheckIn, CheckOut: q.CheckOut, RequestedCheckIn: q.RequestedCheckIn, RequestedCheckOut: q.RequestedCheckOut, Adults: q.Adults, ChildrenAges: q.ChildrenAges, Rooms: q.Rooms,
			Description: text(row, "description"), Amenities: stringsList(row["facilities"])})
	}
	return h, nil
}
