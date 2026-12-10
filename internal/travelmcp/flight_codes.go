package travelmcp

import (
	"regexp"
	"strings"
)

var (
	carrierCode       = regexp.MustCompile(`^([A-Z][A-Z0-9]|[0-9][A-Z])$`)
	numberWithCarrier = regexp.MustCompile(`^([A-Z][A-Z0-9]|[0-9][A-Z])[ -]?[0-9]{1,4}[A-Z]?$`)
)

// Some providers include the marketing carrier only in the flight number.
// Numeric flight numbers and airline names alone do not identify an IATA code.
func flightAirlineCode(explicit, number string) string {
	code := strings.ToUpper(strings.TrimSpace(explicit))
	if carrierCode.MatchString(code) {
		return code
	}
	if m := numberWithCarrier.FindStringSubmatch(strings.ToUpper(strings.TrimSpace(number))); m != nil {
		return m[1]
	}
	return ""
}
