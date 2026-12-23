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

The gateway adds two guides to the trvl profile. Call `list_skills({})`, then
`get_skill({"name":"trvl-accommodations"})` for lodging or
`get_skill({"name":"trvl-transport"})` for flights, ground routes and cars.
The guides describe the development engine. Check the connected engine's
tool schemas for available inputs.

Call a visible tool directly. For the other operations, pass the exact name
and arguments to `travel`, for example
`{"intent":"get_weather","params":{"city":"Manila"}}`. If you need more
parameter detail, `{"intent":"get_weather","action":"describe"}` returns
the full input schema without running a weather query.

## Compare more results in one reply

`search_hotels`, `search_accommodations`, `search_flights`, `search_ground`
and `search_cars` default to compact rows, including through `travel`.
Set `compact: false` for full rows with links and source references.
If the detail cache is unavailable, the response can fall back to full
rows. Failed searches retain their diagnostics and alternative requests.
Compact rows retain their quoted price, basis, currency, trip overrides,
route legs, warnings and charge status when supplied. A single seller can
inherit duplicate fields from its parent row. Matching stay dates and party
counts can be read from `detail_params`. Descriptions, images, amenities,
links and repeated fields can be omitted. A saved page inherits this mode.
This option does not request more results from any provider.

For a shortlist pass one of these argument shapes to `get_details`.

```json
{"detail_ids":["<first detail_id>","<second detail_id>"]}
```

```json
{"items":[{"detail_id":"<detail_id>"},{"source_ref":{"source":"openbnb","id":"123456"},"check_in":"2027-03-14","check_out":"2027-03-17","adults":2}]}
```

Supply 1–10 IDs or single-lookup objects. One batch uses at most three
concurrent lookups with an 18-second limit per lookup within the request
deadline. Identical arguments run once per batch. A shared `sources` list
can only be narrowed inside an item. Supply price freshness controls at
either level without repeating the same control. Keep each property's
parameters together. Nested batches are invalid.

Read `items` in input order. Each entry carries a zero-based `index` and its
own `status`. Use `ok_count` for successful lookups and `unique_count` for
distinct requests. Reopen a `truncated` item individually for more detail.
An `unsupported` card may still have its original `search_snapshot`. Short IDs
are subject to eviction and expire after ten minutes of inactivity. Repeat
the original search if an ID expires and you did not save the references.
If storage fails, the server can return standard rows instead.

## Sources

| Source ID | Search | Details | Transport |
| --- | --- | --- | --- |
| `openbnb` | Airbnb accommodation | Listing, dated quote, paginated reviews | Local stdio; existing TravelMCP Airbnb build |
| `google_hotels` | Native Google Hotels, paginated or filtered | Property facts, review samples and partner rates | Go, direct HTTPS |
| `hotelscombined` | Dated hotel search and property details | Rendered nightly prices when available; property offers depend on the renderer | Bounded Gottem free-only rendering routes |
| `12go` | Date-specific ground routes using public 12Go place and trip APIs | Exact fare recheck using the original option and times | Direct HTTPS; source returns native currency |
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

The native `google_hotels` provider needs no MCP entry, Python environment
or Google API key. Remove obsolete `ghotels` entries. The gateway ignores
their environment requests and the engine never launches that adapter.

The two configurable connectors `12go` and `hotelscombined` use empty objects.
They accept neither `command` nor `url`. Other entries shown above specify
exactly one of these two fields. A configured source starts enabled. Activation is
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

Without this file, the six listed integrations report `not_configured`
when explicitly requested. A disabled entry reports `disabled`.
Neither outcome means the travel market was searched.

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

