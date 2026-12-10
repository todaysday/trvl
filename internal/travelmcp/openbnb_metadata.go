package travelmcp

import (
	"encoding/json"
	"strings"
)

// Keep coverage with the search, including an empty filtered page. Never copy
// raw page diagnostics, requests, or the provider's private error messages.
func openBNBMetadata(m map[string]any, cursor string) map[string]any {
	out := make(map[string]any)
	for name, keys := range map[string]string{
		"autoPagination":       "enabled targetResults maxPages pagesFetched pagesAttempted returnedResults duplicatesRemoved targetReached stopReason extraPageBudgetMs",
		"partialStayDiscovery": "enabled requestedCheckin requestedCheckout minPartialNights maxPartialSearches candidateWindows plannedSearches completedSearches failedSearches skippedSearches unsearchedWindows allWindowsSearched addedResults resultLimit omittedResults suppressedFullStayResults resultsLimitedToFirstPage",
		"sorting":              "applied sortBy sortOrder execution scope resultsConsidered unrankedResults priceBasis",
		"availabilityFilter":   "applied excludedResults excludedResultsScope partialStayResults",
		"ratingFilter":         "applied minRating minReviewCount execution scope pagesExamined examinedResults excludedResults missingRatingExcluded missingReviewCountExcluded",
		"totalPriceFilter":     "applied maxTotalPrice currency execution scope basis pagesExamined examinedResults excludedResults unknownTotalExcluded unknownCurrencyExcluded currencyMismatchExcluded unverifiedDatesExcluded overBudgetExcluded",
		"parseDiagnostics":     "skippedMalformedListings scope",
	} {
		report := object(m[name])
		if len(report) == 0 {
			continue
		}
		fields := openBNBReportFields(report, keys)
		switch name {
		case "partialStayDiscovery":
			openBNBReportRows(fields, report, "searches", "checkin checkout nights status eligibleResults addedResults omittedResults suppressedFullStayResults")
		case "sorting":
			openBNBReportRows(fields, report, "groups", "currency checkin checkout results")
		}
		if len(fields) > 0 {
			out[openBNBFieldName(name)] = fields
		}
	}
	if next := openBNBNextCursor(m, cursor); next != "" {
		out["next_cursor"] = next
	}
	return out
}

func openBNBReportRows(dst, src map[string]any, key, allowed string) {
	var rows []any
	for _, row := range array(src[key]) {
		if fields := openBNBReportFields(object(row), allowed); len(fields) > 0 {
			rows = append(rows, fields)
		}
	}
	if len(rows) > 0 {
		dst[key] = rows
	}
}

func openBNBReportFields(src map[string]any, allowed string) map[string]any {
	out := make(map[string]any)
	for _, key := range strings.Fields(allowed) {
		if v, ok := src[key]; ok {
			switch v.(type) {
			case string, bool, float64, int, json.Number, nil:
				out[openBNBFieldName(key)] = v
			}
		}
	}
	return out
}

func openBNBFieldName(key string) string {
	var name strings.Builder
	for _, c := range key {
		if c >= 'A' && c <= 'Z' {
			name.WriteByte('_')
			c += 'a' - 'A'
		}
		name.WriteRune(c)
	}
	return name.String()
}

// Auto-pagination knows the final page and may deliberately withhold a
// repeated cursor. For single-page continuations use only adjacent cursors
// issued by Airbnb, never a locally guessed offset or the number of matches.
func openBNBNextCursor(m map[string]any, current string) string {
	if auto := object(m["autoPagination"]); len(auto) > 0 {
		next := text(auto, "nextCursor")
		if next == current || text(auto, "stopReason") == "repeated_cursor" {
			return ""
		}
		return next
	}
	cursors := array(object(m["paginationInfo"])["pageCursors"])
	seen := make(map[string]bool)
	for i, value := range cursors {
		cursor := stringValue(value)
		if cursor == "" || seen[cursor] {
			return ""
		}
		seen[cursor] = true
		if i+1 < len(cursors) && (current == "" || cursor == current) {
			next := stringValue(cursors[i+1])
			if !seen[next] {
				return next
			}
			return ""
		}
	}
	return ""
}
