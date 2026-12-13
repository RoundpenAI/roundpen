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
)

func (h *Handler) mountRuns(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/runs", h.listRuns)
	mux.HandleFunc("GET /v1/runs/{runID}", h.getRun)
	mux.HandleFunc("GET /v1/runs/{runID}/patch", h.getPatch)
	mux.HandleFunc("POST /v1/runs/{runID}/commit", h.commitRun)
}

func runOwner(w http.ResponseWriter, r *http.Request) string {
	w.Header().Set("Cache-Control", "private, no-store")
	if u := auth.GetUser(r.Context()); u != nil && u.Username != "" {
		return u.Username
	}
	writeErr(w, 401, "unauthorized")
	return ""
}

func runError(w http.ResponseWriter, err error) {
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, 404, "not found")
		return
	}
	writeErr(w, 500, "could not load Run")
}

func (h *Handler) listRuns(w http.ResponseWriter, r *http.Request) {
	owner := runOwner(w, r)
	if owner == "" {
		return
	}
	q := r.URL.Query()
	runs, err := h.Store.Runs(r.Context(), owner, strings.TrimSpace(q.Get("q")), q.Get("status"), q.Get("before"))
	if err != nil {
		runError(w, err)
		return
	}
	next := ""
	if len(runs) > 30 {
		runs = runs[:30]
		next = runs[len(runs)-1].ID
	}
	writeJSON(w, 200, map[string]any{"runs": runs, "next": next})
}

func (h *Handler) getRun(w http.ResponseWriter, r *http.Request) {
	owner := runOwner(w, r)
	if owner == "" {
		return
	}
	run, err := h.Store.GetRun(r.Context(), owner, r.PathValue("runID"))
	if err != nil {
		runError(w, err)
		return
	}
	messages, err := h.Store.RunMessages(r.Context(), run)
	if err != nil {
		runError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"run": run, "messages": messages})
}

func (h *Handler) getPatch(w http.ResponseWriter, r *http.Request) {
	owner := runOwner(w, r)
	if owner == "" {
		return
	}
	patch, err := h.Store.Patch(r.Context(), owner, r.PathValue("runID"))
	if err != nil {
		runError(w, err)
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
		writeErr(w, 400, "invalid commit message")
		return
	}
	run, err := h.Store.GetRun(r.Context(), owner, r.PathValue("runID"))
	if err != nil {
		runError(w, err)
		return
	}
	if h.RunGit == nil || run.Git.Commit != "" || (run.Status != "finished" && run.Status != "review") {
		writeErr(w, 409, "Run cannot be committed")
		return
	}
	patch, err := h.Store.Patch(r.Context(), owner, run.ID)
	if err != nil {
		runError(w, err)
		return
	}
	if err = h.RunGit.Commit(r.Context(), owner, run, patch, strings.TrimSpace(req.Message)); err != nil {
		writeErr(w, 409, err.Error())
		return
	}
	// Even if the response connection drops the ref already exists.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err = h.Store.SaveCommit(ctx, run.ID, run.Git); err != nil {
		writeErr(w, 500, "branch created but could not save commit metadata: "+run.Git.Branch)
		return
	}
	writeJSON(w, 201, run)
}
