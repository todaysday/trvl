package travelmcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strconv"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
	"github.com/MikkoParkkola/trvl/internal/models"
)

type combinedOfferKey struct {
	ID       string `json:"id"`
	CheckIn  string `json:"check_in"`
	CheckOut string `json:"check_out"`
	Adults   int    `json:"adults"`
}

// The same dated property and party can be read by a later trvl process.
// Hash the structured key so filenames never contain property or travel data.
func combinedDetailCacheKey(key combinedOfferKey) string {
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
	if key.ID == "" || key.CheckIn == "" || key.CheckOut == "" || key.Adults < 1 || len(offers) == 0 {
		return
	}
	detailcache.Put(combinedDetailCacheKey(key), offers)
}

func combinedCacheSearchRows(rows []models.HotelResult, req HotelRequest) {
	if req.Adults < 1 {
		return
	}
	items := make([]detailcache.Item, 0, len(rows))
	for _, row := range rows {
		if len(row.Sources) == 0 {
			continue
		}
		for _, ref := range row.SourceRefs {
			u, err := url.Parse(ref.URL)
			if err != nil {
				continue
			}
			m := combinedDetailPath.FindStringSubmatch(u.Path)
			if len(m) == 5 && m[2] == req.CheckIn && m[3] == req.CheckOut && m[4] == strconv.Itoa(req.Adults) {
				key := combinedOfferKey{ID: m[1], CheckIn: req.CheckIn, CheckOut: req.CheckOut, Adults: req.Adults}
				items = append(items, detailcache.Item{Key: combinedDetailCacheKey(key), Value: row.Sources})
			}
		}
	}
	detailcache.PutMany(items...)
}
