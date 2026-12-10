# Amenity evidence and renderer routing

## Requirements

- A search result is not discarded solely because requested amenities are absent from its summary. Returned results list requested amenities without evidence as `unverified_amenities`, recalculated after enrichment.
- Equivalent supported spellings such as free_wifi and wifi, and washer and washing machine, match. Negative or unrelated text is not positive evidence.
- Accommodation offers without evidence of a requested amenity expose it as unknown, rather than asserting it is absent or confirmed.
- Airbnb and HotelsCombined receive only supported generic amenity filters. Unsupported requests remain unverified instead of failing the whole provider.
- HotelsCombined first-page and detail rendering use the configured Gottem free-only route order, with the existing attempt, deadline and marker checks. Pagination uses routes capable of navigating to its requested page.
