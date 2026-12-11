package hotels

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// Blueground.pageData is JavaScript, but the property value is a single JSON
// object. Decode that object only, excluding nearby listings and other scripts.
type bluegroundDetail struct {
	Code, Path, Name                   string
	Bedrooms, Bathrooms, MaxGuestCount *int
	Description                        struct{ Intro string }
	Photos                             []struct{ URL string }
	VirtualTourURL, VideoTourURL       string
	Amenities                          map[string][]struct{ Key string }
	Rules                              struct{ SmokingAllowed, PetsAllowed, EventsAllowed *bool }
	Reviews                            struct {
		Count         int
		AverageRating float64
	}
	LowestRent      bluegroundRent
	BookingCalendar struct {
		HasMultipleMinStays bool
		Options             []struct{ MinStayMonths int }
	}
}

func decodeBluegroundDetail(body []byte) (*bluegroundDetail, error) {
	loc := bluegroundDetailRe.FindIndex(body)
	if loc == nil {
		return nil, nil
	}
	var d bluegroundDetail
	if err := json.NewDecoder(bytes.NewReader(body[loc[1]:])).Decode(&d); err != nil {
		return nil, fmt.Errorf("blueground listing: %w", err)
	}
	return &d, nil
}

// The floor has no dates. Do not generalize the first check-in option's
// minimum across a variable calendar.
func (d *bluegroundDetail) terms() (price float64, currency string, months int) {
	if d.LowestRent.Amount > 0 && bluegroundCurrencyRe.MatchString(d.LowestRent.Currency) {
		price, currency = d.LowestRent.Amount, d.LowestRent.Currency
	}
	if c := d.BookingCalendar; !c.HasMultipleMinStays && len(c.Options) > 0 {
		months = c.Options[0].MinStayMonths
		for _, o := range c.Options[1:] {
			if o.MinStayMonths != months {
				return price, currency, 0
			}
		}
	}
	return price, currency, months
}

func parseBluegroundDetail(body []byte) (float64, string, int) {
	d, err := decodeBluegroundDetail(body)
	if err != nil || d == nil {
		return 0, "", 0
	}
	return d.terms()
}

func (m *rentalMetadata) bluegroundFacts(body []byte) error {
	d, err := decodeBluegroundDetail(body)
	if err != nil || d == nil {
		return err
	}
	key := RentalListingKey(m.ref)
	if key == "" || "/"+strings.TrimPrefix(d.Path, "/") != key ||
		d.Code == "" || !strings.HasSuffix(key, "-"+strings.ToLower(d.Code)) {
		return fmt.Errorf("Blueground returned a different listing")
	}
	m.identified = true
	price, currency, months := d.terms()
	if price > 0 {
		m.facts["lowest_monthly_rent"] = map[string]any{"amount": price, "currency": currency}
	}
	if months > 0 {
		m.facts["min_stay_months"] = months
	}
	if d.Name != "" {
		m.facts["name"] = d.Name
	}
	if intro := bluegroundIntro(d.Description.Intro); intro != "" {
		m.facts["description"] = intro
	}
	for k, n := range map[string]*int{"numberOfBedrooms": d.Bedrooms, "numberOfBathroomsTotal": d.Bathrooms, "max_guest_count": d.MaxGuestCount} {
		if n != nil && *n >= 0 {
			m.facts[k] = *n
		}
	}
	for k, v := range map[string]*bool{"smokingAllowed": d.Rules.SmokingAllowed, "petsAllowed": d.Rules.PetsAllowed, "eventsAllowed": d.Rules.EventsAllowed} {
		if v != nil {
			m.facts[k] = *v
		}
	}
	if d.Reviews.Count > 0 && d.Reviews.AverageRating > 0 {
		m.facts["aggregateRating"] = map[string]any{"ratingValue": d.Reviews.AverageRating, "reviewCount": d.Reviews.Count}
	}
	// Other groups include struck-through amenities (explicitly absent).
	var amenities []string
	for _, group := range []string{"apartment", "building", "blueground"} {
		for _, item := range d.Amenities[group] {
			if item.Key != "" {
				amenities = appendUnique(amenities, item.Key)
			}
		}
	}
	if len(amenities) > 0 {
		m.facts["property_amenities"] = amenities
	}
	for _, photo := range d.Photos {
		m.image(photo.URL)
	}
	for k, raw := range map[string]string{"virtual_tour_url": d.VirtualTourURL, "video_tour_url": d.VideoTourURL} {
		if link, err := url.Parse(raw); err == nil && link.Scheme == "https" && link.Host != "" && link.User == nil {
			m.facts[k] = link.String()
		}
	}
	return nil
}

func bluegroundIntro(raw string) string {
	z := html.NewTokenizer(strings.NewReader(raw))
	var parts []string
	for token := z.Next(); token != html.ErrorToken; token = z.Next() {
		if token == html.TextToken {
			parts = append(parts, strings.Fields(string(z.Text()))...)
		}
	}
	return strings.Join(parts, " ")
}
