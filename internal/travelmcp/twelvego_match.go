package travelmcp

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// 12Go can regroup fares under a new trip ID. A trip_key alone is unsafe:
// Starlite uses the same key on both the morning and evening departures.
// Keep the extra identifiers local to the fragment of a direct ferry fare.
var twelveGoRoutePattern = regexp.MustCompile(`^ferry(?:\.[1-9][0-9]{0,18}){4}$`)

func twelveGoRouteIdentity(t twelveGoTrip, o twelveGoOption) string {
	if len(t.Modes) != 1 || transportMode(t.Modes[0]) != "ferry" ||
		len(t.Operators) != 1 || t.Operators[0].ID <= 0 || t.From.ID <= 0 || t.To.ID <= 0 ||
		t.From.ID == t.To.ID || o.Class.ID <= 0 || strings.TrimSpace(o.Class.Name) == "" {
		return ""
	}
	return fmt.Sprintf("ferry.%d.%d.%d.%d", t.From.ID, t.To.ID, t.Operators[0].ID, o.Class.ID)
}

func twelveGoStamp(stamp string) string {
	// Both minute and second precision occur in the public references.
	if len(stamp) == len("2006-01-02 15:04") {
		return stamp + ":00"
	}
	return stamp
}

func matchTwelveGoFare(trips []twelveGoTrip, id string, key url.Values) (*twelveGoTrip, *twelveGoOption, error) {
	route := key.Get("route")
	hasOriginal := slices.ContainsFunc(trips, func(t twelveGoTrip) bool { return t.ID == id })
	var found *twelveGoTrip
	var match *twelveGoOption
	var hasKey, hasTimes, hasClass bool
	class := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	for i := range trips {
		t := &trips[i]
		// Never switch IDs if the original group still exists or if a
		// legacy reference lacks the precise boarding and fare identifiers.
		if t.ID == "" || t.ID != id && (hasOriginal || route == "") {
			continue
		}
		for j := range t.Options {
			o := &t.Options[j]
			if o.Key != key.Get("key") {
				continue
			}
			hasKey = true
			if twelveGoStamp(o.Departure) != twelveGoStamp(key.Get("departure")) ||
				twelveGoStamp(o.Arrival) != twelveGoStamp(key.Get("arrival")) {
				continue
			}
			hasTimes = true
			if !strings.EqualFold(class(o.Class.Name), class(key.Get("class"))) {
				continue
			}
			hasClass = true
			if route != "" && twelveGoRouteIdentity(*t, *o) != route {
				continue
			}
			if match != nil {
				return nil, nil, errors.New("12go returned an ambiguous fare. No alternate trip was used")
			}
			found, match = t, o
		}
	}
	if match != nil {
		return found, match, nil
	}
	reason := "trip ID is absent"
	switch {
	case hasClass:
		reason = "stops, carrier, mode or fare class ID changed"
	case hasTimes:
		reason = "fare class changed"
	case hasKey:
		reason = "departure or arrival changed"
	case hasOriginal:
		reason = "original fare key is absent"
	}
	return nil, nil, fmt.Errorf("12go could not confirm the original fare (%s). No alternate trip was used", reason)
}
