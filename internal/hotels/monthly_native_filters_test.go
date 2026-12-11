package hotels

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"golang.org/x/time/rate"
)

func TestHousingAnywhereNativeFiltersBeforePaging(t *testing.T) {
	calls := 0
	haPublicStub(t, func(r *http.Request) string {
		calls++
		q := r.URL.Query()
		if q.Get("categories") != "apartment-for-rent,studio-for-rent" || q.Get("bedroomCount") != "2,3,4+" ||
			q.Get("amenities") != "washing_machine" || q.Get("facilities") != "private_bathroom" || q.Get("sorting") != "highToLow" {
			t.Errorf("wrong source controls: %v", q)
		}
		filters := map[string]any{"startDate": "2027-03-01", "endDate": "2027-04-01", "flexDays": 0, "sorting": "highToLow"}
		for _, key := range []string{"categories", "bedroomCount", "amenities", "facilities"} {
			filters[key] = strings.Split(q.Get(key), ",")
		}
		apartment := strings.Replace(haSeasonalExample, `"propertyType":"APARTMENT"`, `"propertyType":"APARTMENT","facility_bedroom_count":"2","facility_student_housing":"yes"`, 1)
		state := map[string]any{"loaderData": map[string]any{"0-23": map[string]any{
			"cityInfo": map[string]string{"city": "Berlin", "country": "Germany"}, "filters": filters,
			"pageInfo": map[string]int{"offset": 0, "total": 2, "pages": 1},
			"listings": json.RawMessage("[" + haFlatExample + "," + apartment + "]"),
		}}}
		raw, _ := json.Marshal(state)
		quoted, _ := json.Marshal(string(raw))
		return `<script>window.__staticRouterHydrationData = JSON.parse(` + string(quoted) + `);</script>`
	})
	rows, err := SearchHousingAnywhere(context.Background(), "Berlin", HotelSearchOptions{
		CheckIn: "2027-03-01", CheckOut: "2027-04-01", RoomType: "entire_home", Guests: 2, MinBedrooms: 2,
		Amenities: []string{"washing machine", "private bathroom", "unknown"}, Sort: "total_price", SortOrder: "desc", MaxPages: 3,
	})
	if err != nil || len(rows) != 1 || rows[0].HotelID != "ut200" || calls != 1 {
		t.Fatalf("rows=%v calls=%d err=%v", rows, calls, err)
	}
	var facts map[string]any
	_ = json.Unmarshal(rows[0].SourceDetails[0].Details, &facts)
	if facts["bedrooms"] != float64(2) || facts["capacity"] != float64(3) || facts["student_housing"] != true || facts["only_students_allowed"] != nil || len(rows[0].Amenities) != 0 {
		t.Fatalf("source facts or filter evidence was guessed: %v", facts)
	}
}

func TestHousingAnywhereRejectsIgnoredNativeFilters(t *testing.T) {
	haPublicStub(t, func(*http.Request) string { return haPublicResponse(0, haSeasonalExample) })
	rows, err := SearchHousingAnywhere(context.Background(), "Berlin", HotelSearchOptions{
		CheckIn: "2027-03-01", CheckOut: "2027-04-01", Sort: "price", RoomType: "entire_home", Amenities: []string{"washer"},
	})
	if err == nil || len(rows) != 0 {
		t.Fatalf("ignored source filter treated as applied: %v %v", rows, err)
	}
}

func TestUniplacesAscendingRatingDoesNotSendDescendingSourceOrder(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Query().Has("order") {
			t.Errorf("ascending rating sent a descending source order: %v", r.URL)
		}
		_, _ = fmt.Fprint(w, `<script id="__NEXT_DATA__">{"query":{"city":["lisbon"]},"props":{"pageProps":{"offers":{
		 "meta":{"total_found":50,"total_page_number":2},"data":[
		 {"id":"higher","attributes":{"accommodation_offer":{"reviews_average":4.8,"max_guests":2,"price":{"amount":90000,"currency_code":"EUR"}},"property":{"rent_by":"property"}}},
		 {"id":"lower","attributes":{"accommodation_offer":{"reviews_average":3.1,"max_guests":2,"price":{"amount":90000,"currency_code":"EUR"}},"property":{"rent_by":"property"}}}
		 ]}}}}</script>`)
	}))
	t.Cleanup(srv.Close)
	enabled, base, limiter := uniplacesEnabled, uniplacesBaseURL, uniplacesLimiter
	uniplacesEnabled, uniplacesBaseURL, uniplacesLimiter = true, srv.URL, rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(func() { uniplacesEnabled, uniplacesBaseURL, uniplacesLimiter = enabled, base, limiter })
	coverage := &hotelPageCoverage{}
	rows, err := SearchUniplaces(context.Background(), "Lisbon", HotelSearchOptions{
		Sort: "rating", SortOrder: "asc", MaxPages: 1, pageCoverage: coverage,
	})
	if err != nil || len(rows) != 2 || rows[0].HotelID != "lower" || calls != 1 || coverage.reason != "page_limit" {
		t.Fatalf("rows=%v calls=%d coverage=%q err=%v", rows, calls, coverage.reason, err)
	}
}

