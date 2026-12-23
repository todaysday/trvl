package hotels

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/breaker"
	"github.com/MikkoParkkola/trvl/internal/consent"
	"github.com/MikkoParkkola/trvl/internal/destinations"
	"github.com/MikkoParkkola/trvl/internal/logredact"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/providers"
	"github.com/MikkoParkkola/trvl/internal/searchctx"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

var (
	defaultClient     *batchexec.Client
	defaultClientOnce sync.Once
)

// HotelRateManager is the shared rate manager for hotel providers.
var HotelRateManager = NewRateManager()

// hotelBreaker is the shared circuit breaker for the hand-rolled scraper
// fan-out. A scraper that fails DefaultThreshold times in a row (dead cookie,
// blocked endpoint, hard 429) is skipped for DefaultCooldown instead of being
// hammered on every search, then retried via a half-open probe.
var hotelBreaker = breaker.New()

// SearchBooking searches hotels on Booking.com. Overridable in tests.
var SearchBooking = defaultSearchBooking

// fetchHotelPageFullFn is the seam for fetching one Google Hotels page. Tests
// override it to exercise the degrade-gracefully path when Google is blocked.
var fetchHotelPageFullFn = fetchGoogleHotelPage

// hotelGroup deduplicates concurrent in-flight searches with identical parameters.
var hotelGroup searchctx.Group

const (
	sharedHotelSearchTimeout = 120 * time.Second
	googleDiscoveryTimeout   = 20 * time.Second
)

// hotelAuxProviderTimeout is a variable so timeout behavior can be exercised
// deterministically without making regression tests wait ten seconds.
var hotelAuxProviderTimeout = 10 * time.Second

// externalProviderRuntime is set by the MCP server when providers are configured.
// It is nil when no external providers are available.
var (
	externalProviderRuntime   *providers.Runtime
	externalProviderRuntimeMu sync.RWMutex
)

// SetExternalProviderRuntime configures the external provider runtime for hotel searches.
func SetExternalProviderRuntime(rt *providers.Runtime) {
	externalProviderRuntimeMu.Lock()
	externalProviderRuntime = rt
	externalProviderRuntimeMu.Unlock()
}

// getExternalProviderRuntime returns the current external provider runtime.
func getExternalProviderRuntime() *providers.Runtime {
	externalProviderRuntimeMu.RLock()
	defer externalProviderRuntimeMu.RUnlock()
	return externalProviderRuntime
}

// DefaultClient returns a shared batchexec.Client for the hotels package.
// The client is created once and reused across all requests, enabling
// connection reuse and shared rate limiting.
func DefaultClient() *batchexec.Client {
	defaultClientOnce.Do(func() {
		defaultClient = batchexec.NewClient()
		// Hotel searches make many sequential page requests across multiple
		// sort orders. Google Travel rate-limits at ~2 req/s; the default
		// 10 req/s triggers persistent 429 blocks.
		defaultClient.SetRateLimit(2)
	})
	return defaultClient
}

type hotelPageCoverage struct{ reason string }

func (opts HotelSearchOptions) markLimited(reason string) {
	if opts.pageCoverage != nil {
		opts.pageCoverage.reason = reason
	}
}

// DefaultDatedSort ranks the whole stay on public searches with fixed dates.
const DefaultDatedSort = "total_price"

