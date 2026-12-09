package ground

import (
	"strings"

	"github.com/MikkoParkkola/trvl/internal/models"
)

// withSwissUIC preserves the Swiss station registry shared by the Swiss
// transport API and ÖBB's ESN field (also used by swissStationID). Other ESN,
// EVA or provider-local numbers are not silently declared to be UIC IDs.
func withSwissUIC(stop models.GroundStop, id string) models.GroundStop {
	if len(id) != 7 || !strings.HasPrefix(id, "85") {
		return stop
	}
	for _, digit := range id {
		if digit < '0' || digit > '9' {
			return stop
		}
	}
	stop.ID, stop.IDNamespace = id, "uic"
	return stop
}
