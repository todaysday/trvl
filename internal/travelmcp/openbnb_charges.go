package travelmcp

import (
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// A dated BookIt quote covers a single listing for the requested party.
// Older adapters omit zero counts and the optional night count fields.
func openBNBStayMatches(booking map[string]any, req HotelRequest) bool {
	in, inErr := time.Parse(time.DateOnly, req.CheckIn)
	out, outErr := time.Parse(time.DateOnly, req.CheckOut)
	if req.Adults < 1 || req.Rooms > 1 || inErr != nil || outErr != nil || !out.After(in) {
		return false
	}
	guests := object(booking["guests"])
	for key, count := range map[string]int{"adults": req.Adults, "children": len(req.ChildrenAges), "infants": req.Infants, "pets": req.Pets} {
		raw, present := guests[key]
		if !present && count == 0 {
			continue
		}
		if n := optionalInt(raw); n == nil || *n != count {
			return false
		}
	}
	nights := int(out.Sub(in) / (24 * time.Hour))
	for _, raw := range []any{booking["selectedNights"], object(booking["pricing"])["nights"]} {
		if raw != nil {
			if n := optionalInt(raw); n == nil || *n != nights {
				return false
			}
		}
	}
	return true
}

// Accept only explicit inclusion flags. Itemization alone, a matching
// nightly subtotal and the absence of a tax line cannot establish inclusion.
func openBNBCharges(pricing map[string]any) (models.StayChargeStatus, *bool) {
	status := func(subject string) (string, string) {
		evidence := text(pricing, subject+"Evidence")
		if evidence == "conflict" {
			return "unknown", evidence
		}
		value := boolean(pricing[subject+"Included"])
		if value == nil {
			return "unknown", ""
		}
		if evidence != "price_label" && !(subject == "fees" && evidence == "fee_inclusive_notice" && *value) {
			evidence = "provider_flag"
		}
		if *value {
			return "included", evidence
		}
		return "excluded", evidence
	}
	var s models.StayChargeStatus
	s.Taxes, s.TaxesEvidence = status("taxes")
	s.Fees, s.FeesEvidence = status("fees")
	switch text(pricing, "stayTotalSource") {
	case "breakdown", "display":
		s.TotalSource = text(pricing, "stayTotalSource")
	}
	s.Approximate = s.TotalSource == "display" || pricing["stayTotalIsApproximate"] == true || pricing["isApproximate"] == true
	if s.Taxes == "unknown" || s.Fees == "unknown" {
		return s, nil
	}
	return s, ptr(s.Taxes == "included" && s.Fees == "included")
}
