package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"appkitchen/engine"
	"appkitchen/store/cas"
	"appkitchen/store/sqlitestore"
)

func testPublishedArtifact(t *testing.T, key, html string) cas.Artifact {
	t.Helper()
	art, err := cas.New(cas.Digest(key), cas.TargetPublish, []byte(html), true)
	if err != nil {
		t.Fatal(err)
	}
	return art
}

func TestShowcaseCLIExportAndImportRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	db1Path := filepath.Join(tmp, "source.db")
	db2Path := filepath.Join(tmp, "target.db")
	exportDir := filepath.Join(tmp, "exports")

	// 1. Seed DB1 with two published projects: one vanilla (with seed + screenshot) and one react (with files_json + seed).
	db1, err := sqlitestore.Open(db1Path)
	if err != nil {
		t.Fatal(err)
	}
	pngBytes := []byte("\x89PNG\r\n\x1a\nshowcase-preview-png")

	p1, err := db1.CreateOwnedProject("alice", "极简番茄钟")
	if err != nil {
		t.Fatal(err)
	}
	_, err = db1.SaveVersion(p1, engine.Version{
		Code: "<!doctype html><html><body><h1>番茄钟</h1></body></html>",
		Spec: engine.Spec{AppName: "极简番茄钟", Summary: "专注计时与历史记录"},
		Seed: map[string][]engine.Record{
			"sessions": {
				{"label": "早间专注", "minutes": 25},
				{"label": "代码评审", "minutes": 25},
			},
		},
		Report: engine.Report{
			Screenshots: map[string][]byte{sqlitestore.DesktopViewport: pngBytes},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	src1, err := db1.PublicationSource(p1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db1.CommitPublicationWithOptions(p1, src1.N, src1.Revision, testPublishedArtifact(t, "p1", "<html>p1</html>"), true, "01-pomodoro"); err != nil {
		t.Fatal(err)
	}

	p2, err := db1.CreateProjectWithEngine("alice", "团队任务看板", engine.EngineReact)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db1.SaveVersion(p2, engine.Version{
		Files: map[string]string{
			"src/App.tsx": "export default function App() { return <div>Kanban</div>; }",
		},
		Spec: engine.Spec{AppName: "团队任务看板", Summary: "三列流转任务板"},
		Seed: map[string][]engine.Record{
			"cards": {
				{"title": "上线 Phase C", "status": "doing"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	src2, err := db1.PublicationSource(p2, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db1.CommitPublicationWithOptions(p2, src2.N, src2.Revision, testPublishedArtifact(t, "p2", "<html>p2</html>"), true, "02-kanban"); err != nil {
		t.Fatal(err)
	}
	if err := db1.Close(); err != nil {
		t.Fatal(err)
	}

	// 2. Export both projects via showcase CLI.
	var out bytes.Buffer
	if err := runShowcaseCLI([]string{"export", "--data", db1Path, "--slug", "01-pomodoro", "--out", exportDir}, &out); err != nil {
		t.Fatalf("showcase export 01-pomodoro: %v", err)
	}
	if err := runShowcaseCLI([]string{"export", "--data", db1Path, "--slug", "02-kanban", "--out", exportDir}, &out); err != nil {
		t.Fatalf("showcase export 02-kanban: %v", err)
	}

	// Verify exported JSON contains all required keys.
	raw1, err := os.ReadFile(filepath.Join(exportDir, "01-pomodoro.json"))
	if err != nil {
		t.Fatal(err)
	}
	var exportedMap map[string]any
	if err := json.Unmarshal(raw1, &exportedMap); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"slug", "name", "published_name", "engine", "spec_json", "code", "files_json", "seed_json"} {
		if _, ok := exportedMap[key]; !ok {
			t.Fatalf("exported JSON missing key %q: %+v", key, exportedMap)
		}
	}

	// 3. Import into fresh DB2.
	out.Reset()
	if err := runShowcaseCLI([]string{"import", "--data", db2Path, "--from", exportDir}, &out); err != nil {
		t.Fatalf("showcase import: %v", err)
	}
	if !strings.Contains(out.String(), "01-pomodoro") || !strings.Contains(out.String(), "02-kanban") {
		t.Fatalf("unexpected import output: %q", out.String())
	}

	// 4. Verify DB2 state: disabled usr_showcase_sys, featured published projects in curated mode, seeded live_* data, screenshot.
	db2, err := sqlitestore.Open(db2Path)
	if err != nil {
		t.Fatal(err)
	}
	sysUser, err := db2.UserByID(sqlitestore.ShowcaseSystemUserID)
	if err != nil {
		t.Fatalf("expected system user %s: %v", sqlitestore.ShowcaseSystemUserID, err)
	}
	if sysUser.Status != "disabled" || sysUser.Role != "user" {
		t.Fatalf("system user must be disabled non-admin, got %+v", sysUser)
	}

	// Switch DB2 to curated mode: both imported apps must appear in rank order!
	if err := db2.EnsureDefaultShowcaseMode(sqlitestore.ShowcaseModeCurated); err != nil {
		t.Fatal(err)
	}
	curated, err := db2.ListPublishedProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(curated) != 2 || curated[0].PublishSlug != "01-pomodoro" || curated[1].PublishSlug != "02-kanban" {
		t.Fatalf("unexpected curated list in DB2: %+v", curated)
	}
	if curated[0].Engine != engine.EngineVanilla || curated[1].Engine != engine.EngineReact {
		t.Fatalf("unexpected imported engines: %+v", curated)
	}

	// Verify live_* seeded data & screenshot.
	sessions, err := db2.List("live_01-pomodoro", "sessions")
	if err != nil || len(sessions) != 2 {
		t.Fatalf("expected 2 seeded sessions in live_01-pomodoro, got %+v (%v)", sessions, err)
	}
	cards, err := db2.List("live_02-kanban", "cards")
	if err != nil || len(cards) != 1 || cards[0]["title"] != "上线 Phase C" {
		t.Fatalf("expected 1 seeded card in live_02-kanban, got %+v (%v)", cards, err)
	}
	gotPNG, err := db2.VersionScreenshot(curated[0].ID, curated[0].PublishedVersionN, sqlitestore.DesktopViewport)
	if err != nil || !bytes.Equal(gotPNG, pngBytes) {
		t.Fatalf("imported screenshot mismatch: len=%d err=%v", len(gotPNG), err)
	}

	// Pollute live_01-pomodoro, close DB2, and re-run showcase import to verify idempotency + clean data reset.
	if _, err := db2.Add("live_01-pomodoro", "sessions", engine.Record{"label": "脏数据", "minutes": 1}); err != nil {
		t.Fatal(err)
	}
	firstPomodoroID := curated[0].ID
	if err := db2.Close(); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	if err := runShowcaseCLI([]string{"import", "--data", db2Path, "--from", exportDir}, &out); err != nil {
		t.Fatalf("idempotent showcase re-import failed: %v", err)
	}

	db2Reopen, err := sqlitestore.Open(db2Path)
	if err != nil {
		t.Fatal(err)
	}
	defer db2Reopen.Close()
	curated2, err := db2Reopen.ListPublishedProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(curated2) != 2 || curated2[0].ID != firstPomodoroID || curated2[0].PublishedVersionN != 2 {
		t.Fatalf("re-import should update project in-place without duplicates: %+v", curated2)
	}
	sessionsAfter, err := db2Reopen.List("live_01-pomodoro", "sessions")
	if err != nil || len(sessionsAfter) != 2 {
		t.Fatalf("re-import should reset live_01-pomodoro to 2 seed rows, got %+v (%v)", sessionsAfter, err)
	}

	// Error paths: missing args, unknown subcommand, invalid SHOWCASE_MODE env.
	if err := runShowcaseCLI(nil, &out); err == nil {
		t.Fatal("expected error for missing subcommand")
	}
	if err := runShowcaseCLI([]string{"unknown"}, &out); err == nil {
		t.Fatal("expected error for unknown subcommand")
	}
	if err := runShowcaseCLI([]string{"export", "--data", db1Path, "--slug", "missing-slug", "--out", exportDir}, &out); err == nil {
		t.Fatal("expected error exporting missing slug")
	}
	if err := runShowcaseCLI([]string{"import", "--data", db2Path, "--from", t.TempDir()}, &out); err == nil {
		t.Fatal("expected error importing empty dir")
	}
	t.Setenv("SHOWCASE_MODE", "bogus")
	if _, err := showcaseModeFromEnv(); err == nil {
		t.Fatal("expected error for invalid SHOWCASE_MODE")
	}
}

func TestShowcaseImportThenCuratedEnvModeOverridesMigration(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "fresh-curated.db")
	importDir := filepath.Join(tmp, "bundles")
	if err := os.MkdirAll(importDir, 0o755); err != nil {
		t.Fatal(err)
	}

	bundleJSON := `{
		"slug": "official-timer",
		"name": "官方番茄钟",
		"published_name": "官方番茄钟",
		"engine": "vanilla",
		"spec_json": "{\"app_name\":\"官方番茄钟\",\"summary\":\"专注倒计时\"}",
		"code": "<!doctype html><html><body>timer</body></html>",
		"files_json": "",
		"seed_json": "{\"sessions\":[{\"label\":\"专注\",\"minutes\":25}]}"
	}`
	if err := os.WriteFile(filepath.Join(importDir, "01-official-timer.json"), []byte(bundleJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Empty DB -> showcase import (creates published featured project, no showcase_mode row yet).
	var out bytes.Buffer
	if err := runShowcaseCLI([]string{"import", "--data", dbPath, "--from", importDir}, &out); err != nil {
		t.Fatalf("showcase import: %v", err)
	}

	// 2. Server startup sequence: Open() runs migrate() (which seeds system_migration "open"),
	// followed by EnsureDefaultShowcaseMode("curated") when SHOWCASE_MODE=curated is set.
	db, err := sqlitestore.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.EnsureDefaultShowcaseMode(sqlitestore.ShowcaseModeCurated); err != nil {
		t.Fatalf("EnsureDefaultShowcaseMode(curated): %v", err)
	}

	mode, err := db.GetShowcaseMode()
	if err != nil || mode != sqlitestore.ShowcaseModeCurated {
		t.Fatalf("GetShowcaseMode() = (%q, %v), want curated", mode, err)
	}

	// Publish an unfeatured user project -> MUST be excluded in curated mode!
	unfeaturedID, err := db.CreateOwnedProject("usr_guest_maker", "未审核应用")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveVersion(unfeaturedID, engine.Version{Code: "<html>unreviewed</html>"}); err != nil {
		t.Fatal(err)
	}
	src, err := db.PublicationSource(unfeaturedID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CommitPublicationWithOptions(unfeaturedID, src.N, src.Revision, testPublishedArtifact(t, "unfeatured", "<html>unreviewed</html>"), false, "unreviewed-app"); err != nil {
		t.Fatal(err)
	}

	list, err := db.ListPublishedProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].PublishSlug != "official-timer" {
		t.Fatalf("curated mode must exclude unfeatured project and keep imported official-timer, got %+v", list)
	}
}

func TestShowcaseCLIImportRefusesUserOwnedSlugCollision(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "collision.db")
	importDir := filepath.Join(tmp, "bundles")
	if err := os.MkdirAll(importDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Seed DB with a regular user's published project at slug "my-notes" and live data.
	db, err := sqlitestore.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := db.CreateOwnedProject("usr_alice", "Alice 的私人笔记")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveVersion(pid, engine.Version{Code: "<html>alice notes</html>"}); err != nil {
		t.Fatal(err)
	}
	src, err := db.PublicationSource(pid, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CommitPublicationWithOptions(pid, src.N, src.Revision, testPublishedArtifact(t, "alice", "<html>alice notes</html>"), false, "my-notes"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Add("live_my-notes", "notes", engine.Record{"text": "alice private data"}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	bundleJSON := `{
		"slug": "my-notes",
		"name": "Overwrite Attempt",
		"published_name": "Overwrite Attempt",
		"engine": "vanilla",
		"spec_json": "{}",
		"code": "<html>overwritten</html>",
		"files_json": "",
		"seed_json": "{\"notes\":[{\"text\":\"wiped\"}]}"
	}`
	if err := os.WriteFile(filepath.Join(importDir, "01-my-notes.json"), []byte(bundleJSON), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runShowcaseCLI([]string{"import", "--data", dbPath, "--from", importDir}, &out); err == nil {
		t.Fatal("expected showcase import to fail on non-system user slug collision")
	}

	// Verify Alice's project and live data are completely untouched.
	dbCheck, err := sqlitestore.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer dbCheck.Close()
	proj, err := dbCheck.Project(pid)
	if err != nil || proj.Name != "Alice 的私人笔记" || proj.VersionCount != 1 {
		t.Fatalf("Alice project was modified: %+v (%v)", proj, err)
	}
	notes, err := dbCheck.List("live_my-notes", "notes")
	if err != nil || len(notes) != 1 || notes[0]["text"] != "alice private data" {
		t.Fatalf("Alice live data was modified: %+v (%v)", notes, err)
	}
}
