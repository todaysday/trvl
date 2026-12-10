# Unified provider control

## Requirement: registry-managed fork sources

The existing provider tools SHALL list, enable, disable and test the reviewed fork sources using the same persistent provider-state document as native providers. Their connection settings SHALL remain operator-controlled and keys SHALL remain in the runtime environment.

### Scenario: disable and re-enable

Given a configured source, when `remove_provider` disables it, the source SHALL NOT be queried. When `configure_provider` enables it, subsequent requests SHALL use its existing connection settings.

### Scenario: missing connection

Given a reviewed source with no valid connection settings, enabling SHALL return an error and leave registry state unchanged.

### Scenario: migrate old switches

The explicit one-time migration SHALL preserve previously disabled and enabled switches, existing native registry records and connection secrets, and SHALL be safe to rerun. Runtime SHALL not use the former connection-file enable switch.

### Scenario: test and health

An explicit `test_provider` request SHALL perform a source-appropriate search and report the real result. Provider listing and health SHALL report recorded observations without initiating a network call.
