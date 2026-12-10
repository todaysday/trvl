# Fork source health

## Requirement: report observed source health

Searches through fork sources SHALL record outcomes, timings and result counts in the existing health journal. The provider health operation SHALL include configured and unconfigured fork sources and summarize recorded observations. The provider list SHALL display the latest outcome and observation time without initiating a network request.

### Scenario: source has not been contacted

Given no recorded searches for a source, the source health SHALL be `not_checked`, independently of its configuration status.

### Scenario: source is unsupported or disabled

Given a skipped, disabled or unconfigured source, the search SHALL NOT write an upstream failure record.

### Scenario: partial results

Given a search that returns incomplete results, the latest outcome SHALL be `partial`; it SHALL NOT be reported as a complete success.

### Scenario: credential confidentiality

Search-health records SHALL use the existing journal redaction. Listing or summarizing health SHALL NOT expose configured commands, credentials or endpoint URLs.
