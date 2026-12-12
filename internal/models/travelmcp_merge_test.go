package models

import (
	"reflect"
	"slices"
	"testing"
	"time"
)

func TestTravelMCPHotelMergePreservesOffersAndSourceFacts(t *testing.T) {
	rating, scale, count := 4.8, 5.0, 321
	a := HotelResult{
		Name: "Harbour Hotel", HotelID: "/g/harbour", Address: "1 Harbour Road",
		SourceRefs: []SourceRef{{Source: "google_hotels", ID: "/g/harbour", Namespace: "google_hotel_id"}},
		Rating:     9.0, RatingScale: 10, ReviewCount: 100,
		SourceDetails: []HotelSourceDetails{{Source: "google_hotels", Rating: cloneValue(&rating), RatingScale: cloneValue(&scale), ReviewCount: cloneValue(&count)}},
		Sources:       []PriceSource{{Provider: "google_hotels", Seller: "Hotel", Price: 100, Currency: "EUR", RateID: "direct"}},
		RoomTypes:     []Room{{Name: "Double", Source: "google_hotels", Provider: "Hotel", RateID: "direct", Price: 100, Currency: "EUR", Board: "room_only"}},
	}
	b := HotelResult{
		Name: "Harbour Hotel by the Sea", Address: "1 Harbour Road",
		SourceRefs: []SourceRef{
			{Source: "pricewin", ID: "opaque/+entity==", Namespace: "opentravel", URL: "https://travel.example/entity"},
			{Source: "google_hotels", ID: "/g/harbour", Namespace: "google_hotel_id"},
		},
		Rating: 8.5, RatingScale: 10, ReviewCount: 777,
		HeadlineProvider: "pricewin", Description: "Original description", ImageURL: "https://images.example/cover.jpg",
		Sources: []PriceSource{
			{Provider: "pricewin", Seller: "Seller A", Price: 100, Currency: "EUR", RateID: "a", BookingURL: "https://a.example/book", Refundable: ptrBool(false)},
			{Provider: "pricewin", Seller: "Seller B", Price: 100, Currency: "EUR", RateID: "b", BookingURL: "https://b.example/book", Refundable: ptrBool(true)},
		},
		RoomTypes: []Room{
			{Name: "Double", Source: "pricewin", Provider: "Hotel", RateID: "direct", Price: 100, Currency: "EUR", Board: "room_only"},
			{Name: "Double", Source: "pricewin", Provider: "Hotel", RateID: "flex", Price: 100, Currency: "EUR", Board: "breakfast", Refundable: ptrBool(true)},
		},
	}
	wantA, wantB := a.Clone(), b.Clone()
	got := MergeHotelResults([]HotelResult{a}, []HotelResult{b})
	if len(got) != 1 {
		t.Fatalf("shared stable identity produced %d hotels", len(got))
	}
	h := got[0]
	if len(h.Sources) != 3 || len(h.RoomTypes) != 3 || len(h.SourceDetails) != 2 {
		t.Fatalf("lost original quotes/rooms/facts: offers=%d rooms=%d facts=%d", len(h.Sources), len(h.RoomTypes), len(h.SourceDetails))
	}
	if !slices.Contains(h.SourceRefs, b.SourceRefs[0]) || h.Rating != 9 || h.ReviewCount != 100 {
		t.Fatalf("opaque identifier or coherent rating changed: %+v", h)
	}
	if !reflect.DeepEqual(a, wantA) || !reflect.DeepEqual(b, wantB) {
		t.Error("merge mutated its source results")
	}
	*h.Sources[1].Refundable = true
	if *b.Sources[0].Refundable {
		t.Error("merged quote aliases source quote")
	}
}

