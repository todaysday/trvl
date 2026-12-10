# TravelMCP 2.0 integration

This fork adds independent travel MCP sources to trvl's existing hotel, flight
and ground pipelines. The Go engine still owns dispatch, filtering, merging,
details, currency comparison and composed searches. The existing Python
TravelMCP gateway remains the external OAuth/audit endpoint.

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

These source IDs identify acquisition channels. A seller such as Agoda returned
inside PriceWin remains a nested offer, not a replacement for `pricewin` and not
evidence that PriceWin is the same implementation as a native Agoda adapter.
Native trvl sources and other domains remain available.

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

In MCP, pass `sources` to a search or to the existing `travel` smart router:

```json
{
  "intent": "search_flights",
  "sources": ["go2trip", "pricewin"],
  "params": {
    "origin": "MNL",
    "destination": "CEB",
    "departure_date": "2027-01-21",
    "return_date": "2027-01-25",
    "adults": 2
  }
}
```

Omit the selector or use `all` alone for active defaults. Unknown IDs fail
before provider I/O; `all` cannot be mixed with individual IDs. Selection limits
provider requests, including details, enrichment and composed subsearches.
It is part of response-cache and singleflight keys. Configuration changes also
separate caches without storing credential values in a key.

A composed request may select sources across domains. A subsearch with no
matching selected source runs none; it does not widen to native defaults.
An inner selection can narrow, but cannot widen, the inherited selection.

## Discovering channels and filters

Each JSON example is one call to `travel`. These catalog calls read local
configuration and supported input mappings. They do not contact sellers or
check live availability.

Use `list_sources` to inspect all channels, or restrict it to `hotels`,
`flights` or `ground`. The paired dates add a preliminary eligibility check
for monthly rentals.

```json
{
  "intent": "list_sources",
  "params": {
    "category": "hotels",
    "check_in": "2027-01-31",
    "check_out": "2027-02-28"
  }
}
```

`configuration_status` describes local setup. `family` identifies channels
that can overlap, such as `openbnb` and `airbnb`. Ground entries also expose
`modes`. To inspect one channel, put its ID in `params.provider`. It must
belong to the selected `sources` when a selection is present.

```json
{
  "intent": "list_filters",
  "sources": ["flixbus", "12go"],
  "params": {"category": "ground", "provider": "flixbus"}
}
```

`list_filters` returns the common search schema in `parameters` and the
verified upstream inputs in `by_source`. Some additional filters and sorting
options run after collection. Both filter catalogs default to `hotels`.
`list_amenities` accepts only that category.

```json
{
  "intent": "list_amenities",
  "sources": ["openbnb", "ghotels", "pricewin", "hotelscombined"],
  "params": {"category": "hotels"}
}
```

The result maps each normalized amenity to its acquisition channels in
`amenities`, and each channel to its search filters in `by_source`.
A channel with no verified search filters has an empty list. For example,
this request sends the supported subset of three amenities to each source.

```json
{
  "intent": "search_accommodations",
  "sources": ["openbnb", "ghotels", "pricewin", "hotelscombined"],
  "params": {
    "location": "Manila",
    "check_in": "2027-01-21",
    "check_out": "2027-01-25",
    "adults": 2,
    "amenities": "wifi,pool,air_conditioning",
    "min_rating": 8.5,
    "sort": "price"
  }
}
```

The rating filter uses a 0–10 scale. A connector with a 0–5 scale receives
the equivalent value, or the next lower supported threshold when it has
fixed steps. A requested filter is a search hint until the property or a
seller confirms it. Check `unverified_amenities`, room-level evidence and
each rate's own terms. Generic breakfast availability and breakfast included
in the price are separate criteria.

## Dates, prices and result limits

The seven monthly-only channels are `anyplace`, `wunderflats`,
`housinganywhere`, `uniplaces`, `spotahome`, `landing` and `blueground`.
Their catalog entries carry `minimum_stay: "calendar_month"`. Search checks
one calendar month from check-in, clamping to the last day of the next month
when necessary. For example, 31 January to 28 February 2027 qualifies and
1 March to 31 March 2027 does not. A listing's own minimum can be longer.
Check `date_eligible` in the dated catalog response and the terms on the
individual listing. Monthly rent stays labelled `monthly` and never serves
as a nightly room price.

Public searches through `travel` request USD directly from providers that
accept a currency. Their schemas omit `currency` and the router ignores a
caller-supplied override. Some sources choose a market currency or accept no
currency argument. PriceWin Hotels uses `priceCurrency` only for the search
limits. Always read the currency on each original quote. This request policy
leaves the CLI currency controls, explicitly denominated calculations such
as `BudgetEUR`, existing watches and stored bookings unchanged.

For a stay of four nights, a quoted nightly rate of
USD 60 gives `nightly_price: 60`, `total_price: 240` and
`price_derived: "total_price"`. A quoted stay total of USD 240 gives the
same amounts with `price_derived: "nightly_price"`. The reported
`price_scope`, when available, distinguishes a room, a person or the whole
party. Multiplication by nights does not establish checkout taxes, fees or
a confirmed final total. A price with an unknown unit stays unconverted.

| Search | Ordering and scope |
| --- | --- |
| Hotels | Use `sort` with `price`, `expensive`, `rating`, `stars`, `distance` or `recommended`. Supported upstream sorts apply before provider page limits. Other sorts can rank only the collected results. |
| Accommodation | Discovery and room verification are separate steps. `max_candidates` limits properties checked for rooms, by default 5 and at most 8. `max_offers` limits matching offers, by default 12 and at most 40. |
| Flights | Use `sort_by` with `cheapest`, `duration`, `departure` or `arrival`. A single return ticket and a pair of one-way tickets remain distinct products. |
| Ground | Use `sort` with `price`, `duration`, `departure` or `arrival` for strict ordering within each direction. The default favors live prices and keeps different modes represented. At most 20 routes per direction are displayed, subject to the reply budget. `total_count` and `hidden_by_type` describe the collected routes. |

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

## Details through original references

Pass a returned property reference unchanged:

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
out. Property details reuse dated search offers from a bounded in-memory cache for
20 minutes, keyed by property, stay dates and adult count. A cache miss triggers
a fresh property search. These are search-level offers, not confirmed room rates;
the cache disappears when the process stops. Search supports up to three pages
and reports when more pages are available.
Provider-specific booking-site, style, deal and property-type filters only apply
to HotelsCombined. The booking-site inclusion and exclusion filters cannot be
combined.

`12go` uses the source's public typeahead to resolve exact, unambiguous place names and the date-specific public trips feed. It returns only bookable options matching the requested day, preserves source currency and original source identity, and warns that final price basis and booking terms require confirmation. Dates from the provider do not carry a timezone, so none is invented. A failed or malformed source response is an error, not an empty market.
