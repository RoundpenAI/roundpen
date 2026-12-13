-- Durable account workspace IDs survive instance replacement. Only a recorded,
-- unambiguous legacy binding may reuse a user-* directory. Never guess from a
-- normalized username, even if a directory with that name still exists.
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS owner TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS workspace_id TEXT;
ALTER TABLE users ALTER COLUMN workspace_id SET DEFAULT ('account-' || gen_random_uuid()::text);
DO $migration$
DECLARE
    ambiguous_id TEXT;
BEGIN
    IF EXISTS (SELECT FROM users WHERE workspace_id IS NULL) THEN
        SELECT s.workspace_id INTO ambiguous_id
        FROM sandboxes s LEFT JOIN users u ON u.username = s.owner
        WHERE s.workspace_id ~ '^user-[a-z0-9-]{1,40}$' AND s.workspace_id <> s.id
        GROUP BY s.workspace_id
        HAVING count(DISTINCT (s.owner, s.created_at >= u.created_at)) > 1 LIMIT 1;
        IF FOUND THEN
            RAISE EXCEPTION 'Legacy workspace % has multiple owners. Resolve ownership before upgrading.', ambiguous_id;
        END IF;

        -- Include soft-deleted instances for users who have no live slot.
        -- A scalar subquery also rejects multiple directories for one owner.
        UPDATE users u SET workspace_id = COALESCE((
            SELECT DISTINCT s.workspace_id FROM sandboxes s
            WHERE s.owner = u.username AND s.created_at >= u.created_at
              AND s.workspace_id ~ '^user-[a-z0-9-]{1,40}$' AND s.workspace_id <> s.id
        ), 'account-' || gen_random_uuid()::text)
        WHERE u.workspace_id IS NULL;
    END IF;
END;
$migration$;
-- A legacy account may already have been deleted and its login reused.
-- Name-based discovery must not reattach its still-running instances.
UPDATE sandboxes s SET owner = '@retired/' || s.id
WHERE s.deleted_at IS NULL AND s.owner NOT LIKE '@retired/%'
  AND s.workspace_id ~ '^user-[a-z0-9-]{1,40}$' AND s.workspace_id <> s.id
  AND NOT EXISTS (SELECT FROM users u WHERE u.username = s.owner AND u.workspace_id = s.workspace_id);
ALTER TABLE users ALTER COLUMN workspace_id SET NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS users_workspace_id_uniq ON users (workspace_id);