func TestTravelMCPApartmentsRequireSharedListingIdentity(t *testing.T) {
	makeListing := func(source, namespace, id string, price float64) HotelResult {
		return HotelResult{Name: "Seaside apartment", Address: "1 Condominium Road", Lat: 14.5, Lon: 121,
			PropertyType: "apartment", SourceRefs: []SourceRef{{Source: source, Namespace: namespace, ID: id}},
			Sources: []PriceSource{{Provider: source, Price: price, Currency: "USD"}}}
	}
	a := makeListing("openbnb", "airbnb", "unit-A", 100)
	b := makeListing("pricewin", "airbnb_listing", "unit-B", 90)
	c := makeListing("airbnb", "airbnb", "unit-A", 110)
	c.Name = "Ocean-view apartment A"
	got := MergeHotelResults([]HotelResult{a, b, c})
	if len(got) != 2 || len(got[0].Sources) != 2 || len(got[1].Sources) != 1 {
		t.Fatalf("individual units merged or shared ID lost: %+v", got)
	}
	a.SourceRefs, b.SourceRefs = nil, nil
	if got := MergeHotelResults([]HotelResult{a, b}); len(got) != 2 {
		t.Fatal("location alone merged two apartment units")
	}
}

func TestTravelMCPHotelMergeKeepsLaterDisambiguatedOffers(t *testing.T) {
	a := HotelResult{Name: "Grand Hotel", Address: "1 Main Street", Sources: []PriceSource{{Provider: "a", Price: 50, Currency: "EUR"}}}
	b := HotelResult{Name: "Grand Hotel", Address: "2 Main Street", Sources: []PriceSource{{Provider: "b", Price: 70, Currency: "EUR"}}}
	c := b.Clone()
	c.Sources = []PriceSource{{Provider: "c", Price: 60, Currency: "EUR"}}
	got := MergeHotelResults([]HotelResult{a, b, c})
	if len(got) != 2 || len(got[1].Sources) != 2 || got[1].Price != 60 {
		t.Fatalf("later duplicate overwrote a disambiguated hotel: %+v", got)
	}
}

func TestTravelMCPPartialStayCannotBecomeFullStayHeadline(t *testing.T) {
	full := PriceSource{Provider: "full", Price: 600, Currency: "EUR", PriceBasis: PriceBasisRoomTotal,
		CheckIn: "2027-01-21", CheckOut: "2027-01-25", RequestedCheckIn: "2027-01-21", RequestedCheckOut: "2027-01-25"}
	partial := full.Clone()
	partial.Provider, partial.Price, partial.CheckIn = "partial", 100, "2027-01-22"
	partial.PriceConfidence, partial.Availability = PriceConfidenceVerified, "partial_stay"
	h := HotelResult{Price: partial.Price, Sources: []PriceSource{partial, full}}
	FinalizeHotelResultPriceTrust(&h, "EUR", time.Now(), nil)
	if h.Price != 600 || h.HeadlineProvider != "full" || h.Savings != 0 || len(h.Sources) != 2 {
		t.Fatalf("partial stay masquerades as full: %+v", h)
	}
	if !slices.Contains(h.PriceWarnings, PriceWarningPartialStayOffers) {
		t.Error("partial date warning missing")
	}
	h.Sources = []PriceSource{partial}
	FinalizeHotelResultPriceTrust(&h, "EUR", time.Now(), nil)
	if h.Price != 0 || h.PriceProvenance != PriceUnavailable || h.Sources[0].Price != 100 {
		t.Fatalf("unavailable full stay lost its original partial offer: %+v", h)
	}
}

