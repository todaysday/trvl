# Include fork sources in the provider list

## Problem and scope

The `list_providers` tool reads only the reviewed native-provider registry. Search additionally uses seven fork sources configured independently in `TRVL_MCP_CONFIG`, so the existing list omits sources that can be selected for searches.

## Design

Keep the existing `list_providers` operation and return one `providers` collection. Append the fork's openbnb, ghotels, pricewin, virail, go2trip, hotelscombined, and 12go entries alongside reviewed native providers. Mark source type as `mcp`, `adapter`, or `native`; derive each fork source's categories from the existing search source catalog. Read connection configuration and shared registry state without exposing commands, endpoints, credentials, or environment variables. Expose configuration status as configured, disabled, not_configured, or invalid_configuration; expose last observed health or not_checked without making a network request.

Pseudocode:

```
providers = fork_source_descriptors.map(source => {
  categories = search_catalog.categories_containing(source.id)
  status = inspect_existing_source_configuration(source.id)
  return source metadata, categories, status, last observed health
})
providers += reviewed_registry.list_enabled().map(native_provider_summary)
return providers
```

## Acceptance

- All seven fork sources are listed even when absent or disabled in configuration.
- A missing configuration, explicitly disabled source and malformed configuration are distinguished without reporting a healthy network connection.
- Native reviewed providers still appear and no configuration or secret values leak into output.
- Listing has no network side effects. Unit tests cover mixed source configuration and categories.

## Deferred scope

Unified supported-filter catalogs remain separate work and are recorded in `openspec/TODO.md`.
