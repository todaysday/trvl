# Source follow-ups: rentals, transport and ordering

Reviewed on **2026-12-11**, starting from trvl commit
`571f0f3abacb0f57645ffe83c3a818c4a32fd711`, on `codex/travelmcp-2`.
Scope and acceptance criteria are recorded in
`openspec/changes/complete-source-followups/`. GitHub Issues are disabled in
this repository, so the change uses that scoped repository record.

This change updates source code and integration documentation. It does not
publish a binary, change a release version, move production image pins or
deploy the gateway. Existing running installations do not acquire these
capabilities until separately built and deployed.

## Rental cost coverage

| Source | Implemented read | Price confidence and confirmed limits |
| --- | --- | --- |
| HousingAnywhere | Anonymous `POST /api/v2/bookings/rental-conditions/estimate` with the original `unitTypeId` and exact dates. Reconciles `contractValue`, the complete rent instalments, `tenantFee` and `bookingAmount`. | A source estimate, always `stay_price_verified: false`. Exposes full rent, known required one-off fees and unresolved charges. Recurring costs are not multiplied by a guessed month count. Refundable deposits remain separate. |
| Uniplaces | Dated public listing HTML, using embedded `priceDetails.request/data`. Verifies offer ID/version, dates, guest count, currencies, consecutive billed months and all payment stages. | Can verify the source contract cost when published mandatory charges are resolved. Otherwise returns partial known costs. The standalone core pricing endpoint returned HTTP 401 and is not used. Taxes, eligibility and availability remain separately qualified. |
| Wunderflats | The concrete listing's published fixed rent, followed by public `/api/nexus` `costSummary` with exact dates and published amounts. | Estimate only: the calculator accepts amounts, not the listing identity. Adds the tenant fee (`sftValue`) and known final cleaning fee. The landlord percentage commission is not a tenant charge. Grouped, seasonal, mixed and open-ended pricing remains explicitly unverified. |

All three source contracts use an inclusive final rental date. The adapter
sends `check_out - 1 day`, while retaining trvl's original exclusive checkout.
It keeps the source's billed contract dates when they cover a longer period.
Amounts in minor currency units are converted once, with exact integer
reconciliation before conversion. Source currency is never relabelled as USD.

`source_rent_total` and `known_cost_total` remain useful even when a verified
`total_price` is unavailable. `price_components`, `unresolved_costs`, deposits
and `published_mandatory_costs_known` explain what was actually established.
Unknown charges do not become zero. `dated_rent_estimate` and `dated_quote`
are separate provider capabilities.

### Primary-source observations

