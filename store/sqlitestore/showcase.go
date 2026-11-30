package sqlitestore

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"appkitchen/engine"
)

const (
	ShowcaseModeOpen    = "open"
	ShowcaseModeCurated = "curated"

	ShowcaseStateFeatured = "featured"
	ShowcaseStateHidden   = "hidden"
	ShowcaseStateDefault  = "default"

	ShowcaseSystemUserID    = "usr_showcase_sys"
	ShowcaseSystemUserEmail = "showcase-system@appkitchen.local"
	ShowcaseSystemUserName  = "Official Showcase"

	MaxHomeExamples        = 8
	MaxHomeExampleIDRunes  = 64
	MaxHomeExampleTitle    = 20
	MaxHomeExampleSubtitle = 40
	MaxHomeExampleTag      = 16
	MaxHomeExamplePrompt   = 1000

	minShowcaseRank = -100_000
	maxShowcaseRank = 100_000
)

var (
	// ErrShowcaseVersionConflict is returned when an admin tries to feature a project whose
	// published_version_n changed since the admin last loaded the showcase list.
	ErrShowcaseVersionConflict = errors.New("项目已发布新版本，请刷新复核后再精选")
)

// ShowcaseRankUpdate specifies a single project's new display rank in an atomic reorder batch.
type ShowcaseRankUpdate struct {
	ProjectID string `json:"project_id"`
	Rank      int    `json:"rank"`
}

var validHomeExampleIcons = map[string]bool{
	"wallet": true,
	"timer":  true,
	"vote":   true,
	"kanban": true,
}

// AdminShowcaseItem describes one published or curated/hidden project for the Admin Showcase console.
type AdminShowcaseItem struct {
	ProjectID         string    `json:"project_id"`
	Slug              string    `json:"slug"`
	Name              string    `json:"name"`
	PublishedName     string    `json:"published_name"`
	Owner             string    `json:"owner"`
	OwnerEmail        string    `json:"owner_email"`
	Engine            string    `json:"engine"`
	PublishedVersionN int       `json:"published_version_n"`
	PublishedAt       time.Time `json:"published_at"`
	ShowcaseState     string    `json:"showcase_state"`
	Rank              int       `json:"rank"`
	PinnedVersionN    int       `json:"pinned_version_n"`
	NeedsReview       bool      `json:"needs_review"`
}

// HomeExample represents one prompt card displayed on the home page composer.
type HomeExample struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Tag      string `json:"tag"`
	Icon     string `json:"icon"`
	Prompt   string `json:"prompt"`
}

// ShowcaseBundle is the portable JSON format used by `appkitchen-server showcase export/import`.
type ShowcaseBundle struct {
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	PublishedName string `json:"published_name"`
	Engine        string `json:"engine"`
	SpecJSON      string `json:"spec_json"`
	Code          string `json:"code"`
	FilesJSON     string `json:"files_json"`
	SeedJSON      string `json:"seed_json"`
	ScreenshotB64 string `json:"screenshot_png_base64,omitempty"`
}

// ValidateHomeExamples normalizes and validates a list of HomeExample items.
func ValidateHomeExamples(items []HomeExample) ([]HomeExample, error) {
	if len(items) > MaxHomeExamples {
		return nil, fmt.Errorf("%w: home_examples 最多包含 %d 项", ErrInvalidAdminInput, MaxHomeExamples)
	}
	seenIDs := make(map[string]bool, len(items))
	out := make([]HomeExample, 0, len(items))
	for i, item := range items {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			return nil, fmt.Errorf("%w: 第 %d 项缺少 id", ErrInvalidAdminInput, i+1)
		}
		if utf8.RuneCountInString(id) > MaxHomeExampleIDRunes {
			return nil, fmt.Errorf("%w: 第 %d 项 id 不能超过 %d 个字符", ErrInvalidAdminInput, i+1, MaxHomeExampleIDRunes)
		}
		if seenIDs[id] {
			return nil, fmt.Errorf("%w: home_examples 存在重复 id %q", ErrInvalidAdminInput, id)
		}
		seenIDs[id] = true

		title := strings.TrimSpace(item.Title)
		if title == "" {
			return nil, fmt.Errorf("%w: 第 %d 项缺少 title", ErrInvalidAdminInput, i+1)
		}
		if utf8.RuneCountInString(title) > MaxHomeExampleTitle {
			return nil, fmt.Errorf("%w: 第 %d 项 title 不能超过 %d 个字符", ErrInvalidAdminInput, i+1, MaxHomeExampleTitle)
		}

		subtitle := strings.TrimSpace(item.Subtitle)
		if utf8.RuneCountInString(subtitle) > MaxHomeExampleSubtitle {
			return nil, fmt.Errorf("%w: 第 %d 项 subtitle 不能超过 %d 个字符", ErrInvalidAdminInput, i+1, MaxHomeExampleSubtitle)
		}

		tag := strings.TrimSpace(item.Tag)
		if utf8.RuneCountInString(tag) > MaxHomeExampleTag {
			return nil, fmt.Errorf("%w: 第 %d 项 tag 不能超过 %d 个字符", ErrInvalidAdminInput, i+1, MaxHomeExampleTag)
		}

		prompt := strings.TrimSpace(item.Prompt)
		if prompt == "" {
			return nil, fmt.Errorf("%w: 第 %d 项缺少 prompt", ErrInvalidAdminInput, i+1)
		}
		if utf8.RuneCountInString(prompt) > MaxHomeExamplePrompt {
			return nil, fmt.Errorf("%w: 第 %d 项 prompt 不能超过 %d 个字符", ErrInvalidAdminInput, i+1, MaxHomeExamplePrompt)
		}

		icon := strings.TrimSpace(item.Icon)
		if !validHomeExampleIcons[icon] {
			return nil, fmt.Errorf("%w: 第 %d 项 icon 必须为 wallet、timer、vote 或 kanban", ErrInvalidAdminInput, i+1)
		}

		out = append(out, HomeExample{
			ID:       id,
			Title:    title,
			Subtitle: subtitle,
			Tag:      tag,
			Icon:     icon,
			Prompt:   prompt,
		})
	}
	return out, nil
}

