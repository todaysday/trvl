# Gottem fetch transport

`internal/scraper` calls the independently maintained Gottem executable from a
site adapter. It provides transport, bounded subprocess execution and the complete
quota/attempt report. Travel search, parsing, identity, prices and merging remain
in trvl.

There is no public generic scraping MCP tool. HotelsCombined and 12Go are not
registered by this package. Their parsers and source-specific URL builders require
verified current response schemas and representative source data before they can
produce travel results. Apify is a later, separate direct MCP integration with
independent collector mappings and cost limits.

## Go interface

`scraper.New(Config)` validates private operator configuration without starting a
process. `Client.Fetch(ctx, Request)` returns `(Report, error)`. Keep the report
when the error is non-nil: a failed fetch can contain several useful attempt and
quota outcomes.

An adapter supplies an explicit list of allowed public hostnames. The request
supplies only the URL, expected source representation (`html`, `json` or
`auto`), optional required data markers and whether provider-side JavaScript
rendering is needed. There are no arbitrary command flags, target headers, cookies
or request bodies.

```go
client, err := scraper.New(scraper.Config{
    Binary:       "/usr/local/bin/gottem",
    QuotaConfig:  "/data/gottem/quotas.toml",
    QuotaState:   "/data/gottem/quota-state.json",
    DomainState:  "/data/gottem/domain-state.json",
    AllowedHosts: []string{"verified-source.example.com"},
    EnvFrom:      []string{"REVIEWED_SCRAPING_PROVIDER_KEY"},
})
if err != nil {
    return err
}
report, err := client.Fetch(ctx, scraper.Request{
    URL:    sourceURL, // Built and checked by the source-specific adapter.
    Expect: "json",
})
if err != nil {
    // Preserve report.Attempts in the source diagnostics. Do not interpret this
    // as an empty hotel/flight market, and do not log the whole report.
    return err
}
// Parse *report.Content using that source's verified schema.
```

The hostname and environment name above are illustrative. This package does not
provide provider credentials, enable a quota account or invent a route order.
An empty `Config.Routes` uses the explicit `route_order` in Gottem's quota file.
Set `RoutesConfig` only when the operator supplies a separate routes TOML file.

## CLI contract

The client follows Gottem's free-only CLI and schema version 1:

```text
gottem [--config /absolute/routes.toml] fetch URL --free-only
  --quota-config /data/gottem/quotas.toml
  --quota-state /data/gottem/quota-state.json
  --domain-state /data/gottem/domain-state.json
  --domain-failure-threshold 3
  --allow-host host.example[,other.example]
  --timeout-ms REMAINING_MILLISECONDS
  --max-response-bytes 4194304
  --max-attempts 6
  --expect html|json|auto
  [--routes route.one,route.two]
  [--require-js]
  [--must-contain marker ...]
```

`--free-only` is always present. The client never requests remote execution,
race, hedge, paid operation or a fallback outside the operator's selected route
list. It does not retry Gottem: the Rust process owns sequential dispatch and its
durable reservation before each attempt.

Gottem writes one JSON report to stdout. A successful fetch exits 0; a reported
failure exits 1. trvl parses both outcomes and retains all attempts in their
original order. The report contains:

| Field | Meaning |
| --- | --- |
| `schema_version`, `ok` | Required protocol version and success flag |
| `url`, `route`, `provider` | Source and successful acquisition route |
| `http_status`, `content_type`, `content` | Returned HTML/JSON response and its status |
| `content_origin` | When supplied by Gottem: `source`, `rendered_html` or `extracted_document`; preserve this before parsing |
| `elapsed_ms`, `budget_spent_milli` | Fetch duration and static cost estimate consumed |
| `attempts` | Every dispatched or skipped route, with status, elapsed time and optional usage |
| `error` | Machine-readable failure code and Gottem's diagnostic |

Attempt usage keeps its account, provider, unit, amount, reserved amount, remaining
balance, confirmation flag and reset time. Static `cost_milli` and confirmed
`cost_actual_units`/`cost_actual_unit` remain separate; they are not silently
converted into dollars or interchangeable credits.

