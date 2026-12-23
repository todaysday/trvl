package travelmcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/detailcache"
	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/net/html"
)

var combinedDetailPath = regexp.MustCompile(`^/hotels/[^/]+-h([0-9]+)-details/([0-9]{4}-[0-9]{2}-[0-9]{2})/([0-9]{4}-[0-9]{2}-[0-9]{2})/([0-9]+)adults$`)

type combinedAmenity struct {
	Code string `json:"code"`
	Name string `json:"localizedName"`
}

type combinedAmenityCategory struct {
	Name      string            `json:"localizedName"`
	Amenities []combinedAmenity `json:"amenities"`
}

// combinedDetailReference accepts only a same-origin property link returned by HC.
func combinedDetailReference(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || len(raw) > 4096 {
		return ""
	}
	if u.Host == "" && u.Scheme == "" {
		u.Scheme = "https"
		u.Host = "www.hotelscombined.com"
	}
	if u.Scheme != "https" || u.Host != "www.hotelscombined.com" || !combinedDetailPath.MatchString(u.Path) {
		return ""
	}
	return u.String()
}

func combinedDetails(ctx context.Context, name, sourceURL string, params map[string]any) (any, error) {
	if !Enabled("hotelscombined") {
		return nil, ErrNotConfigured
	}
	return combinedReadDetails(ctx, name, sourceURL, params, combinedFetchRendered)
}

