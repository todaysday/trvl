package models

import (
	"slices"
	"strings"
	"time"
)

// adultsOnlyMarkers are case-insensitive substrings that, when present in a
// hotel's name or description, indicate the property does not accept children.
// Kept here (in the shared type package) so every provider path can reuse the
// same detection logic via IsAdultsOnly.
var adultsOnlyMarkers = []string{
	"adults only",
	"adults-only",
	"adult only",
	"adults recommended",
}

// IsAdultsOnly reports whether the given hotel name or description marks the
// property as adults-only (i.e. not suitable for parties with children).
// Matching is case-insensitive across a fixed set of common marker phrases.
func IsAdultsOnly(name, description string) bool {
	hay := strings.ToLower(name + " " + description)
	for _, m := range adultsOnlyMarkers {
		if strings.Contains(hay, m) {
			return true
		}
	}
	return false
}

// PriceSource tracks which provider found a result at what price.
// When multiple providers return the same hotel, all sources are preserved and
// the most trusted quote (price confidence, then basis) becomes the headline
// HotelResult.Price, named by HotelResult.HeadlineProvider.
type PriceSource struct {
	Provider   string      `json:"provider"` // "google_hotels", "trivago", "airbnb", "booking"
	SourceRefs []SourceRef `json:"source_refs,omitempty"`
	// Seller is the party offering this quote when it differs from the trvl
	// provider that fetched it, e.g. "Hotels.com" in Google's partner list.
	Seller   string  `json:"seller,omitempty"`
	Price    float64 `json:"price"`
	MaxPrice float64 `json:"max_price,omitempty"` // highest room/block price (when available)
	Currency string  `json:"currency"`
	// These amounts preserve the provider's currency and party scope. Only a
	// known unit and a dated stay justify computing the other amount.
	NightlyPrice float64 `json:"nightly_price,omitempty"`
	TotalPrice   float64 `json:"total_price,omitempty"`
	PriceScope   string  `json:"price_scope,omitempty"`   // entire_party, per_room, per_person
	PriceDerived string  `json:"price_derived,omitempty"` // nightly_price or total_price

	hotelQuantity int // selected quantity for a hotel search, never serialized
	// Provenance classifies Price for ground sources (live|estimated|unavailable).
	Provenance PriceProvenance `json:"price_provenance,omitempty"`
	// ComparablePrice is Price converted into ComparableCurrency, retaining
	// the original PriceBasis (including group totals). It is the currency
	// axis for transport quotes; 0 means conversion was unavailable. This is
	// distinct from AllInPrice, a per-person flight fee axis in raw Currency.
	ComparablePrice    float64 `json:"comparable_price,omitempty"`
	ComparableCurrency string  `json:"comparable_currency,omitempty"`
	// MatchesRequest is a derived filter verdict. Explicit false keeps an
	// original quote visible but excludes it from the headline and savings.
	// Nil means the request has not evaluated this offer (legacy behavior).
	MatchesRequest  *bool  `json:"matches_request,omitempty"`
	RoomCount       int    `json:"room_count,omitempty"` // distinct room types (when available)
	BookingURL      string `json:"booking_url,omitempty"`
	PriceBasis      string `json:"price_basis,omitempty"`      // lead_in|room_nightly|room_total|tax_inclusive_total
	PriceConfidence string `json:"price_confidence,omitempty"` // unverified|room_level|verified
	// RetrievedAt is when trvl obtained this price; Freshness classifies it
	// (live|recent|stale) so renderers can avoid superlatives on stale prices.
	RetrievedAt time.Time `json:"retrieved_at,omitzero"`
	Freshness   string    `json:"freshness,omitempty"`
	// Offer fields belong to this quote, never to every quote for the same
	// property or itinerary. Pointers distinguish an explicit zero/false from
	// a fact the source did not provide. Price and Currency remain unchanged
	// provider amounts; AllInPrice is the flight's per-person fee-adjusted
	// amount, not the currency-normalization axis of ComparablePrice.
	RateID              string           `json:"rate_id,omitempty"`
	CheckIn             string           `json:"check_in,omitempty"`
	CheckOut            string           `json:"check_out,omitempty"`
	RequestedCheckIn    string           `json:"requested_check_in,omitempty"`
	RequestedCheckOut   string           `json:"requested_check_out,omitempty"`
	Adults              *int             `json:"adults,omitempty"`
	ChildrenAges        []int            `json:"children_ages,omitempty"`
	Infants             int              `json:"infants,omitempty"`
	Pets                int              `json:"pets,omitempty"`
	Rooms               *int             `json:"rooms,omitempty"`
	Passengers          *int             `json:"passengers,omitempty"`
	PassengerPrices     []PassengerPrice `json:"passenger_prices,omitempty"`
	Cabin               string           `json:"cabin,omitempty"`
	TaxesAndFees        *float64         `json:"taxes_and_fees,omitempty"`
	TaxesFeesIncluded   *bool            `json:"taxes_fees_included,omitempty"`
	ChargeStatus        StayChargeStatus `json:"charge_status,omitzero"`
	Refundable          *bool            `json:"refundable,omitempty"`
	CancellationPolicy  string           `json:"cancellation_policy,omitempty"`
	Board               string           `json:"board,omitempty"`
	CarryOnIncluded     *bool            `json:"carry_on_included,omitempty"`
	CheckedBagsIncluded *int             `json:"checked_bags_included,omitempty"`
	SelfConnect         *bool            `json:"self_connect,omitempty"`
	FareType            FareType         `json:"fare_type,omitempty"`
	BookDirect          *bool            `json:"book_direct,omitempty"`
	SegmentSources      []PriceSource    `json:"segment_sources,omitempty"`
	Class               string           `json:"class,omitempty"`
	Seat                string           `json:"seat,omitempty"`
	Availability        string           `json:"availability,omitempty"`
	Warnings            []string         `json:"warnings,omitempty"`
	FlightLegs          []FlightLeg      `json:"flight_legs,omitempty"`
	GroundLegs          []GroundLeg      `json:"ground_legs,omitempty"`
	AllInPrice          float64          `json:"all_in_price,omitempty"`
	AllInBreakdown      string           `json:"all_in_breakdown,omitempty"`
	Amenities           []string         `json:"amenities,omitempty"`
	SeatsLeft           *int             `json:"seats_left,omitempty"`
	Confidence          *Confidence      `json:"confidence,omitempty"`

	// An alternative stay can cover zero requested nights. Keep that
	// distinct from a provider that supplied no coverage information.
	CoveredRequestedNights *int   `json:"covered_requested_nights,omitempty"`
	AvailabilityLabel      string `json:"availability_label,omitempty"`
}

