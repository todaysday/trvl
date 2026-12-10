package travelmcp

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// PriceWinComparisonURL accepts a direct or shared hotel link. PriceWin
// resolves the link, so the bridge must not act as an arbitrary URL fetcher.
func PriceWinComparisonURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Scheme != "https" || u.Host != u.Hostname() ||
		strings.Trim(u.Path, "/") == "" || strings.ContainsAny(raw, " \t\r\n\\") {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, site := range []string{"booking.com", "agoda.com", "traveloka.com", "trip.com", "hotels.com", "airbnb.com"} {
		if host == site || strings.HasSuffix(host, "."+site) {
			return true
		}
	}
	return false
}

// Keep the three opt-in reads separate from ordinary room and price lookups.
// These endpoints have distinct input schemas and no currency selector.
func priceWinPropertyRead(kind string, params map[string]any) (string, map[string]any, error) {
	in, out := text(params, "check_in"), text(params, "check_out")
	if kind == "compare_link" {
		raw := text(params, "url")
		if !PriceWinComparisonURL(raw) {
			return "", nil, fmt.Errorf("expected a supported HTTPS hotel link")
		}
		if err := models.ValidateDateRange(in, out); err != nil {
			return "", nil, err
		}
		if in == out {
			return "", nil, fmt.Errorf("check_out must follow check_in")
		}
		if number(params["rooms"]) > 1 {
			return "", nil, fmt.Errorf("%w: PriceWin comparison cannot price multiple rooms", ErrUnsupported)
		}
		args := map[string]any{"url": raw, "checkIn": in, "checkOut": out}
		if adults, ok := params["adults"]; ok {
			args["adults"] = adults
		}
		if ages := params["children_ages"]; childCount(ages) > 0 {
			args["childAges"] = ages
		}
		return "compare_hotel_link", args, nil
	}

	ns, id := text(params, "namespace"), text(params, "id")
	if (ns != "opentravel" && ns != "OpenTravel") || strings.TrimSpace(id) == "" {
		return "", nil, fmt.Errorf("%w: PriceWin needs the original OpenTravel propertyId", ErrUnsupported)
	}
	if kind == "info" {
		return "get_hotel_info", map[string]any{"propertyId": id}, nil
	}
	rate := text(params, "rate_plan_id")
	if kind != "cancellation_policy" || strings.TrimSpace(rate) == "" {
		return "", nil, fmt.Errorf("expected the selected OpenTravel rate_plan_id")
	}
	if err := models.ValidateDate(in); err != nil {
		return "", nil, err
	}
	return "get_cancellation_policy", map[string]any{
		"propertyId": id, "checkInDate": in, "ratePlanId": rate,
	}, nil
}
