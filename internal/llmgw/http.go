package llmgw

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/storage"
)

// Mount registers relay and admin routes on mux.
//
// Relay (virtual-key auth; exempt from control-plane API key):
//
//	/llmgw/<provider id>/...   (openai and anthropic are the seeded ids)
//
// Admin (control-plane API key):
//
//	GET /v1/llmgw/vendors
//	GET /v1/llmgw/logs
//	GET /v1/llmgw/logs/{id}
//	GET /v1/llmgw/stats
//	GET /v1/llmgw/free-usage
//	GET /v1/llmgw/setup
//
// Session auth:
//
//	GET /v1/me/free-usage
func (g *Gateway) Mount(mux *http.ServeMux) {
	mux.HandleFunc("/llmgw/", g.serveRelay)

	mux.HandleFunc("GET /v1/llmgw/vendors", g.handleVendors)
	mux.HandleFunc("GET /v1/llmgw/virtual-keys", auth.RequireAdmin(g.handleVirtualKeys))
	mux.HandleFunc("GET /v1/llmgw/logs", auth.RequireAdmin(g.handleLogs))
	mux.HandleFunc("GET /v1/llmgw/logs/{id}", auth.RequireAdmin(g.handleLogDetail))
	mux.HandleFunc("GET /v1/llmgw/stats", auth.RequireAdmin(g.handleStats))
	mux.HandleFunc("GET /v1/llmgw/free-usage", auth.RequireAdmin(g.handleAdminFreeUsage))
	mux.HandleFunc("GET /v1/llmgw/setup", auth.RequireAdmin(g.handleSetup))
	mux.HandleFunc("GET /v1/me/free-usage", g.handleMyFreeUsage)
}

func (g *Gateway) handleVendors(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, Vendors())
}

func (g *Gateway) handleVirtualKeys(w http.ResponseWriter, _ *http.Request) {
	// External client keys are no longer issued. Docker agents receive a
	// per-user key in their environment; it is not listed here.
	httpx.WriteJSON(w, http.StatusOK, []struct{}{})
}

func (g *Gateway) handleLogs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	logs, err := g.store.ListTransactions(r.Context(), ListOptions{
		VirtualKey: q.Get("virtual_key"),
		Provider:   q.Get("provider"),
		Limit:      parseIntDefault(q.Get("limit"), 100),
		Offset:     parseIntDefault(q.Get("offset"), 0),
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, logs)
}

type logDetail struct {
	Transaction
	RequestBody              string `json:"request_body,omitempty"`
	ResponseBody             string `json:"response_body,omitempty"`
	UpstreamRequestBody      string `json:"upstream_request_body,omitempty"`
	RequestTruncated         bool   `json:"request_truncated,omitempty"`
	ResponseTruncated        bool   `json:"response_truncated,omitempty"`
	UpstreamRequestTruncated bool   `json:"upstream_request_truncated,omitempty"`
}

func (g *Gateway) handleLogDetail(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		httpx.WriteErr(w, http.StatusBadRequest, "invalid id")
		return
	}
	tx, bodies, err := g.store.GetTransaction(r.Context(), id)
	if errors.Is(err, storage.ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	detail := logDetail{Transaction: tx}
	if bodies != nil {
		detail.RequestBody = bodies.Request
		detail.ResponseBody = bodies.Response
		detail.UpstreamRequestBody = bodies.UpstreamRequest
		detail.RequestTruncated = bodies.RequestTruncated
		detail.ResponseTruncated = bodies.ResponseTruncated
		detail.UpstreamRequestTruncated = bodies.UpstreamRequestTruncated
	}
	httpx.WriteJSON(w, http.StatusOK, detail)
}

func (g *Gateway) handleMyFreeUsage(w http.ResponseWriter, r *http.Request) {
	u := auth.GetUser(r.Context())
	if u == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	usage, err := g.store.GetFreeUsage(r.Context(), u.Username)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, usage)
}

func (g *Gateway) handleAdminFreeUsage(w http.ResponseWriter, r *http.Request) {
	if user := strings.TrimSpace(r.URL.Query().Get("user")); user != "" {
		usage, err := g.store.GetFreeUsage(r.Context(), user)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, "internal error")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, usage)
		return
	}
	list, err := g.store.ListFreeUsage(r.Context(), parseIntDefault(r.URL.Query().Get("limit"), 200))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (g *Gateway) handleStats(w http.ResponseWriter, r *http.Request) {
	stats, err := g.store.Stats(r.Context(), r.URL.Query().Get("virtual_key"))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, stats)
}

type setupProvider struct {
	Enabled    bool   `json:"enabled"`
	Protocol   string `json:"protocol,omitempty"`
	PathPrefix string `json:"path_prefix"`
	BaseURL    string `json:"base_url,omitempty"`
}

type setupModel struct {
	Alias  string `json:"alias"`
	Type   string `json:"type"`
	Target string `json:"target,omitempty"`
	Regex  bool   `json:"regex,omitempty"`
}

type setupResponse struct {
	BaseURL          string                   `json:"base_url"`
	Providers        map[string]setupProvider `json:"providers"`
	DownstreamModels map[string][]setupModel  `json:"downstream_models"`
}

func (g *Gateway) handleSetup(w http.ResponseWriter, r *http.Request) {
	upstreams := g.Upstreams()
	out := setupResponse{
		BaseURL:          publicBaseURL(r, g.publicBase()),
		Providers:        map[string]setupProvider{},
		DownstreamModels: map[string][]setupModel{},
	}

	for _, u := range upstreams {
		if !u.Enabled {
			continue
		}
		out.Providers[u.Provider] = setupProvider{
			Enabled:    true,
			Protocol:   u.Protocol,
			PathPrefix: "/llmgw/" + u.Provider,
			BaseURL:    u.BaseURL,
		}
		out.DownstreamModels[u.Provider] = downstreamModels(u)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func downstreamModels(u Upstream) []setupModel {
	models := make([]setupModel, 0, len(u.ModelMap)+len(u.ModelPatterns))
	for alias, target := range u.ModelMap {
		models = append(models, setupModel{Alias: alias, Type: "exact", Target: target})
	}
	for _, p := range u.ModelPatterns {
		typ := "pattern"
		if p.Regex {
			typ = "regex"
		}
		models = append(models, setupModel{
			Alias:  p.Pattern,
			Type:   typ,
			Target: p.Target,
			Regex:  p.Regex,
		})
	}
	return models
}

func publicBaseURL(r *http.Request, configured string) string {
	if u := strings.TrimRight(strings.TrimSpace(configured), "/"); u != "" {
		return u
	}
	return httpx.DefaultTrust.Scheme(r) + "://" + httpx.DefaultTrust.Host(r)
}

func parseIntDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}