// Room represents a single bookable room type at a property.
// Prices depend on guest count — the search guests parameter determines
// which rates are shown. Rich room data enables LLM reasoning about
// room selection ("which room has a balcony?", "cheapest with breakfast?").
type Room struct {
	Name              string           `json:"name"`            // e.g. "Standard Double Room", "Superior Suite"
	Price             float64          `json:"price,omitempty"` // price for this room type (for the searched guest count)
	NightlyPrice      float64          `json:"nightly_price,omitempty"`
	TotalPrice        float64          `json:"total_price,omitempty"`
	PriceScope        string           `json:"price_scope,omitempty"`
	PriceDerived      string           `json:"price_derived,omitempty"`
	TaxesAndFees      float64          `json:"taxes_and_fees,omitempty"`
	TaxesFeesIncluded *bool            `json:"taxes_fees_included,omitempty"`
	ChargeStatus      StayChargeStatus `json:"charge_status,omitzero"`
	Currency          string           `json:"currency,omitempty"`
	Provider          string           `json:"provider,omitempty"`
	ProviderURL       string           `json:"provider_url,omitempty"`
	// Source is the channel that fetched this room; Provider is its seller.
	Source             string               `json:"source,omitempty"`
	SourceRefs         []SourceRef          `json:"source_refs,omitempty"`
	CheckIn            string               `json:"check_in,omitempty"`
	CheckOut           string               `json:"check_out,omitempty"`
	RequestedCheckIn   string               `json:"requested_check_in,omitempty"`
	RequestedCheckOut  string               `json:"requested_check_out,omitempty"`
	Adults             *int                 `json:"adults,omitempty"`
	ChildrenAges       []int                `json:"children_ages,omitempty"`
	Rooms              *int                 `json:"rooms,omitempty"`
	RateID             string               `json:"rate_id,omitempty"`
	RatePlanName       string               `json:"rate_plan_name,omitempty"`
	MatchConfidence    string               `json:"match_confidence,omitempty"`
	PriceBasis         string               `json:"price_basis,omitempty"`
	PriceConfidence    string               `json:"price_confidence,omitempty"`
	SizeM2             float64              `json:"size_m2,omitempty"`           // room size in square meters
	MaxGuests          int                  `json:"max_guests,omitempty"`        // maximum occupancy
	BedType            string               `json:"bed_type,omitempty"`          // e.g. "1 double bed", "2 single beds"
	Amenities          []string             `json:"amenities,omitempty"`         // room-level amenities (balcony, minibar, bathtub, etc.)
	FreeCancellation   bool                 `json:"free_cancellation,omitempty"` // free cancellation available
	Refundable         *bool                `json:"refundable,omitempty"`
	CancellationPolicy string               `json:"cancellation_policy,omitempty"`
	BreakfastIncluded  bool                 `json:"breakfast_included,omitempty"` // breakfast included in price
	Board              string               `json:"board,omitempty"`
	Description        string               `json:"description,omitempty"` // room description text
	InventoryOptions   []RoomInventoryQuote `json:"inventory_options,omitempty"`
}

