package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/trip"
)

func TestHandleJourney_Success(t *testing.T) {
	args := map[string]any{
		"airport_code":    "HEL",
		"date":            "2026-07-18",
		"departure_time":  "09:40",
		"international":   true,
		"ground_minutes":  float64(30),
		"ground_mode":     "train",
		"origin_walk_min": float64(5),
		"ground_label":    "Train I to Helsinki Airport",
	}
	content, structured, err := handleJourney(context.Background(), args, nil, nil, nil)
	if err != nil {
		t.Fatalf("handleJourney error: %v", err)
	}
	if len(content) == 0 {
		t.Fatal("expected user-facing content")
	}

	data, _ := json.Marshal(structured)
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal schedule: %v", err)
	}
	if got["leave_home_by"] != "06:45" {
		t.Errorf("leave_home_by = %v, want 06:45 (HEL intl 120 buffer + 30 ground + 5 var + 5 walk + 15 safety)", got["leave_home_by"])
	}
	if got["confidence"] != "high" {
		t.Errorf("confidence = %v, want high", got["confidence"])
	}
}

func TestHandleJourney_RequiresGroundChoice(t *testing.T) {
	args := map[string]any{
		"airport_code":   "HEL",
		"date":           "2026-07-18",
		"departure_time": "09:40",
		// missing ground_minutes/ground_mode
	}
	if _, _, err := handleJourney(context.Background(), args, nil, nil, nil); err == nil {
		t.Fatal("expected error when ground option is missing")
	}
}

func TestHandleJourney_BadDate(t *testing.T) {
	args := map[string]any{
		"airport_code":   "HEL",
		"date":           "July 18",
		"departure_time": "09:40",
		"ground_minutes": float64(30),
		"ground_mode":    "train",
	}
	if _, _, err := handleJourney(context.Background(), args, nil, nil, nil); err == nil {
		t.Fatal("expected error on unparseable date")
	}
}

// TestPlanJourney_CallableViaIntent_NotAdvertised verifies plan_journey is a
// reachable capability (registered handler) but not part of the advertised
// legacy compatibility-alias surface in either mode.
// TestHandleJourney_AsICS verifies the calendar handoff: as_ics attaches an
// iCalendar leave-home event with a reminder alarm to the response.
func TestHandleJourney_AsICS(t *testing.T) {
	args := map[string]any{
		"airport_code":   "HEL",
		"date":           "2026-07-18",
		"departure_time": "09:40",
		"ground_minutes": float64(30),
		"ground_mode":    "train",
		"as_ics":         true,
	}
	_, structured, err := handleJourney(context.Background(), args, nil, nil, nil)
	if err != nil {
		t.Fatalf("handleJourney error: %v", err)
	}
	data, _ := json.Marshal(structured)
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	ics, ok := got["ics"].(string)
	if !ok || ics == "" {
		t.Fatalf("expected ics field in response, got %v", got["ics"])
	}
	if !strings.Contains(ics, "BEGIN:VALARM") || !strings.Contains(ics, "Leave home for HEL") {
		t.Errorf("ics missing leave-home event with alarm: %q", ics)
	}
}

func TestPlanJourney_CallableViaIntent_NotAdvertised(t *testing.T) {
	s := NewServer()
	if _, ok := s.handlers["plan_journey"]; !ok {
		t.Fatal("plan_journey handler must be registered (callable via travel intent)")
	}
	if toolRegistered(s.tools, "plan_journey") {
		t.Error("plan_journey must NOT be advertised in the default compact surface")
	}

	t.Setenv("TRVL_MCP_TOOL_MODE", "legacy")
	legacy := NewServer()
	if toolRegistered(legacy.tools, "plan_journey") {
		t.Error("plan_journey must NOT be advertised among the legacy compatibility aliases")
	}
}

