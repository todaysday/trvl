# Report health of fork sources

## Problem

The provider health tool summarizes the existing local health journal, but the fork's independent MCPs and native adapters were absent from that journal and dashboard. A configured source was therefore indistinguishable from a working one.

## Design

Record the outcome, elapsed time and result count of each attempted fork-source hotel, flight and ground search using trvl's existing redacted health journal. Do not record requests skipped because a source is disabled, unconfigured or unsupported. Count partial responses separately and include their results. Report a usable rate that includes complete responses and partial responses with results. Recognize legacy partial records when reading the journal. Exclude retired sources from current reports. Never initiate an additional search just to display health.

Extend `provider_health` with every fork source, its configuration status, latest recorded outcome and the existing aggregated timing, result, freshness and failure data. A source without observations reports `not_checked`. The native provider circuit breaker does not apply to fork sources. The provider list reads the same latest outcome and observation time.

Pseudocode:

```
start = now()
results, status = execute_original_search()
if status indicates an attempted request:
  health_log.append_redacted(source, operation, status, elapsed, result_count)
return results, status unchanged

provider_health = aggregate_existing_health_log()
for each fork source:
  include configuration status and latest observed outcome, or not_checked
```

## Acceptance

- Successful, partial, failed and timed-out searches are classified distinctly; disabled, unconfigured and unsupported operations do not count as source failures.
- Provider listing and health show the six fork sources without network probes or secrets.
- Search outputs remain unchanged and no release build or deployment is performed in this change.

## Limitations

This measures ordinary search operations and explicit diagnostic searches, not individual detail calls. A source has no observed health until it is searched. Fork-source records use a synchronous write to the existing redacted journal so a short-lived process cannot lose a queued record when it exits.
