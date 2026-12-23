package hotels

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAnyplaceBudgetOnEveryPage(t *testing.T) {
	old := anyplaceBaseURL
	t.Cleanup(func() { anyplaceBaseURL = old })
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct{ Variables map[string]any }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		filter := rentalMap(body.Variables["filter"])
		if filter["priceMin"] != float64(1357) || filter["priceMax"] != float64(1658) || r.Header.Get("preferred-currency") != "USD" {
			t.Errorf("filter=%v", filter)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"search": map[string]any{"results": map[string]any{"nodes": []any{anyplaceTestNativeNode("1", "san-francisco", 1500)}, "totalCount": 2, "pageInfo": map[string]any{"hasNextPage": calls == 1, "endCursor": "next"}}}}})
	}))
	defer server.Close()
	anyplaceBaseURL = server.URL
	_, err := searchAnyplaceNative(t.Context(), "san-francisco", HotelSearchOptions{Currency: "USD", MinPrice: 45.25, MaxPrice: 55.25, MaxPages: 2})
	if err != nil || calls != 2 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
}
