package config_test

import (
	"strings"
	"testing"

	"github.com/RoundpenAI/roundpen/internal/config"
)

func TestResolveCDPProvider(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		provider, endpoint, want string
	}{
		{"", "", "unconfigured"},
		{"auto", "", "unconfigured"},
		{"docker", "", "unconfigured"},
		{"docker", "ws://browserless:3000", "remote"},
		{"auto", "wss://browser.example/chrome?launch=%7B%7D", "remote"},
		{"host", "", "host"},
		{"remote", "http://127.0.0.1:9222", "remote"},
		{"cloud", "https://service.example", "cloud"},
	} {
		cfg := &config.Config{CDP: config.CDPConfig{Provider: tc.provider, Endpoint: tc.endpoint}}
		for _, chrome := range []bool{true, false} {
			if got := config.ResolveCDPProvider(cfg, chrome); got != tc.want {
				t.Errorf("%+v with Chrome=%v: got %q", tc, chrome, got)
			}
		}
		if config.BrowserConfigured(cfg) != (tc.want != "unconfigured") {
			t.Errorf("unexpected configured state for %+v", tc)
		}
	}
	if config.BrowserConfigured(nil) || !strings.Contains(config.CDPHint(nil, true), "Browserless") {
		t.Error("missing CDP configuration must prompt for a remote endpoint")
	}
}

func TestNormalizeCDP(t *testing.T) {
	c := config.CDPConfig{Provider: " DOCKER ", Endpoint: " ws://browserless:3000/ ", Token: " secret "}
	if err := config.NormalizeCDP(&c); err != nil || c.Provider != "auto" || c.Endpoint != "ws://browserless:3000/" || c.Token != "secret" {
		t.Errorf("legacy provider normalization failed: %v", err)
	}
	for _, token := range []string{"", "override"} {
		cfg := config.CDPConfig{Endpoint: "wss://example?z=q%20r&Token=old%2Bkey&a=3&token=other", Token: token}
		if err := config.NormalizeCDP(&cfg); err != nil || cfg.Endpoint != "wss://example?z=q%20r&a=3" ||
			(token == "" && cfg.Token != "old+key") || (token != "" && cfg.Token != token) {
			t.Errorf("embedded token migration failed: %v", err)
		}
	}
	for _, endpoint := range []string{
		"", "secret", "ftp://secret", "ws://", "ws://user:secret@localhost", "ws://example/#secret",
		"wss://example?token=secret%zz", "http://localhost:secret/", "ws://localhost:65536", "http://localhost:0",
	} {
		cfg := &config.Config{CDP: config.CDPConfig{Provider: "remote", Endpoint: endpoint}}
		if err := config.NormalizeCDP(&cfg.CDP); err == nil || strings.Contains(err.Error(), "secret") || config.BrowserConfigured(cfg) {
			t.Errorf("expected invalid endpoint with redacted error, got %v", err)
		}
	}
}