func TestTravelMCPSavingsRequireComparableQuoteTerms(t *testing.T) {
	base := PriceSource{Provider: "a", Price: 100, Currency: "EUR", PriceBasis: PriceBasisRoomTotal,
		CheckIn: "2027-01-21", CheckOut: "2027-01-25", Adults: ptrInt(2), Rooms: ptrInt(1), Refundable: ptrBool(false)}
	for name, change := range map[string]func(*PriceSource){
		"nightly":              func(s *PriceSource) { s.PriceBasis = PriceBasisRoomNightly },
		"dates":                func(s *PriceSource) { s.CheckOut = "2027-01-26" },
		"adults":               func(s *PriceSource) { s.Adults = ptrInt(1) },
		"rooms":                func(s *PriceSource) { s.Rooms = ptrInt(2) },
		"unknown cancellation": func(s *PriceSource) { s.Refundable = nil },
		"free cancellation":    func(s *PriceSource) { s.Refundable = ptrBool(true) },
	} {
		t.Run(name, func(t *testing.T) {
			other := base.Clone()
			other.Provider, other.Price = "b", 80
			change(&other)
			h := []HotelResult{{Sources: []PriceSource{base, other}, Savings: 999}}
			ComputeSavings(h)
			if h[0].Savings != 0 || h[0].CheapestSource != "" {
				t.Fatalf("incompatible terms produced savings: %+v", h[0])
			}
		})
	}
}

func travelMCPFlightLegs() []FlightLeg {
	return []FlightLeg{{AirlineCode: "AY", FlightNumber: "101", DepartureAirport: AirportInfo{Code: "HEL"}, ArrivalAirport: AirportInfo{Code: "BCN"},
		DepartureTime: "2027-01-21T08:00:00Z", ArrivalTime: "2027-01-21T12:00:00Z"}}
}

func TestTravelMCPFlightKeepsNestedQuotesAndNormalizesPartyPrice(t *testing.T) {
	native := FlightResult{Provider: "google_flights", Price: 110, Currency: "EUR", Legs: travelMCPFlightLegs()}
	native.Legs[0].Cabin = "business"
	remote := FlightResult{Provider: "go2trip", Price: 90, Currency: "EUR", Legs: travelMCPFlightLegs(), Sources: []PriceSource{
		{Provider: "go2trip", Seller: "A", RateID: "basic", Price: 180, Currency: "EUR", PriceBasis: "group_total", Passengers: ptrInt(2), CarryOnIncluded: ptrBool(false),
			SourceRefs: []SourceRef{{Source: "go2trip", ID: "opaque/+offer=="}}, FlightLegs: travelMCPFlightLegs()},
		{Provider: "go2trip", Seller: "A", RateID: "flex", Price: 200, Currency: "EUR", PriceBasis: "group_total", Passengers: ptrInt(2), CarryOnIncluded: ptrBool(true), Refundable: ptrBool(true)},
		{Provider: "go2trip", Seller: "B", RateID: "unknown-party", Price: 10, Currency: "EUR", PriceBasis: "group_total"},
	}}
	remote.Sources[0].FlightLegs[0].Cabin = "economy"
	remote.Sources[0].FlightLegs[0].CheckedBagIncluded = ptrBool(false)
	got := ResolveFlightSources([]FlightResult{native, remote})
	if len(got) != 1 || len(got[0].Sources) != 4 {
		t.Fatalf("nested sellers/rates were dropped: %+v", got)
	}
	f := got[0]
	if f.Price != 90 || f.Provider != "go2trip" || f.CarryOnIncluded == nil || *f.CarryOnIncluded || f.Legs[0].Cabin != "economy" {
		t.Fatalf("headline did not use one complete winning quote: %+v", f)
	}
	if f.Sources[1].Price != 180 || f.Sources[1].PriceBasis != "group_total" || len(f.SourceRefs) != 1 {
		t.Fatal("raw group amount, basis or source ID changed")
	}
	// An incomplete itinerary is retained, but an unknown group size cannot
	// become a per-person headline even when no identity key can be built.
	remote.Legs = nil
	remote.Sources = remote.Sources[2:]
	got = ResolveFlightSources([]FlightResult{remote})
	if len(got) != 1 || got[0].Price != 0 || got[0].Sources[0].Price != 10 || got[0].PriceProvenance != PriceUnavailable {
		t.Fatalf("unknown party size was guessed: %+v", got)
	}
}

