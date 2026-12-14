package vcs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"
)

// RemoteRepo is a repository the user can bind to a Project or Run.
type RemoteRepo struct {
	FullName    string `json:"fullName"` // includes nested GitLab groups
	Name        string `json:"name"`
	Owner       string `json:"owner"`
	CloneURL    string `json:"cloneUrl"`
	HTMLURL     string `json:"htmlUrl,omitempty"`
	Private     bool   `json:"private"`
	Description string `json:"description,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
}

var repoHost = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9.-]*(:[0-9]{1,5})?$`)
var repoPath = regexp.MustCompile(`^[a-zA-Z0-9._-]+(/[a-zA-Z0-9._-]+)+$`)

func ValidRepoHost(host string) bool { return repoHost.MatchString(host) }

// Build the URL from a configured host and namespace, never from a supplied clone URL.
func HTTPSCloneURL(host, fullName string) string {
	if !ValidRepoHost(host) || !repoPath.MatchString(fullName) || path.Clean(fullName) != fullName || strings.HasPrefix(fullName, "../") {
		return ""
	}
	return "https://" + host + "/" + fullName + ".git"
}

func ListGitHubRepos(ctx context.Context, client *http.Client, token string) ([]RemoteRepo, error) {
	return ListRepos(ctx, client, KindGitHub, "github.com", token, false)
}

// ListRepos only contacts the configured HTTPS host (api.github.com for public GitHub).
func ListRepos(ctx context.Context, client *http.Client, kind Kind, host, token string, pat bool) ([]RemoteRepo, error) {
	token = strings.TrimSpace(token)
	if token == "" || !ValidRepoHost(host) {
		return nil, fmt.Errorf("invalid Git connection")
	}
	base := "https://" + host
	auth := "Bearer " + token
	var endpoint string
	perPage := 100
	switch kind {
	case KindGitHub:
		api := base + "/api/v3"
		if host == "github.com" {
			api = "https://api.github.com"
		}
		endpoint = api + "/user/repos?per_page=100&sort=updated&affiliation=owner,collaborator,organization_member"
	case KindGitLab:
		endpoint = base + "/api/v4/projects?membership=true&per_page=100&order_by=last_activity_at&sort=desc"
	case KindGitea:
		if pat {
			auth = "token " + token
		}
		perPage = 50
		endpoint = base + "/api/v1/user/repos?limit=50"
	default:
		return nil, fmt.Errorf("unsupported Git host")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var httpClient http.Client
	if client != nil {
		httpClient = *client
	}
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	out := make([]RemoteRepo, 0)
	for page := 1; page*perPage <= 500; page++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s&page=%d", endpoint, page), nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", auth)
		if kind == KindGitHub {
			req.Header.Set("Accept", "application/vnd.github+json")
			req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("%s repos HTTP %d", kind, resp.StatusCode)
		}
		if err != nil {
			return nil, err
		}
		var rows []struct {
			FullName    string `json:"full_name"`
			Private     bool   `json:"private"`
			Description string `json:"description"`
			UpdatedAt   string `json:"updated_at"`
			// GitLab uses the project path, not the display name.
			Namespace  string `json:"path_with_namespace"`
			Visibility string `json:"visibility"`
			EmptyRepo  bool   `json:"empty_repo"`
		}
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, fmt.Errorf("decode %s repos: %w", kind, err)
		}
		for _, r := range rows {
			if kind == KindGitLab {
				r.FullName = r.Namespace
				r.Private = r.Visibility != "public"
			}
			clone := HTTPSCloneURL(host, r.FullName)
			if clone == "" || r.EmptyRepo {
				continue
			}
			out = append(out, RemoteRepo{
				FullName: r.FullName, Name: path.Base(r.FullName), Owner: path.Dir(r.FullName),
				CloneURL: clone, HTMLURL: base + "/" + r.FullName, Private: r.Private,
				Description: r.Description, UpdatedAt: r.UpdatedAt,
			})
		}
		if len(rows) < perPage {
			break
		}
	}
	return out, nil
}
