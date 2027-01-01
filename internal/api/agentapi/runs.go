package agentapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/devenv"
	"github.com/RoundpenAI/roundpen/internal/httpx"
	"github.com/RoundpenAI/roundpen/internal/rungit"
)

func (h *Handler) mountRuns(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/agent-sessions/{id}/repositories", h.repositories)
	mux.HandleFunc("POST /v1/agent-sessions/{id}/repositories", h.cloneRepository)
	mux.HandleFunc("GET /v1/agent-sessions/{id}/development", h.development)
	mux.HandleFunc("POST /v1/agent-sessions/{id}/development", h.development)
	mux.HandleFunc("POST /v1/agent-sessions/{id}/worktrees", h.checkout)
	mux.HandleFunc("GET /v1/agent-sessions/{id}/repository-files", h.repositoryFiles)
	mux.HandleFunc("GET /v1/runs", h.listRuns)
	mux.HandleFunc("GET /v1/runs/{runID}", h.getRun)
	mux.HandleFunc("GET /v1/runs/{runID}/outputs", h.runOutputs)
	mux.HandleFunc("GET /v1/runs/{runID}/outputs/{name}", h.runOutputs)
	mux.HandleFunc("PATCH /v1/runs/{runID}/project", h.assignRun)
	mux.HandleFunc("GET /v1/runs/{runID}/patch", h.getPatch)
	mux.HandleFunc("POST /v1/runs/{runID}/commit", h.commitRun)
}

func runOwner(w http.ResponseWriter, r *http.Request) string {
	w.Header().Set("Cache-Control", "private, no-store")
	if u := auth.GetUser(r.Context()); u != nil && u.Username != "" {
		return u.Username
	}
	httpx.WriteErr(w, http.StatusUnauthorized, "unauthorized")
	return ""
}

func runError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		httpx.WriteErr(w, http.StatusNotFound, "not found")
		return
	}
	httpx.WriteErrOrInternal(w, r, err, nil)
}

func (h *Handler) listRuns(w http.ResponseWriter, r *http.Request) {
	owner := runOwner(w, r)
	if owner == "" {
		return
	}
	q := r.URL.Query()
	runs, err := h.Store.ProjectRuns(r.Context(), owner, strings.TrimSpace(q.Get("q")), q.Get("status"), q.Get("before"), q.Get("project"))
	if err != nil {
		runError(w, r, err)
		return
	}
	next := ""
	if len(runs) > 30 {
		runs = runs[:30]
		next = runs[len(runs)-1].ID
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"runs": runs, "next": next})
}

func (h *Handler) getRun(w http.ResponseWriter, r *http.Request) {
	owner := runOwner(w, r)
	if owner == "" {
		return
	}
	run, err := h.Store.GetRun(r.Context(), owner, r.PathValue("runID"))
	if err != nil {
		runError(w, r, err)
		return
	}
	result := runDelivery{Run: run}
	if run.Status == "finished" || run.Status == "review" {
		result.Outputs = h.outputs(r.Context(), owner, run)
	}
	if r.URL.Query().Get("messages") == "false" {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"run": result})
		return
	}
	messages, err := h.Store.RunMessages(r.Context(), run)
	if err != nil {
		runError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"run": result, "messages": messages})
}

func (h *Handler) getPatch(w http.ResponseWriter, r *http.Request) {
	owner := runOwner(w, r)
	if owner == "" {
		return
	}
	if r.URL.Query().Get("preview") == "1" {
		run, err := h.Store.GetRun(r.Context(), owner, r.PathValue("runID"))
		if err != nil {
			runError(w, r, err)
			return
		}
		if h.RunGit == nil || run.Repository == "" || run.Git.Before == "" || (run.Status != "running" && run.Status != "approval") {
			httpx.WriteErr(w, http.StatusConflict, "Git baseline unavailable")
			return
		}
		// Only the final snapshot may be stored or used for delivery.
		preview := h.RunGit.After(r.Context(), owner, run)
		if run.Git.Issue != "" {
			httpx.WriteErr(w, http.StatusConflict, "Git preview unavailable")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(preview)
		return
	}
	patch, err := h.Store.Patch(r.Context(), owner, r.PathValue("runID"))
	if err != nil {
		runError(w, r, err)
		return
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": "run-" + r.PathValue("runID") + ".patch"}))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(patch)
}

func (h *Handler) commitRun(w http.ResponseWriter, r *http.Request) {
	owner := runOwner(w, r)
	if owner == "" {
		return
	}
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	var req struct {
		Message string `json:"message"`
	}
	if typ != "application/json" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req) != nil || strings.TrimSpace(req.Message) == "" || len(req.Message) > 4096 || strings.ContainsRune(req.Message, 0) {
		httpx.WriteErr(w, http.StatusBadRequest, "invalid commit message")
		return
	}
	run, err := h.Store.GetRun(r.Context(), owner, r.PathValue("runID"))
	if err != nil {
		runError(w, r, err)
		return
	}
	if h.RunGit == nil || run.Git.Commit != "" || (run.Status != "finished" && run.Status != "review") {
		httpx.WriteErr(w, http.StatusConflict, "Run cannot be committed")
		return
	}
	patch, err := h.Store.Patch(r.Context(), owner, run.ID)
	if err != nil {
		runError(w, r, err)
		return
	}
	if err = h.RunGit.Commit(r.Context(), owner, run, patch, strings.TrimSpace(req.Message)); err != nil {
		httpx.WriteErr(w, http.StatusConflict, err.Error())
		return
	}
	// Even if the response connection drops the ref already exists.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err = h.Store.SaveCommit(ctx, run.ID, run.Git); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "branch created but could not save commit metadata: "+run.Git.Branch)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, run)
}

func (h *Handler) repositories(w http.ResponseWriter, r *http.Request) {
	owner := runOwner(w, r)
	if owner == "" {
		return
	}
	repos, err := h.RunGit.Repositories(r.Context(), owner, r.PathValue("id"))
	if err != nil {
		repositoryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"repos": repos})
}

