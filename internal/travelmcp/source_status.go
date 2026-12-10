package travelmcp

import "errors"

// ConfigurationStatus describes configuration only; it does not probe a source.
func ConfigurationStatus(source string) string {
	_, err := sourceConfig(source)
	switch {
	case err == nil:
		return "configured"
	case errors.Is(err, ErrDisabled):
		return "disabled"
	case errors.Is(err, ErrNotConfigured):
		return "not_configured"
	default:
		return "invalid_configuration"
	}
}
