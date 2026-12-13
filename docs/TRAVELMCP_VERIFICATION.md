# TravelMCP 2.0 verification record

## 2.0.0-travelmcp.10

The local HTML server checks the encoded stay, currency, mismatched replies
and cache isolation. A simulated March request receives a December price
in EUR. The result retains the mismatch warning. This test does not
establish which currency a live Google server will return.

The Google Flights fixture counts one outbound request and three for a
return including its two one-way segments. The PriceWin timeout fixture
retains 53 results and distinguishes a timed-out page from a page limit.
OpenBNB tests cover exact totals and incomplete evidence. Batch and compact
tests check ordering, cancellation, repeated IDs, partial errors, payload
size, pagination and access to the original search cards.

```sh
go test -short ./internal/flights ./internal/hotels ./internal/providers ./internal/travelmcp ./mcp -run 'GoogleHTMLStay|MCPGoogleSavings|ProviderTimeoutBreakdown|OpenBNBFinalQuote|OpenBNBCharge|BatchDetails|CompactMode'
```

## 2.0.0-travelmcp.9

The hybrid hotel fixtures use both list formats. They check identity
conflicts, dated amounts, currency, missing references, cached quote age,
deadlines and refusals. Flight and ground fixtures check bounded polling,
partial responses, transport diagnostics, and reuse of earlier searches.
Accommodation fixtures distinguish fees from taxes and verify uncertainty
for split stays. Health tests separate dispatched requests from cache hits.
Saved-page tests check ordering, reply size and distinct source references.

Run the focused offline checks with

```sh
go test -short -count=1 ./internal/{flights,hotels,ground,searchctx,mcpbridge,travelmcp} ./mcp \
  -run 'GoogleHealth|GoogleHybrid|GoogleCode13|FlightBridge|NativeReturnVariantsReuseEveryQuery|MCPTransportDiagnostics|Virail|PriceWinFlight|OpenBNBCharge|SavedPageDensity|CompactHotelReferences|ProviderHealthSurfaces|SavingsPass'
```

Live Google coverage, Virail completion rates and PriceWin elapsed times
depend on the deployment and the upstream responses. Inspect provider
health and gateway timings after deploying the paired gateway release.

## 2.0.0-travelmcp.8

The offline Google tests compare RPC request payloads with the original
examples and simulate search responses, cache age, force refresh, deadlines,
partial results and explicit throttling. They measure request counts against
fixtures. Live latency and quota availability depend on the deployment.

MCP fixtures cover 18 gallery-heavy OpenBNB results and separately follow
saved pages for 155 hotel and 155 flight records, including pinned results,
detail references and page expiry. A concurrency test occupies four search
slots while reading the catalog. To repeat these checks, run

```sh
go test -short -count=1 ./internal/batchexec ./internal/hotels ./internal/flights ./internal/providers ./internal/travelmcp ./mcp \
  -run 'GoogleRPC|GoogleDiscovery|GoogleProductCooldown|GoogleExplicitLimit|GoogleFlightsBudget|GoogleBudgetKeepsPricewin|GoogleTransientAlternatives|HealthSummaryPartial|SourceHealth|SearchPagesPinnedRows|CompactDiscovery|StayAlternatives|CatalogIndependent|CatalogQueue'
```

## Earlier checks

For the 2026-12-11 rental, original-trip detail and ordering follow-ups, see
[the current source follow-up record](TRAVELMCP_SOURCE_FOLLOWUPS.md).
The dated record below describes the earlier integration checkpoint and its
limitations at that time; its deferred-source list is historical.

Verified on 2026-12-09 against trvl baseline
`bd7aad9c3fee1f8248d4e674cb78adcf21aeecdd`. This record covers the ready-source
integration (concept stages A/B) and the internal Gottem CLI client. It does
not claim that all native providers or future scraping adapters work live.

## Automated checks

