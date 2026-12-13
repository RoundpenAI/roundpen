package assistticket

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

var ErrNotFound = errors.New("assist ticket not found")

const (
	KindPermission  = "permission"
	KindPolicyApply = "policy_apply"
	KindCaptcha     = "captcha"
	KindOther       = "other"

	StatusPending   = "pending"
	StatusResolved  = "resolved"
	StatusRejected  = "rejected"
	StatusCancelled = "cancelled"

	ResAllowSession = "allow_session"
	ResAllowOnce    = "allow_once"
	ResPermanent    = "permanent"
	ResReject       = "reject"
)

type Ticket struct {
	ID             string          `json:"id"`
	UserID         string          `json:"userId"`
	AssistantID    string          `json:"assistantId"`
	SessionID      string          `json:"sessionId"`
	Kind           string          `json:"kind"`
	Status         string          `json:"status"`
	Title          string          `json:"title"`
	Reason         string          `json:"reason"`
	ContextSummary string          `json:"contextSummary"`
	AskHuman       string          `json:"askHuman"`
	Payload        json.RawMessage `json:"payload,omitempty"`
	Resolution     string          `json:"resolution,omitempty"`
	ResolutionNote string          `json:"resolutionNote,omitempty"`
	CreatedAt      time.Time       `json:"createdAt"`
	UpdatedAt      time.Time       `json:"updatedAt"`
	ResolvedAt     *time.Time      `json:"resolvedAt,omitempty"`
}

type CreateInput struct {
	AssistantID    string
	SessionID      string
	Kind           string
	Title          string
	Reason         string
	ContextSummary string
	AskHuman       string
	Payload        any
}

type Store struct {
	DB *sql.DB
}

