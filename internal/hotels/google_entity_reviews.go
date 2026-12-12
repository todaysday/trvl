// Structured Google Hotels review and amenity slots adapted from
// ghotels parsing/detail.py (MIT, a8b14c0).
package hotels

import (
	"html"
	"regexp"
	"strings"
)

var googleLabelTag = regexp.MustCompile(`<[^>]+>`)

// Nearby venues and search snippets are siblings of the amenity records.
// Keep only labels from the documented group, record and name slots.
func googleEntityLabels(entry []any) []string {
	groups, _ := googleRPCAt(entry, 10, 0).([]any)
	seen := map[string]bool{}
	var labels []string
	for _, group := range groups {
		records, _ := googleRPCAt(group, 1).([]any)
		for _, record := range records {
			text := html.UnescapeString(googleRPCText(record, 0))
			label := strings.Join(strings.Fields(googleLabelTag.ReplaceAllString(text, "")), " ")
			key := strings.ToLower(label)
			if label == "" || seen[key] {
				continue
			}
			labels = append(labels, label)
			seen[key] = true
			if len(labels) == 40 {
				return labels
			}
		}
	}
	return labels
}

// A review sample is not a page of the full review corpus. An avatar URL,
// its dimensions and highlighted keywords cannot supply a rating or author.
func googleEntityReviews(entry []any) []map[string]any {
	block, _ := googleRPCAt(entry, 7, 3).([]any)
	var reviews []map[string]any
	seen := map[string]bool{}
	for _, item := range block {
		row, _ := item.([]any)
		body := googleEntityReviewBody(googleRPCAt(row, 0))
		author := ""
		rating := 0.0
		if body != "" {
			author = googleRPCText(row, 2)
		} else {
			// Legacy flat tuple: use only top-level scalars, never links
			// from nested avatar records or arbitrary strings elsewhere.
			for i, raw := range row {
				if text, ok := raw.(string); ok && !strings.Contains(text, "://") {
					if len([]rune(text)) > 40 && body == "" {
						body = strings.TrimSpace(text)
					} else if len([]rune(text)) <= 40 && author == "" {
						author = strings.TrimSpace(text)
					}
				}
				if n := googleRPCNumber(row, i); n >= 1 && n <= 5 && n == float64(int(n)) && rating == 0 {
					rating = n
				}
			}
		}
		if body == "" || seen[body] {
			continue
		}
		seen[body] = true
		review := map[string]any{"text": body}
		if author != "" && !strings.Contains(author, "://") {
			review["author"] = author
		}
		if rating != 0 {
			review["rating"] = rating
		}
		reviews = append(reviews, review)
		if len(reviews) == 5 {
			break
		}
	}
	return reviews
}

func googleEntityReviewBody(raw any) string {
	parts, _ := raw.([]any)
	var body strings.Builder
	for _, part := range parts {
		pair, _ := part.([]any)
		if len(pair) != 2 {
			return ""
		}
		text, ok := pair[0].(string)
		_, highlight := pair[1].(bool)
		if !ok || !highlight {
			return ""
		}
		body.WriteString(text)
	}
	return strings.TrimSpace(body.String())
}
