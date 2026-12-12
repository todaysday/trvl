package mcp

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
)

// Splits are comparisons of independent bookings. Never add a combination
// to the exact-stay offer ledger or imply that the two bookings are held.
type splitStay struct {
	Segments     [2]splitSegment `json:"segments"`
	MoveDate     string          `json:"move_date"`
	Distance     *float64        `json:"move_distance_km,omitempty"`
	Currency     string          `json:"currency"`
	StaySubtotal float64         `json:"stay_subtotal"`
	MoveCost     *float64        `json:"move_cost,omitempty"`
	KnownTotal   float64         `json:"known_total"`
	TotalPrice   float64         `json:"total_price,omitempty"`
	Baseline     float64         `json:"single_stay_total,omitempty"`
	Savings      *float64        `json:"savings,omitempty"`
	Warnings     []string        `json:"warnings,omitempty"`
}

type splitStaySearch struct {
	Pivot      string `json:"searched_move_date,omitempty"`
	Searches   int    `json:"extra_searches"`
	Incomplete int    `json:"incomplete_searches,omitempty"`
	Eligible   int    `json:"shortlisted"`
	Notice     string `json:"notice"`
}

type splitOptions struct {
	enabled                 bool
	minNights               int
	exclude                 map[string]bool
	cost                    *float64
	maxDistance, minSavings float64
}

func addSplitInputs(props map[string]Property) {
	props["max_moves"] = Property{Type: "integer", Description: "0 (default) or 1. Pair contiguous stays and check one move date with two additional one-page searches. Results in split_stays are separate bookings."}
	props["min_segment_nights"] = Property{Type: "integer", Description: "Minimum length of each stay (default 1)."}
	props["exclude_move_dates"] = Property{Type: "array", Items: &Property{Type: "string"}, Description: "Forbidden move dates, YYYY-MM-DD."}
	props["max_move_distance_km"] = Property{Type: "number", Description: "Maximum straight-line distance between properties. Positive values require both coordinates."}
	props["move_cost"] = Property{Type: "number", Description: "Known whole-party moving cost in the search currency, including transport. Omit if unknown. Use 0 only if free."}
	props["min_savings"] = Property{Type: "number", Description: "Minimum net savings against the cheapest checked complete single stay. A positive threshold requires explicit move_cost and complete amounts."}
}

func parseSplitOptions(args map[string]any) (splitOptions, error) {
	opt := splitOptions{minNights: 1, exclude: map[string]bool{}}
	moves := 0
	for key, ptr := range map[string]*int{"max_moves": &moves, "min_segment_nights": &opt.minNights} {
		if _, ok := args[key]; !ok {
			continue
		}
		n := argInt(args, key, -1)
		if n < 0 || argFloat(args, key, -1) != float64(n) {
			return opt, fmt.Errorf("%s must be a nonnegative integer", key)
		}
		*ptr = n
	}
	if moves > 1 || opt.minNights < 1 {
		return opt, fmt.Errorf("max_moves must be 0 or 1 and min_segment_nights must be positive")
	}
	opt.enabled = moves == 1
	if opt.enabled && argBool(args, "reverify_only", false) {
		return opt, fmt.Errorf("max_moves=1 applies to discovery only")
	}
	if raw, ok := args["exclude_move_dates"]; ok {
		data, err := json.Marshal(raw)
		var dates []string
		if err != nil || json.Unmarshal(data, &dates) != nil || dates == nil {
			return opt, fmt.Errorf("exclude_move_dates must be an array of dates")
		}
		for _, date := range dates {
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				return opt, fmt.Errorf("invalid exclude_move_dates value %q", date)
			}
			opt.exclude[date] = true
		}
	}
	for _, key := range []string{"move_cost", "min_savings", "max_move_distance_km"} {
		if _, ok := args[key]; !ok {
			continue
		}
		n := argFloat(args, key, -1)
		if n < 0 || math.IsNaN(n) || n > math.MaxFloat64/100 {
			return opt, fmt.Errorf("%s must be a nonnegative number", key)
		}
		switch key {
		case "move_cost":
			opt.cost = &n
		case "min_savings":
			opt.minSavings = n
		case "max_move_distance_km":
			opt.maxDistance = n
		}
	}
	return opt, nil
}

