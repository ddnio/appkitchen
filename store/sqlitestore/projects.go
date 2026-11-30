package sqlitestore

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"appkitchen/engine"
	"appkitchen/store/cas"
)

var (
	ErrProjectPrivate = errors.New("没有该项目的访问权限")
	ErrSlugInvalid    = errors.New("自定义链接只允许 3-32 位小写字母、数字和单个连字符，且不能使用保留词")
	ErrSlugTaken      = errors.New("该发布链接已被其他应用占用")
)

var (
	slugPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,30}[a-z0-9]$`)
	reservedSlugs = map[string]bool{
		"api": true, "app": true, "apps": true, "admin": true, "www": true,
		"static": true, "assets": true, "health": true, "login": true, "auth": true,
		"new": true, "p": true, "harness": true, "atoms": true, "docs": true, "help": true,
	}
	// Ordered longest-first so multi-character terms match before shorter substrings.
	zhSlugKeywords = []struct {
		zh, en string
	}{
		{"仪表盘", "dash"},
		{"咖啡", "coffee"},
		{"奶茶", "boba"},
		{"收银", "pos"},
		{"库存", "stock"},
		{"记账", "ledger"},
		{"番茄", "pomodoro"},
		{"习惯", "habit"},
		{"打卡", "habit"},
		{"投票", "poll"},
		{"看板", "kanban"},
		{"报名", "rsvp"},
		{"作品", "portfolio"},
		{"单词", "flashcards"},
		{"客户", "crm"},
		{"销售", "crm"},
		{"健身", "gym"},
		{"私教", "gym"},
		{"排课", "gym"},
		{"任务", "tasks"},
		{"笔记", "notes"},
		{"日记", "journal"},
		{"表单", "form"},
	}
)

// ValidateSlug checks that a custom publication slug is 3..32 lowercase ASCII
// alphanumeric characters with single hyphens and not a reserved route name.
func ValidateSlug(slug string) error {
	if !slugPattern.MatchString(slug) || strings.Contains(slug, "--") || reservedSlugs[slug] {
		return ErrSlugInvalid
	}
	return nil
}

func slugPrefix(projectName string) string {
	const maxPrefixLen = 24
	var tokens []string
	seen := make(map[string]bool)
	addToken := func(tok string) {
		if tok == "" || seen[tok] {
			return
		}
		seen[tok] = true
		tokens = append(tokens, tok)
	}
	for i := 0; i < len(projectName); {
		b := projectName[i]
		if (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') {
			j := i + 1
			for j < len(projectName) {
				c := projectName[j]
				if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
					j++
				} else {
					break
				}
			}
			addToken(strings.ToLower(projectName[i:j]))
			i = j
			continue
		}
		matched := false
		for _, kw := range zhSlugKeywords {
			if strings.HasPrefix(projectName[i:], kw.zh) {
				addToken(kw.en)
				i += len(kw.zh)
				matched = true
				break
			}
		}
		if !matched {
			_, size := utf8.DecodeRuneInString(projectName[i:])
			if size <= 0 {
				size = 1
			}
			i += size
		}
	}
	if len(tokens) == 0 {
		return "app"
	}
	var prefix strings.Builder
	for _, tok := range tokens {
		if prefix.Len() == 0 {
			if len(tok) > maxPrefixLen {
				prefix.WriteString(tok[:maxPrefixLen])
				break
			}
			prefix.WriteString(tok)
			continue
		}
		if prefix.Len()+1+len(tok) > maxPrefixLen {
			break
		}
		prefix.WriteByte('-')
		prefix.WriteString(tok)
	}
	out := strings.Trim(prefix.String(), "-")
	if out == "" {
		return "app"
	}
	return out
}

func slugAvailableForGeneration(tx *sql.Tx, candidate string) (bool, error) {
	var existing string
	err := tx.QueryRow("SELECT id FROM projects WHERE publish_slug = ?", candidate).Scan(&existing)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	err = tx.QueryRow("SELECT project_id FROM reserved_slugs WHERE slug = ?", candidate).Scan(&existing)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM app_records WHERE app_id = ?", "live_"+candidate).Scan(&count); err != nil {
		return false, err
	}
	return count == 0, nil
}

func generateUniqueSlug(tx *sql.Tx, projectName string) (string, error) {
	prefix := slugPrefix(projectName)
	for range 8 {
		var b [2]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		candidate := prefix + "-" + hex.EncodeToString(b[:])
		ok, err := slugAvailableForGeneration(tx, candidate)
		if err != nil {
			return "", err
		}
		if ok {
			return candidate, nil
		}
	}
	for range 8 {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		candidate := "app-" + hex.EncodeToString(b[:])
		ok, err := slugAvailableForGeneration(tx, candidate)
		if err != nil {
			return "", err
		}
		if ok {
			return candidate, nil
		}
	}
	return "", ErrSlugTaken
}

func reserveSlug(tx *sql.Tx, projectID, currentSlug, targetSlug string) error {
	var otherID string
	err := tx.QueryRow("SELECT id FROM projects WHERE publish_slug = ? AND id != ?", targetSlug, projectID).Scan(&otherID)
	if err == nil {
		return ErrSlugTaken
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var ownerID string
	err = tx.QueryRow("SELECT project_id FROM reserved_slugs WHERE slug = ?", targetSlug).Scan(&ownerID)
	alreadyReservedBySelf := false
	switch {
	case err == nil:
		if ownerID != projectID {
			return ErrSlugTaken
		}
		alreadyReservedBySelf = true
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	if targetSlug != currentSlug && !alreadyReservedBySelf {
		var count int
		if err := tx.QueryRow("SELECT COUNT(*) FROM app_records WHERE app_id = ?", "live_"+targetSlug).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return ErrSlugTaken
		}
	}
	_, err = tx.Exec(
		"INSERT OR IGNORE INTO reserved_slugs(slug, project_id, created_at) VALUES (?, ?, ?)",
		targetSlug, projectID, time.Now().UTC().Format(time.RFC3339Nano),
	)
	return err
}

type ProjectSummary struct {
	Engine            string    `json:"engine"`
	ID                string    `json:"id"`
	Name              string    `json:"name"`
	Summary           string    `json:"summary,omitempty"`
	VersionCount      int       `json:"version_count"`
	LatestRoute       string    `json:"latest_route"`
	Flagged           bool      `json:"flagged"`
	Unverified        bool      `json:"unverified"`
	PublishSlug       string    `json:"publish_slug"`
	PublishedVersionN int       `json:"published_version_n"`
	HasScreenshot     bool      `json:"has_screenshot"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type Project struct {
	ProjectSummary
	Owner string `json:"-"`
}

