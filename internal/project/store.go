package project

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/RoundpenAI/roundpen/internal/workspace"
	"github.com/google/uuid"
)

// ErrNotFound is returned when a project key does not resolve for the user.
var ErrNotFound = errors.New("project not found")

// ErrSlugTaken is returned when the user already has a project with that slug.
var ErrSlugTaken = errors.New("project slug already exists")

var ErrProjectBusy = errors.New("project has unfinished runs or workers")

// Store persists projects.
type Store struct {
	DB *sql.DB
}

// ProjectIDForSession scopes issues to their project chat or legacy coordinator.
// A normal assistant chat can span repositories and has no implicit project.
func (s *Store) ProjectIDForSession(ctx context.Context, userID, sessionID string) (string, error) {
	var id string
	err := s.DB.QueryRowContext(ctx, `
 SELECT p.id FROM agent_sessions s
 JOIN projects p ON p.user_id=s.user_id AND
   (p.id=s.project_id OR (s.project_id IS NULL AND p.coordinator_session_id=s.id))
 LEFT JOIN projects parent ON parent.id=p.parent_id
 WHERE s.user_id=$1 AND s.id=$2 AND p.status='active'
   AND (p.parent_id IS NULL OR parent.status='active')`, userID, sessionID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// Count each working copy once, including the direct members of a merged view.
const projectQuery = `SELECT id, key, user_id, name, icon, slug, repo_path, repo_url,
	COALESCE(coordinator_assistant_id, ''), coordinator_session_id,
	status, created_at, updated_at, automatic, pinned,
	COALESCE((SELECT a.key FROM projects a WHERE a.id=projects.parent_id AND a.user_id=projects.user_id), ''),
	stats.run_count, stats.last_run_at, stats.tracked
	FROM projects CROSS JOIN LATERAL (
		SELECT count(*) AS run_count, max(r.started_at) AS last_run_at,
		       COALESCE(bool_or(member.id=projects.id AND r.repository=projects.repo_path AND r.git->>'base'<>''),false) AS tracked
		FROM projects member JOIN agent_runs r ON r.project_id=member.id
		WHERE member.user_id=projects.user_id AND (member.id=projects.id OR member.parent_id=projects.id)
	) stats`

type rowScanner interface {
	Scan(dest ...any) error
}

// Create inserts a project row. The caller creates the coordinator assistant
// first and passes its id.
func (s *Store) Create(ctx context.Context, userID string, in CreateInput, coordinatorID string) (*Project, error) {
	if err := ValidateName(in.Name); err != nil {
		return nil, err
	}
	if err := ValidateRepoURL(in.RepoURL); err != nil {
		return nil, err
	}
	slug, err := ResolveSlug(in.Slug, in.Name)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	p := &Project{
		ID:                     uuid.NewString(),
		UserID:                 userID,
		Name:                   strings.TrimSpace(in.Name),
		Icon:                   strings.TrimSpace(in.Icon),
		Slug:                   slug,
		RepoPath:               workspace.ProjectRelPath(slug),
		RepoURL:                strings.TrimSpace(in.RepoURL),
		CoordinatorAssistantID: coordinatorID,
		Status:                 StatusActive,
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	err = s.DB.QueryRowContext(ctx, `
		INSERT INTO projects (
			id, key, user_id, name, icon, slug, repo_path, repo_url,
			coordinator_assistant_id, coordinator_session_id, status, created_at, updated_at
		) VALUES (
			$1, 'PRJ-' || nextval('project_key_seq'), $2, $3, $4, $5, $6, $7,
			NULLIF($8, ''), '', $9, $10, $10
		)
		RETURNING key`,
		p.ID, userID, p.Name, p.Icon, p.Slug, p.RepoPath, p.RepoURL,
		coordinatorID, p.Status, now,
	).Scan(&p.Key)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, ErrSlugTaken
		}
		return nil, err
	}
	return p, nil
}

func (s *Store) Get(ctx context.Context, userID, keyOrID string) (*Project, error) {
	row := s.DB.QueryRowContext(ctx, projectQuery+`
		WHERE user_id = $1 AND (id = $2 OR key = $2)`,
		userID, keyOrID)
	return scanProject(row)
}

func (s *Store) List(ctx context.Context, userID string, f ListFilter) ([]*Project, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	q := projectQuery + `
		WHERE user_id = $1`
	args := []any{userID}
	if f.Status != "" {
		if err := ValidateStatus(f.Status); err != nil {
			return nil, err
		}
		args = append(args, f.Status)
		q += fmt.Sprintf(` AND status = $%d`, len(args))
	}
	args = append(args, limit)
	// Include new projects before applying the limit, even without a first Run.
	q += fmt.Sprintf(` ORDER BY pinned DESC, GREATEST(last_run_at, updated_at) DESC, created_at DESC, key DESC LIMIT $%d`, len(args))

	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if out == nil {
		out = []*Project{}
	}
	return out, rows.Err()
}

func (s *Store) Update(ctx context.Context, userID, keyOrID string, in UpdateInput) (*Project, error) {
	cur, err := s.Get(ctx, userID, keyOrID)
	if err != nil {
		return nil, err
	}
	if in.RepoURL != nil && cur.Automatic {
		return nil, fmt.Errorf("invalid remote for existing working copy")
	}
	if in.Name != nil {
		if err := ValidateName(*in.Name); err != nil {
			return nil, err
		}
		v := strings.TrimSpace(*in.Name)
		in.Name = &v
	}
	if in.Icon != nil {
		v := strings.TrimSpace(*in.Icon)
		in.Icon = &v
	}
	if in.RepoURL != nil {
		if err := ValidateRepoURL(*in.RepoURL); err != nil {
			return nil, err
		}
		v := strings.TrimSpace(*in.RepoURL)
		in.RepoURL = &v
	}
	if in.Status != nil {
		if err := ValidateStatus(*in.Status); err != nil {
			return nil, err
		}
	}
	_, err = s.DB.ExecContext(ctx, `
		UPDATE projects SET
			name = COALESCE($3, name), icon = COALESCE($4, icon), repo_url = COALESCE($5, repo_url),
			status = COALESCE($6, status), updated_at = now(), pinned = COALESCE($7, pinned)
		WHERE user_id = $1 AND id = $2`,
		userID, cur.ID, in.Name, in.Icon, in.RepoURL, in.Status, in.Pinned,
	)
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, userID, cur.ID)
}

