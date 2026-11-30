package sqlitestore

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"time"

	"appkitchen/engine"
	"appkitchen/store/cas"
)

type VersionMeta struct {
	FileCount     int               `json:"file_count,omitempty"`
	CompileMS     *engine.CompileMS `json:"compile_ms,omitempty"`
	N             int               `json:"n"`
	ParentN       int               `json:"parent_n"`
	Route         string            `json:"route"`
	SourceMessage string            `json:"source_message"`
	Flagged       bool              `json:"flagged"`
	Unverified    bool              `json:"unverified"`
	Score         engine.Score      `json:"score"`
	ChecksPassed  int               `json:"checks_passed"`
	ChecksTotal   int               `json:"checks_total"`
	MS            int               `json:"ms"`
	HasScreenshot bool              `json:"has_screenshot"`
	CreatedAt     time.Time         `json:"created_at"`
}

const versionSelect = `
	SELECT n, code, spec_json, report_json, screenshot_png, score_json, flagged,
	       unverified, parent_n, route, source_message, created_at, files_json, compile_ms_json, seed_json
	FROM versions WHERE project_id = ?`

func scanVersion(row scanner) (engine.Version, error) {
	var v engine.Version
	var spec, report, score, files, compile, seed []byte
	var screenshot []byte
	var created int64
	err := row.Scan(&v.N, &v.Code, &spec, &report, &screenshot, &score, &v.Flagged,
		&v.Unverified, &v.ParentN, &v.Route, &v.SourceMessage, &created, &files, &compile, &seed)
	if err != nil {
		return v, found(err)
	}
	if err := json.Unmarshal(spec, &v.Spec); err != nil {
		return v, err
	}
	if err := json.Unmarshal(report, &v.Report); err != nil {
		return v, err
	}
	if err := json.Unmarshal(score, &v.Score); err != nil {
		return v, err
	}
	if len(files) > 0 {
		if err := json.Unmarshal(files, &v.Files); err != nil {
			return v, err
		}
	}
	if err := json.Unmarshal(compile, &v.CompileMS); err != nil {
		return v, err
	}
	v.Seed, err = decodeSeed(seed)
	if err != nil {
		return v, err
	}
	v.Report.Screenshot, v.CreatedAt = screenshot, timestamp(created)
	return v, nil
}

func latestVersion(q queryer, id string) (engine.Version, error) {
	return scanVersion(q.QueryRow(versionSelect+" ORDER BY n DESC LIMIT 1", id))
}

func getVersion(q queryer, id string, n int) (engine.Version, error) {
	return scanVersion(q.QueryRow(versionSelect+" AND n = ?", id, n))
}

func (s *Store) Version(id string, n int) (engine.Version, error) {
	return getVersion(s.db, id, n)
}

func (s *Store) VersionSeed(id string, n int) (map[string][]engine.Record, error) {
	return readVersionSeed(s.db, id, n)
}

func readVersionSeed(db queryer, id string, n int) (map[string][]engine.Record, error) {
	var raw []byte
	if err := db.QueryRow("SELECT seed_json FROM versions WHERE project_id = ? AND n = ?", id, n).Scan(&raw); err != nil {
		return nil, found(err)
	}
	return decodeSeed(raw)
}

func decodeSeed(raw []byte) (map[string][]engine.Record, error) {
	var seed map[string][]engine.Record
	if len(raw) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	err := dec.Decode(&seed)
	return seed, err
}

// LatestVersionN resolves the same latest version used by Publish.
func (s *Store) LatestVersionN(id string) (int, error) {
	var n int
	err := s.db.QueryRow("SELECT n FROM versions WHERE project_id = ? ORDER BY n DESC LIMIT 1", id).Scan(&n)
	return n, found(err)
}

func (s *Store) PublishCode(id string, n int) (string, error) {
	var html string
	err := s.db.QueryRow("SELECT publish_code FROM versions WHERE project_id = ? AND n = ?", id, n).Scan(&html)
	return html, found(err)
}

func (s *Store) SetPublishCode(id string, n int, html string) error {
	return changed(s.db.Exec("UPDATE versions SET publish_code = ? WHERE project_id = ? AND n = ?", html, id, n))
}

