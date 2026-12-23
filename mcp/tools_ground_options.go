package mcp

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// Time windows use local station clocks, including overnight windows. Sorting
// instead uses instants where possible, with unresolved clocks kept separate.
type groundWindow struct{ after, before string }

func (w groundWindow) matches(value string) bool {
	if w == (groundWindow{}) {
		return true
	}
	value = strings.TrimSpace(value)
	if len(value) < 16 || groundLocalTime(value) == "~" {
		return false
	}
	hm := value[11:16]
	if w.before != "" && w.after > w.before {
		return hm >= w.after || hm <= w.before
	}
	return (w.after == "" || hm >= w.after) && (w.before == "" || hm <= w.before)
}

type groundDisplayOptions struct {
	from, to       *time.Location
	depart, arrive groundWindow
	transfers      map[string]float64
	adults         int
	currency       string
}

func parseGroundDisplayOptions(args map[string]any) (groundDisplayOptions, error) {
	o := groundDisplayOptions{adults: argInt(args, "adults", 1), currency: strings.ToUpper(argString(args, "currency"))}
	if o.currency == "" {
		o.currency = "EUR"
	}
	if _, set := args["max_price"]; set && argFloat(args, "max_price", -1) < 0 {
		return o, fmt.Errorf("max_price must be nonnegative")
	}
	if _, set := args["adults"]; set && (o.adults <= 0 || argFloat(args, "adults", -1) != float64(o.adults)) {
		return o, fmt.Errorf("adults must be a positive integer")
	}
	if _, set := args["fare_class"]; set && strings.TrimSpace(argString(args, "fare_class")) == "" {
		return o, fmt.Errorf("fare_class requires a carrier class name")
	}
	if raw, set := args["private_cabin_for_two"]; set {
		if _, ok := raw.(bool); !ok {
			return o, fmt.Errorf("private_cabin_for_two must be a boolean")
		}
	}
	if argBool(args, "private_cabin_for_two", false) && o.adults != 2 {
		return o, fmt.Errorf("private_cabin_for_two requires adults=2")
	}
	for key, target := range map[string]*string{"depart_after": &o.depart.after, "depart_before": &o.depart.before, "arrive_after": &o.arrive.after, "arrive_before": &o.arrive.before} {
		if _, ok := args[key]; ok {
			raw := argString(args, key)
			if _, err := time.Parse("15:04", raw); len(raw) != 5 || err != nil {
				return o, fmt.Errorf("%s must be HH:MM", key)
			}
			*target = raw
		}
	}
	for key, target := range map[string]**time.Location{"from_timezone": &o.from, "to_timezone": &o.to} {
		if _, ok := args[key]; ok {
			name := argString(args, key)
			loc, err := time.LoadLocation(name)
			if err != nil || name == "" || name == "Local" {
				return o, fmt.Errorf("%s must be an IANA time zone", key)
			}
			*target = loc
		}
	}
	if raw, ok := args["transfer_costs"]; ok {
		data, err := json.Marshal(raw)
		var costs map[string]*float64
		if err != nil || json.Unmarshal(data, &costs) != nil || len(costs) == 0 {
			return o, fmt.Errorf("transfer_costs must map provider names to whole-party amounts")
		}
		o.transfers = make(map[string]float64, len(costs))
		for id, n := range costs {
			id = strings.ToLower(strings.TrimSpace(id))
			_, repeated := o.transfers[id]
			if id == "" || repeated || n == nil || *n < 0 || *n > math.MaxFloat64/100 {
				return o, fmt.Errorf("transfer_costs needs unique providers with nonnegative amounts")
			}
			o.transfers[id] = *n
		}
	}
	return o, nil
}

// Localize naive source clocks only with an explicit station zone. Keep
// nonexistent or ambiguous DST clocks unresolved instead of guessing an offset.
func stationTime(raw string, zone *time.Location) string {
	if zone == nil {
		return raw
	}
	t, zoned, ok := parseGroundTime(raw)
	if !ok {
		return raw
	}
	if zoned {
		return t.In(zone).Format(time.RFC3339Nano)
	}
	local := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), zone)
	wall := func(v time.Time) string { return v.Format("2006-01-02T15:04:05.999999999") }
	if wall(local) != wall(t) {
		return raw
	}
	_, offset := local.Zone()
	for _, delta := range []time.Duration{-24 * time.Hour, 24 * time.Hour} {
		_, adjacent := local.Add(delta).Zone()
		if adjacent != offset && wall(local.Add(time.Duration(offset-adjacent)*time.Second)) == wall(t) {
			return raw
		}
	}
	return local.Format(time.RFC3339Nano)
}

