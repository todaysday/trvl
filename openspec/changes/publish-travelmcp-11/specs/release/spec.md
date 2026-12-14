# Engine .11 release

## Requirements

- GitHub Actions builds trvl 2.0.0-travelmcp.11 from its triggering branch commit for Linux amd64 and arm64, verifies the assets and publishes only an immutable matching tag.
- The manifest and checksums identify both archives and the triggering source commit. Existing release and vulnerability checks remain enabled.
- TravelMCP pins the resulting release, its source and the independently verified SHA-256 for each architecture. Gottem remains separately verified.
- Deployment preserves persistent data and credentials; runtime validation covers version, health and representative provider calls.