func (s *Store) Create(ctx context.Context, userID string, in CreateInput) (*Ticket, error) {
	kind := in.Kind
	if kind == "" {
		kind = KindOther
	}
	now := time.Now().UTC()
	var raw json.RawMessage
	if in.Payload != nil {
		b, err := json.Marshal(in.Payload)
		if err != nil {
			return nil, err
		}
		raw = b
	} else {
		raw = json.RawMessage(`{}`)
	}
	t := &Ticket{
		ID:             uuid.NewString(),
		UserID:         userID,
		AssistantID:    in.AssistantID,
		SessionID:      in.SessionID,
		Kind:           kind,
		Status:         StatusPending,
		Title:          in.Title,
		Reason:         in.Reason,
		ContextSummary: in.ContextSummary,
		AskHuman:       in.AskHuman,
		Payload:        raw,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	_, err := s.DB.ExecContext(ctx, `
		INSERT INTO assist_tickets (
			id, user_id, assistant_id, session_id, kind, status,
			title, reason, context_summary, ask_human, payload, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		t.ID, t.UserID, t.AssistantID, t.SessionID, t.Kind, t.Status,
		t.Title, t.Reason, t.ContextSummary, t.AskHuman, t.Payload, t.CreatedAt, t.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (s *Store) Get(ctx context.Context, id string) (*Ticket, error) {
	row := s.DB.QueryRowContext(ctx, `
		SELECT id, user_id, assistant_id, session_id, kind, status,
			title, reason, context_summary, ask_human, payload,
			resolution, resolution_note, created_at, updated_at, resolved_at
		FROM assist_tickets WHERE id=$1`, id)
	return scanTicket(row)
}

func (s *Store) ListPendingByUser(ctx context.Context, userID string) ([]*Ticket, error) {
	rows, err := s.DB.QueryContext(ctx, `
		SELECT id, user_id, assistant_id, session_id, kind, status,
			title, reason, context_summary, ask_human, payload,
			resolution, resolution_note, created_at, updated_at, resolved_at
		FROM assist_tickets
		WHERE user_id=$1 AND status=$2
		ORDER BY updated_at DESC LIMIT 100`, userID, StatusPending)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTickets(rows)
}

func (s *Store) ListByAssistant(ctx context.Context, userID, assistantID string, pendingOnly bool) ([]*Ticket, error) {
	q := `
		SELECT id, user_id, assistant_id, session_id, kind, status,
			title, reason, context_summary, ask_human, payload,
			resolution, resolution_note, created_at, updated_at, resolved_at
		FROM assist_tickets
		WHERE user_id=$1 AND assistant_id=$2`
	args := []any{userID, assistantID}
	if pendingOnly {
		q += ` AND status=$3`
		args = append(args, StatusPending)
	}
	q += ` ORDER BY updated_at DESC LIMIT 100`
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTickets(rows)
}

func (s *Store) CountPending(ctx context.Context, userID string) (int, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM assist_tickets WHERE user_id=$1 AND status=$2`,
		userID, StatusPending).Scan(&n)
	return n, err
}

var ErrDecided = errors.New("ticket already resolved or cancelled")
var ErrOption = errors.New("invalid permission option")

// Decide commits one pending -> final transition. Only the winning transaction
// may update a permanent policy. The ticket UUID, not a model-supplied tool ID,
// identifies one invocation, including after reconnects.
func (s *Store) Decide(ctx context.Context, t *Ticket, resolution, note string, apply func(*sql.Tx) error) (*Ticket, error) {
	if t.Kind == KindPermission {
		option, err := permissionOption(t.Payload, resolution, note)
		if err != nil {
			return nil, err
		}
		note = option
	} else if resolution == ResAllowSession {
		return nil, ErrOption
	}
	status := StatusResolved
	switch resolution {
	case ResReject:
		status = StatusRejected
	case ResAllowOnce, ResAllowSession, ResPermanent:
	default:
		return nil, ErrOption
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	row := tx.QueryRowContext(ctx, `
        UPDATE assist_tickets SET status=$2,resolution=$3,resolution_note=$4,updated_at=now(),resolved_at=now()
        WHERE id=$1 AND status='pending' AND user_id=$5 AND session_id=$6
        RETURNING id, user_id, assistant_id, session_id, kind, status,
            title, reason, context_summary, ask_human, payload,
            resolution, resolution_note, created_at, updated_at, resolved_at`, t.ID, status, resolution, note, t.UserID, t.SessionID)
	out, err := scanTicket(row)
	if errors.Is(err, ErrNotFound) {
		return nil, ErrDecided
	}
	if err != nil {
		return nil, err
	}
	if apply != nil {
		if err := apply(tx); err != nil {
			return nil, err
		}
	}
	return out, tx.Commit()
}

// Only options offered by the server for this invocation can be selected.
// An unqualified REST approval always means allow once.
func permissionOption(payload json.RawMessage, resolution, id string) (string, error) {
	var spec struct {
		Options []struct {
			ID   string `json:"optionId"`
			Kind string `json:"kind"`
		} `json:"options"`
	}
	if json.Unmarshal(payload, &spec) != nil {
		return "", ErrOption
	}
	for _, opt := range spec.Options {
		if opt.ID == "" || (id != "" && opt.ID != id) {
			continue
		}
		switch opt.Kind {
		case "allow_always":
			if resolution == ResAllowSession && id != "" {
				return opt.ID, nil
			}
		case "allow_once":
			if resolution == ResAllowOnce {
				return opt.ID, nil
			}
		case "reject_once", "reject_always":
			if resolution == ResReject && (id != "" || opt.Kind == "reject_once") {
				return opt.ID, nil
			}
		}
	}
	return "", ErrOption
}

func (s *Store) CancelPermission(ctx context.Context, id string) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE assist_tickets SET status='cancelled',updated_at=now(),resolved_at=now()
        WHERE kind='permission' AND status='pending' AND id=$1`, id)
	return err
}

// The single-daemon runtime cannot replay interrupted tool calls on boot.
func (s *Store) CancelInterrupted(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE assist_tickets SET status='cancelled',updated_at=now(),resolved_at=now()
        WHERE kind='permission' AND status='pending'`)
	return err
}

func scanTickets(rows *sql.Rows) ([]*Ticket, error) {
	var out []*Ticket
	for rows.Next() {
		t, err := scanTicket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func scanTicket(row interface{ Scan(dest ...any) error }) (*Ticket, error) {
	var t Ticket
	var resolved sql.NullTime
	var payload []byte
	if err := row.Scan(
		&t.ID, &t.UserID, &t.AssistantID, &t.SessionID, &t.Kind, &t.Status,
		&t.Title, &t.Reason, &t.ContextSummary, &t.AskHuman, &payload,
		&t.Resolution, &t.ResolutionNote, &t.CreatedAt, &t.UpdatedAt, &resolved,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if len(payload) > 0 {
		t.Payload = payload
	}
	if resolved.Valid {
		t.ResolvedAt = &resolved.Time
	}
	return &t, nil
}
