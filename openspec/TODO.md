# Follow-up

- Check saved accommodation pages on CapRover after engine upgrades. Compare every section with the original candidate count and keep unverified property prices out of booking totals.
- Before deploying unified source control, back up persistent trvl data and run the reviewed one-time source-state migration while the service is stopped; verify the migrated switches before restarting.
- Add detail-operation health for the fork's sources; current metrics cover searches and explicit diagnostic searches.
- Add a catalog of actually supported filters and sorting for each source, including Airbnb and HotelsCombined.
- Verify the new amenity handling and HotelsCombined Gottem fallback on CapRover after the user authorizes the next deployment; confirm multiple eligible configured routes and the 145-second shared deadline against live provider behavior.
- Complete the full short regression suite for hotels, travelmcp, models and MCP; focused amenity and search regressions passed, but the full run was interrupted while hotel tests were still running.
- For each later engine release, publish both verified architecture archives before updating the TravelMCP Dockerfile release, source commit and checksums together.
- Search response pages — verify the released engine through TravelMCP in OpenCode, Muse and ChatGPT when the rollout is authorized.
- Verify stay budget snapshots and provider currency bounds against TravelMCP openspec/changes/require-stay-price-bounds before release. HomeToGo changes and live requests remain deferred.
- Verify published .18 archives and the deployed gateway against their source revisions. Keep HomeToGo paused until the scheduled manual recheck.
- [ ] On the next Hostelworld release, verify the published binary against a live city with more than 100 properties. Multi-page provider traversal currently has fixture coverage. Keep average prices provisional until actual room capacity, availability and taxes can be checked.
