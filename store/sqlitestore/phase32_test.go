package sqlitestore

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/store/memstore"
)

func TestFirstVersionCommitsWithoutPartialDemoData(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "seed.db"))
	noErr(t, err)
	defer s.Close()
	id, err := s.CreateProject("演示")
	noErr(t, err)
	n, err := s.SaveVersion(id, engine.Version{Code: "<html>first</html>", Seed: map[string][]engine.Record{
		"products": {{"name": "would be inserted first"}, {"name": strings.Repeat("x", engine.MaxRecordBytes)}},
	}})
	noErr(t, err)
	if n != 1 {
		t.Fatalf("version %d", n)
	}
	v, err := s.Version(id, n)
	noErr(t, err)
	if len(v.Seed) != 0 {
		t.Fatalf("rejected seed persisted: %d collections", len(v.Seed))
	}
	app := "dev_" + id
	rows, err := s.List(app, "products")
	noErr(t, err)
	if len(rows) != 0 {
		t.Fatalf("partial seed rows persisted: %d", len(rows))
	}
	count, err := s.SeedNamespace(app, map[string][]engine.Record{"products": {{"name": "fresh"}}})
	noErr(t, err)
	if count != 1 {
		t.Fatalf("failed seed left a marker, inserted %d rows", count)
	}
}

func TestVersionCommitConsumesOnlyMatchingPendingPlan(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "plan.db"))
	noErr(t, err)
	defer s.Close()
	id, err := s.CreateProject("计划")
	noErr(t, err)
	plan := &engine.PendingPlan{RunID: "run_new"}
	noErr(t, s.SetPendingPlan(id, plan))
	version := engine.Version{Code: "<html>approved</html>", ConsumePlanRunID: "run_old"}
	if _, err := s.SaveVersion(id, version); !errors.Is(err, engine.ErrPlanStale) {
		t.Fatalf("stale commit error: %v", err)
	}
	state, err := s.LoadState(id)
	noErr(t, err)
	if state.Current != nil || !state.PendingPlan.MatchesRun(plan.RunID) {
		t.Fatalf("stale commit changed the project: %+v", state)
	}
	version.ConsumePlanRunID = plan.RunID
	n, err := s.SaveVersion(id, version)
	noErr(t, err)
	state, err = s.LoadState(id)
	noErr(t, err)
	if n != 1 || state.Current == nil || state.Current.Code != version.Code || state.PendingPlan != nil {
		t.Fatalf("approved commit: n=%d state=%+v", n, state)
	}
}

func TestPendingPlanPersistsAcrossReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.db")
	s, err := Open(path)
	noErr(t, err)
	id, err := s.CreateProject("计划")
	noErr(t, err)
	plan := &engine.PendingPlan{RunID: "run_1", OriginalMessage: "做清单",
		Route:       engine.Route{Route: "new_app", Instruction: "做清单"},
		Spec:        engine.Spec{AppName: "清单", Features: []engine.Feature{{ID: "F1", Title: "添加"}}, AcceptanceChecks: []engine.Check{}},
		PlainChecks: []string{"在浏览器验证：首屏正常加载且没有报错"}, CreatedAt: time.Unix(1, 0).UTC()}
	noErr(t, s.SetPendingPlan(id, plan))
	noErr(t, s.Close())

	s, err = Open(path)
	noErr(t, err)
	defer s.Close()
	state, err := s.LoadState(id)
	noErr(t, err)
	if !reflect.DeepEqual(state.PendingPlan, plan) {
		t.Fatalf("pending plan %+v, want %+v", state.PendingPlan, plan)
	}
	noErr(t, s.SetPendingPlan(id, nil))
	if state, _ := s.LoadState(id); state.PendingPlan != nil {
		t.Fatalf("cleared plan %+v", state.PendingPlan)
	}
	if err := s.SetPendingPlan("p_missing", plan); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("missing project: %v", err)
	}

	mem := memstore.New()
	memID, err := mem.CreateProject("计划")
	noErr(t, err)
	noErr(t, mem.SetPendingPlan(memID, plan))
	memState, err := mem.LoadState(memID)
	noErr(t, err)
	if !reflect.DeepEqual(memState.PendingPlan, plan) {
		t.Fatalf("memstore plan %+v", memState.PendingPlan)
	}
}

