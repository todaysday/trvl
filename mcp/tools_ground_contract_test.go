package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/ground"
	"github.com/MikkoParkkola/trvl/internal/models"
)

// groundCall is one serialized search_ground tools/call result, split into
// the copies a client sees.
type groundCall struct {
	size       int // bytes of the whole tools/call result
	userText   string
	assistant  string
	structured map[string]any
	isError    bool
	errText    string
}

func callSearchGround(t *testing.T, args map[string]any) groundCall {
	t.Helper()
	return callGroundTool(t, "search_ground", args)
}

func callGroundTool(t *testing.T, name string, args map[string]any) groundCall {
	t.Helper()
	resp := NewServer().HandleRequest(jsonRequest(t, "tools/call", 1, map[string]any{"name": name, "arguments": args}))
	if resp == nil {
		t.Fatal("nil response")
	}
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Content           []ContentBlock `json:"content"`
		StructuredContent map[string]any `json:"structuredContent"`
		IsError           bool           `json:"isError"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	out := groundCall{size: len(raw), structured: res.StructuredContent, isError: res.IsError}
	for _, c := range res.Content {
		// A block may name both audiences (the summary of a pointer reply,
		// #825); it then fills both fields, and a later assistant block wins.
		var forUser, forAssistant bool
		if c.Annotations != nil {
			forUser, forAssistant = slices.Contains(c.Annotations.Audience, "user"), slices.Contains(c.Annotations.Audience, "assistant")
		}
		if forUser {
			out.userText = c.Text
		}
		if forAssistant {
			out.assistant = c.Text
		}
		if !forUser && !forAssistant && res.IsError {
			out.errText += c.Text
		}
	}
	return out
}

// stubGroundRoutes makes search_ground return routes without any network.
// Each call gets a fresh copy because the handler enriches routes in place.
func stubGroundRoutes(t *testing.T, routes []models.GroundRoute) {
	t.Helper()
	orig := searchGroundByNameFunc
	t.Cleanup(func() { searchGroundByNameFunc = orig })
	searchGroundByNameFunc = func(context.Context, string, string, string, ground.SearchOptions) (*models.GroundSearchResult, error) {
		cp := slices.Clone(routes)
		return &models.GroundSearchResult{
			Success: true,
			Count:   len(cp),
			Routes:  cp,
			ProviderStatuses: []models.ProviderStatus{
				{ID: "flixbus", Name: "FlixBus", Status: "ok", Results: len(cp)},
			},
		}, nil
	}
}

// stubDestination installs a populated destination so the budget counts the
// enrichment a real result carries in both copies.
func stubDestination(t *testing.T) {
	t.Helper()
	prev := destinationEnricher
	t.Cleanup(func() { destinationEnricher = prev })
	destinationEnricher = func(context.Context, string, models.DateRange) (*models.DestinationInfo, error) {
		return &models.DestinationInfo{
			Location: "Vienna",
			Country:  models.CountryInfo{Name: "Austria", Code: "AT", Capital: "Vienna", Languages: []string{"German"}, Currencies: []string{"EUR"}, Region: "Europe"},
			Weather: models.WeatherInfo{
				Current: models.WeatherDay{Date: "2027-03-12", TempHigh: 11.2, TempLow: 2.4, Precipitation: 0.8, Description: "Partly cloudy"},
				Forecast: []models.WeatherDay{
					{Date: "2027-03-12", TempHigh: 11.2, TempLow: 2.4, Precipitation: 0.8, Description: "Partly cloudy"},
					{Date: "2027-03-13", TempHigh: 9.8, TempLow: 3.1, Precipitation: 4.2, Description: "Light rain"},
					{Date: "2027-03-14", TempHigh: 12.5, TempLow: 1.9, Precipitation: 0, Description: "Clear sky"},
				},
			},
			Holidays: []models.Holiday{{Date: "2027-03-29", Name: "Easter Monday", Type: "public"}},
			Safety:   models.SafetyInfo{Level: 1.2, Advisory: "Exercise normal caution", Source: "travel-advisory.info", LastUpdated: "2027-03-01"},
			Currency: models.CurrencyInfo{LocalCurrency: "EUR", ExchangeRate: 1, BaseCurrency: "EUR"},
			Timezone: "Europe/Vienna",
		}, nil
	}
}

// groundContractFixture builds n Prague to Vienna routes shaped like a merged
// ground search: every route carries its single source, a confidence and
// legs, as ResolveGroundSources and the providers emit them. No ferries, so
// the sea-state lookup never runs.
func groundContractFixture(n int) []models.GroundRoute {
	providers := []string{"flixbus", "regiojet", "db", "trainline", "oebb"}
	routes := make([]models.GroundRoute, n)
	for i := range routes {
		p := providers[i%len(providers)]
		mode := "train"
		if p == "flixbus" || p == "regiojet" && i%2 == 0 {
			mode = "bus"
		}
		price, prov := 19.0+float64(i), models.PriceLive
		switch {
		case i%11 == 5:
			prov = models.PriceEstimated
		case i%13 == 7:
			price, prov = 0, models.PriceUnavailable
		}
		dep := fmt.Sprintf("2027-03-12T%02d:%02d:00+01:00", 5+i%18, (i*7)%60)
		arr := fmt.Sprintf("2027-03-12T%02d:%02d:00+01:00", 9+i%14, (i*11)%60)
		url := fmt.Sprintf("https://shop.%s.example/search?departureCity=40de8964-8646-11e6-9066-549f350fcb0c&arrivalCity=40de6527-8646-11e6-9066-549f350fcb0c&rideDate=12.03.2027&adult=1&_locale=en&currency=EUR&journey=%d", p, i)
		r := models.GroundRoute{
			Provider: p, Type: mode, Price: price, Currency: "EUR", PriceProvenance: prov, ComparablePrice: price,
			Duration:  245 + (i%5)*15,
			Departure: models.GroundStop{City: "Prague", Station: "Praha hlavní nádraží", Time: dep},
			Arrival:   models.GroundStop{City: "Vienna", Station: "Wien Hauptbahnhof", Time: arr},
			Legs: []models.GroundLeg{{
				Type: mode, Provider: p, Duration: 245 + (i%5)*15,
				Departure: models.GroundStop{City: "Prague", Station: "Praha hlavní nádraží", Time: dep},
				Arrival:   models.GroundStop{City: "Vienna", Station: "Wien Hauptbahnhof", Time: arr},
				Amenities: []string{"wifi", "power_outlets"},
			}},
			Amenities:      []string{"wifi", "power_outlets", "air_conditioning"},
			BookingURL:     url,
			CheapestSource: p,
			Sources: []models.PriceSource{{
				Provider: p, Price: price, Currency: "EUR", Provenance: prov, ComparablePrice: price,
				BookingURL: url, Freshness: "live",
			}},
			Confidence: &models.Confidence{
				Rated: true, Score: 0.82, Label: "high", Freshness: "live",
				Basis: "live API price from " + p, Signals: []string{"live_api", "single_source"},
			},
		}
		if i%3 == 0 {
			r.Transfers = 1
			r.Legs = []models.GroundLeg{
				{Type: mode, Provider: p, Duration: 120,
					Departure: models.GroundStop{City: "Prague", Station: "Praha hlavní nádraží", Time: dep},
					Arrival:   models.GroundStop{City: "Brno", Station: "Brno hlavní nádraží", Time: dep}},
				{Type: mode, Provider: p, Duration: 110,
					Departure: models.GroundStop{City: "Brno", Station: "Brno hlavní nádraží", Time: dep},
					Arrival:   models.GroundStop{City: "Vienna", Station: "Wien Hauptbahnhof", Time: arr}},
			}
		}
		routes[i] = r
	}
	return routes
}

func structuredRoutes(t *testing.T, c groundCall) []map[string]any {
	t.Helper()
	raw, ok := c.structured["routes"].([]any)
	if !ok {
		t.Fatalf("structured routes missing: %v", c.structured["routes"])
	}
	out := make([]map[string]any, len(raw))
	for i, r := range raw {
		out[i] = r.(map[string]any)
	}
	return out
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// These contracts cover full rows, including links and the optional JSON copy.
var groundContractArgs = map[string]any{"compact": false, "from": "Prague", "to": "Vienna", "date": "2027-03-12"}

func withArgs(extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range groundContractArgs {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// TestSearchGroundOutputSchemaDeclaresProvenance pins the E2 schema: routes
// and their sources classify the price, and total_count sits next to count.
func TestSearchGroundOutputSchemaDeclaresProvenance(t *testing.T) {
	schema := groundSearchOutputSchema().(map[string]interface{})
	props := schema["properties"].(map[string]interface{})
	if _, ok := props["total_count"]; !ok {
		t.Error("output schema lacks total_count")
	}
	route := props["routes"].(map[string]interface{})["items"].(map[string]interface{})["properties"].(map[string]interface{})
	assertProvenanceEnum(t, "routes[].price_provenance", route["price_provenance"])
	sources, ok := route["sources"].(map[string]interface{})
	if !ok {
		t.Fatal("routes[] schema lacks sources")
	}
	src := sources["items"].(map[string]interface{})["properties"].(map[string]interface{})
	assertProvenanceEnum(t, "routes[].sources[].price_provenance", src["price_provenance"])
}

func assertProvenanceEnum(t *testing.T, where string, field any) {
	t.Helper()
	f, ok := field.(map[string]interface{})
	if !ok {
		t.Errorf("%s missing from schema", where)
		return
	}
	var got []string
	switch e := f["enum"].(type) {
	case []string:
		got = e
	case []interface{}:
		for _, v := range e {
			got = append(got, fmt.Sprint(v))
		}
	}
	for _, want := range []string{"live", "estimated", "unavailable"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s enum = %v, want it to include %q", where, got, want)
		}
	}
}

// TestSearchGroundSummaryLabelsPriceProvenance pins the text copy to the CLI
// table: a live fare is plain, an estimate reads "~€22 (est.)" and a route
// whose price is unavailable never shows a number.
func TestSearchGroundSummaryLabelsPriceProvenance(t *testing.T) {
	stubGroundRoutes(t, []models.GroundRoute{
		{Provider: "flixbus", Type: "bus", Price: 25, Currency: "EUR", PriceProvenance: models.PriceLive, Duration: 240},
		{Provider: "regiojet", Type: "train", Price: 19, PriceMax: 29, Currency: "EUR", PriceProvenance: models.PriceLive, Duration: 250},
		{Provider: "taxi", Type: "taxi", Price: 22, Currency: "EUR", PriceProvenance: models.PriceEstimated, Duration: 30},
		{Provider: "snalltaget", Type: "train", Price: 120, Currency: "SEK", PriceProvenance: models.PriceEstimated, Duration: 300},
		{Provider: "db", Type: "train", Price: 30, Currency: "EUR", PriceProvenance: models.PriceUnavailable, Duration: 260},
		{Provider: "trainline", Type: "train", Price: 40, Currency: "EUR", Duration: 270}, // no provenance: fail closed
	})
	got := callSearchGround(t, withArgs(map[string]any{"compact": true}))
	if got.isError {
		t.Fatalf("isError: %s", got.errText)
	}
	line := func(provider string) string {
		for _, l := range strings.Split(got.userText, "\n") {
			if strings.Contains(l, provider) {
				return l
			}
		}
		t.Fatalf("no summary line for %s in:\n%s", provider, got.userText)
		return ""
	}
	for _, provider := range []string{"flixbus", "regiojet", "taxi", "snalltaget", "db", "trainline"} {
		if line := line(provider); !strings.Contains(line, provider) {
			t.Errorf("route row %q omits provider: %q", provider, line)
		}
	}
	for _, want := range []string{"estimated", "unavailable", "25", "19", "29"} {
		if !strings.Contains(got.userText, want) {
			t.Errorf("TSV omits price provenance or price %q:\n%s", want, got.userText)
		}
	}
}

func routeURLs(routes []map[string]any) []string {
	out := make([]string, len(routes))
	for i, r := range routes {
		out[i], _ = r["booking_url"].(string)
	}
	return out
}

// TestSearchGroundDefaultCapsBothCopiesAt20 pins the default result size: the
// first 20 rows in price order reach both copies, count says 20 and
// total_count says how many were found.
func TestSearchGroundDefaultCapsBothCopiesAt20(t *testing.T) {
	t.Setenv("TRVL_DETAIL_CACHE_DIR", t.TempDir())
	fixture := groundContractFixture(53)
	stubGroundRoutes(t, fixture)
	got := callSearchGround(t, groundContractArgs)
	if got.isError {
		t.Fatalf("isError: %s", got.errText)
	}
	routes := structuredRoutes(t, got)
	if len(routes) != 20 {
		t.Fatalf("structured routes = %d, want 20", len(routes))
	}
	for i := 1; i < len(routes); i++ {
		if routes[i-1]["price"].(float64) > routes[i]["price"].(float64) {
			t.Errorf("route prices out of order at %d", i)
		}
	}
	if c, _ := got.structured["count"].(float64); c != 20 {
		t.Errorf("count = %v, want 20 returned rows", got.structured["count"])
	}
	if tc, _ := got.structured["total_count"].(float64); tc != 53 {
		t.Errorf("total_count = %v, want 53 rows found", got.structured["total_count"])
	}
	if got.size > 200_000 {
		t.Errorf("full tools/call result = %d bytes, want at most 200000", got.size)
	}
	if got.userText == "" || strings.Contains(got.userText, fixture[0].BookingURL) {
		t.Errorf("full-mode text should be a brief summary without card rows:\n%s", got.userText)
	}
	// Detail IDs and the original references travel with all twenty routes.
	// Full cards stay in structuredContent; text carries only a brief summary.
	for _, r := range routes {
		if argString(r, "detail_id") == "" || r["source_refs"] == nil {
			t.Fatal("missing ground detail reference")
		}
	}
	if got.assistant != got.userText || strings.Contains(got.assistant, `"routes"`) {
		t.Errorf("full-mode assistant text should be brief summary only: %q", got.assistant)
	}
}

// TestSearchGroundCapIsAutomatic pins the operator rule that trvl sizes the
// result itself: there is no limit argument, and the summary says how many
// more routes exist and which filters narrow them.
func TestSearchGroundCapIsAutomatic(t *testing.T) {
	if p, ok := searchGroundTool().InputSchema.Properties["limit"]; ok {
		t.Errorf("input schema declares limit %+v; the cap is automatic", p)
	}
	stubGroundRoutes(t, groundContractFixture(53))
	got := callSearchGround(t, groundContractArgs)
	if got.isError {
		t.Fatalf("isError: %s", got.errText)
	}
	if got.userText == "" || strings.Contains(got.userText, "max_price") {
		t.Errorf("full-mode summary should be short and omit filter suggestions:\n%s", got.userText)
	}
}

func roundTripFixture(n int, lean bool) []models.GroundRoute {
	out, in := groundContractFixture(n), groundContractFixture(n)
	for i := range out {
		out[i].Direction, in[i].Direction = "outbound", "inbound"
		in[i].BookingURL += "&inbound"
	}
	routes := append(out, in...)
	if lean {
		for i, r := range routes {
			routes[i] = models.GroundRoute{
				Provider: r.Provider, Type: r.Type, Direction: r.Direction, Price: r.Price,
				Currency: r.Currency, PriceProvenance: r.PriceProvenance, Duration: r.Duration,
				Departure:  models.GroundStop{City: r.Departure.City, Time: r.Departure.Time},
				Arrival:    models.GroundStop{City: r.Arrival.City, Time: r.Arrival.Time},
				BookingURL: fmt.Sprintf("https://b.example/%s/%d", r.Direction, i),
			}
		}
	}
	return routes
}

// TestSearchGroundRoundTripCapKeepsInbound pins the cap per direction: ground
// search appends every outbound row before any inbound row, so a single cap
// would drop the whole return leg. Lean rows fit 20 per direction; rich rows
// overflow the budget and the guard trims both directions evenly.
func TestSearchGroundRoundTripCapKeepsInbound(t *testing.T) {
	args := withArgs(map[string]any{"return_date": "2027-03-15"})
	dirCounts := func(c groundCall) map[string]int {
		dirs := map[string]int{}
		for _, r := range structuredRoutes(t, c) {
			d, _ := r["direction"].(string)
			dirs[d]++
		}
		return dirs
	}

	stubGroundRoutes(t, roundTripFixture(25, true))
	got := callSearchGround(t, args)
	if dirs := dirCounts(got); dirs["outbound"] != 20 || dirs["inbound"] != 20 {
		t.Errorf("lean directions = %v, want 20 outbound and 20 inbound", dirs)
	}
	if total, _ := got.structured["total_count"].(float64); total != 50 {
		t.Errorf("total_count = %v, want 50", got.structured["total_count"])
	}
	if got.userText == "" || strings.Contains(got.userText, "Outbound:") || strings.Contains(got.userText, "Inbound:") {
		t.Errorf("full-mode summary should not repeat route rows:\n%s", got.userText)
	}

	rich := roundTripFixture(25, false)
	// Pad the rows so even the reply without its JSON text copy (#825) is
	// over budget at 20 rows a direction, and rows must go.
	for i := range rich {
		rich[i].BookingURL += "&pad=" + strings.Repeat("u", 12_000)
	}
	stubGroundRoutes(t, rich)
	got = callSearchGround(t, args)
	dirs := dirCounts(got)
	// The guard drops only the tail: what survives is each direction's
	// leading rows in ranking order.
	ranked, kept := map[string][]string{}, map[string][]string{}
	for _, r := range rich {
		ranked[r.Direction] = append(ranked[r.Direction], r.BookingURL)
	}
	for _, r := range structuredRoutes(t, got) {
		d, _ := r["direction"].(string)
		u, _ := r["booking_url"].(string)
		kept[d] = append(kept[d], u)
	}
	for d, urls := range kept {
		if len(urls) > len(ranked[d]) || !slices.Equal(urls, ranked[d][:len(urls)]) {
			t.Errorf("%s rows are not the leading %d rows in ranking order: %v", d, len(urls), urls)
		}
	}
	if dirs["outbound"] == 0 || dirs["inbound"] == 0 || dirs["outbound"]-dirs["inbound"] > 1 || dirs["inbound"]-dirs["outbound"] > 1 {
		t.Errorf("rich directions = %v, want both kept and within one row of each other", dirs)
	}
	if got.size > 200_000 {
		t.Errorf("rich round trip = %d bytes, want at most 200000", got.size)
	}
	if got.userText == "" || strings.Contains(got.userText, "50 KB") {
		t.Errorf("rich full-mode summary should be brief:\n%s", got.userText)
	}
}

// TestSearchGroundKeepsSourceArrays pins full JSON to the source snapshot.
func TestSearchGroundKeepsSourceArrays(t *testing.T) {
	routes := groundContractFixture(2)
	routes[1].Sources = append(routes[1].Sources, models.PriceSource{
		Provider: "omio", Price: 27, Currency: "EUR", Provenance: models.PriceEstimated,
	})
	stubGroundRoutes(t, routes)
	got := structuredRoutes(t, callSearchGround(t, groundContractArgs))
	if srcs, _ := got[0]["sources"].([]any); len(srcs) != 1 {
		t.Errorf("single-source route lost source details: %v", got[0]["sources"])
	}
	srcs, _ := got[1]["sources"].([]any)
	if len(srcs) != 2 {
		t.Fatalf("two-source route sources = %v, want both", got[1]["sources"])
	}
	for _, s := range srcs {
		if p, _ := s.(map[string]any)["price_provenance"].(string); p == "" {
			t.Errorf("source %v lacks price_provenance", s)
		}
	}
}

// TestSearchGroundFullJSONKeepsLegCities pins full JSON to original legs.
func TestSearchGroundFullJSONKeepsLegCities(t *testing.T) {
	routes := groundContractFixture(1) // row 0 has a Brno transfer
	stubGroundRoutes(t, routes)
	r := structuredRoutes(t, callSearchGround(t, groundContractArgs))[0]
	legs, _ := r["legs"].([]any)
	if len(legs) != 2 {
		t.Fatalf("legs = %v, want 2", r["legs"])
	}
	stop := func(leg int, end string) map[string]any {
		return legs[leg].(map[string]any)[end].(map[string]any)
	}
	for _, c := range []struct {
		leg      int
		end      string
		wantCity string
	}{
		{0, "departure", "Prague"}, {0, "arrival", "Brno"},
		{1, "departure", "Brno"}, {1, "arrival", "Vienna"},
	} {
		s := stop(c.leg, c.end)
		city, _ := s["city"].(string)
		if city != c.wantCity {
			t.Errorf("legs[%d].%s.city = %q, want %q", c.leg, c.end, city, c.wantCity)
		}
		if st, _ := s["station"].(string); st == "" {
			t.Errorf("legs[%d].%s lost its station", c.leg, c.end)
		}
	}
}

// TestSearchGroundConfidenceKeepsLabelScoreBasisSignals pins the full
// confidence object.
func TestSearchGroundConfidenceKeepsLabelScoreBasisSignals(t *testing.T) {
	stubGroundRoutes(t, groundContractFixture(1))
	r := structuredRoutes(t, callSearchGround(t, groundContractArgs))[0]
	conf, ok := r["confidence"].(map[string]any)
	if !ok {
		t.Fatalf("confidence missing: %v", r["confidence"])
	}
	want := []string{"basis", "freshness", "label", "rated", "score", "signals"}
	if got := sortedKeys(conf); !slices.Equal(got, want) {
		t.Errorf("confidence keys = %v, want %v", got, want)
	}
}

// TestSearchGroundResultBudget pins the size of a full tools/call result for
// a 53-route search at the default cap, the summary and destination
// enrichment included.
func TestSearchGroundResultBudget(t *testing.T) {
	stubGroundRoutes(t, groundContractFixture(53))
	stubDestination(t)
	got := callSearchGround(t, groundContractArgs)
	if got.isError {
		t.Fatalf("isError: %s", got.errText)
	}
	t.Logf("search_ground result for 53 routes: %d bytes", got.size)
	if got.size > 200_000 {
		t.Errorf("tools/call result = %d bytes, want at most 200000", got.size)
	}
	// The trims, not the size guard, must make 20 realistic rows fit.
	if n := len(structuredRoutes(t, got)); n != 20 || got.userText == "" {
		t.Errorf("routes = %d with summary:\n%s\nwant 20 rows and brief summary", n, got.userText)
	}
	// Clients reach search_ground through the travel router by default.
	viaTravel := callGroundTool(t, "travel", map[string]any{"intent": "search_ground", "params": groundContractArgs})
	t.Logf("travel(search_ground) result for 53 routes: %d bytes", viaTravel.size)
	if viaTravel.isError || viaTravel.size > 200_000 {
		t.Errorf("travel result = %d bytes (isError %v: %s), want at most 200000", viaTravel.size, viaTravel.isError, viaTravel.errText)
	}
}

// TestSearchGroundBadProviderIsError pins provider validation: a misspelled
// provider is a tool error that lists the valid names, not an empty search.
// Validation runs before any provider is dialled, so this stays offline.
func TestSearchGroundBadProviderIsError(t *testing.T) {
	orig := searchGroundByNameFunc
	t.Cleanup(func() { searchGroundByNameFunc = orig })
	searchGroundByNameFunc = ground.SearchByName
	got := callSearchGround(t, withArgs(map[string]any{"provider": "flixbuss"}))
	if !got.isError {
		t.Fatalf("misspelled provider was not isError: %+v", got)
	}
	for _, want := range []string{`"flixbuss"`, "valid providers:", "flixbus", "regiojet"} {
		if !strings.Contains(got.errText, want) {
			t.Errorf("error %q lacks %q", got.errText, want)
		}
	}
}

// TestSearchGroundFullJSONKeepsSingleRepeatLeg pins full JSON to original legs.
func TestSearchGroundFullJSONKeepsSingleRepeatLeg(t *testing.T) {
	routes := groundContractFixture(3) // row 0: Brno transfer; rows 1, 2: one leg
	routes[2].Legs[0].Provider = "cd"
	stubGroundRoutes(t, routes)
	got := structuredRoutes(t, callSearchGround(t, groundContractArgs))
	if legs, _ := got[0]["legs"].([]any); len(legs) != 2 {
		t.Errorf("two-leg route legs = %v, want both kept", got[0]["legs"])
	}
	if legs, _ := got[1]["legs"].([]any); len(legs) != 1 {
		t.Errorf("single repeat leg lost: %v", got[1]["legs"])
	}
	if legs, _ := got[2]["legs"].([]any); len(legs) != 1 {
		t.Errorf("single leg with another provider = %v, want it kept", got[2]["legs"])
	}
}

// TestSearchGroundOversizeGuardKeepsBudget pins the size guard: when 20 rows
// still overflow the budget, the lowest-ranked rows go until the result fits,
// and the summary says the result was trimmed to fit.
func TestSearchGroundOversizeGuardKeepsBudget(t *testing.T) {
	fixture := groundContractFixture(53)
	for i := range fixture {
		fixture[i].BookingURL += "&ctx=" + strings.Repeat("x", 12_000)
	}
	stubGroundRoutes(t, fixture)
	got := callSearchGround(t, groundContractArgs)
	if got.isError {
		t.Fatalf("isError: %s", got.errText)
	}
	if got.size > 200_000 {
		t.Errorf("tools/call result = %d bytes, want at most 200000", got.size)
	}
	routes := structuredRoutes(t, got)
	if len(routes) == 0 || len(routes) >= 20 {
		t.Fatalf("routes = %d, want the guard to keep between 1 and 19", len(routes))
	}
	for i, u := range routeURLs(routes) {
		if u != fixture[i].BookingURL {
			t.Errorf("route %d is not fixture row %d; the guard must drop from the bottom", i, i)
		}
	}
	if c, _ := got.structured["count"].(float64); int(c) != len(routes) {
		t.Errorf("count = %v, want %d", got.structured["count"], len(routes))
	}
	if tc, _ := got.structured["total_count"].(float64); tc != 53 {
		t.Errorf("total_count = %v, want 53", got.structured["total_count"])
	}
	if got.userText == "" || strings.Contains(got.userText, "50 KB") {
		t.Errorf("summary should report the retained result without old budget wording:\n%s", got.userText)
	}
}

// TestSearchGroundEmptySuccessKeepsRoutesArray pins routes as an array: a
// successful search with no rows left serializes [] and never null.
func TestSearchGroundEmptySuccessKeepsRoutesArray(t *testing.T) {
	stubGroundRoutes(t, nil)
	got := callSearchGround(t, groundContractArgs)
	if got.isError {
		t.Fatalf("isError: %s", got.errText)
	}
	if r, ok := got.structured["routes"].([]any); !ok || len(r) != 0 {
		t.Errorf("structured routes = %#v, want an empty array", got.structured["routes"])
	}
}

// TestSearchGroundRouteSchemaCoversCompactRoute pins the route schema to what
// the route renderer returns: every top-level key is declared, and the
// confidence object includes all available fields.
func TestSearchGroundRouteSchemaCoversCompactRoute(t *testing.T) {
	seats := 3
	r := groundContractFixture(1)[0] // two legs, one source, confidence
	r.Direction, r.PriceMax, r.SeatsLeft, r.Savings = "outbound", 30, &seats, 4
	r.SeaState = &models.SeaState{WaveHeight: 0.8, Label: "calm"}
	r.Sources = append(r.Sources, models.PriceSource{Provider: "omio", Price: 23, Currency: "EUR", Provenance: models.PriceEstimated})
	raw, err := json.Marshal((groundDisplayOptions{}).route(r))
	if err != nil {
		t.Fatal(err)
	}
	var route map[string]any
	if err := json.Unmarshal(raw, &route); err != nil {
		t.Fatal(err)
	}
	props := groundRoutesOutputSchema().(map[string]interface{})["items"].(map[string]interface{})["properties"].(map[string]interface{})
	for _, k := range sortedKeys(route) {
		if _, ok := props[k]; !ok {
			t.Errorf("compact route key %q is missing from the route schema", k)
		}
	}
	conf, _ := props["confidence"].(map[string]interface{})
	confProps, _ := conf["properties"].(map[string]interface{})
	if got, want := sortedKeys(confProps), []string{"basis", "freshness", "label", "rated", "score", "signals"}; !slices.Equal(got, want) {
		t.Errorf("confidence schema keys = %v, want %v", got, want)
	}
}
