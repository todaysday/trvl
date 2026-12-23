package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// ,"detail_id":"d_<32 lowercase hex characters>"
const detailIDBytes = 49

type captureKey struct{}
type searchCapture struct {
	compact       bool
	tool          string
	explicitOrder bool
	extra         []ContentBlock
	route         *searchRoute
	server        *Server
	category      sources.Category
	hotels        []models.HotelResult
	location      string
	openbnb       *models.HotelSearchMetadata
	stay          map[string]any
	evidence      []any
	ordering      *hotelOrderRequest
}

func searchCategory(name string) sources.Category {
	switch name {
	case "search_hotels", "search_hotel_by_name", "search_accommodations", "search_hotels_with_details":
		return sources.Hotels
	case "search_flights":
		return sources.Flights
	case "search_ground":
		return sources.Ground
	case "search_cars":
		return sources.Cars
	}
	return ""
}

func searchSections(category sources.Category) []string {
	switch category {
	case sources.Hotels:
		return []string{"hotels", "offers", "candidates", "monthly_alternatives", "date_alternatives", "rejected_offers", "price_unverified"}
	case sources.Flights:
		return []string{"flights"}
	case sources.Ground:
		return []string{"routes", "budget_unverified", "cabin_unverified"}
	case sources.Cars:
		return []string{"offers"}
	}
	return nil
}

func withSearchMetadata(tool ToolDef) ToolDef {
	cat := searchCategory(tool.Name)
	if cat == "" {
		return tool
	}
	schema, _ := tool.OutputSchema.(map[string]any)
	props, _ := schema["properties"].(map[string]any)
	if props == nil {
		return tool
	}
	if stayBudgetTool(tool.Name) {
		props["price_unverified"] = schemaArrayDesc("Candidates without a comparable price, excluded from matches. See price_reason.", schemaObject())
		props["price_unverified_count"] = schemaIntDesc("Unverified price rows on this page.")
	}
	props["observed_sellers"] = map[string]any{"type": "object", "additionalProperties": schemaStringArray(), "description": "Unique seller names by channel in this search before the response-size limit."}
	tool.Description += " Open one result with get_details(detail_id). If the ID expires, use that row's source_refs and its detail_params when present; otherwise use the response's detail_params."
	props["detail_params"] = schemaObject()
	if supportsCompact(tool.Name) {
		tool.InputSchema.Properties["compact"] = Property{Type: "boolean", Default: true, Description: "Defaults to true: results appear as self-contained TSV in text, with metadata in structuredContent. Set false for full cards in structuredContent and a short text summary. Saved pages retain this mode."}
		props["compact"] = schemaBool()
		props["budget_omitted"] = schemaIntDesc("Rows left out of this page by response limits.")
		props["truncated"] = schemaBoolDesc("A shortened card is present. Use get_details with its detail_id.")
		props["next_page_token"] = schemaStringDesc("Saved rows omitted from this response. Use travel with intent search_page and params {page_token: next_page_token}. Each page expires after 10 minutes of inactivity or eviction. Prices are not refreshed.")
		props["page_unavailable"] = schemaBoolDesc("Unable to store all omitted results. Narrow the query to see more.")
		tool.Description += " Compact TSV text is the default; structuredContent contains metadata. Set compact=false for full cards in structuredContent. Follow next_page_token with search_page or travel(intent=search_page, params={page_token: next_page_token}); saved pages retain the mode and prices."
	}
	props["detail_metadata_partial"] = schemaBoolDesc("Some optional links or seller names did not fit. Narrow the search for a smaller response.")
	if cat == sources.Hotels && tool.Name != "search_hotel_by_name" {
		openBNBOutputSchema(props)
		props["ordering_by_source"] = hotelOrderingBySourceSchema()
		props["ordering_metadata_partial"] = schemaBoolDesc("Some source ordering metadata did not fit. Missing entries make no ordering claim; inspect providers_list or list_filters for complete capabilities.")
		tool.Description += " Read ordering_by_source to distinguish ordering before source page limits from ranking only fetched results."
	}
	for _, key := range searchSections(cat) {
		section, _ := props[key].(map[string]any)
		item, _ := section["items"].(map[string]any)
		fields, _ := item["properties"].(map[string]any)
		if fields != nil {
			if supportsCompact(tool.Name) {
				fields["truncated"] = schemaBool()
			}
			fields["source_refs"] = schemaArray(sourceReferenceSchema())
			fields["detail_id"] = schemaStringDesc("One result, valid for 10 minutes after last access. Pass to get_details.")
			fields["detail_params"] = schemaObject()
		}
	}
	return tool
}

