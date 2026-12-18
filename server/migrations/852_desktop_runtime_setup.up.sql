-- A Desktop machine awaiting its first local runtime. Never a claim target.
CREATE TABLE desktop_runtime_setup (
    workspace_id uuid NOT NULL,
    daemon_id text NOT NULL,
    owner_id uuid NOT NULL,
    seen_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, daemon_id)
);