// MonthlyRentOption compares paying a whole month with using fewer nights.
// The longer lease dates and amount are estimates, not verified inventory.
type MonthlyRentOption struct {
	RentalCheckOut        string  `json:"rental_check_out"`
	RentalNights          int     `json:"rental_nights"`
	RequestedNights       int     `json:"requested_nights"`
	ComparisonTotal       float64 `json:"comparison_total"`
	EffectiveNightlyPrice float64 `json:"effective_nightly_price"`
	Currency              string  `json:"currency"`
}

const PriceWarningMonthlyRequiresLongerStay = "monthly_requires_longer_stay"

// HotelResult represents a single hotel from a search.
type HotelResult struct {
	HostelworldInventory string               `json:"hostelworld_inventory,omitempty"`
	PriceReason          string               `json:"price_reason,omitempty"`
	OriginalPrice        float64              `json:"original_price,omitempty"`
	OriginalCurrency     string               `json:"original_currency,omitempty"`
	OriginalSection      string               `json:"original_section,omitempty"`
	ExchangeRateDate     string               `json:"exchange_rate_date,omitempty"`
	Name                 string               `json:"name"`
	HotelID              string               `json:"hotel_id"`
	SourceRefs           []SourceRef          `json:"source_refs,omitempty"`
	SourceDetails        []HotelSourceDetails `json:"source_details,omitempty"`
	Rating               float64              `json:"rating"`
	RatingScale          float64              `json:"rating_scale,omitempty"`
	ReviewCount          int                  `json:"review_count"`
	Stars                int                  `json:"stars"`
	Price                float64              `json:"price"` // Headline price: the most trusted source quote (see HeadlineProvider)
	Currency             string               `json:"currency"`
	// These amounts preserve the provider's currency and party scope. Only a
	// known unit and a dated stay justify computing the other amount.
	NightlyPrice float64 `json:"nightly_price,omitempty"`
	TotalPrice   float64 `json:"total_price,omitempty"`
	PriceScope   string  `json:"price_scope,omitempty"`   // entire_party, per_room, per_person
	PriceDerived string  `json:"price_derived,omitempty"` // nightly_price or total_price

	// ComparablePrice is the headline price converted to a common target currency
	// for cross-currency ranking and Min/MaxPrice filtering (and PriceForRanking).
	// 0 means the price could not be converted (incomparable across currencies).
	// NOTE: this is a CURRENCY axis (matches GroundRoute.ComparablePrice). It is
	// NOT the same as FlightResult.ComparablePrice, which is a FEES axis (all-in
	// cost, same currency). Do not read comparable_price generically across the
	// three result types — the semantics differ by type.
	ComparablePrice     float64      `json:"comparable_price,omitempty"`
	Address             string       `json:"address"`
	Description         string       `json:"description,omitempty"` // property tagline or summary
	ImageURL            string       `json:"image_url,omitempty"`   // main property image
	RoomTypes           []Room       `json:"room_types,omitempty"`  // available rooms with names and prices
	Lat                 float64      `json:"lat"`
	Lon                 float64      `json:"lon"`
	Neighborhood        string       `json:"neighborhood,omitempty"`  // e.g. "Montmartre", "Le Marais"
	DistanceKm          float64      `json:"distance_km,omitempty"`   // km from city center
	PropertyType        string       `json:"property_type,omitempty"` // hotel|hostel|apartment|vacation_rental|...
	Amenities           []string     `json:"amenities,omitempty"`
	UnverifiedAmenities []string     `json:"unverified_amenities,omitempty"`
	BookingURL          string       `json:"booking_url,omitempty"`
	EcoCertified        bool         `json:"eco_certified,omitempty"`
	AdultsOnly          bool         `json:"adults_only,omitempty"`     // property does not accept children (detected from name/description)
	Sources             HotelSources `json:"sources,omitempty"`         // All providers that found this hotel
	Savings             float64      `json:"savings,omitempty"`         // price difference: most expensive source - cheapest source
	CheapestSource      string       `json:"cheapest_source,omitempty"` // provider name of cheapest source
	PriceBasis          string       `json:"price_basis,omitempty"`     // basis for primary Price
	// Monthly rentals only (PriceBasis monthly): Price stays the monthly rent.
	// NightlyEquivalent is rent x 12 / 365, set only where the provider prorates
	// part-months by day; it is a comparison figure, never a nightly rate.
	MonthlyOption     *MonthlyRentOption `json:"monthly_option,omitempty"`
	NightlyEquivalent float64            `json:"nightly_equivalent,omitempty"`
	MonthlyBilling    string             `json:"monthly_billing,omitempty"` // prorated_daily|per_listing|not_stated
	MinStayNights     int                `json:"min_stay_nights,omitempty"` // listing's own minimum, when published
	MinStayMonths     int                `json:"min_stay_months,omitempty"`
	// PerNightKey is the per-night figure a monthly rent is filtered and
	// sorted by (hotels.perNightKey); internal only.
	PerNightKey     float64   `json:"-"`
	PriceConfidence string    `json:"price_confidence,omitempty"` // confidence for primary Price
	RetrievedAt     time.Time `json:"retrieved_at,omitzero"`      // checked time for primary Price
	Freshness       string    `json:"freshness,omitempty"`        // freshness for primary Price
	PriceWarnings   []string  `json:"price_warnings,omitempty"`   // machine-readable caveats, e.g. mixed_source_currencies
	// HeadlineProvider names the source whose quote is the headline Price,
	// picked by the trust rule (confidence, then basis); CheapestSource can
	// name a different, cheaper but less trusted quote.
	HeadlineProvider string `json:"headline_provider,omitempty"`
	// PriceProvenance is "unavailable" when no source carries a usable price.
	PriceProvenance PriceProvenance `json:"price_provenance,omitempty"`
	// Confidence is an honest bookability assessment of the headline Price
	// (innovation #3). Nil when not scored; an unrated Confidence means trvl
	// lacked the signal to judge — it is never a fabricated number.
	Confidence *Confidence `json:"confidence,omitempty"`
}