// Delete removes the project view, never the working copy or remote. The
// project foreign keys detach issues and children and remove workers/hooks.
func (s *Store) Delete(ctx context.Context, owner, keyOrID string) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Match the lock order in Merge and Run admission. Lock the project
	// before checking workers so a new FK reference can't slip through.
	if _, err = tx.ExecContext(ctx, `SELECT username FROM users WHERE username=$1 FOR UPDATE`, owner); err != nil {
		return err
	}
	var id string
	var coordinator sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT id,coordinator_assistant_id FROM projects
		WHERE user_id=$1 AND (key=$2 OR id=$2) FOR UPDATE`, owner, keyOrID).Scan(&id, &coordinator)
	if err != nil {
		return projectError(err)
	}
	var busy bool
	err = tx.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT FROM project_workers WHERE project_id=$1 AND status IN ('queued','running'))
		OR EXISTS (SELECT FROM agent_runs WHERE project_id=$1 AND status IN ('running','approval'))`, id).Scan(&busy)
	if err != nil {
		return err
	}
	if busy {
		return ErrProjectBusy
	}
	// Keep old Runs detached when the Git history backfill runs again.
	if _, err = tx.ExecContext(ctx, `UPDATE agent_runs SET project_id=NULL,project_detached=true
		WHERE project_id=$1`, id); err != nil {
		return err
	}
	// Once the FK is cleared an active project chat would become the
	// assistant's primary chat. Retain its transcript but close the session.
	if _, err = tx.ExecContext(ctx, `UPDATE agent_sessions SET status='stopped',updated_at=now()
		WHERE user_id=$1 AND (project_id=$2 OR assistant_id=$3) AND status<>'stopped'`,
		owner, id, coordinator); err != nil {
		return err
	}
	if coordinator.Valid {
		if _, err = tx.ExecContext(ctx, `UPDATE assistants SET status='disabled',updated_at=now()
			WHERE user_id=$1 AND id=$2 AND kind='coordinator'`, owner, coordinator); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM projects WHERE user_id=$1 AND id=$2`, owner, id); err != nil {
		return err
	}
	return tx.Commit()
}

// SetCoordinatorSession records the latest coordinator chat session id.
func (s *Store) SetCoordinatorSession(ctx context.Context, userID, keyOrID, sessionID string) (*Project, error) {
	p, err := s.Get(ctx, userID, keyOrID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	_, err = s.DB.ExecContext(ctx, `
		UPDATE projects SET coordinator_session_id = $3, updated_at = $4
		WHERE user_id = $1 AND id = $2`,
		userID, p.ID, sessionID, now,
	)
	if err != nil {
		return nil, err
	}
	p.CoordinatorSessionID = sessionID
	p.UpdatedAt = now
	return p, nil
}

func scanProject(row rowScanner) (*Project, error) {
	var p Project
	err := row.Scan(
		&p.ID, &p.Key, &p.UserID, &p.Name, &p.Icon, &p.Slug, &p.RepoPath, &p.RepoURL,
		&p.CoordinatorAssistantID, &p.CoordinatorSessionID,
		&p.Status, &p.CreatedAt, &p.UpdatedAt, &p.Automatic, &p.Pinned, &p.ParentKey, &p.RunCount, &p.LastRunAt, &p.Tracked,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique") || strings.Contains(msg, "duplicate key")
}