func (s *Store) Versions(id string) ([]VersionMeta, error) {
	rows, err := s.db.Query(`
		SELECT n, parent_n, route, source_message, flagged, unverified, score_json,
		       report_json, COALESCE(json_array_length(spec_json, '$.acceptance_checks'), 0),
		       COALESCE(length(screenshot_png) > 0, 0), created_at,
		       (SELECT count(*) FROM json_each(NULLIF(files_json, ''))), compile_ms_json
		FROM versions WHERE project_id = ? ORDER BY n DESC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	versions := []VersionMeta{}
	for rows.Next() {
		var v VersionMeta
		var score, report, compile []byte
		var created int64
		err := rows.Scan(&v.N, &v.ParentN, &v.Route, &v.SourceMessage, &v.Flagged, &v.Unverified,
			&score, &report, &v.ChecksTotal, &v.HasScreenshot, &created, &v.FileCount, &compile)
		if err != nil {
			return nil, err
		}
		var verification engine.Report
		if err := json.Unmarshal(report, &verification); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(score, &v.Score); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(compile, &v.CompileMS); err != nil {
			return nil, err
		}
		v.ChecksPassed, v.MS, v.CreatedAt = verification.PassedChecks(), verification.MS, timestamp(created)
		versions = append(versions, v)
	}
	return versions, rows.Err()
}

func (s *Store) SaveVersion(id string, v engine.Version) (int, error) {
	var n int
	err := s.transact(func(tx *sql.Tx) error {
		var err error
		n, err = s.appendVersion(tx, id, v)
		return err
	})
	return n, err
}

func (s *Store) appendVersion(tx *sql.Tx, id string, v engine.Version) (int, error) {
	n, err := nextVersionN(tx, id)
	if err != nil {
		return 0, err
	}
	v.N = n
	if err := s.insertVersion(tx, id, v); err != nil {
		return 0, err
	}
	if n == 1 && len(v.Seed) != 0 {
		if err := seedFirstVersion(tx, id, v.Seed); err != nil {
			return 0, err
		}
	}
	if v.ConsumePlanRunID != "" {
		err := changed(tx.Exec(`
			UPDATE projects SET pending_plan_json = 'null'
			WHERE id = ? AND json_extract(pending_plan_json, '$.run_id') = ?`, id, v.ConsumePlanRunID))
		if errors.Is(err, engine.ErrNotFound) {
			return 0, engine.ErrPlanStale
		}
		if err != nil {
			return 0, err
		}
	}
	return n, nil
}

func seedFirstVersion(tx *sql.Tx, id string, seed map[string][]engine.Record) error {
	if _, err := tx.Exec("SAVEPOINT demo_seed"); err != nil {
		return err
	}
	if _, err := seedNamespace(tx, "dev_"+id, seed); err != nil {
		slog.Warn("无法初始化演示数据，提交空演示数据版本", "project_id", id, "err", err)
		if _, err := tx.Exec("ROLLBACK TO demo_seed"); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE versions SET seed_json = 'null' WHERE project_id = ? AND n = 1", id); err != nil {
			return err
		}
	}
	_, err := tx.Exec("RELEASE demo_seed")
	return err
}

// VersionSource is the build input of one version, without reports or screenshots.
type VersionSource struct {
	N          int
	Code       string // Legacy HTML; empty for React versions saved with files.
	Files      map[string]string
	Theme      *engine.ThemeSpec
	SourceHash string
}

func (s *Store) VersionSource(id string, n int) (VersionSource, error) {
	return versionSource(s.db, id, n)
}

func versionSource(q queryer, id string, n int) (VersionSource, error) {
	src := VersionSource{N: n}
	var files, specRaw []byte
	err := q.QueryRow("SELECT code, files_json, source_hash, spec_json FROM versions WHERE project_id = ? AND n = ?", id, n).
		Scan(&src.Code, &files, &src.SourceHash, &specRaw)
	if err != nil {
		return src, found(err)
	}
	if len(files) > 0 {
		if err := json.Unmarshal(files, &src.Files); err != nil {
			return src, err
		}
	}
	if len(specRaw) > 0 {
		var specMeta struct {
			Theme *engine.ThemeSpec `json:"theme,omitempty"`
		}
		if err := json.Unmarshal(specRaw, &specMeta); err == nil {
			src.Theme = specMeta.Theme
		}
	}
	if src.SourceHash == "" {
		// Rows saved before source hashes were recorded.
		src.SourceHash = cas.SourceHash(src.Files, src.Code)
	}
	return src, nil
}

func nextVersionN(tx *sql.Tx, id string) (int, error) {
	var n int
	err := tx.QueryRow("SELECT COALESCE(MAX(n), 0) + 1 FROM versions WHERE project_id = ?", id).Scan(&n)
	return n, err
}

func (s *Store) insertVersion(tx *sql.Tx, id string, v engine.Version) error {
	var projectEngine string
	if err := tx.QueryRow("SELECT engine FROM projects WHERE id = ?", id).Scan(&projectEngine); err != nil {
		return found(err)
	}
	if projectEngine == engine.EngineReact && len(v.Files) > 0 {
		// files_json is the source of truth; the bundle is rebuilt on demand through the artifact cache.
		v.Code = ""
	}
	spec, err := json.Marshal(v.Spec)
	if err != nil {
		return err
	}
	report, err := json.Marshal(v.Report)
	if err != nil {
		return err
	}
	score, err := json.Marshal(v.Score)
	if err != nil {
		return err
	}
	var files []byte
	if v.Files != nil {
		files, err = json.Marshal(v.Files)
		if err != nil {
			return err
		}
	}
	compile, err := json.Marshal(v.CompileMS)
	if err != nil {
		return err
	}
	var seed []byte
	if len(v.Seed) != 0 {
		seed, err = json.Marshal(v.Seed)
		if err != nil {
			return err
		}
	}
	at := now()
	if v.CreatedAt.IsZero() {
		v.CreatedAt = timestamp(at)
	}
	if err := changed(tx.Exec("UPDATE projects SET updated_at = ? WHERE id = ?", at, id)); err != nil {
		return err
	}
	_, err = tx.Exec(`
		INSERT INTO versions(project_id, n, code, spec_json, report_json, screenshot_png,
			score_json, flagged, unverified, parent_n, route, source_message, created_at, files_json, compile_ms_json,
			source_hash, toolchain_id, seed_json)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, v.N, v.Code, string(spec), string(report), legacyScreenshot(v.Report), string(score),
		v.Flagged, v.Unverified, v.ParentN, v.Route, v.SourceMessage, v.CreatedAt.UnixNano(), string(files), string(compile),
		cas.SourceHash(v.Files, v.Code), s.toolchainID(), string(seed))
	if err != nil {
		return err
	}
	for viewport, png := range v.Report.Screenshots {
		if viewport == "" || len(png) == 0 {
			continue
		}
		if _, err := tx.Exec("INSERT INTO version_screenshots(project_id, version_n, viewport, png) VALUES (?, ?, ?, ?)",
			id, v.N, viewport, png); err != nil {
			return err
		}
	}
	return nil
}