// ProviderStatus reports the outcome of a single external provider query.
// Included in search responses so the orchestrating LLM can autonomously
// diagnose and fix broken providers.
type ProviderStatus struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Status      string `json:"status"`                  // "ok", "error", "disabled"
	Results     int    `json:"results,omitempty"`       // number of results returned
	Error       string `json:"error,omitempty"`         // error message if status != "ok"
	FixHint     string `json:"fix_hint,omitempty"`      // actionable hint for the LLM
	FixHintCode string `json:"fix_hint_code,omitempty"` // typed root-cause code (e.g. "AKAMAI_BLOCK")
	// Reason is the failure category (ReasonBlocked, ReasonDNS, ...). When
	// empty it is derived from Error at serialization, so no provider has to
	// set it; see EffectiveReason.
	Reason string `json:"reason,omitempty"`
	// RetryAt is UTC and authoritative if the response is replayed. The
	// relative delay is rounded up at the time the status is assembled.
	RetryAt           string `json:"retry_at,omitempty"`
	RetryAfterSeconds int    `json:"retry_after_seconds,omitempty"`
	CooldownScope     string `json:"cooldown_scope,omitempty"`
}

// HotelSearchMetadata travels with the provider even when there were no
// matching hotels. Quotes on other dates must bypass full-stay ranking and dedup.
type HotelSearchMetadata struct {
	Metadata     map[string]any
	Alternatives []HotelResult
}

