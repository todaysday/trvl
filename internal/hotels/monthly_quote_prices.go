package hotels

import "github.com/MikkoParkkola/trvl/internal/models"

// A monthly comparison has a different, explicitly proposed lease end. Source
// quotes for that exact period must survive the common mismatch guard so the
// monthly_option can be attached after headline selection. Nightly or mixed
// rows, unknown alternate dates and the party guard keep their usual rules.
func prepareSearchHotelStayPrices(rows []models.HotelResult, opts HotelSearchOptions) {
	monthlyEnd := ""
	if allowsMonthly(opts) {
		monthlyEnd = MonthlyComparisonCheckOut(opts.CheckIn, opts.CheckOut)
	}
	for i := range rows {
		end := opts.CheckOut
		if monthlyEnd != "" && monthlyOnly(rows[i]) {
			end = monthlyEnd
		}
		models.PrepareHotelStayPrices(rows[i:i+1], opts.CheckIn, end, hotelAdults(opts), opts.ChildrenAges, opts.Rooms)
	}
}
