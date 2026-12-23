package mcp

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/ground"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestGroundStationWindowsAndOvernight(t *testing.T) {
	stubDestination(t)
	rows := groundContractFixture(4)
	for i, stamp := range []string{"2027-03-12T23:20:00+08:00", "2027-03-12 22:30", "2027-03-12T11:00:00", "2027-03-12T14:15:00Z"} {
		rows[i].Departure.Time = stamp
		rows[i].Arrival.Time = "2027-03-13 06:00"
		rows[i].Type = "bus"
	}
	stubGroundRoutes(t, rows)
	got := callSearchGround(t, withArgs(map[string]any{"sort": "departure", "depart_after": "22:00", "depart_before": "02:00", "arrive_before": "06:00", "from_timezone": "Asia/Manila", "to_timezone": "Asia/Manila"}))
	out := structuredRoutes(t, got)
	if got.isError || len(out) != 3 || out[0]["booking_url"] != rows[3].BookingURL || out[1]["booking_url"] != rows[1].BookingURL || out[0]["arrival_day_offset"] != float64(1) {
		t.Fatalf("station order %s %+v", got.userText, out)
	}
	rows[1].Departure.Time = "2027-03-12 01:02"
	sortGroundDisplay(rows, "departure", "USD")
	if rows[0].Departure.Time != "2027-03-12T14:15:00Z" || rows[1].Departure.Time != "2027-03-12T23:20:00+08:00" {
		t.Fatal("zone-less time incorrectly treated as UTC")
	}
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"2027-03-28T02:30", "2027-10-31T02:30"} {
		if stationTime(raw, berlin) != raw {
			t.Fatal("invented a DST offset")
		}
	}
}

func TestGroundTransferCostOrder(t *testing.T) {
	stubDestination(t)
	rows := groundContractFixture(3)
	for i, id := range []string{"cheap", "better", "unknown"} {
		rows[i].Provider = id
		rows[i].Type = "bus"
		rows[i].ComparablePrice = []float64{20, 23, 15}[i]
		rows[i].Price = rows[i].ComparablePrice
	}
	stubGroundRoutes(t, rows)
	got := callSearchGround(t, withArgs(map[string]any{"adults": 2, "sort": "total_cost", "transfer_costs": map[string]any{"cheap": 15, "better": 2}}))
	out := structuredRoutes(t, got)
	if got.isError || len(out) != 3 || out[0]["provider"] != "better" || out[2]["provider"] != "unknown" {
		t.Fatalf("order %+v %s", out, got.errText)
	}
	cost := out[0]["route_cost"].(map[string]any)
	if cost["total_with_transfers"] != float64(48) || cost["party_fare"] != float64(46) || out[2]["route_cost"].(map[string]any)["total_with_transfers"] != nil {
		t.Fatalf("transfer accounting %+v", out)
	}
	for _, args := range []map[string]any{{"arrive_after": "24:00"}, {"from_timezone": "No/Zone"}, {"transfer_costs": map[string]any{"bad": -1}}, {"adults": 1, "private_cabin_for_two": true}} {
		if _, err := parseGroundDisplayOptions(args); err == nil {
			t.Fatalf("invalid options accepted %+v", args)
		}
	}
}

func TestGroundOnlyUnverifiedShowsFreshReferences(t *testing.T) {
	stubDestination(t)
	prev := searchGroundByNameFunc
	t.Cleanup(func() { searchGroundByNameFunc = prev })
	searchGroundByNameFunc = func(_ context.Context, _, _, _ string, opts ground.SearchOptions) (*models.GroundSearchResult, error) {
		if opts.FareClass != "CABIN FOR 2" || opts.MaxPrice != 40 {
			t.Errorf("lost args %+v", opts)
		}
		r := models.GroundRoute{Type: "ferry", Provider: "12go", PriceProvenance: models.PriceUnavailable, SourceRefs: []models.SourceRef{{Source: "12go", ID: "one"}}, Sources: []models.PriceSource{{Provider: "12go", Price: 45, Currency: "USD", PriceBasis: "unverified", Class: "CABIN FOR 2"}}}
		return &models.GroundSearchResult{BudgetUnverified: []models.GroundRoute{r}}, nil
	}
	got := callSearchGround(t, withArgs(map[string]any{"adults": 2, "max_price": 40, "fare_class": "CABIN FOR 2"}))
	if got.isError || len(structuredRoutes(t, got)) != 0 || got.structured["budget_unverified_count"] != float64(1) {
		t.Fatalf("unverified section %+v", got)
	}
	r := got.structured["budget_unverified"].([]any)[0].(map[string]any)
	if r["detail_id"] == nil || r["route_cost"] != nil || r["sources"].([]any)[0].(map[string]any)["price"] != float64(45) {
		t.Fatalf("lost reference or invented group fare %+v", r)
	}
}

