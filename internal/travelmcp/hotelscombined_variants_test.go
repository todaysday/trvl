package travelmcp

import (
	"net/url"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestCombinedCardEvidenceAndIdentity(t *testing.T) {
	target := "https://www.hotelscombined.com/hotels/City-c1/2027-03-01/2027-03-03/2adults"
	req := HotelRequest{Amenities: []string{"Wi-Fi", "wifi", "washing_machine", "free parking"}, CheckIn: "2027-03-01", CheckOut: "2027-03-03", Adults: 2, Rooms: 1, Limit: 10}
	query, err := combinedSearchOptions(target, req)
	if err != nil {
		t.Fatal(err)
	}
	decoded, _ := url.QueryUnescape(query)
	if strings.Count(decoded, "wifi") != 1 || !strings.Contains(decoded, "freeparking") || strings.Contains(decoded, "washing") {
		t.Fatalf("unexpected provider filters: %s", decoded)
	}
	row := combinedRendered{Name: "Grand", Price: "$115", Seller: "Agoda", DetailURL: "https://www.hotelscombined.com/hotels/Grand,City-p1-h321-details/2027-03-01/2027-03-03/2adults"}
	other := row
	other.DetailURL = strings.Replace(row.DetailURL, "-h321-", "-h322-", 1)
	rows := combinedParseRendered([]combinedRendered{row, other, row}, target, req)
	if len(rows) != 3 || len(rows[0].Amenities) != 0 || len(rows[0].UnverifiedAmenities) == 0 || rows[0].SourceRefs[0].ID != "321" || rows[0].SourceRefs[0].Namespace != combinedHotelNamespace {
		t.Fatalf("wrong identity or filter copied as evidence: %+v", rows)
	}
	if got := models.MergeHotelResults(rows); len(got) != 2 || len(got[0].Sources) != 1 {
		t.Fatalf("same name combined distinct HC properties or duplicated rates: %+v", got)
	}
}
