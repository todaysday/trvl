# Engine release consistency

## Requirements

- The trvl release workflow builds Linux amd64 and arm64 from commit 52745f1c1de9f911c4a995d38592ad6611be97c4, stamped 2.0.0-travelmcp.4 and published to its matching tag only after verification.
- The TravelMCP Dockerfile downloads those exact archives, pins each SHA-256, verifies the embedded source commit, and continues to download the previously verified Gottem binaries.
- Docker image construction never compiles trvl or Gottem on CapRover. Future release pin changes must update the source, tag, architecture checksums and docs together.
