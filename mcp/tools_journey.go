package mcp

import (
	"context"
	"fmt"
	"time"

	"github.com/MikkoParkkola/trvl/internal/calendar"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/transfer"
	"github.com/MikkoParkkola/trvl/internal/trip"
)

// journeyTransferSearch is a test seam over the home->airport ground search so
// the default suite stays deterministic (no live network). Production points at
// trip.SearchAirportTransfers, which already resolves airport codes to cities
// and merges transit + ground providers + a taxi estimate.
var journeyTransferSearch = trip.SearchAirportTransfers

// planJourneyTool supplies the contract for travel discovery. The two
// ways to specify the ground leg are conditional, so explain them on both
// sides of the choice in the flat input schema that describe exposes.
func planJourneyTool() ToolDef {
	return ToolDef{
		Name:        "plan_journey",
		Title:       "Plan Departure for the Airport",
		Description: "Calculate when to leave for a flight, including travel time and airport buffers. Supply origin for a transfer search or both ground_minutes and ground_mode for a known route. Optionally return an iCalendar reminder.",
		InputSchema: InputSchema{
			Type:     "object",
			Required: []string{"airport_code", "date", "departure_time"},
			Properties: map[string]Property{
				"airport_code":     {Type: "string", Description: "Departure airport IATA code, such as HEL."},
				"date":             {Type: "string", Description: "Local flight departure date in YYYY-MM-DD format."},
				"departure_time":   {Type: "string", Description: "Scheduled local departure time in 24-hour HH:MM format."},
				"international":    {Type: "boolean", Description: "Use the international airport buffer by default. Set false for a domestic flight."},
				"origin":           {Type: "string", Description: "Starting location for a transfer search. Required unless both ground_minutes and ground_mode are supplied."},
				"ground_minutes":   {Type: "integer", Description: "Positive transfer duration in minutes. Supply with ground_mode to skip the search from origin."},
				"ground_mode":      {Type: "string", Description: "Transfer mode such as train, metro, bus or taxi. Supply with ground_minutes or use origin for automatic selection."},
				"ground_label":     {Type: "string", Description: "Optional route label to display in the timeline."},
				"origin_walk_min":  {Type: "integer", Description: "Additional minutes walking to the first stop, default 0. Exclude time already counted in ground_minutes."},
				"as_ics":           {Type: "boolean", Description: "Return an iCalendar event as text for manual import. Defaults to false."},
				"reminder_minutes": {Type: "integer", Description: "Minutes before leaving to trigger the reminder when as_ics is true, default 30."},
			},
		},
		OutputSchema: map[string]any{
			"type":     "object",
			"required": []string{"leave_home_by", "steps", "airport_buffer_minutes", "assumptions", "confidence"},
			"properties": map[string]any{
				"leave_home_by": schemaStringDesc("Local time in HH:MM format. Early flights may require leaving the previous day."),
				"steps": schemaArray(map[string]any{
					"type":       "object",
					"properties": map[string]any{"time": schemaString(), "text": schemaString()},
					"required":   []string{"time", "text"},
				}),
				"airport_buffer_minutes": schemaInt(),
				"assumptions":            schemaStringArray(),
				"confidence":             schemaStringDesc("High, medium or low confidence in the transfer and airport buffers."),
				"fallback":               schemaString(),
				"ics":                    schemaStringDesc("Optional iCalendar event with a reminder."),
				"ground_comparison":      schemaObject(),
			},
		},
		Annotations: &ToolAnnotations{Title: "Plan Departure for the Airport", ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: true},
	}
}

