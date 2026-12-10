package hotels

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/net/html"
)

func rentalText(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

type rentalMetadata struct {
	ref        models.SourceRef
	facts      map[string]any
	photos     []string
	seen       map[string]bool
	identified bool
}

func (m *rentalMetadata) sameListing(raw string) bool {
	base, _ := url.Parse(m.ref.URL)
	link, err := base.Parse(raw)
	if err != nil {
		return false
	}
	// The search URL uses www while the page advertises the bare domain.
	// This normalization is for metadata identity only, never request routing.
	if m.ref.Source == "uniplaces" && link.Host == "uniplaces.com" {
		link.Host = rentalSites[m.ref.Source].host
	}
	link.Fragment = ""
	ref := m.ref
	ref.URL = link.String()
	return RentalListingKey(ref) == RentalListingKey(m.ref)
}

func (m *rentalMetadata) image(v any) {
	switch value := v.(type) {
	case []any:
		for _, entry := range value {
			m.image(entry)
		}
	case map[string]any:
		m.image(value["url"])
		m.image(value["contentUrl"])
	case string:
		base, _ := url.Parse(m.ref.URL)
		u, err := base.Parse(value)
		if value != "" && err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && !m.seen[u.String()] {
			m.seen[u.String()] = true
			m.photos = append(m.photos, u.String())
		}
	}
}

func rentalSchemaType(v any) bool {
	if list, ok := v.([]any); ok {
		for _, name := range list {
			if rentalSchemaType(name) {
				return true
			}
		}
	}
	switch rentalText(v) {
	case "Apartment", "Accommodation", "House", "Residence", "VacationRental", "HotelRoom", "Room", "SingleFamilyResidence", "RealEstateListing", "LodgingBusiness":
		return true
	}
	return false
}

// Read only property nodes in a graph or mainEntity. Never traverse offers,
// recommended listings, publishers or aggregate search results.
func (m *rentalMetadata) schema(v any) {
	switch node := v.(type) {
	case []any:
		for _, entry := range node {
			m.schema(entry)
		}
	case map[string]any:
		if !rentalSchemaType(node["@type"]) {
			m.schema(node["@graph"])
			m.schema(node["mainEntity"])
			return
		}
		if raw := rentalText(node["url"]); raw != "" && !m.sameListing(raw) {
			return
		}
		m.identified = true
		for _, k := range []string{"name", "description"} {
			if text := rentalText(node[k]); text != "" {
				m.facts[k] = text
			}
		}
		m.image(node["image"])
		m.image(node["photo"])
		for _, k := range []string{"address", "geo", "floorSize", "floorLevel", "bed", "numberOfBedrooms", "numberOfRooms", "numberOfBathroomsTotal", "occupancy", "amenityFeature", "petsAllowed", "smokingAllowed", "aggregateRating"} {
			if val := node[k]; val != nil {
				m.facts[k] = val
			}
		}
	}
}

// A redirected page can describe a group of apartments. Accept it only if
// the page itself binds both the group in the URL and the exact search ID.
func parseWunderflatsGroup(ref models.SourceRef, body []byte, group string) (map[string]any, error) {
	match := wunderflatsHydrantRe.FindSubmatch(body)
	if match == nil {
		return nil, ErrNoRentalFacts
	}
	var page struct {
		PageData struct {
			Listing struct {
				ID    string `json:"groupId"`
				Units []struct {
					ID string `json:"_id"`
				} `json:"group"`
			} `json:"listing"`
		} `json:"pageData"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(match[1], &page) != nil {
		return nil, ErrNoRentalFacts
	}
	if page.PageData.Listing.ID == "" && len(page.Result) > 0 {
		data, err := decodeNestedJSON(page.Result)
		if err != nil || json.Unmarshal(data, &page) != nil {
			return nil, ErrNoRentalFacts
		}
	}
	listing := page.PageData.Listing
	if group != "" && group == listing.ID {
		for _, unit := range listing.Units {
			if unit.ID == "" || unit.ID != RentalListingKey(ref) {
				continue
			}
			out, err := parseRentalPage(ref, body)
			if err != nil {
				return nil, err
			}
			out["listing_scope"] = "group"
			out["notice"] = "The selected unit belongs to this group. Photos and features describe the group and may differ for this unit."
			return out, nil
		}
	}
	return nil, fmt.Errorf("Wunderflats did not confirm the requested unit in this group")
}

func parseRentalPage(ref models.SourceRef, body []byte) (map[string]any, error) {
	m := rentalMetadata{ref: ref, facts: map[string]any{}, seen: map[string]bool{}}
	z := html.NewTokenizer(bytes.NewReader(body))
	var metaTitle, metaDescription string
	for token := z.Next(); token != html.ErrorToken; token = z.Next() {
		if token != html.StartTagToken && token != html.SelfClosingTagToken {
			continue
		}
		name, _ := z.TagName()
		tag := string(name)
		if tag != "meta" && tag != "script" && tag != "link" {
			continue
		}
		attr := map[string]string{}
		for {
			k, v, more := z.TagAttr()
			attr[string(k)] = strings.TrimSpace(string(v))
			if !more {
				break
			}
		}
		if tag == "script" && strings.EqualFold(attr["type"], "application/ld+json") && z.Next() == html.TextToken {
			var data any
			if json.Unmarshal(z.Text(), &data) == nil {
				m.schema(data)
			}
			continue
		}
		prop := strings.ToLower(attr["property"])
		if prop == "" {
			prop = strings.ToLower(attr["name"])
		}
		value := attr["content"]
		if tag == "link" && strings.EqualFold(attr["rel"], "canonical") {
			prop, value = "og:url", attr["href"]
		}
		switch prop {
		case "og:url":
			if value != "" && !m.sameListing(value) {
				return nil, fmt.Errorf("%s returned a different listing", ref.Source)
			}
			m.identified = m.identified || value != ""
		case "og:title":
			metaTitle = value
		case "og:image", "og:image:url", "twitter:image":
			m.image(value)
		case "description", "og:description":
			metaDescription = value
		}
	}
	if ref.Source == "anyplace" && strings.Contains(ref.URL, "/listings/") {
		if err := m.anyplaceRates(body); err != nil {
			return nil, err
		}
	}
	if ref.Source == "blueground" {
		amount, currency, months := parseBluegroundDetail(body)
		if amount > 0 && currency != "" {
			m.facts["lowest_monthly_rent"] = map[string]any{"amount": amount, "currency": currency}
			m.identified = true
		}
		if months > 0 {
			m.facts["min_stay_months"] = months
		}
	}
	if !m.identified {
		return nil, ErrNoRentalFacts
	}
	if m.facts["name"] == nil && metaTitle != "" {
		m.facts["name"] = metaTitle
	}
	if m.facts["description"] == nil && metaDescription != "" {
		m.facts["description"] = metaDescription
	}
	if len(m.photos) > 0 {
		m.facts["photos"] = m.photos
	}
	if len(m.facts) == 0 {
		return nil, ErrNoRentalFacts
	}
	m.facts["availability_checked"] = false
	m.facts["stay_price_verified"] = false
	return m.facts, nil
}

// Anyplace publishes separate base rates, not an all-in quote. Require both
// the original city/slug and the ID (when supplied) before attaching them.
func (m *rentalMetadata) anyplaceRates(body []byte) error {
	match := anyplaceNextDataRe.FindSubmatch(body)
	var page anyplaceMarketPage
	if match == nil || json.Unmarshal(match[1], &page) != nil {
		return nil
	}
	for _, state := range page.Props.PageProps.UrqlState {
		var data struct {
			PropertyInfo *struct {
				ID, Slug string
				City     struct{ Slug string }
				Rooms    []struct {
					ID        string
					BasePrice struct {
						BaseMonthlyRate, BaseNightlyRate float64
						Currency                         string
					}
				}
			}
		}
		if json.Unmarshal([]byte(state.Data), &data) != nil || data.PropertyInfo == nil {
			continue
		}
		p := data.PropertyInfo
		if p.ID == "" || m.ref.ID != "" && p.ID != m.ref.ID || !m.sameListing("/listings/"+p.City.Slug+"/"+p.Slug) {
			return fmt.Errorf("Anyplace returned a different listing")
		}
		m.identified = true
		var rates []map[string]any
		for _, room := range p.Rooms {
			price := room.BasePrice
			if price.Currency == "" || price.BaseMonthlyRate <= 0 && price.BaseNightlyRate <= 0 {
				continue
			}
			r := map[string]any{"room_id": room.ID, "currency": price.Currency}
			if price.BaseMonthlyRate > 0 {
				r["base_monthly_rate"] = price.BaseMonthlyRate
			}
			if price.BaseNightlyRate > 0 {
				r["base_nightly_rate"] = price.BaseNightlyRate
			}
			rates = append(rates, r)
		}
		if len(rates) > 0 {
			m.facts["base_rates"] = rates
		}
		return nil
	}
	return nil
}
