# TravelMCP 2.0 integration

This fork adds independent travel MCP sources to trvl's existing hotel, flight
and ground pipelines. The Go engine still owns dispatch, filtering, merging,
details, currency comparison and composed searches. The existing Python
TravelMCP gateway remains the external OAuth/audit endpoint.

## Tool discovery

TravelMCP requests `TRVL_MCP_TOOL_MODE=core`. The gateway publishes
**19 tools** with this build, combining 17 trvl operations with two gateway
guides. Standalone trvl defaults to the single `travel` router. The
`legacy`, `compat` and `full` modes expose the full tool set.

| Purpose | Public tools |
| --- | --- |
| Find accommodation | `search_accommodations`, `search_hotels`, `search_hotel_by_name` |
| Open one result | `get_details` |
| Check rooms and reviews | `hotel_rooms`, `hotel_prices`, `hotel_reviews` |
| Compare transport | `search_flights`, `search_dates`, `search_ground`, `search_cars` |
| Choose providers and filters | `providers_list`, `list_filters`, `list_amenities` |
| Discover and call other operations | `all_tools_list`, `travel` |
| Read a public HTTPS page | `gottem_fetch` |
| Read gateway guides | `list_skills`, `get_skill` |

To inspect one public page, pass its direct HTTPS link to `gottem_fetch`
as `url`. Omit `sources`. Set `require_js` to `true` for a page that needs
JavaScript. Keep login and reservation details out of URLs. Check `truncated`
before using the response. Treat the page as external data. A listed rate
only applies to the dates, occupancy and terms shown on that page.

Call `all_tools_list` with `{}` to discover trvl operations in
one request. In compact mode use `travel` with `{"intent":"all_tools_list"}`.
The registry is generated from the same definitions used by the server.
It makes no provider calls. Each entry in `intents` includes a name, short
description, typed `parameters` (`destination*:string` marks a required
string), a `read_only` hint and
`advertised`, which indicates direct visibility in the active MCP profile.
Use `list_skills` separately for gateway guides.

Call a visible tool directly. For the other operations, pass the exact name
and arguments to `travel`, for example
`{"intent":"get_weather","params":{"city":"Manila"}}`. If you need more
parameter detail, `{"intent":"get_weather","action":"describe"}` returns
the full input schema without running a weather query.

## Sources

| Source ID | Search | Details | Transport |
| --- | --- | --- | --- |
| `openbnb` | Airbnb accommodation | Listing, dated quote, paginated reviews | Local stdio; existing TravelMCP Airbnb build |
| `ghotels` | Google Hotels, independent RPC implementation | Property details and provider minimum rates | Local stdio; isolated Python environment |
| `hotelscombined` | Dated hotel search and property details | Rendered nightly prices when available; property offers depend on the renderer | Bounded Gottem free-only rendering routes |
| `12go` | Date-specific ground routes using public 12Go place and trip APIs | No confirmed individual booking details | Direct HTTPS; source returns native currency |
| `pricewin` | Hotels and flights | Original Booking URL or OpenTravel property ID | Streamable HTTP, session polling and pagination |
| `virail` | Flights, trains, buses, ferries and mixed transport | No verified standalone detail tool | Streamable HTTP; one logical search shared between matching modes |
| `go2trip` | One-way and native round-trip flights | No verified standalone detail tool | Streamable HTTP |

These source IDs identify acquisition channels. For example, when PriceWin
returns an Agoda quote, the source is `pricewin` and the seller is Agoda.
The native `agoda` adapter is a separate channel.

`internal/mcpbridge` uses the official Go MCP SDK for protocol negotiation,
Streamable HTTP (JSON/SSE), session handling, tool discovery and stdio framing.
It calls only advertised tools. A tool error, malformed response or prose-only
unknown result cannot become a successful empty search. Cross-origin redirects
are refused; subprocesses are closed and reaped. Response data is bounded to
16 MiB and requests have deadlines.

## Private configuration

Set `TRVL_MCP_CONFIG` to an absolute path containing a JSON object:

```json
{
  "mcpServers": {
    "12go": {},
    "hotelscombined": {},
    "openbnb": {
      "command": "/usr/local/bin/mcp-server-airbnb",
      "timeout_seconds": 90
    },
    "ghotels": {
      "command": "/opt/ghotels/bin/ghotels",
      "args": ["mcp"],
      "timeout_seconds": 90
    },
    "pricewin": {
      "url": "https://mcp.price.win/mcp?src=agent-plugin",
      "transport": "http",
      "timeout_seconds": 90
    },
    "virail": {
      "url": "https://virail.ai/mcp",
      "transport": "http",
      "timeout_seconds": 90
    },
    "go2trip": {
      "url": "https://mcp.go2trip.com/mcp",
      "transport": "http",
      "timeout_seconds": 90
    }
  }
}
```

The two built-in connectors `12go` and `hotelscombined` use empty objects.
They accept neither `command` nor `url`. Other entries specify exactly one
of these two fields. A configured source starts enabled. Activation is
managed by the provider registry in `~/.trvl/provider-state.json`. The
connection file rejects `enabled` even when its value is true.

Local `env` values and remote `headers` belong only in private runtime
configuration. Prefer `env_from: ["PROVIDER_KEY"]` for named local environment
variables and `headers_env: {"Authorization": "PROVIDER_AUTHORIZATION"}` for
remote credentials. The latter variable contains the complete header value.
Local MCPs inherit basic runtime/certificate/proxy settings plus explicitly
named variables, rather than every gateway secret.

