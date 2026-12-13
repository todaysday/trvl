package hotels

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/MikkoParkkola/trvl/internal/batchexec"
	"github.com/MikkoParkkola/trvl/internal/models"
)

func TestGoogleHotelsFirstRefusalRetryInfo(t *testing.T) {
	for _, tc := range []struct {
		name                      string
		status                    int
		body, hint, reason, scope string
	}{
		{"local outage", 503, "busy", "", models.ReasonUnavailable, "google_hotels"},
		{"hinted outage", 503, "busy", "54", models.ReasonUnavailable, "google_shared"},
		{"exhausted", 200, `[["wrb.fr","AtySUc",null,null,null,[8]]]`, "", models.ReasonRateLimited, "google_shared"},
		{"internal", 200, `[["wrb.fr","AtySUc",null,null,null,[13]]]`, "", models.ReasonRateLimited, "google_hotels"},
		{"declined", 200, `[["wrb.fr","AtySUc",null,null,null,[9]]]`, "", models.ReasonOther, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			freshRateManager(t)
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Retry-After", tc.hint)
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			client := batchexec.NewTestClient(srv.URL)
			res, _, err := searchHotelsCall(t.Context(), client, "Test", discoveryOptions())
			if res == nil || hits.Load() != 1 {
				t.Fatalf("result %v err %v hits %d", res, err, hits.Load())
			}
			st := googleRowOf(t, res.ProviderStatuses)
			if st.EffectiveReason() != tc.reason || st.CooldownScope != tc.scope {
				t.Fatalf("wrong status %+v", st)
			}
			if tc.scope == "" {
				if st.FixHintCode != "GOOGLE_DECLINED" || st.RetryAt != "" || st.RetryAfterSeconds != 0 {
					t.Fatalf("unexpected retry %+v", st)
				}
			} else if st.RetryAt == "" || st.RetryAfterSeconds <= 0 || st.FixHintCode != "GOOGLE_COOLDOWN" || st.FixHint != "Retry Google Hotels after "+st.RetryAt {
				t.Fatalf("missing retry %+v", st)
			}
		})
	}
}