// HotelSearchOptions configures a hotel search.
type HotelSearchOptions struct {
	HostelworldInventory string
	SeparateUnverified   bool
	// Per-provider local report. Never shared across concurrent providers.
	pageCoverage *hotelPageCoverage
	// A name search with an explicit city uses this for free-text backends.
	// Other providers see the city only, so each runs at most once.
	propertyQuery               string
	googleLookup                bool   // live verification must not use a cached discovery list
	HotelName                   string // Optional PriceWin property filter, separate from the destination.
	Area                        string // Optional PriceWin neighborhood, landmark or beach.
	HotelsCombinedSites         []string
	HotelsCombinedExcludedSites []string
	HotelsCombinedTypes         []string
	HotelsCombinedStyles        []string
	HotelsCombinedDeals         []string
	Sources                     []string // nil/all = active providers; a specific selection never fans out elsewhere
	CheckIn                     string   // YYYY-MM-DD
	CheckOut                    string   // YYYY-MM-DD
	Guests                      int
	ChildrenAges                []int
	Rooms                       int
	Stars                       int    // 0 = any, 2-5 filter
	Sort                        string // e.g. "total_price", "price", "rating", "distance", "stars"
	DefaultSort                 bool   // caller supplied the default instead of an explicit price sort
	ForceRefresh                bool   // bypass cached Google discovery pages
	MaxPriceAge                 *int   // seconds since observation, nil uses the 10 minute limit
	Currency                    string // default "USD"

	// Post-fetch filters.
	MinPrice      float64 // minimum price per night (0 = no filter)
	MaxPrice      float64 // maximum price per night (0 = no filter)
	MinRating     float64 // minimum guest rating on 0-10 scale, e.g. 8.0 (0 = no filter)
	MaxDistanceKm float64 // max km from city center (0 = no filter)
	// StayTerm picks which prices the search returns: StayNightly (the
	// default), StayIncludeMonthly (long-stay accommodation search) or StayAuto
	// (hotel lists including monthly rental comparisons from 22 nights).
	StayTerm  StayTerm
	Amenities []string // required amenities, all must match (nil = no filter)
	CenterLat float64  // city center latitude (resolved automatically if 0)
	CenterLon float64  // city center longitude (resolved automatically if 0)

	// Enrichment options.
	EnrichAmenities bool // fetch detail pages for top hotels to get full amenity lists
	EnrichLimit     int  // max hotels to enrich (default: 5, max: 10)

	// EnrichRooms drills into the top-N ranked hotels for real room-level
	// pricing (Google/Booking/SerpAPI/Agoda). Opt-in and rate-limit aware.
	EnrichRooms      bool
	EnrichRoomsLimit int // max hotels to room-enrich (default: 5, max: 10)

	// Google defaults to one discovery page. Explicit pagination allows up
	// to maxPages per HTML order. Other providers retain their own limits.
	MaxPages int

	// FreeCancellation filters for hotels offering free cancellation when true.
	FreeCancellation bool

	// RefundableRequired filters for refundable rates when provider support
	// exists. Providers that cannot pre-filter still expose refundability in
	// room-level offers so callers can reject non-matching rates.
	RefundableRequired bool

	// PropertyType restricts results to a specific property category.
	// Accepted values: "hotel", "apartment", "hostel", "resort", "bnb", "villa".
	// Empty string means no filter.
	PropertyType string

	// Brand is a case-insensitive name substring applied to all sources.
	Brand string

	// The native Google Hotels RPC filters by brand family and active deals.
	GooglePin     *GooglePlacePin
	Brands        []string
	SpecialOffers bool

	// EcoCertified filters for hotels with sustainability certifications
	// (Google's "Eco-certified" badge). Applied server-side via the &ecof=1
	// URL parameter. When true, all returned hotels are marked EcoCertified.
	EcoCertified bool

	// Extended provider-specific filters passed through to external providers.
	MinBedrooms    int    // minimum bedrooms (Airbnb)
	MinBathrooms   int    // minimum bathrooms (Airbnb)
	MinBeds        int    // minimum beds (Airbnb)
	RoomType       string // "entire_home", "private_room", "shared_room", "hotel_room" (Airbnb)
	Superhost      bool   // Superhost-only (Airbnb)
	InstantBook    bool   // instant-bookable only (Airbnb)
	MaxDistanceM   int    // max distance from center in meters (Booking nflt=distance)
	Sustainable    bool   // eco/sustainable properties (Booking nflt=sustainable)
	MealPlan       bool   // breakfast/meal included (Booking nflt=mealplan)
	IncludeSoldOut bool   // include sold-out properties (Booking nflt=oos)

	// OpenBNB filters. Nil means omitted, including when a supplied map
	// coordinate or maximum quoted price is exactly zero.
	PlaceID, Cursor, SortOrder                                 string
	NELat, NELng, SWLat, SWLng, MaxTotalPrice                  *float64
	HostLanguages                                              []string
	GuestFavorite, Luxe, PrivateBathroom, DiscoverPartialStays bool
	Infants, Pets, MinReviewCount, TargetResults               int
	DateFlexibilityDays, MinPartialNights, MaxPartialSearches  int

	// Need-level amenities that should survive into provider/detail searches.
	MustHaveKitchen   bool
	MustHaveWifi      bool
	MustHaveWorkspace bool

	// Stealth opts into the operator-authorized stealth transport for the
	// Google Hotels fetch. It is DEFAULT OFF (zero value). Even when true,
	// stealth activates ONLY for a request whose host is on the operator
	// allowlist (TRVL_STEALTH_ALLOWLIST); a requested-but-unauthorized host
	// runs the normal path and logs a single refusal line. See internal/stealth.
	Stealth bool
	// Scope: does the location name a place or a property? See HotelSearchScope.
	Scope HotelSearchScope
}

// SearchHotels searches for hotels in the given location.
//
// The location can be a city name, address, or any text that Google Travel
// accepts as a destination query. Google uses one RPC or paginated HTML
// depending on the requested filters, ordering and room count.
func SearchHotels(ctx context.Context, location string, opts HotelSearchOptions) (*models.HotelSearchResult, error) {
	return SearchHotelsWithClient(ctx, DefaultClient(), location, opts)
}

// SearchHotelsWithClient is like SearchHotels but reuses the provided client.
func SearchHotelsWithClient(ctx context.Context, client *batchexec.Client, location string, opts HotelSearchOptions) (*models.HotelSearchResult, error) {
	res, _, err := searchHotelsCall(ctx, client, location, opts)
	return res, err
}

