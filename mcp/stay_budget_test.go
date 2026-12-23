package mcp

import (
	"math"
	"strings"
	"testing"
)

func TestStayBudgetRejectsBeforeSearch(t *testing.T) {
	s := NewServer()
	for _, name := range []string{"search_hotels", "search_accommodations"} {
		for _, args := range []map[string]any{{}, {"min_price": 0}, {"max_price": 100}, {"min_price": nil, "max_price": 100}, {"min_price": "1", "max_price": 2}, {"min_price": 0, "max_price": 0}, {"min_price": 2, "max_price": 1}, {"min_price": -1, "max_price": 1}, {"min_price": 0, "max_price": math.Inf(1)}, {"min_price": 0, "max_price": 5, "currency": "bogus"}} {
			for _, route := range []string{name, "travel"} {
				input := args
				if route == "travel" {
					input = map[string]any{"intent": name, "params": args}
				}
				_, _, err := s.handlers[route](t.Context(), input, nil, nil, nil)
				if err == nil || (!strings.Contains(err.Error(), "price") && !strings.Contains(err.Error(), "currency")) {
					t.Fatalf("%s %v %v", route, args, err)
				}
			}
		}
	}
}
