package agentsession

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

type GitResult struct {
	Base   string `json:"base,omitempty"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Target string `json:"target,omitempty"`
	Origin string `json:"origin,omitempty"`
	Issue  string `json:"issue,omitempty"`
	Branch string `json:"branch,omitempty"`
	Commit string `json:"commit,omitempty"`
}

type Run struct {
	ReviewOf        string `json:"reviewOf,omitempty"`
	UseRules        bool   `json:"useRules,omitempty"`
	ProjectKey      string `json:"projectKey,omitempty"`
	ProjectName     string `json:"projectName,omitempty"`
	ProjectDetached bool   `json:"projectDetached,omitempty"`

	ID            string     `json:"id"`
	SessionID     string     `json:"sessionId"`
	AssistantID   string     `json:"assistantId"`
	AssistantName string     `json:"assistantName"`
	Number        int        `json:"number"`
	Prompt        string     `json:"prompt"`
	Executor      string     `json:"executor,omitempty"`
	Display       string     `json:"display,omitempty"`
	Status        string     `json:"status"`
	ReviewReason  string     `json:"reviewReason,omitempty"`
	RetryOf       string     `json:"retryOf,omitempty"`
	Repository    string     `json:"repository,omitempty"`
	Git           GitResult  `json:"git"`
	PatchBytes    int        `json:"patchBytes"`
	StartedAt     time.Time  `json:"startedAt"`
	FinishedAt    *time.Time `json:"finishedAt,omitempty"`
}

// ModelPrompt supplies the same repository context on initial execution and replay.
func ModelPrompt(prompt, repo string) string {
	if repo == "" {
		return prompt
	}
	return "Work in the Git repository /workspace/" + repo + ". Leave changes uncommitted for review.\n\n" + prompt
}

var ErrRunBusy = errors.New("a Run is already using this workspace")

// Serialize admission, not execution. Ordinary turns can still run concurrently
// across sessions, but a tracked diff must not mix two assistants' changes.
func lockWorkspace(ctx context.Context, tx *sql.Tx, sess *Session, repo string) error {
	var owner string
	var err error
	if err = tx.QueryRowContext(ctx, `SELECT u.username FROM users u JOIN agent_sessions s ON u.username=s.user_id
 WHERE s.id=$1 AND s.user_id=$2 AND s.status='active' FOR UPDATE OF u`, sess.ID, sess.UserID).Scan(&owner); err != nil {
		return err
	}
	var busy bool
	if err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM agent_runs r JOIN agent_sessions s ON s.id=r.session_id
 WHERE s.user_id=$1 AND r.status IN ('running','approval')
 AND (r.session_id=$2 OR ((r.repository<>'' OR $3<>'') AND NOT (
   r.repository<>$3 AND r.repository ~ '^worktrees/rp-[a-f0-9]{32}$' AND $3 ~ '^worktrees/rp-[a-f0-9]{32}$'))))`, owner, sess.ID, repo).Scan(&busy); err != nil {
		return err
	}
	if busy {
		return ErrRunBusy
	}
	return nil
}

// ContinueRun adds a user turn to a conversation without replacing the original
// prompt, reusing a permission decision or creating a queued Run. Git snapshots
// and external executors have separate delivery and history contracts.
func (s *Store) ContinueRun(ctx context.Context, sess *Session, id, text string) (*Message, error) {
	return s.ContinueRunWithModel(ctx, sess, id, text, "")
}

