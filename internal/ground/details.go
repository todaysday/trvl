package ground

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

// DetailSupported describes a verified read-only endpoint, not an assumed
// ability to reprice a booking link. Each adapter requires the original ID and
// all public context needed to identify that particular trip or route segment.
func DetailSupported(ref models.SourceRef) bool {
	if ref.ID == "" || len(ref.ID) > 4096 || strings.IndexFunc(ref.ID, func(r rune) bool { return r < ' ' || r == 127 }) >= 0 {
		return false
	}
	switch ref.Source {
	case "12go":
		return travelmcp.TwelveGoDetailSupported(ref)
	case "transitous":
		return ref.Namespace == "motis_trip" && ref.Kind == "trip"
	case "swiss_transport":
		_, ok := swissTransportDetailQuery(ref)
		return ok
	case "regiojet":
		_, ok := regioJetDetailQuery(ref)
		return ok
	}
	return false
}

// TripDetails follows a direct reference or rechecks the original 12Go
// query with exact trip, timestamps and fare identity. No substitute is used.
// Verification flags describe only the data actually returned by that source;
// timetable/occupancy information is never treated as a ticket or seat quote.
func TripDetails(ctx context.Context, ref models.SourceRef) (map[string]any, error) {
	if !DetailSupported(ref) {
		return nil, fmt.Errorf("no verified ground detail endpoint for this reference")
	}
	if err := sources.Require(ctx, ref.Source); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	switch ref.Source {
	case "12go":
		return travelmcp.TwelveGoDetails(ctx, ref)
	case "swiss_transport":
		return swissTransportTripDetails(ctx, ref)
	case "regiojet":
		return regioJetTripDetails(ctx, ref)
	default:
		return transitousTripDetails(ctx, ref)
	}
}

// Contract: https://github.com/motis-project/motis/blob/master/openapi.yaml
// /trip with tripId, also verified against the deployed Transitous v1 API.
func transitousTripDetails(ctx context.Context, ref models.SourceRef) (map[string]any, error) {
	if err := transitousLimiter.Wait(ctx); err != nil {
		return nil, err
	}
	q := url.Values{"tripId": {ref.ID}, "detailedLegs": {"false"}}
	endpoint := "https://api.transitous.org/api/v1/trip?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "trvl/1.0 (https://github.com/todaysday/trvl)")
	resp, err := transitousClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("transitous trip details: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("transitous trip details: HTTP %d; no new route search was started", resp.StatusCode)
	}
	const limit = 8 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(b) > limit {
		return nil, fmt.Errorf("transitous trip details exceeded the response limit or could not be read")
	}
	var itinerary map[string]any
	if err := json.Unmarshal(b, &itinerary); err != nil {
		return nil, fmt.Errorf("transitous trip details: invalid JSON")
	}
	legs, _ := itinerary["legs"].([]any)
	matched := false
	for _, value := range legs {
		leg, _ := value.(map[string]any)
		if leg["tripId"] == ref.ID {
			matched = true
		}
	}
	if !matched {
		return nil, fmt.Errorf("transitous trip details did not identify the requested trip")
	}
	return map[string]any{
		"source": ref.Source, "trip_id": ref.ID, "scope": "vehicle_trip", "itinerary": itinerary,
		"schedule_checked": true, "availability_checked": false, "fare_checked": false,
		"fetched_at": time.Now().UTC().Format(time.RFC3339), "attribution_url": "https://transitous.org/sources/",
		"notice": "This is the full vehicle trip and may extend beyond the segment selected in search. Stops and any realtime/cancellation fields are source data. Seat availability, fares and ticket conditions were not checked.",
	}, nil
}
