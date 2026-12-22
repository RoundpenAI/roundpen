package skillstore

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
	"github.com/RoundpenAI/roundpen/internal/httpx"
)

func (h *Handler) productPreference(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := auth.GetUser(ctx)
	if u == nil || auth.GetSessionID(ctx) == "" {
		w.WriteHeader(403)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, 200, map[string]bool{"analyticsAvailable": h.metrics != nil, "analytics": h.metrics.enabled(ctx, u.Username)})
}

// Browsers can report a visible module only. Lifecycle events come from the
// local database, never from URLs, DOM text, or client-provided identifiers.
func (h *Handler) productVisit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := auth.GetUser(ctx)
	if u == nil || auth.GetSessionID(ctx) == "" || r.Header.Get("X-Product-Metrics") != "1" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		w.WriteHeader(403)
		return
	}
	var body struct {
		Module string `json:"module"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 128))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF {
		w.WriteHeader(400)
		return
	}
	switch body.Module {
	case "assistants", "chat", "history", "projects", "issues", "routines", "workspace", "approvals", "browser", "store", "settings", "admin", "feedback":
	default:
		w.WriteHeader(400)
		return
	}
	if h.metrics != nil {
		if err := h.metrics.enqueue(ctx, u.Username, metricEvent{Module: body.Module, Kind: "visit"}); err != nil {
			w.WriteHeader(503)
			return
		}
	}
	w.WriteHeader(204)
}

// Each Run is counted once. Later user turns and outcomes share its reference
// but have their own stable event IDs. Never read prompts, paths or tool inputs.
const productQuery = `WITH bounds AS (
 SELECT greatest(since_at,product_since_at) AS since,
 greatest(product_cursor_at-interval '30 seconds',since_at,product_since_at,now()-interval '3 days') AS lo
 FROM skill_metrics_state
), changes AS (
 SELECT r.id AS run_id,r.id,r.started_at AS at,'run' AS kind FROM agent_runs r,bounds WHERE started_at>=lo AND started_at<$1
 UNION ALL
 SELECT r.id,r.id,r.finished_at,r.status FROM agent_runs r,bounds WHERE finished_at>=lo AND finished_at<$1
 UNION ALL
 SELECT m.run_id,m.id,m.created_at,'followup' FROM agent_messages m,bounds
 WHERE m.role='user' AND m.meta->>'type'='follow_up' AND m.created_at>=lo AND m.created_at<$1
), activity AS (
 SELECT s.user_id,c.id,c.at,c.kind,r.id AS run_id,CASE WHEN c.kind='followup' THEN c.at ELSE r.started_at END AS origin,
 CASE WHEN coalesce(m.meta->>'executor','')<>'' THEN 'opencode'
      WHEN t.sku IS NOT NULL OR a.skill_pack IS NOT NULL THEN 'skills'
      WHEN r.repository<>'' THEN 'git'
      WHEN s.project_id IS NOT NULL OR r.project_id IS NOT NULL THEN 'projects'
      ELSE 'chat' END AS module
 FROM changes c JOIN agent_runs r ON r.id=c.run_id JOIN agent_sessions s ON s.id=r.session_id
 LEFT JOIN assistants a ON s.assistant_id=a.id LEFT JOIN skill_metrics_sessions t ON t.session_id=s.id
 LEFT JOIN agent_messages m ON m.id=r.id WHERE s.kind='chat'
 UNION ALL
 SELECT user_id,id,created_at,'create','',created_at,'assistants' FROM assistants,bounds WHERE created_at>=lo AND created_at<$1
 UNION ALL
 SELECT user_id,id,created_at,'create','',created_at,'projects' FROM projects,bounds WHERE created_at>=lo AND created_at<$1
 UNION ALL
 SELECT user_id,id,created_at,'create','',created_at,'issues' FROM issues,bounds WHERE created_at>=lo AND created_at<$1
 UNION ALL
 SELECT user_id,id,created_at,'create','',created_at,'routines' FROM routines,bounds WHERE created_at>=lo AND created_at<$1
 UNION ALL
 SELECT user_id,id,started_at,'scheduled','',started_at,'routines' FROM routine_runs,bounds WHERE started_at>=lo AND started_at<$1
 UNION ALL
 SELECT user_id,id,created_at,'worker','',created_at,'workers' FROM agent_sessions,bounds WHERE kind='worker' AND created_at>=lo AND created_at<$1
 UNION ALL
 SELECT user_id,id,created_at,'request','',created_at,'approvals' FROM assist_tickets,bounds WHERE kind='permission' AND created_at>=lo AND created_at<$1
 UNION ALL
 SELECT user_id,id,resolved_at,status,'',created_at,'approvals' FROM assist_tickets,bounds
 WHERE kind='permission' AND status IN ('resolved','rejected','cancelled') AND resolved_at>=lo AND resolved_at<$1
)
 SELECT a.user_id,a.id,a.at,a.kind,a.run_id,a.module FROM activity a CROSS JOIN bounds b
 LEFT JOIN skill_metrics_preferences p ON p.user_id=a.user_id
 WHERE coalesce(p.enabled,true) AND a.origin>=greatest(b.since,p.since_at)`

func (m *metrics) collectProduct(ctx context.Context) error {
	var end time.Time
	if err := m.db.QueryRowContext(ctx, "SELECT now()").Scan(&end); err != nil {
		return err
	}
	rows, err := m.db.QueryContext(ctx, productQuery, end)
	if err != nil {
		return err
	}
	defer rows.Close()
	type item struct {
		user  string
		event metricEvent
	}
	var pending []item
	for rows.Next() {
		var user, id, run string
		var at time.Time
		var e metricEvent
		if err = rows.Scan(&user, &id, &at, &e.Kind, &run, &e.Module); err != nil {
			return err
		}
		e.At = at.UnixMilli()
		source := e.Module
		if run != "" {
			// Later project assignment or skill attribution must not duplicate a Run.
			source = "turn"
			e.Ref = m.hash("product-run", run)
		}
		e.ID = m.hash("product-"+source+"-"+e.Kind, id+"\x00"+at.UTC().Format(time.RFC3339Nano))
		pending = append(pending, item{user, e})
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, v := range pending {
		if err = m.enqueue(ctx, v.user, v.event); err != nil {
			return err
		}
	}
	_, err = m.db.ExecContext(ctx, "UPDATE skill_metrics_state SET product_cursor_at=$1", end)
	return err
}