func (o splitOptions) validMove(n models.AccommodationNeed, date string) bool {
	if date <= n.CheckIn || date >= n.CheckOut || o.exclude[date] {
		return false
	}
	_, err := time.Parse(time.DateOnly, date)
	return err == nil && stayNights(n.CheckIn, date) >= o.minNights && stayNights(date, n.CheckOut) >= o.minNights
}

// Prefer a boundary that needs a missing half. Otherwise use the allowed
// date closest to the midpoint. Existing pairs on other dates still qualify.
func (o splitOptions) pivot(n models.AccommodationNeed, partial []splitSegment) string {
	start, _ := time.Parse(time.DateOnly, n.CheckIn)
	nights := stayNights(n.CheckIn, n.CheckOut)
	boundaries := map[string]int{}
	for _, s := range partial {
		if s.CheckIn == n.CheckIn {
			boundaries[s.CheckOut] |= 1
		}
		if s.CheckOut == n.CheckOut {
			boundaries[s.CheckIn] |= 2
		}
	}
	best, rank, distance := "", 0, nights+1
	for i := o.minNights; i <= nights-o.minNights; i++ {
		date := start.AddDate(0, 0, i).Format(time.DateOnly)
		if !o.validMove(n, date) {
			continue
		}
		r := 1
		switch boundaries[date] {
		case 1, 2:
			r = 3
		case 3:
			r = 2
		}
		d := max(nights-2*i, 2*i-nights)
		if r > rank || r == rank && d < distance {
			best, rank, distance = date, r, d
		}
	}
	return best
}

func (o splitOptions) start(ctx context.Context, req hotelSearchRequest, need models.AccommodationNeed, result *models.HotelSearchResult, monthlyLimit int) func(*accommodationSearchResponse, []models.AccommodationOffer) {
	if !o.enabled {
		return nil
	}
	stats := &splitStaySearch{Notice: "Existing partial stays plus at most one additional move date. Book each segment separately. Missing fees and moving costs can increase known_total. Savings require complete costs."}
	need.Currency = firstNonEmpty(need.Currency, "USD")
	var partial []splitSegment
	meta := result.SearchMetadata
	if c, ok := ctx.Value(captureKey{}).(*searchCapture); ok && c.openbnb != nil {
		meta = c.openbnb
	}
	if meta != nil {
		for _, h := range meta.Alternatives {
			partial = append(partial, splitOpenBNB(h, need, req.Options, true)...)
		}
	}
	stats.Pivot = o.pivot(need, partial)
	var wg sync.WaitGroup
	var segments [2][]splitSegment
	var incomplete [2]bool
	if stats.Pivot != "" && ctx.Err() == nil {
		stats.Searches = 2
		for i := range 2 {
			side := req
			if i == 0 {
				side.CheckOut = stats.Pivot
			} else {
				side.CheckIn = stats.Pivot
			}
			wg.Go(func() {
				child, cancel := context.WithTimeout(ctx, 45*time.Second)
				defer cancel()
				segments[i], incomplete[i] = searchSplitSegment(child, side, need, monthlyLimit)
			})
		}
	}
	return func(resp *accommodationSearchResponse, offers []models.AccommodationOffer) {
		wg.Wait()
		for i, rows := range segments {
			partial = append(partial, rows...)
			if incomplete[i] {
				stats.Incomplete++
			}
		}
		baseline := splitBaseline(offers, resp.MonthlyAlternatives, need, req.Options)
		plans := o.pair(need, partial, baseline)
		stats.Eligible = len(plans)
		resp.SplitStaySearch = stats
		resp.SplitStays = plans
	}
}

