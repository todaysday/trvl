package travelmcp

import (
	"net/url"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/sources"
)

func TestCombinedMonetaryAliasesAndDirectionBeforePagination(t *testing.T) {
	for _, key := range []string{"price", "cheapest", "nightly_price", "total_price"} {
		for _, direction := range []string{"asc", "desc"} {
			got, err := combinedSearchOptions("https://www.hotelscombined.com/hotels/example", HotelRequest{Sort: key, SortOrder: direction})
			if err != nil {
				t.Fatal(err)
			}
			u, _ := url.Parse(got)
			want := "price_a"
			if direction == "desc" {
				want = "price_b"
			}
			if u.Query().Get("sort") != want {
				t.Errorf("%s/%s did not select the native direction: %s", key, direction, got)
			}
		}
	}
}

func TestCombinedUnsupportedDirectionRemovesStaleSourceOrder(t *testing.T) {
	for _, req := range []HotelRequest{{Sort: "rating", SortOrder: "asc"}, {Sort: "stars", SortOrder: "asc"}, {Sort: "distance", SortOrder: "desc"}} {
		got, err := combinedSearchOptions("https://www.hotelscombined.com/hotels/example?sort=userrating_b", req)
		if err != nil {
			t.Fatal(err)
		}
		u, _ := url.Parse(got)
		if u.Query().Has("sort") {
			t.Errorf("unsupported direction reused an opposite order: %+v => %s", req, got)
		}
		if meta := sources.HotelOrderingFor("hotelscombined", req.Sort, req.SortOrder); meta.Scope != sources.OrderingFetchedResults {
			t.Errorf("metadata overstated native order: %+v", meta)
		}
	}
}
