package hotels

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestTrivagoDealsPreservePublishedTotalsAndTerms(t *testing.T) {
	// Sala Arun, 9–12 February 2027. The two sellers each showed $117
	// nightly and $350 for the stay. Links are replaced with test URLs.
	raw := json.RawMessage(`{"accommodations":[{
		"accommodation_name":"Sala Arun","accommodation_id":"100-2257106",
		"arrival":"2027-02-09","departure":"2027-02-12","main_image":"https://example.org/room.jpg",
		"deals":[
			{"advertiser":"Booking.com","price_per_night":"$117","price_per_stay":"$350","currency":"USD",
			"deal_url":"https://example.org/booking","price_attributes":[
				{"id":"breakfastIncluded","name":"Breakfast included"},
				{"id":"nonRefundable","name":"Non-refundable"}]},
			{"advertiser":"Agoda","price_per_night":"$117","price_per_stay":"$350","currency":"USD",
			"deal_url":"https://example.org/agoda","price_attributes":[
				{"id":"breakfastIncluded","name":"Breakfast included"},
				{"id":"nonRefundable","name":"Non-refundable"}]}
		]
	}]}`)
	tools := readTrivagoFixture(t, "trivago_tools_list.json")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request trivagoRPCRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			http.Error(w, "bad JSON", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch request.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "deals")
			_, _ = fmt.Fprint(w, `{"jsonrpc":"2.0","id":1,"result":{}}`)
		case "tools/list":
			_, _ = w.Write(tools)
		case "tools/call":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":1,"result":{"structuredContent":%s}}`, raw)
		default:
			http.Error(w, "unexpected method", http.StatusBadRequest)
		}
	}))
	defer server.Close()
	client, enabled := trivagoHTTPClient, trivagoEnabled
	defer func() { trivagoHTTPClient, trivagoEnabled = client, enabled }()
	trivagoHTTPClient = &http.Client{Transport: &rewriteTransport{target: server.URL}}
	trivagoEnabled = true
	rows, err := SearchTrivago(context.Background(), "Sala Arun", HotelSearchOptions{CheckIn: "2027-02-09", CheckOut: "2027-02-12", Guests: 2, Rooms: 1, Currency: "USD"})
	if err != nil || len(rows) != 1 || len(rows[0].Sources) != 2 {
		t.Fatalf("expected two seller quotes, got %+v, %v", rows, err)
	}
	for _, q := range rows[0].Sources {
		if q.RequestedCheckIn != q.CheckIn || q.RequestedCheckOut != q.CheckOut || q.Adults == nil || *q.Adults != 2 || q.Rooms == nil || *q.Rooms != 1 || q.NightlyPrice != 117 || q.TotalPrice != 350 {
			t.Fatalf("lost request or changed published prices during SearchTrivago: %+v", q)
		}
	}
	rows = models.MergeHotelResults(rows)
	models.PrepareHotelStayPrices(rows, "2027-02-09", "2027-02-12", 2, nil, 1)
	models.FinalizeHotelResultPriceTrust(&rows[0], "USD", time.Now(), nil)
	h := rows[0]
	if h.NightlyPrice != 117 || h.TotalPrice != 350 || h.PriceDerived != "" || h.ImageURL != "https://example.org/room.jpg" || h.BookingURL != "https://example.org/booking" {
		t.Fatalf("published prices or property links lost: %+v", h)
	}
	for i, seller := range []string{"Booking.com", "Agoda"} {
		q := h.Sources[i]
		if q.Provider != "trivago" || q.Seller != seller || q.Currency != "USD" || q.NightlyPrice != 117 || q.TotalPrice != 350 || q.PriceDerived != "" || q.CheckIn != "2027-02-09" || q.CheckOut != "2027-02-12" || q.BookingURL != []string{"https://example.org/booking", "https://example.org/agoda"}[i] {
			t.Fatalf("seller or unit mismatch: %+v", q)
		}
		if q.Board != "breakfast_included" || q.Refundable == nil || *q.Refundable || q.CancellationPolicy != "Non-refundable" || q.TaxesFeesIncluded != nil {
			t.Fatalf("missing or invented terms: %+v", q)
		}
	}
}

func TestTrivagoDealsRankWithinCurrencyAndKeepSellerTermsSeparate(t *testing.T) {
	raw := json.RawMessage(`{"accommodations":[{
		"accommodation_name":"Mixed rates","arrival":"2027-02-09","departure":"2027-02-12",
		"price_per_night":"$36","price_per_stay":"$107","currency":"USD",
		"deals":[
			{"advertiser":"Foreign seller","price_per_stay":"€45","currency":"EUR"},
			{"advertiser":"First seller","price_per_night":"$36","price_per_stay":"$109","currency":"USD","deal_url":"https://example.org/first",
			 "price_attributes":[{"id":"roomOnly","name":"Breakfast not included"},{"id":"payAtProperty","name":"No prepayment needed"}]},
			{"advertiser":"Best seller","price_per_night":"$36","price_per_stay":"$107","currency":"USD","deal_url":"https://example.org/best",
			 "price_attributes":[{"id":"freeCancellation","name":"Free cancellation"}]},
			{"advertiser":"Nightly","price_per_night":"$48","currency":"USD","deal_url":"javascript:bad"},
			{"advertiser":"Malformed","price_per_night":{}}
		]
	}]}`)
	rows, err := parseTrivagoAccommodations(raw, "USD")
	if err != nil || len(rows) != 1 || len(rows[0].Sources) != 4 {
		t.Fatalf("expected four valid deals without a duplicate summary: %+v, %v", rows, err)
	}
	h := rows[0]
	if h.Currency != "USD" || h.TotalPrice != 107 || h.NightlyPrice != 36 || h.BookingURL != "https://example.org/best" {
		t.Fatalf("wrong headline or rounded stay total: %+v", h)
	}
	bySeller := map[string]models.PriceSource{}
	for _, q := range h.Sources {
		bySeller[q.Seller] = q
	}
	if q := bySeller["First seller"]; q.Refundable != nil || q.Board != "room_only" || !slices.Contains(q.Amenities, "No prepayment needed") {
		t.Errorf("first seller's terms changed: %+v", q)
	}
	if q := bySeller["Best seller"]; q.Refundable == nil || !*q.Refundable || q.CancellationPolicy != "Free cancellation" || q.Board != "" {
		t.Errorf("cancellation or meal plan mixed between sellers: %+v", q)
	}
	if q := bySeller["Foreign seller"]; q.Currency != "EUR" || q.TotalPrice != 45 || q.NightlyPrice != 15 || q.PriceDerived != "nightly_price" {
		t.Errorf("foreign seller total relabeled or lost: %+v", q)
	}
	if q := bySeller["Nightly"]; q.BookingURL != "" || q.TotalPrice != 144 || q.PriceDerived != "total_price" {
		t.Errorf("nightly price or invalid URL mishandled: %+v", q)
	}
}
