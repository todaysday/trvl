package hotels

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// Only fixed, read-only query documents are passed by the source adapters.
// The original validated property host pins the public GraphQL request.
func rentalGraphQL(ctx context.Context, ref models.SourceRef, path, query string, variables map[string]any) (map[string]any, error) {
	site := rentalSites[ref.Source]
	if err := site.limiter.Wait(ctx); err != nil {
		return nil, err
	}
	u, _ := url.Parse(ref.URL)
	u.Path, u.RawPath, u.RawQuery = path, "", ""
	body, _ := json.Marshal(map[string]any{"query": query, "variables": variables})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", site.userAgent)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if ref.Source == "anyplace" {
		req.Header.Set("preferred-currency", sources.RequestUSD)
	}
	resp, err := rentalDetailClient(ref).Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s property query returned HTTP %d", ref.Source, resp.StatusCode)
	}
	const limit = 16 << 20
	response, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(response) > limit {
		return nil, fmt.Errorf("%s property response is incomplete or too large", ref.Source)
	}
	var result struct {
		Data   map[string]any
		Errors []any
	}
	if json.Unmarshal(response, &result) != nil || len(result.Errors) > 0 || result.Data == nil {
		return nil, fmt.Errorf("%s could not return the requested property data", ref.Source)
	}
	return result.Data, nil
}
