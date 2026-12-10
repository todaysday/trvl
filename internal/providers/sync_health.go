package providers

import "time"

// LogHealthSync records a health observation before a short-lived source
// process exits. It uses the same journal and redaction as LogHealth.
func LogHealthSync(entry HealthEntry) error {
	if entry.Timestamp == "" {
		entry.Timestamp = time.Now().UTC().Format(time.RFC3339)
	}
	return appendHealthEntry(entry)
}
