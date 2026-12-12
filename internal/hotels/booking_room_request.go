package hotels

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// BookingRoomRequest identifies one property and the entire party. The
// storefront accepts these parameters in both search and property links:
// https://developers.booking.com/demand/docs/accommodations/search-examples
// Child ages use the same repeated age key as buildBookingSearchURL.
type BookingRoomRequest struct {
	URL          string
	CheckIn      string
	CheckOut     string
	Currency     string // defaults to USD
	Adults       int
	Rooms        int
	ChildrenAges []int
}

// FetchBookingRoomsForStay forwards the party to one property lookup. A
// request for that party is not evidence that every JSON-LD room fits it.
// Keep FetchBookingRooms for existing date-only callers.
var FetchBookingRoomsForStay = defaultFetchBookingRoomsForStay

func defaultFetchBookingRoomsForStay(ctx context.Context, req BookingRoomRequest) ([]RoomType, error) {
	if err := sources.Require(ctx, "booking"); err != nil {
		return nil, err
	}
	pageURL, err := buildBookingStayURL(req)
	if err != nil {
		return nil, err
	}
	// A missing source currency stays unknown. The
	// returned currency may differ from the storefront request.
	return fetchBookingRoomsAtURL(ctx, pageURL, "")
}

func buildBookingStayURL(req BookingRoomRequest) (string, error) {
	if !bookingHostAllowed(req.URL, bookingCookieSite) {
		return "", ErrNotBookingURL
	}
	if err := models.ValidateDateRange(req.CheckIn, req.CheckOut); err != nil {
		return "", err
	}
	if req.CheckIn == req.CheckOut {
		return "", fmt.Errorf("check_out must follow check_in")
	}
	if req.Adults < 1 || req.Rooms < 1 {
		return "", fmt.Errorf("adults and rooms must be positive")
	}
	u, err := url.Parse(req.URL)
	if err != nil {
		return "", err
	}
	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if currency == "" {
		currency = sources.RequestUSD
	}
	q := url.Values{
		"lang": {"en-us"}, "checkin": {req.CheckIn}, "checkout": {req.CheckOut},
		"selected_currency": {currency}, "group_adults": {strconv.Itoa(req.Adults)},
		"no_rooms": {strconv.Itoa(req.Rooms)}, "group_children": {strconv.Itoa(len(req.ChildrenAges))},
	}
	for _, age := range req.ChildrenAges {
		if age < 0 || age > 17 {
			return "", fmt.Errorf("child ages must be 0-17")
		}
		q.Add("age", strconv.Itoa(age))
	}
	// Drop stale search criteria, tracking tokens and fragments from the
	// original link instead of retaining two conflicting parties or dates.
	u.RawQuery, u.Fragment = q.Encode(), ""
	return u.String(), nil
}
