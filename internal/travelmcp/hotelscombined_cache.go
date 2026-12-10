package travelmcp

import (
	"encoding/json"
	"io"
	"net"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

const combinedOfferTTL = 20 * time.Minute
const combinedOfferCacheLimit = 512

type combinedOfferKey struct {
	ID       string `json:"id"`
	CheckIn  string `json:"check_in"`
	CheckOut string `json:"check_out"`
	Adults   int    `json:"adults"`
}

type combinedOfferEntry struct {
	offers  []models.PriceSource
	expires time.Time
}

type combinedOfferCache struct {
	mu      sync.Mutex
	entries map[combinedOfferKey]combinedOfferEntry
}

var combinedOffers = combinedOfferCache{entries: make(map[combinedOfferKey]combinedOfferEntry)}

func (c *combinedOfferCache) get(key combinedOfferKey, now time.Time) []models.PriceSource {
	if offers, ok := combinedSharedCache("get", key, nil); ok {
		return offers
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok || !now.Before(entry.expires) {
		delete(c.entries, key)
		return nil
	}
	return cloneCombinedOffers(entry.offers)
}

func (c *combinedOfferCache) put(key combinedOfferKey, offers []models.PriceSource, now time.Time) {
	if key.ID == "" || key.CheckIn == "" || key.CheckOut == "" || key.Adults < 1 || len(offers) == 0 {
		return
	}
	if _, ok := combinedSharedCache("put", key, offers); ok {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[combinedOfferKey]combinedOfferEntry)
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= combinedOfferCacheLimit {
		var oldest combinedOfferKey
		var expiry time.Time
		for k, entry := range c.entries {
			if expiry.IsZero() || entry.expires.Before(expiry) {
				oldest, expiry = k, entry.expires
			}
		}
		delete(c.entries, oldest)
	}
	c.entries[key] = combinedOfferEntry{offers: cloneCombinedOffers(offers), expires: now.Add(combinedOfferTTL)}
}

// The gateway may host the cache in memory across short-lived trvl processes.
func combinedSharedCache(op string, key combinedOfferKey, offers []models.PriceSource) ([]models.PriceSource, bool) {
	path := os.Getenv("TRVL_HC_CACHE_SOCKET")
	if path == "" {
		return nil, false
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err != nil {
		return nil, false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	req := struct {
		Op     string               `json:"op"`
		Key    combinedOfferKey     `json:"key"`
		Offers []models.PriceSource `json:"offers,omitempty"`
	}{op, key, offers}
	if json.NewEncoder(conn).Encode(req) != nil {
		return nil, false
	}
	var response struct {
		OK     bool                 `json:"ok"`
		Offers []models.PriceSource `json:"offers"`
	}
	if json.NewDecoder(io.LimitReader(conn, 1<<20)).Decode(&response) != nil || !response.OK {
		return nil, false
	}
	return response.Offers, true
}

func cloneCombinedOffers(offers []models.PriceSource) []models.PriceSource {
	cloned := make([]models.PriceSource, len(offers))
	for i := range offers {
		cloned[i] = offers[i].Clone()
	}
	return cloned
}

func combinedCacheSearchRows(rows []models.HotelResult, req HotelRequest, now time.Time) {
	for _, row := range rows {
		for _, ref := range row.SourceRefs {
			u, err := url.Parse(ref.URL)
			if err != nil {
				continue
			}
			m := combinedDetailPath.FindStringSubmatch(u.Path)
			if len(m) == 5 && m[2] == req.CheckIn && m[3] == req.CheckOut && m[4] == strconv.Itoa(req.Adults) {
				combinedOffers.put(combinedOfferKey{ID: m[1], CheckIn: req.CheckIn, CheckOut: req.CheckOut, Adults: req.Adults}, row.Sources, now)
			}
		}
	}
}
