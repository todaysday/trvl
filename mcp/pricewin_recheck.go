package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/travelmcp"
)

var (
	recheckPriceWinHotel  = travelmcp.RecheckPriceWinHotel
	recheckPriceWinFlight = travelmcp.RecheckPriceWinFlight
)

func unknownPriceWinSeller(seller string) error {
	return fmt.Errorf("pricewin_seller %q does not match an original PriceWin seller in the selected sources. Use a seller from this result", seller)
}

func priceWinHotelSellerRef(ref models.SourceRef) bool {
	return ref.Source == "pricewin" && ref.Namespace != "" && ref.ID == "" && (ref.Kind == "" || ref.Kind == "seller_link") &&
		travelmcp.PriceWinSellerLink(ref.URL)
}

// Hotel redirect namespaces identify the seller. Flight references are
// unqualified URLs, so priceWinFlightDetails also checks the saved fares.
func priceWinSellerRefs(category sources.Category, refs []models.SourceRef, seller string) ([]models.SourceRef, error) {
	refs = slices.DeleteFunc(refs, func(ref models.SourceRef) bool {
		if category == sources.Flights {
			return ref.Source != "pricewin"
		}
		if ref.Kind == "quote" {
			return ref.Source != "pricewin" || !strings.EqualFold(ref.Namespace, "pricewin_"+seller)
		}
		return !priceWinHotelSellerRef(ref) || !strings.EqualFold(ref.Namespace, seller)
	})
	if len(refs) == 0 || category == sources.Hotels && !slices.ContainsFunc(refs, priceWinHotelSellerRef) {
		return nil, unknownPriceWinSeller(seller)
	}
	return refs, nil
}

// Only a server-captured search row can authorize replaying a named search.
// A standalone short link is not evidence of a property name or a trip.
func priceWinHotelSnapshot(body map[string]any, refs []models.SourceRef) *models.HotelResult {
	snap, _ := body["search_snapshot"].(map[string]any)
	name := firstNonEmpty(argString(snap, "property_name"), argString(snap, "name"))
	if name == "" || argString(snap, "location") == "" || !slices.ContainsFunc(refs, priceWinHotelSellerRef) {
		return nil
	}
	var h models.HotelResult
	b, err := json.Marshal(snap)
	if err != nil || json.Unmarshal(b, &h) != nil {
		return nil
	}
	h.Name, h.SourceRefs = name, nil
	for _, ref := range refs {
		if priceWinHotelSellerRef(ref) {
			h.SourceRefs = append(h.SourceRefs, ref)
		}
	}
	// discoveryRows omits a repeated headline URL or source reference.
	for i := range h.Sources {
		q := &h.Sources[i]
		if q.Provider != "pricewin" {
			continue
		}
		if q.BookingURL == "" {
			q.BookingURL = h.BookingURL
		}
		if len(q.SourceRefs) == 0 {
			for _, ref := range refs {
				if ref.Source == "pricewin" && ref.Kind == "quote" && ref.URL == q.BookingURL {
					q.SourceRefs = append(q.SourceRefs, ref)
				}
			}
		}
	}
	return &h
}

func priceWinHotelDetails(ctx context.Context, hotel *models.HotelResult, body, p map[string]any) (map[string]any, error) {
	ctx, err := sources.With(ctx, []string{"pricewin"})
	if err != nil {
		return nil, err
	}
	snap, _ := body["search_snapshot"].(map[string]any)
	return recheckPriceWinHotel(ctx, *hotel, travelmcp.HotelRequest{
		Location: argString(snap, "location"), CheckIn: argString(p, "check_in"), CheckOut: argString(p, "check_out"),
		Adults: argInt(p, "adults", 2), Rooms: argInt(p, "rooms", 1), ChildrenAges: argIntSlice(p, "children_ages"),
		Infants: argInt(p, "infants", 0), Pets: argInt(p, "pets", 0), Currency: sources.RequestUSD,
	})
}

func priceWinFlightDetails(ctx context.Context, refs []models.SourceRef, body map[string]any, seller string) ([]ContentBlock, any, error) {
	var f models.FlightResult
	b, err := json.Marshal(body["search_snapshot"])
	if err != nil || json.Unmarshal(b, &f) != nil || len(f.Legs) == 0 {
		return detailReply(body, "unsupported", "Use the original PriceWin one-way flight detail_id with force_refresh=true. No fare was rechecked.", nil)
	}
	if seller != "" {
		f.Sources = slices.DeleteFunc(f.Sources, func(q models.PriceSource) bool {
			return q.Provider != "pricewin" || !strings.EqualFold(q.Seller, seller)
		})
		refs = slices.DeleteFunc(refs, func(r models.SourceRef) bool {
			return r.Source != "pricewin" || !slices.ContainsFunc(f.Sources, func(q models.PriceSource) bool {
				return q.BookingURL != "" && q.BookingURL == r.URL
			})
		})
		if len(refs) == 0 {
			return nil, nil, unknownPriceWinSeller(seller)
		}
		body["source_refs"] = refs
	}
	f.SourceRefs = nil
	missing := map[string]bool{}
	for _, ref := range refs {
		if ref.Source == "pricewin" {
			f.SourceRefs = append(f.SourceRefs, ref)
		} else {
			missing[ref.Source] = true
		}
	}
	if len(missing) > 0 {
		body["unsupported_sources"] = slices.Sorted(maps.Keys(missing))
	}
	ctx, err = sources.With(ctx, []string{"pricewin"})
	if err != nil {
		return nil, nil, err
	}
	d, err := recheckPriceWinFlight(ctx, f)
	if errors.Is(err, travelmcp.ErrUnsupported) {
		return detailReply(body, "unsupported", err.Error(), nil)
	}
	row := map[string]any{"source_ref": f.SourceRefs[0]}
	rows := []map[string]any{row}
	if err != nil {
		row["status"], row["error"] = "error", err.Error()
		return detailReply(body, "error", "The PriceWin recheck failed. No new fare was confirmed.", rows)
	}
	status := "ok"
	if d["recheck_status"] != "matched" {
		status = "partial"
	}
	row["details"], row["status"] = d, status
	if len(missing) > 0 {
		status = "partial"
	}
	return detailReply(body, status, argString(d, "notice"), rows)
}