func TestTravelMCPRoundTripAndSplitOffersRetainOwnTerms(t *testing.T) {
	a := FlightResult{Provider: "native", Price: 200, Currency: "EUR", Legs: travelMCPFlightLegs(), FareType: FareRoundTrip, CarryOnIncluded: ptrBool(true)}
	b := FlightResult{Provider: "split", Price: 150, Currency: "EUR", Legs: travelMCPFlightLegs(), FareType: FareSplitTickets, SelfConnect: true,
		Warnings: []string{"separate_tickets"}, SegmentSources: []PriceSource{{Provider: "leg-a", Price: 70, Currency: "EUR"}, {Provider: "leg-b", Price: 80, Currency: "EUR"}}}
	got := ResolveFlightSources([]FlightResult{a, b})
	if len(got) != 1 || len(got[0].Sources) != 2 || got[0].Sources[0].FareType != FareRoundTrip || got[0].Sources[1].FareType != FareSplitTickets {
		t.Fatalf("different ticket contracts collapsed: %+v", got)
	}
	if got[0].CarryOnIncluded != nil || !got[0].SelfConnect || got[0].Savings != 0 || len(got[0].Sources[1].SegmentSources) != 2 {
		t.Fatalf("native terms leaked into split offer or components lost: %+v", got[0])
	}
}

func TestTravelMCPTransportIdentityDoesNotGuessSegments(t *testing.T) {
	base := FlightResult{Legs: travelMCPFlightLegs()}
	for name, mutate := range map[string]func(*FlightResult){
		"airport":             func(f *FlightResult) { f.Legs[0].ArrivalAirport.Code = "MAD" },
		"date-only":           func(f *FlightResult) { f.Legs[0].DepartureTime = "2027-01-21" },
		"unknown-zone":        func(f *FlightResult) { f.Legs[0].DepartureTime = "2027-01-21T08:00:00" },
		"missing connection":  func(f *FlightResult) { f.Stops = 1 },
		"summary with number": func(f *FlightResult) { f.Warnings = []string{"provider_summary_without_segments"} },
	} {
		t.Run(name, func(t *testing.T) {
			other := base.Clone()
			mutate(&other)
			if got := ResolveFlightSources([]FlightResult{base, other}); len(got) != 2 {
				t.Fatalf("different or incomplete flights merged: %+v", got)
			}
		})
	}
	for _, warning := range []string{"intermediate_segments_not_supplied", "provider_summary_without_segments"} {
		summary := base.Clone()
		summary.Warnings = []string{warning}
		if got := ResolveFlightSources([]FlightResult{summary, summary}); len(got) != 2 {
			t.Fatalf("two incomplete summaries merged as a full itinerary: %s", warning)
		}
	}
	summary := groundRouteFixture("virail", 20, PriceLive, "https://virail.example/offer")
	summary.Legs = nil
	if got := ResolveGroundSources([]GroundRoute{summary, summary}); len(got) != 2 {
		t.Fatal("compact summary without physical segments was merged")
	}
	a := groundRouteFixture("a", 20, PriceLive, "https://a.example/offer")
	b := a.Clone()
	b.Legs[0].ServiceNumber = "N61"
	if got := ResolveGroundSources([]GroundRoute{a, b}); len(got) != 2 {
		t.Fatal("different physical bus services were merged")
	}
}

func TestTravelMCPGroundKeepsNestedCabinsAndProvenance(t *testing.T) {
	a := groundRouteFixture("virail", 15, PriceEstimated, "https://estimate.example/offer")
	a.Sources = []PriceSource{
		{Provider: "virail", RateID: "estimate", Price: 15, ComparablePrice: 15, Currency: "EUR", Provenance: PriceEstimated, Class: "second"},
		{Provider: "virail", RateID: "sleeper", Price: 30, ComparablePrice: 30, Currency: "EUR", Provenance: PriceLive, Class: "sleeper", SeatsLeft: ptrInt(2)},
		{Provider: "virail", RateID: "seat", Price: 30, ComparablePrice: 30, Currency: "EUR", Provenance: PriceLive, Class: "second", Seat: "window", SeatsLeft: ptrInt(1)},
	}
	b := groundRouteFixture("native", 40, PriceLive, "https://native.example/offer")
	got := ResolveGroundSources([]GroundRoute{a, b})
	if len(got) != 1 || len(got[0].Sources) != 4 || got[0].Price != 30 || got[0].PriceProvenance != PriceLive || got[0].Savings != 0 {
		t.Fatalf("nested cabin offers or provenance corrupted: %+v", got)
	}
}

