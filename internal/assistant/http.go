package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/acp/providers"
	"github.com/RoundpenAI/roundpen/internal/agentsession"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/assistticket"
	"github.com/RoundpenAI/roundpen/internal/policy"
	"github.com/RoundpenAI/roundpen/internal/promptsuggest"
	"github.com/RoundpenAI/roundpen/internal/storage"

	"github.com/RoundpenAI/roundpen/internal/httpx"
)

// SessionStarter starts an ACP session bound to an assistant.
type SessionStarter interface {
	StartForAssistant(ctx context.Context, user *storage.User, assistantID, title string) (*agentsession.Session, error)
}

// IMSyncer reloads IM connectors after channel config changes.
type IMSyncer interface {
	Sync(ctx context.Context, a *Assistant) error
}

// Handler serves /v1/assistants.
type Handler struct {
	Store    *Store
	Sessions *agentsession.Store
	Starter  SessionStarter
	Tickets  *assistticket.Store
	Denials  *policy.DenialStore
	IM       IMSyncer
	// OnDisabled runs after an assistant is disabled, so standing routines can pause.
	OnDisabled func(ctx context.Context, assistantID string)
	// OnTicketResolved runs after an assist ticket is resolved.
	OnTicketResolved func(ctx context.Context, t *assistticket.Ticket)
	// OnList runs after EnsureSystem (e.g. seed NAS scene-pack assistants).
	OnList func(ctx context.Context, user *storage.User) error
	// Suggest resolves server- or LLM-backed empty-session starter prompts.
	Suggest *promptsuggest.Service
}

// Mount registers routes.
func (h *Handler) Mount(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/assistants", h.list)
	mux.HandleFunc("POST /v1/assistants", h.create)
	mux.HandleFunc("GET /v1/assistants/{id}", h.get)
	mux.HandleFunc("PATCH /v1/assistants/{id}", h.patch)
	mux.HandleFunc("POST /v1/assistants/{id}/ensure-session", h.ensureSession)
	mux.HandleFunc("GET /v1/assistants/{id}/activity", h.activity)
	mux.HandleFunc("POST /v1/assistants/{id}/policy/check", h.policyCheck)
	mux.HandleFunc("GET /v1/assistants/{id}/assist-tickets", h.listTickets)
	mux.HandleFunc("POST /v1/assistants/{id}/assist-tickets", h.createTicket)
	mux.HandleFunc("POST /v1/assist-tickets/{id}/resolve", h.resolveTicket)
	mux.HandleFunc("GET /v1/me/assist-tickets/pending", h.pendingTickets)
	mux.HandleFunc("POST /v1/assistants/{id}/im/weixin/begin", h.weixinBegin)
	mux.HandleFunc("POST /v1/assistants/{id}/im/weixin/poll", h.weixinPoll)
	mux.HandleFunc("GET /v1/assistants/{id}/suggested-prompts", h.suggestedPrompts)
}

func (h *Handler) suggestedPrompts(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	a, err := h.ownedAssistant(r.Context(), user, r.PathValue("id"))
	if err != nil {
		writeAssistantErr(w, err)
		return
	}
	sessionID := strings.TrimSpace(r.URL.Query().Get("sessionId"))
	if h.Suggest == nil {
		httpx.WriteJSON(w, http.StatusOK, promptsuggest.Result{
			Prompts: []string{},
			Source:  promptsuggest.SourceNone,
		})
		return
	}
	if r.URL.Query().Get("configuredOnly") == "true" {
		httpx.WriteJSON(w, http.StatusOK, h.Suggest.Configured(a.Kind))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, h.Suggest.Suggest(r.Context(), suggestInput(a), sessionID))
}

