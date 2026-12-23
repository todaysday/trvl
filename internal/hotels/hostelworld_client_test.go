package hotels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"testing"
	"time"
)

func TestFetchHostelworldPagesAndQuery(t *testing.T) {
	var gotPages []string
	get := func(_ context.Context, raw string) (int, []byte, error) {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		gotPages = append(gotPages, q.Get("page"))
		if q.Get("per-page") != "100" || q.Get("sort") != "price" || q.Get("date-start") != "2027-03-10" || q.Get("num-nights") != "5" {
			t.Fatalf("unexpected query: %v", q)
		}
		return http.StatusOK, []byte(fmt.Sprintf(`{"pagination":{"numberOfPages":2},"properties":[{"id":%s,"name":"Hostel","type":"HOSTEL","city":{"name":"Paris"},"overallRating":{"overall":83,"numberOfRatings":"1937"},"lowestAverageDormPricePerNight":{"currency":"USD","value":"57.82"}}]}`, map[string]string{"1": "1", "2": "2"}[q.Get("page")])), nil
	}
	got, err := fetchHostelworldWithGet(context.Background(), "14", HotelSearchOptions{CheckIn: "2027-03-10", CheckOut: "2027-03-15"}, get)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotPages, []string{"1", "2"}) || len(got) != 2 {
		t.Fatalf("pages=%v properties=%d", gotPages, len(got))
	}
	if got[0].OverallRating.NumberOfRatings != 1937 || got[0].LowestAverageDormPricePerNight.Value != "57.82" || got[0].City.Name != "Paris" || got[0].Type != "HOSTEL" {
		t.Fatalf("decoded property: %+v", got[0])
	}
}

func TestFetchHostelworldMaxPagesMarksLimited(t *testing.T) {
	coverage := &hotelPageCoverage{}
	calls := 0
	_, err := fetchHostelworldWithGet(context.Background(), "14", HotelSearchOptions{MaxPages: 1, pageCoverage: coverage}, func(context.Context, string) (int, []byte, error) {
		calls++
		return 200, []byte(`{"pagination":{"numberOfPages":3},"properties":[]}`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || coverage.reason == "" {
		t.Fatalf("calls=%d limited=%q", calls, coverage.reason)
	}
}

func TestFetchHostelworldRepeatedPageStops(t *testing.T) {
	calls := 0
	got, err := fetchHostelworldWithGet(context.Background(), "14", HotelSearchOptions{}, func(context.Context, string) (int, []byte, error) {
		calls++
		return 200, []byte(`{"pagination":{"numberOfPages":4},"properties":[{"id":9}]}`), nil
	})
	if err != nil || calls != 2 || len(got) != 1 {
		t.Fatalf("calls=%d properties=%d err=%v", calls, len(got), err)
	}
}

func TestFetchHostelworldPartialErrorAndRateLimit(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		wantErr error
	}{
		{"error", 0, errors.New("network")}, {"rate limit", http.StatusTooManyRequests, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			got, err := fetchHostelworldWithGet(context.Background(), "14", HotelSearchOptions{}, func(context.Context, string) (int, []byte, error) {
				calls++
				if calls == 1 {
					return 200, []byte(`{"pagination":{"numberOfPages":2},"properties":[{"id":1}]}`), nil
				}
				if tc.wantErr != nil {
					return 0, nil, tc.wantErr
				}
				return tc.status, nil, nil
			})
			if calls != 2 || len(got) != 1 || err != nil {
				t.Fatalf("calls=%d properties=%d err=%v", calls, len(got), err)
			}
		})
	}
}

func TestHostelworldRatingNullFields(t *testing.T) {
	var page hostelworldPage
	if err := json.Unmarshal([]byte(`{"properties":[{"overallRating":null},{"overallRating":{"overall":null,"numberOfRatings":null}}]}`), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Properties) != 2 || page.Properties[0].OverallRating != (hostelworldRating{}) || page.Properties[1].OverallRating != (hostelworldRating{}) {
		t.Fatalf("ratings: %+v", page.Properties)
	}
}

func TestHostelworldClientDoesNotRetry429(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &hostelworldClient{http: &http.Client{Timeout: time.Second, Jar: jar}}
	status, _, err := client.get(context.Background(), server.URL, nil)
	if err != nil || status != http.StatusTooManyRequests || calls != 1 {
		t.Fatalf("status=%d calls=%d err=%v", status, calls, err)
	}
}