// ContinueRunWithModel requires the exact original server-validated selection.
func (s *Store) ContinueRunWithModel(ctx context.Context, sess *Session, id, text, executor string) (*Message, error) {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := lockWorkspace(ctx, tx, sess, ""); err != nil {
		return nil, err
	}
	msg := &Message{ID: uuid.NewString(), SessionID: sess.ID, RunID: id, RunStatus: "running",
		Role: RoleUser, Content: text, Meta: json.RawMessage(`{"type":"follow_up"}`)}
	err = tx.QueryRowContext(ctx, `UPDATE agent_runs r SET status='running',finished_at=NULL
 FROM agent_sessions s JOIN agent_messages m ON m.session_id=s.id
 WHERE r.id=$1 AND m.id=r.id AND r.session_id=s.id AND s.id=$2 AND s.user_id=$3 AND s.kind='chat'
 AND r.finished_at IS NOT NULL AND r.repository='' AND coalesce(m.meta->>'executor','')=$4
 AND (s.project_id IS NULL OR EXISTS (SELECT FROM projects p LEFT JOIN projects parent ON parent.id=p.parent_id
   WHERE p.id=s.project_id AND p.user_id=s.user_id AND p.status='active' AND (p.parent_id IS NULL OR parent.status='active')))
 AND NOT EXISTS (SELECT FROM agent_messages c WHERE c.session_id=s.id AND c.role='event'
   AND c.meta->>'type'='clear' AND c.created_at>=r.started_at)
 RETURNING r.ordinal`, id, sess.ID, sess.UserID, executor).Scan(&msg.RunNumber)
	if err != nil {
		return nil, err
	}
	if executor != "" {
		msg.Meta, _ = json.Marshal(map[string]string{"type": "follow_up", "executor": executor})
	}
	if err = tx.QueryRowContext(ctx, `INSERT INTO agent_messages (id,session_id,role,content,meta,created_at,run_id)
 VALUES ($1,$2,'user',$3,$4,clock_timestamp(),$5) RETURNING created_at`,
		msg.ID, sess.ID, text, []byte(msg.Meta), id).Scan(&msg.CreatedAt); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE agent_sessions SET updated_at=$2 WHERE id=$1`, sess.ID, msg.CreatedAt); err != nil {
		return nil, err
	}
	return msg, tx.Commit()
}

func (s *Store) BeginRun(ctx context.Context, sess *Session, prompt, repo, retry string, meta any) (*Run, error) {
	if meta == nil {
		meta = map[string]string{"type": "user"}
	}
	raw, err := json.Marshal(meta)
	if err != nil {
		return nil, err
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := lockWorkspace(ctx, tx, sess, repo); err != nil {
		return nil, err
	}
	owner := sess.UserID
	run := &Run{ID: uuid.NewString(), SessionID: sess.ID, AssistantID: sess.AssistantID, Status: "running", Prompt: prompt, Repository: repo, RetryOf: retry}
	// A project chat has its own working copy, distinct from the assistant's primary chat.
	var pid, projectPath string
	err = tx.QueryRowContext(ctx, `SELECT p.id,p.repo_path FROM projects p
        JOIN agent_sessions s ON s.id=$1 AND s.user_id=p.user_id
        LEFT JOIN projects parent ON parent.id=p.parent_id
        WHERE p.status='active' AND (p.parent_id IS NULL OR parent.status='active')
        AND (p.id=s.project_id OR p.coordinator_assistant_id=s.assistant_id)
        ORDER BY (p.id=s.project_id) DESC NULLS LAST LIMIT 1`, sess.ID).Scan(&pid, &projectPath)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if sess.ProjectID != "" && (pid == "" || (repo != "" && repo != projectPath)) {
		return nil, errors.New("project is archived or repository does not match the session")
	}
	if retry != "" && pid == "" {
		if err = tx.QueryRowContext(ctx, `SELECT coalesce(p.id,''),r.project_detached FROM agent_runs r
            JOIN agent_sessions s ON s.id=r.session_id
            LEFT JOIN projects p ON p.id=r.project_id AND p.user_id=s.user_id AND p.status='active'
              AND (p.parent_id IS NULL OR EXISTS (SELECT FROM projects g WHERE g.id=p.parent_id AND g.status='active'))
            WHERE r.id=$1 AND s.user_id=$2 AND r.repository=$3`, retry, owner, repo).Scan(&pid, &run.ProjectDetached); err != nil {
			return nil, err
		}
	}
	if err = tx.QueryRowContext(ctx, `INSERT INTO agent_runs (id,session_id,ordinal,status,repository,retry_of,project_id,project_detached)
 SELECT $1,$2,COALESCE(max(ordinal),0)+1,'running',$3,NULLIF($4,''),NULLIF($5,''),$6 FROM agent_runs WHERE session_id=$2
 RETURNING ordinal,started_at`, run.ID, sess.ID, repo, retry, pid, run.ProjectDetached).Scan(&run.Number, &run.StartedAt); err != nil {
		return nil, err
	}
	// Publish the display text atomically with the expanded prompt. A session
	// reloading during startup must never briefly show the skill instructions.
	if err = tx.QueryRowContext(ctx, `INSERT INTO agent_messages (id,session_id,role,content,meta,created_at,run_id)
 VALUES ($1,$2,'user',$3,$4,$5,$1) RETURNING COALESCE(meta->>'display',''),COALESCE(meta->>'executor',''),coalesce(meta->>'reviewOf',''),coalesce(meta->>'useRules','')='true'`,
		run.ID, sess.ID, prompt, raw, run.StartedAt).Scan(&run.Display, &run.Executor, &run.ReviewOf, &run.UseRules); err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE agent_sessions SET updated_at=$2 WHERE id=$1`, sess.ID, run.StartedAt); err != nil {
		return nil, err
	}
	return run, tx.Commit()
}

