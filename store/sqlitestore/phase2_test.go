package sqlitestore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/store/cas"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "phase2.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func noErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func artifact(t *testing.T, hash, html string) cas.Artifact {
	t.Helper()
	a, err := cas.New(hash, cas.TargetPublish, []byte(html), false)
	noErr(t, err)
	return a
}

func TestReactVersionStoresFilesOnly(t *testing.T) {
	s := openTest(t)
	s.SetToolchainID("tc-1")
	id, err := s.CreateProjectWithEngine("o", "react", engine.EngineReact)
	noErr(t, err)
	files := map[string]string{"src/main.tsx": "main", "src/App.tsx": "app"}
	n, err := s.SaveVersion(id, engine.Version{Code: strings.Repeat("bundle", 1<<16), Files: files})
	noErr(t, err)
	var code, hash, toolchain string
	noErr(t, s.db.QueryRow("SELECT code, source_hash, toolchain_id FROM versions WHERE project_id = ? AND n = ?", id, n).
		Scan(&code, &hash, &toolchain))
	if code != "" || hash != cas.SourceHash(files, "") || toolchain != "tc-1" {
		t.Fatalf("row code=%d bytes hash=%q toolchain=%q", len(code), hash, toolchain)
	}
	src, err := s.VersionSource(id, n)
	noErr(t, err)
	if src.Code != "" || src.Files["src/App.tsx"] != "app" || src.SourceHash != hash {
		t.Fatalf("source %+v", src)
	}

	// Legacy rows (bundle in code, no recorded hash) stay readable.
	_, err = s.db.Exec("UPDATE versions SET code = 'legacy bundle', source_hash = '' WHERE project_id = ?", id)
	noErr(t, err)
	v, err := s.Version(id, n)
	noErr(t, err)
	src, err = s.VersionSource(id, n)
	noErr(t, err)
	if v.Code != "legacy bundle" || src.Code != "legacy bundle" || src.SourceHash != hash {
		t.Fatalf("legacy row: code %q, source %+v", v.Code, src)
	}

	// Vanilla keeps its HTML.
	vanilla, err := s.CreateOwnedProject("o", "vanilla")
	noErr(t, err)
	n, err = s.SaveVersion(vanilla, engine.Version{Code: "<html></html>"})
	noErr(t, err)
	if v, err := s.Version(vanilla, n); err != nil || v.Code != "<html></html>" {
		t.Fatalf("vanilla version %+v, %v", v, err)
	}
}

func TestMigrateAddsPhase2Columns(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	raw, err := sql.Open("sqlite", path)
	noErr(t, err)
	_, err = raw.Exec(`
		CREATE TABLE projects (id TEXT PRIMARY KEY, owner TEXT NOT NULL, name TEXT NOT NULL,
			publish_slug TEXT UNIQUE, published_version_n INTEGER NOT NULL DEFAULT 0,
			clarify_used INTEGER NOT NULL DEFAULT 0, pending_clarify_json TEXT NOT NULL DEFAULT 'null',
			created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
		CREATE TABLE versions (project_id TEXT NOT NULL, n INTEGER NOT NULL, code TEXT NOT NULL,
			spec_json TEXT NOT NULL, report_json TEXT NOT NULL, screenshot_png BLOB, score_json TEXT NOT NULL,
			flagged INTEGER NOT NULL, unverified INTEGER NOT NULL, parent_n INTEGER NOT NULL, route TEXT NOT NULL,
			source_message TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY (project_id, n));
		CREATE TABLE active_runs (project_id TEXT PRIMARY KEY, run_id TEXT NOT NULL, started_at INTEGER NOT NULL);
		CREATE TABLE app_records (app_id TEXT NOT NULL, collection TEXT NOT NULL, id TEXT NOT NULL,
			data_json TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY (app_id, collection, id));
		INSERT INTO app_records VALUES ('dev_p_old', 'tasks', 'r_old', '{"id":"r_old","text":"legacy"}', 1);
		INSERT INTO projects VALUES ('p_old', 'o', 'old', 'slug1', 1, 0, 'null', 1, 1);
		INSERT INTO versions VALUES ('p_old', 1, '<html><body>old</body></html>', '{}', '{}', NULL, '[0,0,0,0,0,0]', 0, 0, 0, 'new_app', 'm', 1);`)
	noErr(t, err)
	noErr(t, raw.Close())

	s, err := Open(path)
	noErr(t, err)
	defer s.Close()
	doc, err := s.PublishedDocument("slug1")
	noErr(t, err)
	if doc.Hash != "" || doc.Revision != 0 || doc.Legacy == nil || doc.Legacy.Source.Code != "<html><body>old</body></html>" {
		t.Fatalf("legacy publication %+v", doc)
	}
	for table, column := range map[string]string{"projects": "publication_revision", "versions": "toolchain_id", "active_runs": "committed_n"} {
		var count int
		noErr(t, s.db.QueryRow("SELECT count(*) FROM pragma_table_info(?) WHERE name = ?", table, column).Scan(&count))
		if count != 1 {
			t.Fatalf("missing %s.%s", table, column)
		}
	}
	if _, err := s.Artifact("missing"); !errors.Is(err, cas.ErrNotFound) {
		t.Fatalf("artifact lookup on migrated DB: %v", err)
	}
	version, err := s.Version("p_old", 1)
	noErr(t, err)
	items, err := s.ListWithOrigin("dev_p_old", "tasks")
	noErr(t, err)
	if version.Seed != nil || len(items) != 1 || items[0]["_origin"] != "user" || items[0]["text"] != "legacy" {
		t.Fatalf("migrated seed %+v, records %+v", version.Seed, items)
	}
}

