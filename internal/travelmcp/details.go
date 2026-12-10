package travelmcp

import (
	"context"
	"fmt"
)

// Details routes only to the named source and preserves its original envelope.
// No endpoint or identifier is invented when a source has no detail capability.
func Details(ctx context.Context, source, kind string, params map[string]any) (any, error) {
	if source == "pricewin" && (kind == "info" || kind == "cancellation_policy" || kind == "compare_link") {
		tool, args, err := priceWinPropertyRead(kind, params)
		if err != nil {
			return nil, err
		}
		return callHotelDetail(ctx, source, tool, args)
	}
	if kind != "prices" && kind != "rooms" && kind != "reviews" {
		return nil, ErrUnsupported
	}
	tool := ""
	args := map[string]any{}
	id, u := text(params, "id"), text(params, "url")
	if id == "" {
		id = text(params, "hotel_id")
	}
	if u == "" {
		u = text(params, "booking_url")
	}
	if source == "hotelscombined" {
		switch text(params, "namespace") {
		case combinedHotelNamespace:
			return combinedDetails(ctx, text(params, "name"), u, params)
		case "search_name":
			return combinedDetails(ctx, id, u, params)
		default:
			return nil, fmt.Errorf("%w: HotelsCombined needs a search result reference", ErrUnsupported)
		}
	}
	switch source {
	case "openbnb":
		tool = "airbnb_listing_details"
		if kind == "reviews" {
			tool = "airbnb_listing_reviews"
		}
		if id != "" {
			args["id"] = id
		}
		if u != "" {
			args["url"] = u
		}
		if id == "" && u == "" {
			return nil, fmt.Errorf("%w: OpenBNB needs its listing ID or URL", ErrUnsupported)
		}
		if kind == "reviews" {
			// Review publication dates are unrelated to booking dates. This
			// upstream rejects unknown keys and uses nextOffset, not a cursor.
			for _, key := range []string{"limit", "offset", "sortingPreference", "query", "tagName"} {
				if v, ok := params[key]; ok {
					args[key] = v
				}
			}
		} else {
			if number(params["rooms"]) > 1 {
				return nil, fmt.Errorf("%w: OpenBNB prices one listing, not multiple rooms", ErrUnsupported)
			}
			_, hasIn := params["check_in"]
			_, hasOut := params["check_out"]
			if hasIn != hasOut {
				return nil, fmt.Errorf("OpenBNB requires both check_in and check_out together")
			}
			for _, key := range []string{"infants", "pets"} {
				if v, ok := params[key]; ok {
					n := optionalInt(v)
					if n == nil || int64(*n) > 1<<53-1 {
						return nil, fmt.Errorf("OpenBNB %s must be a nonnegative whole number", key)
					}
					args[key] = *n
				}
			}
			for from, to := range map[string]string{"check_in": "checkin", "check_out": "checkout", "adults": "adults", "currency": "currency"} {
				if v, ok := params[from]; ok {
					args[to] = v
				}
			}
			if ages, ok := params["children_ages"]; ok {
				args["children"] = childCount(ages)
			}
		}
	case "ghotels":
		if number(params["rooms"]) > 1 {
			return nil, fmt.Errorf("%w: ghotels cannot price multiple rooms", ErrUnsupported)
		}
		if kind == "reviews" {
			return nil, fmt.Errorf("%w: ghotels has no review pagination tool; its detail response may include a sample", ErrUnsupported)
		}
		if id == "" {
			return nil, fmt.Errorf("%w: pass the original ghotels entity_key", ErrUnsupported)
		}
		tool = "get_hotel_details"
		args["entity_key"] = id
		for _, key := range []string{"check_in", "check_out", "adults", "currency"} {
			if v, ok := params[key]; ok {
				args[key] = v
			}
		}
		ages := params["children_ages"]
		children := childCount(ages)
		args["children"] = children
		if children > 0 {
			args["child_ages"] = ages
		}
	case "pricewin":
		if kind == "reviews" {
			return nil, fmt.Errorf("%w: PriceWin exposes no standalone reviews tool", ErrUnsupported)
		}
		// IDs from Booking and OpenTravel are not interchangeable.
		switch first(text(params, "namespace"), text(params, "seller")) {
		case "opentravel", "OpenTravel":
			tool = "get_hotel_detail"
			if id == "" {
				return nil, fmt.Errorf("%w: OpenTravel details require its original propertyId", ErrUnsupported)
			}
			args["propertyId"] = id
			args["children"] = childCount(params["children_ages"])
			if number(params["rooms"]) > 1 {
				return nil, fmt.Errorf("%w: OpenTravel detail cannot price multiple rooms", ErrUnsupported)
			}
		case "booking", "Booking.com":
			tool = "get_ota_hotel_detail"
			if u == "" {
				return nil, fmt.Errorf("%w: Booking detail requires its original property URL", ErrUnsupported)
			}
			args["propertyUrl"] = u
			if rooms, ok := params["rooms"]; ok {
				args["rooms"] = rooms
			}
			// An absent age list is optional. JSON null fails the OTA schema.
			if ages := params["children_ages"]; childCount(ages) > 0 {
				args["childAges"] = ages
			}
		default:
			return nil, fmt.Errorf("%w: PriceWin details require namespace=booking or namespace=opentravel plus the original ID", ErrUnsupported)
		}
		for from, to := range map[string]string{"check_in": "checkIn", "check_out": "checkOut", "adults": "adults"} {
			if v, ok := params[from]; ok {
				args[to] = v
			}
		}
	default:
		return map[string]any{"source": source, "capability": "unavailable", "id": id, "url": u,
			"message": "This source has no verified detail tool. Keep the returned offer, or search the same source again with exact route/date/party; a new search is a new quote."}, nil
	}
	return callHotelDetail(ctx, source, tool, args)
}

func callHotelDetail(ctx context.Context, source, tool string, args map[string]any) (any, error) {
	ctx, c, close, err := connect(ctx, source)
	if err != nil {
		return nil, err
	}
	defer close()
	r, err := c.Call(ctx, tool, args)
	if err != nil {
		return nil, err
	}
	// Unlike the property endpoints, compare_hotel_link advertises no
	// structured response schema. Never infer a verified fare from text.
	if tool == "compare_hotel_link" && len(r.Data) == 0 && r.Text != "" {
		return map[string]any{"provider_text": r.Text, "price_verified": false}, nil
	}
	return payload(r)
}

func childCount(v any) int {
	switch ages := v.(type) {
	case []int:
		return len(ages)
	case []any:
		return len(ages)
	}
	return 0
}
