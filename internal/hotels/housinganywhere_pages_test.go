package hotels

import (
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"testing"
)

func TestHousingAnywherePageQuery(t *testing.T) {
	city := `Saint "New" Town`
	params, err := url.ParseQuery(buildAlgoliaParams(city, haHitsPerPage, 1, 0, 0))
	if err != nil {
		t.Fatal(err)
	}
	var facets [][]string
	if err := json.Unmarshal([]byte(params.Get("facetFilters")), &facets); err != nil || len(facets) != 1 || len(facets[0]) != 1 || facets[0][0] != "city:"+city {
		t.Fatalf("malformed city facet: %v (%v)", facets, err)
	}
	if params.Get("page") != "1" || params.Get("numericFilters") != `["priceEUR>0"]` {
		t.Fatalf("exclude unpriced rents before ranking: %v", params)
	}
}

func TestHousingAnywhereCombinesDistinctPages(t *testing.T) {
	raw, err := os.ReadFile("testdata/housinganywhere_algolia_berlin.json")
	if err != nil {
		t.Fatal(err)
	}
	var resp algoliaResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	first := &resp.Results[0]
	for _, tc := range []struct {
		sort      string
		wantFirst float64
	}{{"price", 550}, {"expensive", 950}} {
		coverage := &hotelPageCoverage{}
		opts := HotelSearchOptions{MaxPages: 2, Sort: tc.sort, Currency: "USD", pageCoverage: coverage}
		calls := 0
		got := haCollectPages("Berlin", "Germany", opts, first, func(page int) (*algoliaResult, error) {
			calls++
			if page != 1 {
				t.Fatalf("unexpected request for page %d", page)
			}
			return &algoliaResult{Page: &page, NbPages: 65, NbHits: 1287, Hits: []algoliaHit{
				first.Hits[0],
				{ObjectID: "wrong-country", City: "Berlin", Country: "United States", PriceEUR: 250},
				{ObjectID: "sibling", City: "Potsdam", Country: "DE", PriceEUR: 350},
				{ObjectID: "new", City: "Berlin", Country: "DE", PriceEUR: 550},
			}}, nil
		})
		if calls != 1 || len(got) != 3 || got[0].Price != tc.wantFirst || got[0].Currency != "EUR" || coverage.reason != "page_limit" {
			t.Fatalf("sort=%s calls=%d coverage=%s rows=%+v", tc.sort, calls, coverage.reason, got)
		}
	}
}

func TestHousingAnywhereRejectedFirstPageDoesNotStopSearch(t *testing.T) {
	first := &algoliaResult{NbHits: 3, NbPages: 2, Hits: []algoliaHit{
		{ObjectID: "no-rent", City: "Berlin", Country: "Germany"},
		{ObjectID: "other", City: "Berlin", Country: "United States", PriceEUR: 300},
	}}
	opts := HotelSearchOptions{MaxPages: 3, pageCoverage: &hotelPageCoverage{}}
	got := haCollectPages("Berlin", "Germany", opts, first, func(page int) (*algoliaResult, error) {
		if page != 1 {
			t.Fatalf("requested a non-existent page %d", page)
		}
		return &algoliaResult{Page: &page, NbHits: 3, NbPages: 2, Hits: []algoliaHit{
			{ObjectID: "target", City: "Berlin", Country: "DE", PriceEUR: 550},
		}}, nil
	})
	if len(got) != 1 || got[0].HotelID != "target" || opts.pageCoverage.reason != "" {
		t.Fatalf("rows=%+v coverage=%s", got, opts.pageCoverage.reason)
	}
}

func TestHousingAnywhereOverlapOnFinalPage(t *testing.T) {
	a := algoliaHit{ObjectID: "a", City: "Berlin", Country: "DE", PriceEUR: 900}
	b := algoliaHit{ObjectID: "b", City: "Berlin", Country: "DE", PriceEUR: 800}
	c := algoliaHit{ObjectID: "c", City: "Berlin", Country: "DE", PriceEUR: 700}
	for _, pages := range []int{0, 2} {
		for _, count := range []int{3, 4} {
			first := &algoliaResult{NbHits: count, NbPages: pages, HitsPerPage: 2, Hits: []algoliaHit{a, b}}
			opts := HotelSearchOptions{MaxPages: 3, Sort: "price", pageCoverage: &hotelPageCoverage{}}
			got := haCollectPages("Berlin", "DE", opts, first, func(page int) (*algoliaResult, error) {
				if page != 1 {
					t.Fatalf("unexpected page %d", page)
				}
				return &algoliaResult{NbHits: count, NbPages: pages, HitsPerPage: 2, Hits: []algoliaHit{b, c}}, nil
			})
			if len(got) != 3 || got[0].HotelID != "c" || (opts.pageCoverage.reason != "") != (count > len(got)) {
				t.Errorf("nbPages=%d nbHits=%d distinct=%d reason=%q", pages, count, len(got), opts.pageCoverage.reason)
			}
		}
	}
}

func TestHousingAnywhereStopsAndRetainsPriorResults(t *testing.T) {
	zero := 0
	first := &algoliaResult{NbHits: 11, Hits: []algoliaHit{{ObjectID: "one", City: "Berlin", Country: "DE", PriceEUR: 700}}}
	for _, tc := range []struct {
		name                string
		maxPages, followups int
		response            *algoliaResult
		err                 error
		reason              string
	}{
		{"default", 0, 0, nil, nil, "page_limit"},
		{"one", 1, 0, nil, nil, "page_limit"},
		{"repeated", 3, 1, first, nil, "repeated_page"},
		{"ignored page", 3, 1, &algoliaResult{Page: &zero, Hits: first.Hits}, nil, "page_mismatch"},
		{"failed", 3, 1, nil, errors.New("transient failure"), "page_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			opts := HotelSearchOptions{MaxPages: tc.maxPages, pageCoverage: &hotelPageCoverage{}}
			got := haCollectPages("Berlin", "DE", opts, first, func(page int) (*algoliaResult, error) {
				calls++
				return tc.response, tc.err
			})
			if calls != tc.followups || len(got) != 1 || opts.pageCoverage.reason != tc.reason {
				t.Fatalf("calls=%d rows=%+v coverage=%s", calls, got, opts.pageCoverage.reason)
			}
		})
	}
}