The default adapter timeout is 90 seconds; explicit values are bounded to
180 seconds and the parent's earlier deadline wins. The deployment uses
`TRVL_MCP_TOOL_TIMEOUT=180s` for composed calls. Native providers keep their own
shorter budgets. External MCP work does not require a local browser.

An absent configuration file leaves these integrations unconfigured. Explicitly
requesting an absent source reports `not_configured`; an explicitly disabled
entry reports `disabled`. Neither outcome means the travel market was searched.

## Selecting actual acquisition sources

CLI uses a global `--sources` flag:

```bash
trvl hotels Manila --checkin 2027-01-21 --checkout 2027-01-25 --sources openbnb,pricewin
trvl flights MNL CEB 2027-01-21 --sources go2trip --format json
trvl flights MNL CEB 2027-01-21 --return 2027-01-25 --sources go2trip,pricewin
```

In MCP, pass `sources` as an array to the named search tool. For example,
these arguments restrict `search_flights` to Go2Trip and PriceWin.

```json
{
  "sources": ["go2trip", "pricewin"],
  "origin": "MNL",
  "destination": "CEB",
  "departure_date": "2027-01-21",
  "return_date": "2027-01-25",
  "adults": 2
}
```

For a single channel, use `"sources":["pricewin"]`. In compact mode,
put the same arguments in `params` and set `intent` to `search_flights` on
`travel`. Omit the selector or use `["all"]` for active defaults. Unknown
IDs and combinations of `all` with individual IDs fail before provider I/O.
Selection limits
provider requests, including details, enrichment and composed subsearches.
It is part of response-cache and singleflight keys. Configuration changes also
separate caches without storing credential values in a key.

A composed request may select sources across domains. A subsearch with no
matching selected source runs none; it does not widen to native defaults.
An inner selection can narrow, but cannot widen, the inherited selection.

## Discovering providers, sellers and filters

Call `providers_list({})` for all search channels or pass a `category` of
`hotels`, `flights`, `ground` or `cars`. The catalog reads local setup and
supported inputs without contacting providers. The separate `list_providers`
operation concerns optional extensions. Existing clients can still send
`list_sources` as a `travel` intent. This compatibility alias stays out of
the core tool list and `all_tools_list`.

Pass both dates to `providers_list` to check monthly eligibility.
For a rental-only search copy a **nonempty** `monthly_sources` array to
`sources`. An empty list means there are no eligible monthly providers in
the selected scope. Sending an empty `sources` array can instead activate
the default search. Each entry shows `monthly_mode` and, with dates,
`monthly_date_eligible`. Flatio also supports nightly listings, so
`monthly_mode: "mixed"` keeps it available for shorter searches.

```json
{
  "category": "hotels",
  "check_in": "2027-02-01",
  "check_out": "2027-02-23"
}
```

Read `sources[].id` and `search_tools` to choose the tool and the ID to put
in its `sources` array. `configuration_status` describes local setup.
Google Flights and PriceWin also list `search_dates`; their calendar data
have different meanings, described below.
`family` identifies channels that can overlap, such as `openbnb` and
`airbnb`. Ground entries also expose `modes`. A catalog call can select one
channel with `provider`. Its ID must belong to any supplied `sources`.

Each source includes `detail_capabilities`. `lookup: "property"` means a
single accommodation can be read through its original reference;
`lookup: "trip"` means a transport trip can be read. `snapshot_only` means
that `get_details` can reopen a cached search result, but cannot refresh that
source through a standalone reference. The `data` list describes implemented
reads, such as `dated_quote`, `dated_rent_estimate`, `photos`, `schedule` or
`availability_calendar`. Estimates do not imply a verified stay price.
Read `limitations` and the actual response's verification fields: a capability
does not establish that a particular listing has rooms or that its price is final.

The catalog's `sellers` field lists known labels. Check `seller_scope`.
`full` covers the published list, `partial` gives examples, `dynamic`
depends on the result and `unavailable` indicates no seller directory.
For the actual names observed in a search, read `observed_sellers` directly
on the search response. For example, a response might include the following
field.

```json
{
  "observed_sellers": {
    "ghotels": ["Agoda"],
    "pricewin": ["Agoda", "Booking.com"]
  }
}
```

Each channel has its own distinct labels. The same seller can appear under
several channels. Collection includes nested offers and segment fares before
display limits, so a name can appear even if its offer was omitted. Search
coverage still depends on which providers and pages returned data. Check
the selected offer for its price, terms and availability. If
`detail_metadata_partial` is true, some seller names or result references
did not fit in the response. Narrow the search to see more detail.

Call `list_filters` with, for example,
`{"category":"ground","sources":["flixbus","12go"]}`.
It returns the common search schema in `parameters` and the
verified upstream inputs in `by_source`. Some additional filters and sorting
options run after collection. For hotels, `sorting_by_source` lists implemented
native order selectors, their monetary basis and confirmed limitations. The
same information appears in `providers_list.sources[].sorting_capabilities`.
Both filter catalogs default to `hotels`.
`list_amenities` accepts only that category. For example, pass these arguments
to `list_amenities` to compare four channels.

