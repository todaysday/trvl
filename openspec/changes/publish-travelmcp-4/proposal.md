# Publish deployed TravelMCP engine

The release workflow and gateway Dockerfile still pin old trvl revisions, so rebuilding the gateway would revert production. Publish the deployed source commit 52745f1c1de9f911c4a995d38592ad6611be97c4 for Linux amd64 and arm64 under a new immutable release tag. Pin the gateway to those release archives, their verified checksums, and the same source commit. Keep Gottem's existing verified release. Do not compile either engine on CapRover.

The release workflow checks out the exact source commit, builds both architectures, verifies binary metadata and checksums, and publishes only against an existing matching tag. The gateway selects its architecture, verifies the archive checksum and SOURCE_COMMIT, and fails closed on mismatch.