func TestArtifactsPinningIsSticky(t *testing.T) {
	s := openTest(t)
	a := artifact(t, "h1", "<html>one</html>")
	a.Pinned = true
	noErr(t, s.PutArtifact(a))
	a.Pinned = false
	noErr(t, s.PutArtifact(a))
	got, err := s.Artifact("h1")
	noErr(t, err)
	html, err := got.HTML()
	noErr(t, err)
	if !got.Pinned || string(html) != "<html>one</html>" || got.Bytes != len(html) {
		t.Fatalf("artifact %+v %q", got, html)
	}
	old := artifact(t, "h2", "<html>preview</html>")
	old.CreatedAt = time.Now().Add(-48 * time.Hour)
	noErr(t, s.PutArtifact(old))
	pinnedOld := artifact(t, "h3", "<html>published</html>")
	pinnedOld.CreatedAt, pinnedOld.Pinned = old.CreatedAt, true
	noErr(t, s.PutArtifact(pinnedOld))
	removed, err := s.DeleteUnpinnedArtifacts(time.Now().Add(-time.Hour))
	noErr(t, err)
	if removed != 1 {
		t.Fatalf("removed %d", removed)
	}
	for hash, want := range map[string]bool{"h1": true, "h2": false, "h3": true} {
		if _, err := s.Artifact(hash); (err == nil) != want {
			t.Fatalf("artifact %s present=%v", hash, err == nil)
		}
	}
}

func TestPublicationRevisionFencing(t *testing.T) {
	s := openTest(t)
	id, err := s.CreateOwnedProject("o", "app")
	noErr(t, err)
	_, err = s.SaveVersion(id, engine.Version{Code: "<html>v1</html>"})
	noErr(t, err)

	src, err := s.PublicationSource(id, 0)
	noErr(t, err)
	if src.N != 1 || src.Revision != 0 || src.Code != "<html>v1</html>" {
		t.Fatalf("source %+v", src)
	}
	a := artifact(t, "pub-1", "<html>published v1</html>")
	slug, err := s.CommitPublication(id, src.N, src.Revision, a)
	noErr(t, err)
	doc, err := s.PublishedDocument(slug)
	noErr(t, err)
	if doc.Hash != "pub-1" || doc.VersionN != 1 || doc.Revision != 1 || doc.Legacy != nil {
		t.Fatalf("published %+v", doc)
	}
	if stored, err := s.Artifact("pub-1"); err != nil || !stored.Pinned {
		t.Fatalf("pinned artifact %+v, %v", stored, err)
	}
	// Replaying the same commit is idempotent.
	if again, err := s.CommitPublication(id, src.N, src.Revision, a); err != nil || again != slug {
		t.Fatalf("replay %q, %v", again, err)
	}

	// A publish that snapshotted before an unpublish is rejected and cannot resurrect the app.
	stale, err := s.PublicationSource(id, 1)
	noErr(t, err)
	noErr(t, s.Unpublish(id))
	if _, err := s.CommitPublication(id, stale.N, stale.Revision, artifact(t, "pub-2", "<html>late</html>")); !errors.Is(err, ErrPublicationConflict) {
		t.Fatalf("stale publish after unpublish: %v", err)
	}
	if _, err := s.PublishedDocument(slug); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("unpublished app resolved: %v", err)
	}
	if _, err := s.Artifact("pub-2"); !errors.Is(err, cas.ErrNotFound) {
		t.Fatal("rejected publish stored its artifact")
	}
	p, err := s.Project(id)
	noErr(t, err)
	if p.PublishSlug != "" || p.PublishedVersionN != 0 {
		t.Fatalf("project after unpublish %+v", p.ProjectSummary)
	}

	// A fresh publish reuses the reserved slug.
	fresh, err := s.PublicationSource(id, 1)
	noErr(t, err)
	again, err := s.CommitPublication(id, fresh.N, fresh.Revision, artifact(t, "pub-3", "<html>again</html>"))
	noErr(t, err)
	if again != slug {
		t.Fatalf("republished under %q, want %q", again, slug)
	}
	if _, err := s.CommitPublication(id, 9, fresh.Revision+1, artifact(t, "pub-4", "x")); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("publish of a missing version: %v", err)
	}
}