// TestHandleJourney_AutoStitchOrigin verifies B.1-phase2: when origin is given
// and no explicit ground option, plan_journey searches the home->airport leg
// (stubbed seam), schedules from the best-value option, and returns the card.
func TestHandleJourney_AutoStitchOrigin(t *testing.T) {
	orig := journeyTransferSearch
	t.Cleanup(func() { journeyTransferSearch = orig })
	journeyTransferSearch = func(ctx context.Context, in trip.AirportTransferInput) (*trip.AirportTransferResult, error) {
		return &trip.AirportTransferResult{
			Success: true,
			Count:   2,
			Routes: []models.GroundRoute{
				{Provider: "train", Type: "train", Price: 4.10, Currency: "EUR", Duration: 33, Transfers: 0},
				{Provider: "taxi", Type: "taxi", Price: 55, Currency: "EUR", Duration: 28, Transfers: 0},
			},
		}, nil
	}

	args := map[string]any{
		"airport_code":   "HEL",
		"date":           "2026-07-18",
		"departure_time": "09:40",
		"origin":         "Espoo",
		// no ground_minutes/ground_mode — must be auto-computed
	}
	_, structured, err := handleJourney(context.Background(), args, nil, nil, nil)
	if err != nil {
		t.Fatalf("handleJourney auto-stitch error: %v", err)
	}
	data, _ := json.Marshal(structured)
	var got map[string]any
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got["leave_home_by"] == nil || got["leave_home_by"] == "" {
		t.Error("auto-stitched journey must produce a leave_home_by time")
	}
	if got["ground_comparison"] == nil {
		t.Error("auto-stitch must attach the home-to-airport comparison card")
	}
}

func TestHandleJourney_NoGroundNoOrigin_Errors(t *testing.T) {
	args := map[string]any{
		"airport_code":   "HEL",
		"date":           "2026-07-18",
		"departure_time": "09:40",
		// no ground option AND no origin
	}
	if _, _, err := handleJourney(context.Background(), args, nil, nil, nil); err == nil {
		t.Fatal("expected error when neither ground option nor origin is provided")
	}
}

func TestPlanJourneyDescribe(t *testing.T) {
	s := NewServer()
	called := stubTarget(t, s, "plan_journey")
	text, structured, failed := callTravel(t, s, map[string]any{"intent": "plan_journey", "action": "describe"})
	if failed || *called != nil || structured["dispatched_to"] != "plan_journey" {
		t.Fatalf("describe should return the journey contract without dispatch: %s", text)
	}
	result, _ := structured["result"].(map[string]any)
	raw, err := json.Marshal(result["input_schema"])
	if err != nil {
		t.Fatal(err)
	}
	var schema InputSchema
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	if strings.Join(schema.Required, ",") != "airport_code,date,departure_time" {
		t.Fatalf("wrong flight requirements %v", schema.Required)
	}
	for key, typ := range map[string]string{
		"airport_code": "string", "date": "string", "departure_time": "string",
		"international": "boolean", "origin": "string", "ground_minutes": "integer", "ground_mode": "string",
		"ground_label": "string", "origin_walk_min": "integer", "as_ics": "boolean", "reminder_minutes": "integer",
		"sources": "array",
	} {
		if p := schema.Properties[key]; p.Type != typ || p.Description == "" {
			t.Errorf("missing or invalid %s (%s): %+v", key, typ, p)
		}
	}
	if _, exists := schema.Properties["currency"]; exists {
		t.Error("journey transfer currency must be set by the server")
	}
	for _, phrase := range []string{"YYYY-MM-DD", "HH:MM", "both ground_minutes and ground_mode"} {
		if !strings.Contains(text, phrase) {
			t.Errorf("missing journey instructions %q in %s", phrase, text)
		}
	}
}

func TestPlanJourneyViaTravel(t *testing.T) {
	text, structured, failed := callTravel(t, NewServer(), map[string]any{
		"intent": "plan_journey", "params": map[string]any{
			"airport_code": "HEL", "date": "2027-02-09", "departure_time": "09:40",
			"ground_minutes": 30, "ground_mode": "train", "origin_walk_min": 5, "as_ics": true, "reminder_minutes": 45,
		},
	})
	result, _ := structured["result"].(map[string]any)
	ics, _ := result["ics"].(string)
	if failed || result["leave_home_by"] != "06:45" || !strings.Contains(ics, "-PT45M") || structured["unrecognized_params"] != nil {
		t.Fatalf("journey failed through travel: %s", text)
	}
}
