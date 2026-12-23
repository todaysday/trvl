package hotels

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

func TestHousingAnywherePublicBudgetEveryPage(t *testing.T) {
	calls := 0
	haPublicStub(t, func(r *http.Request) string {
		calls++
		q := r.URL.Query()
		if q.Get("priceMin") != "135750" || q.Get("priceMax") != "165750" || q.Get("currency") != "USD" {
			t.Errorf("query=%v", q)
		}
		return haPublicResponse(calls-1, haFlatExample)
	})
	_, err := SearchHousingAnywhere(t.Context(), "Berlin", HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-01", Sort: "price", Currency: "USD", MinPrice: 45.25, MaxPrice: 55.25, MaxPages: 2})
	if err != nil || calls != 2 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}

func TestHousingAnywhereAlgoliaBudgetEncoding(t *testing.T) {
	lo, hi, ok := nativeBudget(t.Context(), HotelSearchOptions{Currency: "EUR", MinPrice: 45.25, MaxPrice: 55.25}, "EUR", 30)
	if !ok {
		t.Fatal("missing bounds")
	}
	for _, page := range []int{0, 1} {
		q, err := url.ParseQuery(buildAlgoliaParams("Berlin", 20, page, float64(lo), float64(hi)))
		if err != nil || q.Get("numericFilters") != `["priceEUR>=1357","priceEUR<=1658"]` {
			t.Fatalf("params=%v err=%v", q, err)
		}
	}
}

func TestHousingAnywhereAlgoliaBudgetEveryPage(t *testing.T) {
	resetHACreds(t)
	calls := 0
	algolia := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var req algoliaRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		q, err := url.ParseQuery(req.Requests[0].Params)
		if err != nil || q.Get("numericFilters") != `["priceEUR>=1357","priceEUR<=1658"]` || q.Get("page") != strconv.Itoa(calls-1) {
			t.Errorf("query=%v err=%v", q, err)
		}
		fmt.Fprintf(w, `{"results":[{"hits":[{"objectID":"%d","priceEUR":1500,"city":"Berlin","country":"Germany","path":"/listing/%d"}],"nbHits":2,"nbPages":2,"page":%d}]}`, calls, calls, calls-1)
	}))
	defer algolia.Close()
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, haHarvestPage("Y8L112MIBF", haTestAPIKey)) }))
	defer page.Close()
	oldPage, oldHost, oldEnabled := haSearchPageURL, haAlgoliaHostTmpl, housinganywhereEnabled
	t.Cleanup(func() { haSearchPageURL, haAlgoliaHostTmpl, housinganywhereEnabled = oldPage, oldHost, oldEnabled })
	haSearchPageURL, haAlgoliaHostTmpl, housinganywhereEnabled = page.URL, algolia.URL+"%.0s", true
	_, err := SearchHousingAnywhere(t.Context(), "Berlin, Germany", HotelSearchOptions{Currency: "EUR", MinPrice: 45.25, MaxPrice: 55.25, MaxPages: 2})
	if err != nil || calls != 2 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
