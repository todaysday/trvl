package hotels

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

var landingNextDataRe = regexp.MustCompile(`(?s)<script\b[^>]*\sid=["']__NEXT_DATA__["'][^>]*>(.*?)</script>`)

// The listing page includes related homes in other queries. Only trust the
// individual unit named by both the page route and the original search ref.
func (m *rentalMetadata) landingFacts(body []byte) error {
	match := landingNextDataRe.FindSubmatch(body)
	if match == nil {
		if m.ref.ID != "" {
			return ErrNoRentalFacts
		}
		return nil
	}
	var page struct {
		Props struct {
			PageProps struct {
				HomeSlug        string
				DehydratedState struct {
					Queries []struct {
						State struct{ Data json.RawMessage }
					}
				}
			}
		}
	}
	if err := json.Unmarshal(match[1], &page); err != nil {
		return fmt.Errorf("landing listing: %w", err)
	}
	props := page.Props.PageProps
	if props.HomeSlug == "" {
		if m.ref.ID != "" {
			return ErrNoRentalFacts
		}
		return nil
	}
	if props.HomeSlug != RentalListingKey(m.ref) {
		return fmt.Errorf("Landing returned a different listing")
	}
	for _, q := range props.DehydratedState.Queries {
		var unit map[string]any
		if json.Unmarshal(q.State.Data, &unit) != nil || rentalText(unit["slug"]) != props.HomeSlug {
			continue
		}
		id, ok := unit["id"].(float64)
		want := strings.TrimPrefix(m.ref.ID, "landing-")
		if !ok || id <= 0 || id != float64(int64(id)) || (m.ref.ID != "" && want != strconv.FormatInt(int64(id), 10)) {
			return fmt.Errorf("Landing returned a different unit ID")
		}
		m.identified = true
		for _, key := range []string{"name", "address", "bed_sizes", "baths"} {
			if value := rentalText(unit[key]); value != "" {
				m.facts[key] = value
			}
		}
		for _, key := range []string{"bedrooms", "square_footage", "minimum_nightly_stay", "walk_score", "bike_score", "transit_score"} {
			if n, ok := unit[key].(float64); ok && n >= 0 {
				m.facts[key] = n
			}
		}
		for _, key := range []string{"property_allows_cats", "property_allows_dogs"} {
			if flag, ok := unit[key].(bool); ok {
				m.facts[key] = flag
			}
		}
		// These are published unit charges, not a stay quote. The cleaning
		// amount arrives as a decimal string and pet fees as numbers.
		charges := make(map[string]float64)
		for _, key := range []string{"cleaning_fee", "monthly_dog_rate", "monthly_cat_rate"} {
			amount, err := strconv.ParseFloat(fmt.Sprint(unit[key]), 64)
			if err == nil && amount > 0 && !math.IsInf(amount, 0) {
				charges[key] = amount
			}
		}
		if len(charges) != 0 {
			m.facts["listed_charges_usd"] = charges
		}
		var amenities []string
		values, _ := unit["property_amenities"].([]any)
		for _, value := range values {
			entry, _ := value.(map[string]any)
			if name := rentalText(entry["name"]); name != "" {
				amenities = appendUnique(amenities, name)
			}
		}
		if len(amenities) > 0 {
			m.facts["property_amenities"] = amenities
		}
		// Prefer full-size images to the same pictures with thumbnail URLs.
		for _, key := range []string{"images", "property_images"} {
			images, _ := unit[key].([]any)
			for _, image := range images {
				entry, _ := image.(map[string]any)
				if full := rentalText(entry["dynamic_image_url"]); full != "" {
					m.image(full)
				} else {
					m.image(entry)
				}
			}
			if key == "images" && len(images) == 0 {
				m.image(unit["home_images"])
			}
		}
		return nil
	}
	return fmt.Errorf("Landing did not confirm the requested listing")
}