func TestUniplacesDatesFiltersAndSourcePages(t *testing.T) {
	for _, repeated := range []bool{false, true} {
		t.Run(fmt.Sprintf("repeated=%v", repeated), func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				q := r.URL.Query()
				if r.URL.Path != "/accommodation/lisbon/f/entire-house;washing-machine" || q.Get("guests") != "2" ||
					q.Get("move-in") != "2027-03-01" || q.Get("move-out") != "2027-04-01" || q.Get("order") != "price_asc" ||
					q.Get("move-in-flex-days") != "0" || q.Get("move-out-flex-days") != "0" {
					t.Errorf("wrong source search: %v", r.URL)
				}
				if calls == 2 && q.Get("page") != "2" {
					t.Errorf("did not advance page: %v", q)
				}
				query := map[string]any{"city": []string{"lisbon", "f", "entire-house;washing-machine"}}
				for _, key := range []string{"move-in", "move-out", "order", "guests", "page"} {
					if value := q.Get(key); value != "" {
						query[key] = value
					}
				}
				id, capacity := "1", 1
				if calls > 1 && !repeated {
					id, capacity = "2", 2
				}
				rows := fmt.Sprintf(`[{"id":%q,"attributes":{"matched_dates":{"move_in":"2027-03-01","move_out":"2027-04-01","is_exact":true},
				 "accommodation_offer":{"max_guests":%d,"has_variable_price":true,"contract_type":"monthly","price":{"amount":47000,"currency_code":"EUR"}},
				 "property":{"type":"apartment","rent_by":"property"}}}]`, id, capacity)
				data := map[string]any{"query": query, "props": map[string]any{"pageProps": map[string]any{"offers": map[string]any{
					"meta": map[string]int{"total_found": 2, "total_page_number": 2}, "data": json.RawMessage(rows),
				}}}}
				body, _ := json.Marshal(data)
				fmt.Fprintf(w, `<script id="__NEXT_DATA__">%s</script>`, body)
			}))
			t.Cleanup(srv.Close)
			enabled, base, limiter := uniplacesEnabled, uniplacesBaseURL, uniplacesLimiter
			uniplacesEnabled, uniplacesBaseURL, uniplacesLimiter = true, srv.URL, rate.NewLimiter(rate.Inf, 1)
			t.Cleanup(func() { uniplacesEnabled, uniplacesBaseURL, uniplacesLimiter = enabled, base, limiter })
			coverage := &hotelPageCoverage{}
			rows, err := SearchUniplaces(context.Background(), "Lisbon", HotelSearchOptions{
				CheckIn: "2027-03-01", CheckOut: "2027-03-23", StayTerm: StayAuto, Guests: 2, RoomType: "entire_home",
				Amenities: []string{"washer"}, Sort: "total_price", MaxPages: 3, pageCoverage: coverage,
			})
			if err != nil || calls != 2 {
				t.Fatalf("rows=%v calls=%d err=%v", rows, calls, err)
			}
			if repeated {
				if len(rows) != 0 || coverage.reason != "repeated_page" {
					t.Fatalf("lost repeat metadata: %v %s", rows, coverage.reason)
				}
			} else if len(rows) != 1 || rows[0].HotelID != "2" || rows[0].Price != 470 || rows[0].Currency != "EUR" || coverage.reason != "" || !slices.Contains(rows[0].PriceWarnings, "first_month_rent") {
				t.Fatalf("did not scan beyond filtered first page or changed units: %v %s", rows, coverage.reason)
			}
		})
	}
}

func TestWunderflatsPagesFilterPublishedRoomFacts(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		if page != calls {
			t.Errorf("wrong zero-based page: %s", r.URL)
		}
		calls++
		id, room, price := "one", "LIVING_DINING_ROOM", 90000
		if page == 1 {
			id, room, price = "two", "BEDROOM", 80000
		}
		fmt.Fprintf(w, `<script id="data-hydrant">{"pageData":{"listingResults":{"page":%d,"total":2,"itemsPerPage":1,"items":[
		 {"_id":%q,"price":%d,"currency":"EUR","accommodates":2,"beds":1,"rooms":5,"availableFrom":"2027-02-01T00:00:00Z",
		 "roomsInformation":[{"roomType":%q}],"restrictions":{"onlyStudentsAllowed":true}}
		 ]}}}</script>`, page, id, price, room)
	}))
	t.Cleanup(srv.Close)
	enabled, base, limiter := wunderflatsEnabled, wunderflatsBaseURL, wunderflatsLimiter
	wunderflatsEnabled, wunderflatsBaseURL, wunderflatsLimiter = true, srv.URL, rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(func() { wunderflatsEnabled, wunderflatsBaseURL, wunderflatsLimiter = enabled, base, limiter })
	coverage := &hotelPageCoverage{}
	rows, err := SearchWunderflats(context.Background(), "Berlin", HotelSearchOptions{
		CheckIn: "2027-03-01", CheckOut: "2027-04-01", Guests: 2, MinBedrooms: 1, MaxPages: 3, Sort: "price", pageCoverage: coverage,
	})
	if err != nil || calls != 2 || len(rows) != 1 || rows[0].HotelID != "two" || coverage.reason != "" {
		t.Fatalf("rows=%v calls=%d coverage=%q err=%v", rows, calls, coverage.reason, err)
	}
	var facts map[string]any
	_ = json.Unmarshal(rows[0].SourceDetails[0].Details, &facts)
	if facts["bedrooms"] != float64(1) || facts["only_students_allowed"] != true || facts["availability_checked"] != nil {
		t.Fatalf("invented bedroom count or eligibility: %v", facts)
	}
}