func (s *Store) Approval(ctx context.Context, id string, waiting bool) error {
	status := "running"
	if waiting {
		status = "approval"
	}
	_, err := s.DB.ExecContext(ctx, "UPDATE agent_runs SET status=$2 WHERE id=$1 AND status IN ('running','approval')", id, status)
	return err
}

// Supersede only a nonzero exit followed by the same successful invocation.
// Keep denied, interrupted and ambiguous results visible.
const unresolvedStep = ` (t.meta->>'status' IN ('failed','error','pending','in_progress','running')
 OR (split_part(t.meta->>'title',' · ',1)='Bash' AND t.meta->'output'->>'exitCode'<>'0'))
 AND NOT (coalesce(split_part(t.meta->>'title',' · ',1)='Bash'
 AND t.meta->'output'->>'exitCode' ~ '^[1-9][0-9]*$'
 AND length(t.meta->'input'->>'command')>0,false)
 AND EXISTS (SELECT FROM agent_messages ok WHERE ok.run_id=t.run_id AND ok.role='tool'
 AND ok.created_at>t.created_at AND split_part(ok.meta->>'title',' · ',1)='Bash'
 AND ok.meta->>'status'='completed' AND ok.meta->'output'->>'exitCode'='0'
 AND ok.meta->'input'=t.meta->'input')) `

func (s *Store) FinishRun(ctx context.Context, id, status string, git GitResult, patch []byte) (string, error) {
	raw, err := json.Marshal(git)
	if err != nil {
		return "", err
	}
	var actual string
	err = s.DB.QueryRowContext(ctx, `UPDATE agent_runs SET
 status=CASE WHEN $2='finished' AND EXISTS (
   SELECT FROM agent_messages t WHERE t.run_id=$1 AND t.role='tool'
   AND t.created_at >= (SELECT max(created_at) FROM agent_messages WHERE run_id=$1 AND role='user' AND (id=$1 OR meta->>'type'='follow_up'))
   AND `+unresolvedStep+`
 ) THEN 'review' ELSE $2 END,git=$3,patch=$4,finished_at=now()
 WHERE id=$1 AND status IN ('running','approval') RETURNING status`, id, status, raw, patch).Scan(&actual)
	return actual, err
}

func (s *Store) InterruptRuns(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `UPDATE agent_runs SET status='interrupted',finished_at=now() WHERE status IN ('running','approval')`)
	return err
}

