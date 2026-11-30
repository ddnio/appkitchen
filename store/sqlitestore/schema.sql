CREATE TABLE IF NOT EXISTS projects (
    id TEXT PRIMARY KEY,
    owner TEXT NOT NULL,
    name TEXT NOT NULL,
    engine TEXT NOT NULL DEFAULT 'vanilla',
    publish_slug TEXT UNIQUE,
    published_version_n INTEGER NOT NULL DEFAULT 0,
    publication_revision INTEGER NOT NULL DEFAULT 0,
    published_hash TEXT NOT NULL DEFAULT '',
    published_name TEXT NOT NULL DEFAULT '',
    published_at INTEGER NOT NULL DEFAULT 0,
    clarify_used INTEGER NOT NULL DEFAULT 0,
    pending_clarify_json TEXT NOT NULL DEFAULT 'null',
    pending_plan_json TEXT NOT NULL DEFAULT 'null',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS projects_owner ON projects(owner, updated_at);
CREATE TABLE IF NOT EXISTS versions (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    n INTEGER NOT NULL,
    code TEXT NOT NULL,
    files_json TEXT NOT NULL DEFAULT '',
    compile_ms_json TEXT NOT NULL DEFAULT 'null',
    publish_code TEXT NOT NULL DEFAULT '',
    spec_json TEXT NOT NULL,
    report_json TEXT NOT NULL,
    screenshot_png BLOB,
    score_json TEXT NOT NULL,
    flagged INTEGER NOT NULL,
    unverified INTEGER NOT NULL,
    parent_n INTEGER NOT NULL,
    route TEXT NOT NULL,
    source_message TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    source_hash TEXT NOT NULL DEFAULT '',
    toolchain_id TEXT NOT NULL DEFAULT '',
    seed_json TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (project_id, n)
);
-- Per-viewport seeded first-screen screenshots ('d1280', 'm375'). versions.screenshot_png keeps d1280.
CREATE TABLE IF NOT EXISTS version_screenshots (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    version_n INTEGER NOT NULL,
    viewport TEXT NOT NULL,
    png BLOB NOT NULL,
    PRIMARY KEY (project_id, version_n, viewport)
);
CREATE TABLE IF NOT EXISTS turns (
    id INTEGER PRIMARY KEY,
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    run_id TEXT NOT NULL,
    user_message TEXT NOT NULL,
    route TEXT NOT NULL,
    summary TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS turns_project ON turns(project_id, id);
CREATE TABLE IF NOT EXISTS events (
    project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
    seq INTEGER NOT NULL,
    run_id TEXT NOT NULL,
    ts TEXT NOT NULL,
    type TEXT NOT NULL,
    agent TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    PRIMARY KEY (project_id, seq)
);
CREATE TABLE IF NOT EXISTS active_runs (
    project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    run_id TEXT NOT NULL,
    started_at INTEGER NOT NULL,
    committed_n INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS app_records (
    app_id TEXT NOT NULL,
    collection TEXT NOT NULL,
    id TEXT NOT NULL,
    data_json TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    origin TEXT NOT NULL DEFAULT 'user' CHECK (origin IN ('user', 'seed')),
    PRIMARY KEY (app_id, collection, id)
);
CREATE INDEX IF NOT EXISTS app_records_order ON app_records(app_id, collection, created_at);
-- Content-addressed, immutable built documents. hash is the build key; pinned rows back publications.
CREATE TABLE IF NOT EXISTS artifacts (
    hash TEXT PRIMARY KEY,
    target TEXT NOT NULL,
    html_gzip BLOB NOT NULL,
    bytes INTEGER NOT NULL,
    created_at TEXT NOT NULL,
    pinned INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS reserved_slugs (
    slug TEXT PRIMARY KEY,
    project_id TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS reserved_slugs_project ON reserved_slugs(project_id);
CREATE TABLE IF NOT EXISTS users (
    id TEXT PRIMARY KEY,
    email TEXT NOT NULL UNIQUE,
    name TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    role TEXT NOT NULL DEFAULT 'user',
    status TEXT NOT NULL DEFAULT 'active',
    daily_quota INTEGER,
    last_login_at TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
    token_hash TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);
CREATE TABLE IF NOT EXISTS usage_ledger (
    run_id TEXT PRIMARY KEY,
    subject TEXT NOT NULL,
    project_id TEXT NOT NULL DEFAULT '',
    kind TEXT NOT NULL,
    parent_run_id TEXT NOT NULL DEFAULT '',
    day TEXT NOT NULL,
    cost INTEGER NOT NULL DEFAULT 0,
    tokens_in INTEGER NOT NULL DEFAULT 0,
    tokens_out INTEGER NOT NULL DEFAULT 0,
    image_count INTEGER NOT NULL DEFAULT 0,
    cost_usd_micros INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL CHECK (status IN ('reserved','charged','refunded')),
    outcome TEXT NOT NULL DEFAULT '',
    model TEXT NOT NULL DEFAULT '',
    duration_ms INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL,
    settled_at TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_ledger_subject_day ON usage_ledger(subject, day);
CREATE INDEX IF NOT EXISTS idx_ledger_day ON usage_ledger(day);
CREATE TABLE IF NOT EXISTS admin_audit (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    actor_id TEXT NOT NULL,
    action TEXT NOT NULL,
    target TEXT NOT NULL DEFAULT '',
    detail_json TEXT NOT NULL DEFAULT '{}',
    ip_hash TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_created ON admin_audit(created_at);
CREATE TABLE IF NOT EXISTS site_settings (
    key TEXT PRIMARY KEY,
    value_json TEXT NOT NULL,
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS showcase_entries (
    project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
    state TEXT NOT NULL CHECK (state IN ('featured','hidden')),
    rank INTEGER NOT NULL DEFAULT 0,
    pinned_version_n INTEGER NOT NULL DEFAULT 0,
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS model_settings (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    base_url TEXT NOT NULL DEFAULT '',
    api_key_enc BLOB,
    api_key_last4 TEXT NOT NULL DEFAULT '',
    model_fast TEXT NOT NULL DEFAULT '',
    model_strong TEXT NOT NULL DEFAULT '',
    model_image TEXT NOT NULL DEFAULT '',
    prices_json TEXT NOT NULL DEFAULT '{}',
    version INTEGER NOT NULL DEFAULT 0,
    updated_by TEXT NOT NULL DEFAULT '',
    updated_at TEXT NOT NULL DEFAULT ''
);
