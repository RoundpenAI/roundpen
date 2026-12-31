// Package agentsession persists Agent Web UI sessions.
package agentsession

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Session is a user-facing agent chat session.
type Session struct {
	ID          string    `json:"id"`
	UserID      string    `json:"userId"`
	Title       string    `json:"title"`
	ProviderID  string    `json:"providerId"`
	SandboxID   string    `json:"sandboxId"`
	AssistantID string    `json:"assistantId,omitempty"`
	ProjectID   string    `json:"projectId,omitempty"`
	Kind        string    `json:"kind"`   // chat | routine | worker
	Status      string    `json:"status"` // active | stopped
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Message is a persisted chat turn summary.
type Message struct {
	ID         string          `json:"id"`
	SessionID  string          `json:"sessionId"`
	Role       string          `json:"role"` // user | assistant | thought | tool | permission | event
	Content    string          `json:"content"`
	Meta       json.RawMessage `json:"meta,omitempty"`
	CreatedAt  time.Time       `json:"createdAt"`
	RunID      string          `json:"runId,omitempty"`
	RunNumber  int             `json:"runNumber,omitempty"`
	RunStatus  string          `json:"runStatus,omitempty"`
	Repository string          `json:"repository,omitempty"`
}

const (
	RoleUser       = "user"
	RoleAssistant  = "assistant"
	RoleThought    = "thought"
	RoleTool       = "tool"
	RolePermission = "permission"
	RoleEvent      = "event"
)

// MetaTypeClear marks a context boundary written by /clear (a role=event row).
// Projections that build model context must drop every row at or before the
// last marker, while the transcript itself keeps them.
const MetaTypeClear = "clear"

// Meta state values for user rows. "queued" records that the row entered a
// busy session's queue (kept after the turn starts, informational only);
// "cancelled" means the user pulled it back before it ran — projections must
// drop it so the model never sees content the user withdrew.
const (
	MetaStateQueued    = "queued"
	MetaStateCancelled = "cancelled"
)

// AfterLastClear returns the rows after the last /clear marker, or all rows
// when the session has none. The result aliases rows.
func AfterLastClear(rows []*Message) []*Message {
	for i := len(rows) - 1; i >= 0; i-- {
		m := rows[i]
		if m == nil || m.Role != RoleEvent {
			continue
		}
		if metaTypeOf(m.Meta) == MetaTypeClear {
			return rows[i+1:]
		}
	}
	return rows
}

// AssistantHistory keeps one-shot external Runs out of model replay and
// permission classification. A window starting in the middle of a Run has
// no user row identifying its executor, so skip that partial turn as well.
func AssistantHistory(rows []*Message) []*Message {
	rows = AfterLastClear(rows)
	out := make([]*Message, 0, len(rows))
	ordinary := map[string]bool{"": true}
	for _, m := range rows {
		if m == nil {
			continue
		}
		if m.Role == RoleUser && m.RunID != "" && metaTypeOf(m.Meta) != "steer" {
			var meta struct {
				Executor string
				ReviewOf string
			}
			ordinary[m.RunID] = len(m.Meta) == 0 || (json.Unmarshal(m.Meta, &meta) == nil && meta.Executor == "" && meta.ReviewOf == "")
		}
		if ordinary[m.RunID] {
			out = append(out, m)
		}
	}
	return out
}

func metaTypeOf(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var wrap struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil {
		return ""
	}
	return wrap.Type
}

func metaStateOf(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var wrap struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(raw, &wrap); err != nil {
		return ""
	}
	return wrap.State
}

// IsCancelled reports whether a user row was pulled back from the queue before
// it ran and must be hidden from model context.
func IsCancelled(m *Message) bool {
	if m == nil || m.Role != RoleUser {
		return false
	}
	return metaStateOf(m.Meta) == MetaStateCancelled
}

// ToolMeta is stored in agent_messages.meta for role=tool rows.
type ToolMeta struct {
	Progress string `json:"progress,omitempty"`
	Changes  any    `json:"changes,omitempty"`
	Type     string `json:"type"`
	ToolID   string `json:"toolId"`
	Title    string `json:"title,omitempty"`
	Status   string `json:"status,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Input    any    `json:"input,omitempty"`
	Output   any    `json:"output,omitempty"`
}

// MergeToolMeta keeps existing tool fields when a live update omits them.
func MergeToolMeta(prev, patch ToolMeta) ToolMeta {
	out := prev
	if patch.Progress != "" {
		out.Progress = patch.Progress
	}
	if patch.Changes != nil {
		out.Changes = patch.Changes
	}
	if patch.ToolID != "" {
		out.ToolID = patch.ToolID
	}
	if patch.Title != "" {
		out.Title = patch.Title
	}
	if patch.Status != "" {
		out.Status = patch.Status
	}
	if patch.Kind != "" {
		out.Kind = patch.Kind
	}
	if patch.Input != nil {
		out.Input = patch.Input
	}
	if patch.Output != nil {
		out.Output = patch.Output
	}
	out.Type = "tool_call"
	return out
}

// PermissionMeta is stored in agent_messages.meta for role=permission rows.
type PermissionMeta struct {
	Type      string `json:"type"`
	RequestID string `json:"requestId,omitempty"`
	Title     string `json:"title,omitempty"`
	OptionID  string `json:"optionId,omitempty"`
	Outcome   string `json:"outcome,omitempty"` // requested | selected | cancelled | auto | auto_deny
	Options   any    `json:"options,omitempty"`
	ToolID    string `json:"toolId,omitempty"`
	Rule      string `json:"rule,omitempty"`   // auto_deny: matched classifier rule
	Reason    string `json:"reason,omitempty"` // auto_deny: classifier explanation
}

// Store persists sessions and messages.
type Store struct {
	DB *sql.DB
}

// Create inserts a chat session. assistantID may be empty for legacy callers.
func (s *Store) Create(ctx context.Context, userID, title, providerID, sandboxID, assistantID string) (*Session, error) {
	return s.CreateKind(ctx, userID, title, providerID, sandboxID, assistantID, "chat")
}

// CreateKind inserts a session of kind "chat", "routine", or "worker".
// Routine and worker sessions are hidden from the primary-chat lookup.
func (s *Store) CreateKind(ctx context.Context, userID, title, providerID, sandboxID, assistantID, kind string) (*Session, error) {
	return insertSession(ctx, s.DB, userID, title, providerID, sandboxID, assistantID, kind)
}

// CreateChatTx binds a new session to the durable job which owns it.
func CreateChatTx(ctx context.Context, tx *sql.Tx, userID, title, providerID, assistantID string) (*Session, error) {
	return insertSession(ctx, tx, userID, title, providerID, "", assistantID, "chat")
}

type sessionWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func insertSession(ctx context.Context, db sessionWriter, userID, title, providerID, sandboxID, assistantID, kind string) (*Session, error) {
	if kind != "chat" && kind != "routine" && kind != "worker" {
		return nil, fmt.Errorf("invalid session kind %q", kind)
	}
	now := time.Now().UTC()
	sess := &Session{
		ID:          uuid.NewString(),
		UserID:      userID,
		Title:       title,
		ProviderID:  providerID,
		SandboxID:   sandboxID,
		AssistantID: assistantID,
		Kind:        kind,
		Status:      "active",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	_, err := db.ExecContext(ctx, `
		INSERT INTO agent_sessions (id, user_id, title, provider_id, sandbox_id, assistant_id, kind, status, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,NULLIF($6,''),$7,$8,$9,$10)`,
		sess.ID, sess.UserID, sess.Title, sess.ProviderID, sess.SandboxID, sess.AssistantID, sess.Kind, sess.Status, sess.CreatedAt, sess.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return sess, nil
}

// UpdateSandbox sets sandbox id after provision (if created with placeholder).
func (s *Store) UpdateSandbox(ctx context.Context, id, sandboxID string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE agent_sessions SET sandbox_id=$2, updated_at=$3 WHERE id=$1`, id, sandboxID, time.Now().UTC())
	return err
}