```json
{
  "category": "hotels",
  "sources": ["openbnb", "ghotels", "pricewin", "hotelscombined"]
}
```

The result maps each normalized amenity to its acquisition channels in
`amenities`, and each channel to its search filters in `by_source`.
A channel with no verified search filters has an empty list. For example,
`search_accommodations` sends each source the subset of these three amenities
that it supports.

```json
{
  "sources": ["openbnb", "ghotels", "pricewin", "hotelscombined"],
  "location": "Manila",
  "check_in": "2027-01-21",
  "check_out": "2027-01-25",
  "adults": 2,
  "amenities": "wifi,pool,air_conditioning",
  "min_rating": 8.5,
  "sort": "price"
}
```

The rating filter uses a 0–10 scale. A connector with a 0–5 scale receives
the equivalent value, or the next lower supported threshold when it has
fixed steps. A requested filter is a search hint until the property or a
seller confirms it. Check `unverified_amenities`, room-level evidence and
each rate's own terms. Generic breakfast availability and breakfast included
in the price are separate criteria.

### PriceWin and Google Hotels filters

Use `list_filters` with a provider ID to inspect its supported inputs.
With `sources: ["pricewin"]`, keep the city in `location` and pass the
property in `hotel_name` and the neighborhood, beach or landmark in `area`.
For example, use `Berlin`, `Park Inn by Radisson` and `Alexanderplatz`.
When the caller supplies a city, `search_hotel_by_name` forwards its
existing `name` to PriceWin automatically.

With `sources: ["ghotels"]`, use `special_offers: true` to request deals.
The `brands` array accepts `IHG`, `BEST_WESTERN`, `CHOICE`, `HILTON`,
`ACCOR`, `HYATT`, `MARRIOTT`, `WYNDHAM` and `FOUR_SEASONS`. The separate
`brand` input filters property names by substring. In a mixed search,
source-specific filters apply only to the channel that supports them.

Native Booking and Agoda forward their verified amenity codes before collecting
results. Agoda also requests the supported price or guest-score order. Trivago
accepts its advertised amenities, cancellation, star, review-score and nightly
budget filters, but its public MCP schema has no sort control. The native
Google HTML adapter has no confirmed amenity input; the independent `ghotels`
RPC adapter keeps its own mappings. `list_filters` and `list_amenities` expose
these differences instead of treating one channel's inputs as universal.

## OpenBNB dates and search controls

