# Follow-up

- Verify HotelsCombined pagination beyond the first page when the ScrapingAnt quota is available again.
- Before deploying unified source control, back up persistent trvl data and run the reviewed one-time source-state migration while the service is stopped; verify the migrated switches before restarting.
- Add detail-operation health for the fork's sources; current metrics cover searches and explicit diagnostic searches.
- Add a catalog of actually supported filters and sorting for each source, including Airbnb and HotelsCombined.
- Verify the new amenity handling and HotelsCombined Gottem fallback on CapRover after the user authorizes the next deployment; confirm multiple eligible configured routes and the 145-second shared deadline against live provider behavior.
- Provide multiple page-specific HotelsCombined pagination routes with equivalent navigation scripts if fallback across renderers is needed for pages beyond the first.
- Complete the full short regression suite for hotels, travelmcp, models and MCP; focused amenity and search regressions passed, but the full run was interrupted while hotel tests were still running.
- For each later engine release, publish both verified architecture archives before updating the TravelMCP Dockerfile release, source commit and checksums together.
- After the .11 release workflow succeeds, verify its manifest and both architecture archives before updating and deploying the TravelMCP pin.