func readShowcaseModeTx(q queryer) (string, error) {
	var raw string
	err := q.QueryRow("SELECT value_json FROM site_settings WHERE key = 'showcase_mode'").Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return ShowcaseModeOpen, nil
	}
	if err != nil {
		return "", err
	}
	var mode string
	if err := json.Unmarshal([]byte(raw), &mode); err == nil {
		if strings.ToLower(strings.TrimSpace(mode)) == ShowcaseModeCurated {
			return ShowcaseModeCurated, nil
		}
	}
	return ShowcaseModeOpen, nil
}

// GetShowcaseMode returns the active showcase governance mode ("open" or "curated").
// When unset in site_settings, it defaults to "open".
func (s *Store) GetShowcaseMode() (string, error) {
	return readShowcaseModeTx(s.db)
}

// EnsureDefaultShowcaseMode initializes showcase_mode in site_settings when absent or when
// only seeded by automatic migration (updated_by='system_migration'), never overwriting an
// admin's explicit runtime choice.
func (s *Store) EnsureDefaultShowcaseMode(mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != ShowcaseModeOpen && mode != ShowcaseModeCurated {
		return fmt.Errorf("%w: showcase_mode 必须为 curated 或 open", ErrInvalidAdminInput)
	}
	encoded, err := json.Marshal(mode)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO site_settings(key, value_json, updated_by, updated_at)
		VALUES ('showcase_mode', ?, 'system_env', ?)
		ON CONFLICT(key) DO UPDATE SET
			value_json = excluded.value_json,
			updated_by = excluded.updated_by,
			updated_at = excluded.updated_at
		WHERE site_settings.updated_by = 'system_migration'`,
		string(encoded), time.Now().UTC().Format(authTimeLayout),
	)
	return err
}

// ListPublishedProjects returns public gallery projects filtered and ordered according to
// showcase_mode and showcase_entries.
func (s *Store) ListPublishedProjects() ([]ProjectSummary, error) {
	projects := []ProjectSummary{}
	err := s.transact(func(tx *sql.Tx) error {
		mode, err := readShowcaseModeTx(tx)
		if err != nil {
			return err
		}
		var query string
		if mode == ShowcaseModeCurated {
			query = publishedProjectSelect + `
				INNER JOIN showcase_entries se ON se.project_id = p.id
				WHERE p.published_version_n > 0
				  AND COALESCE(p.publish_slug, '') != ''
				  AND se.state = 'featured'
				  AND se.pinned_version_n = p.published_version_n
				ORDER BY se.rank ASC,
				         CASE WHEN p.published_at > 0 THEN p.published_at ELSE COALESCE(v.created_at, p.created_at) END DESC,
				         p.id DESC`
		} else {
			query = publishedProjectSelect + `
				LEFT JOIN showcase_entries se ON se.project_id = p.id
				WHERE p.published_version_n > 0
				  AND COALESCE(p.publish_slug, '') != ''
				  AND COALESCE(se.state, '') != 'hidden'
				ORDER BY CASE WHEN se.state = 'featured' AND se.pinned_version_n = p.published_version_n THEN 0 ELSE 1 END ASC,
				         CASE WHEN se.state = 'featured' AND se.pinned_version_n = p.published_version_n THEN se.rank ELSE 0 END ASC,
				         CASE WHEN p.published_at > 0 THEN p.published_at ELSE COALESCE(v.created_at, p.created_at) END DESC,
				         p.id DESC`
		}
		rows, err := tx.Query(query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p, err := scanProject(rows)
			if err != nil {
				return err
			}
			projects = append(projects, p.ProjectSummary)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return projects, nil
}

// AdminSetShowcaseMode atomically updates site_settings.showcase_mode and writes an audit log.
func (s *Store) AdminSetShowcaseMode(actor AdminActor, mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != ShowcaseModeCurated && mode != ShowcaseModeOpen {
		return fmt.Errorf("%w: showcase_mode 必须为 curated 或 open", ErrInvalidAdminInput)
	}
	encoded, err := json.Marshal(mode)
	if err != nil {
		return err
	}
	return s.transact(func(tx *sql.Tx) error {
		if actor.SessionToken != "" {
			if err := verifyAdminSessionTx(tx, actor.SessionToken, actor.UserID); err != nil {
				return err
			}
		}
		prevMode, err := readShowcaseModeTx(tx)
		if err != nil {
			return err
		}
		ts := time.Now().UTC().Format(authTimeLayout)
		if _, err := tx.Exec(`
			INSERT INTO site_settings(key, value_json, updated_by, updated_at)
			VALUES ('showcase_mode', ?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET
				value_json = excluded.value_json,
				updated_by = excluded.updated_by,
				updated_at = excluded.updated_at`,
			string(encoded), actor.UserID, ts,
		); err != nil {
			return err
		}
		return insertAdminAuditTx(tx, actor.UserID, "showcase.mode.update", "showcase_mode", map[string]any{
			"from": prevMode,
			"to":   mode,
		}, actor.IPHash, ts)
	})
}

// AdminListShowcase returns all published projects plus any projects with showcase_entries rows,
// joined with showcase metadata and owner email.
func (s *Store) AdminListShowcase() ([]AdminShowcaseItem, error) {
	items := []AdminShowcaseItem{}
	rows, err := s.db.Query(`
		SELECT
			p.id,
			COALESCE(p.publish_slug, ''),
			p.name,
			CASE WHEN p.published_name != '' THEN p.published_name ELSE p.name END,
			p.owner,
			COALESCE(u.email, ''),
			p.engine,
			p.published_version_n,
			CASE WHEN p.published_at > 0 THEN p.published_at ELSE COALESCE(v.created_at, p.updated_at) END,
			COALESCE(se.state, 'default'),
			COALESCE(se.rank, 0),
			COALESCE(se.pinned_version_n, 0)
		FROM projects p
		LEFT JOIN showcase_entries se ON se.project_id = p.id
		LEFT JOIN users u ON u.id = p.owner
		LEFT JOIN versions v ON v.project_id = p.id AND v.n = p.published_version_n
		WHERE p.published_version_n > 0 OR se.project_id IS NOT NULL
		ORDER BY
			CASE COALESCE(se.state, 'default')
				WHEN 'featured' THEN 0
				WHEN 'default' THEN 1
				ELSE 2
			END ASC,
			COALESCE(se.rank, 0) ASC,
			CASE WHEN p.published_at > 0 THEN p.published_at ELSE COALESCE(v.created_at, p.updated_at) END DESC,
			p.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var item AdminShowcaseItem
		var pubAt int64
		if err := rows.Scan(
			&item.ProjectID,
			&item.Slug,
			&item.Name,
			&item.PublishedName,
			&item.Owner,
			&item.OwnerEmail,
			&item.Engine,
			&item.PublishedVersionN,
			&pubAt,
			&item.ShowcaseState,
			&item.Rank,
			&item.PinnedVersionN,
		); err != nil {
			return nil, err
		}
		item.PublishedAt = timestamp(pubAt)
		item.NeedsReview = item.ShowcaseState == ShowcaseStateFeatured && item.PinnedVersionN != item.PublishedVersionN
		items = append(items, item)
	}
	return items, rows.Err()
}