Attempts also retain `domain_health`: the persistent block flag, consecutive
failure count and configured threshold. `domain_blocked` and
`domain_state_error` are distinct from an empty search result. An
`extracted_document` is provider-extracted data, not the target's original page
or JSON schema. A site parser must explicitly support that representation;
preserving this field does not make an original-page parser compatible with it.

Errors such as `quota_unknown`, `quota_exhausted`, `paid_disabled`,
`access_denied`, `timeout` and `not_configured` are failures. A valid source
JSON document such as `[]` can be a successful fetch; only the site parser can
decide what it means for travel availability. Prose-only, truncated, malformed or
incompatible JSON reports are transport errors.

## Runtime bounds and environment

All clients in one trvl process share four subprocess slots. The default fetch
deadline is 60 seconds and includes waiting for a slot, source hostname resolution
and execution. The caller's earlier context deadline wins. Configuration can
shorten the deadline or raise it to at most five minutes.

Content is capped at 4 MiB; stdout is separately bounded at that content limit plus
1 MiB for JSON escaping and metadata. A very heavily escaped response may reach
the stdout bound first and is returned as `response_too_large`. Exceeding the
bound cancels and reaps the child. Commands use argv without a shell, inherit no
stdin, discard stderr and use trvl's `safeexec.Command` deadline/Unix process-group
containment.

Before starting Gottem, trvl rejects non-HTTP(S) schemes, IP literals, local or
special-use hostnames, credentials in URLs, known secret query keys, nonstandard
ports, hosts outside the explicit allowlist and DNS responses containing nonpublic
addresses. Gottem performs its own target checks, disables HTTP transport
redirects, and rejects a reported changed target URL. A provider that omits its
final target URL cannot prove the full remote redirect chain; review that
provider's documented controls before enabling its route. The allowlist comes
from reviewed adapter/operator configuration.

The child receives only basic runtime variables (`PATH`, `HOME`, temporary
directory, locale and certificate paths) and names explicitly listed in
`Config.EnvFrom`. GitHub/OAuth/JWT and trvl MCP authentication variables are
rejected from this list. Supply scraping-provider keys to the private trvl runtime
and name them here; they are never command arguments or build arguments.

`*scraper.Error` exposes a safe `Code`; its text does not include a URL, response
body, raw stderr or provider diagnostic. Context cancellation/deadline causes
remain available through `errors.Is`. Do not log `Report` or `Content` wholesale.

## Durable state and packaging

Docker integration awaits the tested Gottem source revision. Its packaging
contract uses `/usr/local/bin/gottem` and configuration/state under
`/data/gottem`. Preserve the entire directory, including the ledger, domain
history, `.lock` markers and account lease files, on the persistent volume.
This Go client never edits, resets or recreates quota state.

The client also explicitly passes `/data/gottem/domain-state.json`, alongside
its `.lock` marker, for durable domain/route failure history. With a custom
`QuotaConfig`, the default state paths are beside that file; `DomainState` can
override the history path. `DomainFailureThreshold` defaults to 3 and accepts
1–100, matching the CLI. The threshold must match the existing history. Block
resets are explicit administrative Gottem operations; the wrapper never clears
history automatically.

Build Gottem from its tested integration commit with
`cargo build --release --locked -p gottem-cli --no-default-features`. The default
Gottem feature set includes Chrome; the shared image intentionally omits it.
The current dependency graph still includes OpenSSL through Spider/SQLx, so the
build stage requires OpenSSL development files and the runtime must contain the
matching library. Pin the source SHA only after that Gottem revision passes its
own CLI, quota and HTTP tests.

## Offline verification

```bash
go test ./internal/scraper
go test -race ./internal/scraper
```

The tests run a local fixture executable and fake hostname resolution. They cover
the exact argv/environment boundary, valid empty JSON, exit-1 attempt reports,
malformed protocol data, target rejection before process creation, output bounds,
deadline termination and the shared four-process limit. They do not call scraping
providers or consume credits.