// handleJourney exposes the Leave-By Scheduler: given a flight departure and how
// the traveller reaches the airport, it answers "when do I leave home to be
// comfortably (not last-minute) at the gate?" with a grounded, conservative
// timeline. It is a smart capability reachable via the `travel` router intent
// `plan_journey`; it is deliberately NOT advertised as a compatibility alias
// (it is a capability, not a legacy tool name).
//
// Ground leg: pass ground_minutes + ground_mode explicitly (from a transfer
// search), OR pass origin to auto-compute the home->airport leg — when origin is
// set and no explicit ground option is given, plan_journey searches the leg,
// returns the full comparison card (so the traveller can still choose), and
// schedules from the best-value option.
func handleJourney(ctx context.Context, args map[string]any, elicit ElicitFunc, sampling SamplingFunc, progress ProgressFunc) ([]ContentBlock, interface{}, error) {
	airport := argString(args, "airport_code")
	date := argString(args, "date")
	depTime := argString(args, "departure_time")
	if airport == "" || date == "" || depTime == "" {
		return nil, nil, fmt.Errorf("airport_code, date, and departure_time are required")
	}
	groundMin := argInt(args, "ground_minutes", 0)
	groundMode := argString(args, "ground_mode")
	groundLabel := argString(args, "ground_label")

	// Auto-stitch the home->airport leg (B.1-phase2) when an origin is given and
	// no explicit ground option was passed.
	var comparison *models.TransferComparison
	if origin := argString(args, "origin"); origin != "" && (groundMin <= 0 || groundMode == "") {
		res, serr := journeyTransferSearch(ctx, trip.AirportTransferInput{
			AirportCode: airport,
			Destination: origin,
			Date:        date,
			Currency:    argString(args, "currency"),
		})
		if serr == nil && res != nil && res.Success && len(res.Routes) > 0 {
			card := transfer.BuildOptions(res.Routes, airport, origin, airport)
			comparison = &card
			if best := pickScheduledOption(card); best != nil {
				groundMin = best.DoorToDoorMin
				groundMode = best.Mode
				if groundLabel == "" {
					groundLabel = best.Label
				}
			}
		}
	}

	if groundMin <= 0 || groundMode == "" {
		return nil, nil, fmt.Errorf("provide ground_minutes (>0) + ground_mode from a transfer search, or pass origin to auto-compute the home-to-airport leg")
	}

	departure, err := time.Parse("2006-01-02 15:04", date+" "+depTime)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid date or departure_time (date as 4-digit-year-month-day, time as HH:MM): %w", err)
	}

	intl := argBool(args, "international", true)
	schedule := transfer.BuildSchedule(transfer.ScheduleInput{
		DepartureLocal: departure,
		AirportCode:    airport,
		International:  intl,
		GroundMinutes:  groundMin,
		GroundMode:     groundMode,
		OriginWalkMin:  argInt(args, "origin_walk_min", 0),
		GroundLabel:    groundLabel,
	})

	summary := fmt.Sprintf("Leave home by %s to reach %s comfortably for your %s departure (confidence: %s).",
		schedule.LeaveHomeBy, airport, depTime, schedule.Confidence)
	for _, row := range schedule.Steps {
		summary += fmt.Sprintf("\n  %s  %s", row.Time, row.Text)
	}
	if len(schedule.Assumptions) > 0 {
		summary += "\n\nAssumptions: "
		for i, a := range schedule.Assumptions {
			if i > 0 {
				summary += "; "
			}
			summary += a
		}
	}
	if comparison != nil && len(comparison.Options) > 1 {
		summary += "\n\nGround leg scheduled with the best-value option; the full comparison is attached so you can choose another."
	}

	// Optional calendar handoff (F.1): when as_ics is set, attach an iCalendar
	// "Leave home" event with a reminder alarm so the user can drop it straight
	// into Apple/Google/Outlook. Additive — does not change the default output.
	var ics string
	if argBool(args, "as_ics", false) {
		if out, icsErr := calendar.ScheduleICS(calendar.ScheduleICSInput{
			Date:          date,
			AirportCode:   airport,
			DepartureTime: depTime,
			ReminderMin:   argInt(args, "reminder_minutes", 30),
			Schedule:      schedule,
		}); icsErr == nil {
			ics = out
		}
	}

	// Emit the human summary plus an assistant-facing JSON block of the same
	// structured payload returned as structuredContent, so content-block-only
	// clients still receive the data (not just a placeholder string).
	if ics != "" || comparison != nil {
		resp := journeyResponse{ScheduleTimeline: schedule, ICS: ics, GroundComparison: comparison}
		content, err := buildAnnotatedContentBlocks(summary, resp)
		if err != nil {
			return nil, nil, err
		}
		return content, resp, nil
	}
	content, err := buildAnnotatedContentBlocks(summary, schedule)
	if err != nil {
		return nil, nil, err
	}
	return content, schedule, nil
}

// pickScheduledOption chooses the default ground option to schedule from: the
// best-value mode when labelled, else the first option. The full card is still
// returned so the traveller can re-run with a specific mode.
func pickScheduledOption(card models.TransferComparison) *models.TransferOption {
	if len(card.Options) == 0 {
		return nil
	}
	if card.BestValue != "" {
		for i := range card.Options {
			if card.Options[i].Mode == card.BestValue {
				return &card.Options[i]
			}
		}
	}
	return &card.Options[0]
}

// journeyResponse wraps the schedule with an optional iCalendar export and the
// optional auto-computed home->airport comparison card.
type journeyResponse struct {
	models.ScheduleTimeline
	ICS              string                     `json:"ics,omitempty"`
	GroundComparison *models.TransferComparison `json:"ground_comparison,omitempty"`
}