// AdminUpsertShowcaseEntry pins a project as "featured" (at its current published_version_n) or "hidden".
func (s *Store) AdminUpsertShowcaseEntry(actor AdminActor, projectID, state string, rank int) error {
	return s.AdminUpsertShowcaseEntryWithVersion(actor, projectID, state, rank, nil)
}

// AdminUpsertShowcaseEntryWithVersion pins a project as "featured" or "hidden". When state is
// "featured" and expectedVersion is non-nil, it verifies the project's current published_version_n
// matches *expectedVersion inside the immediate transaction, returning ErrShowcaseVersionConflict
// if the author republished a newer version in the meantime.
func (s *Store) AdminUpsertShowcaseEntryWithVersion(actor AdminActor, projectID, state string, rank int, expectedVersion *int) error {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return fmt.Errorf("%w: 缺少项目 ID", ErrInvalidAdminInput)
	}
	state = strings.ToLower(strings.TrimSpace(state))
	if state != ShowcaseStateFeatured && state != ShowcaseStateHidden {
		return fmt.Errorf("%w: state 必须为 featured 或 hidden", ErrInvalidAdminInput)
	}
	if rank < minShowcaseRank || rank > maxShowcaseRank {
		return fmt.Errorf("%w: rank 超出允许范围", ErrInvalidAdminInput)
	}
	if expectedVersion != nil && *expectedVersion <= 0 {
		return fmt.Errorf("%w: expected_version 必须为正整数", ErrInvalidAdminInput)
	}

	return s.transact(func(tx *sql.Tx) error {
		if actor.SessionToken != "" {
			if err := verifyAdminSessionTx(tx, actor.SessionToken, actor.UserID); err != nil {
				return err
			}
		}
		var pubVer int
		var slug string
		if err := tx.QueryRow("SELECT published_version_n, COALESCE(publish_slug, '') FROM projects WHERE id = ?", projectID).
			Scan(&pubVer, &slug); err != nil {
			return found(err)
		}
		if state == ShowcaseStateFeatured {
			if pubVer <= 0 || slug == "" {
				return fmt.Errorf("%w: 仅已发布的应用可设为精选展示", ErrInvalidAdminInput)
			}
			if expectedVersion != nil && *expectedVersion != pubVer {
				return ErrShowcaseVersionConflict
			}
		}
		pinnedVer := pubVer
		ts := time.Now().UTC().Format(authTimeLayout)
		if _, err := tx.Exec(`
			INSERT INTO showcase_entries(project_id, state, rank, pinned_version_n, updated_by, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(project_id) DO UPDATE SET
				state = excluded.state,
				rank = excluded.rank,
				pinned_version_n = excluded.pinned_version_n,
				updated_by = excluded.updated_by,
				updated_at = excluded.updated_at`,
			projectID, state, rank, pinnedVer, actor.UserID, ts,
		); err != nil {
			return err
		}
		return insertAdminAuditTx(tx, actor.UserID, "showcase.update", projectID, map[string]any{
			"state":            state,
			"rank":             rank,
			"pinned_version_n": pinnedVer,
			"slug":             slug,
		}, actor.IPHash, ts)
	})
}

