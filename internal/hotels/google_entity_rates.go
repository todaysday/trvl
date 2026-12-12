// Google Hotels AtySUc rate and cancellation slots adapted from the MIT-licensed
// ghotels parsing/detail.py and parsing/cancellation.py at a8b14c0.
package hotels

import (
	"cmp"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// Keep the rate, room and policy together. A seller-level badge is not
// evidence that the cheapest plan permits cancellation.
type googleEntityRate struct {
	price  models.ProviderPrice
	room   string
	policy map[string]any
}

func googleEntityRates(entry []any, currency, checkIn string) ([]models.ProviderPrice, map[string]any) {
	providers, _ := googleRPCAt(entry, 6, 2, 2).([]any)
	best := map[string]googleEntityRate{}
	for _, raw := range providers {
		p, _ := raw.([]any)
		name := strings.TrimSpace(googleRPCText(p, 0, 0))
		if name == "" {
			continue
		}
		key := strings.ToLower(name)
		for _, candidate := range p[1:] {
			rooms, _ := candidate.([]any)
			if googleRPCText(rooms, 0, 0) == "" {
				continue
			}
			for _, room := range rooms {
				roomName := googleRPCText(room, 0)
				plans, _ := googleRPCAt(room, 2).([]any)
				if roomName == "" {
					continue
				}
				for _, rate := range plans {
					// Header integers are often seller IDs. Only the dedicated
					// nightly-price slot proves a rate, including sub-$20 rooms.
					amount := googleRPCNumber(rate, 4, 4)
					if !(amount > 0 && amount <= 100000) || math.Trunc(amount) != amount {
						continue
					}
					if current := best[key].price.Price; current > 0 && amount >= current {
						continue
					}
					link := googleEntityOfferURL(googleRPCText(rate, 0))
					if link == "" {
						link = googleEntityOfferURL(googleRPCText(p, 0, 2))
					}
					price := models.ProviderPrice{
						Provider: name, Price: amount, NightlyPrice: amount, Currency: currency,
						ProviderURL: link, LinkDurability: ClassifyLinkDurability(link),
						PriceBasis: models.PriceBasisRoomNightly, PriceConfidence: models.PriceConfidenceUnverified,
					}
					policy := googleEntityCancellation(googleRPCAt(rate, 2), checkIn, &price)
					best[key] = googleEntityRate{price: price, room: roomName, policy: policy}
				}
			}
			break
		}
	}
	rates := make([]models.ProviderPrice, 0, len(best))
	terms := map[string]any{}
	for _, r := range best {
		rates = append(rates, r.price)
		terms[r.price.Provider] = map[string]any{"room_name": r.room, "cancellation": r.policy}
	}
	slices.SortFunc(rates, func(a, b models.ProviderPrice) int {
		if n := cmp.Compare(a.Price, b.Price); n != 0 {
			return n
		}
		return cmp.Compare(a.Provider, b.Provider)
	})
	return rates, terms
}

func googleEntityOfferURL(path string) string {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.Contains(path, "\\") || isDeadRentalRedirect(path) {
		return ""
	}
	u, err := url.Parse(path)
	if err != nil || u.IsAbs() || u.Host != "" || u.User != nil {
		return ""
	}
	return "https://www.google.com" + path
}

func googleEntityCancellation(slot any, checkIn string, price *models.ProviderPrice) map[string]any {
	free, ok := googleRPCAt(slot, 0).(bool)
	if !ok {
		return map[string]any{"kind": "unknown"}
	}
	if !free {
		return map[string]any{"kind": "non_refundable", "description": "Non-refundable"}
	}
	price.FreeCancellation = &free
	date := strings.TrimSpace(googleRPCText(slot, 1))
	if date == "" {
		return map[string]any{"kind": "free", "description": "Free cancellation"}
	}
	price.FreeCancellationUntil = strings.TrimSpace(date + " " + googleRPCText(slot, 2))
	policy := map[string]any{"kind": "free_until", "description": "Free cancellation until " + price.FreeCancellationUntil}
	if deadline := googleEntityDeadline(date, checkIn); deadline != "" {
		policy["free_until"] = deadline
	}
	return policy
}

// Yearless deadlines are relative to check-in, never the machine clock.
// Preserve Google's raw day and clock even when the date cannot be parsed.
func googleEntityDeadline(raw, checkIn string) string {
	parts := strings.Fields(strings.ReplaceAll(raw, ",", " "))
	if len(parts) != 2 && len(parts) != 3 {
		return ""
	}
	if strings.EqualFold(parts[0], "Sept") {
		parts[0] = "Sep"
	}
	arrival, err := time.Parse(time.DateOnly, checkIn)
	yearless := len(parts) == 2
	if yearless {
		if err != nil {
			return ""
		}
		parts = append(parts, strconv.Itoa(arrival.Year()))
	}
	for _, layout := range []string{"Jan 2 2006", "January 2 2006"} {
		date, err := time.Parse(layout, strings.Join(parts, " "))
		if err != nil {
			continue
		}
		if yearless && date.After(arrival.AddDate(0, 0, 7)) {
			parts[2] = strconv.Itoa(arrival.Year() - 1)
			date, err = time.Parse(layout, strings.Join(parts, " "))
			if err != nil {
				return ""
			}
		}
		return date.Format(time.DateOnly)
	}
	return ""
}