// BackfillLegacyRuns groups pre-upgrade user turns into agent_runs. The embedded
// schema runs the same block once on upgrade; tests call this after inserting
// legacy rows because MigrateEmbedded skips when the schema hash is unchanged.
func (s *Store) BackfillLegacyRuns(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, `
DO $backfill$
BEGIN
    IF EXISTS (SELECT 1 FROM agent_messages WHERE role='user' AND run_id IS NULL) THEN
        CREATE TEMP TABLE legacy_run_rows ON COMMIT DROP AS
        SELECT id, session_id, role, meta, created_at,
            count(*) FILTER (WHERE role='user') OVER
              (PARTITION BY session_id ORDER BY created_at, id) AS ordinal
        FROM agent_messages;
        INSERT INTO agent_runs(id, session_id, ordinal, status, started_at, finished_at)
        SELECT max(id) FILTER (WHERE role='user'), session_id, ordinal,
            CASE WHEN bool_or(meta->>'stopReason'='cancelled') THEN 'cancelled'
                 WHEN bool_or(meta->>'type'='error') THEN 'failed'
                 WHEN NOT bool_or(role='assistant') THEN 'interrupted'
                 WHEN bool_or(role='tool' AND (meta->>'status'='failed'
                       OR (meta->>'title'='Bash' AND meta->'output'->>'exitCode'<>'0'))) THEN 'review'
                 ELSE 'finished' END,
            min(created_at), max(created_at)
        FROM legacy_run_rows WHERE ordinal > 0 GROUP BY session_id, ordinal
        ON CONFLICT DO NOTHING;
        UPDATE agent_messages m SET run_id=r.id
        FROM legacy_run_rows l JOIN agent_runs r USING (session_id, ordinal)
        WHERE m.id=l.id AND m.run_id IS NULL
          AND COALESCE(m.meta->>'type','') NOT IN ('routine_result','routine_misrouted');
    END IF;
END;
$backfill$`)
	return err
}

// Project only a reason code for history and project lists. Old Runs have
// the same tool and decision records, so they need no backfill. Match the
// decision within the last turn because tool IDs can be reused on follow-up.
const reviewReasonSQL = `CASE WHEN r.status='review' THEN coalesce((
 WITH turn AS (
   SELECT max(created_at) AS start_at FROM agent_messages
   WHERE run_id=r.id AND role='user' AND (id=r.id OR meta->>'type'='follow_up')
 ), step AS (
   SELECT t.meta FROM agent_messages t,turn
   WHERE t.run_id=r.id AND t.role='tool' AND t.created_at>=turn.start_at
     AND ` + unresolvedStep + `
   ORDER BY t.created_at DESC,t.id DESC LIMIT 1
 )
 SELECT CASE
   WHEN step.meta->>'title'='AskUserQuestion' AND step.meta->>'output'='error: user cancelled the question' THEN 'questionCancelled'
   WHEN d.meta->>'outcome'='cancelled' THEN 'approvalCancelled'
   WHEN d.meta->>'outcome'='auto_deny' OR d.meta->>'optionId' IN ('reject','reject_tool')
     OR step.meta->>'output'='Permission rejected by user.' THEN 'approvalRejected'
   WHEN step.meta->>'status' IN ('pending','in_progress','running') THEN 'toolIncomplete'
   WHEN step.meta->>'kind'='execute' OR lower(step.meta->>'title') IN ('bash','shell','command','exec','terminal','run','sh') THEN 'commandFailed'
   ELSE 'toolFailed' END
 FROM step CROSS JOIN turn LEFT JOIN LATERAL (
   SELECT p.meta FROM agent_messages p
   WHERE p.run_id=r.id AND p.role='permission' AND p.created_at>=turn.start_at
     AND coalesce(p.meta->>'toolId',p.meta->>'requestId')=step.meta->>'toolId'
     AND p.meta->>'outcome'<>'requested'
   ORDER BY p.created_at DESC,p.id DESC LIMIT 1
 ) d ON true
), 'answerIncomplete') ELSE '' END`

