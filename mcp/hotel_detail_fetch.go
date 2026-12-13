package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

var (
	rentalListingDetails = hotels.RentalListingDetailsForStay

	// Keep the listing ID and recognized sites aligned with OpenBNB's normalizeListingInput.
	openBNBID            = regexp.MustCompile(`^[1-9][0-9]*$`)
	openBNBHost          = regexp.MustCompile(`^(?:(?:www[0-9]?|m)\.)?airbnb\.(?:com|ca|co\.uk|com\.au|co\.nz|co\.in|ie|fr|de|es|it|pt|nl|be|at|ch|dk|no|se|fi|is|pl|cz|hu|gr|com\.br|mx|cl|com\.ar|co\.cr|com\.co|co\.ve|com\.pe|co\.kr|jp|cn|com\.hk|com\.tw|com\.sg|com\.my|co\.id|com\.ph|co\.th|co\.za|ae|ru|com\.tr)$`)
	bookingPropertyPath  = regexp.MustCompile(`^/hotel/[a-zA-Z]{2}/[^/]+/?$`)
	combinedPropertyPath = regexp.MustCompile(`^/hotels/[^/]+-h([0-9]+)-details/[0-9]{4}-[0-9]{2}-[0-9]{2}/[0-9]{4}-[0-9]{2}-[0-9]{2}/[0-9]+adults$`)
)

func bookingPropertyURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.User == nil && hotels.IsBookingRoomsURL(raw) && bookingPropertyPath.MatchString(u.Path)
}

func priceWinOpenTravel(ref models.SourceRef) bool {
	return ref.Source == "pricewin" && (ref.Namespace == "opentravel" || ref.Namespace == "OpenTravel")
}

func openBNBPropertyID(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Scheme != "https" || !openBNBHost.MatchString(strings.ToLower(u.Host)) {
		return ""
	}
	id, ok := strings.CutPrefix(strings.TrimSuffix(u.EscapedPath(), "/"), "/rooms/")
	id = strings.TrimPrefix(id, "plus/")
	if !ok || !openBNBID.MatchString(id) {
		return ""
	}
	return id
}

// A source can carry several types of ID for the same hotel. Only a reference
// accepted by its own property endpoint can be used for a direct lookup.
func hotelDetailSupported(ref models.SourceRef) bool {
	switch ref.Kind {
	case "", "property", "hotel", "listing":
	default:
		return false
	}
	hasID := strings.TrimSpace(ref.ID) != ""
	switch strings.ToLower(ref.Source) {
	case "google_hotels":
		if ref.Namespace == googleEntityNS {
			return hotels.ValidGoogleEntityKey(ref.ID)
		}
		return (ref.Namespace == "" || ref.Namespace == "google_hotel_id") && models.IsGoogleHotelID(ref.ID) && !strings.ContainsAny(strings.TrimPrefix(ref.ID, "/g/"), "/?#% \t\r\n")
	case "booking", "booking.com":
		return (ref.Namespace == "" || ref.Namespace == "booking" || ref.Namespace == "booking.com") && bookingPropertyURL(ref.URL)
	case "agoda":
		return hotels.AgodaDetailSupported(ref)
	case "openbnb":
		if ref.Namespace != "" && ref.Namespace != "airbnb" && ref.Namespace != "airbnb_listing" {
			return false
		}
		if ref.URL == "" {
			return openBNBID.MatchString(ref.ID)
		}
		id := openBNBPropertyID(ref.URL)
		return id != "" && (!hasID || ref.ID == id)
	case "pricewin":
		switch ref.Namespace {
		case "compare_link":
			return !hasID && travelmcp.PriceWinComparisonURL(ref.URL)
		case "opentravel", "OpenTravel":
			return hasID
		case "booking", "Booking.com":
			return bookingPropertyURL(ref.URL) || !hasID && travelmcp.PriceWinSellerLink(ref.URL)
		}
	case "hotelscombined":
		u, err := url.Parse(ref.URL)
		if !hasID || err != nil || u.Scheme != "https" || u.Host != "www.hotelscombined.com" || u.User != nil || u.Fragment != "" {
			return false
		}
		match := combinedPropertyPath.FindStringSubmatch(u.Path)
		return match != nil && (ref.Namespace == "hotelscombined_hotel" && match[1] == ref.ID || ref.Namespace == "search_name")
	default:
		return hotels.RentalListingKey(ref) != ""
	}
	return false
}

