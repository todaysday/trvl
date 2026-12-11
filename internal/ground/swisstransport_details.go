package ground

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// /connections supplies journey.trip.id and its service day. Using the
// departure's calendar day instead would misidentify trips crossing midnight.
// Contract: https://transport.opendata.ch/docs.html#trip
type swissTransportTrip struct {
	ID   string `json:"id"`
	Date string `json:"date"`
}

func swissTransportTripRef(trip swissTransportTrip) (models.SourceRef, bool) {
	q := url.Values{"id": {trip.ID}, "date": {trip.Date}}
	ref := models.SourceRef{
		Source: "swiss_transport", Namespace: "swiss_transport_trip", Kind: "trip",
		ID: trip.ID, URL: swissTransportBase + "trip?" + q.Encode(),
	}
	return ref, DetailSupported(ref)
}

func swissTransportDetailQuery(ref models.SourceRef) (url.Values, bool) {
	if ref.Namespace != "swiss_transport_trip" || ref.Kind != "trip" {
		return nil, false
	}
	q, ok := groundDetailQuery(ref.URL, "transport.opendata.ch", "/v1/trip", "id", "date")
	if !ok || q.Get("id") != ref.ID {
		return nil, false
	}
	_, err := time.Parse(time.DateOnly, q.Get("date"))
	return q, err == nil
}

func swissTransportTripDetails(ctx context.Context, ref models.SourceRef) (map[string]any, error) {
	q, ok := swissTransportDetailQuery(ref)
	if !ok {
		return nil, fmt.Errorf("swiss_transport trip details require the original trip ID and service date")
	}
	body, err := swissTransportGet(ctx, "trip", q)
	if err != nil {
		return nil, err
	}
	var response struct {
		Trips []map[string]any `json:"trips"`
	}
	if err := json.Unmarshal(body, &response); err != nil {
		return nil, fmt.Errorf("swiss_transport trip details: invalid JSON")
	}
	// An ID lookup describes exactly one vehicle service on this day. Do not
	// accept a different train or silently keep extra search results.
	if len(response.Trips) != 1 {
		return nil, fmt.Errorf("swiss_transport trip details did not return exactly the requested trip on its service day")
	}
	journey := response.Trips[0]
	trip, _ := journey["trip"].(map[string]any)
	if trip["id"] != ref.ID || trip["date"] != q.Get("date") {
		return nil, fmt.Errorf("swiss_transport trip details did not identify the requested trip and service day")
	}
	stops, _ := journey["passList"].([]any)
	_, hasCancellation := journey["cancelled"].(bool)
	if len(stops) == 0 && !hasCancellation {
		return nil, fmt.Errorf("swiss_transport trip details contained neither stops nor cancellation status")
	}
	return map[string]any{
		"source": ref.Source, "trip_id": ref.ID, "service_date": q.Get("date"),
		"scope": "vehicle_trip", "journey": journey,
		"schedule_checked": true, "availability_checked": false, "fare_checked": false,
		"ticket_conditions_checked": false,
		"fetched_at":                time.Now().UTC().Format(time.RFC3339),
		"attribution":               "Timetable data: opentransportdata.swiss", "attribution_url": "https://opentransportdata.swiss/",
		"notice": "This is the complete vehicle trip on its original service day and may extend beyond the selected segment. Platforms, delays and cancellation status are source data when present. capacity1st/capacity2nd are occupancy forecasts, not available seats. Fares, seat availability and ticket conditions were not checked.",
	}, nil
}
