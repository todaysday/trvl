package models

import "encoding/json"

// SourceRef preserves an opaque identifier or original URL supplied by one
// acquisition channel. Namespace is optional and is set only when the adapter
// knows an ID's shared registry (for example airbnb_listing). IDs are never
// converted between channels or interpreted as a Google hotel ID by default.
type SourceRef struct {
	Source    string `json:"source"`
	ID        string `json:"id,omitempty"`
	URL       string `json:"url,omitempty"`
	Namespace string `json:"namespace,omitempty"`
	// Kind identifies non-property references such as aggregate rows, quotes,
	// rates and rooms. They remain addressable provenance but cannot establish
	// that two hotel search results describe one physical property.
	Kind string `json:"kind,omitempty"`
}

// PassengerPrice preserves a source's fare breakdown by passenger type. The
// amount has the source's own meaning and currency; it is not recomputed from
// the overall party total or assumed to apply to every traveler.
type PassengerPrice struct {
	PassengerType string  `json:"passenger_type"`
	TotalPrice    float64 `json:"total_price"`
	Currency      string  `json:"currency,omitempty"`
}

// HotelSourceDetails keeps enrichment attributable to the source that supplied
// it. A rating and its scale/count stay together; unknown values stay absent.
// ImageURL and Rating on HotelResult remain the legacy display fields.
type HotelSourceDetails struct {
	Source      string   `json:"source"`
	Rating      *float64 `json:"rating,omitempty"`
	RatingScale *float64 `json:"rating_scale,omitempty"`
	ReviewCount *int     `json:"review_count,omitempty"`
	Description string   `json:"description,omitempty"`
	ImageURLs   []string `json:"image_urls,omitempty"`
	Amenities   []string `json:"amenities,omitempty"`
	// Relaxed filters are provider signals, never proof of a listed amenity.
	RelaxedAmenities   []string `json:"relaxed_amenities,omitempty"`
	AmenityMatchStatus string   `json:"amenity_match_status,omitempty"`
	// Details preserves an original structured detail response when the
	// source exposes additional fields outside the shared typed model.
	Details json.RawMessage `json:"details,omitempty"`
}
