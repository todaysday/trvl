package travelmcp

import (
	"strings"
	"testing"
)

func TestCombinedSearchDetailReference(t *testing.T) {
	target := "https://www.hotelscombined.com/hotels/Bangkok,Thailand-c26166/2027-02-10/2027-02-12/2adults?sort=rank_a"
	valid := combinedOffer{URL: "https://www.hotelscombined.com/book/hotel?code=session.opaque.6451.8966739.dates"}
	want := "https://www.hotelscombined.com/hotels/Centara-Life-Hotel-Bangkok-Phra-Nakhon,Bangkok,Thailand-p26166-h8966739-details/2027-02-10/2027-02-12/2adults"
	if got := combinedSearchDetailReference("Centara Life Hotel Bangkok Phra Nakhon", []combinedOffer{valid}, target); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	conflicting := combinedOffer{URL: "https://www.hotelscombined.com/book/hotel?code=session.opaque.6451.123.dates"}
	if got := combinedSearchDetailReference("Hotel", []combinedOffer{valid, conflicting}, target); got != "" {
		t.Fatalf("conflicting property IDs accepted: %s", got)
	}
	if got := combinedSearchDetailReference("Hotel", []combinedOffer{valid}, "https://example.com/hotels/Bangkok-p18056/2027-02-10/2027-02-12/2adults"); got != "" {
		t.Fatalf("foreign search URL accepted: %s", got)
	}
}

func TestCombinedSearchRecoversMissingDetailReference(t *testing.T) {
	doc := `<span class="currency-code">USD</span><div class="resultInner"><a class="big-name">Centara Life Hotel Bangkok Phra Nakhon</a><a href="/book/hotel?code=session.opaque.6451.8966739.dates"><span class="Ptt7-price">$56</span></a><div class="priceSection"><span class="primary-price">$76</span></div></div><div>Prices are based on 1 night, including fees but not including taxes</div>`
	target := "https://www.hotelscombined.com/hotels/Bangkok,Thailand-c26166/2027-02-10/2027-02-12/2adults"
	rows, err := combinedParseHTML(strings.NewReader(doc), target, HotelRequest{CheckIn: "2027-02-10", CheckOut: "2027-02-12", Adults: 2, Rooms: 1})
	if err != nil || len(rows) != 1 || len(rows[0].SourceRefs) != 1 || !strings.Contains(rows[0].SourceRefs[0].URL, "-h8966739-details/") {
		t.Fatalf("missing property reference: %#v (%v)", rows, err)
	}
}
