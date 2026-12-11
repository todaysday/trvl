package hotels

// The public listing's structured offer describes a sample period. Expose
// its dates and terms separately from any requested stay or search price.
func (m *rentalMetadata) flatioFacts(node map[string]any) {
	if rentalText(node["url"]) == "" {
		return
	}
	if v, ok := node["additionalProperty"].([]any); ok {
		m.facts["property_features"] = v
	}
	if offer, ok := node["offers"].(map[string]any); ok {
		for from, to := range map[string]string{
			"additionalProperty": "lease_terms", "leaseLength": "lease_length",
			"availabilityStarts": "available_from", "priceSpecification": "advertised_price_specification",
		} {
			if val := offer[from]; val != nil {
				m.facts[to] = val
			}
		}
	}
	// Include the public review snippets on this listing only. Omit profiles.
	entries, _ := node["review"].([]any)
	var reviews []map[string]any
	for _, entry := range entries {
		r, ok := entry.(map[string]any)
		if !ok || rentalText(r["reviewBody"]) == "" {
			continue
		}
		reviews = append(reviews, map[string]any{
			"text": rentalText(r["reviewBody"]), "date": rentalText(r["datePublished"]), "rating": r["reviewRating"],
		})
		if len(reviews) == 10 {
			break
		}
	}
	if len(reviews) > 0 {
		m.facts["reviews"] = reviews
	}
}
