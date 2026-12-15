-- Keep physical working copies distinct, even for identical Git origins.
ALTER TABLE projects ADD COLUMN IF NOT EXISTS automatic boolean NOT NULL DEFAULT false;
ALTER TABLE projects ADD COLUMN IF NOT EXISTS pinned boolean NOT NULL DEFAULT false;
ALTER TABLE projects ADD COLUMN IF NOT EXISTS parent_id text REFERENCES projects(id) ON DELETE SET NULL;
ALTER TABLE projects ADD COLUMN IF NOT EXISTS recap_hash text NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN IF NOT EXISTS recap text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS project_copy_idx ON projects(user_id, repo_path);
CREATE INDEX IF NOT EXISTS projects_parent_idx ON projects(parent_id);
ALTER TABLE agent_sessions ADD COLUMN IF NOT EXISTS project_id text REFERENCES projects(id) ON DELETE SET NULL;
CREATE UNIQUE INDEX IF NOT EXISTS project_session_idx ON agent_sessions(user_id, project_id, assistant_id)
    WHERE status='active' AND project_id IS NOT NULL;
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS project_id text REFERENCES projects(id) ON DELETE SET NULL;
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS project_detached boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS project_runs_idx ON agent_runs(project_id, started_at DESC, id DESC);

-- Called only after a Git baseline was captured. Creating a view never creates
-- a coordinator, clones, or writes to the workspace. Archived paths stay muted.
CREATE OR REPLACE FUNCTION roundpen_repo_project(owner_id text, repo text, activity timestamptz)
RETURNS text LANGUAGE plpgsql AS $project$
DECLARE pid text;
BEGIN
    IF repo IS NULL OR repo='' THEN RETURN NULL; END IF;
    IF NOT EXISTS (SELECT FROM projects WHERE user_id=owner_id AND repo_path=repo) THEN
        INSERT INTO projects(id,key,user_id,name,slug,repo_path,automatic,created_at,updated_at)
        VALUES (gen_random_uuid()::text, 'PRJ-' || nextval('project_key_seq'), owner_id,
            CASE WHEN repo='.' THEN 'workspace' ELSE left(regexp_replace(repo, '^.*/', ''),120) END,
            'repo-' || gen_random_uuid()::text,repo,true,activity,activity)
        ON CONFLICT (user_id,repo_path) DO NOTHING;
    END IF;
    SELECT p.id INTO pid FROM projects p LEFT JOIN projects parent ON parent.id=p.parent_id
      WHERE p.user_id=owner_id AND p.repo_path=repo AND p.status='active'
        AND (p.parent_id IS NULL OR parent.status='active');
    RETURN pid;
END
$project$;

-- Coordinator and worker prompts need no Git tracking to belong to a project.
UPDATE agent_runs r SET project_id=p.id
FROM agent_sessions s JOIN projects p ON p.user_id=s.user_id AND p.coordinator_assistant_id=s.assistant_id
WHERE s.id=r.session_id AND r.project_id IS NULL AND NOT r.project_detached;
WITH copies AS MATERIALIZED (
    SELECT s.user_id,r.repository,max(r.started_at) AS activity
    FROM agent_runs r JOIN agent_sessions s ON s.id=r.session_id
    WHERE r.project_id IS NULL AND NOT r.project_detached AND r.repository<>'' AND r.git->>'base' <> ''
    GROUP BY s.user_id,r.repository
), resolved AS MATERIALIZED (
    SELECT user_id,repository,roundpen_repo_project(user_id,repository,activity) AS pid FROM copies
)
UPDATE agent_runs r SET project_id=c.pid FROM agent_sessions s JOIN resolved c ON c.user_id=s.user_id
WHERE s.id=r.session_id AND c.repository=r.repository AND r.project_id IS NULL AND NOT r.project_detached
    AND r.git->>'base' <> '' AND c.pid IS NOT NULL;
