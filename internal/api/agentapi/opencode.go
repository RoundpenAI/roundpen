package agentapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/acp/manager"
	"github.com/RoundpenAI/roundpen/internal/acp/opencode"
	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/routine"
	"github.com/RoundpenAI/roundpen/internal/storage"
)

func (h *Handler) openCodeGo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user := auth.GetUser(r.Context())
	if user == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var u *opencode.Usage
	var err error
	switch r.Method {
	case http.MethodGet:
		_, u, err = h.OpenCode.Check(r.Context(), user.Username)
		if errors.Is(err, opencode.ErrMissing) {
			err = nil
		}
	case http.MethodPut:
		var in struct {
			APIKey string `json:"apiKey"`
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in) != nil {
			httpx.WriteErr(w, http.StatusBadRequest, "invalid json")
			return
		}
		u, err = h.OpenCode.Connect(r.Context(), user.Username, strings.TrimSpace(in.APIKey))
	case http.MethodDelete:
		err = h.OpenCode.Disconnect(r.Context(), user.Username)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"connected": u != nil, "usage": u, "models": opencode.GoModels})
}

func (h *Handler) openCodePreferences(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := auth.GetUser(r.Context())
	if u == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var p opencode.Preferences
	var err error
	if r.Method == http.MethodPut {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
		dec.DisallowUnknownFields()
		if dec.Decode(&p) != nil {
			httpx.WriteErr(w, http.StatusBadRequest, "invalid preferences")
			return
		}
		err = h.OpenCode.SavePreferences(r.Context(), u.Username, p)
	} else {
		p, err = h.OpenCode.Preferences(r.Context(), u.Username)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, p)
}

// OpenCodeRoutine is called by the scheduler only, never by a chat action.
func (h *Handler) OpenCodeRoutine(ctx context.Context, u *storage.User, c routine.Claim, sessionID, text string) (bool, error) {
	if u == nil || u.Username != c.Routine.UserID {
		return true, errors.New("invalid routine owner")
	}
	p, err := h.OpenCode.Preferences(ctx, u.Username)
	if err != nil || p.Routine == "" {
		return false, err
	}
	sess, err := h.Store.Get(ctx, sessionID)
	if err != nil || sess.Kind != "routine" || sess.UserID != u.Username || sess.AssistantID != c.Routine.AssigneeAssistantID {
		return true, errors.New("invalid routine session")
	}
	runner, err := h.runnerFor(sess, u)
	if err != nil {
		return true, err
	}
	// An isolated CLI has no in-memory history when continuing or resuming.
	if !strings.HasPrefix(text, "This is scheduled run ") {
		text = routine.RenderPrompt(c, "") + "\n" + text
	}
	job := &manager.OpenCodeJob{RoutineKey: c.Routine.Key, RunKey: c.Run.Key, Hosts: c.Routine.Hosts}
	return true, runner.promptAndWait(ctx, text, p.Routine, job)
}

func (h *Handler) openCodeChat(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user := auth.GetUser(r.Context())
	if user == nil {
		httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var executor string
	var err error
	if r.Method == http.MethodPut {
		var input struct {
			Executor *string `json:"executor"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		dec.DisallowUnknownFields()
		if dec.Decode(&input) != nil || input.Executor == nil {
			httpx.WriteErr(w, http.StatusBadRequest, "invalid executor")
			return
		}
		executor = *input.Executor
		err = h.OpenCode.SaveChatExecutor(r.Context(), user.Username, executor)
	} else {
		executor, err = h.OpenCode.ChatExecutor(r.Context(), user.Username)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"executor": executor, "services": opencode.SystemServices(h.OpenCode.Items, user.Username)})
}
