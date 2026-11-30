package sqlitestore

import (
	"database/sql"
	"fmt"
	"time"
)

func migrate(tx *sql.Tx) error {
	for _, table := range []struct {
		name    string
		columns []struct{ name, definition string }
	}{
		{"projects", []struct{ name, definition string }{
			{"engine", "TEXT NOT NULL DEFAULT 'vanilla'"},
			{"publication_revision", "INTEGER NOT NULL DEFAULT 0"},
			{"published_hash", "TEXT NOT NULL DEFAULT ''"},
			{"published_name", "TEXT NOT NULL DEFAULT ''"},
			{"published_at", "INTEGER NOT NULL DEFAULT 0"},
			{"pending_plan_json", "TEXT NOT NULL DEFAULT 'null'"},
		}},
		{"versions", []struct{ name, definition string }{
			{"files_json", "TEXT NOT NULL DEFAULT ''"},
			{"compile_ms_json", "TEXT NOT NULL DEFAULT 'null'"},
			{"publish_code", "TEXT NOT NULL DEFAULT ''"},
			{"source_hash", "TEXT NOT NULL DEFAULT ''"},
			{"toolchain_id", "TEXT NOT NULL DEFAULT ''"},
			{"seed_json", "TEXT NOT NULL DEFAULT ''"},
		}},
		{"active_runs", []struct{ name, definition string }{
			{"committed_n", "INTEGER NOT NULL DEFAULT 0"},
		}},
		{"app_records", []struct{ name, definition string }{
			{"origin", "TEXT NOT NULL DEFAULT 'user' CHECK (origin IN ('user', 'seed'))"},
		}},
	} {
		existing, err := tableColumns(tx, table.name)
		if err != nil {
			return err
		}
		for _, column := range table.columns {
			if !existing[column.name] {
				if _, err := tx.Exec(fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table.name, column.name, column.definition)); err != nil {
					return fmt.Errorf("migrate %s.%s: %w", table.name, column.name, err)
				}
			}
		}
	}
	if _, err := tx.Exec(`
		UPDATE projects
		SET published_name = CASE
		      WHEN published_name = '' THEN COALESCE(
		        (SELECT NULLIF(CASE WHEN json_valid(v.spec_json) THEN COALESCE(json_extract(v.spec_json, '$.app_name'), '') ELSE '' END, '')
		         FROM versions v WHERE v.project_id = projects.id AND v.n = projects.published_version_n),
		        name
		      )
		      ELSE published_name
		    END,
		    published_at = CASE
		      WHEN published_at = 0 THEN COALESCE(
		        (SELECT v.created_at FROM versions v WHERE v.project_id = projects.id AND v.n = projects.published_version_n),
		        updated_at
		      )
		      ELSE published_at
		    END
		WHERE published_version_n > 0 AND (published_name = '' OR published_at = 0)`); err != nil {
		return fmt.Errorf("migrate published metadata backfill: %w", err)
	}
	if _, err := tx.Exec(`
		INSERT OR IGNORE INTO reserved_slugs(slug, project_id, created_at)
		SELECT publish_slug, id, ?
		FROM projects
		WHERE publish_slug IS NOT NULL AND publish_slug != ''`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return fmt.Errorf("migrate reserved_slugs backfill: %w", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS users (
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
		)`,
		`CREATE TABLE IF NOT EXISTS sessions (
			token_hash TEXT PRIMARY KEY,
			user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			expires_at TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at)`,
		`CREATE TABLE IF NOT EXISTS usage_ledger (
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
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ledger_subject_day ON usage_ledger(subject, day)`,
		`CREATE INDEX IF NOT EXISTS idx_ledger_day ON usage_ledger(day)`,
		`CREATE TABLE IF NOT EXISTS admin_audit (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			actor_id TEXT NOT NULL,
			action TEXT NOT NULL,
			target TEXT NOT NULL DEFAULT '',
			detail_json TEXT NOT NULL DEFAULT '{}',
			ip_hash TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_created ON admin_audit(created_at)`,
		`CREATE TABLE IF NOT EXISTS site_settings (
			key TEXT PRIMARY KEY,
			value_json TEXT NOT NULL,
			updated_by TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS showcase_entries (
			project_id TEXT PRIMARY KEY REFERENCES projects(id) ON DELETE CASCADE,
			state TEXT NOT NULL CHECK (state IN ('featured','hidden')),
			rank INTEGER NOT NULL DEFAULT 0,
			pinned_version_n INTEGER NOT NULL DEFAULT 0,
			updated_by TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS model_settings (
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
		)`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("migrate auth/ops schema: %w", err)
		}
	}
	userCols, err := tableColumns(tx, "users")
	if err != nil {
		return err
	}
	for _, column := range []struct{ name, definition string }{
		{"role", "TEXT NOT NULL DEFAULT 'user'"},
		{"status", "TEXT NOT NULL DEFAULT 'active'"},
		{"daily_quota", "INTEGER"},
		{"last_login_at", "TEXT NOT NULL DEFAULT ''"},
	} {
		if !userCols[column.name] {
			if _, err := tx.Exec(fmt.Sprintf("ALTER TABLE users ADD COLUMN %s %s", column.name, column.definition)); err != nil {
				return fmt.Errorf("migrate users.%s: %w", column.name, err)
			}
		}
	}
	ledgerCols, err := tableColumns(tx, "usage_ledger")
	if err != nil {
		return err
	}
	if !ledgerCols["parent_run_id"] {
		if _, err := tx.Exec("ALTER TABLE usage_ledger ADD COLUMN parent_run_id TEXT NOT NULL DEFAULT ''"); err != nil {
			return fmt.Errorf("migrate usage_ledger.parent_run_id: %w", err)
		}
	}
	if _, err := tx.Exec("CREATE INDEX IF NOT EXISTS idx_ledger_parent_kind ON usage_ledger(parent_run_id, kind)"); err != nil {
		return fmt.Errorf("migrate usage_ledger idx_ledger_parent_kind: %w", err)
	}
	var hasShowcaseMode int
	if err := tx.QueryRow("SELECT COUNT(*) FROM site_settings WHERE key = 'showcase_mode'").Scan(&hasShowcaseMode); err != nil {
		return fmt.Errorf("migrate check showcase_mode: %w", err)
	}
	if hasShowcaseMode == 0 {
		var publishedCount int
		if err := tx.QueryRow("SELECT COUNT(*) FROM projects WHERE published_version_n > 0").Scan(&publishedCount); err != nil {
			return fmt.Errorf("migrate check published projects: %w", err)
		}
		if publishedCount > 0 {
			if _, err := tx.Exec(
				"INSERT OR IGNORE INTO site_settings(key, value_json, updated_by, updated_at) VALUES ('showcase_mode', '\"open\"', 'system_migration', ?)",
				time.Now().UTC().Format(authTimeLayout),
			); err != nil {
				return fmt.Errorf("migrate seed showcase_mode: %w", err)
			}
		}
	}
	return nil
}

func tableColumns(tx *sql.Tx, table string) (map[string]bool, error) {
	rows, err := tx.Query("PRAGMA table_info(" + table + ")")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns := map[string]bool{}
	for rows.Next() {
		var id, notNull, pk int
		var name, kind string
		var defaultValue sql.NullString
		if err := rows.Scan(&id, &name, &kind, &notNull, &defaultValue, &pk); err != nil {
			return nil, err
		}
		columns[name] = true
	}
	return columns, rows.Err()
}
