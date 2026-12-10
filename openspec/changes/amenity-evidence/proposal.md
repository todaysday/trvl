# Preserve properties with unknown amenities

Short search results often omit amenities. Treating omitted fields as absent removes legitimate properties, including those already filtered by a provider. Accommodation offer evaluation also labels unreported amenities as missing. HotelsCombined currently pins first-page and detail requests to a single Gottem route, preventing its configured fallback order from working.

Retain properties when amenity evidence is incomplete and expose requested, unverified amenities. Recalculate this list after enrichment. Normalize explicit equivalents including Wi-Fi and washer; do not infer availability from an omitted field. Offer evaluation marks unknown amenity evidence as unknown, not absent, and does not certify an unverified offer as a match. Each integrated provider receives only the generic amenity filters it supports. HotelsCombined first-page and detail fetches use Gottem's configured free-only route order; later pages retain their dedicated navigation routes.

Algorithm: for each result, compare canonical amenity names and attach unmatched requirements as unverified; enrich surviving results and repeat comparison. For an offer, put requirements without positive evidence into unknown criteria. For each provider, send the intersection of requested filters and that provider's supported set.
