# Publish TravelMCP engine .11

The gateway is pinned to trvl .10 and needs the latest reviewed fork changes. Run the existing release workflow on the current branch commit with release version 2.0.0-travelmcp.11. Its source commit and immutable tag must match the triggering commit. Build and verify Linux amd64 and arm64 binaries in GitHub Actions, preserve the vulnerability gate, publish a manifest and checksums, and only then update the gateway pin.

The gateway Dockerfile selects the corresponding archive by architecture, checks the fixed SHA-256 and the embedded source commit, checks the reported version and continues to install the separately verified Gottem binary. Deployment preserves the existing persistent data, OAuth secrets and rollback image and never compiles either engine on CapRover.