const projectSelectColumns = `
	SELECT p.id, p.owner, p.name,
	       COALESCE(CASE WHEN json_valid(v.spec_json) THEN CAST(json_extract(v.spec_json, '$.summary') AS TEXT) END, ''),
	       p.engine, COALESCE(v.n, 0), COALESCE(v.route, ''),
	       COALESCE(v.flagged, 0), COALESCE(v.unverified, 0),
	       CASE WHEN p.published_version_n > 0 THEN p.publish_slug ELSE '' END,
	       p.published_version_n, COALESCE(length(v.screenshot_png) > 0, 0),
	       p.created_at, p.updated_at`

const projectSelect = projectSelectColumns + `
	FROM projects p LEFT JOIN versions v ON v.project_id = p.id AND v.n =
	(SELECT MAX(n) FROM versions WHERE project_id = p.id)`

const publishedProjectSelect = `
	SELECT p.id, p.owner,
	       CASE WHEN p.published_name != '' THEN p.published_name ELSE p.name END,
	       COALESCE(CASE WHEN json_valid(v.spec_json) THEN CAST(json_extract(v.spec_json, '$.summary') AS TEXT) END, ''),
	       p.engine, COALESCE(v.n, 0), COALESCE(v.route, ''),
	       COALESCE(v.flagged, 0), COALESCE(v.unverified, 0),
	       CASE WHEN p.published_version_n > 0 THEN p.publish_slug ELSE '' END,
	       p.published_version_n, COALESCE(length(v.screenshot_png) > 0, 0),
	       p.created_at,
	       CASE WHEN p.published_at > 0 THEN p.published_at ELSE COALESCE(v.created_at, p.created_at) END
	FROM projects p LEFT JOIN versions v ON v.project_id = p.id AND v.n = p.published_version_n`

type scanner interface{ Scan(...any) error }

func scanProject(row scanner) (Project, error) {
	var p Project
	var created, updated int64
	err := row.Scan(&p.ID, &p.Owner, &p.Name, &p.Summary, &p.Engine, &p.VersionCount, &p.LatestRoute, &p.Flagged, &p.Unverified,
		&p.PublishSlug, &p.PublishedVersionN, &p.HasScreenshot, &created, &updated)
	p.CreatedAt, p.UpdatedAt = timestamp(created), timestamp(updated)
	return p, found(err)
}