// searchHotelsCore performs the actual hotel search without singleflight wrapping.
// call records every Google request, in order, for the run's caller (#826).
func searchHotelsCore(ctx context.Context, client *batchexec.Client, location string, opts HotelSearchOptions, call *googleCall) (*models.HotelSearchResult, error) {
	ctx = destinations.WithSearchRates(ctx)
	textQuery := cmp.Or(opts.propertyQuery, location)
	googleLocation := normalizeHotelCity(textQuery)
	pageLimit := hotelPageLimit(opts.MaxPages)
	// Independent MCPs do not depend on Google's pages. Start their polling
	// immediately so native discovery cannot consume their 90-second budget.
	bridgeTasks := scopedAuxTasks(bridgeHotelTasks(location, opts), opts.Scope)
	bridgeDone := make(chan []hotelAuxOutcome, 1)
	go func() { bridgeDone <- collectHotelAuxTasks(ctx, hotelAuxProviderTimeout, bridgeTasks) }()

	// Ask Google for the intended ranking before the page cap. Only an
	// unranked, multi-page exploration benefits from diverse sort orders.
	sortOrders := googleSortOrders
	switch nativeHotelOrder(opts) {
	case "price", "cheapest":
		sortOrders = []string{"8"}
	case "rating":
		sortOrders = []string{"3"}
		if _, direction := sources.NormalizeHotelSort(opts.Sort, opts.SortOrder); direction == "asc" {
			// Google only offers highest-rated first. Avoid selecting the
			// opposite end of the inventory before ranking locally.
			sortOrders = []string{""}
		}
	case "":
		if pageLimit == 1 {
			sortOrders = []string{""}
		}
	default:
		// Other public orders have no known wire code. Rank locally.
		sortOrders = []string{""}
	}
	if opts.Scope == SearchScopeProperty || opts.propertyQuery != "" {
		sortOrders = []string{""}
	}

	// Check rate limit status and warn the user.
	// When throttled, requests may fail until the cooldown period elapses.
	// Use 'trvl rate-status' to check current provider status.
	if HotelRateManager.IsThrottled("google") {
		slog.Warn("Google Hotels is throttled — requests may fail until cooldown elapses. Use 'trvl rate-status'.")
	}
	if HotelRateManager.IsThrottled("booking") {
		slog.Warn("Booking.com is throttled — requests may fail until cooldown elapses (60s). Use 'trvl rate-status'.")
	}

	var totalAvailable int
	// googlePrimaryErr holds a failure of Google's primary-sort fetch. It is not
	// fatal on its own: auxiliary providers run in parallel and may still return
	// hotels. It is surfaced only if every provider comes back empty.
	var googlePrimaryErr, googlePageErr error
	var pageCapped bool
	// Accumulate raw results per-page; MergeHotelResults deduplicates at the end.
	var rawBatches [][]models.HotelResult
	var providerStatuses []models.ProviderStatus
	var providerStatusesMu sync.Mutex
	addProviderStatus := func(status models.ProviderStatus) {
		providerStatusesMu.Lock()
		providerStatuses = append(providerStatuses, status)
		providerStatusesMu.Unlock()
	}
	addProviderStatuses := func(statuses []models.ProviderStatus) {
		if len(statuses) == 0 {
			return
		}
		providerStatusesMu.Lock()
		providerStatuses = append(providerStatuses, statuses...)
		providerStatusesMu.Unlock()
	}

	// One deadline covers waiting for the client, retries, all pages, and
	// any compatible parse fallback. Other providers keep the parent context.
	googleCtx, cancelGoogle := context.WithTimeout(ctx, googleDiscoveryTimeout)
	defer cancelGoogle()
	googleCtx, recordGoogle := travelmcp.ObserveGoogleSearch(googleCtx, "google_hotels", "hotels")
	var useGoogleRPC bool
	if !sources.Allows(opts.Sources, "google_hotels") {
		sortOrders = nil
	} else if GoogleRPCSearch(opts) {
		sortOrders, pageLimit = sortOrders[:1], 1
	}
googleSearch:
	for sortIdx, googleSort := range sortOrders {
		// Brief cooldown between sort orders to avoid Google 429 rate limits.
		if sortIdx > 0 {
			select {
			case <-time.After(500 * time.Millisecond):
			case <-googleCtx.Done():
			}
		}

		// A refusal on any page terminates Google for this run, including
		// other sort orders. Earlier pages and independent providers survive.
		for page := 0; page < pageLimit; page++ {
			var current parseResult
			err := googleCtx.Err()
			if err == nil {
				current, err = fetchHotelPageFullFn(googleCtx, client, googleLocation, opts, page*pageSize, googleSort)
			}
			if current.fallbackErr != nil {
				call.note(0, current.fallbackErr)
			}
			if !current.cached {
				call.note(0, err)
			}
			if current.supplemented {
				call.note(0, current.supplementErr)
				if current.supplementErr == nil {
					HotelRateManager.RecordRequest("google")
				}
			}
			if err != nil {
				if sortIdx == 0 && page == 0 {
					googlePrimaryErr = err
				} else {
					googlePageErr = err
				}
				break googleSearch
			}
			useGoogleRPC = current.rpc
			if !current.cached {
				HotelRateManager.RecordRequest("google")
			}
			if sortIdx == 0 && page == 0 {
				totalAvailable = current.TotalAvailable
			}
			if len(current.Hotels) == 0 {
				break
			}
			rawBatches = append(rawBatches, tagHotelSource(current.Hotels, "google_hotels"))
			if current.supplementErr != nil {
				googlePageErr = current.supplementErr
				break googleSearch
			}
			if opts.googleLookup && opts.Scope == SearchScopeProperty && page+1 < pageLimit {
				if match := findBestNameMatch(current.Hotels, googleLocation); match != nil && hotelIDIsGooglePlaceID(match.HotelID) {
					break
				}
			}
			if totalAvailable > 0 && page*pageSize+len(current.Hotels) >= totalAvailable {
				break
			}
			if page+1 == pageLimit && (totalAvailable > 0 || len(current.Hotels) >= pageSize) {
				pageCapped = true
			}
		}
	}
	rememberGoogleListRefusal(ctx, call.refusal())
	googleRows := countHotelBatchResults(rawBatches)
	switch {
	case !sources.Allows(opts.Sources, "google_hotels"):
		// Not requested: no Google outcome belongs in this search.
	case googlePrimaryErr != nil && googleRows == 0:
		// Google's primary-sort fetch was blocked/failed and returned nothing
		// (a primary failure breaks the sort loop before any batch is kept, so
		// rawBatches is empty here). Classify the error — rate-limited bot-wall
		// vs hard failure — so the completeness model marks Google as MISSING
		// coverage rather than a definitive no-hit. Otherwise a bot-walled
		// primary provider would let renderers claim exhaustive coverage the
		// search never actually had. Mirrors the per-provider error handling the
		// auxiliary providers below already use.
		addProviderStatus(hotelProviderStatusFromError("google_hotels", "Google Hotels", googlePrimaryErr))
	case call.refusal() != nil:
		// Google answered, then refused a later page or sort: a partial
		// answer, never a complete one (#834).
		st := hotelProviderStatusFromError("google_hotels", "Google Hotels", call.refusal())
		st.Results = googleRows
		addProviderStatus(st)
	case googlePageErr != nil:
		st := hotelProviderStatusFromError("google_hotels", "Google Hotels", googlePageErr)
		st.Status, st.Results = models.StatusPartial, googleRows
		addProviderStatus(st)
	case useGoogleRPC && googleRows > 0:
		addProviderStatus(models.ProviderStatus{
			ID: "google_hotels", Name: "Google Hotels", Status: models.StatusPartial,
			Results: googleRows, Reason: "google_filtered_batch", Error: "Google Hotels returned one RPC batch. Ranking covers retrieved properties only.",
		})
	case pageCapped || totalAvailable > googleRows:
		addProviderStatus(models.ProviderStatus{
			ID: "google_hotels", Name: "Google Hotels", Status: models.StatusPartial,
			Results: googleRows, Reason: "page_limit", Error: "Only a subset of Google Hotels results was retrieved. Ranking covers fetched pages only.",
		})
	default:
		addProviderStatus(hotelProviderStatusFromResults("google_hotels", "Google Hotels", googleRows))
	}

	// Only the Google status has been appended at this point. Bridge
	// outcomes are collected separately below.
	if len(providerStatuses) > 0 && providerStatuses[0].ID == "google_hotels" {
		annotateGoogleRetry(&providerStatuses[0], client, errors.Join(googlePrimaryErr, googlePageErr))
		recordGoogle(providerStatuses[0])
	}

	// Run parallel searches against Trivago, optional Booking.com, and
	// user-configured external providers. All auxiliary providers are non-fatal:
	// failures log a warning and contribute zero results.
	auxOpts := opts
	auxOpts.Sort = nativeHotelOrder(opts)
	auxTasks := make([]hotelAuxTask, 0, 14)

	// addAux registers one auxiliary scraper under the shared circuit breaker.
	// A provider whose breaker is tripped is skipped (and surfaces an honest
	// circuit_broken status) rather than retried; otherwise its result/error is
	// recorded so the breaker trips after repeated failures and recovers on a
	// successful probe. Zero results without an error counts as success.
	addAux := func(id, name, source string, search func(context.Context, string, HotelSearchOptions) ([]models.HotelResult, error)) {
		var timeout time.Duration
		if id == "hostelworld" || id == "trivago" || id == "wunderflats" || id == "blueground" {
			timeout = sharedHotelSearchTimeout
		} else if id == "agoda" && opts.MaxPages > 1 {
			timeout = time.Duration(min(opts.MaxPages, 5)) * hotelAuxProviderTimeout
		}
		auxTasks = append(auxTasks, hotelAuxTask{
			timeout:   timeout,
			id:        id,
			name:      name,
			breakerID: id,
			run: func(providerCtx context.Context) hotelAuxOutcome {
				if hotelBreaker.Tripped(id) {
					return hotelAuxOutcome{statuses: []models.ProviderStatus{{
						ID:      id,
						Name:    name,
						Status:  models.StatusCircuitBroken,
						Error:   "skipped: recent failures tripped the circuit breaker",
						FixHint: "wait for the cooldown to elapse, then it retries automatically",
					}}}
				}
				query := location
				if id == "booking" {
					query = textQuery
				}
				providerOpts := monthlyProviderOptions(id, auxOpts)
				providerOpts.pageCoverage = &hotelPageCoverage{}
				res, err := search(providerCtx, query, providerOpts)
				if ctxErr := providerCtx.Err(); ctxErr != nil && (timeout == 0 || len(res) == 0) {
					slog.Warn(id+" search failed", "error", logredact.Err(ctxErr))
					return hotelAuxOutcome{
						statuses:      []models.ProviderStatus{hotelProviderStatusFromError(id, name, ctxErr)},
						breakerAction: hotelAuxBreakerFailure,
					}
				}
				if errors.Is(err, models.ErrNotApplicable) {
					// Not served here: no strike, no reset; nothing was learnt
					// about the provider's health.
					return hotelAuxOutcome{statuses: []models.ProviderStatus{hotelProviderStatusFromError(id, name, err)}}
				}
				if err != nil {
					slog.Warn(id+" search failed", "error", logredact.Err(err))
					return hotelAuxOutcome{
						statuses:      []models.ProviderStatus{hotelProviderStatusFromError(id, name, err)},
						breakerAction: hotelAuxBreakerFailure,
					}
				}
				if source != "" {
					res = tagHotelSource(res, source)
				}
				status := hotelProviderStatusFromResults(id, name, len(res))
				if reason := providerOpts.pageCoverage.reason; reason != "" {
					status.Status, status.Reason = models.StatusPartial, reason
					status.Error = "Ranking covers only the retrieved subset of " + name + " listings."
				}
				return hotelAuxOutcome{
					results:       res,
					statuses:      []models.ProviderStatus{status},
					breakerAction: hotelAuxBreakerSuccess,
				}
			},
		})
	}

	addAux("hostelworld", "Hostelworld", "hostelworld", SearchHostelworld)
	addAux("trivago", "Trivago", "", SearchTrivago)

	// HomeToGo vacation-rental aggregator (Airbnb/Vrbo/Booking + local hosts).
	// Non-fatal: failures log a warning and contribute zero results.
	addAux("hometogo", "HomeToGo", "hometogo", SearchHomeToGo)

	// Anyplace mid-term / nomad furnished-apartment provider (monthly-priced
	// furnished rentals, 30-night minimum — the relocation/nomad segment).
	// Non-fatal: failures log a warning and contribute zero results.
	// Wunderflats mid-term / furnished-apartment provider (monthly rentals that
	// hotel and short-term sources miss). Non-fatal: failures log a warning and
	// contribute zero results.
	// HousingAnywhere mid-term rental marketplace (furnished monthly lettings).
	// Algolia-backed; credentials are runtime-harvested. Non-fatal: failures log
	// a warning and contribute zero results.
	addAux("anyplace", "Anyplace", "anyplace", SearchAnyplace)

	// Uniplaces mid-term / student-housing provider (rooms, studios, apartments
	// for weeks-to-months stays that nightly-rate providers miss). Non-fatal:
	// failures log a warning and contribute zero results.
	addAux("uniplaces", "Uniplaces", "uniplaces", SearchUniplaces)

	// Wunderflats mid-term furnished-apartment provider (Germany & Europe,
	// monthly-priced furnished flats). Non-fatal: failures log a warning and
	// Landing (hellolanding.com) furnished mid-term apartment provider.
	// US month-to-month furnished apartments — fills the monthly-stay gap that
	// hotel/short-let providers miss. Non-fatal: failures log a warning and
	// contribute zero results.
	addAux("wunderflats", "Wunderflats", "wunderflats", SearchWunderflats)

	// HousingAnywhere mid-term marketplace (largest EU furnished-rental
	// inventory, Algolia-backed). Non-fatal: failures log a warning and
	// contribute zero results.
	addAux("housinganywhere", "HousingAnywhere", "housinganywhere", SearchHousingAnywhere)

	// Landing (hellolanding.com) US furnished month-to-month apartments.
	// Non-fatal: failures log a warning and contribute zero results.
	addAux("landing", "Landing", "landing", SearchLanding)

	// Spotahome mid-term furnished apartments (turbo-stream single-fetch .data).
	// Non-fatal: failures log a warning and contribute zero results.
	addAux("spotahome", "Spotahome", "spotahome", SearchSpotahome)

	// Flatio monthly furnished apartments (SSR markerData JSON). Non-fatal.
	addAux("flatio", "Flatio", "flatio", SearchFlatio)

	// Blueground monthly furnished apartments (__INITIAL_STATE__ list + detail
	// hop for price). Non-fatal: failures log a warning and contribute zero.
	addAux("blueground", "Blueground", "blueground", SearchBlueground)

	// Agoda OTA hotel search (GraphQL citySearch; resolve cityId via public
	// autocomplete, then a self-constructed x-gate-meta header — no API key,
	// cookies, or signature). Non-fatal: failures log a warning and contribute
	// zero results.
	addAux("agoda", "Agoda", "agoda", SearchAgoda)

	// Expedia OTA (opt-in, endpoint-gated). Expedia's hotel search surface is
	// Akamai Bot Manager-defended (HTTP 429 + captcha challenge for plain
	// clients), so it is never queried by default — the operator opts in by
	// pointing EXPEDIA_API_BASE at a reachable JSON availability endpoint. When
	// unconfigured we surface an honest not_configured status (with the
	// AKAMAI_BLOCK root cause and a fix hint) rather than a silent skip or a
	// fabricated empty result. Non-fatal in all cases.
	auxTasks = append(auxTasks, hotelAuxTask{id: "expedia", name: "Expedia", breakerID: "expedia", run: func(providerCtx context.Context) hotelAuxOutcome {
		if !expediaConfigured() {
			return hotelAuxOutcome{statuses: []models.ProviderStatus{{
				ID:          "expedia",
				Name:        "Expedia",
				Status:      models.StatusNotConfigured,
				Error:       "Expedia's public hotel search is Akamai Bot Manager-defended (HTTP 429 + captcha challenge); it is opt-in and requires a reachable endpoint",
				FixHint:     "set EXPEDIA_API_BASE to an authorised partner/Rapid API endpoint or a self-hosted proxy that returns the JSON availability API",
				FixHintCode: "AKAMAI_BLOCK",
			}}}
		}
		if hotelBreaker.Tripped("expedia") {
			return hotelAuxOutcome{statuses: []models.ProviderStatus{{
				ID:      "expedia",
				Name:    "Expedia",
				Status:  models.StatusCircuitBroken,
				Error:   "skipped: recent failures tripped the circuit breaker",
				FixHint: "wait for the cooldown to elapse, then it retries automatically",
			}}}
		}
		res, err := SearchExpedia(providerCtx, location, auxOpts)
		if ctxErr := providerCtx.Err(); ctxErr != nil {
			slog.Warn("expedia search failed", "error", logredact.Err(ctxErr))
			return hotelAuxOutcome{
				statuses:      []models.ProviderStatus{hotelProviderStatusFromError("expedia", "Expedia", ctxErr)},
				breakerAction: hotelAuxBreakerFailure,
			}
		}
		if err != nil {
			slog.Warn("expedia search failed", "error", logredact.Err(err))
			return hotelAuxOutcome{
				statuses:      []models.ProviderStatus{hotelProviderStatusFromError("expedia", "Expedia", err)},
				breakerAction: hotelAuxBreakerFailure,
			}
		}
		return hotelAuxOutcome{
			results:       tagHotelSource(res, "expedia"),
			statuses:      []models.ProviderStatus{hotelProviderStatusFromResults("expedia", "Expedia", len(res))},
			breakerAction: hotelAuxBreakerSuccess,
		}
	}})

	// Booking.com search — parallel with Google + Trivago + HomeToGo.
	// Booking.com uses AWS WAF which blocks automated requests. The search
	// is attempted but failures are expected and handled silently — the
	// function falls back gracefully to Google + Trivago results.
	addAux("booking", "Booking.com", "booking.com", SearchBooking)

	// External providers (user-configured via configure_provider MCP tool).
	// This includes any provider the user has set up: Booking.com, Airbnb,
	// VRBO and other external sources — all configured through the provider system.
	if eprt := getExternalProviderRuntime(); eprt != nil && sources.AnyRuntime(opts.Sources) {
		auxTasks = append(auxTasks, hotelAuxTask{id: "external", name: "Configured hotel providers", run: func(providerCtx context.Context) hotelAuxOutcome {
			lat, lon, err := ResolveLocation(providerCtx, location)
			if err != nil {
				slog.Warn("external providers: geocode failed", "error", logredact.Err(err))
				return hotelAuxOutcome{statuses: []models.ProviderStatus{hotelProviderStatusFromError("external", "Configured hotel providers", err)}}
			}
			filters := &providers.HotelFilterParams{
				MinPrice:          opts.MinPrice,
				MaxPrice:          opts.MaxPrice,
				PropertyType:      opts.PropertyType,
				Sort:              nativeHotelOrder(opts),
				Stars:             opts.Stars,
				MinRating:         opts.MinRating,
				Amenities:         opts.Amenities,
				FreeCancellation:  opts.FreeCancellation,
				Refundable:        opts.RefundableRequired,
				ChildrenAges:      opts.ChildrenAges,
				Rooms:             opts.Rooms,
				MinBedrooms:       opts.MinBedrooms,
				MinBathrooms:      opts.MinBathrooms,
				MinBeds:           opts.MinBeds,
				RoomType:          opts.RoomType,
				Superhost:         opts.Superhost,
				InstantBook:       opts.InstantBook,
				MaxDistanceM:      opts.MaxDistanceM,
				Sustainable:       opts.Sustainable,
				MealPlan:          opts.MealPlan,
				IncludeSoldOut:    opts.IncludeSoldOut,
				MustHaveKitchen:   opts.MustHaveKitchen,
				MustHaveWifi:      opts.MustHaveWifi,
				MustHaveWorkspace: opts.MustHaveWorkspace,
				Bounds:            resolvedBounds(location),
				MaxPages:          opts.MaxPages,
			}
			if opts.propertyQuery != "" {
				filters.Place = location
			}
			res, statuses, err := eprt.SearchHotels(providerCtx, textQuery, lat, lon,
				auxOpts.CheckIn, auxOpts.CheckOut, auxOpts.Currency, auxOpts.Guests, filters)
			if providerCtx.Err() != nil {
				return hotelAuxOutcome{statuses: []models.ProviderStatus{hotelProviderStatusFromError("external", "Configured hotel providers", providerCtx.Err())}}
			}
			if err != nil {
				slog.Warn("external providers search failed", "error", logredact.Err(err))
				if len(statuses) == 0 {
					statuses = []models.ProviderStatus{hotelProviderStatusFromError("external", "Configured hotel providers", err)}
				}
				return hotelAuxOutcome{statuses: statuses}
			}
			return hotelAuxOutcome{results: res, statuses: statuses}
		}})
	}

	auxTasks = selectedHotelAuxTasks(auxTasks, opts.Sources)
	auxTasks = scopedAuxTasks(auxTasks, opts.Scope)
	eligible := auxTasks[:0]
	monthly := allowsMonthly(opts)
	for _, task := range auxTasks {
		switch {
		case !monthly && MonthlyOnlyProvider(task.id):
			reason := "nightly_only"
			if opts.StayTerm == StayIncludeMonthly || opts.StayTerm == StayAuto {
				reason = "below_22_nights"
			}
			addProviderStatus(models.ProviderStatus{ID: task.id, Name: task.name, Status: models.StatusSkipped, Reason: reason})
		case task.id == "booking" && consent.CookiesDeclined() && consent.Tier2Declined():
			addProviderStatus(models.ProviderStatus{ID: task.id, Name: task.name, Status: models.StatusNotConfigured, Reason: "direct_search_unavailable", Error: "Direct Booking search is unavailable with browser access disabled."})
		default:
			eligible = append(eligible, task)
		}
	}
	auxTasks = eligible
	auxOutcomes := collectHotelAuxTasks(ctx, hotelAuxProviderTimeout, auxTasks)
	auxTasks = append(auxTasks, bridgeTasks...)
	auxOutcomes = append(auxOutcomes, (<-bridgeDone)...)
	var externalResults []models.HotelResult
	var searchMetadata *models.HotelSearchMetadata
	for index, outcome := range auxOutcomes {
		applyHotelAuxBreakerOutcome(auxTasks[index], outcome)
		if outcome.metadata != nil {
			searchMetadata = outcome.metadata
		}
		if len(outcome.results) > 0 {
			rawBatches = append(rawBatches, outcome.results)
			if auxTasks[index].id == "external" {
				externalResults = outcome.results
			}
		}
		addProviderStatuses(outcome.statuses)
	}

	// Deduplicate across all pages, sort orders, Trivago, and external
	// providers using name-normalisation + geo-proximity. MergeHotelResults
	// preserves all provider price sources and keeps the lowest price as the
	// primary.
	allBatches := rawBatches
	if len(externalResults) > 0 {
		slog.Info("external providers contributed results", "count", len(externalResults))
	}

	// Normalize currencies for truthful cross-currency ranking BEFORE merge (so
	// the merge headline compares within one currency) and before Min/Max filters.
	normalizeBatchesToTarget(ctx, allBatches, opts.Currency)

	hotels := models.MergeHotelResults(allBatches...)

	// Decide this before stay filters, but preserve and filter any dated
	// alternatives before returning the primary error.
	noExactOnGoogleFailure := len(hotels) == 0 && googlePrimaryErr != nil

	// Monthly rents are not nightly prices: every search leaves them out before
	// the headline is picked, except the long-stay one (StayIncludeMonthly) and
	// a hotel list comparing monthly rentals (StayAuto, #802), so no caller
	// that multiplies by nights ever sees a monthly rent.
	hotels, monthlyOmitted := applyStayTerm(hotels, opts)
	prepareSearchHotelStayPrices(hotels, opts)
	models.FinalizeHotelPriceTrust(hotels, opts.Currency, time.Now(), trustConverter(ctx))
	// FinalizeHotelPriceTrust may refresh Price/Currency from a source, so
	// re-assert ComparablePrice for any headline already in the target currency.
	ensureComparableInTargetCurrency(hotels, opts.Currency)
	annotateMonthlyRows(hotels, opts)

	// Resolve city center coordinates. Used for distance filter/sort and
	// for computing DistanceKm on every hotel (useful info for the user
	// even when no distance filter is active).
	// A name lookup has its own town and radius checks. In particular,
	// choosing among matches must not discard a sole exact-name match.
	explicitArea := len(opts.Sources) == 1 && opts.Sources[0] == "openbnb" && (opts.NELat != nil || opts.PlaceID != "") && opts.MaxDistanceKm == 0
	geoRows := hotels
	if len(geoRows) == 0 && searchMetadata != nil {
		geoRows = searchMetadata.Alternatives
	}
	if !explicitArea && len(geoRows) > 0 && opts.CenterLat == 0 && opts.CenterLon == 0 && opts.Scope != SearchScopeProperty && opts.propertyQuery == "" {
		lat, lon, err := ResolveLocation(ctx, location)
		if err == nil {
			opts.CenterLat = lat
			opts.CenterLon = lon
		} else {
			slog.Warn("geocode failed, falling back to hotel median", "location", location, "error", logredact.Err(err))
			// Fallback: use the median of hotel coordinates as the center.
			// This gives a reasonable approximation when the external geocoder
			// is unavailable (rate-limited, network error, etc.).
			if lat, lon, ok := medianHotelCoords(geoRows); ok {
				opts.CenterLat = lat
				opts.CenterLon = lon
			}
		}
	}

	var unknown []models.HotelResult
	if searchMetadata != nil && len(searchMetadata.Alternatives) > 0 {
		// The same local criteria apply, but these quotes keep their own
		// dates, price units and provider order. Never deduplicate by listing.
		alts := make([]models.HotelResult, 0, len(searchMetadata.Alternatives))
		for _, alt := range searchMetadata.Alternatives {
			dates := opts
			if len(alt.Sources) > 0 {
				dates.CheckIn, dates.CheckOut = alt.Sources[0].CheckIn, alt.Sources[0].CheckOut
			}
			matched, _, _ := partitionBudget(ctx, []models.HotelResult{alt}, dates, &unknown)
			alts = append(alts, matched...)
		}
		for i := range unknown {
			unknown[i].OriginalSection = "date_alternatives"
		}
		for i := range alts {
			alts[i].AdultsOnly = alts[i].AdultsOnly || models.IsAdultsOnly(alts[i].Name, alts[i].Description)
		}
		searchMetadata.Alternatives = alts
	}
	if noExactOnGoogleFailure {
		statuses := coalesceProviderStatuses(providerStatuses)
		return &models.HotelSearchResult{
			Hotels: []models.HotelResult{}, PriceUnverified: unknown, ProviderStatuses: statuses,
			SearchMetadata: searchMetadata,
			Completeness:   models.ComputeCompleteness(statuses),
		}, googlePrimaryErr
	}

	// Log pre-filter counts by source for debugging merge visibility.
	if len(externalResults) > 0 {
		slog.Info("pre-filter hotel counts",
			"total", len(hotels),
			"google", countBySource(hotels, "google_hotels"),
			"trivago", countBySource(hotels, "trivago"),
			"external", countExternalSources(hotels),
		)
	}

	// Apply post-filters.
	hotels, farther, unpriced := partitionBudget(ctx, hotels, opts, &unknown)
	// The cap is only applied when the centre is known (same test as the filter).
	appliedCapKm := 0.0
	if opts.CenterLat != 0 || opts.CenterLon != 0 {
		appliedCapKm = opts.MaxDistanceKm
	}

	if len(externalResults) > 0 {
		slog.Info("post-filter hotel counts",
			"total", len(hotels),
			"external_surviving", countExternalSources(hotels),
		)
	}

	// Sort results.
	sortHotelSearch(hotels, opts)

	// Compute distance from city center for every hotel with coordinates.
	// This is always useful context for the user, not just for filtering.
	if opts.CenterLat != 0 || opts.CenterLon != 0 {
		for i := range hotels {
			if hotels[i].Lat != 0 || hotels[i].Lon != 0 {
				hotels[i].DistanceKm = Haversine(opts.CenterLat, opts.CenterLon, hotels[i].Lat, hotels[i].Lon)
			}
		}
	}

	// Enrich top hotels with full amenity data from detail pages.
	if opts.EnrichAmenities && googleCtx.Err() == nil && call.refusal() == nil && sources.Allows(opts.Sources, "google_hotels") {
		hotels = enrichHotelAmenities(googleCtx, hotels, opts.EnrichLimit)
	}

	// Enrich top hotels with real room-level pricing via the unified
	// drill-down (Google/Booking/SerpAPI/Agoda). Runs before confidence
	// annotation so the verified room price is scored.
	if opts.EnrichRooms {
		hotels = enrichBridgeHotelResults(ctx, hotels, location, opts)
		if sources.Allows(opts.Sources, "booking") || sources.Allows(opts.Sources, "agoda") {
			hotels = enrichHotelRoomsAt(ctx, hotels, opts, location)
		} else if googleCtx.Err() == nil && call.refusal() == nil && sources.Allows(opts.Sources, "google_hotels") {
			hotels = enrichHotelRoomsAt(googleCtx, hotels, opts, location)
		}
		// Enrichment appends verified room prices as new sources after the
		// initial finalize+sort, so re-run both: the verified room price wins
		// the headline (verified leads) and re-ranks ahead of cheaper teasers.
		prepareSearchHotelStayPrices(hotels, opts)
		models.FinalizeHotelPriceTrust(hotels, opts.Currency, time.Now(), trustConverter(ctx))
		// Enrichment may have adopted a verified price in the target currency;
		// re-assert ComparablePrice so ranking stays cross-currency honest.
		ensureComparableInTargetCurrency(hotels, opts.Currency)
		annotateMonthlyRows(hotels, opts)
		// A new verified price can cross a requested budget boundary.
		var newlyUnpriced int
		hotels, _, newlyUnpriced = partitionBudget(ctx, hotels, opts, &unknown)
		unpriced += newlyUnpriced
		sortHotelSearch(hotels, opts)
	}

	for i := range hotels {
		hotels[i].UnverifiedAmenities = models.UnverifiedAmenities(hotels[i].Amenities, opts.Amenities)
	}

	// When the eco-certified filter is active, all returned hotels have
	// Google's sustainability certification — mark them accordingly.
	if opts.EcoCertified {
		for i := range hotels {
			hotels[i].EcoCertified = true
		}
	}

	// A generic Google search is only a fallback for searches using Google.
	// Never give an unpriced external listing a fabricated seller link.
	var bookingURL string
	for i := range hotels {
		if hotels[i].BookingURL == "" && sources.Allows(opts.Sources, "google_hotels") &&
			(NativeHotelID(hotels[i]) != "" || hotels[i].HeadlineProvider == "google_hotels" ||
				(len(hotels[i].SourceRefs) == 0 && hotels[i].PriceProvenance != models.PriceUnavailable)) {
			if bookingURL == "" {
				bookingURL = buildHotelBookingURL(googleLocation, opts)
			}
			hotels[i].BookingURL = bookingURL
		}
	}

	// Mark adults-only properties so renderers and child-aware filters can act
	// on them. Detection is centralised here so every provider path benefits.
	for i := range hotels {
		if models.IsAdultsOnly(hotels[i].Name, hotels[i].Description) {
			hotels[i].AdultsOnly = true
		}
	}

	providerStatuses = coalesceProviderStatuses(providerStatuses)

	annotateHotelConfidence(hotels, time.Now())

	result := &models.HotelSearchResult{
		Success:          hotelSourcesAnswered(providerStatuses, len(hotels)+len(unknown)),
		Count:            len(hotels),
		TotalAvailable:   totalAvailable,
		MaxDistanceKm:    appliedCapKm,
		FartherOmitted:   farther,
		UnpricedOmitted:  unpriced,
		PriceUnverified:  unknown,
		MonthlyOmitted:   monthlyOmitted,
		Hotels:           hotels,
		ProviderStatuses: providerStatuses,
		SearchMetadata:   searchMetadata,
		Completeness:     models.ComputeCompleteness(providerStatuses),
	}
	return result, nil
}

