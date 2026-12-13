package hotels

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
)

// A sponsored link can be an arbitrary ad redirect. Only take the actual
// entity segment of a direct Google Hotels link. Never follow the ad URL,
// extract keys from query parameters or substitute the search destination.
func sponsoredEntity(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Opaque != "" || u.RawPath != "" {
		return ""
	}
	if !((u.Scheme == "https" && (u.Host == "www.google.com" || u.Host == "google.com")) ||
		(u.Scheme == "" && u.Host == "" && strings.HasPrefix(raw, "/travel/"))) {
		return ""
	}
	key, ok := strings.CutPrefix(u.Path, "/travel/hotels/entity/")
	if !ok {
		return ""
	}
	key, _, _ = strings.Cut(key, "/")
	if !ValidGoogleEntityKey(key) {
		return ""
	}
	return key
}

func googleHasDetailRef(h models.HotelResult) bool {
	return models.IsGoogleHotelID(h.HotelID) || slices.ContainsFunc(h.SourceRefs, func(r models.SourceRef) bool {
		return r.Source == "google_hotels" && (r.Namespace == GoogleEntityNamespace && ValidGoogleEntityKey(r.ID) ||
			r.Namespace == "google_hotel_id" && models.IsGoogleHotelID(r.ID))
	})
}

func googleHasPoint(h models.HotelResult) bool {
	return h.Lat != 0 && h.Lon != 0 && h.Lat >= -90 && h.Lat <= 90 && h.Lon >= -180 && h.Lon <= 180
}

// A shared key wins over a spelling difference. Conflicting keys, name-only
// matches and nearby properties without the same name cannot share facts.
func sameGoogleListing(rpc, html models.HotelResult) bool {
	if models.IsGoogleHotelID(rpc.HotelID) {
		if models.IsGoogleHotelID(html.HotelID) && rpc.HotelID != html.HotelID {
			return false
		}
		rpc.SourceRefs = models.MergeSourceRefs(rpc.SourceRefs, []models.SourceRef{{
			Source: "google_hotels", Namespace: "google_hotel_id", ID: rpc.HotelID,
		}})
	}
	if models.IsGoogleHotelID(html.HotelID) {
		html.SourceRefs = models.MergeSourceRefs(html.SourceRefs, []models.SourceRef{{
			Source: "google_hotels", Namespace: "google_hotel_id", ID: html.HotelID,
		}})
	}
	switch models.HotelIdentityMatch(rpc, html) {
	case "property_id":
		return true
	case "name_and_coordinates":
		return googleHasPoint(rpc) && googleHasPoint(html) &&
			strings.EqualFold(strings.TrimSpace(rpc.Name), strings.TrimSpace(html.Name)) &&
			Haversine(rpc.Lat, rpc.Lon, html.Lat, html.Lon) <= .025
	}
	return false
}

func googleMissingQuoteWarning(w string) bool {
	return w == "google_price_missing" || w == "google_price_unparsed" || w == "google_currency_missing"
}

// stampGoogleList gives a listing without a quote a zero-valued source.
// Only an absent quote or a display-only RPC amount needs an estimate.
func googleNeedsHTMLQuote(h models.HotelResult, opts HotelSearchOptions) bool {
	if !googleHasDetailRef(h) || len(h.Sources) != 1 || opts.Currency == "" ||
		slices.Contains(h.PriceWarnings, "google_dates_mismatch") ||
		slices.Contains(h.PriceWarnings, "google_currency_mismatch") {
		return false
	}
	q := h.Sources[0]
	if q.Provider != "google_hotels" || q.Availability != "" || (q.MatchesRequest != nil && !*q.MatchesRequest) ||
		(q.Currency != "" && q.Currency != opts.Currency) ||
		(q.CheckIn != "" && q.CheckIn != opts.CheckIn) || (q.CheckOut != "" && q.CheckOut != opts.CheckOut) {
		return false
	}
	if q.Price <= 0 {
		return slices.ContainsFunc(h.PriceWarnings, googleMissingQuoteWarning)
	}
	return slices.Contains(q.Warnings, models.PriceWarningUnknownHotelUnit)
}