func (h *Handler) cloneRepository(w http.ResponseWriter, r *http.Request) {
	owner := runOwner(w, r)
	if owner == "" {
		return
	}
	var req struct {
		Host     string `json:"host"`
		FullName string `json:"fullName"`
	}
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if typ != "application/json" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&req) != nil || req.Host == "" || req.FullName == "" {
		httpx.WriteErr(w, http.StatusBadRequest, "invalid repository")
		return
	}
	repo, err := h.RunGit.Clone(r.Context(), owner, r.PathValue("id"), req.Host, req.FullName)
	if err != nil {
		repositoryError(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"path": repo})
}

func (h *Handler) development(w http.ResponseWriter, r *http.Request) {
	owner := runOwner(w, r)
	if owner == "" {
		return
	}
	req := devenv.Request{}
	prepare := r.Method == http.MethodPost
	if prepare {
		typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if typ != "application/json" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384)).Decode(&req) != nil {
			httpx.WriteErr(w, http.StatusBadRequest, "invalid environment request")
			return
		}
	} else {
		req.Repository = r.URL.Query().Get("repository")
		req.Template = r.URL.Query().Get("template")
	}
	result, err := h.RunGit.Development(r.Context(), owner, r.PathValue("id"), req, prepare)
	if err != nil {
		if errors.Is(err, devenv.ErrUnavailable) {
			httpx.WriteErr(w, http.StatusBadGateway, err.Error())
		} else {
			repositoryError(w, err)
		}
		return
	}
	httpx.WriteJSON(w, http.StatusOK, result)
}

func repositoryError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, rungit.ErrInvalid):
		httpx.WriteErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, rungit.ErrAccess):
		httpx.WriteErr(w, http.StatusForbidden, err.Error())
	case errors.Is(err, rungit.ErrConflict):
		httpx.WriteErr(w, http.StatusConflict, err.Error())
	default:
		httpx.WriteErr(w, http.StatusBadGateway, "could not prepare workspace repository")
	}
}

func (h *Handler) assignRun(w http.ResponseWriter, r *http.Request) {
	owner := runOwner(w, r)
	if owner == "" {
		return
	}
	var req struct {
		Key *string `json:"projectKey"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req) != nil || req.Key == nil {
		httpx.WriteErr(w, http.StatusBadRequest, "projectKey required")
		return
	}
	run, err := h.Store.AssignRun(r.Context(), owner, r.PathValue("runID"), *req.Key)
	if err != nil {
		runError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, run)
}

func (h *Handler) checkout(w http.ResponseWriter, r *http.Request) {
	sess, u, ok := h.loadSessionForUser(w, r)
	if !ok {
		return
	}
	var body struct {
		Repository string `json:"repository"`
	}
	typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if sess.UserID != u.Username || sess.ProjectID != "" || sess.Kind != "chat" || typ != "application/json" || json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body) != nil {
		httpx.WriteErr(w, http.StatusBadRequest, "invalid checkout")
		return
	}
	dest, err := h.RunGit.NewWorktree(r.Context(), u.Username, sess.ID, body.Repository)
	if err != nil {
		httpx.WriteErr(w, http.StatusConflict, "cannot create detached worktree")
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]string{"path": dest})
}

func (h *Handler) repositoryFiles(w http.ResponseWriter, r *http.Request) {
	sess, u, ok := h.loadSessionForUser(w, r)
	if !ok {
		return
	}
	if sess.UserID != u.Username {
		httpx.WriteErr(w, http.StatusForbidden, "forbidden")
		return
	}
	files, err := h.RunGit.Files(r.Context(), u.Username, sess.ID, r.URL.Query().Get("repository"), r.URL.Query().Get("q"))
	if err != nil {
		httpx.WriteErr(w, http.StatusConflict, "cannot list repository files")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"files": files})
}
