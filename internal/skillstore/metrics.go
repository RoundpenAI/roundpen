package skillstore

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/RoundpenAI/roundpen/internal/api/auth"
)

type metrics struct {
	db   *sql.DB
	hub  *hub
	key  ed25519.PrivateKey
	salt []byte
}

type metricEvent struct {
	ID       string `json:"id"`
	SKU      string `json:"sku,omitempty"`
	Module   string `json:"module,omitempty"`
	Actor    string `json:"actor"`
	Kind     string `json:"kind"`
	Template string `json:"template,omitempty"`
	Ref      string `json:"ref,omitempty"`
	At       int64  `json:"at"`
}

func newMetrics(ctx context.Context, db *sql.DB, remote *hub) (*metrics, error) {
	if db == nil {
		return nil, nil
	}
	if flag := os.Getenv("ROUNDPEN_SKILL_ANALYTICS"); remote == nil || flag == "false" || flag == "0" {
		_, err := db.ExecContext(ctx, `UPDATE skill_metrics_state SET destination='';
  DELETE FROM skill_metrics_outbox; DELETE FROM skill_metrics_orders; DELETE FROM skill_metrics_sessions`)
		return nil, err
	}
	var seed []byte
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	destination := templateKey(remote.base)
	_, err = tx.ExecContext(ctx, `INSERT INTO skill_metrics_state(singleton,seed,destination) VALUES(true,$1,$2)
 ON CONFLICT DO NOTHING`, key.Seed(), destination)
	if err != nil {
		return nil, err
	}
	var old string
	if err = tx.QueryRowContext(ctx, "SELECT seed,destination FROM skill_metrics_state FOR UPDATE").Scan(&seed, &old); err != nil {
		return nil, err
	}
	if old != destination {
		// Never forward a previous Hub's queue, or backfill runs during a pause.
		if _, err = tx.ExecContext(ctx, "DELETE FROM skill_metrics_outbox; DELETE FROM skill_metrics_orders; DELETE FROM skill_metrics_sessions"); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "UPDATE skill_metrics_state SET destination=$1,since_at=now(),cursor_at=now()", destination); err != nil {
			return nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	if len(seed) != 32 {
		return nil, errors.New("invalid metrics seed")
	}
	// Separate identity per configured Hub, independent of payment and installation keys.
	derive := func(label string) []byte {
		mac := hmac.New(sha256.New, seed)
		mac.Write([]byte(label + "\x00" + remote.base))
		return mac.Sum(nil)
	}
	return &metrics{db, remote, ed25519.NewKeyFromSeed(derive("signature")), derive("identifiers")}, nil
}
func (m *metrics) hash(label, value string) string {
	mac := hmac.New(sha256.New, m.salt)
	mac.Write([]byte(label + "\x00" + value))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}
func templateKey(title string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(title)))[:32] }
func (m *metrics) enabled(ctx context.Context, user string) bool {
	var yes bool
	return m != nil && m.db.QueryRowContext(ctx, "SELECT NOT EXISTS(SELECT FROM skill_metrics_preferences WHERE user_id=$1 AND NOT enabled)", user).Scan(&yes) == nil && yes
}
func (m *metrics) enqueue(ctx context.Context, user string, e metricEvent) error {
	if e.At == 0 {
		e.At = time.Now().UnixMilli()
	}
	if e.ID == "" && e.Ref == "" {
		e.ID = m.hash("event", rand.Text())
	} else if e.ID == "" {
		e.ID = m.hash(e.Kind, e.Ref)
	}
	if e.Kind != "checkout" && e.Kind != "paid" {
		e.Actor = m.hash("member", user)
	}
	raw, _ := json.Marshal(e)
	_, err := m.db.ExecContext(ctx, `INSERT INTO skill_metrics_outbox(id,user_id,event)
 SELECT $1,$2,$3 WHERE NOT EXISTS(SELECT FROM skill_metrics_preferences WHERE user_id=$2 AND NOT enabled)
 ON CONFLICT DO NOTHING`, e.ID, user, raw)
	return err
}
func (m *metrics) preference(ctx context.Context, user string, enabled bool) error {
	tx, err := m.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO skill_metrics_preferences(user_id,enabled) VALUES($1,$2)
 ON CONFLICT(user_id) DO UPDATE SET enabled=excluded.enabled,since_at=now()`, user, enabled); err != nil {
		return err
	}
	if !enabled {
		for _, q := range []string{"DELETE FROM skill_metrics_outbox WHERE user_id=$1", "DELETE FROM skill_metrics_sessions WHERE session_id IN (SELECT id FROM agent_sessions WHERE user_id=$1)", "DELETE FROM skill_metrics_orders WHERE user_id=$1"} {
			if _, err = tx.ExecContext(ctx, q, user); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (h *Handler) record(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := auth.GetUser(ctx)
	if u == nil || auth.GetSessionID(ctx) == "" || r.Header.Get("X-Skill-Metrics") != "1" {
		w.WriteHeader(403)
		return
	}
	m := h.metrics
	if m == nil {
		w.WriteHeader(204)
		return
	}
	var data struct {
		Enabled                              *bool
		Kind, SKU, Session, Template, Ticket string
		Index                                *int
		Version                              int64
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	dec.DisallowUnknownFields()
	if dec.Decode(&data) != nil {
		w.WriteHeader(400)
		return
	}
	if data.Enabled != nil {
		if m.preference(ctx, u.Username, *data.Enabled) != nil {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
		return
	}
	if !m.enabled(ctx, u.Username) {
		w.WriteHeader(204)
		return
	}
	m.hub.mu.Lock()
	c := m.hub.last
	m.hub.mu.Unlock()
	p := c.find(data.SKU)
	if p == nil || data.Version != 0 && data.Version != c.version {
		w.WriteHeader(409)
		return
	}
	e := metricEvent{SKU: p.SKU, Kind: data.Kind}
	switch data.Kind {
	case "view", "click", "tool":
		if data.Index != nil {
			i := *data.Index
			if i < 0 || i >= len(p.Skills) || data.Kind == "tool" {
				w.WriteHeader(400)
				return
			}
			e.Template = templateKey(p.Skills[i].Title)
		}
		if err := m.enqueue(ctx, u.Username, e); err != nil {
			w.WriteHeader(503)
			return
		}
	case "attach":
		if data.Template == "" || data.Ticket != m.ticket(u.Username, p.SKU, data.Template) {
			w.WriteHeader(403)
			return
		}
		// Bind only a newly created chat owned by this member, once, with no text inspection.
		_, err := m.db.ExecContext(ctx, `INSERT INTO skill_metrics_sessions(session_id,sku,template)
  SELECT s.id,$3,$4 FROM agent_sessions s JOIN assistants a ON s.assistant_id=a.id
  WHERE s.user_id=$1 AND s.id=$2 AND s.kind='chat' AND s.created_at>now()-interval '5 minutes'
  AND (($4='trial' AND a.kind='system') OR ($4<>'trial' AND a.skill_pack=$3))
  ON CONFLICT DO NOTHING`, u.Username, data.Session, p.SKU, data.Template)
		if err != nil {
			w.WriteHeader(503)
			return
		}
	default:
		w.WriteHeader(400)
		return
	}
	w.WriteHeader(204)
}
func (m *metrics) ticket(user, sku, template string) string {
	return m.hash("ticket", user+"\x00"+sku+"\x00"+template)
}
func (m *metrics) draft(ctx context.Context, user, sku, id, title string, response map[string]string) {
	if !m.enabled(ctx, user) {
		return
	}
	key := templateKey(title)
	if id == "" {
		key = "trial"
	}
	response["template"] = key
	response["ticket"] = m.ticket(user, sku, key)
	_ = m.enqueue(ctx, user, metricEvent{Kind: "draft", SKU: sku, Template: key})
}

// Only newly checked out, verified orders participate. Status polling or an
// entitlement restored from another installation is never a new purchase.
func (m *metrics) payment(ctx context.Context, action string, o receipt) {
	if m == nil {
		return
	}
	ref := m.hash("order", o.SKU+"\x00"+o.Number)
	var user string
	kind := "paid"
	if action == "checkout" && o.State == "pending" {
		u := auth.GetUser(ctx)
		if u == nil || !m.enabled(ctx, u.Username) {
			return
		}
		kind = "checkout"
		if m.db.QueryRowContext(ctx, "INSERT INTO skill_metrics_orders(ref,user_id) VALUES($1,$2) ON CONFLICT DO NOTHING RETURNING user_id", ref, u.Username).Scan(&user) != nil {
			return
		}
	} else if o.State == "paid" {
		if m.db.QueryRowContext(ctx, "UPDATE skill_metrics_orders SET paid=true WHERE ref=$1 AND NOT paid RETURNING user_id", ref).Scan(&user) != nil {
			return
		}
	} else {
		return
	}
	_ = m.enqueue(ctx, user, metricEvent{Kind: kind, SKU: o.SKU, Ref: ref})
}

// Read lifecycle metadata only. A short overlap tolerates concurrent transactions.
// Stable keyed event IDs make retries after a crash or network failure harmless.
func (m *metrics) collect(ctx context.Context) error {
	var end time.Time
	if err := m.db.QueryRowContext(ctx, "SELECT now()").Scan(&end); err != nil {
		return err
	}
	rows, err := m.db.QueryContext(ctx, `WITH bounds AS (
 SELECT greatest(cursor_at-interval '30 seconds',since_at,now()-interval '3 days') AS lo,since_at FROM skill_metrics_state
 ), recent AS (
 SELECT id,session_id,started_at,started_at AS at,'run' AS kind FROM agent_runs,bounds WHERE started_at>=lo AND started_at<$1
 UNION ALL
 SELECT id,session_id,started_at,finished_at,'finished' FROM agent_runs,bounds WHERE finished_at>=lo AND finished_at<$1 AND status='finished'
 )
 SELECT r.id,s.user_id,coalesce(t.sku,a.skill_pack),coalesce(t.template,''),r.at,r.kind
 FROM recent r JOIN agent_sessions s ON s.id=r.session_id
 JOIN assistants a ON a.id=s.assistant_id
 LEFT JOIN skill_metrics_sessions t ON s.id=t.session_id
 LEFT JOIN skill_metrics_preferences p ON p.user_id=s.user_id
 CROSS JOIN bounds b
 WHERE s.kind='chat' AND (t.sku IS NOT NULL OR a.skill_pack IS NOT NULL)
 AND coalesce(p.enabled,true) AND r.started_at>=greatest(b.since_at,p.since_at)`, end)
	if err != nil {
		return err
	}
	defer rows.Close()
	type row struct {
		user string
		e    metricEvent
	}
	var events []row
	for rows.Next() {
		var v row
		var at time.Time
		var id string
		if err = rows.Scan(&id, &v.user, &v.e.SKU, &v.e.Template, &at, &v.e.Kind); err != nil {
			return err
		}
		if !validSKU.MatchString(v.e.SKU) {
			continue
		}
		v.e.At = at.UnixMilli()
		v.e.Ref = m.hash("run", id)
		events = append(events, v)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, v := range events {
		if err = m.enqueue(ctx, v.user, v.e); err != nil {
			return err
		}
	}
	_, err = m.db.ExecContext(ctx, "UPDATE skill_metrics_state SET cursor_at=$1", end)
	return err
}

func (m *metrics) flush(ctx context.Context) error {
	return m.send(ctx, false)
}

// Keep batches independent so older Hubs can still accept skill metrics.
func (m *metrics) send(ctx context.Context, product bool) error {
	path, domain := "/v1/metrics", "roundpen/skill-metrics/v1\n"
	if product {
		path, domain = "/v1/product-metrics", "roundpen/product-metrics/v1\n"
	}
	rows, err := m.db.QueryContext(ctx, `SELECT event FROM skill_metrics_outbox o
 LEFT JOIN skill_metrics_preferences p USING(user_id) WHERE coalesce(p.enabled,true)
 AND (event ? 'module')=$1 AND o.created_at>=coalesce(p.since_at,o.created_at) ORDER BY o.created_at,o.id LIMIT 64`, product)
	if err != nil {
		return err
	}
	defer rows.Close()
	var batch []metricEvent
	var ids []string
	for rows.Next() {
		var raw []byte
		var e metricEvent
		if err = rows.Scan(&raw); err != nil {
			return err
		}
		if err = json.Unmarshal(raw, &e); err != nil {
			return err
		}
		batch = append(batch, e)
		ids = append(ids, e.ID)
	}
	if err = rows.Err(); err != nil || len(batch) == 0 {
		return err
	}
	data, _ := json.Marshal(batch)
	req, err := http.NewRequestWithContext(ctx, "POST", m.hub.base+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Metrics-Key", hex.EncodeToString(m.key.Public().(ed25519.PublicKey)))
	req.Header.Set("X-Metrics-Signature", hex.EncodeToString(ed25519.Sign(m.key, append([]byte(domain), data...))))
	resp, err := m.hub.client.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 204 {
		return fmt.Errorf("metrics HTTP %d", resp.StatusCode)
	}
	_, err = m.db.ExecContext(ctx, "DELETE FROM skill_metrics_outbox WHERE id=ANY($1)", ids)
	return err
}
func (m *metrics) run(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			work, cancel := context.WithTimeout(ctx, 25*time.Second)
			if err := m.collect(work); err != nil {
				slog.Warn("skill metrics collection failed")
			}
			_, _ = m.db.ExecContext(work, `DELETE FROM skill_metrics_outbox WHERE (event->>'at')::bigint < extract(epoch from now()-interval '3 days')*1000 OR id IN
   (SELECT id FROM skill_metrics_outbox ORDER BY created_at DESC OFFSET 10000);
   DELETE FROM skill_metrics_orders WHERE created_at<now()-interval '90 days'`)
			if err := m.flush(work); err != nil {
				slog.Debug("skill metrics deferred", "error", err)
			}
			if err := m.collectProduct(work); err != nil {
				slog.Warn("product metrics collection failed", "error", err)
			} else if err := m.send(work, true); err != nil {
				slog.Debug("product metrics deferred", "error", err)
			}
			cancel()
		}
	}
}