const runQuery = `SELECT r.id,r.session_id,COALESCE(s.assistant_id,''),COALESCE(a.name,''),r.ordinal,m.content,COALESCE(m.meta->>'display',''),COALESCE(m.meta->>'executor',''),coalesce(m.meta->>'reviewOf',''),coalesce(m.meta->>'useRules','')='true',
 r.status,COALESCE(r.retry_of,''),r.repository,r.git,COALESCE(octet_length(r.patch),0),r.started_at,r.finished_at,
 coalesce(parent.key,p.key,''),coalesce(parent.name,p.name,''),r.project_detached, ` + reviewReasonSQL + `
 FROM agent_runs r JOIN agent_sessions s ON s.id=r.session_id
 LEFT JOIN projects p ON p.id=r.project_id AND p.user_id=s.user_id
 LEFT JOIN projects parent ON parent.id=p.parent_id AND parent.user_id=s.user_id
 LEFT JOIN assistants a ON a.id=s.assistant_id AND a.user_id=s.user_id
 JOIN agent_messages m ON m.id=r.id WHERE s.user_id=$1`

func scanRun(row interface{ Scan(...any) error }) (*Run, error) {
	var r Run
	var raw []byte
	if err := row.Scan(&r.ID, &r.SessionID, &r.AssistantID, &r.AssistantName, &r.Number, &r.Prompt, &r.Display, &r.Executor, &r.ReviewOf, &r.UseRules, &r.Status, &r.RetryOf, &r.Repository, &raw, &r.PatchBytes, &r.StartedAt, &r.FinishedAt, &r.ProjectKey, &r.ProjectName, &r.ProjectDetached, &r.ReviewReason); err != nil {
		return nil, err
	}
	return &r, json.Unmarshal(raw, &r.Git)
}

func (s *Store) GetRun(ctx context.Context, owner, id string) (*Run, error) {
	return scanRun(s.DB.QueryRowContext(ctx, runQuery+" AND r.id=$2", owner, id))
}

func (s *Store) Runs(ctx context.Context, owner, query, status, before string) ([]*Run, error) {
	return s.ProjectRuns(ctx, owner, query, status, before, "")
}

func (s *Store) ProjectRuns(ctx context.Context, owner, query, status, before, key string) ([]*Run, error) {
	rows, err := s.DB.QueryContext(ctx, runQuery+`
 AND ($2='' OR strpos(lower(COALESCE(NULLIF(m.meta->>'display',''),m.content)),lower($2))>0 OR strpos(lower(a.name),lower($2))>0 OR strpos(lower(r.repository),lower($2))>0 OR strpos(lower(coalesce(parent.name,p.name)),lower($2))>0)
 AND ($5='' OR p.key=$5 OR parent.key=$5)
 AND ($3='' OR r.status=$3)
 AND ($4='' OR (r.started_at,r.id)<(SELECT b.started_at,b.id FROM agent_runs b JOIN agent_sessions bs ON bs.id=b.session_id WHERE b.id=$4 AND bs.user_id=$1))
 ORDER BY r.started_at DESC,r.id DESC LIMIT 31`, owner, query, status, before, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*Run, 0, 31)
	for rows.Next() {
		r, err := scanRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) Patch(ctx context.Context, owner, id string) ([]byte, error) {
	var b []byte
	err := s.DB.QueryRowContext(ctx, `SELECT patch FROM agent_runs r JOIN agent_sessions s ON s.id=r.session_id WHERE s.user_id=$1 AND r.id=$2 AND octet_length(patch)>0`, owner, id).Scan(&b)
	return b, err
}

// SaveRunGit writes the current git snapshot onto an active Run (Before fields
// mid-turn, or any non-commit update). Delivery commits use SaveCommit.
func (s *Store) SaveRunGit(ctx context.Context, id string, git GitResult) error {
	raw, err := json.Marshal(git)
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, `UPDATE agent_runs r SET git=$2,
 project_id=CASE WHEN r.project_detached OR r.project_id IS NOT NULL OR $3='' THEN r.project_id
 ELSE roundpen_repo_project(s.user_id,r.repository,r.started_at) END
 FROM agent_sessions s WHERE r.id=$1 AND s.id=r.session_id AND r.status IN ('running','approval')`, id, raw, git.Base)
	return err
}