// Match both ways before changing either page. Never append a result from
// the other ranking, or let an ambiguous pair overwrite a quote.
func joinGoogleLists(rpc, html []models.HotelResult, opts HotelSearchOptions) {
	counts := make([]int, len(html))
	pairs := make([]int, len(rpc))
	for i, row := range rpc {
		pairs[i] = -1
		if !googleHasDetailRef(row) {
			continue
		}
		for j, candidate := range html {
			if sameGoogleListing(row, candidate) {
				counts[j]++
				if pairs[i] == -1 {
					pairs[i] = j
				} else {
					pairs[i] = -2
				}
			}
		}
	}
	for i, j := range pairs {
		if j < 0 || counts[j] != 1 {
			continue
		}
		r, h := &rpc[i], &html[j]
		if !googleHasDetailRef(*h) {
			h.HotelID, h.SourceRefs = r.HotelID, slices.Clone(r.SourceRefs)
		}
		if !googleNeedsHTMLQuote(*r, opts) || len(h.Sources) != 1 {
			continue
		}
		dst, src := &r.Sources[0], h.Sources[0]
		if src.Provider != "google_hotels" || !usableRoomSource(src) || src.Currency != opts.Currency ||
			src.CheckIn == "" || src.CheckOut <= src.CheckIn || src.CheckIn != opts.CheckIn || src.CheckOut != opts.CheckOut {
			continue
		}
		// An undated ad is not a nightly quote. Use the HTML amount itself,
		// never multiply the RPC display amount or claim checkout verification.
		if dst.Price <= 0 {
			*dst = src.Clone()
			dst.SourceRefs = slices.Clone(r.SourceRefs)
			dst.RequestedCheckIn, dst.RequestedCheckOut = opts.CheckIn, opts.CheckOut
			dst.PriceBasis, dst.PriceConfidence = models.PriceBasisLeadIn, models.PriceConfidenceUnverified
			r.Currency, r.PriceBasis, r.PriceConfidence, r.HeadlineProvider = src.Currency, dst.PriceBasis, dst.PriceConfidence, dst.Provider
			r.PriceWarnings = slices.DeleteFunc(r.PriceWarnings, googleMissingQuoteWarning)
		}
		r.Price, r.NightlyPrice = src.Price, src.Price
		dst.Price, dst.NightlyPrice = src.Price, src.Price
		dst.CheckIn, dst.CheckOut, dst.RetrievedAt = src.CheckIn, src.CheckOut, src.RetrievedAt
		dst.Warnings = slices.DeleteFunc(dst.Warnings, func(s string) bool { return s == models.PriceWarningUnknownHotelUnit })
		dst.Warnings = append(dst.Warnings, "google_html_nightly_estimate")
		if slices.Contains(src.Warnings, models.PriceWarningCachedSearch) && !slices.Contains(dst.Warnings, models.PriceWarningCachedSearch) {
			dst.Warnings = append(dst.Warnings, models.PriceWarningCachedSearch)
		}
	}
}

// A complementary list is optional and never takes the remaining search
// budget from the primary result. Keep strict RPC-only and HTML-only filters,
// property lookups, and multi-page requests on their original route.
func supplementGoogleList(ctx context.Context, client *batchexec.Client, query string, opts HotelSearchOptions, order string, page *parseResult) {
	if page.fallbackErr != nil || needsGoogleRPC(opts) || ctx.Err() != nil || googleListRefusal(ctx) != nil {
		return
	}
	if _, _, ok := stayDates(opts); !ok {
		return
	}
	other := opts
	if page.rpc {
		if !GoogleRPCSearch(opts) || !slices.ContainsFunc(page.Hotels, func(h models.HotelResult) bool {
			return googleNeedsHTMLQuote(h, opts)
		}) {
			return
		}
		other.DefaultSort = false
		if opts.Sort == "" && opts.SortOrder == "" {
			other.Sort, order = "price", "8"
		}
	} else {
		other.DefaultSort = true
		if !GoogleRPCSearch(other) || !slices.ContainsFunc(page.Hotels, func(h models.HotelResult) bool {
			return !googleHasDetailRef(h) && googleHasPoint(h)
		}) {
			return
		}
	}
	var key string
	var second parseResult
	if client.CacheEnabled() && GoogleRPCSearch(other) != page.rpc {
		key = googlePageKey(query, other, 0, order)
		second = cachedGoogleList(ctx, client, key, other)
	}
	if !second.cached {
		budget := 4 * time.Second
		if deadline, ok := ctx.Deadline(); ok {
			budget = min(budget, time.Until(deadline)-200*time.Millisecond)
		}
		if budget <= 0 {
			return
		}
		lookup, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		page.supplemented = true
		if page.rpc {
			second, page.supplementErr = fetchHotelPageFull(lookup, client, query, other, 0, order)
		} else {
			second, page.supplementErr = googleRPCSearchPage(lookup, client, query, other)
			second.rpc = true
		}
		if page.supplementErr != nil || len(second.Hotels) == 0 {
			return
		}
		stampGoogleList(&second)
	}
	if page.rpc {
		joinGoogleLists(page.Hotels, second.Hotels, opts)
	} else {
		joinGoogleLists(second.Hotels, page.Hotels, opts)
	}
	if key != "" && !second.cached {
		saveGoogleList(client, key, second)
	}
}
