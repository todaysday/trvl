package mcp

func supportsCompact(name string) bool {
	switch name {
	case "search_hotels", "search_accommodations", "search_flights", "search_ground", "search_cars":
		return true
	}
	return false
}
