package agentapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/browsetask"
	"github.com/RoundpenAI/roundpen/internal/policy"
)

func (h *Handler) mountTasks(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/browser-tasks", h.listBrowserTasks)
	mux.HandleFunc("POST /v1/browser-tasks", h.createBrowserTask)
}

func (h *Handler) listBrowserTasks(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if h.Tasks == nil {
		writeJSON(w, http.StatusOK, map[string]any{"tasks": []any{}})
		return
	}
	list, err := h.Tasks.ListByUser(r.Context(), user.Username, 30)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []*browsetask.Task{}
	}
	// Prompt is only needed when starting a chat; keep the list compact.
	for _, t := range list {
		if t != nil {
			t.Prompt = ""
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": list})
}

type createTaskReq struct {
	Kind  string `json:"kind"`
	URL   string `json:"url"`
	Brief string `json:"brief"`
}

const browserSetupHint = "请先在设置中配置 Docker Browserless 或远程浏览器服务的 CDP 地址"

func (h *Handler) createBrowserTask(w http.ResponseWriter, r *http.Request) {
	user := auth.GetUser(r.Context())
	if user == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if h.ACP == nil || h.Store == nil {
		writeErr(w, http.StatusServiceUnavailable, "agent sessions not configured")
		return
	}
	var req createTaskReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "invalid body")
		return
	}
	kind, err := browsetask.NormalizeKind(req.Kind)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	startURL, err := browsetask.MustStartURL(req.URL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	brief := strings.TrimSpace(req.Brief)
	title := browsetask.TitleFor(kind, startURL)
	prompt := browsetask.PromptFor(kind, startURL, brief)

	a, err := h.Assistants.ExecutionAssistant(r.Context(), user.Username, "")
	if err != nil || !a.Capabilities.Browser {
		writeErr(w, http.StatusForbidden, "请先在系统助手详情中开启浏览器能力")
		return
	}
	if d := policy.CheckNetwork(&policy.Profile{NetworkTier: a.NetworkTier, NetworkAllowlist: a.NetworkAllowlist}, startURL); !d.Allowed {
		writeErr(w, http.StatusForbidden, d.Reason)
		return
	}
	if h.Hub == nil || !h.Hub.Configured() {
		writeErr(w, http.StatusServiceUnavailable, browserSetupHint)
		return
	}
	sess, err := h.startSession(r.Context(), user, title, DefaultAssistantProvider, a.ID)
	if err != nil {
		writeSessionStartErr(w, err)
		return
	}

	var task *browsetask.Task
	if h.Tasks != nil {
		task, err = h.Tasks.Create(r.Context(), user.Username, kind, startURL, brief, sess.ID, prompt)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
	} else {
		task = &browsetask.Task{
			Kind: kind, URL: startURL, Brief: brief, SessionID: sess.ID, Status: "open", Prompt: prompt,
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"task":      task,
		"session":   sess,
		"prompt":    prompt,
		"sessionId": sess.ID,
	})
}