- HousingAnywhere's public listing client publishes the estimate request in
  its [listing bundle](https://housinganywhere.com/dist/ha-pages-Listing-index-ts-6425d4efb082596b.bundle.js)
  and [application bundle](https://housinganywhere.com/dist/app-9116aab49e3ab1cb.bundle.js).
  These asset hashes are evidence snapshots and are not hard-coded runtime dependencies.
- The [Uniplaces dated public offer](https://www.uniplaces.com/accommodation/lisbon/157172?move-in=2027-03-01&move-out=2027-07-31&guests=1)
  supplied the matching request and payment schedule without credentials.
- Wunderflats' [public application bundle](https://wunderflats.com/public/spa.1d55b4ba379b6da83b66.js)
  publishes `getCostSummary`. Its [tenant-fee guidance](https://wunderflats.com/en/help/post/75000054566)
  distinguishes the tenant service fee from landlord commission.

Four bounded live reads through the implemented Go rental adapters succeeded:

| Read | Observed source calculation |
| --- | --- |
| HousingAnywhere, 2027-03-01 to 2027-04-01 | EUR 1,050 rent + EUR 315 tenant fee = EUR 1,365 known-cost estimate; unverified final total. |
| Uniplaces, 2027-03-01 to 2027-08-01 | EUR 1,975 rent + EUR 316 tenant fee = EUR 2,291 verified source cost; EUR 500 deposit separate. |
| Wunderflats grouped listing | Explicit group limitation; no invented unit quote. |
| Wunderflats concrete Munich unit, 2027-03-01 to 2027-09-01 | EUR 10,500 rent + EUR 249 tenant fee + EUR 309 cleaning = EUR 11,058 known-cost estimate; EUR 2,800 deposit separate. |

These observations are contract checks, not property recommendations or price
guarantees. No reservations or checkout operations were performed.

## Original-reference transport details

Swiss Transport's [published trip endpoint](https://transport.opendata.ch/docs.html#trip)
accepts the original `journey.trip.id` plus its source service day. A public
`/v1/connections` response followed by that exact `/v1/trip` read returned
HTTP 200 and the same trip/day, with 12 stops and source cancellation and
occupancy forecast fields. Forecasts are not available-seat counts; no fare
or ticket-condition verification is claimed.

RegioJet's public website uses anonymous `/routes/search/simple` and
`/routes/{routeId}/simple` reads. The
[provider's route/price-class schema](https://api.swaggerhub.com/apis/regiojet/affiliate/1.1.0)
documents the response model; the affiliate service's authentication is
separate from the public website host. The observed public detail response
matched route `8898869778`, stations `372825000` to `3088864001`, and supplied
four REGULAR price classes, seat counts, terms and surcharge fields.

The adapter preserves those original identifiers, rejects mismatches, and
keeps service date, segment and currency in the source reference. RegioJet
prices are explicitly for one REGULAR adult. Credit fares, ordinary fares
and surcharges remain distinct; no final party-total or seat reservation is
claimed. EUR/CZK are selected using the source's `X-Currency` contract.

The bounded native Go transport live test encountered this environment's
existing DNS restriction before HTTP (`network is unreachable` for the
configured resolver). The anonymous primary-source reads above succeeded
through the environment's normal public request path. Deterministic fixtures
exercise the actual Go search/reference/detail code. **Do not report a native
Go transport end-to-end live pass in this environment.** No networking guard
or source access control was changed.

## Ordering before source page limits

`providers_list.sources[].sorting_capabilities` and `list_filters.sorting_by_source`
describe implemented native controls. Search `ordering_by_source` combines
the requested normalized order with actual successful or partial provider
outcomes. Failed and skipped sources do not acquire an ordering claim.

- Flatio: `cheapest`, `bestRated`, `newest`, `recommended`.
- Spotahome: `bestPrice`, `recentlyListed`, `bestMatch`.
- Existing supported controls for other adapters share direction
  normalization, including explicit `price` plus `desc` and HotelsCombined's
  `price_a`/`price_b`. Blank default ordering retains existing provider behavior.
- Blueground and Wunderflats have no verified native sort selector in the
  examined public contracts. Their ordering coverage remains `fetched_results`.
- HousingAnywhere's native price selector uses minimum advertised monthly
  rent, which may differ from rent for the selected dates.
- Native advertised price does not establish complete stay cost. A
  `total_price` request retains `fetched_results` scope even when a native
  price preselection is sent. Source price basis remains visible.
- When recency/popularity has no comparable local field and no supported
  native selector, the original source order is retained with an explicit
  limitation. It is not described as a completed local sort.

Two bounded primary-source reads confirmed the new native selectors:
[Flatio newest](https://www.flatio.com/s/Berlin?f%5Border%5D=newest) returned
HTTP 200 with the `newest` option selected; [Spotahome recently listed](https://www.spotahome.com/s/berlin/for-rent:apartments?sortBy=recentlyListed)
returned HTTP 200 with `searchSortBy: recentlyListed` and page 1.
These confirm the source selector contract, not complete market coverage.

Neither `upstream_before_pagination` nor `fetched_results` promises a globally
complete cheapest listing. Page caps, source coverage, currencies, eligibility,
candidate verification and response size still matter. If optional ordering
metadata is shortened, `ordering_metadata_partial` explicitly reports it;
ranked result rows and original references are retained.

## Verification

Go **1.27.4**, `-mod=readonly`, ordinary suites in `-short` mode:

| Package | Passing top-level tests | Passing subtests | Skipped top-level tests |
| --- | ---: | ---: | ---: |
| `internal/sources` | 19 | 0 | 0 |
| `internal/hotels` | 1,119 | 490 | 15 |
| `internal/ground` | 860 | 734 | 44 |
| `internal/travelmcp` | 80 | 42 | 0 |
| `mcp` | 1,278 | 385 | 33 |
| **Total** | **3,356** | **1,651** | **92** |

All five package runs passed, with **zero failures**. MCP also skipped one
nested case. Skipped tests are not counted as successful checks; the default
suite retains its live/platform/environment gates.

- A focused `-race` run across all five packages passed **85 top-level tests
  and 53 subtests**, with one opt-in live suite skipped.
- The final additional malformed-data and seasonal-pricing guards were
  followed by a fresh rental `-race` run: **31 top-level tests and 49 subtests
  passed**, with one opt-in live suite skipped. These overlap the counts above
  and are not additional independent tests.
- `go vet -p 4` passed for all five affected packages; the hotel package was
  checked again after the final rental guards.
- Formatting and `git diff --check` passed. No release workflow, version,
  image pin, binary or deployment configuration is changed.
- GitNexus impact analysis and the staged change-scope review completed.
  The indexed review reported 55 changed files, 104 touched indexed symbols
  and 14 affected indexed flows, with high aggregate impact from shared hotel
  ordering and MCP discovery. Those paths received full package regression
  coverage and independent cross-review. New provider helpers were reviewed
  directly as well. Its unavailable FTS extension did not block graph impact
  or change-scope analysis.

Deterministic cases cover currency/date/identity mismatch, 28/31-night rental
boundaries, full payment reconciliation, missing cleaning-cost evidence,
seasonal/mixed-unit exclusions, original transport references, source scope,
direction aliases, provider page selection, discovery and reply bounds. Review
found and fixed missing Uniplaces cleaning fields incorrectly clearing cost
uncertainty; empty, null, missing and wrongly typed fields now retain `partial`.
It also preserved Google's implicit multi-order search instead of turning a
blank sort into an explicit price request.

The four rental live checks occurred before the final conservative
malformed-data/seasonal guards; the final deterministic/race checks include
those guards. Public transport and sort-selector observations and their
environment limitations are recorded in the sections above. No full upstream
cross-platform CI matrix or deployment test is claimed.