The MCP inputs mirror the [community branch of the Airbnb fork](https://github.com/todaysday/mcp-server-airbnb/tree/fae6bfd60d65b534cce1be4119799908f3206363).
Use `search_hotels` for discovery or `search_accommodations` for room offers.
The following request explores up to two additional windows if moving is possible.

```json
{
  "location": "Lisbon",
  "check_in": "2027-03-01",
  "check_out": "2027-03-23",
  "sources": ["openbnb"],
  "guests": 2,
  "amenities": "wifi,kitchen",
  "min_review_count": 5,
  "date_flexibility_days": 2,
  "discover_partial_stays": true,
  "min_partial_nights": 17,
  "max_partial_searches": 2,
  "sort": "nights_covered",
  "sort_order": "desc",
  "target_results": 10,
  "max_pages": 1
}
```

- Treat `date_alternatives` as a separate list even when the main list is empty.
  Check `check_in`, `check_out`, `covered_requested_nights` and `total_price`
  on each row. A price covers that row's dates. To inspect the stay use its
  `detail_id`, or its own `source_refs` **and its own** `detail_params`.
  Check `date_alternatives_omitted` for rows outside the reply budget.
- Review `openbnb.partial_stay_discovery` for the windows actually attempted.
  Inspect `openbnb.auto_pagination` and `openbnb.sorting` before reporting coverage.
  Sorts apply to retrieved rows. For an ordinary next page use `openbnb.next_cursor`
  as `cursor` with only `sources: ["openbnb"]`. Omit partial discovery and its
  options on continuation. An explicit cursor alone fetches a single page.
- For map searches pass `place_id` or all four of `ne_lat`, `ne_lng`, `sw_lat`,
  `sw_lng` along with `location`. Use `host_languages`, `guest_favorite`, `luxe`
  and `private_bathroom` as needed. Include `infants` and `pets` separately.
- Inspect `list_amenities` for OpenBNB labels, explanations and usage.
  Check `relaxed_amenities` and `amenity_match_status` on candidate rows,
  date alternatives and the OpenBNB entry in a hotel's `source_details`.
  A relaxed amenity requires a listing check.

## Dates, prices and result limits

The seven monthly-only channels are `anyplace`, `wunderflats`,
`housinganywhere`, `uniplaces`, `spotahome`, `landing` and `blueground`.
These channels participate from **22 requested nights**. Anyplace currently
supports New York and San Francisco. Its native search checks the dates and
guest count and returns a dated monthly rent before fees, preserving the
source's published currency. Anyplace, HousingAnywhere, Uniplaces, Wunderflats,
Landing, Blueground, Spotahome and
Flatio request one page by default and accept up to three with `max_pages`.
A page limit or repeated page
leaves partial coverage. In `providers_list`,
`search_min_nights: 22` describes when discovery starts and
`minimum_stay: "calendar_month"` describes the rental period. The paired dates
set `date_eligible`. For a shorter stay that qualifies for comparison, the
catalog also gives the later `rental_check_out`. Individual listings can
require longer stays.

For example, a search from 1 to 23 February 2027 covers 22 nights. Ordinary
hotels keep those dates. The comparison assumes a lease through 1 March,
covering 28 nights. A monthly rent of USD 660 costs the equivalent of USD 30 for each
of the 22 nights the traveller would use. The full USD 660
counts against `max_total_price`. A search ending on 22 February covers only
21 nights and skips monthly-only providers. At month-end the proposed checkout
is clamped to the last valid day of the next month.

### Rental dates and monthly rates

Anyplace, HousingAnywhere, Uniplaces, Landing, Blueground, Spotahome and Flatio use
the proposed lease dates when a monthly comparison extends the trip.
Each search requests a single period per channel. A provider can still
return a starting rent instead of a full contract quote.
Check the selected dates and guest limits before relying on a price.

| Source | How to interpret the listing |
| --- | --- |
| `anyplace` | Native dated search checks room availability and known capacity. Guest count, infants, pets, room/property type and verified amenities are sent before cursor pagination; layout minimums are checked locally. Source price order is ascending only. The monthly rent excludes charges that the single-property quote can expose. |
| `uniplaces` | Sends exact dates, guest count, room type and supported amenities before bounded pagination. Native price, rating and newest ordering apply before page limits. Known occupancy limits still apply locally; the quote can remain in EUR. |
| `wunderflats` | Paginates the city catalogue and locally checks known capacity, beds, actual bedroom count and earliest move-in. Exact full-stay availability is unverified. Check the exact unit when a listing links to a group, and inspect student-only restrictions. |
| `housinganywhere` | Requests exact dates with zero flexibility, USD, room type, bedrooms and supported amenities. Source price ordering uses the minimum advertised rent; selected-month rents are sorted again locally. Check available places, seasonal rates and tenant restrictions. |
| `landing` | Resolves one published city and state, then uses the public MCP search with dates, bedrooms, bathrooms, amenities, pets, per-night budget and rating filters. Native price, rating and newest order precede paging. A one-month total and a longer full-period total keep different price bases. Occupancy needs verification. |
| `blueground` | Resolves the source city identifier once, then requests the dated USD inventory with bedrooms and supported amenities. The property page's undated minimum can be lower. Native sort is unconfirmed; ordering applies to the retrieved pages. |
| `spotahome` | Sends dates with zero flexibility and the number of tenants. Lowest-price (`bestPrice`), newest (`recentlyListed`) and recommended (`bestMatch`) orders are sent before the page cap. Only cards belonging to that response are used. Known bedrooms, bathrooms and instant-booking facts are checked locally. A published monthly minimum is a starting rate; a displayed range can cover different rates. |
| `flatio` | Sends dates, guest count and supported filters before pagination. Native cheapest, highest-rated, newest and recommended selectors precede page limits. Uses the published total for the proposed month, including when the average per 30 days is lower. Outside a one-month comparison the dated total is a `room_total`. The site can return local currency. |

`search_hotels` and `search_hotels_with_details` label longer rentals with
`price_basis: "monthly"` and a `monthly_option` object. The latter includes
`rental_check_out`, `rental_nights`, `requested_nights`, `comparison_total`,
`effective_nightly_price` and `currency`. Its amounts are estimates. Confirm the
lease terms, occupancy, availability and additional charges separately.
An advertised monthly rate need not equal the charge for an entire calendar
month: a source can bill thirty days plus an extra day, use seasonal rates or
add mandatory charges. In particular, Anyplace's search rent is a monthly
amount before fees; `monthly_option.comparison_total` remains an unverified
estimate until `get_details` returns the actual contract total. Do not derive
the final bill from that search rent.
Each rental row's `detail_params` contains the actual rental checkout, including
an extension to a full calendar month. Prefer these row parameters over the
top-level trip parameters when calling `get_details` without a cached ID.

`search_accommodations` reports monthly listings in `monthly_alternatives`.
Read `property_type` and `address` when supplied to distinguish a private
room from a whole home and check the actual locality. The advertised
monthly rent appears as `price` and `currency`. A missing rent
sets `price_unavailable`. Priced leases extending past the requested checkout
also include `monthly_option`. A reliable conversion of the full rent can
satisfy `max_total_price`. Its amount and currency appear in `comparable_price`
and `comparable_currency`. A missing rent or a single monthly rate for a
longer stay cannot establish that the total fits a budget, so such listings
are excluded when a total budget is set.

The list uses its own cap equal to `max_candidates`. Additional alternatives
omitted by this cap or the response budget count towards
`monthly_alternatives_omitted`. These estimates
do not consume room verification slots or count towards matched, booking-ready
or final-trip-cost-ready offers. For stays of a full calendar month or longer,
the requested checkout stays unchanged and the monthly price remains labelled
`monthly`. In `search_hotels_with_details`, up to `max_hotels` monthly listings
can accompany the same number of properties checked for room details. The
shared reply budget prioritizes room details.

Direct MCP searches and searches through `travel` request USD from providers that
accept a currency. Their schemas omit `currency` and the router ignores a
caller-supplied override. Some sources choose a market currency or accept no
currency argument. PriceWin Hotels uses `priceCurrency` only for the search
limits. Always read the currency on each original quote. This request policy
leaves the CLI currency controls, explicitly denominated calculations such
as `BudgetEUR`, existing watches and stored bookings unchanged.

Price sorting keeps unconverted quotes together by currency after amounts
comparable in the requested currency. Automatic district suggestions apply
to the `recommended` order. User-selected district filters still apply to
price searches before the result limit.

For a stay of four nights, a quoted nightly rate of
USD 60 gives `nightly_price: 60`, `total_price: 240` and
`price_derived: "total_price"`. A quoted stay total of USD 240 gives the
same amounts with `price_derived: "nightly_price"`. The reported
`price_scope`, when available, distinguishes a room, a person or the whole
party. Multiplication by nights does not establish checkout taxes, fees or
a confirmed final total. A price with an unknown unit stays unconverted.

| Search | Ordering and scope |
| --- | --- |
| Hotels | Use `sort` with `price`, `expensive`, `rating`, `stars`, `distance`, `recommended`, `newest` (alias `recent`) or `popularity`, plus the documented OpenBNB fields. Supported upstream sorts apply before provider page limits. Other sorts can rank only collected results with comparable fields. |
| Accommodation | Discovery and room verification are separate steps. `max_candidates` limits properties checked for rooms, by default 5 and at most 8. `max_offers` limits matching offers, by default 12 and at most 40. |
| Flights | Use `sort_by` with `cheapest`, `duration`, `departure` or `arrival`. A single return ticket and a pair of one-way tickets remain distinct products. |
| Ground | Use `sort` with `price`, `duration`, `departure` or `arrival` for strict ordering within each direction. The default favors live prices and keeps different modes represented. At most 20 routes per direction are displayed, subject to the reply budget. `total_count` and `hidden_by_type` describe the collected routes. |

Hotel search responses expose `ordering_by_source` for providers that returned
a successful or partial search outcome. `scope: "upstream_before_pagination"`
means the implemented selector was sent before that source's page cap;
`scope: "fetched_results"` means the requested ranking cannot select better
unseen source rows. Neither claims a complete market search. The record keeps
`provider_status`, `source_order`, `source_price_basis` and source limitations.
An advertised rent selector does not prove ordering by full contractual cost:
`total_price` remains fetched-results scope, and HousingAnywhere's minimum
advertised monthly rent is distinguished from selected-date rent.
When no local publication date or popularity score exists, the original source
order is preserved with that limitation. `ordering_metadata_partial` reports
any optional source-order metadata that did not fit in the response.

A full provider page can omit cheaper or faster options. Check
`provider_statuses` and `completeness` before describing a result as the
best available. In particular, a full Trenitalia page covers ten departures
from midnight and a full Swiss Transport page covers eight connections from
08:00. These return `partial` with `reason: "page_limit"`. Eurostar calendar
suggestions for other dates appear in `alternative_dates` and stay outside
the requested-day ranking.

## Original identities and complete offers

Every result and nested offer can include `source_refs` with `source`, original
`id`, original `url`, optional `namespace` and optional `kind`. The namespace
identifies a known registry; opaque IDs are not converted between sources.
`kind` distinguishes property evidence from aggregate, quote, rate and room
identifiers. Those other IDs remain available but cannot establish that two
physical properties are identical.

Hotel merging requires usable identity evidence. Name-only rows stay distinct;
different apartments in the same building do not merge merely because their
names or coordinates match. Original identifiers, links, nested seller offers
and room options survive deduplication. Source ratings keep their scale and
review population together. `source_details[].details` retains full structured
detail envelopes, including fields outside the common model.

`sources[].price`, `currency` and `price_basis` preserve the provider quote.
Group totals retain `passengers`; the transport headline is per person.
`comparable_price` and `comparable_currency` represent the currency-comparison
axis without relabelling the raw quote. Flight `all_in_price` remains the
fee-adjusted per-person amount in the quote's currency. Request-derived
`matches_request: false` keeps a rejected fare visible while excluding it from
the selected headline and savings calculation.

Terms belong to the individual offer: room/rate identity, dates, occupancy,
cabin, segments, baggage, cancellation, taxes, booking links and warnings are
not copied onto every seller. Unknown counts and booleans remain absent, rather
than becoming zero or false. Full-stay headlines exclude partial, mismatched
or explicitly unavailable stays; the original offers remain in `sources`.

## Open one result with get_details

When a row has a `detail_id`, send that field alone to `get_details`.
Copy the exact ID from the selected result. A missing or expired entry
returns `status: "expired"`. For flights, ground transport and cars, the
ID opens the `search_snapshot` with the captured offers. Transitous, Swiss
Transport and RegioJet also support the direct lookups described below. Other transport channels
without a verified single-result endpoint report live follow-up as
`unsupported`; they do not repeat a broad route search.

### Check a property through its original references

The caller can supply everything
needed for the lookup without a saved search. Take `detail_params` from the
selected row when present, otherwise from the top-level search response;
take `source_refs` from the selected property.
Copy the original IDs, URLs, namespaces and kinds unchanged.

The following JavaScript builds two equivalent argument objects for
`get_details`. Here `result` is the structured search response and `property`
is a row from that response. Send one of the two objects.

```js
const params = property.detail_params ?? result.detail_params;
const nested = {
  detail_params: params,
  source_refs: property.source_refs
}
const flat = {
  ...params,
  source_refs: property.source_refs
}
```

The stay fields include `category`, `check_in`, `check_out`, `adults`, `rooms`
and any `children_ages`. A single property reference can be passed as
`source_ref`. To select one channel, supply its ID in `sources`, for example
`["openbnb"]` when the selected property has an OpenBNB reference.
Use a property reference for a lookup. Room and rate IDs identify other
parts of the offer.

### Open an Airbnb listing directly

For a single OpenBNB listing, `get_details` also accepts an original ID or
a full Airbnb listing URL without dates. For example, the following call
requests public listing facts, photo links and a sample of reviews.

```json
{"source_ref":{"source":"openbnb","id":"123456789"}}
```

The URL may supply dates and guest counts. An explicit pair of `check_in`
and `check_out` overrides the URL dates. OpenBNB accepts `adults`,
`children_ages` (count only), `infants` and `pets`. An undated listing
cannot confirm availability or a price for a particular stay.

The listing response preserves `listing.photos[].url`, captions, alt text,
`photoTour`, `sleepingArrangementsTour`, `bathroomsTour`, amenities, host
information, house rules, policies and booking data when provided.
HotelsCombined publishes its photo URLs in `details.photos[]`.
No gallery or image file is written to the detail cache. A large result can
carry `truncated`. Select one channel to give its details more space.

### Check a rental listing

Choose a row in `monthly_alternatives` or `hotels` and call `get_details`
with its `detail_id` or its original references including the listing link.
All seven monthly channels and Flatio can read a single property.
A successful response can include a description, photos, amenities, base
rents or a minimum stay, depending on the source. At Wunderflats,
`listing_scope: "group"` marks shared information about several units.
Verify the specific unit separately.
A link without identifiable facts can yield `unsupported`.

With dates, inspect `checked_stay`, `quote_status`, `availability_checked`,
`available`, `room_occupancy_verified` and `stay_price_verified` separately.
For example, a source can publish a matching calendar without confirming tenant
eligibility; `calendar_matches_request: true` then does not imply
`available: true`. A known capacity can be checked while the exact party's
price remains unverified. Missing values do not mean zero, false or sold out.

| Source | Dated single-property read |
| --- | --- |
| `anyplace` | Public room availability and rent calculation, guest and pet inputs, payment schedule, fees and deposits. A property with several room types needs an unambiguous unit; the adapter does not choose one arbitrarily. |
| `landing` | Public home details and a quote for the exact dates, preserving the full charge schedule. Guest-specific pricing and taxes are not established by that quote. |
| `blueground` | Public property calendar followed by its rent breakdown. A quote is accepted only when the published calendar permits the stay. Period line-item totals are used instead of the monthly display amount; checkout-only charges remain unverified. |
| `flatio` | The dated listing's rent, service fee, deposit, capacity, lease rules and calendar when supplied. The original currency is retained. Guest-specific extras and local taxes can remain unknown. |
| `spotahome` | Original listing calendar and restrictions followed by the public dated quote. Contract rent and booking fees must reconcile with the reservation plus remaining payments. Administrative fees and the deposit are reported separately; utilities, guest-specific charges and tenant eligibility can remain unverified. |
| `housinganywhere` | Public rental-condition estimate for the original unit and exact inclusive rental dates. Full contract rent, first and later instalments and tenant fee must reconcile. Known required one-off costs are added; deposits, optional or uncertain costs and unresolved recurring charges remain separate. The source calls this an estimate: `stay_price_verified` remains false. |
| `uniplaces` | The public dated listing can embed its full rent and payment schedule, tenant fee, admin fee and deposit. The adapter verifies original offer ID/version, requested dates, guest count, currency, rental months and all payment stages. It exposes a verified source total only when published mandatory costs are resolved; otherwise it retains a partial known-cost calculation. The authenticated standalone pricing API is not used. |
| `wunderflats` | A specific fixed-rent unit can use the source's public cost-summary calculator. It provides the complete monthly schedule including partial months; known tenant and final-cleaning fees are added, with the refundable deposit separate. This calculator takes published prices rather than a listing ID, so it remains an estimate. Grouped, seasonal and open-ended listings retain explicit unsupported/partial limitations. |

`stay_quote` distinguishes the priced stay, currency, nightly equivalent and
the source's fee/tax coverage. A refundable deposit is separate from the cost
of living in the property. For Anyplace, `booking_total` preserves the original
payment total; known refundable deposits are removed from comparable
`total_price` only when the source confirms both refundability and inclusion.
An unexplained total is not silently adjusted. Read `party_pricing_verified`
before treating the amount as a quote for every requested guest.

For the three sources above, the adapter converts trvl's exclusive `check_out`
to the source's inclusive final rental date. It retains the requested stay,
the sent source dates and, when supplied, the actual billed contract period.
A source contract can bill beyond the requested nights. Amounts supplied as
integer hundredths are converted once, preserving the original currency.
`source_rent_total` is the complete source rent schedule;
`known_cost_total` adds only resolved charges. Neither field promises that
unknown taxes, utility charges or tenant-specific fees are zero.
Read `price_components`, `unresolved_costs`, `published_mandatory_costs_known`
and the separate deposit. Estimates and incomplete calculations do not expose
comparable `total_price` or `nightly_price` and cannot pass
`stay_price_verified`. A verified price is still separate from availability,
tenant eligibility, occupancy and final checkout readiness.

Flatio can also include internet speeds and up to ten review snippets.
Anyplace can include published reviews. Landing retains unit and building
photo links. Blueground can include `lowest_monthly_rent`, which is an undated
property fact, not the checked stay's price. A failed quote keeps available
static facts and reports its status. No second city search is needed.

### Native hotel details

Booking detail requests now carry the requested adults, repeated child ages,
room count, dates and USD preference to the selected property. Sending the
party is not proof that every returned room fits it; room occupancy still
needs source evidence.

Agoda's original numeric property reference can be opened without dates.
The direct lookup verifies the returned property ID and preserves property
information, photo URLs and review scores/counts. It does not return review
text or confirm a room price, dates, party availability or cancellation terms.
Trivago and other channels without a verified direct lookup retain
`snapshot_only` capabilities.

### Check a transport trip

Pass the selected row's complete original `source_refs` or its `detail_id`
to `get_details` with `category: "ground"`. Preserve the reference URL: it
contains required service-day or station-segment context. At most eight
distinct references are read, with a 45-second total deadline and at most
15 seconds per lookup. No broad route re-search substitutes for a detail read.

| Source | Original reference | Fresh data and limits |
| --- | --- | --- |
| Transitous | `namespace: "motis_trip"`, `kind: "trip"`, original trip ID | Complete vehicle schedule, stops and source realtime/cancellation fields. The trip can extend beyond the selected leg. No fare or seat availability check. |
| Swiss Transport | `namespace: "swiss_transport_trip"`, `kind: "trip"`, original trip ID plus its source service date in the URL | Exact original service's stops, schedule, delays, platforms and cancellation state when supplied. A service date is not inferred from a departure after midnight. `capacity1st`/`capacity2nd` are occupancy forecasts, not free-seat inventory. No fare check. |
| RegioJet | `namespace: "regiojet_route"`, `kind: "route"`, original route ID plus departure/arrival station IDs, REGULAR tariff and EUR/CZK context in the URL | Original segment's class fares, free-seat counts, schedule and fare conditions. Prices cover one REGULAR adult. Credit-account fares and mandatory surcharges are separate. `quote_total_verified` stays false; no seat is reserved. Unsupported display currency requests use the source's EUR response without relabelling it as USD. |

Inspect `schedule_checked`, `fare_checked`, `availability_checked` and
`ticket_conditions_checked` separately. `verification_summary` counts the
references where each check succeeded; it is not a claim about every source.
The same native ID on another service day or station segment stays distinct.
Wrong IDs, dates, segments, passenger tariffs or currencies cannot replace the
selected result. Unsupported channels and failed references keep their own
status; any `search_snapshot` remains the original search evidence.

### Flight calendar and stored price insights

`search_dates` supports Google Flights and PriceWin through `sources`.
Google's implemented calendar returns live economy fares. PriceWin returns
stored one-way observations for one adult and supports the four cabin classes.
A single request spans at most six source calendar months, with one PriceWin
query per month. Stored observations cannot price a round trip or prove
current availability.

The response keeps live prices in `dates` and their count in `count`;
historical prices are in `stored_observations` and `stored_count`.
Read `data_kinds`, `provider_statuses` and `completeness` for the selected
sources. Empty history is not evidence that a flight is sold out. This explicit
calendar operation does not change the live-only price inputs used by trip
optimizers.

`get_flight_price_insight` is discoverable through `all_tools_list` and called
through `travel`:

```json
{
  "intent": "get_flight_price_insight",
  "params": {
    "sources": ["pricewin"],
    "origin": "MNL",
    "destination": "CEB",
    "departure_date": "2027-03-01",
    "cabin_class": "economy"
  }
}
```

Its assessment describes the source's stored prices. Missing or insufficient
history remains explicit rather than becoming a forecast, live fare or booking
recommendation.

### Check PriceWin details

For an OpenTravel reference, omit dates to request static hotel information.
For the cancellation terms of a specific room, provide its `rate_plan_id`
with the hotel's dated `detail_id` or the original OpenTravel reference
and `check_in`. To compare a hotel link explicitly, pass `compare_url`,
`check_in` and `check_out` to `get_details`. Check the dates, guests and
currency in the response because link parameters can take precedence.
All three operations are read-only.

### Review samples

Read each provider's `results[].details` separately. Native Google Hotels
uses guest comments embedded on the property page when available. If
necessary, it requests a sample from the reviews endpoint. OpenBNB can
include the first page of public reviews. Check `reviews_status` before
interpreting `reviews`. A failed or rate-limited request preserves other
property details and leaves the review sample unavailable.

For more OpenBNB reviews, pass the same `source_ref` to `hotel_reviews`.
Copy `review_page.nextOffset`, when present, into `offset` and keep
`sortingPreference` set to `MOST_RECENT`. The cursor can differ from the
number of comments shown. Check the row's `truncated` flag before quoting
review coverage.

The CLI accepts a single reference for details or reviews.

```bash
trvl details --source-ref '{"source":"ghotels","id":"ORIGINAL_ENTITY_KEY","namespace":"ghotels"}' \
  --kind rooms --checkin 2027-01-21 --checkout 2027-01-25 --adults 2

trvl reviews --source-ref '{"source":"openbnb","id":"ORIGINAL_LISTING_ID","namespace":"airbnb"}' \
  --limit 10 --offset 20 --sorting-preference MOST_RECENT
```

The IDs above are placeholders for actual returned values. The existing MCP
`hotel_rooms`, `hotel_prices` and `hotel_reviews` tools accept the same
`source_ref` object. PriceWin's `booking` reference routes by its original
property URL; `opentravel` routes by its original property ID. Neither is a
Google hotel ID. Airbnb reviews use `nextOffset`/`offset` and do not receive
booking dates or guest counts.

OpenBNB dated quotes require matching listing, dates and guest counts before
becoming room-level prices. ghotels' synthesized Standard Room label does not
establish a real room category: its seller minimum offers remain unverified.
PriceWin Booking envelopes without a published normalized room schema are
retained in `source_details` without manufacturing room-level fields.

Virail does not select a flight cabin or price a round trip in one request.
Its connecting summaries lack full segments and cannot establish through-ticket
or mixed-currency certainty. PriceWin's two one-way directions use trvl's
existing round-trip composer. Go2Trip supplies a native round-trip alternative;
its market chooses currency, so the adapter preserves that currency. Every
returned flight direction must have usable segments and the requested date.

### Temporary storage and expiration

The gateway gives local trvl processes a shared `TRVL_DETAIL_CACHE_DIR`
on disk, by default `/data/trvl/detail-cache`. Result cards and
HotelsCombined search offers use separate files with a combined limit
of 512 entries, each at most 64,000 bytes.

Each entry has a **10-minute sliding expiration**. A successful read
restarts its own timer. For example, reading a card after eight minutes
gives it another ten minutes, subject to eviction. The timer describes
how long the record remains available. Opening a snapshot does not
revalidate the fare or room price.

## Completeness and deployment

Source statuses distinguish success, partial results, timeout, failure,
disabled and missing configuration. A late failure preserves already collected
results. If all selected sources are unavailable, the structured response
retains `success: false`, provider statuses and blocked completeness. An empty
array alone does not establish that no transport or accommodation exists.

The TravelMCP deployment disables browser-cookie loading and tier-2 CDP with
`TRVL_NO_BROWSER_COOKIES=1` and `TRVL_NO_TIER2_CDP=1`. Native browser-related
code is retained for other trvl installations. The gateway's deployment,
OAuth, logs and persistent data remain in its own repository.

The internal Gottem client and contract are described in [GOTTEM.md](GOTTEM.md).
HotelsCombined parses dated, rendered hotel results; 12Go uses its public API.
Scraping backends are transport and do not
become additional hotel sellers. Apify is deferred until after Gottem and will
be direct, with distinct collector mappings, source IDs and limits; it is not
routed through Gottem.

The gateway's `Dockerfile.dev` can use a locally prepared current trvl engine
without publishing a release or changing the production engine pin. Its
preparation script records the source commit and dirty state, rejects source
changes during the build, and produces per-architecture checksums. The gateway
README documents the build commands. Building an image does not deploy it.

## Verification

Focused offline suites cover HTTP JSON/SSE and stdio sessions, bounded execution,
credential isolation, polling, partial results, original references, source
selection, caches, composed searches, merge/clone invariants and CLI/MCP routing:

```bash
go test ./internal/mcpbridge ./internal/travelmcp ./internal/sources ./internal/scraper
go test ./internal/models ./internal/testutil ./cmd/trvl
go test -short ./internal/hotels ./internal/flights ./internal/ground ./mcp
```

The gateway repository also tests the real Go binary through its FastMCP proxy
with networking denied, verifying that an unconfigured selected source cannot
silently launch native providers. Live provider reachability and source-specific
account configuration are separate checks; offline passing tests do not prove
that a remote service is reachable from every deployment.

Opt-in rental probes cover bounded native monthly searches and single-listing
dated reads. The ordinary regression suite checks provider filters before page
limits, repeated pages, quote dates and currency, fee/deposit units, lease and
gap constraints, historical/live calendar separation and original trip IDs.
The 22-night MCP integration verifies that both the cached ID and stateless
references use the same extended monthly checkout. The detail cache contains
the selected card, not downloaded gallery images.

## HotelsCombined and 12Go limitations

`hotelscombined` resolves an unambiguous city through the site's typeahead, then
parses rendered search-result HTML for the requested stay in a single room.
USD prices can be nightly or for the full stay. The page identifies the
unit. Check fee and tax warnings for the specific card. Room terms require
verification. It does not support children or multiple
rooms. The rendering transport is selected through the free-only Gottem route
configuration (`TRVL_HOTEL_RENDER_CONFIG` and `TRVL_HOTEL_RENDER_ROUTES`),
which must be configured by the operator with verified account quotas. A
provider returning an unrendered search page or an unauthorized redirect produces
an error, not fabricated prices. Property details mark offers as `not_observed`
when the rendered page does not contain them; this does not mean rooms are sold
out. Property details can reuse dated offers from the shared detail directory.
The key includes the property, stay dates and adult count. A missing entry
triggers a fresh property search. Check room availability and terms separately.
Search supports up to three pages
and reports when more pages are available.
Provider-specific booking-site, style, deal and property-type filters only apply
to HotelsCombined. The booking-site inclusion and exclusion filters cannot be
combined.

`12go` uses the source's public typeahead to resolve exact, unambiguous place names and the date-specific public trips feed. It returns only bookable options matching the requested day, preserves source currency and original source identity, and warns that final price basis and booking terms require confirmation. Dates from the provider do not carry a timezone, so none is invented. A failed or malformed source response is an error, not an empty market.
