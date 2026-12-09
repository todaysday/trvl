package travelmcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"strings"

	"github.com/MikkoParkkola/trvl/internal/mcpbridge"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func object(v any) map[string]any { m, _ := v.(map[string]any); return m }
func array(v any) []any           { a, _ := v.([]any); return a }
func stringValue(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case json.Number:
		return x.String()
	}
	return ""
}
func text(m map[string]any, key string) string { return stringValue(m[key]) }
func number(v any) float64 {
	var n float64
	switch x := v.(type) {
	case json.Number:
		n, _ = x.Float64()
	case float64:
		n = x
	case int:
		n = float64(x)
	}
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return 0
	}
	return n
}

func optionalInt(v any) *int {
	var n float64
	switch x := v.(type) {
	case json.Number:
		var err error
		n, err = x.Float64()
		if err != nil {
			return nil
		}
	case float64:
		n = x
	case int:
		n = float64(x)
	default:
		return nil
	}
	if n < 0 || math.IsNaN(n) || math.IsInf(n, 0) || n != math.Trunc(n) || n >= float64(math.MaxInt) {
		return nil
	}
	return ptr(int(n))
}
func stringsList(v any) []string {
	var out []string
	for _, x := range array(v) {
		if s := stringValue(x); s != "" {
			out = append(out, s)
		}
	}
	return out
}
func boolean(v any) *bool {
	b, ok := v.(bool)
	if !ok {
		return nil
	}
	return &b
}
func first(values ...string) string {
	for _, s := range values {
		if s != "" {
			return s
		}
	}
	return ""
}
func link(v any) string {
	s := stringValue(v)
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return ""
	}
	return s
}
func payload(r mcpbridge.Result) (map[string]any, error) {
	if len(r.Data) == 0 {
		return nil, errors.New("MCP source returned no structured JSON; search completeness is unknown")
	}
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(r.Data))
	dec.UseNumber()
	if err := dec.Decode(&m); err != nil || m == nil {
		return nil, models.ErrParseFailed
	}
	if ok, exists := m["ok"].(bool); exists && !ok {
		return nil, errors.New("source returned an error envelope")
	}
	if text(m, "status") == "error" || text(m, "status") == "failed" {
		return m, errors.New("source search failed")
	}
	return m, nil
}

func requireArray(m map[string]any, key string) ([]any, error) {
	v, ok := m[key]
	if !ok {
		return nil, models.ErrParseFailed
	}
	a, ok := v.([]any)
	if !ok {
		return nil, models.ErrParseFailed
	}
	return a, nil
}

func facts(source string, m map[string]any, rating, scale float64, count int, images, amenities []string) models.HotelSourceDetails {
	d := models.HotelSourceDetails{Source: source, Description: text(m, "description"), ImageURLs: images, Amenities: amenities}
	if rating > 0 {
		d.Rating = ptr(rating)
	}
	if scale > 0 {
		d.RatingScale = ptr(scale)
	}
	if count > 0 {
		d.ReviewCount = ptr(count)
	}
	return d
}

func sourceRef(source, namespace, id, url string) models.SourceRef {
	return models.SourceRef{Source: source, Namespace: namespace, ID: id, URL: url}
}

func checkArrayParse(raw, parsed int) error {
	if raw > 0 && parsed == 0 {
		return models.ErrParseFailed
	}
	if parsed < raw {
		return errors.New("some source entries could not be mapped; results are partial")
	}
	return nil
}

func cabinName(value string) string {
	switch strings.ToLower(value) {
	case "tour", "y", "economy", "":
		return "economy"
	case "tourplus", "w", "premium_economy":
		return "premium_economy"
	case "c", "j", "business":
		return "business"
	case "f", "first":
		return "first"
	}
	return value
}
