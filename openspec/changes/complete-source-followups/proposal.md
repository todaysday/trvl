# Complete source follow-up coverage

## Problem

The audit of `571f0f3` found dated rental quotes missing for HousingAnywhere,
Uniplaces and Wunderflats, direct transport details limited to Transitous, and
several accommodation sources ordering only the pages already retrieved.
These gaps make it harder to verify a selected result or interpret a ranked
shortlist. The user requested these improvements before considering another
binary release.

## Scope

- Implement permitted, independently verified public contracts for dated rental
  prices and original-result transport details where available.
- Pass supported provider ordering before bounded pagination and expose the
  ordering scope when a source cannot do that.
- Preserve the difference between rent, known charges, refundable deposits,
  guest eligibility, calendar availability, current fares and seat inventory.
- Align provider capabilities, regression tests and documentation with observed
  support and remaining limits.

## Acceptance

See `specs/source-followups/spec.md`. New contracts need primary-source evidence
and deterministic tests. Live checks are bounded, read-only and opt-in.

## Boundaries

No release, version bump, production image pin change or deployment. No paid
scraping, new browser runtime requirement, booking request or account mutation.
Use existing source selection, timeout and response-size controls.

GitHub Issues is disabled on this fork (the scoped issue creation returned
HTTP 410). This OpenSpec change retains the requested scope and acceptance
criteria in the existing project tracking system.
