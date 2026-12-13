package hotels

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
)

func directHTMLFixture(t *testing.T, entries ...[]any) string {
	t.Helper()
	rows := []any{[]any{5, map[string]any{"185611426": googleRPCExample()}}, nil}
	for _, entry := range entries {
		rows = append(rows, []any{1, map[string]any{"179305178": entry}})
	}
	body := make([]any, 9)
	body[8] = rows
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	return "AF_initDataCallback({key:'ds:0',data:" + string(data) + "});"
}

func TestGoogleHTMLStayDirectCards(t *testing.T) {
	card := googleRPCExample()
	card[2] = nil // no coordinates on the direct list
	rate := make([]any, 16)
	rate[1] = []any{"$50", "$56", 50.328125, nil, 50}
	rate[8], rate[15] = googleRPCAt(card, 6, 1, 4), "USD"
	card[6].([]any)[2] = rate

	missing := googleRPCExample()
	missing[1], missing[9], missing[20] = "No rate", "0x14:0x25", nil
	missing[6].([]any)[2] = nil // keep the search-wide budget
	page := parseHotelsFromPageFull(directHTMLFixture(t, missing, card), "USD")
	if len(page.Hotels) != 2 {
		t.Fatalf("expected two cards, got %d", len(page.Hotels))
	}
	stampGoogleList(&page)
	prepareSearchHotelStayPrices(page.Hotels, discoveryOptions())
	models.FinalizeHotelPriceTrust(page.Hotels, "USD", time.Now(), nil)
	m, h := page.Hotels[0], page.Hotels[1]
	if m.Price != 0 || m.PriceProvenance != models.PriceUnavailable || !slices.Contains(m.PriceWarnings, "google_price_missing") {
		t.Fatalf("used a budget as a quote: %+v", m)
	}
	if h.HotelID != card[9] || len(h.SourceRefs) == 0 || h.Currency != "USD" || h.NightlyPrice != 50.328125 ||
		h.TotalPrice != 150.984375 || h.PriceConfidence != models.PriceConfidenceUnverified {
		t.Fatalf("incorrect organic quote: %+v", h)
	}
	wrong := discoveryOptions()
	wrong.CheckIn = "2027-09-09"
	prepareSearchHotelStayPrices(page.Hotels, wrong)
	models.FinalizeHotelPriceTrust(page.Hotels, "USD", time.Now(), nil)
	if page.Hotels[1].Price != 0 || !slices.Contains(page.Hotels[1].Sources[0].Warnings, "dates_or_party_mismatch") {
		t.Fatalf("reused a quote for the wrong dates: %+v", page.Hotels[1])
	}
}

func TestGoogleHTMLStayDirectBadEvidence(t *testing.T) {
	for _, tc := range []struct {
		reason string
		mutate func(params, rate []any)
	}{
		{"google_price_unparsed", func(_, r []any) { r[1] = []any{"$90"} }},
		{"google_currency_missing", func(p, _ []any) { p[3] = nil }},
		{"google_currency_mismatch", func(p, _ []any) { p[3] = "EUR" }},
		{"google_currency_mismatch", func(_, r []any) { r[15] = "EUR" }},
		{"google_dates_missing", func(p, _ []any) { p[4] = nil }},
		{"google_dates_mismatch", func(_, r []any) { r[8] = []any{[]int{2027, 1, 1}, []int{2027, 1, 2}} }},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			e := googleRPCExample()
			fields := e[6].([]any)
			rate := make([]any, 16)
			copy(rate, fields[2].([]any))
			fields[2] = rate
			tc.mutate(fields[1].([]any), rate)
			got := parseHotelsFromPageFull(directHTMLFixture(t, e), "USD").Hotels
			if len(got) != 1 || got[0].Price != 0 || len(got[0].Sources) != 0 || !slices.Contains(got[0].PriceWarnings, tc.reason) {
				t.Fatalf("unusable evidence: %+v", got)
			}
		})
	}
}

func TestGoogleHTMLStayDuplicateRates(t *testing.T) {
	empty, priced := googleRPCExample(), googleRPCExample()
	empty[6].([]any)[2] = nil
	for _, pair := range [][]any{{empty, priced}, {priced, empty}} {
		body := hybridHTML(t, map[string]any{"397419284": []any{pair[0]}}, map[string]any{"397419284": []any{pair[1]}})
		got := parseHotelsFromPageFull(string(body), "USD").Hotels
		if len(got) != 1 || got[0].Price != 90 || len(got[0].PriceWarnings) != 0 {
			t.Fatalf("lost dated quote: %+v", got)
		}
	}
	ad := []any{"Example Hotel", nil, "USD 110"}
	body := hybridHTML(t, map[string]any{"397419284": []any{empty}}, map[string]any{"300000000": []any{nil, nil, []any{ad}}})
	got := parseHotelsFromPageFull(string(body), "USD").Hotels
	if len(got) != 1 || got[0].Price != 0 || got[0].HotelID != empty[9] {
		t.Fatalf("promoted an undated ad: %+v", got)
	}
}

func TestGoogleHTMLStayDuplicateDisplayAmount(t *testing.T) {
	for _, conflict := range []bool{false, true} {
		display, priced := googleRPCExample(), googleRPCExample()
		googleRPCAt(display, 6, 1).([]any)[3] = nil
		googleRPCAt(priced, 6, 2, 1).([]any)[4] = 112.0
		if conflict {
			priced[9] = "/g/another"
		}
		body := hybridHTML(t, map[string]any{"397419284": []any{display}}, map[string]any{"397419284": []any{priced}})
		got := parseHotelsFromPageFull(string(body), "USD").Hotels
		if len(got) != 1 || got[0].HotelID != display[9] || usableRoomSource(got[0].Sources[0]) == conflict ||
			(!conflict && got[0].Price != 112) || (conflict && got[0].Price != 90) {
			t.Fatalf("unsafe duplicate selection, conflict=%v: %+v", conflict, got)
		}
	}
}