const googleEntityNS = hotels.GoogleEntityNamespace

var googleEntityDetails = hotels.GoogleEntityDetails

// Infer the namespace only for validated keys from the native source.
func normalizeGoogleRef(ref *models.SourceRef) {
	if ref.Source == "google_hotels" && ref.Namespace == "" && hotels.ValidGoogleEntityKey(ref.ID) {
		ref.Namespace = googleEntityNS
	}
}

var agodaPropertyDetails = hotels.AgodaPropertyDetails

// fetchHotelDetails scopes all work to the selected acquisition channel.
// Bridge detail endpoints return one full envelope, including any extra
// room, photo and policy fields that a normalized hotel card cannot express.
func fetchHotelDetails(ctx context.Context, ref models.SourceRef, args map[string]any) (map[string]any, error) {
	if !hotelDetailSupported(ref) {
		return nil, fmt.Errorf("%w: no property detail reference for %s", travelmcp.ErrUnsupported, ref.Source)
	}
	source := strings.ToLower(ref.Source)
	if source == "booking.com" {
		source = "booking"
	}
	if err := sources.Require(ctx, source); err != nil {
		return nil, err
	}
	ctx, err := sources.With(ctx, []string{source})
	if err != nil {
		return nil, err
	}
	if hotels.RentalListingKey(ref) != "" {
		if end := argString(args, "rental_check_out"); end != "" && end != argString(args, "check_out") {
			return nil, fmt.Errorf("rental_check_out must match check_out")
		}
		facts, err := rentalListingDetails(ctx, ref, hotels.RentalDetailOptions{
			RequestedCheckOut: argString(args, "requested_check_out"),
			CheckIn:           argString(args, "check_in"), CheckOut: argString(args, "check_out"),
			Adults: argInt(args, "adults", 2), Rooms: argInt(args, "rooms", 1),
			ChildrenAges: argIntSlice(args, "children_ages"), Infants: argInt(args, "infants", 0), Pets: argInt(args, "pets", 0),
		})
		if errors.Is(err, hotels.ErrNoRentalFacts) {
			return nil, fmt.Errorf("%w: %v", travelmcp.ErrUnsupported, err)
		}
		if cost := projectRentalCost(facts); cost != nil {
			facts["cost"] = cost
		}
		return facts, err
	}
	in, out := argString(args, "check_in"), argString(args, "check_out")
	kind := "rooms"
	switch {
	case priceWinOpenTravel(ref) && argString(args, "rate_plan_id") != "":
		kind = "cancellation_policy"
		if err := models.ValidateDate(in); err != nil {
			return nil, err
		}
	case priceWinOpenTravel(ref) && in == "" && out == "":
		kind = "info"
	case source == "agoda" && in == "" && out == "":
		kind = "info"
	case source != "openbnb" || in != "" || out != "":
		if err := models.ValidateDateRange(in, out); err != nil {
			return nil, err
		}
		if source == "pricewin" && ref.Namespace == "compare_link" {
			kind = "compare_link"
		}
	}
	if source != "openbnb" && (argInt(args, "infants", 0) > 0 || argInt(args, "pets", 0) > 0) {
		return nil, fmt.Errorf("%w: infant and pet counts are only supported for OpenBNB", travelmcp.ErrUnsupported)
	}
	adults, rooms, ages := argInt(args, "adults", 2), argInt(args, "rooms", 1), argIntSlice(args, "children_ages")
	switch source {
	case "agoda":
		return agodaPropertyDetails(ctx, ref)
	case "google_hotels":
		if rooms > 1 {
			return nil, fmt.Errorf("%w: Google partner prices require one room", travelmcp.ErrUnsupported)
		}
		if ref.Namespace == googleEntityNS {
			return googleEntityDetails(ctx, ref.ID, hotels.HotelPriceOpts{CheckIn: in, CheckOut: out, Currency: sources.RequestUSD, Guests: adults, ChildrenAges: ages})
		}
		return hotels.GooglePropertyDetails(ctx, hotels.HotelPriceOpts{
			HotelID: ref.ID, CheckIn: in, CheckOut: out, Currency: sources.RequestUSD, Guests: adults, ChildrenAges: ages,
		})
	case "booking":
		rows, err := hotels.FetchBookingRoomsForStay(ctx, hotels.BookingRoomRequest{
			URL: ref.URL, CheckIn: in, CheckOut: out, Adults: adults, Rooms: rooms, ChildrenAges: ages,
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"rooms": rows, "room_occupancy_requested": true, "room_occupancy_verified": false,
			"requested_stay": map[string]any{"check_in": in, "check_out": out, "adults": adults, "rooms": rooms, "children_ages": ages, "currency": sources.RequestUSD},
			"notice":         "Booking.com received the dates, adults, room count and every child age for this property. Its JSON-LD and room descriptions do not confirm availability or allocation for that party. Preserve each offer's returned currency; a missing currency or price unit remains unknown.",
		}, nil
	}

	params := map[string]any{
		"id": ref.ID, "url": ref.URL, "namespace": ref.Namespace, "kind": ref.Kind, "name": argString(args, "name"),
		"check_in": in, "check_out": out, "adults": adults, "rooms": rooms, "children_ages": ages, "currency": sources.RequestUSD,
	}
	if source == "openbnb" {
		// An absent field lets the listing URL supply it. Sending zero
		// children or an empty date instead changes the requested stay.
		for _, key := range []string{"check_in", "check_out", "adults", "children_ages", "infants", "pets"} {
			if value, ok := args[key]; ok {
				if key == "infants" || key == "pets" {
					params[key] = value
				}
			} else {
				delete(params, key)
			}
		}
	}
	if kind == "cancellation_policy" {
		params["rate_plan_id"] = args["rate_plan_id"]
	}
	raw, err := sourceHotelDetailsFunc(ctx, source, kind, params)
	if err != nil {
		return nil, err
	}
	details, ok := raw.(map[string]any)
	if !ok || len(details) == 0 {
		return nil, models.ErrParseFailed
	}
	if details["capability"] == "unavailable" {
		return nil, travelmcp.ErrUnsupported
	}
	if err := checkHotelDetailIdentity(ref, details); err != nil {
		return nil, err
	}
	if source == "pricewin" && travelmcp.PriceWinSellerLink(ref.URL) {
		if details["found"] != true || details["ota"] != "booking" || !bookingPropertyURL(argString(details, "propertyUrl")) {
			return nil, fmt.Errorf("PriceWin did not resolve the selected link to a Booking.com property")
		}
		property, _ := details["detail"].(map[string]any)
		if raw := argString(property, "sourceUrl"); raw != "" {
			want, _ := url.Parse(argString(details, "propertyUrl"))
			actual, err := url.Parse(raw)
			if err != nil || !bookingPropertyURL(raw) || strings.TrimSuffix(actual.Path, "/") != strings.TrimSuffix(want.Path, "/") {
				return nil, fmt.Errorf("PriceWin returned a different Booking.com property for the selected link")
			}
		}
		details["price_verified"], details["room_occupancy_verified"] = false, false
		details["notice"] = "PriceWin resolved the Booking.com link. Room prices have no confirmed unit, occupancy or availability for this stay."
	}
	if kind == "cancellation_policy" && argString(details, "ratePlanId") != argString(args, "rate_plan_id") {
		return nil, fmt.Errorf("PriceWin did not confirm the selected rate plan ID")
	}
	if kind == "info" {
		property, _ := details["property"].(map[string]any)
		if argString(property, "id") != ref.ID {
			return nil, fmt.Errorf("PriceWin did not confirm the requested OpenTravel property ID")
		}
	}
	return details, nil
}

// Reject contradictory provider IDs while keeping opaque detail envelopes.
func checkHotelDetailIdentity(ref models.SourceRef, details map[string]any) error {
	var id any
	want := ref.ID
	switch strings.ToLower(ref.Source) {
	case "openbnb":
		id = details["listingId"]
		if want == "" {
			want = openBNBPropertyID(ref.URL)
		}
	case "pricewin":
		if priceWinOpenTravel(ref) {
			property, _ := details["property"].(map[string]any)
			id = property["propertyId"]
			if id == nil {
				id = details["propertyId"]
			}
		}

	}
	if id != nil && want != "" && fmt.Sprint(id) != want {
		return fmt.Errorf("%s detail returned a different property ID", ref.Source)
	}
	return nil
}
