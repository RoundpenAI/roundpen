-- Keep track of successful, one-time removal of retired secret files. Old
-- workspace records can remain after the owning account has been deleted.
CREATE TABLE IF NOT EXISTS legacy_workspace_credentials_cleaned (
    workspace_id TEXT PRIMARY KEY,
    cleaned_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
