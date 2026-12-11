package hotels

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
)

// This point query is advertised by Agoda's public search frontend and was
// verified against /graphql/search on 2026-12-11. It returns static property
// information, photos and review scores, not room availability or prices.
const agodaPropertyDetailsQuery = `query propertyDetailsSearch($PropertyDetailsRequest: PropertyDetailsRequest!, $ContentImagesRequest: ContentImagesRequest!, $ContentReviewScoreRequest: ContentReviewScoreRequest) {
  propertyDetailsSearch(PropertyDetailsRequest: $PropertyDetailsRequest) {
    propertyDetails {
      propertyId
      contentDetail {
        propertyId
        contentSummary {
          propertyId displayName propertyType description rating
          address { address1 address2 postalCode city { name } country { id name } }
          geoInfo { latitude longitude }
          propertyLinks { propertyPage }
        }
        contentImages(ContentImagesRequest: $ContentImagesRequest) {
          hotelImages { id caption providerId urls { key value } }
        }
        contentReviewScore(ContentReviewScoreRequest: $ContentReviewScoreRequest) {
          providerReviewScore {
            isDefault providerId cumulative { maxScore }
            demographics { allGuest { id reviewCount grades { id score cityAverage } } }
          }
        }
      }
    }
  }
}`

// AgodaDetailSupported accepts only Agoda's own numeric property ID. A
// seller's Agoda URL on another aggregator is not an Agoda property ID.
func AgodaDetailSupported(ref models.SourceRef) bool {
	if ref.Source != "agoda" || (ref.Namespace != "" && ref.Namespace != "agoda" && ref.Namespace != "agoda_property") {
		return false
	}
	switch ref.Kind {
	case "", "property", "hotel", "listing":
	default:
		return false
	}
	id, err := strconv.ParseInt(ref.ID, 10, 32)
	return err == nil && id > 0 && strconv.FormatInt(id, 10) == ref.ID
}

func AgodaPropertyDetails(ctx context.Context, ref models.SourceRef) (map[string]any, error) {
	if !AgodaDetailSupported(ref) {
		return nil, fmt.Errorf("Agoda details require an original numeric property ID")
	}
	if err := sources.Require(ctx, "agoda"); err != nil {
		return nil, err
	}
	if err := agodaLimiter.Wait(ctx); err != nil {
		return nil, err
	}
	id, _ := strconv.ParseInt(ref.ID, 10, 32)
	body, err := json.Marshal(map[string]any{
		"operationName": "propertyDetailsSearch", "query": agodaPropertyDetailsQuery,
		"variables": map[string]any{
			"PropertyDetailsRequest":    map[string]any{"propertyIds": []int64{id}},
			"ContentImagesRequest":      map[string]any{},
			"ContentReviewScoreRequest": map[string]any{"demographics": map[string]any{"filter": map[string]any{"defaultProviderOnly": true}}},
		},
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, agodaBaseURL+"/graphql/search", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "trvl/1.0 (https://github.com/todaysday/trvl)")
	req.Header.Set("AG-LANGUAGE-LOCALE", "en-us")
	req.Header.Set("AG-PAGE-TYPE-ID", "103")
	req.Header.Set("AG-CID", "-1")
	req.Header.Set("AG-CORRELATION-ID", agodaUUID())
	req.Header.Set("AG-REQUEST-ID", agodaUUID())
	req.Header.Set("AG-ANALYTICS-SESSION-ID", "-1")
	req.Header.Set("AG-REQUEST-ATTEMPT", "1")
	req.Header.Set("Origin", agodaBaseURL)
	req.Header.Set("Referer", agodaBaseURL+"/search")
	resp, err := agodaHTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Agoda property details: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Agoda property details HTTP %d; no new hotel search was started", resp.StatusCode)
	}
	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit {
		return nil, fmt.Errorf("Agoda property details exceeded the response limit or could not be read")
	}
	return parseAgodaPropertyDetails(raw, id)
}

func parseAgodaPropertyDetails(raw []byte, id int64) (map[string]any, error) {
	var envelope struct {
		Data struct {
			Details struct {
				Properties []struct {
					ID      int64          `json:"propertyId"`
					Content map[string]any `json:"contentDetail"`
				} `json:"propertyDetails"`
			} `json:"propertyDetailsSearch"`
		} `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || len(envelope.Errors) > 0 {
		return nil, fmt.Errorf("Agoda property details returned invalid data or GraphQL errors")
	}
	properties := envelope.Data.Details.Properties
	if len(properties) != 1 || properties[0].ID != id || properties[0].Content["propertyId"] != float64(id) {
		return nil, fmt.Errorf("Agoda property details did not confirm the requested property ID")
	}
	content := properties[0].Content
	property, _ := content["contentSummary"].(map[string]any)
	if property == nil || property["propertyId"] != float64(id) {
		return nil, fmt.Errorf("Agoda property summary did not confirm the requested property ID")
	}
	return map[string]any{
		"source": "agoda", "property_id": strconv.FormatInt(id, 10), "data_kind": "property_information",
		"property": property, "photos": content["contentImages"], "review_scores": content["contentReviewScore"],
		"availability_checked": false, "dates_checked": false, "pricing_checked": false, "room_occupancy_verified": false,
		"fetched_at": time.Now().UTC().Format(time.RFC3339),
		"notice":     "This original property lookup returns static information, photo URLs and review scores. Review scores are not review text. Requested stay dates, party availability, room prices and cancellation terms were not checked.",
	}, nil
}