// HotelSearchResult is the top-level response for a hotel search.
type HotelSearchResult struct {
	PriceUnverified []HotelResult `json:"price_unverified,omitempty"`
	// Render the provider's search coverage and alternatives separately,
	// never inside generic provider health reports.
	SearchMetadata *HotelSearchMetadata `json:"-"`

	Success          bool             `json:"success"`
	Count            int              `json:"count"`
	TotalAvailable   int              `json:"total_available,omitempty"`
	Hotels           []HotelResult    `json:"hotels"`
	ProviderStatuses []ProviderStatus `json:"provider_statuses,omitempty"`
	Completeness     Completeness     `json:"completeness,omitempty"`
	// Destination carries best-effort destination intelligence (weather, safety,
	// holidays, currency, country facts) for the searched location. Additive and
	// silently degrading — absent when the lookup fails; never blocks the search.
	Destination *DestinationInfo `json:"destination,omitempty"`
	// MaxDistanceKm is the distance cap applied around the city centre (25 km
	// unless the caller set one); FartherOmitted counts the hotels it left out.
	MaxDistanceKm  float64 `json:"max_distance_km,omitempty"`
	FartherOmitted int     `json:"farther_omitted,omitempty"`
	// UnpricedOmitted counts missing rates excluded by the nightly price bounds.
	UnpricedOmitted int `json:"unpriced_omitted,omitempty"`
	// MonthlyOmitted counts monthly rentals a nightly hotel list left out.
	MonthlyOmitted int    `json:"monthly_omitted,omitempty"`
	Error          string `json:"error,omitempty"`
}