func (s *Store) CreateProject(name string) (string, error) {
	return s.CreateOwnedProject("", name)
}

func (s *Store) CreateOwnedProject(owner, name string) (string, error) {
	return s.CreateProjectWithEngine(owner, name, engine.EngineVanilla)
}

func (s *Store) CreateProjectWithEngine(owner, name, projectEngine string) (string, error) {
	return createProject(s.db, owner, name, projectEngine)
}

func createProject(q queryer, owner, name, projectEngine string) (string, error) {
	if !engine.ValidEngine(projectEngine) {
		return "", engine.ErrInvalidEngine
	}
	id, err := token("p_")
	if err != nil {
		return "", err
	}
	at := now()
	_, err = q.Exec("INSERT INTO projects(id, owner, name, engine, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)", id, owner, name, projectEngine, at, at)
	return id, err
}

func (s *Store) Project(id string) (Project, error) {
	return scanProject(s.db.QueryRow(projectSelect+" WHERE p.id = ?", id))
}

func (s *Store) PublishedProject(slug string) (Project, error) {
	return scanProject(s.db.QueryRow(publishedProjectSelect+" WHERE p.publish_slug = ? AND p.published_version_n > 0", slug))
}

// PublishedDocument resolves a live publication. Hash names the pinned artifact; it is empty for
// publications made before artifacts existed, which carry their source in Legacy.
type PublishedDocument struct {
	ProjectID, Name, Summary, Engine, Hash string
	VersionN                               int
	Revision                               int64
	Legacy                                 *LegacyPublication
}

// LegacyPublication is the stored source of a pre-artifact publication.
type LegacyPublication struct {
	PublishCode string // Production React HTML cached by the old publish path.
	Source      VersionSource
}

func (s *Store) PublishedDocument(slug string) (PublishedDocument, error) {
	var doc PublishedDocument
	err := s.transact(func(tx *sql.Tx) error {
		err := tx.QueryRow(`
			SELECT p.id,
			       CASE WHEN p.published_name != '' THEN p.published_name ELSE p.name END,
			       COALESCE(CASE WHEN json_valid(v.spec_json) THEN CAST(json_extract(v.spec_json, '$.summary') AS TEXT) END, ''),
			       p.engine, p.published_hash, p.published_version_n, p.publication_revision
			FROM projects p
			LEFT JOIN versions v ON v.project_id = p.id AND v.n = p.published_version_n
			WHERE p.publish_slug = ? AND p.published_version_n > 0`, slug).
			Scan(&doc.ProjectID, &doc.Name, &doc.Summary, &doc.Engine, &doc.Hash, &doc.VersionN, &doc.Revision)
		if err != nil || doc.Hash != "" {
			return found(err)
		}
		legacy := &LegacyPublication{}
		if err := tx.QueryRow("SELECT publish_code FROM versions WHERE project_id = ? AND n = ?", doc.ProjectID, doc.VersionN).
			Scan(&legacy.PublishCode); err != nil {
			return found(err)
		}
		legacy.Source, err = versionSource(tx, doc.ProjectID, doc.VersionN)
		doc.Legacy = legacy
		return err
	})
	return doc, err
}

func (s *Store) ListProjects(owner string, published bool) ([]ProjectSummary, error) {
	if published {
		return s.ListPublishedProjects()
	}
	rows, err := s.db.Query(projectSelect+" WHERE p.owner = ? ORDER BY p.updated_at DESC, p.id", owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := []ProjectSummary{}
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		projects = append(projects, p.ProjectSummary)
	}
	return projects, rows.Err()
}

func (s *Store) RenameProject(id, name string) error {
	return changed(s.db.Exec("UPDATE projects SET name = ?, updated_at = ? WHERE id = ?", name, now(), id))
}

func (s *Store) DeleteProject(id string) error {
	return s.transact(func(tx *sql.Tx) error {
		var currentSlug string
		if err := tx.QueryRow("SELECT COALESCE(publish_slug, '') FROM projects WHERE id = ?", id).Scan(&currentSlug); err != nil {
			return found(err)
		}
		slugs := map[string]bool{}
		if currentSlug != "" {
			slugs[currentSlug] = true
		}
		rows, err := tx.Query("SELECT slug FROM reserved_slugs WHERE project_id = ?", id)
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
		if _, err := tx.Exec("DELETE FROM app_records WHERE app_id = ?", "dev_"+id); err != nil {
			return err
		}
		for s := range slugs {
			if _, err := tx.Exec("DELETE FROM app_records WHERE app_id = ?", "live_"+s); err != nil {
				return err
			}
		}
		// Keep reserved_slugs tombstones so an already-open tab for the deleted
		// app can never read or write a replacement project's live_<slug> data.
		return changed(tx.Exec("DELETE FROM projects WHERE id = ?", id))
	})
}