// AdminReorderShowcase atomically updates rank on existing featured showcase_entries rows inside
// one immediate transaction without ever modifying pinned_version_n.
func (s *Store) AdminReorderShowcase(actor AdminActor, items []ShowcaseRankUpdate) error {
	if len(items) == 0 {
		return fmt.Errorf("%w: items 不能为空", ErrInvalidAdminInput)
	}
	if len(items) > 500 {
		return fmt.Errorf("%w: 单次排序最多支持 500 项", ErrInvalidAdminInput)
	}
	seen := make(map[string]bool, len(items))
	normalized := make([]ShowcaseRankUpdate, 0, len(items))
	for i, item := range items {
		pid := strings.TrimSpace(item.ProjectID)
		if pid == "" {
			return fmt.Errorf("%w: 第 %d 项缺少 project_id", ErrInvalidAdminInput, i+1)
		}
		if seen[pid] {
			return fmt.Errorf("%w: 存在重复的 project_id %q", ErrInvalidAdminInput, pid)
		}
		seen[pid] = true
		if item.Rank < minShowcaseRank || item.Rank > maxShowcaseRank {
			return fmt.Errorf("%w: 第 %d 项 rank 超出允许范围", ErrInvalidAdminInput, i+1)
		}
		normalized = append(normalized, ShowcaseRankUpdate{ProjectID: pid, Rank: item.Rank})
	}

	return s.transact(func(tx *sql.Tx) error {
		if actor.SessionToken != "" {
			if err := verifyAdminSessionTx(tx, actor.SessionToken, actor.UserID); err != nil {
				return err
			}
		}
		ts := time.Now().UTC().Format(authTimeLayout)
		for _, item := range normalized {
			res, err := tx.Exec(`
				UPDATE showcase_entries
				SET rank = ?, updated_by = ?, updated_at = ?
				WHERE project_id = ? AND state = 'featured'`,
				item.Rank, actor.UserID, ts, item.ProjectID,
			)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n == 0 {
				var exists string
				if qErr := tx.QueryRow("SELECT id FROM projects WHERE id = ?", item.ProjectID).Scan(&exists); errors.Is(qErr, sql.ErrNoRows) {
					return engine.ErrNotFound
				} else if qErr != nil {
					return qErr
				}
				return fmt.Errorf("%w: 项目 %s 当前不是精选状态，无法排序", ErrInvalidAdminInput, item.ProjectID)
			}
		}
		return insertAdminAuditTx(tx, actor.UserID, "showcase.reorder", "showcase_entries", map[string]any{
			"items": normalized,
		}, actor.IPHash, ts)
	})
}