func TestTravelMCPPartialStatusIsNeverExhaustive(t *testing.T) {
	for _, n := range []int{0, 3} {
		got := ComputeCompleteness([]ProviderStatus{{ID: "pricewin", Status: StatusPartial, Results: n}})
		if got.State != CompletenessPartial || got.MayClaimExhaustive() || got.Queried != 1 || got.Succeeded != 0 || !slices.Equal(got.Missing, []string{"pricewin"}) {
			t.Fatalf("partial poll (%d results) appeared complete: %+v", n, got)
		}
	}
}

func TestTravelMCPTransportFXRetainsRawAmountsAndBasis(t *testing.T) {
	quote := PriceSource{Provider: "remote", Price: 200, MaxPrice: 240, Currency: "USD", PriceBasis: "group_total", Passengers: ptrInt(2),
		ComparablePrice: 180, ComparableCurrency: "EUR", AllInPrice: 120, AllInBreakdown: "base fare and bag", Provenance: PriceLive}
	f := FlightResult{Price: 100, Currency: "USD", Legs: travelMCPFlightLegs(), Sources: []PriceSource{quote}}
	flights := ResolveFlightSources([]FlightResult{f})
	if flights[0].Price != 90 || flights[0].Currency != "EUR" || flights[0].ComparablePrice != 108 {
		t.Fatalf("flight FX/group/all-in axes mixed: %+v", flights[0])
	}
	r := groundRouteFixture("remote", 100, PriceLive, "https://remote.example")
	r.Sources = []PriceSource{quote}
	routes := ResolveGroundSources([]GroundRoute{r})
	if routes[0].Price != 90 || routes[0].Currency != "EUR" || routes[0].PriceMax != 108 || routes[0].ComparablePrice != 90 {
		t.Fatalf("ground FX/group axes mixed: %+v", routes[0])
	}
	for _, got := range []PriceSource{flights[0].Sources[0], routes[0].Sources[0]} {
		if got.Price != 200 || got.Currency != "USD" || got.PriceBasis != "group_total" || got.AllInPrice != 120 || *got.Passengers != 2 {
			t.Fatalf("raw quote overwritten: %+v", got)
		}
	}
	quote.Passengers = nil
	r.Sources = []PriceSource{quote}
	if got := ResolveGroundSources([]GroundRoute{r})[0]; got.Price != 0 || got.PriceProvenance != PriceUnavailable || got.Sources[0].Price != 200 {
		t.Fatalf("unknown ground party size guessed: %+v", got)
	}
}

func TestTravelMCPUnavailableQuotesStayVisibleWithoutWinning(t *testing.T) {
	unavailable := PriceSource{Provider: "openbnb", Price: 50, Currency: "EUR", PriceBasis: PriceBasisRoomTotal, Availability: "unavailable", Warnings: []string{"old_quote_warning"}}
	available := PriceSource{Provider: "pricewin", Price: 100, Currency: "EUR", PriceBasis: PriceBasisRoomTotal, Provenance: PriceEstimated, Warnings: []string{"indicative_only"}}
	h := HotelResult{Price: 50, Currency: "EUR", Sources: []PriceSource{unavailable, available}, PriceWarnings: []string{"old_quote_warning"}}
	FinalizeHotelResultPriceTrust(&h, "EUR", time.Now(), nil)
	if h.Price != 100 || h.PriceProvenance != PriceEstimated || h.Savings != 0 || len(h.Sources) != 2 || h.Sources[0].Price != 50 {
		t.Fatalf("unavailable quote won or original was dropped: %+v", h)
	}
	if slices.Contains(h.PriceWarnings, "old_quote_warning") || !slices.Contains(h.PriceWarnings, "indicative_only") || !slices.Contains(h.PriceWarnings, PriceWarningUnavailableOffers) || slices.Contains(h.PriceWarnings, PriceWarningPartialStayOffers) {
		t.Fatalf("quote warnings mixed: %v", h.PriceWarnings)
	}
}

