package models

// CompleteRoomPrices adds the missing amount for a dated room quote. Explicit
// provider values, even if rounded differently, always take precedence.
func CompleteRoomPrices(nightly, total float64, basis, derived, checkIn, checkOut string) (float64, float64, string) {
	switch basis {
	case "", PriceBasisRoomNightly, PriceBasisRoomTotal, PriceBasisTaxInclusiveTotal:
	default:
		return nightly, total, derived
	}
	switch {
	case nightly > 0 && total == 0 && (basis == "" || basis == PriceBasisRoomNightly):
		_, total = NormalizeHotelPrice(nightly, PriceBasisRoomNightly, checkIn, checkOut)
		if total > 0 {
			derived = "total_price"
		}
	case total > 0 && nightly == 0 && basis != PriceBasisRoomNightly:
		nightly, _ = NormalizeHotelPrice(total, PriceBasisRoomTotal, checkIn, checkOut)
		if nightly > 0 {
			derived = "nightly_price"
		}
	}
	return nightly, total, derived
}

// CompletePriceUnits uses this room's dates in preference to the search dates.
// A partial date must never be joined with the other endpoint of another stay.
func (r *Room) CompletePriceUnits(checkIn, checkOut string) {
	if r.CheckIn != "" || r.CheckOut != "" {
		checkIn, checkOut = r.CheckIn, r.CheckOut
	}
	if r.NightlyPrice == 0 && r.TotalPrice == 0 {
		switch r.PriceBasis {
		case PriceBasisRoomNightly:
			r.NightlyPrice = r.Price
		case PriceBasisRoomTotal, PriceBasisTaxInclusiveTotal:
			r.TotalPrice = r.Price
		}
	}
	r.NightlyPrice, r.TotalPrice, r.PriceDerived = CompleteRoomPrices(r.NightlyPrice, r.TotalPrice, r.PriceBasis, r.PriceDerived, checkIn, checkOut)
	for i := range r.InventoryOptions {
		r.InventoryOptions[i].CompletePriceUnits(checkIn, checkOut)
	}
}

// CompletePriceUnits keeps each seller's prices independent of the parent.
func (q *RoomInventoryQuote) CompletePriceUnits(checkIn, checkOut string) {
	if q.LeadInPrice > 0 {
		return
	}
	q.NightlyPrice, q.TotalPrice, q.PriceDerived = CompleteRoomPrices(q.NightlyPrice, q.TotalPrice, q.PriceBasis, q.PriceDerived, checkIn, checkOut)
}