func (s *Store) SaveCommit(ctx context.Context, id string, git GitResult) error {
	raw, err := json.Marshal(git)
	if err != nil {
		return err
	}
	res, err := s.DB.ExecContext(ctx, `UPDATE agent_runs SET git=$2 WHERE id=$1 AND NOT (git ? 'commit')`, id, raw)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrRunBusy
	}
	return nil
}

// AssignRun changes organization only. The original session, repository,
// transcript and patch stay intact. An explicit removal survives schema replay.
func (s *Store) AssignRun(ctx context.Context, owner, id, key string) (*Run, error) {
	res, err := s.DB.ExecContext(ctx, `UPDATE agent_runs r
    SET project_id=p.id,project_detached=($3='')
    FROM agent_sessions s LEFT JOIN projects p ON p.user_id=s.user_id AND p.key=$3 AND p.status='active'
    LEFT JOIN projects parent ON parent.id=p.parent_id
    WHERE r.id=$2 AND s.id=r.session_id AND s.user_id=$1
      AND ($3='' OR (p.id IS NOT NULL AND (p.parent_id IS NULL OR parent.status='active')))`, owner, id, key)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, sql.ErrNoRows
	}
	return s.GetRun(ctx, owner, id)
}

// ProjectNotes returns only visible prompts and final answers. Never include
// tool output, hidden instructions, or messages preceding a context reset.
type ProjectNote struct {
	Title      string `json:"title"`
	Result     string `json:"result"`
	Status     string `json:"status"`
	Repository string `json:"repository"`
}

func (s *Store) ProjectNotes(ctx context.Context, owner, pid, excludeSession string) ([]ProjectNote, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT left(coalesce(w.title,nullif(m.meta->>'display',''),m.content),240),
      left(substring(a.content FROM coalesce((a.meta->>'answerStart')::int,0)+1),750),r.status,r.repository
    FROM agent_runs r JOIN agent_sessions s ON s.id=r.session_id
    JOIN projects p ON p.id=r.project_id AND p.user_id=s.user_id
    JOIN agent_messages m ON m.id=r.id
    LEFT JOIN project_workers w ON w.session_id=s.id AND w.user_id=s.user_id
    LEFT JOIN LATERAL (SELECT content,meta FROM agent_messages
      WHERE run_id=r.id AND role='assistant' AND coalesce(meta->>'type','assistant') IN ('assistant','agent_message')
      AND content<>'(no response)' ORDER BY created_at DESC LIMIT 1) a ON true
    WHERE s.user_id=$1 AND (p.id=$2 OR ($3='' AND p.parent_id=$2)) AND s.id<>$3 AND r.finished_at IS NOT NULL
      AND ($3='' OR r.repository='' OR r.repository=p.repo_path)
      AND coalesce(m.meta->>'executor','')=''
      AND NOT EXISTS (SELECT FROM agent_messages c WHERE c.session_id=s.id AND c.role='event'
        AND c.meta->>'type'='clear' AND c.created_at>=r.started_at)
    ORDER BY r.started_at DESC,r.id DESC LIMIT 5`, owner, pid, excludeSession)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	notes := []ProjectNote{}
	for rows.Next() {
		var n ProjectNote
		var answer sql.NullString
		if err := rows.Scan(&n.Title, &answer, &n.Status, &n.Repository); err != nil {
			return nil, err
		}
		n.Result = answer.String
		if strings.HasPrefix(n.Title, "[Work Pulse]") {
			n.Title = "Project follow-up"
		}
		notes = append(notes, n)
	}
	return notes, rows.Err()
}

// Only an explicitly opened project session may import earlier results.
func (s *Store) SessionProjectNotes(ctx context.Context, sessionID string) ([]ProjectNote, error) {
	var owner, pid string
	err := s.DB.QueryRowContext(ctx, `SELECT user_id,project_id FROM agent_sessions s
        WHERE id=$1 AND project_id IS NOT NULL AND NOT EXISTS
        (SELECT FROM agent_messages WHERE session_id=s.id AND role='event' AND meta->>'type'='clear')`, sessionID).Scan(&owner, &pid)
	if err != nil {
		return nil, err
	}
	return s.ProjectNotes(ctx, owner, pid, sessionID)
}
