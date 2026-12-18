# Follow-up

- Verify the .14 release on CapRover with five native Agoda pages, Trivago price-band coverage and ascending Trivago-only prices. Confirm that mixed searches retain the requested order.
- Before deploying unified source control, back up persistent trvl data and run the reviewed one-time source-state migration while the service is stopped; verify the migrated switches before restarting.
- Add detail-operation health for the fork's sources; current metrics cover searches and explicit diagnostic searches.
- Add a catalog of actually supported filters and sorting for each source, including Airbnb and HotelsCombined.
- Verify the new amenity handling and HotelsCombined Gottem fallback on CapRover after the user authorizes the next deployment; confirm multiple eligible configured routes and the 145-second shared deadline against live provider behavior.
- Complete the full short regression suite for hotels, travelmcp, models and MCP; focused amenity and search regressions passed, but the full run was interrupted while hotel tests were still running.
- For each later engine release, publish both verified architecture archives before updating the TravelMCP Dockerfile release, source commit and checksums together.
