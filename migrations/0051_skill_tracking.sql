-- Each row belongs to one NAS member and one registered skill.
CREATE TABLE IF NOT EXISTS skill_tracking (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    sku text NOT NULL,
    user_id text NOT NULL REFERENCES users(username) ON DELETE CASCADE,
    version uuid NOT NULL DEFAULT gen_random_uuid(),
    active boolean NOT NULL DEFAULT true,
    next_check timestamptz NOT NULL,
    sealed text NOT NULL CHECK (sealed LIKE 'enc:v1:%')
);
CREATE INDEX IF NOT EXISTS skill_tracking_due ON skill_tracking(sku,next_check) WHERE active;
CREATE INDEX IF NOT EXISTS skill_tracking_owner ON skill_tracking(user_id,sku);
