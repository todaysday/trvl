// Package travelmcp adapts independent tourist MCPs to trvl's existing models.
// Search orchestration and merging remain in the existing domain pipelines.
package travelmcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/mcpbridge"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/providers"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

type HotelRequest struct {
	SeparateUnverified bool `json:"-"`
	// OpenBNB accepts zero coordinates and a literal zero total budget.
	PlaceID, Cursor, SortOrder                                 string
	NELat, NELng, SWLat, SWLng, MaxTotalPrice                  *float64
	HostLanguages                                              []string
	GuestFavorite, Luxe, PrivateBathroom, DiscoverPartialStays bool
	Infants, Pets, MinReviewCount, TargetResults               int
	DateFlexibilityDays, MinPartialNights, MaxPartialSearches  int

	Superhost, InstantBook                                                                                           bool
	RoomType                                                                                                         string
	HotelName, Area                                                                                                  string
	HotelsCombinedStyles, HotelsCombinedDeals, HotelsCombinedTypes, HotelsCombinedSites, HotelsCombinedExcludedSites []string
	Location, CheckIn, CheckOut, Currency, Sort, PropertyType                                                        string
	Adults, Rooms, Limit, MaxPages, Stars, MinBedrooms, MinBeds, MinBathrooms                                        int
	ChildrenAges                                                                                                     []int
	Amenities                                                                                                        []string
	MinPrice, MaxPrice, MinRating                                                                                    float64
	RefundableRequired                                                                                               bool
}

type FlightRequest struct {
	Origin, Destination, Date, ReturnDate, Currency, CabinClass string
	Adults                                                      int
}

type GroundRequest struct {
	From, To, Date, ReturnDate, Type, Currency string
	Adults                                     int
}

type configuration struct {
	MCPServers map[string]json.RawMessage `json:"mcpServers"`
}

var ErrNotConfigured = errors.New("MCP source is not configured")
var ErrDisabled = errors.New("MCP source is disabled")
var ErrUnsupported = errors.New("source does not support the requested operation")