// ProviderPrice represents a single booking provider's price for a hotel.
type ProviderPrice struct {
	Provider        string  `json:"provider"`
	Price           float64 `json:"price"`
	Currency        string  `json:"currency"`
	NightlyPrice    float64 `json:"nightly_price,omitempty"`
	TotalPrice      float64 `json:"total_price,omitempty"`
	ProviderURL     string  `json:"provider_url,omitempty"`
	PriceBasis      string  `json:"price_basis,omitempty"`
	PriceConfidence string  `json:"price_confidence,omitempty"`
	// Official is a positive-only upstream fact: the source explicitly marked
	// this seller as the property's official site. False means only that no such
	// signal was supplied; trvl never renders it as "not official" and never
	// infers it from a hostname or provider-name list (trvl#535).
	Official bool `json:"official,omitempty"`
	// LinkDurability classifies ProviderURL so an agent knows whether the link
	// is safe to hand to a user or likely to expire: "stable" (direct OTA),
	// "expiring" (a google.com/aclk ad-click redirect, good for a day or two),
	// or "" when no link is present. Dead vacation-rental redirects
	// (google.com/travel/clk) are stripped before this is set. See #168.
	LinkDurability string `json:"link_durability,omitempty"`
	// TaxAddedAtCheckout is true when the provider's shown total equals its
	// pre-tax figure, meaning taxes/fees will be added at checkout and the
	// quoted price will grow. Set only when both figures are known. See #171.
	TaxAddedAtCheckout bool `json:"tax_added_at_checkout,omitempty"`
	// FreeCancellation reports whether this seller's rate is refundable, and is
	// nil when the seller said nothing. Three states, not two: refundable,
	// stated as non-refundable, and UNKNOWN (trvl#535, TRVL.TRUST.4).
	//
	// Nil rather than false for unknown, because the upstream flag is a positive
	// badge that is simply absent when there is no free-cancellation offer. A
	// plain bool would render that absence as "not refundable", which is a claim
	// the source never made -- and the whole of this ticket's lineage is about
	// not presenting a guess as a fact.
	//
	// So this is only ever set to true from an explicit upstream signal. It is
	// never inferred from price, brand or rate name.
	FreeCancellation *bool `json:"free_cancellation,omitempty"`
	// FreeCancellationUntil is the deadline the seller stated, when it gave one.
	// Free-form as received; trvl does not parse or re-render it, because a
	// misparsed cancellation deadline is worse than an unparsed one.
	FreeCancellationUntil string `json:"free_cancellation_until,omitempty"`
}

// HotelPriceResult is the top-level response for a hotel price lookup.
type HotelPriceResult struct {
	Success   bool            `json:"success"`
	HotelID   string          `json:"hotel_id"`
	Name      string          `json:"name"`
	CheckIn   string          `json:"check_in"`
	CheckOut  string          `json:"check_out"`
	Providers []ProviderPrice `json:"providers"`
	// Notice carries a human-readable, non-error explanation when the
	// upstream returned a structurally valid response that simply contains
	// no booking partner prices. Distinct from Error, which signals a hard
	// failure (HTTP/decode/parse). When Notice is set Success is still true.
	Notice string `json:"notice,omitempty"`
	Error  string `json:"error,omitempty"`
	// BookingFallbackURL is a durable Booking.com property+date deep-link that
	// never 404s, attached alongside provider links that may expire. See #168.
	BookingFallbackURL string `json:"booking_fallback_url,omitempty"`
	// TouristTaxNote flags that a local tourist/city tax may be payable in cash
	// at the property and is not included in any online total. It is descriptive
	// only — never a numeric estimate, and never folded into ranking, since it
	// is roughly equal across candidates at a destination. See #169.
	TouristTaxNote string `json:"tourist_tax_note,omitempty"`
}

// PriceForRanking returns the normalized comparable price when available,
// falling back to raw Price. Cross-currency-safe ranking uses this. A monthly
// rental in a month-long hotel list ranks by its per-night key instead.
func (h HotelResult) PriceForRanking() float64 {
	if h.PerNightKey > 0 {
		return h.PerNightKey
	}
	if slices.Contains(h.PriceWarnings, PriceWarningUnknownHotelUnit) {
		return 0
	}
	if h.NightlyPrice > 0 && h.Price > 0 {
		if h.ComparablePrice > 0 {
			return h.NightlyPrice * (h.ComparablePrice / h.Price)
		}
		return h.NightlyPrice
	}
	if h.ComparablePrice > 0 {
		return h.ComparablePrice
	}
	return h.Price
}