// Collect evidence inside one request only. The original trip parameters and
// opaque property references are returned to the caller for stateless reuse.
func captureSellers(ctx context.Context, rows ...any) {
	if c, ok := ctx.Value(captureKey{}).(*searchCapture); ok {
		c.evidence = append(c.evidence, rows...)
	}
}

func captureHotels(ctx context.Context, req hotelSearchRequest, rows []models.HotelResult) {
	c, ok := ctx.Value(captureKey{}).(*searchCapture)
	if !ok {
		return
	}
	c.hotels = rows
	c.location = req.Location
	// By-name lookup carries no search options and makes no ranking promise.
	if req.Options.CheckIn != "" && req.Options.CheckOut != "" {
		c.ordering = &hotelOrderRequest{googleRPC: hotels.GoogleRPCSearch(req.Options), sort: req.Options.Sort, defaulted: req.Options.DefaultSort, direction: req.Options.SortOrder, dated: true}
	}
	captureSellers(ctx, rows)
	adults := adultsFromGuests(req.Options.Guests, req.Options.ChildrenAges)
	if adults < 1 {
		adults = 2
	}
	c.stay = map[string]any{"check_in": req.CheckIn, "check_out": req.CheckOut, "adults": adults, "rooms": max(1, req.Options.Rooms), "category": "hotels"}
	if len(req.Options.ChildrenAges) > 0 {
		c.stay["children_ages"] = req.Options.ChildrenAges
	}
	if req.Options.Infants > 0 {
		c.stay["infants"] = req.Options.Infants
	}
	if req.Options.Pets > 0 {
		c.stay["pets"] = req.Options.Pets
	}
}

// A verified offer omits the property's source_refs. Reconnect it only via
// unambiguous IDs from this search. A name alone is never enough.
func (c *searchCapture) offerRefs(row map[string]any) []models.SourceRef {
	id, name := argString(row, "property_id"), argString(row, "property_name")
	if id == "" {
		return nil
	}
	var matched *models.HotelResult
	for i := range c.hotels {
		h := &c.hotels[i]
		if h.HotelID != id || name != "" && name != h.Name {
			continue
		}
		if matched != nil {
			return nil
		}
		matched = h
	}
	if matched == nil {
		return nil
	}
	if len(matched.SourceRefs) == 0 && models.IsGoogleHotelID(matched.HotelID) && (matched.HeadlineProvider == "google_hotels" || matched.HeadlineProvider == "" && len(matched.Sources) == 0) {
		return []models.SourceRef{{Source: "google_hotels", Namespace: "google_hotel_id", ID: matched.HotelID}}
	}
	return matched.SourceRefs
}

// The cache is a shortcut to one visible row. Never put an upstream detail
// envelope, gallery, image bytes or a whole search result on disk here.
func searchSnapshot(row map[string]any) map[string]any {
	out := make(map[string]any)
	for k, v := range row {
		switch k {
		case "source_details", "details", "photos", "images", "image_urls", "gallery", "reviews", "room_types", "source_refs", "detail_id":
			continue
		case "image_url":
			if !strings.HasPrefix(argString(row, k), "https://") {
				continue
			}
		}
		out[k] = v
	}
	return out
}

func (c *searchCapture) references(row map[string]any) []models.SourceRef {
	if c.category == sources.Hotels {
		if refs := c.offerRefs(row); len(refs) > 0 {
			return refs
		}
		id := argString(row, "hotel_id")
		provider := argString(row, "headline_provider")
		if models.IsGoogleHotelID(id) && (provider == "google_hotels" || provider == "" && row["sources"] == nil) {
			return []models.SourceRef{{Source: "google_hotels", Namespace: "google_hotel_id", ID: id}}
		}
	} else if u, p := argString(row, "booking_url"), argString(row, "provider"); u != "" && p != "" {
		return []models.SourceRef{{Source: p, URL: u, Kind: "quote"}}
	}
	return nil
}

func encodedSize(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return replyBudget
	}
	return len(b)
}

