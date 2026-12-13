package models

// StayChargeStatus keeps taxes independent of fees. A source can confirm
// one and leave the other unsettled. No price components are added here.
type StayChargeStatus struct {
	Taxes         string `json:"taxes"`
	Fees          string `json:"fees"`
	TaxesEvidence string `json:"taxes_evidence,omitempty"`
	FeesEvidence  string `json:"fees_evidence,omitempty"`
	TotalSource   string `json:"total_source,omitempty"`
	Approximate   bool   `json:"approximate,omitempty"`
}

// AllIncluded supplements the existing combined flag on richer quotes.
// A zero value keeps legacy providers on the combined flag alone.
func (s StayChargeStatus) AllIncluded() bool {
	return s == (StayChargeStatus{}) || (!s.Approximate && s.Taxes == "included" && s.Fees == "included")
}

func (s StayChargeStatus) addWarnings(w []string) []string {
	switch s.Taxes {
	case "included":
	case "excluded":
		w = appendUniqueString(w, "taxes_excluded")
	default:
		w = appendUniqueString(w, AccommodationWarningTaxStatusUnknown)
	}
	switch s.Fees {
	case "included":
	case "excluded":
		w = appendUniqueString(w, "fees_excluded")
	default:
		w = appendUniqueString(w, "fee_status_unknown")
	}
	if s.TaxesEvidence == "conflict" || s.FeesEvidence == "conflict" {
		w = appendUniqueString(w, "charge_evidence_conflict")
	}
	if s.Approximate {
		w = appendUniqueString(w, "approximate_stay_total")
	}
	return w
}
