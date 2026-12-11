# Source follow-ups

## Requirement: dated rental price evidence

A single-property read must preserve the actual listing, lease dates, currency
and source price components. A dated rent, the total contract cost, refundable
deposit, occupancy and tenant eligibility are distinct facts. An advertised
monthly amount must not be labelled as a verified contract quote.

### Scenario: published dated total

When a supported source returns a total for the selected property and actual
lease period, preserve its amount and dates, explain fee and tax coverage, and
retain unknown guest-specific charges. Keep refundable deposits separate from
comparable accommodation cost only when their treatment is known.

### Scenario: incomplete or incompatible evidence

If the source needs authentication, does not expose the necessary public
contract, returns another listing or dates, or publishes only partial charges,
retain useful facts with an explicit status and limitation. Do not invent the
missing amount or treat an inaccessible quote as sold out.

## Requirement: original-reference transport detail

A transport follow-up must use the original source's confirmed per-result
contract, preserve source selection and verify the returned identity. State
which of schedule, real-time changes, fare and seats were actually checked.

### Scenario: supported trip lookup

Read the original trip or journey reference within bounded requests. Return
current source data and a timestamp without widening the request to other
providers or a new general route search.

### Scenario: snapshot-only source

Keep a cached result explicitly labelled as a snapshot when no direct endpoint
is implemented. A saved booking URL alone does not establish a fresh price.

## Requirement: honest ordering scope

Send each confirmed native sort before retrieving limited pages. Provider
capabilities and search metadata must distinguish that behavior from sorting
only the fetched results. Native ordering is not a guarantee of whole-market
coverage or of an all-in price order.

### Scenario: supported field and direction

The first and subsequent provider-page requests carry the verified order.
Tests assert the actual request and preserve the provider's price basis.

### Scenario: no verified native ordering

Do not add a speculative parameter. Keep local sorting and expose its scope,
including bounded or incomplete retrieval and any difference between an
advertised minimum and the dated price used after collection.

## Requirement: existing interface and release boundary

Keep the public tool names and source IDs stable. Update source capabilities
and docs alongside behavior. Validate with deterministic fixtures and explicitly
opt-in live checks. Do not publish or deploy a new binary in this change.
