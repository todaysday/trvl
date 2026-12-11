package hotels

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/time/rate"
)

type landingPublicCalls struct {
	initialize, list, search, markets atomic.Int32
}

func landingPublicStub(t *testing.T, cities string, respond func(map[string]any) (*mcp.CallToolResult, error)) *landingPublicCalls {
	t.Helper()
	calls := &landingPublicCalls{}
	server := mcp.NewServer(&mcp.Implementation{Name: "Landing fixture", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{Name: "search_apartments_tool", InputSchema: map[string]any{"type": "object"}}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		calls.search.Add(1)
		var args map[string]any
		if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
			return nil, err
		}
		return respond(args)
	})
	transport := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	h := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/public/markets":
			calls.markets.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"markets":[{"cities":`+cities+`}]}`)
		case "/mcp/public":
			if r.Method == "POST" {
				body, _ := io.ReadAll(r.Body)
				r.Body = io.NopCloser(bytes.NewReader(body))
				var request struct{ Method string }
				_ = json.Unmarshal(body, &request)
				switch request.Method {
				case "initialize":
					calls.initialize.Add(1)
				case "tools/list":
					calls.list.Add(1)
				}
			}
			transport.ServeHTTP(w, r)
		default:
			t.Errorf("unexpected Landing route %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(h.Close)
	enabled, base, client, limiter := landingEnabled, landingBaseURL, landingHTTPClient, landingLimiter
	landingEnabled, landingBaseURL, landingHTTPClient, landingLimiter = true, h.URL, h.Client(), rate.NewLimiter(rate.Inf, 1)
	t.Cleanup(func() {
		landingEnabled, landingBaseURL, landingHTTPClient, landingLimiter = enabled, base, client, limiter
	})
	return calls
}

const landingPublicAustin = `[{"slug":"austin-tx","name":"Austin","state":"TX"}]`

const landingPublicMarch = `{"slug":"austin-home","name":"Furnished apartment","currency":"USD","state":"TX","city":"Austin",
 "home_url":"https://www.hellolanding.com/homes/austin-home?startDate=2027-03-01&endDate=2027-04-01",
 "bedrooms":1,"bathrooms":1,"minimum_nightly_stay":2,"is_price_monthly":false,"duration_label":"/night",
 "display_price_with_discount":2212,"display_price_without_discount":2290,"display_price_label":" for 31 nights",
 "property":{"member_rating":{"average":4.2,"count":24}}}`

func landingPublicFixture(page, total int, homes string) *mcp.CallToolResult {
	var rows []any
	_ = json.Unmarshal([]byte("["+homes+"]"), &rows)
	return &mcp.CallToolResult{StructuredContent: map[string]any{
		"display_city": map[string]any{"slug": "austin-tx", "name": "Austin", "state": "TX"},
		"page":         page, "total_count": total, "total_pages": 3, "homes": rows,
	}, Content: []mcp.Content{}}
}

func TestLandingNativeFiltersApplyBeforeOneBoundedSearch(t *testing.T) {
	calls := landingPublicStub(t, landingPublicAustin, func(args map[string]any) (*mcp.CallToolResult, error) {
		if args["sort_by"] != "rating_desc" || args["min_bedrooms"] != float64(1) || args["min_bathrooms"] != float64(1) ||
			args["price_unit"] != "per_night" || args["max_price"] != float64(120) || args["min_rating"] != 4.2 ||
			args["in_unit_laundry"] != true || args["pool"] != true || args["pets"] != true ||
			args["currency"] != nil || args["guests"] != nil || args["check_in"] != nil {
			t.Errorf("unsupported or missing source filters: %#v", args)
		}
		return landingPublicFixture(1, 1, landingPublicMarch), nil
	})
	rows, err := SearchLanding(context.Background(), "Austin, TX", HotelSearchOptions{
		CheckIn: "2027-03-01", CheckOut: "2027-04-01", Guests: 2, MinBedrooms: 1, MinBathrooms: 1,
		MaxPrice: 120, MinRating: 8.4, Pets: 1, Sort: "rating", Amenities: []string{"washer", "pool", "unknown"},
	})
	if err != nil || len(rows) != 1 || calls.search.Load() != 1 || calls.initialize.Load() > 1 || calls.list.Load() != 1 || calls.markets.Load() != 1 {
		t.Fatalf("rows=%v err=%v search=%d initialize=%d list=%d directory=%d", rows, err, calls.search.Load(), calls.initialize.Load(), calls.list.Load(), calls.markets.Load())
	}
	if rows[0].Rating != 8.4 || rows[0].SourceDetails[0].Rating == nil || *rows[0].SourceDetails[0].Rating != 4.2 ||
		rows[0].SourceDetails[0].RatingScale == nil || *rows[0].SourceDetails[0].RatingScale != 5 || len(rows[0].Amenities) > 0 {
		t.Fatalf("source scale or filter evidence was corrupted: %+v", rows[0])
	}
}

func TestLandingPublicLongStayAmountKeepsItsTotalUnit(t *testing.T) {
	var item landingPublicHome
	_ = json.Unmarshal([]byte(strings.NewReplacer("2027-04-01", "2027-04-15", "31 nights", "45 nights", "2212", "3210").Replace(landingPublicMarch)), &item)
	row, ok := landingPublicResult(item, HotelSearchOptions{CheckIn: "2027-03-01", CheckOut: "2027-04-15"})
	if !ok || row.Price != 3210 || row.PriceBasis != models.PriceBasisRoomTotal || row.Sources[0].CheckOut != "2027-04-15" || row.NightlyPrice != 0 {
		t.Fatalf("full-stay amount misread as nightly/monthly rent: %+v", row)
	}
}

func TestLandingAscendingRatingIsLocalAndImagesStayURLs(t *testing.T) {
	low := strings.NewReplacer("austin-home", "austin-lower", `"average":4.2`, `"average":3.1`).Replace(landingPublicMarch)
	calls := landingPublicStub(t, landingPublicAustin, func(args map[string]any) (*mcp.CallToolResult, error) {
		if args["sort_by"] != nil || args["include_hero_images"] != false {
			t.Errorf("unsupported source order or embedded image downloads: %#v", args)
		}
		return landingPublicFixture(1, 50, landingPublicMarch+","+low), nil
	})
	coverage := &hotelPageCoverage{}
	rows, err := SearchLanding(context.Background(), "Austin, TX", HotelSearchOptions{
		CheckIn: "2027-03-01", CheckOut: "2027-04-01", Sort: "rating", SortOrder: "asc", MaxPages: 1,
		pageCoverage: coverage,
	})
	if err != nil || len(rows) != 2 || rows[0].HotelID != "austin-lower" || calls.search.Load() != 1 || coverage.reason != "page_limit" {
		t.Fatalf("rows=%v err=%v calls=%d coverage=%q", rows, err, calls.search.Load(), coverage.reason)
	}
}