func suggestInput(a *Assistant) promptsuggest.AssistantInput {
	if a == nil {
		return promptsuggest.AssistantInput{}
	}
	caps := make([]string, 0, 4)
	if a.Capabilities.Shell {
		caps = append(caps, "shell")
	}
	if a.Capabilities.Browser {
		caps = append(caps, "browser")
	}
	if a.Capabilities.Mobile {
		caps = append(caps, "mobile")
	}
	if a.Capabilities.Desktop {
		caps = append(caps, "desktop")
	}
	grants := make([]string, 0, len(a.DirectoryGrants))
	for _, g := range a.DirectoryGrants {
		path := strings.TrimSpace(g.Path)
		if path == "" {
			continue
		}
		mode := strings.TrimSpace(g.Mode)
		if mode == "" {
			mode = "read"
		}
		grants = append(grants, path+" ("+mode+")")
	}
	return promptsuggest.AssistantInput{
		ID:           a.ID,
		Name:         a.Name,
		Bio:          a.Bio,
		Kind:         a.Kind,
		Capabilities: strings.Join(caps, ","),
		Network:      a.NetworkTier,
		Grants:       grants,
	}
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	sys, err := h.Store.EnsureSystem(r.Context(), user.Username)
	if err != nil {
		httpx.WriteErrOrInternal(w, r, err, nil)
		return
	}
	if h.Sessions != nil && sys != nil {
		if _, err := h.Store.AttachOrphanSessions(r.Context(), user.Username, sys.ID); err != nil {
			httpx.WriteErrOrInternal(w, r, err, nil)
			return
		}
	}
	if h.OnList != nil {
		if err := h.OnList(r.Context(), user); err != nil {
			httpx.WriteErrOrInternal(w, r, err, nil)
			return
		}
	}
	list, err := h.Store.ListByUser(r.Context(), user.Username)
	if err != nil {
		httpx.WriteErrOrInternal(w, r, err, nil)
		return
	}
	if list == nil {
		list = []*Assistant{}
	}
	for _, a := range list {
		h.fillPrimarySession(r.Context(), user.Username, a)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"assistants": sanitizeList(list)})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	var body struct {
		Name         string        `json:"name"`
		Bio          string        `json:"bio"`
		IdentityMode string        `json:"identityMode"`
		Preset       string        `json:"preset"`
		Capabilities *Capabilities `json:"capabilities"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.IdentityMode == "" {
		body.IdentityMode = IdentityProxyUser
	}
	a, err := h.Store.Create(r.Context(), user.Username, CreateInput{
		Name:         body.Name,
		Bio:          body.Bio,
		IdentityMode: body.IdentityMode,
		Preset:       body.Preset,
		Capabilities: body.Capabilities,
	})
	if err != nil {
		if strings.Contains(err.Error(), "required") || strings.Contains(err.Error(), "must be") {
			httpx.WriteErr(w, http.StatusBadRequest, err.Error())
			return
		}
		httpx.WriteErrOrInternal(w, r, err, nil)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, sanitizeAssistant(a))
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	a, err := h.ownedAssistant(r.Context(), user, r.PathValue("id"))
	if err != nil {
		writeAssistantErr(w, err)
		return
	}
	h.fillPrimarySession(r.Context(), user.Username, a)
	httpx.WriteJSON(w, http.StatusOK, sanitizeAssistant(a))
}

func (h *Handler) patch(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	id := r.PathValue("id")
	cur, err := h.ownedAssistant(r.Context(), user, id)
	if err != nil {
		writeAssistantErr(w, err)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	var body struct {
		Name                  *string           `json:"name"`
		Bio                   *string           `json:"bio"`
		IdentityMode          *string           `json:"identityMode"`
		ConfirmIdentityChange bool              `json:"confirmIdentityChange"`
		Capabilities          *Capabilities     `json:"capabilities"`
		NetworkTier           *string           `json:"networkTier"`
		NetworkAllowlist      *[]string         `json:"networkAllowlist"`
		DirectoryGrants       *[]DirectoryGrant `json:"directoryGrants"`
		Status                *string           `json:"status"`
		ImChannels            *ImChannels       `json:"imChannels"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if body.IdentityMode != nil && *body.IdentityMode != cur.IdentityMode && !body.ConfirmIdentityChange {
		httpx.WriteErr(w, http.StatusBadRequest, "confirmIdentityChange required to change identityMode")
		return
	}
	updated, err := h.Store.Update(r.Context(), id, UpdateInput{
		Name:             body.Name,
		Bio:              body.Bio,
		IdentityMode:     body.IdentityMode,
		Capabilities:     body.Capabilities,
		NetworkTier:      body.NetworkTier,
		NetworkAllowlist: body.NetworkAllowlist,
		DirectoryGrants:  body.DirectoryGrants,
		Status:           body.Status,
		ImChannels:       body.ImChannels,
	})
	if err != nil {
		if errors.Is(err, ErrSystemUndeletable) {
			httpx.WriteErr(w, http.StatusForbidden, "系统助手不可删除")
			return
		}
		if strings.Contains(err.Error(), "required") || strings.Contains(err.Error(), "must be") {
			httpx.WriteErr(w, http.StatusBadRequest, err.Error())
			return
		}
		httpx.WriteErrOrInternal(w, r, err, nil)
		return
	}
	if body.ImChannels != nil || (body.Status != nil && *body.Status == StatusDisabled) {
		h.syncIM(r.Context(), updated)
	}
	if body.Status != nil && *body.Status == StatusDisabled && h.OnDisabled != nil {
		h.OnDisabled(r.Context(), updated.ID)
	}
	h.fillPrimarySession(r.Context(), user.Username, updated)
	httpx.WriteJSON(w, http.StatusOK, sanitizeAssistant(updated))
}