func TestMigrateAddsPendingPlanAndScreenshotTable(t *testing.T) {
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
		INSERT INTO projects VALUES ('p_old', 'o', 'old', NULL, 0, 0, 'null', 1, 1);
		INSERT INTO versions VALUES ('p_old', 1, '<html></html>', '{}', '{}', X'89504E47', '[0,0,0,0,0,0]', 0, 0, 0, 'new_app', 'm', 1);`)
	noErr(t, err)
	noErr(t, raw.Close())

	s, err := Open(path)
	noErr(t, err)
	defer s.Close()
	state, err := s.LoadState("p_old")
	noErr(t, err)
	if state.PendingPlan != nil {
		t.Fatalf("migrated plan %+v", state.PendingPlan)
	}
	png, err := s.VersionScreenshot("p_old", 1, "d1280")
	noErr(t, err)
	if !bytes.Equal(png, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("legacy screenshot %x", png)
	}
	if _, err := s.VersionScreenshot("p_old", 1, "m375"); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("legacy mobile screenshot: %v", err)
	}
	viewports, err := s.VersionScreenshots("p_old", 1)
	noErr(t, err)
	if !reflect.DeepEqual(viewports, []string{"d1280"}) {
		t.Fatalf("legacy viewports %v", viewports)
	}
}

func TestDualViewportScreenshots(t *testing.T) {
	s := openTest(t)
	id, err := s.CreateProject("截图")
	noErr(t, err)
	desktop, mobile := []byte("desktop-png"), []byte("mobile-png")
	lint := []engine.LintIssue{{Rule: "L3", Severity: "error", Viewport: "m375", Message: "对比度过低",
		Rect: &engine.LintRect{X: 1, Y: 2, W: 3, H: 4}}}
	n, err := s.SaveVersion(id, engine.Version{Code: "<html></html>", Report: engine.Report{
		Lint: lint, Screenshots: map[string][]byte{"d1280": desktop, "m375": mobile}}})
	noErr(t, err)

	for viewport, want := range map[string][]byte{"d1280": desktop, "m375": mobile} {
		got, err := s.VersionScreenshot(id, n, viewport)
		noErr(t, err)
		if !bytes.Equal(got, want) {
			t.Fatalf("%s screenshot %q", viewport, got)
		}
	}
	v, err := s.Version(id, n)
	noErr(t, err)
	if !bytes.Equal(v.Report.Screenshot, desktop) || !reflect.DeepEqual(v.Report.Lint, lint) {
		t.Fatalf("legacy column %q, lint %+v", v.Report.Screenshot, v.Report.Lint)
	}
	metas, err := s.Versions(id)
	noErr(t, err)
	if !metas[0].HasScreenshot {
		t.Fatal("has_screenshot false with a desktop screenshot")
	}
	viewports, err := s.VersionScreenshots(id, n)
	noErr(t, err)
	if !reflect.DeepEqual(viewports, []string{"d1280", "m375"}) {
		t.Fatalf("viewports %v", viewports)
	}

	restored, err := s.RestoreVersion(id, n)
	noErr(t, err)
	if got, err := s.VersionScreenshot(id, restored, "m375"); err != nil || !bytes.Equal(got, mobile) {
		t.Fatalf("restored mobile screenshot %q, %v", got, err)
	}

	// A version with only a mobile screenshot still serves it and keeps the legacy column empty.
	mobileOnly, err := s.SaveVersion(id, engine.Version{Code: "<html></html>", Report: engine.Report{Screenshots: map[string][]byte{"m375": mobile}}})
	noErr(t, err)
	if _, err := s.VersionScreenshot(id, mobileOnly, "d1280"); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("missing desktop: %v", err)
	}
	if viewports, _ := s.VersionScreenshots(id, mobileOnly); !reflect.DeepEqual(viewports, []string{"m375"}) {
		t.Fatalf("mobile-only viewports %v", viewports)
	}

	noErr(t, s.DeleteProject(id))
	var rows int
	noErr(t, s.db.QueryRow("SELECT count(*) FROM version_screenshots WHERE project_id = ?", id).Scan(&rows))
	if rows != 0 {
		t.Fatalf("%d screenshots outlived their project", rows)
	}

	mem := memstore.New()
	memID, err := mem.CreateProject("截图")
	noErr(t, err)
	memN, err := mem.SaveVersion(memID, engine.Version{Report: engine.Report{Screenshots: map[string][]byte{"m375": mobile}}})
	noErr(t, err)
	memV, err := mem.Version(memID, memN)
	noErr(t, err)
	if !bytes.Equal(memV.Report.Screenshots["m375"], mobile) {
		t.Fatalf("memstore screenshots %+v", memV.Report.Screenshots)
	}
}

func TestUpdatePendingPlanAtomicAndStaleGuard(t *testing.T) {
	run := func(t *testing.T, s interface {
		engine.Store
		engine.PendingPlanStore
		engine.PendingPlanUpdater
	}) {
		t.Helper()
		id, err := s.CreateProject("plan-update")
		noErr(t, err)

		// Updating when no pending plan exists returns ErrPlanStale.
		if err := s.UpdatePendingPlan(id, "run_1", func(pp *engine.PendingPlan) bool { return true }); !errors.Is(err, engine.ErrPlanStale) {
			t.Fatalf("nil plan update err = %v, want ErrPlanStale", err)
		}

		noErr(t, s.SetPendingPlan(id, &engine.PendingPlan{RunID: "run_1", ConceptsStatus: "pending"}))

		// Stale runID returns ErrPlanStale without mutating.
		if err := s.UpdatePendingPlan(id, "run_old", func(pp *engine.PendingPlan) bool {
			pp.ConceptsStatus = "corrupted"
			return true
		}); !errors.Is(err, engine.ErrPlanStale) {
			t.Fatalf("stale run update err = %v, want ErrPlanStale", err)
		}

		// Matching runID updates atomically and omits ImagePrompt from JSON persistence.
		noErr(t, s.UpdatePendingPlan(id, "run_1", func(pp *engine.PendingPlan) bool {
			pp.ConceptsStatus = "ready"
			pp.Concepts = []engine.PlanConcept{{
				ID:             "c1",
				Name:           "方案一",
				StyleDirection: "清晰卡片",
				ImagePrompt:    "secret prompt never serialized",
				ImageStatus:    "pending",
			}}
			return true
		}))

		state, err := s.LoadState(id)
		noErr(t, err)
		if state.PendingPlan == nil || state.PendingPlan.ConceptsStatus != "ready" || len(state.PendingPlan.Concepts) != 1 ||
			state.PendingPlan.Concepts[0].ImagePrompt != "" {
			t.Fatalf("unexpected persisted plan: %+v", state.PendingPlan)
		}

		// Returning false skips writing.
		noErr(t, s.UpdatePendingPlan(id, "run_1", func(pp *engine.PendingPlan) bool {
			pp.ConceptsStatus = "ignored"
			return false
		}))
		state, err = s.LoadState(id)
		noErr(t, err)
		if state.PendingPlan.ConceptsStatus != "ready" {
			t.Fatalf("mutate=false unexpectedly wrote: %+v", state.PendingPlan)
		}
	}

	t.Run("sqlite", func(t *testing.T) {
		s := openTest(t)
		run(t, s)
	})
	t.Run("memstore", func(t *testing.T) {
		run(t, memstore.New())
	})
}

func TestRecoverRunsReconcilesPendingVisuals(t *testing.T) {
	s := openTest(t)

	// Project 1: ConceptsStatus == "pending" (ideator interrupted mid-flight).
	p1, err := s.CreateProject("ideator-interrupted")
	noErr(t, err)
	noErr(t, s.SetPendingPlan(p1, &engine.PendingPlan{
		RunID:          "run_aaaa1111",
		ConceptsStatus: "pending",
	}))

	// Project 2: ConceptsStatus == "ready", mixed image statuses (ready, pending, disabled).
	p2, err := s.CreateProject("images-interrupted")
	noErr(t, err)
	noErr(t, s.SetPendingPlan(p2, &engine.PendingPlan{
		RunID:          "run_bbbb2222",
		ConceptsStatus: "ready",
		Concepts: []engine.PlanConcept{
			{ID: "c1", Name: "一", ImageStatus: "ready", ImageURL: "/api/projects/" + p2 + "/plans/run_bbbb2222/concepts/c1/image"},
			{ID: "c2", Name: "二", ImageStatus: "pending"},
			{ID: "c3", Name: "三", ImageStatus: "disabled"},
		},
	}))

	noErr(t, s.RecoverRuns())

	st1, err := s.LoadState(p1)
	noErr(t, err)
	if st1.PendingPlan == nil || st1.PendingPlan.ConceptsStatus != "failed" {
		t.Fatalf("p1 pending plan = %+v, want concepts_status=failed", st1.PendingPlan)
	}
	ev1, err := s.ListEventsAfter(p1, 0)
	noErr(t, err)
	if len(ev1) != 1 || ev1[0].Type != events.Custom || !strings.Contains(string(ev1[0].Payload), `"concepts_failed"`) {
		t.Fatalf("p1 recovery events = %+v, want single concepts_failed", ev1)
	}

	st2, err := s.LoadState(p2)
	noErr(t, err)
	if st2.PendingPlan == nil || st2.PendingPlan.ConceptsStatus != "ready" || len(st2.PendingPlan.Concepts) != 3 {
		t.Fatalf("p2 pending plan = %+v", st2.PendingPlan)
	}
	if st2.PendingPlan.Concepts[0].ImageStatus != "ready" ||
		st2.PendingPlan.Concepts[1].ImageStatus != "failed" ||
		st2.PendingPlan.Concepts[2].ImageStatus != "disabled" {
		t.Fatalf("p2 concept image statuses = %+v, want [ready, failed, disabled]", st2.PendingPlan.Concepts)
	}
	ev2, err := s.ListEventsAfter(p2, 0)
	noErr(t, err)
	if len(ev2) != 1 || ev2[0].Type != events.Custom || !strings.Contains(string(ev2[0].Payload), `"concept_image_failed"`) || !strings.Contains(string(ev2[0].Payload), `"c2"`) {
		t.Fatalf("p2 recovery events = %+v, want single concept_image_failed for c2", ev2)
	}
}

func TestUpdatePendingPlanWithEventsAtomic(t *testing.T) {
	s := openTest(t)
	id, err := s.CreateProject("atomic-plan-event")
	noErr(t, err)
	noErr(t, s.SetPendingPlan(id, &engine.PendingPlan{RunID: "run_1", ConceptsStatus: "pending"}))

	// Invalid event payload must roll back the pending_plan_json update too.
	_, err = s.UpdatePendingPlanWithEvents(id, "run_1", func(pp *engine.PendingPlan) ([]events.Event, bool) {
		pp.ConceptsStatus = "failed"
		return []events.Event{{
			ProjectID: id,
			RunID:     "run_1",
			TS:        time.Now().UTC().Format(time.RFC3339Nano),
			Type:      events.Custom,
			Agent:     "planner",
			Payload:   json.RawMessage(`{invalid-json`),
		}}, true
	})
	if err == nil {
		t.Fatal("expected error for invalid event JSON")
	}
	state, err := s.LoadState(id)
	noErr(t, err)
	if state.PendingPlan == nil || state.PendingPlan.ConceptsStatus != "pending" {
		t.Fatalf("rolled-back pending plan mutated: %+v", state.PendingPlan)
	}
}