// AdminDeleteShowcaseEntry resets a project's showcase_entries override back to default.
func (s *Store) AdminDeleteShowcaseEntry(actor AdminActor, projectID string) error {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return fmt.Errorf("%w: 缺少项目 ID", ErrInvalidAdminInput)
	}
	return s.transact(func(tx *sql.Tx) error {
		if actor.SessionToken != "" {
			if err := verifyAdminSessionTx(tx, actor.SessionToken, actor.UserID); err != nil {
				return err
			}
		}
		var existing string
		if err := tx.QueryRow("SELECT id FROM projects WHERE id = ?", projectID).Scan(&existing); err != nil {
			return found(err)
		}
		res, err := tx.Exec("DELETE FROM showcase_entries WHERE project_id = ?", projectID)
		if err != nil {
			return err
		}
		deleted, _ := res.RowsAffected()
		ts := time.Now().UTC().Format(authTimeLayout)
		return insertAdminAuditTx(tx, actor.UserID, "showcase.reset_entry", projectID, map[string]any{
			"deleted": deleted > 0,
		}, actor.IPHash, ts)
	})
}

// AdminTakedownProject atomically unpublishes a project, preserves its reserved_slugs tombstone,
// wipes live_* app_records, marks it hidden in showcase_entries (so republishing will not
// auto-appear even in open mode), and records a showcase.takedown audit entry.
func (s *Store) AdminTakedownProject(actor AdminActor, projectID string) error {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return fmt.Errorf("%w: 缺少项目 ID", ErrInvalidAdminInput)
	}
	return s.transact(func(tx *sql.Tx) error {
		if actor.SessionToken != "" {
			if err := verifyAdminSessionTx(tx, actor.SessionToken, actor.UserID); err != nil {
				return err
			}
		}
		var currentSlug string
		var prevVer int
		if err := tx.QueryRow("SELECT COALESCE(publish_slug, ''), published_version_n FROM projects WHERE id = ?", projectID).
			Scan(&currentSlug, &prevVer); err != nil {
			return found(err)
		}

		slugs := map[string]bool{}
		if currentSlug != "" {
			slugs[currentSlug] = true
			if _, err := tx.Exec(
				"INSERT OR IGNORE INTO reserved_slugs(slug, project_id, created_at) VALUES (?, ?, ?)",
				currentSlug, projectID, time.Now().UTC().Format(time.RFC3339Nano),
			); err != nil {
				return err
			}
		}
		rows, err := tx.Query("SELECT slug FROM reserved_slugs WHERE project_id = ?", projectID)
		if err != nil {
			return err
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				rows.Close()
				return err
			}
			if s != "" {
				slugs[s] = true
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}

		var clearedRecords int64
		for slug := range slugs {
			res, err := tx.Exec("DELETE FROM app_records WHERE app_id = ?", "live_"+slug)
			if err != nil {
				return err
			}
			if n, err := res.RowsAffected(); err == nil {
				clearedRecords += n
			}
		}

		if err := changed(tx.Exec(`
			UPDATE projects
			SET published_version_n = 0, published_hash = '',
			    publication_revision = publication_revision + 1, updated_at = ?
			WHERE id = ?`, now(), projectID)); err != nil {
			return err
		}

		ts := time.Now().UTC().Format(authTimeLayout)
		if _, err := tx.Exec(`
			INSERT INTO showcase_entries(project_id, state, rank, pinned_version_n, updated_by, updated_at)
			VALUES (?, 'hidden', 0, 0, ?, ?)
			ON CONFLICT(project_id) DO UPDATE SET
				state = 'hidden',
				pinned_version_n = 0,
				updated_by = excluded.updated_by,
				updated_at = excluded.updated_at`,
			projectID, actor.UserID, ts,
		); err != nil {
			return err
		}

		return insertAdminAuditTx(tx, actor.UserID, "showcase.takedown", projectID, map[string]any{
			"slug":               currentSlug,
			"previous_version_n": prevVer,
			"cleared_records":    clearedRecords,
		}, actor.IPHash, ts)
	})
}

