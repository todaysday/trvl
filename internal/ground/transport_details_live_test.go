package ground

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/MikkoParkkola/trvl/internal/models"
	"github.com/MikkoParkkola/trvl/internal/sources"
	"github.com/MikkoParkkola/trvl/internal/testutil"
)

// One bounded anonymous search and one exact original-reference follow-up per
// provider. No retry, alternate identity, login, reservation or checkout calls.
func TestLiveGroundOriginalReferenceDetails(t *testing.T) {
	testutil.RequireLiveIntegration(t)
	date := time.Now().UTC().AddDate(0, 0, 1).Format(time.DateOnly)
	for _, provider := range []string{"swiss_transport", "regiojet"} {
		t.Run(provider, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
			defer cancel()
			ctx, _ = sources.With(ctx, []string{provider})
			var rows []models.GroundRoute
			var err error
			if provider == "swiss_transport" {
				rows, err = SearchSwissTransport(ctx, "Zurich", "Bern", date)
			} else {
				rows, err = SearchRegioJet(ctx, 10202003, 10202002, date, SearchOptions{Currency: "EUR", Adults: 1})
			}
			var notice *models.ProviderNotice
			if err != nil && !errors.As(err, &notice) {
				testutil.SkipIfTransient(t, err)
				t.Fatal(err)
			}
			if len(rows) == 0 || len(rows[0].SourceRefs) == 0 || !DetailSupported(rows[0].SourceRefs[0]) {
				t.Fatal("live search supplied no complete original detail reference")
			}
			ref := rows[0].SourceRefs[0]
			details, err := TripDetails(ctx, ref)
			if err != nil {
				testutil.SkipIfTransient(t, err)
				t.Fatal(err)
			}
			if details["source"] != provider || details["schedule_checked"] != true {
				t.Fatalf("wrong live provider or schedule flags: %+v", details)
			}
			if provider == "swiss_transport" && (details["fare_checked"] != false || details["availability_checked"] != false) {
				t.Fatal("occupancy forecast was promoted to a live fare or seat quote")
			}
			if provider == "regiojet" && details["availability_checked"] != true {
				t.Fatal("route detail response no longer supplies availability")
			}
			t.Logf("%s original_id=%s date=%s schedule=%v fare=%v availability=%v", provider, ref.ID, date, details["schedule_checked"], details["fare_checked"], details["availability_checked"])
		})
	}
}
