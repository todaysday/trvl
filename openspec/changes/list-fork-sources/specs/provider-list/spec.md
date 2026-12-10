# Provider listing

## Requirement: show fork sources with native providers

`list_providers` SHALL return the fork's seven selectable sources and the reviewed native registry entries in one provider list. Each fork entry SHALL include its source ID, name, type, searchable categories, configuration status, and health status.

### Scenario: configured and disabled sources

Given configured connections and registry state enabling `hotelscombined` and disabling `12go`, when `list_providers` runs, it reports them respectively as `configured` and `disabled`, with health `not_checked` until a search is observed.

### Scenario: missing or invalid configuration

Given a missing source entry or malformed configuration file, when `list_providers` runs, the entry is respectively `not_configured` or `invalid_configuration`; it remains visible.

### Scenario: no network requests or secret exposure

When listing providers, the tool SHALL make no source calls and SHALL NOT return credentials, commands, endpoint URLs, or environment values from fork configuration.

### Scenario: existing native providers

Given a reviewed native provider enabled in the registry, the response SHALL retain that provider and its native-registry metadata alongside the fork entries.