func TestGroundOneWayTransferAndStrictFilters(t *testing.T) {
	display, err := parseGroundDisplayOptions(map[string]any{"adults": 2, "currency": "USD", "transfer_costs": map[string]float64{"12go": 24, "outbound:12go": 4, "inbound:12go": 7}})
	if err != nil {
		t.Fatal(err)
	}
	for direction, total := range map[string]float64{"": 64, "outbound": 64, "inbound": 67} {
		r := models.GroundRoute{Provider: "12go", Direction: direction, Price: 30, Currency: "USD", PriceProvenance: models.PriceLive}
		if cost := display.cost(r); cost == nil || cost.Total != total {
			t.Errorf("direction %q: %+v", direction, cost)
		}
	}
	for _, bad := range []map[string]any{{"adults": "two"}, {"max_price": "unknown"}, {"fare_class": false}, {"fare_class": "  "}, {"adults": 2, "private_cabin_for_two": "true"}} {
		if _, err := parseGroundDisplayOptions(bad); err == nil {
			t.Errorf("silently dropped filter %+v", bad)
		}
	}
}

func TestGroundCabinCandidateOnlyWithStationWindow(t *testing.T) {
	prev := searchGroundByNameFunc
	t.Cleanup(func() { searchGroundByNameFunc = prev })
	searchGroundByNameFunc = func(_ context.Context, _, _, _ string, opts ground.SearchOptions) (*models.GroundSearchResult, error) {
		if !opts.PrivateCabinForTwo || opts.Adults != 2 {
			t.Errorf("lost filters %+v", opts)
		}
		q := models.PriceSource{Provider: "12go", Class: "Cabin for 2", Price: 30, Currency: "USD", PriceBasis: "per_person", Warnings: []string{"Privacy unknown"}, MatchesRequest: new(false)}
		r := models.GroundRoute{Type: "ferry", Provider: "12go", Price: 30, Currency: "USD", PriceProvenance: models.PriceLive, SourceRefs: []models.SourceRef{{Source: "12go", ID: "one"}}, Sources: []models.PriceSource{q}, Departure: models.GroundStop{Time: "2027-03-12T07:30:00"}}
		later := r
		later.Departure.Time = "2027-03-12T19:30:00"
		return &models.GroundSearchResult{CabinUnverified: []models.GroundRoute{later, r}}, nil
	}
	got := callSearchGround(t, withArgs(map[string]any{"adults": 2, "private_cabin_for_two": true, "depart_before": "12:00", "from_timezone": "Asia/Manila", "currency": "USD", "transfer_costs": map[string]any{"12go": 15}}))
	if got.isError || len(structuredRoutes(t, got)) != 0 || got.structured["success"] != false || got.structured["total_count"] != float64(0) || got.structured["cabin_unverified_count"] != float64(1) || got.structured["budget_unverified"] != nil {
		t.Fatalf("unexpected results: %+v", got)
	}
	row := got.structured["cabin_unverified"].([]any)[0].(map[string]any)
	source := row["sources"].([]any)[0].(map[string]any)
	if row["detail_id"] == nil || row["source_refs"] == nil || row["route_cost"].(map[string]any)["total_with_transfers"] != float64(75) || source["matches_request"] != false || source["warnings"] == nil || row["departure"].(map[string]any)["time"] != "2027-03-12T07:30:00+08:00" {
		t.Fatalf("missing metadata or incorrect quote: %+v", row)
	}
}

func TestGroundCabinCandidatesKeepOtherSectionsInBudget(t *testing.T) {
	stubDestination(t)
	prev := searchGroundByNameFunc
	t.Cleanup(func() { searchGroundByNameFunc = prev })
	searchGroundByNameFunc = func(_ context.Context, _, _, _ string, _ ground.SearchOptions) (*models.GroundSearchResult, error) {
		r := models.GroundRoute{Provider: "12go", Type: "ferry", Sources: []models.PriceSource{{Provider: "12go", Class: "Cabin for 2", Warnings: []string{strings.Repeat("x", 3200)}}}}
		res := &models.GroundSearchResult{Success: true, Count: 1, Routes: groundContractFixture(1), BudgetUnverified: []models.GroundRoute{{Provider: "expected"}}}
		for i := 0; i < 42; i++ {
			r.Direction = []string{"inbound", "outbound"}[i%2]
			res.CabinUnverified = append(res.CabinUnverified, r)
		}
		return res, nil
	}
	got := callSearchGround(t, withArgs(map[string]any{"adults": 2, "private_cabin_for_two": true}))
	if got.isError || got.size > 200_000 || len(structuredRoutes(t, got)) != 1 || got.structured["budget_unverified_count"] != float64(1) || got.structured["cabin_unverified_count"] != float64(42) {
		t.Fatalf("section size: %d / %s", got.size, got.userText)
	}
	sections := map[string][]any{}
	page := got.structured
	for steps := 0; steps < 8; steps++ {
		for _, name := range []string{"routes", "budget_unverified", "cabin_unverified"} {
			if rows, ok := page[name].([]any); ok {
				sections[name] = append(sections[name], rows...)
			}
		}
		token, _ := page["next_page_token"].(string)
		if token == "" {
			break
		}
		page = callGroundTool(t, "search_page", map[string]any{"page_token": token}).structured
	}
	candidates := sections["cabin_unverified"]
	if len(sections["routes"]) != 1 || len(sections["budget_unverified"]) != 1 || len(candidates) != 42 || candidates[0].(map[string]any)["direction"] == candidates[1].(map[string]any)["direction"] || sections["budget_unverified"][0].(map[string]any)["provider"] != "expected" {
		t.Fatalf("paging lost section rows: routes=%d budget=%d cabin=%d", len(sections["routes"]), len(sections["budget_unverified"]), len(candidates))
	}
}
