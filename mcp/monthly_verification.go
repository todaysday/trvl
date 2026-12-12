package mcp

import (
	"cmp"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/MikkoParkkola/trvl/internal/destinations"
	"github.com/MikkoParkkola/trvl/internal/hotels"
	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

type monthlyVerification struct {
	Checked       int `json:"checked"`
	Errors        int `json:"errors"`
	Unavailable   int `json:"unavailable"`
	OverBudget    int `json:"over_budget"`
	BudgetUnknown int `json:"budget_unknown"`
}

// A merged property can carry IDs and URLs from different sellers. Pair
// only unambiguous references belonging to the advertised rent's source.
func monthlyTarget(ctx context.Context, alt monthlyAlternative) (models.SourceRef, bool) {
	var refs []models.SourceRef
	for _, ref := range alt.SourceRefs {
		if (alt.HeadlineProvider == "" || ref.Source == alt.HeadlineProvider) &&
			(hotels.RentalQuoteSupported(ref.Source) || hotels.RentalEstimateSupported(ref.Source)) && sources.Selected(ctx, ref.Source) {
			refs = append(refs, ref)
		}
	}
	targets, conflict := detailTargets(refs)
	if conflict || len(targets) != 1 {
		return models.SourceRef{}, false
	}
	return targets[0], true
}

var convertMonthlyCost = destinations.ConvertCurrency

func verifyMonthlyListing(ctx context.Context, ref models.SourceRef, need models.AccommodationNeed, opts hotels.HotelSearchOptions) *rentalCost {
	end := firstNonEmpty(hotels.MonthlyComparisonCheckOut(need.CheckIn, need.CheckOut), need.CheckOut)
	facts, err := fetchHotelDetails(ctx, ref, map[string]any{
		"check_in": need.CheckIn, "check_out": end, "requested_check_out": need.CheckOut,
		"adults": max(1, need.Adults), "rooms": max(1, need.Rooms), "children_ages": need.ChildrenAges,
		"pets": opts.Pets, "infants": opts.Infants,
	})
	if err != nil {
		return &rentalCost{Tier: "incomplete", QuoteStatus: "error"}
	}
	cost, _ := facts["cost"].(*rentalCost)
	if cost == nil {
		return &rentalCost{Tier: "incomplete", QuoteStatus: "unsupported"}
	}
	if cost.KnownTotal > 0 && need.Currency != "" {
		value, currency := convertMonthlyCost(ctx, cost.KnownTotal, cost.Currency, need.Currency)
		if value > 0 && currency == need.Currency {
			cost.ComparableTotal, cost.ComparableCurrency = rentalAmount(value), currency
		}
	}
	return cost
}

// Start in parallel with the independently bounded exact-room checks.
// No worker writes a result row until the caller joins in finish().
func startMonthlyChecks(ctx context.Context, rows []monthlyAlternative, need models.AccommodationNeed, opts hotels.HotelSearchOptions, limit int) func() {
	type check struct{ cost *rentalCost }
	work := map[string]*check{}
	byRow := make([]*check, len(rows))
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	var wg sync.WaitGroup
	for i, alt := range rows {
		ref, ok := monthlyTarget(ctx, alt)
		if !ok {
			continue
		}
		key := ref.Source + "/" + hotels.RentalListingKey(ref) + "/" + ref.ID
		if work[key] == nil && len(work) < limit {
			job := new(check)
			work[key] = job
			wg.Go(func() { job.cost = verifyMonthlyListing(ctx, ref, need, opts) })
		}
		byRow[i] = work[key]
	}
	return func() {
		wg.Wait()
		cancel()
		for i, job := range byRow {
			if job != nil {
				rows[i].Cost = job.cost
			}
		}
	}
}

// Apply the budget after obtaining dated schedules. This allows multi-month
// stays to qualify and prevents a low teaser price hiding a large fee.
func finishMonthlyChecks(rows []monthlyAlternative, need models.AccommodationNeed, opts hotels.HotelSearchOptions, limit int) ([]monthlyAlternative, int, *monthlyVerification) {
	stats := &monthlyVerification{}
	seen := map[*rentalCost]bool{}
	kept := rows[:0]
	for _, alt := range rows {
		cost := alt.Cost
		amount := alt.fullRent
		if cost != nil {
			// Alias rows share exactly one source/ID/date lookup.
			if seen[cost] {
				continue
			}
			seen[cost] = true
			stats.Checked++
			switch cost.QuoteStatus {
			case "unavailable":
				stats.Unavailable++
				continue
			case "error":
				stats.Errors++
			}
			if cost.KnownTotal > 0 {
				amount = cost.ComparableTotal
			}
		} else {
			alt.Cost = &rentalCost{Tier: "incomplete", QuoteStatus: "not_checked"}
		}
		if need.MaxTotalPrice > 0 {
			if amount <= 0 {
				stats.BudgetUnknown++
				continue
			}
			if amount > need.MaxTotalPrice {
				stats.OverBudget++
				continue
			}
			alt.BudgetStatus = "provisional"
			if alt.Cost.Tier == "confirmed" {
				alt.BudgetStatus = "confirmed"
			}
		}
		kept = append(kept, alt)
	}
	switch opts.Sort {
	case "", "price", "expensive", "total_price", "nightly_price":
		desc := opts.Sort == "expensive" || opts.SortOrder == "desc"
		slices.SortStableFunc(kept, func(a, b monthlyAlternative) int {
			ta, tb := monthlyCostRank(a.Cost), monthlyCostRank(b.Cost)
			if ta != tb {
				return cmp.Compare(ta, tb)
			}
			if desc {
				return cmp.Compare(b.Cost.ComparableTotal, a.Cost.ComparableTotal)
			}
			return cmp.Compare(a.Cost.ComparableTotal, b.Cost.ComparableTotal)
		})
	}
	return kept[:min(limit, len(kept))], max(0, len(kept)-limit), stats
}

func monthlyCostRank(cost *rentalCost) int {
	if cost.ComparableTotal <= 0 {
		return 3
	}
	switch cost.Tier {
	case "confirmed":
		return 0
	case "estimate":
		return 1
	default:
		return 2
	}
}

func rentalCostSchema() map[string]any {
	return map[string]any{"type": "object", "description": "Dated lease cost in major currency units. Read tier before ranking. Monthly listings remain separate from exact room matches.", "properties": map[string]any{
		"tier":         schemaStringDesc("confirmed includes verified party pricing, occupancy, taxes and fees. estimate has known published charges. incomplete lacks cost evidence or has unresolved charges."),
		"quote_status": schemaString(), "requested_check_out": schemaString(), "rental_check_out": schemaString(),
		"requested_nights": schemaInt(), "paid_nights": schemaInt(), "currency": schemaString(),
		"known_total": schemaNumDesc("Full-period known expense excluding separate deposits. Missing charges can increase this."),
		"rent":        schemaNum(), "known_charges": schemaNum(), "deposit": schemaNum(),
		"deposit_refundable": schemaBoolDesc("When absent, refundability is unconfirmed."), "deposit_estimated": schemaBool(),
		"known_cash_required": schemaNumDesc("Known expense plus known deposits, over the whole contract, not just at booking."),
		"upfront_payment":     schemaNumDesc("Amount the provider schedules at booking. Payment stages are already part of the contract cash flow. Do not add them to the quoted total or add the deposit a second time."),
		"move_in_payment":     schemaNumDesc("Amount the provider schedules at move-in, including any deposit due then."),
		"during_stay_payment": schemaNumDesc("Sum of payments the provider schedules during the stay. Missing payment stages remain unknown."),
		"paid_nightly_price":  schemaNumDesc("Known total per paid night."), "effective_nightly_price": schemaNumDesc("Known total per originally requested night."),
		"comparable_total": schemaNumDesc("Known total in the search currency when conversion succeeded."), "comparable_currency": schemaString(), "unverified": schemaStringArray(),
	}}
}