- `go vet -p 2 ./...`: passed with Go 1.27.4.
- Full short suites for models, deep-clone test helpers and CLI: passed.
- Full short hotel suite: passed, including the existing native search paths.
- Full short ground suite: passed after station-identity compatibility fixes.
- New bridge and adapter packages: passed with the race detector. Fixtures
  exercise HTTP JSON/SSE, stateless/stateful sessions, stdio lifecycle,
  credential isolation, deadlines, error redaction and response bounds.
- Source-selection, configuration/cache isolation, inherited scopes, composed
  round trips, fare filters and cancellation regressions: passed. Targeted
  hotel, flight and ground concurrency cases passed with the race detector.
- Source-specific details, opaque references, room conditions, raw currency
  preservation, passenger pricing and partial/unavailable stays: passed.
- PriceWin terminal-failure snapshots preserve earlier rows; Virail failure
  envelopes preserve usable trips. Invalid or wrong-date Go2Trip return
  itineraries cannot become a cheap round-trip headline.
- All-selected unconfigured/disabled/unsupported sources produce blocked
  completeness with structured explanations, without widening to native
  providers. Route-not-served and not-selected skips retain their semantics.
- Gottem client normal and race tests: passed using isolated local fixtures;
  no paid scraping requests or provider credentials were used.
- Gateway owner authentication, anonymous rejection, health, redacted audit,
  guide tools and environment scoping: passed in the TravelMCP repository.
- Real FastMCP gateway to Go stdio backend: passed. A selected unconfigured
  source returns structured `success: false` with `not_configured` and blocked
  completeness. A Linux seccomp guard denies all child network syscalls,
  proving that this case does not launch hidden native fallback requests.
- The retained vendored Airbnb implementation: 268 offline tests passed.

Full flight and MCP short runs initially exposed two outdated fixture
expectations: an explicit EUR currency and the new structured all-source
failure contract. Both were corrected and their affected tests passed. The
full suites were not repeated after those narrow expectation changes.

Thirteen browser/CDP/auth provider tests fail in this execution environment.
All thirteen were reproduced on a separate clean checkout of the unchanged
baseline above. They are recorded as baseline failures, not passing tests.
The complete upstream cross-platform CI matrix, coverage floor and container
image build were not executed here.

## Live source checks

| Source | Observed outcome |
| --- | --- |
| Go2Trip | A real Go adapter search for MNL to CEB on 2027-01-21 returned five offers. Original GBP amounts, booking references and flight segments survived normalization. |
| ghotels | A real Go-to-stdio search in Manila for 2027-01-21 through 2027-01-25 returned three hotels. The test runtime needed `socksio` for this environment's SOCKS proxy; the quotes remain unverified lead-in prices. |
| OpenBNB | Stdio initialization and tool discovery worked. A live search could not resolve `www.airbnb.com` while fetching robots.txt (`EAI_AGAIN`). No robots override or access-policy bypass was attempted. |
| PriceWin | Direct MCP initialization from the execution network returned HTTP 403. Adapter mapping and polling were tested against the available published connector schemas and isolated fixtures. Live reachability remains deployment-specific. |
| Virail | Direct MCP initialization from the execution network returned HTTP 403. Mapping was checked against the published implementation and isolated fixtures. Live reachability remains deployment-specific. |

These checks did not create bookings, spend scraping-provider credits or alter
the production deployment. Results and prices are snapshots, not guarantees
of future availability.

## Earlier deferred stages (2026-12-09 snapshot)

The Gottem fork is being released separately. The Go client matches its
free-only CLI/JSON contract, including quota and domain state, attempt reports
and `content_origin`. The Docker image must pin the tested, published Gottem
implementation commit before activating it; the original upstream revision
does not contain that implementation.

HotelsCombined and 12Go are not registered as working travel sources. They
require verified response schemas, site-specific mappers and permitted live
checks, including dates, occupancy, actual prices and quota consumption.
Apify remains deferred until after Gottem and will use independent direct
collector integrations with distinct source identities and limits.

The existing production configuration and persistent data remain unchanged.
