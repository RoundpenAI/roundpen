// Package gitcred mediates account-scoped Git Smart HTTP requests.
package gitcred

import (
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/settings"
)

const (
	ProviderGitHub  = "github"
	ProviderGitea   = "gitea"
	ProviderGitLab  = "gitlab"
	ProviderGeneric = "generic"
)

// Cred is one git host credential owned by a user.
type Cred struct {
	ID        string    `json:"id"`
	UserID    string    `json:"userId"`
	Provider  string    `json:"provider"`
	Host      string    `json:"host"`
	Username  string    `json:"username"`
	Label     string    `json:"label,omitempty"`
	Token     string    `json:"token,omitempty"`
	HasToken  bool      `json:"hasToken"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// SanitizeForResponse masks the token.
func (c Cred) SanitizeForResponse() Cred {
	out := c
	out.HasToken = strings.TrimSpace(c.Token) != ""
	out.Token = settings.MaskSecret(c.Token)
	return out
}

func normalizeProvider(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case ProviderGitHub, "gh":
		return ProviderGitHub
	case ProviderGitLab, "glab", "gitlab.com":
		return ProviderGitLab
	case ProviderGitea, "tea", "gogs":
		return ProviderGitea
	case ProviderGeneric, "git":
		return ProviderGeneric
	default:
		return ProviderGitea
	}
}

func inferProvider(host string) string {
	h := normalizeHost(host)
	switch {
	case h == "github.com" || strings.HasSuffix(h, ".github.com"):
		return ProviderGitHub
	case h == "gitlab.com" || strings.Contains(h, "gitlab"):
		return ProviderGitLab
	default:
		return ProviderGitea
	}
}

func authUsername(provider, username string) string {
	if u := strings.TrimSpace(username); u != "" {
		return u
	}
	switch provider {
	case ProviderGitHub:
		return "x-access-token"
	case ProviderGitLab:
		return "oauth2"
	default:
		return "git"
	}
}

// Accept pasted HTTPS, SSH and SCP-style Git URLs. The canonical authority
// also becomes part of a Git config key, so accept only plain DNS names/IPv4
// and optional numeric ports.
func normalizeHost(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "git@") {
		s, _, _ = strings.Cut(strings.TrimPrefix(s, "git@"), ":")
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || (u.User != nil && (u.Scheme != "ssh" || u.User.String() != "git")) {
		return ""
	}
	if u.Scheme != "https" && u.Scheme != "http" && u.Scheme != "ssh" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if len(host) > 253 || strings.HasSuffix(u.Host, ":") {
		return ""
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return ""
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return ""
			}
		}
	}
	if port := u.Port(); port != "" && u.Scheme != "ssh" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return ""
		}
		host += ":" + port
	}
	return host
}