func cloneHotelSearchResult(shared *models.HotelSearchResult) *models.HotelSearchResult {
	if shared == nil {
		return nil
	}
	// singleflight.Do shares the winner's *HotelSearchResult pointer across all
	// callers. Trip planning and preference filters rewrite Count / Hotels and may
	// mutate nested hotel slices, so each caller needs an independent deep copy.
	cp := *shared
	cp.SearchMetadata = shared.SearchMetadata.Clone()
	cp.PriceUnverified = slices.Clone(shared.PriceUnverified)
	for i, h := range cp.PriceUnverified {
		cp.PriceUnverified[i] = h.Clone()
	}
	if shared.Hotels != nil {
		cp.Hotels = make([]models.HotelResult, len(shared.Hotels))
		for i, hotel := range shared.Hotels {
			cp.Hotels[i] = hotel.Clone()
		}
	}
	if shared.ProviderStatuses != nil {
		cp.ProviderStatuses = append([]models.ProviderStatus(nil), shared.ProviderStatuses...)
	}
	cp.Completeness = shared.Completeness.Clone()
	return &cp
}

func sharedHotelResult(v any, err error) (*models.HotelSearchResult, error) {
	if err != nil {
		if r, ok := v.(*models.HotelSearchResult); ok {
			return cloneHotelSearchResult(r), err
		}
		return nil, err
	}
	return cloneHotelSearchResult(v.(*models.HotelSearchResult)), nil
}