func TestBluegroundNativeUSDAndFiltersBeforePage(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path == "/furnished-apartments-athens-greece" {
			fmt.Fprint(w, `<script>window.__INITIAL_STATE__={"configuration":{"initialData":{"location":{"marketCode":"ATH","placeId":"published-city-id","bedrooms":[0,1,2,3,4]}}}};</script>`)
			return
		}
		q := r.URL.Query()
		if r.URL.Path != "/api/sp" || q.Get("placeId") != "published-city-id" || q.Get("marketCode") != "ATH" ||
			q.Get("currency") != "USD" || q.Get("bedrooms") != "2,3,4" || q.Get("apartmentAmenities") != "washerUnit" ||
			q.Get("buildingAmenities") != "pool" || q.Get("offset") != "0" || q.Has("sort") {
			t.Errorf("wrong source controls or invented native sort: %v", r.URL)
		}
		row := strings.Replace(bgAthens314, `"code":"314"`, `"code":"314","bedrooms":2,"bathrooms":1`, 1)
		fmt.Fprint(w, bgCatalogue(0, 1, strings.ReplaceAll(row, "EUR", "USD")))
	}))
	t.Cleanup(srv.Close)
	enabled, base, client, limiter := bluegroundEnabled, bluegroundBaseURL, bluegroundClient, bluegroundLimiter
	bluegroundEnabled, bluegroundBaseURL, bluegroundClient, bluegroundLimiter = true, srv.URL, srv.Client(), rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(func() {
		bluegroundEnabled, bluegroundBaseURL, bluegroundClient, bluegroundLimiter = enabled, base, client, limiter
	})
	rows, err := SearchBlueground(context.Background(), "Athens", HotelSearchOptions{
		CheckIn: "2027-03-01", CheckOut: "2027-04-01", MinBedrooms: 2, Amenities: []string{"washer", "pool"}, Sort: "total_price", MaxPages: 3,
	})
	if err != nil || len(rows) != 1 || calls != 2 || rows[0].Currency != "USD" || rows[0].Sources[0].Currency != "USD" || rows[0].Price != 3960 {
		t.Fatalf("source USD or filter contract failed: calls=%d rows=%v err=%v", calls, rows, err)
	}
}

func TestMonthlyUnknownLayoutAndCapacityStayAbsent(t *testing.T) {
	var apartment bluegroundProperty
	_ = json.Unmarshal([]byte(`{"code":"1"}`), &apartment)
	row := bluegroundBaseResult(apartment)
	var facts map[string]any
	_ = json.Unmarshal(row.SourceDetails[0].Details, &facts)
	if facts["bedrooms"] != nil || facts["bathrooms"] != nil {
		t.Fatalf("missing Blueground layout became a studio: %v", facts)
	}
	_ = json.Unmarshal([]byte(`{"code":"1","bedrooms":0}`), &apartment)
	row = bluegroundBaseResult(apartment)
	_ = json.Unmarshal(row.SourceDetails[0].Details, &facts)
	if facts["bedrooms"] != float64(0) {
		t.Fatalf("published studio was lost: %v", facts)
	}
	if n, known := wunderflatsBedrooms(wunderflatsListing{Rooms: 5}); known || n != 0 {
		t.Fatal("total rooms were interpreted as bedrooms")
	}
	rows := wunderflatsRows(wunderflatsListingResults{Items: []wunderflatsListing{{ID: "x", Price: 100000, Currency: "EUR"}}}, 2)
	facts = nil
	_ = json.Unmarshal(rows[0].SourceDetails[0].Details, &facts)
	if facts["capacity"] != nil || facts["bedrooms"] != nil || !slices.Contains(rows[0].PriceWarnings, "occupancy_unverified") {
		t.Fatalf("missing Wunderflats facts were guessed: %v", facts)
	}
	if rows[0].PriceBasis != models.PriceBasisMonthly {
		t.Fatal("monthly unit changed")
	}
}