// AdminResetShowcaseData wipes live_<slug> app_records for a published project, restores the
// published version's seed_json records cleanly, and writes a showcase.reset_data audit entry.
func (s *Store) AdminResetShowcaseData(actor AdminActor, projectID string) error {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return fmt.Errorf("%w: 缺少项目 ID", ErrInvalidAdminInput)
	}
	return s.transact(func(tx *sql.Tx) error {
		if actor.SessionToken != "" {
			if err := verifyAdminSessionTx(tx, actor.SessionToken, actor.UserID); err != nil {
				return err
			}
		}
		var slug string
		var pubVer int
		if err := tx.QueryRow("SELECT COALESCE(publish_slug, ''), published_version_n FROM projects WHERE id = ?", projectID).
			Scan(&slug, &pubVer); err != nil {
			return found(err)
		}
		if pubVer <= 0 || slug == "" {
			return fmt.Errorf("%w: 该项目尚未发布，无法重置演示数据", ErrInvalidAdminInput)
		}
		seed, err := readVersionSeed(tx, projectID, pubVer)
		if err != nil {
			return err
		}
		res, err := tx.Exec("DELETE FROM app_records WHERE app_id = ?", "live_"+slug)
		if err != nil {
			return err
		}
		deleted, _ := res.RowsAffected()
		seeded, err := seedNamespace(tx, "live_"+slug, seed)
		if err != nil {
			return err
		}
		ts := time.Now().UTC().Format(authTimeLayout)
		return insertAdminAuditTx(tx, actor.UserID, "showcase.reset_data", projectID, map[string]any{
			"slug":            slug,
			"version_n":       pubVer,
			"deleted_records": deleted,
			"seeded_records":  seeded,
		}, actor.IPHash, ts)
	})
}

// AdminSetHomeExamples validates and stores custom home_examples in site_settings (or clears the row
// when rawJSON is empty, "null", or an empty array), writing a showcase.examples.update audit entry.
func (s *Store) AdminSetHomeExamples(actor AdminActor, rawJSON string) error {
	trimmed := strings.TrimSpace(rawJSON)
	clear := trimmed == "" || trimmed == "null"
	var canonical []byte
	var count int
	if !clear {
		var items []HomeExample
		if err := json.Unmarshal([]byte(trimmed), &items); err != nil {
			return fmt.Errorf("%w: home_examples 必须为合法的示例数组或 null", ErrInvalidAdminInput)
		}
		if len(items) == 0 {
			clear = true
		} else {
			validated, err := ValidateHomeExamples(items)
			if err != nil {
				return err
			}
			encoded, err := json.Marshal(validated)
			if err != nil {
				return err
			}
			canonical = encoded
			count = len(validated)
		}
	}

	return s.transact(func(tx *sql.Tx) error {
		if actor.SessionToken != "" {
			if err := verifyAdminSessionTx(tx, actor.SessionToken, actor.UserID); err != nil {
				return err
			}
		}
		ts := time.Now().UTC().Format(authTimeLayout)
		if clear {
			if _, err := tx.Exec("DELETE FROM site_settings WHERE key = 'home_examples'"); err != nil {
				return err
			}
			return insertAdminAuditTx(tx, actor.UserID, "showcase.examples.update", "home_examples", map[string]any{
				"cleared": true,
				"count":   0,
			}, actor.IPHash, ts)
		}
		if _, err := tx.Exec(`
			INSERT INTO site_settings(key, value_json, updated_by, updated_at)
			VALUES ('home_examples', ?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET
				value_json = excluded.value_json,
				updated_by = excluded.updated_by,
				updated_at = excluded.updated_at`,
			string(canonical), actor.UserID, ts,
		); err != nil {
			return err
		}
		return insertAdminAuditTx(tx, actor.UserID, "showcase.examples.update", "home_examples", map[string]any{
			"cleared": false,
			"count":   count,
		}, actor.IPHash, ts)
	})
}

