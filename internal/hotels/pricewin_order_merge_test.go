package hotels

import (
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestPriceWinInversionSortedAfterMerge(t *testing.T) {
	rows := models.MergeHotelResults([]models.HotelResult{
		{HotelID: "one", Name: "First", Price: 600, TotalPrice: 600, Currency: "USD"},
		{HotelID: "two", Name: "Second", Price: 580, TotalPrice: 580, Currency: "USD"},
	})
	sortHotelSearch(rows, HotelSearchOptions{Sort: "total_price", Currency: "USD", CheckIn: "2027-03-01", CheckOut: "2027-03-02"})
	if len(rows) != 2 || rows[0].Name != "Second" {
		t.Fatalf("merged order: %+v", rows)
	}
}
