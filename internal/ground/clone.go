package ground

import (
	"slices"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// cloneGroundSearchResult returns a caller-private deep copy of a shared
// result: every slice and pointer it reaches is copied, so a caller that edits
// its copy cannot change what other callers, the savings-pass memo or the
// cache hold.
//
// singleflight.Do shares the winner's *GroundSearchResult pointer across
// concurrent callers, and MCP handlers post-filter Routes and rewrite Count.
// TestCloneGroundSearchResult_SharesNoReferences fills every reference field
// by reflection, so a field added to the models later fails it until it is
// copied here.
func cloneGroundSearchResult(shared *models.GroundSearchResult) *models.GroundSearchResult {
	if shared == nil {
		return nil
	}
	cp := *shared
	if shared.BudgetUnverified != nil {
		cp.BudgetUnverified = make([]models.GroundRoute, len(shared.BudgetUnverified))
		for i, route := range shared.BudgetUnverified {
			cp.BudgetUnverified[i] = route.Clone()
		}
	}
	cp.AlternativeDates = slices.Clone(shared.AlternativeDates)
	if shared.Routes != nil {
		cp.Routes = make([]models.GroundRoute, len(shared.Routes))
		for i, route := range shared.Routes {
			cp.Routes[i] = route.Clone()
		}
	}
	cp.ProviderStatuses = slices.Clone(shared.ProviderStatuses)
	cp.Completeness = shared.Completeness.Clone()
	cp.HackSaving = shared.HackSaving.Clone()
	cp.Destination = shared.Destination.Clone()
	return &cp
}

// clonePtr returns a pointer to a copy of *p; nil stays nil. For pointees
// with no slices or pointers of their own.
func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