func (h *Handler) ensureSession(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	a, err := h.ownedAssistant(r.Context(), user, r.PathValue("id"))
	if err != nil {
		writeAssistantErr(w, err)
		return
	}
	if h.Sessions != nil {
		list, err := h.Sessions.ListByAssistant(r.Context(), user.Username, a.ID, 1)
		if err != nil {
			httpx.WriteErrOrInternal(w, r, err, nil)
			return
		}
		if len(list) > 0 {
			existing := list[0]
			// Prefer an in-process provider when present. Sandbox-backed
			// sessions (e.g. legacy claude) are skipped so we can open a
			// sysadmin chat without QEMU for now.
			if meta, ok := providers.ByID(providers.Default(), existing.ProviderID); ok && !providers.NeedsSandbox(meta) {
				httpx.WriteJSON(w, http.StatusOK, map[string]any{"sessionId": existing.ID})
				return
			}
		}
	}
	if h.Starter == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, "session starter not configured")
		return
	}
	sess, err := h.Starter.StartForAssistant(r.Context(), user, a.ID, a.Name)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"sessionId": sess.ID})
}

func (h *Handler) fillPrimarySession(ctx context.Context, userID string, a *Assistant) {
	if h.Sessions == nil || a == nil {
		return
	}
	list, err := h.Sessions.ListByAssistant(ctx, userID, a.ID, 1)
	if err != nil || len(list) == 0 {
		return
	}
	a.PrimarySessionID = list[0].ID
}

func (h *Handler) syncIM(ctx context.Context, a *Assistant) {
	if h.IM == nil || a == nil {
		return
	}
	_ = h.IM.Sync(ctx, a)
}

func sanitizeAssistant(a *Assistant) *Assistant {
	if a == nil {
		return nil
	}
	out := *a
	out.ImChannels = SanitizeImChannels(a.ImChannels)
	return &out
}

func sanitizeList(list []*Assistant) []*Assistant {
	out := make([]*Assistant, len(list))
	for i, a := range list {
		out[i] = sanitizeAssistant(a)
	}
	return out
}

func (h *Handler) ownedAssistant(ctx context.Context, user *storage.User, id string) (*Assistant, error) {
	a, err := h.Store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.UserID != user.Username && user.Role != storage.RoleAdmin {
		return nil, errForbidden
	}
	return a, nil
}

var errForbidden = errors.New("forbidden")

func writeAssistantErr(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, "not found")
		return
	}
	if errors.Is(err, errForbidden) {
		httpx.WriteErr(w, http.StatusForbidden, "forbidden")
		return
	}
	httpx.WriteErrOrInternal(w, nil, err, nil)
}