func (c *searchCapture) annotate(content []ContentBlock, structured any) ([]ContentBlock, any) {
	tree, err := sanitizeStructured(structured)
	body, ok := tree.(map[string]any)
	if err != nil || !ok {
		return content, structured
	}
	out := cloneContentBlocks(content)
	mirror := -1
	for i, b := range out {
		if b.Type == "text" && b.Annotations != nil && strings.HasPrefix(b.Text, "{") && json.Valid([]byte(b.Text)) {
			mirror = i
			out[i].Text = structuredOnlyNote
			break
		}
	}
	params := c.stay
	if params == nil {
		params = map[string]any{"category": string(c.category)}
	}
	now := time.Now().UTC().Format(time.RFC3339)
	body["detail_params"] = params
	if c.category == sources.Hotels {
		attachMonthlyDetailParams(body, params)
	}
	body["observed_sellers"] = collectSearchSellers(c.evidence)
	// Keep the original ranking, prices, warnings, and standalone references.
	// Reserve the size of the omission flag before allocating optional metadata.
	size := func() int { return encodedSize(ToolCallResult{Content: out, StructuredContent: body}) }
	remaining := replyBudget - size() - 96
	if remaining < 0 && encodedSize(body["observed_sellers"]) > 128 {
		body["observed_sellers"] = map[string][]string{}
		body["detail_metadata_partial"] = true
		remaining = replyBudget - size() - 96
	}
	if remaining < 0 && size() >= 49_000 {
		return content, structured
	}
	visible := 0
	for _, key := range searchSections(c.category) {
		list, _ := body[key].([]any)
		visible += len(list)
	}
	if c.category == sources.Hotels && c.ordering != nil {
		c.addHotelOrdering(body, remaining-detailIDBytes*visible)
		remaining = replyBudget - size() - 96
	}
	if c.openbnb != nil {
		note := c.addOpenBNB(body, params, remaining-detailIDBytes*visible)
		if note != "" && len(out) > 0 && out[0].Type == "text" && mirror != 0 {
			out[0].Text += note
		}
		if alts, ok := body["date_alternatives"].([]any); ok {
			visible += len(alts)
		}
		remaining = replyBudget - size() - 96
	}
	var rows []map[string]any
	for _, key := range searchSections(c.category) {
		list, _ := body[key].([]any)
		for _, item := range list {
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			rows = append(rows, row)
			if row["source_refs"] == nil {
				if refs := c.references(row); len(refs) > 0 {
					cost := encodedSize(refs) + 16
					if cost <= remaining-detailIDBytes*visible {
						row["source_refs"] = refs
						remaining -= cost
					} else {
						body["detail_metadata_partial"] = true
					}
				}
			}
		}
	}
	// A failed write leaves the self-contained source_refs path usable.
	if c.server != nil && len(rows) > 0 {
		count := min(len(rows), max(0, remaining/detailIDBytes))
		if count < len(rows) {
			body["detail_metadata_partial"] = true
		}
		entries := make([]map[string]any, count)
		for i, row := range rows[:count] {
			refs := row["source_refs"]
			if refs == nil {
				refs = c.references(row)
			}
			detailParams := params
			if actual, ok := row["detail_params"].(map[string]any); ok {
				detailParams = actual
			}
			entries[i] = map[string]any{"detail_params": detailParams, "search_snapshot": c.snapshotWithProperty(row), "captured_at": now, "source_refs": refs}
		}
		for i, id := range c.server.saveDetails(entries) {
			if id != "" {
				rows[i]["detail_id"] = id
			} else {
				body["detail_metadata_partial"] = true
			}
		}
	}
	if mirror >= 0 {
		b, _ := json.Marshal(body)
		out[mirror].Text = string(b)
		if size() >= replyBudget {
			out[mirror].Text = structuredOnlyNote
			if len(out) > 0 && out[0].Annotations != nil {
				out[0].Annotations.Audience = []string{"user", "assistant"}
			}
		}
	}
	return out, body
}

func (c *searchCapture) prepareSearchPages(structured any) ([]ContentBlock, any, error) {
	tree, err := sanitizeStructured(structured)
	if err != nil {
		return nil, nil, err
	}
	body, ok := tree.(map[string]any)
	if !ok {
		return nil, nil, fmt.Errorf("invalid %s search result", c.tool)
	}
	if c.stay == nil {
		c.stay = map[string]any{"category": string(c.category)}
	}
	body["detail_params"] = c.stay
	body["observed_sellers"] = collectSearchSellers(c.evidence)
	if c.location != "" {
		body["location"] = sanitizeProviderText(c.location)
	}
	if c.category == sources.Hotels {
		attachMonthlyDetailParams(body, c.stay)
		if c.ordering != nil {
			c.addHotelOrdering(body, searchPageBudget)
		}
		if c.openbnb != nil {
			c.addOpenBNB(body, c.stay, math.MaxInt)
		}
	}
	return c.renderSearchPages(body)
}