// DesktopViewport is the screenshot viewport mirrored into versions.screenshot_png.
const DesktopViewport = "d1280"

// legacyScreenshot keeps versions.screenshot_png populated for older readers.
func legacyScreenshot(r engine.Report) []byte {
	if png := r.Screenshots[DesktopViewport]; len(png) > 0 {
		return png
	}
	return r.Screenshot
}

// VersionScreenshot returns one viewport's PNG. The desktop viewport falls back to
// versions.screenshot_png for versions saved before per-viewport screenshots.
func (s *Store) VersionScreenshot(id string, n int, viewport string) ([]byte, error) {
	var png []byte
	err := s.db.QueryRow("SELECT png FROM version_screenshots WHERE project_id = ? AND version_n = ? AND viewport = ?",
		id, n, viewport).Scan(&png)
	if err == nil || !errors.Is(err, sql.ErrNoRows) || viewport != DesktopViewport {
		return png, found(err)
	}
	err = s.db.QueryRow("SELECT screenshot_png FROM versions WHERE project_id = ? AND n = ?", id, n).Scan(&png)
	if err == nil && len(png) == 0 {
		err = engine.ErrNotFound
	}
	return png, found(err)
}

// VersionScreenshots lists the viewports VersionScreenshot can serve, desktop first.
func (s *Store) VersionScreenshots(id string, n int) ([]string, error) {
	rows, err := s.db.Query(`
		SELECT viewport FROM version_screenshots WHERE project_id = ? AND version_n = ?
		UNION
		SELECT ? FROM versions WHERE project_id = ? AND n = ? AND length(screenshot_png) > 0`,
		id, n, DesktopViewport, id, n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	viewports := []string{}
	for rows.Next() {
		var viewport string
		if err := rows.Scan(&viewport); err != nil {
			return nil, err
		}
		viewports = append(viewports, viewport)
	}
	sort.Slice(viewports, func(i, j int) bool {
		if (viewports[i] == DesktopViewport) != (viewports[j] == DesktopViewport) {
			return viewports[i] == DesktopViewport
		}
		return viewports[i] < viewports[j]
	})
	return viewports, rows.Err()
}

func (s *Store) RestoreVersion(id string, n int) (int, error) {
	var restored int
	err := s.transact(func(tx *sql.Tx) error {
		v, err := getVersion(tx, id, n)
		if err != nil {
			return err
		}
		restored, err = nextVersionN(tx, id)
		if err != nil {
			return err
		}
		v.N = restored
		v.ParentN, v.Route, v.SourceMessage, v.CreatedAt = n, "restore", fmt.Sprintf("回到 v%d", n), time.Time{}
		v.Spec.Changelog = append(v.Spec.Changelog,
			engine.Change{Version: restored, Route: "restore", Change: fmt.Sprintf("恢复自 v%d", n)})
		if err := s.insertVersion(tx, id, v); err != nil {
			return err
		}
		_, err = tx.Exec(`
			INSERT INTO version_screenshots(project_id, version_n, viewport, png)
			SELECT project_id, ?, viewport, png FROM version_screenshots WHERE project_id = ? AND version_n = ?`,
			restored, id, n)
		return err
	})
	return restored, err
}
