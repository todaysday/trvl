# Manage fork sources through the provider registry

## Goal

Use trvl's existing provider tools and shared provider-state journal to enable, disable, list, and test the seven reviewed fork sources. Their connection details remain operator-managed; keys remain in CapRover. This change does not allow runtime editing of addresses or commands.

## Design

Keep one reviewed fork-source catalog in `internal/providers`. The `provider-state.json` document becomes the only runtime authority for enable/disable state, using the same locked, atomic writer as native providers. Connection descriptions remain in `TRVL_MCP_CONFIG` because MCP processes and HTTP transports need different connection parameters from native providers; they no longer carry the runtime enable switch. A configured fork source with no explicit registry record defaults enabled. `configure_provider(id)` enables a known, configured fork source; `remove_provider(id)` disables it. Unknown IDs and missing or invalid connection settings are errors. Preserve existing native provider behavior.

All searches and details consult the same registry state before contacting the source. `test_provider(id)` uses one bounded live search appropriate to the source, returning the original status and result count; it consumes provider quota only when explicitly called. Normal searches feed the existing health journal; listing and health summaries do not initiate probes.

Pseudocode:

```
source_config(id):
  connection = read_connection_settings(id)
  if registry.fork_enabled(id) is false: return disabled
  return connection

configure_provider(id): verify reviewed source and connection; registry.set_enabled(id, true)
remove_provider(id): registry.set_enabled(id, false)
test_provider(id): run one appropriate search; return actual source status
```

Before deploying the new binary, run the one-time `scripts/migrate-fork-source-state.py` against the persistent trvl data directory while the service is stopped. It copies each old connection-file switch into the existing provider state without overwriting an existing registry record, then removes old switches from connection settings. The script locks the same registry lock and atomically writes state before connection settings. It is an explicit migration, not a runtime compatibility path. Back up the data directory before running it and verify values and ownership before restarting. No migration or deployment happens in this change.

## Acceptance

- All seven sources share registry-managed enable/disable state and retain their original connection settings and credentials.
- A disabled 12Go or HotelsCombined source cannot be searched directly or through the unified route; enabling it works without changing another source.
- Native-provider state survives concurrent registry updates; unknown, missing or malformed source configuration cannot be silently enabled.
- The migration preserves prior enabled/disabled values and existing state, does not print secrets and can safely be rerun.
- Health status is observed from searches and explicit tests; no network request happens for listing or health summaries.
- Tests run locally; no binary release build, push or server update occurs until separately requested.
