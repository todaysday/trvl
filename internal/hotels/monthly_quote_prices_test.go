package hotels

import (
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestMonthlyQuoteDateGuardKeepsOnlyProposedLease(t *testing.T) {
	wrongAdults := 3
	for _, tc := range []struct {
		name, basis, out string
		adults           *int
		term             StayTerm
		mismatch         bool
	}{
		{"proposed monthly lease", models.PriceBasisMonthly, "2027-04-01", nil, StayAuto, false},
		{"other monthly dates", models.PriceBasisMonthly, "2027-04-02", nil, StayAuto, true},
		{"wrong party", models.PriceBasisMonthly, "2027-04-01", &wrongAdults, StayAuto, true},
		{"nightly quote cannot borrow extension", models.PriceBasisRoomTotal, "2027-04-01", nil, StayAuto, true},
		{"exact nightly dates", models.PriceBasisRoomTotal, "2027-03-23", nil, StayAuto, false},
		{"extension not enabled", models.PriceBasisMonthly, "2027-04-01", nil, StayNightly, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := []models.HotelResult{{PriceBasis: tc.basis, Sources: []models.PriceSource{{
				Provider: "anyplace", Price: 1000, Currency: "USD", PriceBasis: tc.basis,
				CheckIn: "2027-03-01", CheckOut: tc.out, Adults: tc.adults,
			}}}}
			prepareSearchHotelStayPrices(rows, HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-03-23", Guests: 2, Rooms: 1, StayTerm: tc.term})
			s := rows[0].Sources[0]
			mismatch := s.MatchesRequest != nil && !*s.MatchesRequest
			if mismatch != tc.mismatch || s.CheckOut != tc.out || s.Adults != tc.adults {
				t.Fatalf("lost scope/evidence or weakened request guard: %+v", s)
			}
		})
	}
}

func TestMixedHotelSourcesKeepOriginalStay(t *testing.T) {
	rows := []models.HotelResult{{Sources: []models.PriceSource{
		{Provider: "booking", Price: 2000, Currency: "USD", PriceBasis: models.PriceBasisRoomTotal, CheckIn: "2027-03-01", CheckOut: "2027-03-23"},
		{Provider: "anyplace", Price: 1000, Currency: "USD", PriceBasis: models.PriceBasisMonthly, CheckIn: "2027-03-01", CheckOut: "2027-04-01"},
	}}}
	prepareSearchHotelStayPrices(rows, HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-03-23", Guests: 2, Rooms: 1, StayTerm: StayAuto})
	if rows[0].Sources[0].MatchesRequest != nil || rows[0].Sources[1].MatchesRequest == nil || *rows[0].Sources[1].MatchesRequest {
		t.Fatalf("mixed row borrowed a monthly lease: %+v", rows[0].Sources)
	}
}