// ExportShowcaseBundle extracts the currently published version of a project by slug into a portable ShowcaseBundle.
func (s *Store) ExportShowcaseBundle(slug string) (ShowcaseBundle, error) {
	slug = strings.TrimSpace(slug)
	if slug == "" {
		return ShowcaseBundle{}, ErrSlugInvalid
	}
	var bundle ShowcaseBundle
	err := s.transact(func(tx *sql.Tx) error {
		var projectID string
		var pubVer int
		if err := tx.QueryRow(`
			SELECT id, publish_slug, name, published_name, engine, published_version_n
			FROM projects
			WHERE publish_slug = ? AND published_version_n > 0`, slug).
			Scan(&projectID, &bundle.Slug, &bundle.Name, &bundle.PublishedName, &bundle.Engine, &pubVer); err != nil {
			return found(err)
		}
		if bundle.PublishedName == "" {
			bundle.PublishedName = bundle.Name
		}
		var screenshot []byte
		if err := tx.QueryRow(`
			SELECT code, files_json, spec_json, seed_json, screenshot_png
			FROM versions
			WHERE project_id = ? AND n = ?`, projectID, pubVer).
			Scan(&bundle.Code, &bundle.FilesJSON, &bundle.SpecJSON, &bundle.SeedJSON, &screenshot); err != nil {
			return found(err)
		}
		var desktopPNG []byte
		if err := tx.QueryRow(
			"SELECT png FROM version_screenshots WHERE project_id = ? AND version_n = ? AND viewport = ?",
			projectID, pubVer, DesktopViewport,
		).Scan(&desktopPNG); err == nil && len(desktopPNG) > 0 {
			screenshot = desktopPNG
		}
		if len(screenshot) > 0 {
			bundle.ScreenshotB64 = base64.StdEncoding.EncodeToString(screenshot)
		}
		return nil
	})
	return bundle, err
}

func ensureShowcaseSystemUserTx(tx *sql.Tx) error {
	ts := time.Now().UTC().Format(authTimeLayout)
	if _, err := tx.Exec(`
		INSERT OR IGNORE INTO users(id, email, name, password_hash, role, status, created_at, updated_at)
		VALUES (?, ?, ?, 'disabled', 'user', 'disabled', ?, ?)`,
		ShowcaseSystemUserID, ShowcaseSystemUserEmail, ShowcaseSystemUserName, ts, ts,
	); err != nil {
		return err
	}
	var id, role, status string
	err := tx.QueryRow("SELECT id, role, status FROM users WHERE id = ?", ShowcaseSystemUserID).Scan(&id, &role, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("无法创建系统账号 %s（邮箱 %s 可能已被其他账号占用）", ShowcaseSystemUserID, ShowcaseSystemUserEmail)
	}
	if err != nil {
		return err
	}
	if role != "user" || status != "disabled" {
		return fmt.Errorf("系统账号 %s 状态异常: role=%q status=%q（预期 role=\"user\" status=\"disabled\"）", id, role, status)
	}
	return nil
}

