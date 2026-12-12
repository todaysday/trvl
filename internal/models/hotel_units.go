package models

import (
	"math"
	"slices"
	"time"
)

const PriceWarningUnknownHotelUnit = "nightly_price_unavailable"

// NormalizeHotelPrice preserves the quoted amount for its own unit, and
// calculates the other unit only for a positive, dated stay. The result has
// the quote's original currency and party scope. It makes no assumptions
// about the number of rooms, additional fees, or the unit of a lead-in.
func NormalizeHotelPrice(price float64, basis, checkIn, checkOut string) (nightly, total float64) {
	in, errIn := time.Parse(time.DateOnly, checkIn)
	out, errOut := time.Parse(time.DateOnly, checkOut)
	nights := 0
	if errIn == nil && errOut == nil && out.After(in) {
		nights = int(out.Sub(in).Hours() / 24)
	}
	return NormalizeHotelPriceForNights(price, basis, nights)
}

// NormalizeHotelPriceForNights is the equivalent for an already counted stay.
func NormalizeHotelPriceForNights(price float64, basis string, nights int) (nightly, total float64) {
	if price <= 0 || math.IsNaN(price) || math.IsInf(price, 0) {
		return 0, 0
	}
	switch basis {
	case PriceBasisRoomNightly:
		nightly = price
	case PriceBasisRoomTotal, PriceBasisTaxInclusiveTotal:
		total = price
	default:
		return 0, 0
	}
	if nights <= 0 {
		return nightly, total
	}
	if nightly > 0 {
		return nightly, nightly * float64(nights)
	}
	return total / float64(nights), total
}

// PrepareHotelStayPrices binds the requested stay to a batch before headline
// selection. Source dates, room count and quoted amounts remain evidence.
// Missing provider fields never become confirmed occupancy or dates.
func PrepareHotelStayPrices(rows []HotelResult, checkIn, checkOut string, adults int, ages []int, rooms int) {
	for i := range rows {
		for j := range rows[i].RoomTypes {
			rows[i].RoomTypes[j].CompletePriceUnits(checkIn, checkOut)
		}
		for j := range rows[i].Sources {
			s := &rows[i].Sources[j]
			s.hotelQuantity = 1
			if s.PriceScope == "per_room" {
				s.hotelQuantity = max(1, rooms)
			} else if s.PriceScope == "per_person" && len(ages) == 0 {
				s.hotelQuantity = max(1, adults)
			}
			mismatch := (s.CheckIn != "" && s.CheckIn != checkIn) || (s.CheckOut != "" && s.CheckOut != checkOut) ||
				(s.Adults != nil && adults > 0 && *s.Adults != adults) ||
				(s.Rooms != nil && *s.Rooms != max(1, rooms)) ||
				(s.PriceScope == "per_person" && len(ages) > 0)
			if s.ChildrenAges != nil {
				got, want := slices.Clone(s.ChildrenAges), slices.Clone(ages)
				slices.Sort(got)
				slices.Sort(want)
				mismatch = mismatch || !slices.Equal(got, want)
			}
			if mismatch {
				no := false
				s.MatchesRequest = &no
				s.Warnings = appendUniqueString(s.Warnings, "dates_or_party_mismatch")
			}
			s.completeHotelPrice(checkIn, checkOut)
			if s.Price > 0 && s.NightlyPrice == 0 && s.PriceBasis != PriceBasisMonthly {
				s.Warnings = appendUniqueString(s.Warnings, PriceWarningUnknownHotelUnit)
			}
		}
	}
}

// completeHotelPrice only fills a missing side of a known unit. An explicit
// total may include charges omitted from the nightly rate and must survive.
func (s *PriceSource) completeHotelPrice(in, out string) {
	if s.PriceBasis == PriceBasisMonthly || s.Price <= 0 {
		return
	}
	if s.CheckIn != "" || s.CheckOut != "" {
		in, out = s.CheckIn, s.CheckOut
	}
	if !sourceMatchesRequestedStay(*s) && (s.CheckIn == "" || s.CheckOut == "") {
		in, out = "", ""
	}
	if s.NightlyPrice == 0 && s.TotalPrice == 0 {
		// Google HTML headlines and non-monthly Flatio listings quote a
		// night. The Google RPC explicitly flags an unknown display unit.
		implicitNight := (s.Provider == "google_hotels" || s.Provider == "flatio") && !slices.Contains(s.Warnings, PriceWarningUnknownHotelUnit)
		if (s.PriceBasis == "" || s.PriceBasis == PriceBasisLeadIn) && implicitNight {
			s.NightlyPrice = s.Price
		} else {
			s.NightlyPrice, s.TotalPrice = NormalizeHotelPrice(s.Price, s.PriceBasis, "", "")
		}
	}
	switch {
	case s.NightlyPrice > 0 && s.TotalPrice == 0:
		_, s.TotalPrice = NormalizeHotelPrice(s.NightlyPrice, PriceBasisRoomNightly, in, out)
		if s.TotalPrice > 0 {
			s.PriceDerived = "total_price"
		}
	case s.TotalPrice > 0 && s.NightlyPrice == 0:
		s.NightlyPrice, _ = NormalizeHotelPrice(s.TotalPrice, PriceBasisRoomTotal, in, out)
		if s.NightlyPrice > 0 {
			s.PriceDerived = "nightly_price"
		}
	}
}

func hotelQuotePrice(s PriceSource) float64 {
	quantity := float64(max(1, s.hotelQuantity))
	if s.NightlyPrice > 0 {
		return s.NightlyPrice * quantity
	}
	return s.Price * quantity
}

func hotelQuoteBasisRank(s PriceSource) int {
	if s.hotelQuantity > 0 && s.NightlyPrice <= 0 && s.PriceBasis != PriceBasisMonthly {
		return 0
	}
	if s.NightlyPrice > 0 && s.TotalPrice > 0 && s.PriceBasis == PriceBasisRoomTotal {
		return priceBasisRank(PriceBasisRoomNightly)
	}
	return priceBasisRank(s.PriceBasis)
}