func combinedReadDetails(ctx context.Context, name, sourceURL string, params map[string]any, fetch func(context.Context, string, string) (string, error)) (any, error) {
	detailURL := combinedDetailReference(sourceURL)
	if detailURL == "" {
		return nil, errors.New("invalid HotelsCombined detail reference")
	}
	u, _ := url.Parse(detailURL)
	match := combinedDetailPath.FindStringSubmatch(u.Path)
	byID := text(params, "namespace") == combinedHotelNamespace
	if byID && match[1] != firstCombinedID(params) {
		return nil, errors.New("HotelsCombined property ID does not match its detail link")
	}
	checkIn, checkOut := text(params, "check_in"), text(params, "check_out")
	in, e1 := time.Parse("2006-01-02", checkIn)
	out, e2 := time.Parse("2006-01-02", checkOut)
	if e1 != nil || e2 != nil || !out.After(in) {
		return nil, errors.New("HotelsCombined details require valid stay dates")
	}
	adults := int(number(params["adults"]))
	if adults < 1 {
		adults = 2
	}
	if int(number(params["rooms"])) > 1 || childCount(params["children_ages"]) > 0 {
		return nil, errors.New("HotelsCombined supports one room without children")
	}
	if match[2] != checkIn || match[3] != checkOut || match[4] != strconv.Itoa(adults) {
		return nil, errors.New("HotelsCombined reference does not match requested stay")
	}
	if !byID && strings.TrimSpace(name) == "" || len(name) > 200 {
		return nil, errors.New("invalid HotelsCombined hotel name")
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(query["fs"]) > 1 {
		return nil, errors.New("invalid HotelsCombined detail query")
	}
	filter, err := combinedParseOfferFilter(query.Get("fs"))
	if err != nil {
		return nil, err
	}
	key := combinedOfferKey{ID: match[1], CheckIn: checkIn, CheckOut: checkOut, Adults: adults, Filters: query.Get("fs")}
	policy := detailcache.PricePolicyFrom(ctx)
	// Stale prices are a last resort only on provider errors. Never revive a
	// missing/expired card or replace a successful no-match or ID mismatch.
	unavailable := func(details map[string]any) bool {
		details["search_offers_status"] = "search_unavailable"
		if !policy.StaleIfError {
			return false
		}
		offers := filter.selectOffers(combinedGetOffers(key))
		if combinedObservedAt(offers, time.Now()).IsZero() {
			return false
		}
		combinedAttachOffers(details, offers, "stale_if_error")
		return true
	}
	body, err := fetch(ctx, detailURL, "overviewSection")
	if err != nil {
		fallback := map[string]any{"source": "hotelscombined", "hotel_id": match[1], "url": detailURL, "offers_status": "unavailable"}
		if unavailable(fallback) {
			return fallback, nil
		}
		return nil, err
	}
	details, err := combinedParseDetails(strings.NewReader(body), match[1], name, detailURL)
	if err != nil {
		return nil, err
	}
	filter.applyToDetails(details)
	name = text(details, "name")
	if !policy.ForceRefresh && policy.MaxAge > 0 {
		offers := filter.selectOffers(combinedGetOffers(key))
		now := time.Now()
		if policy.Fresh(combinedObservedAt(offers, now), now) {
			combinedAttachOffers(details, offers, "cached")
			return details, nil
		}
	}
	searchURL := combinedPropertySearchReference(detailURL)
	if searchURL == "" {
		details["search_offers_status"] = "search_reference_unavailable"
		return details, nil
	}
	searchBody, err := fetch(ctx, searchURL, "primary-price")
	if err != nil {
		unavailable(details)
		return details, nil
	}
	req := HotelRequest{CheckIn: checkIn, CheckOut: checkOut, Adults: adults, Rooms: 1}
	rows, err := combinedParseHTML(strings.NewReader(searchBody), searchURL, req)
	if err != nil {
		unavailable(details)
		return details, nil
	}
	offers := combinedSearchOffersForID(rows, match[1], name)
	matched := filter.selectOffers(offers)
	// Even an empty or oversized result supersedes the last observation.
	combinedPutOffers(key, matched)
	if len(matched) == 0 {
		details["search_offers_status"] = "no_matching_offers"
		if len(offers) == 0 {
			details["search_offers_status"] = "property_not_found"
		}
	} else {
		combinedAttachOffers(details, matched, "observed")
	}
	return details, nil
}

func combinedAttachOffers(details map[string]any, offers []models.PriceSource, status string) {
	now := time.Now()
	if at := combinedObservedAt(offers, now); !at.IsZero() {
		details["price_verified_at"] = at.UTC().Format(time.RFC3339Nano)
		details["cache_age_seconds"] = int64(now.Sub(at) / time.Second)
	}
	notice := "price_verified_at records when the search price was observed. Room availability and final booking terms are not confirmed."
	for i := range offers {
		offers[i].Freshness = models.ClassifyFreshness("hotelscombined", offers[i].RetrievedAt, now)
	}
	if status == "stale_if_error" {
		notice = "Refresh failed. These stale historical prices must not be used as current rates. " + notice
		for i := range offers {
			offers[i].Freshness = models.FreshnessStale
			offers[i].Warnings = append(offers[i].Warnings, "hotelscombined_stale_after_refresh_error")
		}
	}
	details["search_offers"] = offers
	details["search_offers_status"] = status
	details["search_offers_note"] = notice
}

type combinedOfferFilter struct {
	sites            []string
	exclude          bool
	freeCancellation bool
}

var combinedFilterPattern = regexp.MustCompile(`^(stars|extendedrating|freebies|amenities|property-type|ambiance|deals|providers|price)=[a-zA-Z0-9:.,_~-]+$`)

// Accept only the fs controls sent by combinedSearchOptions. Recheck
// observable rate terms locally even if HC relaxes the original filter.
func combinedParseOfferFilter(scope string) (combinedOfferFilter, error) {
	var f combinedOfferFilter
	if scope == "" {
		return f, nil
	}
	seen := map[string]bool{}
	for part := range strings.SplitSeq(scope, ";") {
		name, values, _ := strings.Cut(part, "=")
		if !combinedFilterPattern.MatchString(part) || seen[name] {
			return f, errors.New("invalid HotelsCombined offer filter")
		}
		seen[name] = true
		switch name {
		case "price":
			bounds := strings.Split(values, "-")
			if len(bounds) != 2 {
				return f, errors.New("invalid HotelsCombined price filter")
			}
			lo, err1 := strconv.ParseUint(bounds[0], 10, 31)
			hi, err2 := strconv.ParseUint(bounds[1], 10, 31)
			if err1 != nil || err2 != nil || hi < lo {
				return f, errors.New("invalid HotelsCombined price filter")
			}
		case "providers":
			if values[0] != '~' && values[0] != '-' {
				return f, errors.New("invalid HotelsCombined seller filter")
			}
			f.exclude = values[0] == '-'
			for site := range strings.SplitSeq(values[1:], ",") {
				if !combinedSiteCode.MatchString(site) {
					return f, errors.New("invalid HotelsCombined seller code")
				}
				f.sites = append(f.sites, combinedSellerKey(site))
			}
		case "freebies":
			f.freeCancellation = slices.Contains(strings.Split(values, ","), "freecancellation")
		}
	}
	return f, nil
}

func combinedSellerKey(s string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".com")
}

