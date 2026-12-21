-- Only NAS-side adapters may decrypt personal credentials.
CREATE TABLE IF NOT EXISTS skill_credentials (
    user_id text NOT NULL REFERENCES users(username) ON DELETE CASCADE,
    sku text NOT NULL,
    provider text NOT NULL,
    sealed text NOT NULL CHECK (sealed LIKE 'enc:v1:%'),
    revision uuid NOT NULL DEFAULT gen_random_uuid(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(user_id,sku,provider)
);