When Google Flights refuses a search with code 13, check
`provider_statuses[].fix_hint_code` for `GOOGLE_COOLDOWN`. The corresponding
`fix_hint` gives the earliest local retry time in UTC when available. Google
may still limit requests at that time. Code 9 produces `GOOGLE_DECLINED`
without an assumed retry time. Either refusal suppresses background searches
for adjacent dates. A mixed search keeps the other providers' results.
For a Google-only search, `suggestions` can offer a separate Kiwi, PriceWin or Go2Trip
query with the same trip and filters. The caller decides whether to run it.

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
`lookup: "trip"` means a transport trip can be read. With `fare_recheck`,
12Go can check an exact option in the original dated query. PriceWin can
also recheck a saved one-way flight on explicit request. `snapshot_only` means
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
    "google_hotels": ["Agoda"],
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
  "sources": ["openbnb", "google_hotels", "pricewin", "hotelscombined"]
}
```

The result maps each normalized amenity to its acquisition channels in
`amenities`, and each channel to its search filters in `by_source`.
A channel with no verified search filters has an empty list. For example,
`search_accommodations` sends each source the subset of these three amenities
that it supports.

```json
{
  "sources": ["openbnb", "google_hotels", "pricewin", "hotelscombined"],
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

### Provider-specific filters

Use `list_filters` with a provider ID to inspect its supported inputs.
With `sources: ["pricewin"]`, keep the city in `location` and pass the
property in `hotel_name` and the neighborhood, beach or landmark in `area`.
For example, use `Berlin`, `Park Inn by Radisson` and `Alexanderplatz`.
When the caller supplies a city, `search_hotel_by_name` forwards its
existing `name` to PriceWin automatically.

Native Booking and Agoda forward supported amenity codes before collecting
results. Agoda also requests price or guest-score order. Trivago accepts
its advertised amenities, cancellation, star, review-score and nightly
budget filters. Its public MCP schema has no sort control.

### One Google Hotels source

Use `sources: ["google_hotels"]`. The engine rejects `ghotels` as an
unknown source, including in a mixed selection. Repeat searches for old
cards that contain that source to obtain fresh native references.
There is one provider status and one seller inventory for Google Hotels.

| Request | Google search behavior |
| --- | --- |
| Compatible single-room discovery without an explicit price sort | One AtySUc RPC batch. When a rate or its unit is missing, a complementary HTML page can supply a dated nightly estimate. |
| Ordinary discovery with explicit price sorting, price bounds, room enrichment or multiple pages | HTML search. A compatible single-page search may use one RPC batch to recover missing property references. Request additional coverage with `max_pages`. |
| One room with supported amenities, `brands`, `special_offers: true`, vacation rentals or `sort: "review_count"` | One filtered RPC batch even with a higher `max_pages`. Results carry `partial` with reason `google_filtered_batch`. |
| Multiple rooms | Ordinary search. Google brand families and special offers require one room. |

HTML searches, property pages and Google Hotels links carry the dates,
party and currency in the encoded `ts` parameter as well as explicit query
fields. The response must support the quoted dates and currency. Ads without
dates cannot establish a comparable nightly rate. The page cache separates
the new requests from older entries.

The RPC-only filters take precedence over ordinary discovery. One returned
RPC batch is marked partial. Only an incompatible response shape on an
ordinary RPC permits one HTML fallback. A refusal stops Google requests.

For compatible single-room searches, the complementary list has up to
four seconds inside the original deadline. Results keep their primary
order. The join requires an unambiguous match in both directions by
property ID or by exact name and coordinates within 25 metres. The amount
comes from a dated HTML quote in the requested currency. Look for
`google_html_nightly_estimate` and a derived total. A display amount with
unknown units stays provisional. A failed supplement preserves the primary
results. Filtered RPC-only searches keep their original filters.

Ordinary MCP searches with Google Flights skip speculative date prefetch
and extra savings probes. Round trips can compare the already collected
outbound and inbound tickets. Explicit savings scans and standalone CLI
queries retain their own settings.

In `travel` with `intent: "provider_health"`, inspect
`timeout_with_results_count` and `timeout_without_results_count` separately.
These cover explicit timeouts across outcomes including partial results.
The legacy `timeout_count` still counts final timeout statuses. Older partial
records without timeout evidence remain unclassified.

Google Hotels discovery and Google Flights searches each use a 20-second
budget within the caller's deadline. Verification and other providers have
their own budgets. A bare HTTP 503 pauses only the affected Google product
for one minute. A bare RPC 13 pauses that product for 15 minutes. HTTP 429,
RPC 8, explicit quota errors and server retry instructions can pause both
Google products. Server delays are capped at 15 minutes.

During a pause, check `provider_statuses[]` for `retry_at` (UTC),
`retry_after_seconds` and `cooldown_scope` (`google_shared`,
`google_hotels` or `google_flights`). Keep usable partial results. A refusal
without a timer does not establish a retry deadline. Google-only requests
can suggest separate compatible searches without changing the chosen sources.

`search_hotels` skips room lookups unless `enrich_rooms` is true.
`search_accommodations` keeps verification on by default, including
separately priced stays. A shared client can reuse a parsed Google list
page in memory for up to ten minutes. Cached quotes retain the original
observation time and carry `cached_search_price`. Set `max_price_age` in
seconds or use `force_refresh: true` or `max_price_age: 0` for a new
observation. This cache does not supply property verification.

Hotel discovery uses `price: null` and `price_provenance: "unavailable"`
when no usable quote exists. Check `price_warnings` for the reason. An
unpriced hotel can still have a property link or a PriceWin seller link.
A room with a null price can carry individually priced `inventory_options`.
Missing prices establish neither free accommodation nor a sold-out stay.

Normalized MCP results omit unset dates. Displayed amounts use the
currency's decimal precision where known, preserving small positive rates
that would round to zero. Ranking and calculations use the unrounded
amounts. An explicitly free fare can still have a price of zero.

Both `search_hotels` and `search_accommodations` require inclusive nightly
`min_price` and `max_price` for the entire party. Ask for both bounds.
Zero is allowed only as the minimum. Currency defaults to USD.
Read `price_unverified` separately from matches and check `price_reason`.
OpenBNB follows batches sequentially and supplements a 15-page search
with price bands of two units per night when the range is wider than two.

For fixed check-in and check-out dates, `search_hotels`,
`search_hotels_with_details`, `search_accommodations` and the `hotels` CLI
default to `total_price` in ascending order. The order applies to fetched
properties before result limits. A low advertised nightly rate may still
lead to a more expensive stay. Incomplete amounts and missing quotes
follow comparable totals. The default does not add Google searches.

`search_accommodations` selects properties using the dated order. If
discovery supplies no usable totals, the default prioritizes candidates
that can be verified. It considers all eligible properties unless the caller sets
`max_candidates`. Six workers share a 45-second room lookup budget.
When room inventory is the only unknown and no room requirements apply,
`offers` can include property estimates marked `room_not_verified`.
They never count as room matches, booking-ready offers or confirmed trip costs.
Follow `next_page_token` with `search_page` until exhausted. Each page identifies
its section. Candidates and offers describe different views of the same search. The returned room
offers are ranked again before applying `max_offers`. A different
explicit order is respected. Read separate alternative lists for other
dates or rental periods.

The filtered route accepts 1–12 adults and up to eight children. Google
groups ages into 0–1, 2–12 and 13–17. The route can request ascending price
or descending rating or review count, with nightly budget, star, cancellation,
eco-certification and rating filters. The upstream rating thresholds on
the 0–10 scale are 7, 8 and 9. Check `ordering_by_source` for actual coverage.

`brands` accepts `IHG`, `BEST_WESTERN`, `CHOICE`, `HILTON`, `ACCOR`, `HYATT`,
`MARRIOTT`, `WYNDHAM` and `FOUR_SEASONS`. Use `brand` to match a substring
of a property name. Source-specific filters affect only supporting channels.
Use `list_amenities` to see which amenities Google accepts.

Use `sources: ["hostelworld"]` for a dated Hostelworld search. In both
`search_hotels` and `search_accommodations`, set `hostelworld_inventory` to
`beds` for dorm beds, `rooms` for private rooms, or `both` (default).
This selection applies only to Hostelworld. Read each row's inventory type.
A property can appear once per type. The nightly budget covers the party.
A bed rate is multiplied by the adult count. A private room rate covers
one room. Check capacity, availability and taxes on the property page.
These are provisional average rates for the requested dates. Hostelworld
is skipped for children, infants or multiple rooms.

## OpenBNB dates and search controls

A dated OpenBNB quote may contain both an interim price and a precise final line. Check tax and fee evidence separately. Rounding, conflicting amounts, estimates or possible extra charges prevent a final cost claim even when the property is available.

The MCP inputs mirror the [community branch of the Airbnb fork](https://github.com/todaysday/mcp-server-airbnb/tree/fae6bfd60d65b534cce1be4119799908f3206363).
Use `search_hotels` for discovery or `search_accommodations` for room offers.

OpenBNB quotes carry `charge_status`. Read `taxes` and `fees` independently
as `included`, `excluded` or `unknown`. The corresponding evidence fields
show how the adapter reached each conclusion. A notice about fees alone
leaves tax inclusion unknown. Conflicting indications, an approximate total
or an unconfirmed charge prevent `final_trip_cost_ready` for the stay,
including an itinerary with a move.
The following request explores up to two additional windows if moving is possible.

```json
{
  "location": "Lisbon",
  "check_in": "2027-03-01",
  "check_out": "2027-03-23",
  "sources": ["openbnb"],
  "min_price": 45,
  "max_price": 55,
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

## Cover the trip with two stays

Set `max_moves: 1` on `search_accommodations` during discovery. The default
is zero. The search reuses eligible OpenBNB date alternatives and can run
two one-page searches around one allowed move date. It favors a date that
fills a missing segment, then dates near the midpoint. Check
`split_stay_search` for the date and the number of extra or incomplete
searches. Up to three `split_stays` cover the original dates without gaps or
overlap. These are two separate bookings. Recheck each segment using its
own `source_refs` and `detail_params`.

- Set `min_segment_nights` (default 1) and `exclude_move_dates` (YYYY-MM-DD).
  A positive `max_move_distance_km` requires both properties' coordinates
  and uses straight-line distance.
- Supply `move_cost` for the whole party in the search currency. Use zero
  only when the move is free. `known_total` includes the supplied amount
  and can still omit costs. Check `warnings` and any deposits separately.
- `total_price` requires confirmed segment costs and an explicit moving
  cost. `savings` also requires a complete single-stay comparison. A positive
  `min_savings` excludes pairs missing that evidence.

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

For an extended rental, copy the row's `detail_params` into `get_details`.
Both `check_out` and `rental_check_out` cover the proposed lease.
`requested_check_out` preserves the original trip. The cached `detail_id`
uses the same dates. For a different stay, use the property references with
the new dates.

### Check the monthly shortlist

`search_accommodations` separates `monthly_alternatives` from room offers.
For one room and at least 22 nights it checks up to three listings by default
against their original providers. Set `monthly_verification_limit` to an
integer from 0 to 5. Zero disables these checks. They run alongside room
checks with a separate 20-second deadline. The list has its own
`max_candidates` cap. Inspect `monthly_alternatives_omitted` for display
limits and `monthly_verification` for checked, unavailable, failed and
budget-filtered counts. Monthly alternatives never count as room matches.

The listing's `price` and `currency` preserve advertised rent.
`price_unavailable` flags missing rent. Read `monthly_alternatives[].cost`
and `get_details` → `results[].details.cost` for dated costs in major
currency units. Check `quote_status` and `unverified` for gaps.

| Field | Interpretation |
| --- | --- |
| `tier` | `confirmed` requires a verified party price, occupancy, taxes and fees. `estimate` uses known published charges. `incomplete` flags missing evidence, unresolved mandatory charges or an unchecked listing. |
| `known_total` | Known expense for the period, excluding separate deposits. Where itemized, `rent` plus `known_charges`. |
| `known_cash_required` | Known expense plus known deposits over the contract. Inspect `deposit`, `deposit_estimated` and `deposit_refundable`. An absent refundability flag leaves it unknown. |
| `upfront_payment`, `move_in_payment`, `during_stay_payment` | Amounts due at booking, at move-in and during the stay when the source identifies them. A missing field means unknown. These payments already belong to the contract and must not be added to the total. |
| `paid_nightly_price` | Known total divided by `paid_nights`, including any extra billed contract days. |
| `effective_nightly_price` | Known total divided by `requested_nights`. |
| `comparable_total` | Search comparison amount in `comparable_currency` when conversion succeeds. |

Price sorting places comparable confirmed totals first, then estimates and
incomplete costs. Amounts without a reliable conversion come last.
`max_total_price` uses the dated amount when available. A full month's
advertised rent can support a provisional budget match for that month.
A longer lease requires a period total. Check `budget_status` for
`provisional` or `confirmed`. A confirmed cost still requires separate
availability and tenant eligibility checks.

In `search_hotels_with_details`, up to `max_hotels` monthly listings can
accompany the same number of properties checked for rooms.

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
| Hotels | Use `sort` with `total_price` (default), `nightly_price`, `price`, `expensive`, `rating`, `stars`, `distance`, `recommended`, `newest` (alias `recent`) or `popularity`, plus the documented OpenBNB fields. Supported upstream sorts apply before provider page limits. Other sorts can rank only collected results with comparable fields. |
| Accommodation | Discovery and room verification are separate steps. `max_candidates` limits properties checked for rooms, by default all eligible properties. `max_offers` optionally limits offers before saved pagination. |
| Flights | Use `sort_by` with `cheapest`, `duration`, `departure` or `arrival`. A single return ticket and a pair of one-way tickets remain distinct products. |
| Ground | Use `sort` with `price`, `duration`, `departure`, `arrival` or `total_cost` within each direction. The default favors live prices and keeps different modes represented. At most 20 routes per direction are displayed, subject to the reply budget. `total_count` and `hidden_by_type` describe the collected routes. |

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

### Ground fares, local times and transfers

`search_ground` accepts an exact, case-insensitive `fare_class`. For an
exclusive two-person cabin, set `adults: 2` and `private_cabin_for_two: true`.
The carrier must explicitly indicate private occupancy. Two free seats or
a generic cabin label cannot establish it.

Check `cabin_unverified` even when `count` is zero. This section lists
12Go ferry offers labelled `Cabin for 2` or `Cabin for two` where exclusive
occupancy still needs confirmation. Each row has its own references and
the source carries `matches_request: false`. These candidates stay outside
the confirmed route count, savings and `budget_unverified`. A specified
budget still requires a comparable fare within the limit.

- Use inclusive station-local `depart_after`, `depart_before`,
  `arrive_after` and `arrive_before` in HH:MM. A window can cross midnight.
  Set `from_timezone` and `to_timezone` to IANA zones such as `Asia/Manila`.
  The zones reverse on the return. Check `arrival_day_offset` and
  `timezone_unresolved`. Time sorts place known instants first.
- Inspect source `price_basis` for `per_person`, `group_total`, `per_cabin`
  or `unverified`. `max_price` limits the per-person fare before transfers.
  Check `budget_unverified` separately for uncertain units or conversion.
- To rank whole-party costs, set `sort: "total_cost"` and supply
  `transfer_costs`, for example `{"12go":12,"inbound:12go":15}`.
  These amounts cover access and onward transfers per direction in the
  search currency. Direction-specific keys override the provider default.
  Use `outbound:12go` for a one-way trip or the outbound leg of a return trip.
  Use zero only for free transfers. `route_cost.total_with_transfers`
  requires both a party fare and an explicit transfer amount.
  Incomplete totals sort last.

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
Transport, RegioJet, 12Go and PriceWin also support the checks below. Other channels
without a verified single-result endpoint report live follow-up as
`unsupported`; they do not repeat a broad route search.

### Check a property through its original references

For a stateless lookup, take `detail_params` from the selected row when
present, otherwise from the top-level search response. Use `source_refs`
from the selected property.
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

### Compare the same hotel across channels

Pass `{"detail_id":"RETURNED_ID","compare_providers":true}` to
`get_details` for a dated hotel. Without a cached ID, provide the original
`source_refs`, `detail_params` and a `comparison_property` containing the
original `name`, `location` (city), `address`, `lat`, `lon` and `property_type`
where available. Restrict channels with `sources`. Use PriceWin's
`compare_url` and `rate_plan_id` in separate requests.

Default comparison channels are Google Hotels, Agoda, Booking, Trivago and
Expedia, plus enabled HotelsCombined, PriceWin and OpenBNB integrations.
An original HotelsCombined link pins the property and seller filters. This
channel uses the direct offer lookup and skips the additional city search.
Historical fallback prices remain visible only in the labelled details.
For other channels the comparison searches one page within 45 seconds, then
uses original and uniquely matched references for supported detail reads.
A shared property ID or a matching name with address or location evidence
can establish identity. Read `provider_comparison.status` and `matched_by`
before comparing rates. A search can return `no_identity_match`,
`ambiguous` or `search_unavailable`.

Check `coverage`, `truncated` and `rates[].origin` for scope. Keep the
seller, URL and terms together. Only rates with the same nonempty
`equivalent_terms_group` have matching verified room, party, currency,
board, cancellation and tax terms across sellers. Discovery prices can
appear without a comparable room.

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

For HousingAnywhere, Uniplaces and Wunderflats, the adapter converts
trvl's exclusive `check_out` to the source's inclusive final rental date.
It retains the requested stay,
the sent source dates and, when supplied, the actual billed contract period.
A source contract can bill beyond the requested nights. Amounts supplied as
integer hundredths are converted once, preserving the original currency.
Check `amount_unit` before using an individual deposit or source amount.
Wunderflats and Uniplaces deposit amounts in major units need no further scaling.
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

For Google partner prices, pass dates and one room. Copy the complete
`source_ref` including the namespace.

- `google_hotel_id` selects the ordinary lookup for a `/g/…` ID, a
  `ChIJ…` place ID or a `0x…:0x…` feature ID.
- `google_entity_key` carries the filtered route's opaque key. If the same
  card includes both kinds of reference, `get_details` uses the entity key.
- `google_kgmid` and `google_numeric_id` provide supporting identity data.
  Keep every ID in its original namespace.

A Google entity lookup requires exactly one matching key. It can include property
facts, a review sample, `prices` with each seller's lowest displayed nightly
rate and `provider_terms` with individual rate conditions. Check
`prices_status`, `price_dates_echoed` and `price_currency_origin`.
A date mismatch suppresses prices. Seller minima leave occupancy, taxes,
fees and availability unverified.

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

Pass the selected row's `detail_id` to `get_details`, or send its complete
original `source_refs` with `category: "ground"`. Preserve URLs and fragments
for service-day, station-segment and fare context. At most eight distinct
references are read, with a 45-second total deadline and at most 15 seconds
per lookup. Old 12Go references containing only a trip ID can reopen the
search snapshot but cannot refresh the fare.

| Source | Original reference | Fresh data and limits |
| --- | --- | --- |
| 12Go | `namespace: "12go_trip"`, `kind: "rate"`, original ID and full URL | Repeats the dated query for the same party. Requires the same fare key, departure, arrival and class. The ferry identity rules below also apply. A missing or ambiguous fare fails the check. Terms and final price remain unverified. |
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

For a saved hotel with PriceWin seller links, use `get_details` with its
`detail_id` and optionally `"sources": ["pricewin"]`. A single named search
checks the property, city, dates, rooms, party and original sellers. Read
`results[].details.recheck_status` and `seller_quotes` for the outcome.
A matching starting price covers the stay. It does not verify the room,
rate plan, availability or final checkout price.

For a saved one-way flight, use `{"detail_id":"d_…","force_refresh":true}`
with the actual ID. This requests one page for the original journey.
Every segment, seller, cabin and passenger count must match. Missing,
ambiguous or unsupported offers cannot be used to confirm a new fare.
Without `force_refresh`, the flight card just opens the snapshot.

To check one original seller, include `pricewin_seller` with the saved ID.
Use the exact seller label from that card, ignoring case. For flights
also set `force_refresh: true`. In a batch put the selector in each
applicable `items` entry. A different or unknown seller is rejected
before any provider request.

PriceWin may serve cached results even when local caches are bypassed.
Check `provider_cached` when present. Absence of this field does not prove
freshness. `search_snapshot` always describes the original search.

For an OpenTravel reference, omit dates to request static hotel information.
For the cancellation terms of a specific room, provide its `rate_plan_id`
with the hotel's dated `detail_id` or the original OpenTravel reference
and `check_in`. To compare a hotel link explicitly, pass `compare_url`,
`check_in` and `check_out` to `get_details`. Check the dates, guests and
currency in the response because link parameters can take precedence.
All three operations are read-only.

### Review samples

Read each provider's `results[].details` separately. The ordinary Google
lookup uses embedded comments or a reviews endpoint. An entity lookup can
return up to five sampled reviews. Use dated `get_details` for those samples.
OpenBNB can include the first page of public reviews. Check `reviews_status`
before interpreting `reviews`. Other property details can survive a failed
review lookup.

For more OpenBNB reviews, pass the same `source_ref` to `hotel_reviews`.
Copy `review_page.nextOffset`, when present, into `offset` and keep
`sortingPreference` set to `MOST_RECENT`. The cursor can differ from the
number of comments shown. Check the row's `truncated` flag before quoting
review coverage.

The CLI accepts a single reference for details or reviews.

```bash
trvl details --source-ref '{"source":"google_hotels","id":"ORIGINAL_ENTITY_KEY","namespace":"google_entity_key"}' \
  --kind prices --checkin 2027-01-21 --checkout 2027-01-25 --adults 2

trvl reviews --source-ref '{"source":"openbnb","id":"ORIGINAL_LISTING_ID","namespace":"airbnb"}' \
  --limit 10 --offset 20 --sorting-preference MOST_RECENT
```

The IDs above are placeholders. MCP tools `hotel_rooms`, `hotel_prices`
and `hotel_reviews` accept `source_ref` for supported lookups. For an
opaque Google entity key, read reviews via dated `get_details`. PriceWin's `booking` reference routes by its original
property URL; `opentravel` routes by its original property ID. Neither is a
Google hotel ID. Airbnb reviews use `nextOffset`/`offset` and do not receive
booking dates or guest counts.

OpenBNB dated quotes require matching listing, dates and guest counts before
becoming room-level prices. Google seller minima remain provisional.
PriceWin Booking envelopes without a published normalized room schema are
retained in `source_details` without manufacturing room-level fields.

PriceWin flight searches share a 20-second provider budget across startup,
polling and pages. A session-only reply starts polling immediately. Pages
request up to 100 rows and advance by the number received. A later timeout
can return the last available snapshot as partial. Searches using flight
bridges avoid speculative lookups for savings on other dates and routes.

Virail receives city names for recognized airport codes. A text-only list
must match the requested route, date and count. A text-only empty answer
lacks a completion signal, so availability remains unknown.
Virail does not select a flight cabin or price a round trip in one request.
Its connecting summaries lack full segments and cannot establish through-ticket
or mixed-currency certainty. PriceWin's two one-way directions use trvl's
existing round-trip composer. Go2Trip supplies a native round-trip alternative;
its market chooses currency, so the adapter preserves that currency. Every
returned flight direction must have usable segments and the requested date.

### Reading the rest of a search

When a result includes `next_page_token`, pass it to `travel` as follows.

```json
{"intent":"search_page","params":{"page_token":"<next_page_token>"}}
```

Read the list indicated by `result.section` and follow `result.next_page_token`
until absent. A page contains one section, with its original `captured_at`,
`from_snapshot: true` and `page_count` for this page. Keep the original
coverage and price warnings. Reading a saved page never contacts providers.
Discovery rows omit repeated links and identical nested references. The
final two saved pages of a section can share rows to avoid a sparse tail.
The order and distinct reference IDs are preserved.
Provider cursors request new results separately. A page can expire or be
evicted. On `status: "expired"` repeat the search. On `page_unavailable: true`
narrow it. A search saves up to 64 extra pages within the shared disk limit.

### Temporary storage and expiration

The gateway gives local trvl processes a shared `TRVL_DETAIL_CACHE_DIR`
on disk, by default `/data/trvl/detail-cache`. Result cards, saved pages and
HotelsCombined search offers use separate files with a combined limit
of 512 entries, each at most 64,000 bytes.

Each file has a **10-minute sliding expiration**. Reading a card restarts
its idle timer. The original `captured_at` and top-level `cache_age_seconds`
describe the search snapshot. A read never refreshes the observed price.

HotelsCombined search offers have a separate observation time. Reuse
requires the same property, dates, adult count and offer filters. Preserve
the original detail URL and inspect `results[].details.price_verified_at`,
`cache_age_seconds` and `search_offers_status` there. The timestamp records
when the search price was seen. Confirm room terms separately.

| Top-level `get_details` option | Effect on HotelsCombined search offers |
| --- | --- |
| `max_price_age` | Maximum age in whole seconds from observation, default 600. Zero requests a fresh lookup. |
| `force_refresh: true` | Bypasses cached offers while keeping the card's original references. |
| `stale_if_error: true` | Allows a still-stored historical offer on refresh failure. The row is marked `stale`, the response `partial` and `search_offers_status` is `stale_if_error`. Default is off. |

A successful refresh with no matching property or offers clears the old
offers. A replacement exceeding the file limit also invalidates the old price.
Check `observed` or `cached` for the origin of usable search prices.
An expired card still requires original references.

## Completeness and deployment

Set `TRVL_NO_DESTINATION_ENRICHMENT=1` on the MCP process to skip optional
destination lookups such as weather and public holidays in search results.
The offline gateway tests set this flag and use a separate network guard.
Provider calls still follow the selected sources.

Source statuses distinguish success, partial results, timeout, failure,
disabled and missing configuration. A late failure preserves already collected
results. If all selected sources are unavailable, the structured response
retains `success: false`, provider statuses and blocked completeness. An empty
array alone does not establish that no transport or accommodation exists.

Call `travel` with `{"intent":"provider_health","params":{}}` to identify
the running processes. Under `result.trvl`, `version` matches the MCP
initialization response, `build_sha` is the full Git revision of a clean
trvl build, and `started_at` is the UTC start time of this MCP process.
A dirty or unversioned build has a null SHA. The external TravelMCP
gateway adds its own `result.gateway` with the same three fields.
Compare the two timestamps independently after a restart. Very large
reports can omit provider rows and report their count in `budget_omitted`.

`provider_health` reports complete successes in `success_rate` and includes
partial calls with results in `usable_rate`. Check `partial_count` separately.
Native `google_hotels` and `google_flights` rows count dispatched searches.
An optional complementary hotel page counts with its primary search. Local
cache hits and cooldown skips do not count as new attempts. Each direction
of a composed flight search can have its own attempt.
Retired `ghotels` history stays on disk and is excluded from active reports.
Two slots serve local catalog and saved-page reads even when all four
search slots are in use.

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
go test ./internal/detailcache ./internal/mcpbridge ./internal/travelmcp ./internal/sources ./internal/scraper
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
out. Search defaults to three pages and accepts up to five. The gateway derives
TRVL_HOTEL_RENDER_ROUTES and its navigation-capable subset TRVL_HOTEL_PAGINATION_ROUTES
from the same Gottem route_order. Page N uses the renderer config with a .pageN
suffix. A renderer returning the wrong active page is skipped. Agoda requests up
to five native pages. Agoda defaults to one page. Trivago starts with the full
range. At 25 cards it tries intervals of two units per night and then one
for saturated intervals. Explicit page limits cap the calls. Local ranking
respects supported explicit sort choices.
Provider-specific booking-site, style, deal and property-type filters only apply
to HotelsCombined. The booking-site inclusion and exclusion filters cannot be
combined.

`12go` resolves unambiguous place names and returns bookable options for
the requested day in the source currency. The feed supplies local times
without a zone. Supply station zones when needed. Recheck the original
fare and confirm the price basis and terms before booking.

For scheduled ferry, bus and train options an explicit
`is_multi_pax: false` indicates a per-passenger price unless the carrier
specifies a unit in the fare label. A missing flag or a multi-passenger
option without an explicit unit leaves the basis unverified. Check
`route_cost.party_fare` in the search currency and `details.party_fare`
in the provider currency. A fare excludes transfers and can change at checkout.

12Go can change a ferry's grouping ID between calls. Preserve the whole
`source_ref`, including its URL fragment. If the original group disappeared,
a new ferry reference can still confirm a single exact match on the original
option key, departure, arrival, class name and ID, both station IDs and
operator ID. The result includes `original_trip_id`, the current `trip_id`
and `match_method`. Legacy fare references without those identifiers require
the original trip ID. A different sailing or an ambiguous match fails the check.

## Appendix — Google Hotels RPC attribution

```text
Google Hotels RPC port and request examples
Adapted from https://github.com/alexechoi/google-hotels-mcp/tree/a8b14c0637b5600479ff56325d59bbe1827b95d8

MIT License

Copyright (c) 2026 Alex Choi

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```
