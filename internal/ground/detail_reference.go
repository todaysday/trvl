package ground

import (
	"net/url"
	"strconv"
	"strings"
)

// The URL carries public request context, not a user-selected fetch target.
// Callers rebuild requests from their constant endpoint and these allowlisted
// values. Credentials, fragments, alternate hosts and ambiguous queries fail
// closed before any network request.
func groundDetailQuery(rawURL, host, path string, keys ...string) (url.Values, bool) {
	if len(rawURL) > 8192 {
		return nil, false
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host != host || u.User != nil || u.Fragment != "" || u.Path != path {
		return nil, false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || len(q) != len(keys) {
		return nil, false
	}
	for _, key := range keys {
		values := q[key]
		if len(values) != 1 || values[0] == "" || strings.IndexFunc(values[0], func(r rune) bool { return r < ' ' || r == 127 }) >= 0 {
			return nil, false
		}
	}
	return q, true
}

func positiveDecimalID(id string) bool {
	if id == "" || id[0] == '0' {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	n, err := strconv.ParseInt(id, 10, 64)
	return err == nil && n > 0
}
