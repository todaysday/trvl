package travelmcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
	"github.com/MikkoParkkola/trvl/internal/models"
)

type combinedOfferKey struct {
	ID       string `json:"id"`
	CheckIn  string `json:"check_in"`
	CheckOut string `json:"check_out"`
	Adults   int    `json:"adults"`
	// Always emit this field. Old, unscoped keys may contain filtered offers.
	Filters string `json:"filters"`
}

// The same dated property and party can be read by a later trvl process.
// Hash the structured key so filenames never contain property or travel data.
func combinedDetailCacheKey(key combinedOfferKey) string {
	key.Filters = combinedCanonicalFilters(key.Filters)
	data, _ := json.Marshal(key) // Only string and int fields.
	sum := sha256.Sum256(data)
	return "h_" + hex.EncodeToString(sum[:])
}

func combinedGetOffers(key combinedOfferKey) []models.PriceSource {
	var offers []models.PriceSource
	if !detailcache.Get(combinedDetailCacheKey(key), &offers) {
		return nil
	}
	return offers
}

func combinedPutOffers(key combinedOfferKey, offers []models.PriceSource) {
	if key.ID == "" || key.CheckIn == "" || key.CheckOut == "" || key.Adults < 1 {
		return
	}
	detailcache.RefreshMany(combinedOfferItem(key, offers))
}

func combinedOfferItem(key combinedOfferKey, offers []models.PriceSource) detailcache.Item {
	item := detailcache.Item{Key: combinedDetailCacheKey(key)}
	if len(offers) > 0 {
		item.Value = offers
	}
	return item
}

func combinedCacheSearchRows(rows []models.HotelResult, req HotelRequest) {
	if req.Adults < 1 {
		return
	}
	scope, err := combinedFilters(req)
	if err != nil {
		return
	}
	items := make([]detailcache.Item, 0, len(rows))
	for _, row := range rows {
		for _, ref := range row.SourceRefs {
			u, err := url.Parse(ref.URL)
			if err != nil {
				continue
			}
			m := combinedDetailPath.FindStringSubmatch(u.Path)
			if len(m) == 5 && m[2] == req.CheckIn && m[3] == req.CheckOut && m[4] == strconv.Itoa(req.Adults) {
				key := combinedOfferKey{ID: m[1], CheckIn: req.CheckIn, CheckOut: req.CheckOut, Adults: req.Adults, Filters: scope}
				items = append(items, combinedOfferItem(key, row.Sources))
			}
		}
	}
	detailcache.RefreshMany(items...)
}

// Keep unrelated tracking parameters on the original link. The search scope
// replaces any filter from a provider-rendered link, never the other way round.
func combinedScopedReference(raw, scope string) string {
	ref := combinedDetailReference(raw)
	if ref == "" {
		return ""
	}
	u, _ := url.Parse(ref)
	q := u.Query()
	if scope == "" && !q.Has("fs") {
		return ref
	}
	q.Del("fs")
	if scope != "" {
		q.Set("fs", scope)
	}
	u.RawQuery = q.Encode()
	return combinedDetailReference(u.String())
}

// A filter list identifies a set. Normalize only cache keys, preserving the
// provider's ordering (and provider inclusion/exclusion sign) on the wire.
func combinedCanonicalFilters(raw string) string {
	if raw == "" {
		return ""
	}
	filters := strings.Split(raw, ";")
	for i, filter := range filters {
		name, values, _ := strings.Cut(filter, "=")
		if name == "providers" && len(values) > 0 {
			name += "=" + values[:1]
			values = values[1:]
		} else {
			name += "="
		}
		options := strings.Split(values, ",")
		slices.Sort(options)
		filters[i] = name + strings.Join(slices.Compact(options), ",")
	}
	slices.Sort(filters)
	return strings.Join(filters, ";")
}

// A price set is only as recent as the oldest observation. Filesystem mtime
// is renewed on access, so it must never be used for a market observation.
func combinedObservedAt(offers []models.PriceSource, now time.Time) time.Time {
	var oldest time.Time
	for _, offer := range offers {
		at := offer.RetrievedAt
		if at.IsZero() || at.After(now) {
			return time.Time{}
		}
		if oldest.IsZero() || at.Before(oldest) {
			oldest = at
		}
	}
	return oldest
}