func (s *Store) CloneProject(srcProjectID, newOwner, newName string) (string, error) {
	if newOwner == "" {
		return "", ErrProjectPrivate
	}
	var id string
	err := s.transact(func(tx *sql.Tx) error {
		var sourceName, publishedName, sourceOwner, sourceEngine string
		var published int
		if err := tx.QueryRow("SELECT name, published_name, owner, engine, published_version_n FROM projects WHERE id = ?", srcProjectID).
			Scan(&sourceName, &publishedName, &sourceOwner, &sourceEngine, &published); err != nil {
			return found(err)
		}
		var v engine.Version
		var err error
		switch {
		case sourceOwner == newOwner:
			v, err = latestVersion(tx, srcProjectID)
		case published > 0:
			if publishedName != "" {
				sourceName = publishedName
			}
			v, err = getVersion(tx, srcProjectID, published)
		default:
			return ErrProjectPrivate
		}
		if err != nil {
			return err
		}
		if newName == "" {
			newName = sourceName + "（副本）"
		}
		id, err = createProject(tx, newOwner, newName, sourceEngine)
		if err != nil {
			return err
		}
		v.Spec.Changelog = []engine.Change{{Version: 1, Route: "clone", Change: fmt.Sprintf("复制自 v%d", v.N)}}
		_, err = s.appendVersion(tx, id, engine.Version{
			Code:          v.Code,
			Files:         v.Files,
			CompileMS:     v.CompileMS,
			Spec:          v.Spec,
			Route:         "clone",
			SourceMessage: fmt.Sprintf("复制自 %s v%d", sourceName, v.N),
			Flagged:       v.Flagged,
			Unverified:    v.Unverified,
			Score:         v.Score,
			Report:        v.Report,
		})
		return err
	})
	return id, err
}

// ErrPublicationConflict means the publication changed (publish or unpublish) while a build was in flight.
var ErrPublicationConflict = errors.New("发布状态已变化，请重试")

// PublicationSource is the snapshot a publish builds from, outside any lock.
type PublicationSource struct {
	VersionSource
	Engine   string
	Revision int64
}

// PublicationSource reads the version to publish (latest when n is 0) and the current
// publication revision in one consistent read.
func (s *Store) PublicationSource(id string, n int) (PublicationSource, error) {
	var src PublicationSource
	err := s.transact(func(tx *sql.Tx) error {
		if err := tx.QueryRow("SELECT engine, publication_revision FROM projects WHERE id = ?", id).
			Scan(&src.Engine, &src.Revision); err != nil {
			return found(err)
		}
		var err error
		if n, err = resolveVersionN(tx, id, n); err != nil {
			return err
		}
		src.VersionSource, err = versionSource(tx, id, n)
		return err
	})
	return src, err
}

func resolveVersionN(q queryer, id string, n int) (int, error) {
	var version int
	var err error
	if n == 0 {
		err = q.QueryRow("SELECT n FROM versions WHERE project_id = ? ORDER BY n DESC LIMIT 1", id).Scan(&version)
	} else {
		err = q.QueryRow("SELECT n FROM versions WHERE project_id = ? AND n = ?", id, n).Scan(&version)
	}
	return version, found(err)
}

// CommitPublication pins the artifact and points the publication at it in one transaction.
// It fails with ErrPublicationConflict when the revision moved since PublicationSource,
// so a slow publish can never resurrect an app that was unpublished meanwhile.
// Replaying the same committed publication is idempotent.
func (s *Store) CommitPublication(id string, n int, revision int64, a cas.Artifact) (slug string, err error) {
	return s.CommitPublicationWithOptions(id, n, revision, a, false, "")
}

func (s *Store) CommitPublicationWithSeed(id string, n int, revision int64, a cas.Artifact, includeSeed bool) (slug string, err error) {
	return s.CommitPublicationWithOptions(id, n, revision, a, includeSeed, "")
}