func (o splitOptions) pair(need models.AccommodationNeed, rows []splitSegment, baseline float64) []splitStay {
	right := map[string][]splitSegment{}
	for _, s := range rows {
		if s.CheckOut == need.CheckOut && o.validMove(need, s.CheckIn) {
			right[s.CheckIn] = append(right[s.CheckIn], s)
		}
	}
	// Keep only three best distinct property pairs. Avoid retaining a
	// Cartesian product of rates for popular properties in memory.
	better := func(a, b splitStay) int {
		return cmp.Or(cmp.Compare(len(a.Warnings), len(b.Warnings)), cmp.Compare(a.KnownTotal, b.KnownTotal), strings.Compare(a.MoveDate, b.MoveDate))
	}
	var plans []splitStay
	for _, a := range rows {
		if a.CheckIn != need.CheckIn || !o.validMove(need, a.CheckOut) {
			continue
		}
		for _, b := range right[a.CheckOut] {
			if a.Currency != b.Currency || a.Currency != need.Currency || a.Amount <= 0 || b.Amount <= 0 || sameSplitProperty(a, b) {
				continue
			}
			p := splitStay{Segments: [2]splitSegment{a, b}, Currency: a.Currency, MoveDate: a.CheckOut, MoveCost: o.cost, StaySubtotal: rentalAmount(a.expense() + b.expense())}
			if hasSplitCoords(a.hotel) && hasSplitCoords(b.hotel) {
				km := hotels.Haversine(a.hotel.Lat, a.hotel.Lon, b.hotel.Lat, b.hotel.Lon)
				if o.maxDistance > 0 && km > o.maxDistance {
					continue
				}
				d := math.Round(km*1000) / 1000
				p.Distance = &d
			} else if o.maxDistance > 0 {
				continue
			}
			p.KnownTotal = p.StaySubtotal
			if o.cost == nil {
				p.Warnings = append(p.Warnings, "move_cost_unknown")
			} else {
				p.KnownTotal = rentalAmount(p.KnownTotal + *o.cost)
			}
			if need.MaxTotalPrice > 0 && p.KnownTotal > need.MaxTotalPrice {
				continue
			}
			if !a.Confirmed || !b.Confirmed {
				p.Warnings = append(p.Warnings, "verify_segment_prices_and_mandatory_fees")
			}
			if len(p.Warnings) == 0 {
				p.TotalPrice = p.KnownTotal
				if baseline > 0 {
					s := rentalAmount(baseline - p.TotalPrice)
					p.Baseline = baseline
					p.Savings = &s
				}
			}
			if o.minSavings > 0 && (p.Savings == nil || *p.Savings < o.minSavings) {
				continue
			}
			if len(plans) == 3 && better(p, plans[2]) >= 0 {
				continue
			}
			duplicate := slices.IndexFunc(plans, func(other splitStay) bool {
				return p.MoveDate == other.MoveDate && sameSplitProperty(a, other.Segments[0]) && sameSplitProperty(b, other.Segments[1])
			})
			if duplicate >= 0 {
				if better(p, plans[duplicate]) >= 0 {
					continue
				}
				plans[duplicate] = p
			} else {
				plans = append(plans, p)
			}
			slices.SortStableFunc(plans, better)
			if len(plans) > 3 {
				plans = plans[:3]
			}
		}
	}
	return plans
}

func splitSummary(summary string, resp accommodationSearchResponse) string {
	if resp.SplitStaySearch == nil {
		return summary
	}
	if len(resp.SplitStays) > 0 {
		if resp.TotalAvailable == 0 {
			summary = "No full-stay candidate was confirmed."
		}
		return summary + fmt.Sprintf(" See split_stays for %d one-move options. Check each segment separately. Only total_price includes verified fees and supplied moving costs.", len(resp.SplitStays))
	}
	if resp.SplitStaySearch.Eligible > 0 {
		return summary + " Split stays were omitted to fit the reply budget."
	}
	return summary + " No one-move combination was established in the checked windows."
}

func splitStaySchema() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{
		"move_date": schemaString(), "currency": schemaString(), "move_cost": schemaNum(), "move_distance_km": schemaNum(),
		"stay_subtotal": schemaNum(), "known_total": schemaNum(), "total_price": schemaNum(), "single_stay_total": schemaNum(), "savings": schemaNum(), "warnings": schemaStringArray(),
		"segments": schemaArray(map[string]any{"type": "object", "properties": map[string]any{
			"name": schemaString(), "room": schemaString(), "source": schemaString(), "source_refs": schemaArray(sourceReferenceSchema()), "detail_params": schemaObject(),
			"check_in": schemaString(), "check_out": schemaString(), "nights": schemaInt(), "currency": schemaString(), "quoted_total": schemaNum(),
			"booking_url": schemaString(), "taxes_fees_included": schemaBool(), "full_cost_confirmed": schemaBool(), "deposit": schemaNum(), "deposit_refundable": schemaBool(), "deposit_estimated": schemaBool(), "taxes_and_fees": schemaNum(),
			"cancellation_policy": schemaString(), "refundable": schemaBool(), "free_cancellation": schemaBool(),
		}}),
	}}
}