func TestPinLegacyPublication(t *testing.T) {
	s := openTest(t)
	id, err := s.CreateOwnedProject("o", "app")
	noErr(t, err)
	n, err := s.SaveVersion(id, engine.Version{Code: "<html>v1</html>"})
	noErr(t, err)
	slug, _, err := s.Publish(id, n)
	noErr(t, err)
	doc, err := s.PublishedDocument(slug)
	noErr(t, err)
	if doc.Hash != "" || doc.Legacy == nil {
		t.Fatalf("legacy doc %+v", doc)
	}
	noErr(t, s.Unpublish(id))
	if err := s.PinLegacyPublication(id, n, doc.Revision, artifact(t, "legacy", "x")); !errors.Is(err, ErrPublicationConflict) {
		t.Fatalf("pin after unpublish: %v", err)
	}
	slug, _, err = s.Publish(id, n)
	noErr(t, err)
	doc, err = s.PublishedDocument(slug)
	noErr(t, err)
	noErr(t, s.PinLegacyPublication(id, n, doc.Revision, artifact(t, "legacy", "x")))
	if doc, err = s.PublishedDocument(slug); err != nil || doc.Hash != "legacy" {
		t.Fatalf("pinned legacy %+v, %v", doc, err)
	}
}

func TestCommitRunVersionAndRecovery(t *testing.T) {
	s := openTest(t)
	id, err := s.CreateProject("runs")
	noErr(t, err)
	begin := func(run string) {
		t.Helper()
		ok, err := s.BeginRun(events.Event{ProjectID: id, RunID: run, Type: events.RunStarted, Payload: []byte("{}")}, time.Now())
		if err != nil || !ok {
			t.Fatalf("begin %s: %v %v", run, ok, err)
		}
	}
	if _, err := s.CommitRunVersion(id, "run_none", engine.Version{Code: "x"}); !errors.Is(err, ErrRunNotActive) {
		t.Fatalf("commit without active run: %v", err)
	}
	begin("run_a")
	n, err := s.CommitRunVersion(id, "run_a", engine.Version{Code: "<html>a</html>"})
	noErr(t, err)
	if _, err := s.CommitRunVersion(id, "run_a", engine.Version{Code: "again"}); err == nil {
		t.Fatal("a run committed twice")
	}
	if _, err := s.CommitRunVersion(id, "run_other", engine.Version{Code: "x"}); !errors.Is(err, ErrRunNotActive) {
		t.Fatalf("commit by a run that does not own the project: %v", err)
	}
	// A crash after the commit recovers as done with the committed version.
	noErr(t, s.RecoverRuns())
	list, err := s.ListEventsAfter(id, 0)
	noErr(t, err)
	last := list[len(list)-1]
	var payload map[string]any
	noErr(t, json.Unmarshal(last.Payload, &payload))
	if last.Type != events.RunFinished || payload["status"] != "done" || payload["version"] != float64(n) {
		t.Fatalf("recovered committed run: %s %s", last.Type, last.Payload)
	}
	// A crash before the commit recovers as server_restart.
	begin("run_b")
	noErr(t, s.RecoverRuns())
	list, err = s.ListEventsAfter(id, last.Seq)
	noErr(t, err)
	if len(list) != 2 || list[1].Type != events.RunError || !strings.Contains(string(list[1].Payload), "server_restart") {
		t.Fatalf("recovered uncommitted run: %+v", list)
	}
	if state, err := s.LoadState(id); err != nil || state.Current == nil || state.Current.N != n {
		t.Fatalf("state %+v, %v", state.Current, err)
	}
}