func (f combinedOfferFilter) accepts(seller string, refundable bool) bool {
	if f.freeCancellation && !refundable {
		return false
	}
	if len(f.sites) == 0 {
		return true
	}
	key := combinedSellerKey(seller)
	return key != "" && slices.Contains(f.sites, key) != f.exclude
}

func (f combinedOfferFilter) selectOffers(offers []models.PriceSource) []models.PriceSource {
	return slices.DeleteFunc(offers, func(q models.PriceSource) bool {
		return !f.accepts(q.Seller, q.Refundable != nil && *q.Refundable)
	})
}

func (f combinedOfferFilter) applyToDetails(details map[string]any) {
	if len(f.sites) == 0 && !f.freeCancellation {
		return
	}
	// Raw rates text mixes sellers and cannot be attributed to a single offer.
	delete(details, "rates")
	offers, _ := details["offers"].([]map[string]string)
	filtered := slices.DeleteFunc(offers, func(offer map[string]string) bool {
		return !f.accepts(offer["seller"], combinedFreeCancellation(offer["conditions"]))
	})
	details["offers"] = filtered
	if len(offers) > 0 && len(filtered) == 0 {
		details["offers_status"] = "no_matching_offers"
	}
}

func firstCombinedID(params map[string]any) string {
	if id := text(params, "id"); id != "" {
		return id
	}
	return text(params, "hotel_id")
}

func combinedSearchOffersForID(rows []models.HotelResult, id, name string) []models.PriceSource {
	var nameMatch []models.PriceSource
	matches := 0
	for _, row := range rows {
		if strings.TrimSpace(name) != "" && strings.EqualFold(strings.TrimSpace(row.Name), strings.TrimSpace(name)) {
			// Count same-name rows with other IDs as well. Their presence
			// makes an unlinked card ambiguous on a pinned property page.
			matches++
			if len(row.SourceRefs) == 0 {
				nameMatch = row.Sources
			}
		}
		for _, ref := range row.SourceRefs {
			parsed, _ := url.Parse(ref.URL)
			if parsed == nil {
				continue
			}
			found := combinedDetailPath.FindStringSubmatch(parsed.Path)
			if len(found) > 1 && found[1] == id {
				return row.Sources
			}
		}
	}
	if matches == 1 {
		return nameMatch
	}
	return nil
}

// The search and details paths share the hotel ID and stay; only the suffix differs.
func combinedPropertySearchReference(detailURL string) string {
	validated := combinedDetailReference(detailURL)
	if validated == "" {
		return ""
	}
	u, _ := url.Parse(validated)
	parts := strings.Split(u.Path, "/")
	parts[2] = strings.TrimSuffix(parts[2], "-details")
	u.Path = strings.Join(parts, "/")
	scope := u.Query().Get("fs")
	u.RawPath, u.RawQuery = "", ""
	if scope != "" {
		u.RawQuery = url.Values{"fs": {scope}}.Encode()
	}
	return u.String()
}

