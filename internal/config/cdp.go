package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
)

const (
	CDPProviderAuto         = "auto"
	CDPProviderHost         = "host"
	CDPProviderRemote       = "remote"
	CDPProviderCloud        = "cloud"
	CDPProviderUnconfigured = "unconfigured"
)

// CDPConfig is the instance-wide browser connection policy. Keep credentials
// separate from the endpoint, which is visible in admin settings.
type CDPConfig struct {
	Provider string
	Endpoint string // ws(s) browser endpoint or http(s) DevTools discovery URL
	Token    string // optional Browserless query token
}

func loadCDP() (CDPConfig, error) {
	cfg := CDPConfig{
		Provider: os.Getenv("ROUNDPEN_CDP_PROVIDER"),
		Endpoint: os.Getenv("ROUNDPEN_CDP_ENDPOINT"),
		Token:    os.Getenv("ROUNDPEN_CDP_TOKEN"),
	}
	err := NormalizeCDP(&cfg)
	return cfg, err
}

// NormalizeCDP validates and fills defaults without echoing credentials.
func NormalizeCDP(c *CDPConfig) error {
	if c == nil {
		return fmt.Errorf("cdp config is nil")
	}
	c.Provider = strings.ToLower(strings.TrimSpace(c.Provider))
	c.Endpoint = strings.TrimSpace(c.Endpoint)
	c.Token = strings.TrimSpace(c.Token)
	switch c.Provider {
	case "", "docker": // Legacy settings use auto discovery from the configured URL.
		c.Provider = CDPProviderAuto
	case CDPProviderAuto, CDPProviderHost, CDPProviderRemote, CDPProviderCloud:
	default:
		return fmt.Errorf("cdp provider must be auto, host, remote, or cloud")
	}
	if c.Endpoint == "" {
		if c.Provider == CDPProviderRemote || c.Provider == CDPProviderCloud {
			return fmt.Errorf("cdp endpoint is required for provider %s", c.Provider)
		}
		return nil
	}
	u, err := url.Parse(c.Endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
		(u.Scheme != "ws" && u.Scheme != "wss" && u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("cdp endpoint must be a ws(s) or http(s) URL without credentials or fragment")
	}
	if port := u.Port(); port != "" || strings.HasSuffix(u.Host, ":") {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return fmt.Errorf("invalid cdp endpoint port")
		}
	}
	// Migrate old Browserless links without reordering or re-encoding other
	// query parameters. An independently configured token takes precedence.
	parts := strings.Split(u.RawQuery, "&")
	keep := parts[:0]
	for _, part := range parts {
		k, v, _ := strings.Cut(part, "=")
		key, keyErr := url.QueryUnescape(k)
		value, valErr := url.QueryUnescape(v)
		if keyErr != nil || valErr != nil {
			return fmt.Errorf("invalid cdp endpoint query")
		}
		if !strings.EqualFold(key, "token") {
			keep = append(keep, part)
		} else if c.Token == "" {
			c.Token = strings.TrimSpace(value)
		}
	}
	if len(keep) != len(parts) {
		u.RawQuery = strings.Join(keep, "&")
		c.Endpoint = u.String()
	}
	return nil
}

// ResolveCDPProvider never opts into running a local browser based on PATH.
func ResolveCDPProvider(cfg *Config, _ bool) string {
	if cfg == nil {
		return CDPProviderUnconfigured
	}
	cdp := cfg.CDP
	if NormalizeCDP(&cdp) != nil {
		return CDPProviderUnconfigured
	}
	if cdp.Provider == CDPProviderAuto {
		if cdp.Endpoint == "" {
			return CDPProviderUnconfigured
		}
		return CDPProviderRemote
	}
	return cdp.Provider
}

// BrowserConfigured reports configuration, without starting or probing Chrome.
func BrowserConfigured(cfg *Config) bool {
	return ResolveCDPProvider(cfg, false) != CDPProviderUnconfigured
}

// CDPHint explains the resolved provider for the settings UI.
func CDPHint(cfg *Config, hostChromeFound bool) string {
	switch ResolveCDPProvider(cfg, hostChromeFound) {
	case CDPProviderHost:
		if strings.TrimSpace(cfg.CDP.Endpoint) != "" {
			return "Connects to the configured Chrome endpoint for local debugging."
		}
		if !hostChromeFound {
			return "Local debugging requires Chrome or Chromium on PATH or CHROME_PATH."
		}
		return "Starts Chrome on the API host for local debugging."
	case CDPProviderRemote, CDPProviderCloud:
		return "Connects to Browserless or another remote Chrome service over CDP."
	default:
		return "Configure a Docker Browserless or remote Chrome CDP endpoint to enable browser tools."
	}
}