// ImportShowcaseBundle idempotently imports a ShowcaseBundle into the store under the disabled
// system user usr_showcase_sys, publishes the imported version, resets live_<slug> to seed_json,
// and upserts showcase_entries as featured at the given rank.
func (s *Store) ImportShowcaseBundle(bundle ShowcaseBundle, rank int) (projectID string, versionN int, seeded int, err error) {
	bundle.Slug = strings.TrimSpace(bundle.Slug)
	if err := ValidateSlug(bundle.Slug); err != nil {
		return "", 0, 0, err
	}
	bundle.Name = strings.TrimSpace(bundle.Name)
	bundle.PublishedName = strings.TrimSpace(bundle.PublishedName)
	if bundle.Name == "" {
		bundle.Name = bundle.PublishedName
	}
	if bundle.Name == "" {
		bundle.Name = bundle.Slug
	}
	if bundle.PublishedName == "" {
		bundle.PublishedName = bundle.Name
	}

	var files map[string]string
	if trimmedFiles := strings.TrimSpace(bundle.FilesJSON); trimmedFiles != "" && trimmedFiles != "null" {
		if err := json.Unmarshal([]byte(trimmedFiles), &files); err != nil {
			return "", 0, 0, fmt.Errorf("解析 files_json 失败: %w", err)
		}
	}
	eng := strings.TrimSpace(bundle.Engine)
	if eng == "" {
		if len(files) > 0 && strings.TrimSpace(bundle.Code) == "" {
			eng = engine.EngineReact
		} else {
			eng = engine.EngineVanilla
		}
	}
	if !engine.ValidEngine(eng) {
		return "", 0, 0, engine.ErrInvalidEngine
	}

	var spec engine.Spec
	if trimmedSpec := strings.TrimSpace(bundle.SpecJSON); trimmedSpec != "" && trimmedSpec != "null" {
		if err := json.Unmarshal([]byte(trimmedSpec), &spec); err != nil {
			return "", 0, 0, fmt.Errorf("解析 spec_json 失败: %w", err)
		}
	}

	var seed map[string][]engine.Record
	if trimmedSeed := strings.TrimSpace(bundle.SeedJSON); trimmedSeed != "" && trimmedSeed != "null" {
		seed, err = decodeSeed([]byte(trimmedSeed))
		if err != nil {
			return "", 0, 0, fmt.Errorf("解析 seed_json 失败: %w", err)
		}
	}

	var screenshot []byte
	if b64 := strings.TrimSpace(bundle.ScreenshotB64); b64 != "" {
		screenshot, err = base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return "", 0, 0, fmt.Errorf("解析 screenshot_png_base64 失败: %w", err)
		}
	}

	err = s.transact(func(tx *sql.Tx) error {
		if err := ensureShowcaseSystemUserTx(tx); err != nil {
			return err
		}
		var existingID, existingOwner string
		qErr := tx.QueryRow("SELECT id, owner FROM projects WHERE publish_slug = ?", bundle.Slug).Scan(&existingID, &existingOwner)
		switch {
		case qErr == nil:
			if existingOwner != ShowcaseSystemUserID {
				return fmt.Errorf("%w: slug %q 已被非系统用户项目占用，拒绝覆盖", ErrSlugTaken, bundle.Slug)
			}
			projectID = existingID
			if _, err := tx.Exec(
				"UPDATE projects SET name = ?, engine = ?, updated_at = ? WHERE id = ?",
				bundle.Name, eng, now(), projectID,
			); err != nil {
				return err
			}
		case errors.Is(qErr, sql.ErrNoRows):
			var reservedOwner string
			rErr := tx.QueryRow("SELECT project_id FROM reserved_slugs WHERE slug = ?", bundle.Slug).Scan(&reservedOwner)
			if rErr == nil {
				var ownerExists int
				if err := tx.QueryRow("SELECT COUNT(*) FROM projects WHERE id = ?", reservedOwner).Scan(&ownerExists); err != nil {
					return err
				}
				if ownerExists > 0 {
					return ErrSlugTaken
				}
				if _, err := tx.Exec("DELETE FROM reserved_slugs WHERE slug = ?", bundle.Slug); err != nil {
					return err
				}
			} else if !errors.Is(rErr, sql.ErrNoRows) {
				return rErr
			}
			var createErr error
			projectID, createErr = createProject(tx, ShowcaseSystemUserID, bundle.Name, eng)
			if createErr != nil {
				return createErr
			}
		default:
			return qErr
		}

		if _, err := tx.Exec(
			"INSERT OR IGNORE INTO reserved_slugs(slug, project_id, created_at) VALUES (?, ?, ?)",
			bundle.Slug, projectID, time.Now().UTC().Format(time.RFC3339Nano),
		); err != nil {
			return err
		}

		var nextN int
		nextN, err = nextVersionN(tx, projectID)
		if err != nil {
			return err
		}
		versionN = nextN

		v := engine.Version{
			N:             versionN,
			Code:          bundle.Code,
			Files:         files,
			Spec:          spec,
			Seed:          seed,
			Route:         "import",
			SourceMessage: "showcase import",
		}
		if len(screenshot) > 0 {
			v.Report.Screenshot = screenshot
			v.Report.Screenshots = map[string][]byte{DesktopViewport: screenshot}
		}
		if err := s.insertVersion(tx, projectID, v); err != nil {
			return err
		}

		tsNano := now()
		if err := changed(tx.Exec(`
			UPDATE projects
			SET publish_slug = ?,
			    published_version_n = ?,
			    published_hash = '',
			    published_name = ?,
			    published_at = ?,
			    publication_revision = publication_revision + 1,
			    updated_at = ?
			WHERE id = ?`,
			bundle.Slug, versionN, bundle.PublishedName, tsNano, tsNano, projectID,
		)); err != nil {
			return err
		}

		if _, err := tx.Exec("DELETE FROM app_records WHERE app_id = ?", "live_"+bundle.Slug); err != nil {
			return err
		}
		seeded, err = seedNamespace(tx, "live_"+bundle.Slug, seed)
		if err != nil {
			return err
		}

		tsStr := time.Now().UTC().Format(authTimeLayout)
		if _, err := tx.Exec(`
			INSERT INTO showcase_entries(project_id, state, rank, pinned_version_n, updated_by, updated_at)
			VALUES (?, 'featured', ?, ?, ?, ?)
			ON CONFLICT(project_id) DO UPDATE SET
				state = 'featured',
				rank = excluded.rank,
				pinned_version_n = excluded.pinned_version_n,
				updated_by = excluded.updated_by,
				updated_at = excluded.updated_at`,
			projectID, rank, versionN, ShowcaseSystemUserID, tsStr,
		); err != nil {
			return err
		}
		return nil
	})
	return projectID, versionN, seeded, err
}