func combinedParseDetails(r io.Reader, id, name, detailURL string) (map[string]any, error) {
	doc, err := html.Parse(io.LimitReader(r, 4<<20))
	if err != nil {
		return nil, err
	}
	sections := map[string]string{}
	photos := []string{}
	offers := []map[string]string{}
	verifiedName := ""
	var embeddedPhotos []string
	var amenityCategories []combinedAmenityCategory
	var walk func(*html.Node, string)
	walk = func(n *html.Node, section string) {
		if n.Type == html.ElementNode {
			if n.Data == "script" && combinedAttr(n, "id") == "jsonData_R9DataStorage" && n.FirstChild != nil {
				var payload struct {
					ServerData struct {
						HotelDetailsData struct {
							Hotel struct {
								Amenities struct {
									Categories []combinedAmenityCategory `json:"categories"`
								} `json:"amenities"`
								Photos []struct {
									ImageSrc string `json:"imageSrc"`
								} `json:"photos"`
							} `json:"hotel"`
						} `json:"HotelDetailsData"`
					} `json:"serverData"`
				}
				if json.Unmarshal([]byte(n.FirstChild.Data), &payload) == nil {
					amenityCategories = payload.ServerData.HotelDetailsData.Hotel.Amenities.Categories
					for _, image := range payload.ServerData.HotelDetailsData.Hotel.Photos {
						if photo := combinedPhotoURL(image.ImageSrc); photo != "" {
							embeddedPhotos = append(embeddedPhotos, photo)
						}
					}
				}
			}
			if id := combinedAttr(n, "id"); id == "overviewSection" || id == "amenitiesSection" || id == "policiesSection" || id == "locationSection" || id == "ratesSection" || id == "reviewsSection" || id == "sleepingArrangementsSection" || id == "similarHotelsSection" {
				section = id
				v := strings.TrimSpace(combinedText(n))
				if len([]rune(v)) > 12000 {
					v = string([]rune(v)[:12000])
				}
				sections[id] = v
			}
			if section == "overviewSection" && n.Data == "h1" {
				verifiedName = strings.TrimSpace(combinedText(n))
			}
			if section == "ratesSection" && n.Data == "a" && len(offers) < 100 {
				href := combinedAttr(n, "href")
				parsed, e := url.Parse(href)
				if e == nil && parsed.Host == "" && parsed.Scheme == "" && parsed.Path == "/book/hotel" && parsed.RawQuery != "" {
					seller, description, room, priceType := "", "", "", ""
					var conditions []string
					for p := n.Parent; p != nil && p != doc; p = p.Parent {
						if combinedAttr(p, "role") == "button" && description == "" {
							description = strings.TrimSpace(combinedText(p))
							var scan func(*html.Node)
							scan = func(node *html.Node) {
								if node.Type == html.ElementNode {
									classes := strings.Fields(combinedAttr(node, "class"))
									for _, class := range classes {
										switch class {
										case "c5NJT-row-description":
											room = strings.TrimSpace(combinedText(node))
										case "BZag-freebie", "BZag-no-freebies":
											conditions = append(conditions, strings.TrimSpace(combinedText(node)))
										case "vXg0-price-type":
											priceType = strings.TrimSpace(combinedText(node))
										}
									}
								}
								for c := node.FirstChild; c != nil; c = c.NextSibling {
									scan(c)
								}
							}
							scan(p)
						}
						if combinedAttr(p, "role") == "group" && combinedAttr(p, "aria-label") != "" {
							seller = combinedAttr(p, "aria-label")
							break
						}
					}
					offers = append(offers, map[string]string{"seller": seller, "price": strings.TrimSpace(combinedText(n)), "room": room, "conditions": strings.Join(conditions, "; "), "price_type": priceType, "details": description, "url": "https://www.hotelscombined.com" + href})
				}
			}
			if section == "overviewSection" && n.Data == "img" && len(photos) < 100 {
				if photo := combinedPhotoURL(combinedAttr(n, "src")); photo != "" {
					photos = append(photos, photo)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, section)
		}
	}
	walk(doc, "")
	if verifiedName == "" || name != "" && !strings.EqualFold(verifiedName, name) {
		return nil, errors.New("HotelsCombined detail identity mismatch")
	}
	seen := make(map[string]bool, len(photos))
	for _, photo := range photos {
		seen[photo] = true
	}
	for _, photo := range embeddedPhotos {
		if len(photos) >= 100 {
			break
		}
		if !seen[photo] {
			photos = append(photos, photo)
			seen[photo] = true
		}
	}
	offersStatus := "observed"
	if len(offers) == 0 {
		offersStatus = "not_observed"
	}
	return map[string]any{"source": "hotelscombined", "hotel_id": id, "name": verifiedName, "url": detailURL, "photos": photos, "offers": offers, "offers_status": offersStatus, "overview": sections["overviewSection"], "rates": sections["ratesSection"], "amenities": sections["amenitiesSection"], "amenity_categories": amenityCategories, "policies": sections["policiesSection"], "location": sections["locationSection"], "reviews": sections["reviewsSection"], "sleeping_arrangements": sections["sleepingArrangementsSection"], "similar_hotels": sections["similarHotelsSection"]}, nil
}

func combinedPhotoURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Host == "" && !strings.HasPrefix(u.Path, "/") {
		return ""
	}
	if u.Host == "" {
		u.Scheme = "https"
		u.Host = "www.hotelscombined.com"
	}
	if u.Scheme != "https" || (u.Host != "www.hotelscombined.com" && u.Host != "content.r9cdn.net") || (!strings.HasPrefix(u.Path, "/rimg/himg/") && !strings.HasPrefix(u.Path, "/rimg/kimg/")) {
		return ""
	}
	return u.String()
}