func sourceConfig(source string) (mcpbridge.Config, error) {
	// Never start a removed backend from an old mounted config.
	if sources.Retired(source) {
		return mcpbridge.Config{}, ErrUnsupported
	}
	path := os.Getenv("TRVL_MCP_CONFIG")
	if path == "" {
		return mcpbridge.Config{}, ErrNotConfigured
	}
	f, err := os.Open(path)
	if err != nil {
		return mcpbridge.Config{}, fmt.Errorf("read TRVL_MCP_CONFIG: %w", ErrNotConfigured)
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil || info.Size() > 1<<20 {
		return mcpbridge.Config{}, errors.New("TRVL_MCP_CONFIG exceeds the configuration size limit")
	}
	var cfg configuration
	dec := json.NewDecoder(io.LimitReader(f, 1<<20))
	if err := dec.Decode(&cfg); err != nil {
		return mcpbridge.Config{}, errors.New("invalid TRVL_MCP_CONFIG JSON")
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return mcpbridge.Config{}, errors.New("TRVL_MCP_CONFIG must contain one JSON object")
	}
	raw, ok := cfg.MCPServers[source]
	if !ok {
		return mcpbridge.Config{}, ErrNotConfigured
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return mcpbridge.Config{}, errors.New("invalid source connection configuration")
	}
	for key := range fields {
		if strings.EqualFold(key, "enabled") {
			return mcpbridge.Config{}, errors.New("source activation must be migrated to the provider registry")
		}
	}
	var c mcpbridge.Config
	if err := json.Unmarshal(raw, &c); err != nil {
		return mcpbridge.Config{}, errors.New("invalid source connection configuration")
	}
	if !validSourceConnection(source, c) {
		return mcpbridge.Config{}, errors.New("invalid source connection configuration")
	}
	enabled, err := providers.ForkEnabled(source)
	if err != nil {
		return mcpbridge.Config{}, fmt.Errorf("read provider state: %w", err)
	}
	if !enabled {
		return mcpbridge.Config{}, ErrDisabled
	}
	if c.TimeoutSeconds < 0 || c.TimeoutSeconds > 180 {
		return mcpbridge.Config{}, errors.New("MCP timeout_seconds must be in 1..180")
	}
	return c, nil
}

func Enabled(source string) bool { _, err := sourceConfig(source); return err == nil }

func connect(ctx context.Context, source string) (context.Context, *mcpbridge.Client, func(), error) {
	cfg, err := sourceConfig(source)
	if err != nil {
		return ctx, nil, func() {}, err
	}
	ctx, cancel := context.WithTimeout(ctx, cfg.Timeout())
	c, err := mcpbridge.Open(ctx, cfg)
	if err != nil {
		cancel()
		return ctx, nil, func() {}, err
	}
	return ctx, c, func() { c.Close(); cancel() }, nil
}

func providerStatus(source string, count int, err error) models.ProviderStatus {
	s := models.ProviderStatus{ID: source, Name: source, Results: count, Status: models.StatusOK}
	if err == nil {
		return s
	}
	s.Error = err.Error()
	s.Status = models.ClassifyProviderError(err)
	if s.Status == models.StatusTimeout {
		// Retain the cause even when a usable snapshot changes the outcome.
		s.Reason = models.ReasonTimeout
	}
	if errors.Is(err, ErrNotConfigured) {
		s.Status = models.StatusNotConfigured
		s.FixHint = "Configure this source in TRVL_MCP_CONFIG."
	}
	if errors.Is(err, ErrUnsupported) {
		s.Status = models.StatusSkipped
		s.Reason = models.ReasonUnsupported
	}
	if errors.Is(err, ErrDisabled) {
		s.Status = models.StatusDisabled
	}
	if errors.Is(err, errVirailIncomplete) {
		s.Status = models.StatusPartial
		s.Reason = "completion_unknown"
	}
	if count > 0 {
		s.Status = models.StatusPartial
	}
	return s
}

func SearchHotels(ctx context.Context, source string, req HotelRequest) ([]models.HotelResult, models.ProviderStatus) {
	rows, status, _ := SearchHotelsWithMetadata(ctx, source, req)
	return rows, status
}

// SearchHotelsWithMetadata keeps coverage and other-date quotes separate
// from the rows eligible for comparison on the requested dates.
func SearchHotelsWithMetadata(ctx context.Context, source string, req HotelRequest) (results []models.HotelResult, status models.ProviderStatus, metadata *models.HotelSearchMetadata) {
	defer recordSourceHealth(source, "hotels", time.Now(), &status)
	if req.Adults < 1 {
		req.Adults = 2
	}
	if req.Rooms < 1 {
		req.Rooms = 1
	}
	if req.Currency == "" {
		req.Currency = "USD"
	}
	if source == "hotelscombined" {
		if _, err := sourceConfig(source); err != nil {
			return nil, providerStatus(source, 0, err), nil
		}
		rows, err := searchHotelsCombined(ctx, req)
		return rows, providerStatus(source, len(rows), err), nil
	}
	if req.Rooms != 1 && source == "openbnb" {
		return nil, providerStatus(source, 0, fmt.Errorf("%w: source cannot price multiple rooms", ErrUnsupported)), nil
	}
	ctx, client, close, err := connect(ctx, source)
	if err != nil {
		return nil, providerStatus(source, 0, err), nil
	}
	defer close()
	var hotels []models.HotelResult
	switch source {
	case "openbnb":
		hotels, metadata, err = searchOpenBNB(ctx, client, req)
	case "pricewin":
		hotels, err = searchPriceWinHotels(ctx, client, req)
	default:
		err = ErrUnsupported
	}
	status = providerStatus(source, len(hotels), err)
	if err != nil && metadata != nil && len(metadata.Alternatives) > 0 {
		status.Status = models.StatusPartial
	}
	return hotels, status, metadata
}

func SearchFlights(ctx context.Context, source string, req FlightRequest) (results []models.FlightResult, status models.ProviderStatus) {
	defer recordSourceHealth(source, "flights", time.Now(), &status)
	if req.Adults < 1 {
		req.Adults = 1
	}
	if req.Currency == "" {
		req.Currency = "USD"
	}
	if req.CabinClass == "" {
		req.CabinClass = "economy"
	}
	if source == "virail" {
		if req.CabinClass != "economy" {
			return nil, providerStatus(source, 0, fmt.Errorf("%w: Virail cannot select a flight cabin", ErrUnsupported))
		}
		trips, err := virailTrips(ctx, GroundRequest{From: req.Origin, To: req.Destination, Date: req.Date, ReturnDate: req.ReturnDate, Currency: req.Currency, Adults: req.Adults})
		flights := mapVirailFlights(trips, req)
		return flights, providerStatus(source, len(flights), err)
	}
	ctx, client, close, err := connect(ctx, source)
	if err != nil {
		return nil, providerStatus(source, 0, err)
	}
	defer close()
	var flights []models.FlightResult
	switch source {
	case "pricewin":
		flights, err = searchPriceWinFlights(ctx, client, req)
	case "go2trip":
		flights, err = searchGo2Trip(ctx, client, req)
	default:
		err = ErrUnsupported
	}
	return flights, providerStatus(source, len(flights), err)
}

func SearchGround(ctx context.Context, source string, req GroundRequest) (results []models.GroundRoute, status models.ProviderStatus) {
	defer recordSourceHealth(source, "ground", time.Now(), &status)
	if source != "virail" && source != "12go" {
		return nil, providerStatus(source, 0, ErrUnsupported)
	}
	if req.Adults < 1 {
		req.Adults = 1
	}
	if req.Currency == "" {
		req.Currency = "USD"
	}
	if source == "12go" {
		if _, err := sourceConfig(source); err != nil {
			return nil, providerStatus(source, 0, err)
		}
		routes, err := newTwelveGoClient().search(ctx, req)
		return routes, providerStatus(source, len(routes), err)
	}
	trips, err := virailTrips(ctx, req)
	routes := mapVirailGround(trips, req)
	return routes, providerStatus(source, len(routes), err)
}

func quote(source, seller, id, link string, price float64, currency, basis string) models.PriceSource {
	ref := models.SourceRef{Source: source, ID: id, URL: link}
	q := models.PriceSource{Provider: source, Seller: seller, Price: price, Currency: currency, PriceBasis: basis,
		BookingURL: link, SourceRefs: []models.SourceRef{ref}, RetrievedAt: time.Now().UTC(), Freshness: "live", PriceConfidence: "unverified"}
	q.Provenance = models.PriceUnavailable
	if price > 0 && currency != "" {
		q.Provenance = models.PriceLive
	}
	return q
}

func datedQuote(q *models.PriceSource, req HotelRequest) {
	q.CheckIn, q.CheckOut = req.CheckIn, req.CheckOut
	q.RequestedCheckIn, q.RequestedCheckOut = req.CheckIn, req.CheckOut
	q.Adults, q.Rooms = ptr(req.Adults), ptr(req.Rooms)
	q.ChildrenAges = append([]int(nil), req.ChildrenAges...)
}

func ptr[T any](v T) *T { return &v }