func scanSession(row interface{ Scan(dest ...any) error }) (*Session, error) {
	var sess Session
	var assistantID sql.NullString
	if err := row.Scan(&sess.ID, &sess.UserID, &sess.Title, &sess.ProviderID, &sess.SandboxID, &assistantID, &sess.Kind, &sess.Status, &sess.CreatedAt, &sess.UpdatedAt, &sess.ProjectID); err != nil {
		return nil, err
	}
	if assistantID.Valid {
		sess.AssistantID = assistantID.String
	}
	return &sess, nil
}

const sessionCols = `id, user_id, title, provider_id, sandbox_id, assistant_id, kind, status, created_at, updated_at, coalesce(project_id,'')`

// Get returns a session by id.
func (s *Store) Get(ctx context.Context, id string) (*Session, error) {
	row := s.DB.QueryRowContext(ctx, `
		SELECT `+sessionCols+`
		FROM agent_sessions WHERE id=$1`, id)
	sess, err := scanSession(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return sess, nil
}

// ListByUser returns sessions for a user (newest first).
func (s *Store) ListByUser(ctx context.Context, userID string, limit int) ([]*Session, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT `+sessionCols+`
		FROM agent_sessions
		WHERE user_id=$1 AND status <> 'stopped'
		ORDER BY updated_at DESC LIMIT $2`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// ListByAssistant returns active sessions for an assistant (newest first).
func (s *Store) ListByAssistant(ctx context.Context, userID, assistantID string, limit int) ([]*Session, error) {
	if limit <= 0 {
		limit = 50
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT `+sessionCols+`
		FROM agent_sessions
		WHERE user_id=$1 AND assistant_id=$2 AND status <> 'stopped' AND kind = 'chat' AND project_id IS NULL
		ORDER BY updated_at DESC LIMIT $3`, userID, assistantID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Session
	for rows.Next() {
		sess, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, rows.Err()
}

// MarkStopped marks a session stopped.
func (s *Store) MarkStopped(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE agent_sessions SET status='stopped', updated_at=$2 WHERE id=$1`, id, time.Now().UTC())
	return err
}

// Rename updates the session title.
func (s *Store) Rename(ctx context.Context, id, title string) error {
	res, err := s.DB.ExecContext(ctx, `UPDATE agent_sessions SET title=$2, updated_at=$3 WHERE id=$1`, id, title, time.Now().UTC())
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Delete removes a session and cascaded messages.
func (s *Store) Delete(ctx context.Context, id string) error {
	res, err := s.DB.ExecContext(ctx, `DELETE FROM agent_sessions WHERE id=$1`, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// AddMessage appends a message (no Run association).
func (s *Store) AddMessage(ctx context.Context, sessionID, role, content string, meta any) (*Message, error) {
	return s.AddRunMessage(ctx, sessionID, "", role, content, meta)
}

// SaveRoutineNotice keeps one link per task on its originating chat's home.
// A scheduled result must not bump the chat's recency or replace a Run answer.
func (s *Store) SaveRoutineNotice(ctx context.Context, userID, sessionID, creatorID, routineKey, content string, meta map[string]string) error {
	raw, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `
		INSERT INTO agent_messages (id,session_id,role,content,meta,created_at)
		SELECT $1,id,'event',$2,$3,clock_timestamp()
		FROM agent_sessions
		WHERE id=$4 AND user_id=$5 AND kind='chat' AND status='active'
		  AND ($6='' OR assistant_id=$6)
		ON CONFLICT (id) DO UPDATE SET content=EXCLUDED.content, meta=EXCLUDED.meta, created_at=EXCLUDED.created_at
		WHERE agent_messages.session_id=EXCLUDED.session_id AND agent_messages.meta->>'type'='routine_result'`,
		"routine-result-"+sessionID+"-"+routineKey, content, raw, sessionID, userID, creatorID)
	return err
}

// AddRunMessage appends a message optionally linked to a Run.
func (s *Store) AddRunMessage(ctx context.Context, sessionID, runID, role, content string, meta any) (*Message, error) {
	var raw json.RawMessage
	if meta != nil {
		b, err := json.Marshal(meta)
		if err != nil {
			return nil, err
		}
		raw = b
	}
	msg := &Message{
		RunID:     runID,
		ID:        uuid.NewString(),
		SessionID: sessionID,
		Role:      role,
		Content:   content,
		Meta:      raw,
	}
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO agent_messages (id, session_id, role, content, meta, created_at, run_id)
		VALUES ($1,$2,$3,$4,$5,clock_timestamp(),NULLIF($6,'')) RETURNING created_at`,
		msg.ID, msg.SessionID, msg.Role, msg.Content, nullJSON(msg.Meta), runID,
	).Scan(&msg.CreatedAt)
	if err != nil {
		return nil, err
	}
	_, _ = s.DB.ExecContext(ctx, `UPDATE agent_sessions SET updated_at=$2 WHERE id=$1`, sessionID, msg.CreatedAt)
	return msg, nil
}

func toolContent(m ToolMeta, fallback string) string {
	if strings.TrimSpace(m.Title) != "" {
		return m.Title
	}
	if strings.TrimSpace(fallback) != "" {
		return fallback
	}
	if strings.TrimSpace(m.ToolID) != "" {
		return m.ToolID
	}
	return "tool"
}

// UpsertToolMessage inserts a tool-call row or merges a later update onto the same toolId.
func (s *Store) UpsertToolMessage(ctx context.Context, sessionID string, patch ToolMeta) (*Message, error) {
	return s.UpsertRunTool(ctx, sessionID, "", patch)
}

// UpsertRunTool is UpsertToolMessage scoped to a Run (empty runID = session-wide).
func (s *Store) UpsertRunTool(ctx context.Context, sessionID, runID string, patch ToolMeta) (*Message, error) {
	patch.Type = "tool_call"
	toolID := strings.TrimSpace(patch.ToolID)
	if toolID == "" {
		return s.AddRunMessage(ctx, sessionID, runID, "tool", toolContent(patch, ""), patch)
	}

	row := s.DB.QueryRowContext(ctx, `
		SELECT id, content, meta, created_at FROM agent_messages
		WHERE session_id=$1 AND role='tool' AND meta->>'toolId'=$2 AND run_id IS NOT DISTINCT FROM NULLIF($3,'')
		AND ($3='' OR created_at >= (SELECT max(created_at) FROM agent_messages
		  WHERE run_id=$3 AND role='user' AND (id=$3 OR meta->>'type'='follow_up')))
		ORDER BY created_at ASC LIMIT 1`, sessionID, toolID, runID)
	var (
		id, content string
		meta        sql.NullString
		created     time.Time
	)
	err := row.Scan(&id, &content, &meta, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return s.AddRunMessage(ctx, sessionID, runID, "tool", toolContent(patch, ""), patch)
	}
	if err != nil {
		return nil, err
	}

	var prev ToolMeta
	if meta.Valid && meta.String != "" {
		_ = json.Unmarshal([]byte(meta.String), &prev)
	}
	merged := MergeToolMeta(prev, patch)
	title := toolContent(merged, content)
	raw, err := json.Marshal(merged)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if _, err := s.DB.ExecContext(ctx, `
		UPDATE agent_messages SET content=$2, meta=$3 WHERE id=$1`,
		id, title, raw,
	); err != nil {
		return nil, err
	}
	_, _ = s.DB.ExecContext(ctx, `UPDATE agent_sessions SET updated_at=$2 WHERE id=$1`, sessionID, now)
	return &Message{
		RunID:     runID,
		ID:        id,
		SessionID: sessionID,
		Role:      "tool",
		Content:   title,
		Meta:      raw,
		CreatedAt: created,
	}, nil
}

// FailOpenToolCalls marks every non-terminal tool row failed and returns how
// many rows changed. Tool execution only lives in-process, so a leftover
// pending / in_progress / running row spins forever in the chat UI after a
// crash or restart. Call once on daemon boot.
func (s *Store) FailOpenToolCalls(ctx context.Context, output string) (int64, error) {
	if strings.TrimSpace(output) == "" {
		output = "interrupted"
	}
	res, err := s.DB.ExecContext(ctx, `
		UPDATE agent_messages
		SET meta = COALESCE(meta, '{}'::jsonb)
			|| jsonb_build_object(
				'status', 'failed',
				'output', to_jsonb($1::text)
			)
		WHERE role = 'tool'
		  AND lower(COALESCE(meta->>'status', '')) IN ('pending', 'in_progress', 'running')`,
		output)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// CancelMessage marks a queued user row as cancelled. The row stays in the
// transcript for audit; model-context projections skip it via IsCancelled.
func (s *Store) CancelMessage(ctx context.Context, sessionID, messageID string) error {
	res, err := s.DB.ExecContext(ctx, `
		UPDATE agent_messages
		SET meta = COALESCE(meta, '{}'::jsonb) || jsonb_build_object('state', $3::text)
		WHERE id=$1 AND session_id=$2`, messageID, sessionID, MetaStateCancelled)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListRecentMessages returns the newest messages for a session, in
// chronological order (oldest of the returned window first).
func (s *Store) ListRecentMessages(ctx context.Context, sessionID string, limit int) ([]*Message, error) {
	msgs, _, err := s.ListMessagesPage(ctx, sessionID, limit, "")
	return msgs, err
}

const (
	defaultMessagePage = 80
	maxMessagePage     = 200
)

// ListMessagesPage returns up to limit messages ending at the newest row
// (beforeID empty) or strictly older than the row identified by beforeID.
// Results are chronological (oldest first). hasMore is true when at least one
// older row remains.
func (s *Store) ListMessagesPage(ctx context.Context, sessionID string, limit int, beforeID string) ([]*Message, bool, error) {
	if limit <= 0 {
		limit = defaultMessagePage
	}
	if limit > maxMessagePage {
		limit = maxMessagePage
	}
	fetch := limit + 1

	var (
		rows *sql.Rows
		err  error
	)
	beforeID = strings.TrimSpace(beforeID)
	const msgSelect = `
			SELECT m.id, m.session_id, m.role, m.content, m.meta, m.created_at,
			       coalesce(m.run_id,''), coalesce(r.ordinal,0), coalesce(r.status,''), coalesce(r.repository,'')
			FROM agent_messages m
			LEFT JOIN agent_runs r ON r.id = m.run_id AND m.role = 'user'`
	if beforeID == "" {
		rows, err = s.DB.QueryContext(ctx, msgSelect+`
			WHERE m.session_id=$1 AND (m.meta->>'type') IS DISTINCT FROM 'routine_misrouted'
			ORDER BY m.created_at DESC, m.id DESC
			LIMIT $2`, sessionID, fetch)
	} else {
		var anchorAt time.Time
		var anchorID string
		err = s.DB.QueryRowContext(ctx, `
			SELECT id, created_at FROM agent_messages
			WHERE session_id=$1 AND id=$2`, sessionID, beforeID,
		).Scan(&anchorID, &anchorAt)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, ErrNotFound
		}
		if err != nil {
			return nil, false, err
		}
		rows, err = s.DB.QueryContext(ctx, msgSelect+`
			WHERE m.session_id=$1 AND (m.meta->>'type') IS DISTINCT FROM 'routine_misrouted'
			  AND (m.created_at, m.id) < ($2::timestamptz, $3::text)
			ORDER BY m.created_at DESC, m.id DESC
			LIMIT $4`, sessionID, anchorAt, anchorID, fetch)
	}
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()

	out, err := scanMessages(rows)
	if err != nil {
		return nil, false, err
	}
	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	for l, r := 0, len(out)-1; l < r; l, r = l+1, r-1 {
		out[l], out[r] = out[r], out[l]
	}
	return out, hasMore, nil
}

func scanMessages(rows *sql.Rows) ([]*Message, error) {
	var out []*Message
	for rows.Next() {
		var msg Message
		var meta sql.NullString
		if err := rows.Scan(
			&msg.ID, &msg.SessionID, &msg.Role, &msg.Content, &meta, &msg.CreatedAt,
			&msg.RunID, &msg.RunNumber, &msg.RunStatus, &msg.Repository,
		); err != nil {
			return nil, err
		}
		if meta.Valid {
			msg.Meta = json.RawMessage(meta.String)
		}
		out = append(out, &msg)
	}
	return out, rows.Err()
}

// RunMessages returns messages belonging to a Run (and the user prompt row).
func (s *Store) RunMessages(ctx context.Context, run *Run) ([]*Message, error) {
	if run == nil {
		return nil, fmt.Errorf("nil run")
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT m.id, m.session_id, m.role, m.content, m.meta, m.created_at,
		       coalesce(m.run_id,''), coalesce(r.ordinal,0), coalesce(r.status,''), coalesce(r.repository,'')
		FROM agent_messages m
		LEFT JOIN agent_runs r ON r.id = m.run_id AND m.role = 'user'
		WHERE m.session_id=$1 AND m.run_id=$2
		ORDER BY m.created_at ASC, m.id ASC`, run.SessionID, run.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMessages(rows)
}

// ListModelMessages reads the newest context, in chronological order. When
// replying to an older Run, keep its initial context and its own later turns,
// excluding work the user did in other Runs after that task started.
func (s *Store) ListModelMessages(ctx context.Context, sessionID string, limit int) ([]*Message, error) {
	rows, err := s.DB.QueryContext(ctx, `
		WITH latest AS (
			SELECT run_id,meta FROM agent_messages WHERE session_id=$1 AND role='user'
			ORDER BY created_at DESC,id DESC LIMIT 1
		), focus AS (
			SELECT r.id,r.started_at FROM latest l JOIN agent_runs r ON r.id=l.run_id
			WHERE l.meta->>'type'='follow_up' AND r.session_id=$1
		)
		SELECT * FROM (
			SELECT m.id,m.session_id,m.role,m.content,m.meta,m.created_at,
			       coalesce(m.run_id,''),coalesce(r.ordinal,0),coalesce(r.status,''),coalesce(r.repository,'')
			FROM agent_messages m
			LEFT JOIN agent_runs r ON r.id=m.run_id AND m.role='user'
			LEFT JOIN focus f ON true
			WHERE m.session_id=$1 AND COALESCE(m.meta->>'type','') NOT IN ('routine_result','routine_misrouted')
			  AND (f.id IS NULL OR m.created_at<f.started_at OR m.run_id=f.id
			  OR (m.role='event' AND m.meta->>'type'='clear'))
			ORDER BY m.created_at DESC,m.id DESC LIMIT $2
		) recent ORDER BY created_at,id`, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMessages(rows)
}

// ListMessages returns messages for a session.
func (s *Store) ListMessages(ctx context.Context, sessionID string, limit int) ([]*Message, error) {
	if limit <= 0 {
		limit = 2000
	}
	rows, err := s.DB.QueryContext(ctx, `
		SELECT m.id, m.session_id, m.role, m.content, m.meta, m.created_at,
		       coalesce(m.run_id,''), coalesce(r.ordinal,0), coalesce(r.status,''), coalesce(r.repository,'')
		FROM agent_messages m
		LEFT JOIN agent_runs r ON r.id = m.run_id AND m.role = 'user'
		WHERE m.session_id=$1 AND (m.meta->>'type') IS DISTINCT FROM 'routine_misrouted' ORDER BY m.created_at ASC, m.id ASC LIMIT $2`, sessionID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanMessages(rows)
}

func nullJSON(raw json.RawMessage) any {
	if len(raw) == 0 {
		return nil
	}
	return []byte(raw)
}

// ErrNotFound is returned when a session is missing.
var ErrNotFound = fmt.Errorf("agent session not found")