func (s *Store) CommitPublicationWithOptions(id string, n int, revision int64, a cas.Artifact, includeSeed bool, customSlug string) (slug string, err error) {
	if customSlug != "" {
		if err := ValidateSlug(customSlug); err != nil {
			return "", err
		}
	}
	a.Pinned = true
	err = s.transact(func(tx *sql.Tx) error {
		var oldSlug, name string
		var current int64
		var hash string
		var published int
		if err := tx.QueryRow(`
			SELECT COALESCE(publish_slug, ''), name, publication_revision, published_hash, published_version_n
			FROM projects WHERE id = ?`, id).Scan(&oldSlug, &name, &current, &hash, &published); err != nil {
			return found(err)
		}
		if current != revision {
			if published == n && hash == a.Hash && hash != "" && (customSlug == "" || customSlug == oldSlug) {
				slug = oldSlug
				return seedPublication(tx, id, n, slug, includeSeed)
			}
			return ErrPublicationConflict
		}
		if _, err := resolveVersionN(tx, id, n); err != nil {
			return err
		}
		switch {
		case customSlug != "":
			slug = customSlug
		case oldSlug != "":
			slug = oldSlug
		default:
			var err error
			if slug, err = generateUniqueSlug(tx, name); err != nil {
				return err
			}
		}
		if err := reserveSlug(tx, id, oldSlug, slug); err != nil {
			return err
		}
		if err := putArtifact(tx, a); err != nil {
			return err
		}
		if oldSlug != "" && oldSlug != slug {
			if _, err := tx.Exec("UPDATE app_records SET app_id = ? WHERE app_id = ?", "live_"+slug, "live_"+oldSlug); err != nil {
				return err
			}
		}
		if err := seedPublication(tx, id, n, slug, includeSeed); err != nil {
			return err
		}
		ts := now()
		return changed(tx.Exec(`
			UPDATE projects SET publish_slug = ?, published_version_n = ?, published_hash = ?,
			       published_name = ?, published_at = ?,
			       publication_revision = publication_revision + 1, updated_at = ?
			WHERE id = ? AND publication_revision = ?`, slug, n, a.Hash, name, ts, ts, id, revision))
	})
	return slug, err
}

func seedPublication(tx *sql.Tx, id string, n int, slug string, include bool) error {
	if !include {
		return nil
	}
	seed, err := readVersionSeed(tx, id, n)
	if err != nil {
		return err
	}
	_, err = seedNamespace(tx, "live_"+slug, seed)
	return err
}

// PinLegacyPublication upgrades a pre-artifact publication to a pinned artifact in place.
// It is a no-op (reporting ErrPublicationConflict) if the publication changed meanwhile.
func (s *Store) PinLegacyPublication(id string, n int, revision int64, a cas.Artifact) error {
	a.Pinned = true
	return s.transact(func(tx *sql.Tx) error {
		if err := putArtifact(tx, a); err != nil {
			return err
		}
		err := changed(tx.Exec(`
			UPDATE projects SET published_hash = ?
			WHERE id = ? AND published_version_n = ? AND published_hash = '' AND publication_revision = ?`,
			a.Hash, id, n, revision))
		if errors.Is(err, engine.ErrNotFound) {
			return ErrPublicationConflict
		}
		return err
	})
}

// Publish points the publication at a version without an artifact. Such publications are
// served through the legacy path; httpapi publishes through CommitPublication instead.
func (s *Store) Publish(id string, n int) (slug string, version int, err error) {
	err = s.transact(func(tx *sql.Tx) error {
		var oldSlug, name string
		if err := tx.QueryRow("SELECT COALESCE(publish_slug, ''), name FROM projects WHERE id = ?", id).Scan(&oldSlug, &name); err != nil {
			return found(err)
		}
		var err error
		if version, err = resolveVersionN(tx, id, n); err != nil {
			return err
		}
		slug = oldSlug
		if slug == "" {
			if slug, err = generateUniqueSlug(tx, name); err != nil {
				return err
			}
		}
		if err := reserveSlug(tx, id, oldSlug, slug); err != nil {
			return err
		}
		ts := now()
		return changed(tx.Exec(`
			UPDATE projects SET publish_slug = ?, published_version_n = ?, published_hash = '',
			       published_name = ?, published_at = ?,
			       publication_revision = publication_revision + 1, updated_at = ? WHERE id = ?`,
			slug, version, name, ts, ts, id))
	})
	return
}

// Unpublish takes the app offline and advances the revision, fencing every in-flight publish.
// The slug stays reserved so a later publish keeps the same URL and live data.
func (s *Store) Unpublish(id string) error {
	return changed(s.db.Exec(`
		UPDATE projects SET published_version_n = 0, published_hash = '',
		       publication_revision = publication_revision + 1, updated_at = ? WHERE id = ?`, now(), id))
}