func (o groundDisplayOptions) filter(rows []models.GroundRoute) []models.GroundRoute {
	if o.from == nil && o.to == nil && o.depart == (groundWindow{}) && o.arrive == (groundWindow{}) {
		return rows
	}
	out := make([]models.GroundRoute, 0, len(rows))
	for _, r := range rows {
		dep, arr := o.from, o.to
		if r.Direction == "inbound" {
			dep, arr = arr, dep
		}
		r.Departure.Time = stationTime(r.Departure.Time, dep)
		r.Arrival.Time = stationTime(r.Arrival.Time, arr)
		if o.depart.matches(r.Departure.Time) && o.arrive.matches(r.Arrival.Time) {
			out = append(out, r)
		}
	}
	return out
}

// This is a difference in local dates, not elapsed 24-hour periods.
func groundDayOffset(r models.GroundRoute) int {
	if len(r.Departure.Time) < 16 || len(r.Arrival.Time) < 16 {
		return 0
	}
	dep, de := time.Parse(time.DateOnly, r.Departure.Time[:10])
	arr, ae := time.Parse(time.DateOnly, r.Arrival.Time[:10])
	if de != nil || ae != nil {
		return 0
	}
	return int(arr.Sub(dep).Hours() / 24)
}

type groundRouteCost struct {
	Currency string   `json:"currency"`
	Adults   int      `json:"adults"`
	Fare     float64  `json:"party_fare,omitempty"`
	Transfer *float64 `json:"transfer_cost,omitempty"`
	Total    float64  `json:"total_with_transfers,omitempty"`
}

func (o groundDisplayOptions) cost(r models.GroundRoute) *groundRouteCost {
	provider := strings.ToLower(r.Provider)
	direction := r.Direction
	if direction == "" {
		direction = "outbound"
	}
	transfer, hasTransfer := o.transfers[direction+":"+provider]
	if !hasTransfer {
		transfer, hasTransfer = o.transfers[provider]
	}
	amount := r.ComparablePrice
	if amount <= 0 && strings.EqualFold(r.Currency, o.currency) {
		amount = r.Price
	}
	cost := groundRouteCost{Currency: o.currency, Adults: o.adults}
	if amount > 0 && r.PriceProvenance != models.PriceUnavailable && r.FareDate == "" {
		cost.Fare = math.Round(amount*float64(o.adults)*100) / 100
	}
	if hasTransfer {
		cost.Transfer = &transfer
		if cost.Fare > 0 {
			cost.Total = math.Round((cost.Fare+transfer)*100) / 100
		}
	}
	if !hasTransfer && cost.Fare == 0 {
		return nil
	}
	return &cost
}

func (o groundDisplayOptions) sort(rows []models.GroundRoute, order string) {
	if order != "total_cost" {
		sortGroundDisplay(rows, order, o.currency)
		return
	}
	// Require an explicit transfer amount (including an explicit zero).
	// Missing transfer or fare evidence must not win as a free connection.
	value := func(r models.GroundRoute) float64 {
		if c := o.cost(r); c != nil && c.Total > 0 {
			return c.Total
		}
		return math.Inf(1)
	}
	slices.SortStableFunc(rows, func(a, b models.GroundRoute) int {
		if a.Direction != b.Direction {
			return cmp.Compare(b.Direction, a.Direction)
		}
		return cmp.Compare(value(a), value(b))
	})
}

func (o groundDisplayOptions) route(r models.GroundRoute) groundRouteOut {
	if r.Legs == nil {
		r.Legs = []models.GroundLeg{}
	}
	out := groundRouteOut{GroundRoute: r}
	out.ArrivalDayOffset = groundDayOffset(r)
	if o.adults > 1 || len(o.transfers) > 0 {
		out.RouteCost = o.cost(r)
	}
	for _, raw := range []string{r.Departure.Time, r.Arrival.Time} {
		if _, zoned, ok := parseGroundTime(raw); ok && !zoned {
			out.TimezoneUnresolved = true
			break
		}
	}
	return out
}
