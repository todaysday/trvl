package travelmcp

import "github.com/MikkoParkkola/trvl/internal/models"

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
