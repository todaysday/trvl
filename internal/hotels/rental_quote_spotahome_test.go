package hotels

import "testing"

func TestSpotahomeQuoteSeparatesCalculatedDepositAndReconcilesPayments(t *testing.T) {
	opts := RentalDetailOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Adults: 2, Rooms: 1}
	for _, tc := range []struct {
		name, depositType, city string
		deposit                 float64
		known                   bool
	}{
		{"dated percentage is calculated money", "percentage", "lisbon", 2000, true},
		{"dated fixed amount", "fixed", "lisbon", 500, true},
		{"explicit no deposit", "noSecurityDeposit", "lisbon", 0, true},
		{"undefined value", "notDefined", "lisbon", 10000, false},
		{"unknown unit", "months", "lisbon", 2, false},
		{"Paris legal rule", "percentage", "paris", 2000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facts := map[string]any{"lease_terms": map[string]any{"cityId": tc.city}}
			rentalRequestedStay(facts, opts, opts.CheckOut)
			quote := rentalTestJSON(t, `{"checkIn":"2027-03-01","checkOut":"2027-04-01","startContractDate":"2027-03-01","endContractDate":"2027-04-01","currencyCode":"EUR","totalContractValue":2067,"monthlyPrice":2000,"tenantFeeGross":651,"adminFee":100,"securityDeposit":0,"securityDepositType":"noSecurityDeposit","reservationPrice":2651,"tenantPayments":[0,6700]}`)
			quote["securityDeposit"], quote["securityDepositType"] = tc.deposit, tc.depositType
			if err := applySpotahomeQuote(facts, quote, opts); err != nil {
				t.Fatal(err)
			}
			stay, deposit := rentalMap(facts["stay_quote"]), rentalMap(facts["security_deposit"])
			if stay["upfront_payment"] != 2651.0 || stay["move_in_payment"] != nil {
				t.Fatalf("wrong reservation amount or invented move-in payment: %+v", stay)
			}
			if stay["total_price"] != 2818.0 || stay["deposits_included"] != false || deposit["raw_value"] != tc.deposit || deposit["refundable"] != nil {
				t.Fatalf("deposit altered comparable cost or refundability: %+v", facts)
			}
			if tc.known {
				if deposit["amount"] != tc.deposit || deposit["currency"] != "EUR" || deposit["basis"] == nil {
					t.Fatalf("lost calculated deposit: %+v", deposit)
				}
			} else if deposit["amount"] != nil || deposit["currency"] != nil {
				t.Fatalf("invented money unit for unknown deposit: %+v", deposit)
			}
			quote["tenantPayments"] = []any{float64(0), float64(67)}
			if err := applySpotahomeQuote(map[string]any{}, quote, opts); err == nil {
				t.Fatal("accepted a payment schedule with incorrect minor currency units")
			}
		})
	}
}
