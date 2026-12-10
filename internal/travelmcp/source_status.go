package travelmcp

import (
	"errors"
	"net/url"

	"github.com/MikkoParkkola/trvl/internal/mcpbridge"
)

func validSourceConnection(source string, cfg mcpbridge.Config) bool {
	if source == "12go" || source == "hotelscombined" {
		return cfg.Command == "" && cfg.URL == ""
	}
	if (cfg.Command == "") == (cfg.URL == "") {
		return false
	}
	if cfg.Command != "" {
		return cfg.Transport == "" || cfg.Transport == "stdio"
	}
	u, err := url.Parse(cfg.URL)
	return err == nil && u.User == nil && u.Host != "" && (u.Scheme == "http" || u.Scheme == "https") && (cfg.Transport == "" || cfg.Transport == "http" || cfg.Transport == "streamable-http")
}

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
