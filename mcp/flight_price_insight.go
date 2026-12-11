package mcp

import (
	"context"
	"fmt"

	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func flightPriceInsightTool() ToolDef {
	return ToolDef{
		Name: "get_flight_price_insight", Title: "Read stored flight price history",
		Description: "Read PriceWin's stored price assessment for one departure day and one adult. Historical data only, not a live fare or prediction. A null insight means insufficient stored data.",
		InputSchema: InputSchema{Type: "object", Properties: map[string]Property{
			"origin":         {Type: "string", Description: "Departure airport IATA code or known city."},
			"destination":    {Type: "string", Description: "Arrival airport IATA code or known city."},
			"departure_date": {Type: "string", Description: "Departure date YYYY-MM-DD. Historical dates are accepted."},
			"cabin_class":    {Type: "string", Description: "economy (default), premium_economy, business or first."},
		}, Required: []string{"origin", "destination", "departure_date"}},
		OutputSchema: map[string]any{"type": "object", "properties": map[string]any{
			"source": schemaString(), "origin": schemaString(), "destination": schemaString(), "departure_date": schemaString(),
			"cabin": schemaString(), "data_kind": schemaString(), "price_basis": schemaString(), "live_price_verified": schemaBool(),
			"insight": map[string]any{"type": []string{"object", "null"}}, "source_result": schemaObject(), "notice": schemaString(),
		}},
		Annotations: &ToolAnnotations{ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: true},
	}
}

func handleFlightPriceInsight(ctx context.Context, args map[string]any, _ ElicitFunc, _ SamplingFunc, _ ProgressFunc) ([]ContentBlock, any, error) {
	selected, err := sourceArgs(args, sources.Flights)
	if err != nil {
		return nil, nil, err
	}
	ctx, _, err = sources.Bind(ctx, selected, sources.Flights)
	if err != nil {
		return nil, nil, err
	}
	if err := sources.Require(ctx, "pricewin"); err != nil {
		return nil, nil, fmt.Errorf("price insights are available only from the selected PriceWin source: %w", err)
	}
	origin, destination, err := validateOriginDest(args)
	if err != nil {
		return nil, nil, err
	}
	result, err := travelmcp.PriceWinFlightInsight(ctx, origin, destination, argString(args, "departure_date"), argString(args, "cabin_class"))
	if err != nil {
		return nil, nil, err
	}
	text := "Retrieved stored flight price history; no current fare or availability was checked."
	if result["insight"] == nil {
		text = "PriceWin has insufficient stored history for this day. This does not mean flights are unavailable."
	}
	content, err := buildAnnotatedContentBlocks(text, result)
	return content, result, err
}