func TestTravelMCPDetailSnapshotsArePreservedAndCloned(t *testing.T) {
	ref := SourceRef{Source: "pricewin", Namespace: "opentravel", ID: "property"}
	a := HotelResult{Name: "Hotel", SourceRefs: []SourceRef{ref}, SourceDetails: []HotelSourceDetails{{Source: "pricewin", Details: []byte(`{"all_rooms":["original"]}`)}}}
	b := a.Clone()
	b.SourceDetails = []HotelSourceDetails{{Source: "pricewin"}, {Source: "pricewin", Details: []byte(`{"all_rooms":["updated"],"unknown_field":true}`)}}
	got := MergeHotelResults([]HotelResult{a, b, a})
	if len(got) != 1 || len(got[0].SourceDetails) != 3 {
		t.Fatalf("detail snapshots collapsed or duplicated: %+v", got)
	}
	got[0].SourceDetails[0].Details[2] = 'X'
	if string(a.SourceDetails[0].Details) != `{"all_rooms":["original"]}` {
		t.Fatal("detail snapshot aliases original payload")
	}
}

func TestTravelMCPQuoteAndRoomReferencesDoNotDefineHotelIdentity(t *testing.T) {
	property := SourceRef{Source: "pricewin", Namespace: "opentravel", ID: "property"}
	a := HotelResult{Name: "Hotel", SourceRefs: []SourceRef{property, {Source: "pricewin", Namespace: "opentravel_room", ID: "double", Kind: "room"}}, Sources: []PriceSource{{Provider: "pricewin", RateID: "a", Price: 100, Currency: "EUR"}}}
	b := a.Clone()
	b.SourceRefs[1].ID = "suite"
	b.Sources[0].RateID = "b"
	if got := MergeHotelResults([]HotelResult{a, b}); len(got) != 1 || len(got[0].Sources) != 2 || len(got[0].SourceRefs) != 3 {
		t.Fatalf("different room IDs prevented a proven property merge: %+v", got)
	}
	for _, kind := range []string{"aggregate", "quote", "rate", "room"} {
		a.SourceRefs = []SourceRef{{Source: "pricewin", Namespace: "internal", ID: "shared", Kind: kind}}
		b.SourceRefs = a.SourceRefs
		if got := MergeHotelResults([]HotelResult{a, b}); len(got) != 2 {
			t.Fatalf("%s ID treated as property identity", kind)
		}
	}
}

func TestTravelMCPUnconfirmedPriceDatesCannotWinEvenWhenStringsMatch(t *testing.T) {
	for _, availability := range []string{"unknown_dates", "partial_stay", "date_mismatch"} {
		h := HotelResult{Sources: []PriceSource{{Provider: "openbnb", Price: 100, Currency: "EUR", CheckIn: "2030-01-21", CheckOut: "2030-01-25", RequestedCheckIn: "2030-01-21", RequestedCheckOut: "2030-01-25", Availability: availability}}}
		FinalizeHotelResultPriceTrust(&h, "EUR", time.Now(), nil)
		if h.Price != 0 || h.PriceProvenance != PriceUnavailable || h.Sources[0].Price != 100 || !slices.Contains(h.PriceWarnings, PriceWarningPartialStayOffers) {
			t.Fatalf("unconfirmed date-price relationship became bookable: %s %+v", availability, h)
		}
	}
}
