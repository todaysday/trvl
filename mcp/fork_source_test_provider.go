package mcp

import (
	"context"
	"fmt"
	"time"

	"github.com/MikkoParkkola/trvl/internal/logredact"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

func testForkProvider(ctx context.Context, id string, args map[string]any) ([]ContentBlock, interface{}, error) {
	date := time.Now().AddDate(0, 0, 30).Format("2006-01-02")
	checkIn, checkOut := argString(args, "checkin"), argString(args, "checkout")
	if checkIn == "" {
		checkIn = date
	}
	if checkOut == "" {
		parsed, err := time.Parse("2006-01-02", checkIn)
		if err != nil {
			return nil, nil, fmt.Errorf("test_provider: invalid checkin date")
		}
		checkOut = parsed.AddDate(0, 0, 1).Format("2006-01-02")
	}
	origin, destination := argString(args, "origin"), argString(args, "destination")
	var status models.ProviderStatus
	switch id {
	case "virail", "12go":
		if origin == "" {
			origin = "Bangkok"
		}
		if destination == "" {
			destination = "Pattaya"
		}
		_, status = travelmcp.SearchGround(ctx, id, travelmcp.GroundRequest{From: origin, To: destination, Date: checkIn, Adults: 1, Currency: "USD"})
	case "go2trip":
		if origin == "" {
			origin = "BKK"
		}
		if destination == "" {
			destination = "SIN"
		}
		_, status = travelmcp.SearchFlights(ctx, id, travelmcp.FlightRequest{Origin: origin, Destination: destination, Date: checkIn, Adults: 1, Currency: "USD"})
	default:
		location := argString(args, "location")
		if location == "" {
			location = "Bangkok"
		}
		_, status = travelmcp.SearchHotels(ctx, id, travelmcp.HotelRequest{Location: location, CheckIn: checkIn, CheckOut: checkOut, Adults: 2, Rooms: 1, Currency: "USD", MaxPages: 1, Limit: 1})
	}
	result := map[string]any{"id": id, "status": status.Status, "results_count": status.Results, "error": logredact.Text(status.Error), "success": status.Status == models.StatusOK}
	content, err := buildAnnotatedContentBlocks(fmt.Sprintf("Provider %s: %s (%d results).", id, status.Status, status.Results), result)
	return content, result, err
}
