package sqlitestore

import (
	"database/sql"
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"appkitchen/engine"
)

func TestReactSchemaMigrationPreservesLegacyAndNewVersions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	legacy, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	oldSchema := schema
	for _, definition := range []string{"engine TEXT", "files_json TEXT", "compile_ms_json TEXT", "publish_code TEXT"} {
		start := strings.Index(oldSchema, "    "+definition)
		end := start + strings.IndexByte(oldSchema[start:], '\n') + 1
		oldSchema = oldSchema[:start] + oldSchema[end:]
	}
	if _, err := legacy.Exec(oldSchema + `
		INSERT INTO projects(id, owner, name, created_at, updated_at) VALUES ('old', 'owner', 'old', 1, 1);
		INSERT INTO versions(project_id, n, code, spec_json, report_json, score_json, flagged,
			unverified, parent_n, route, source_message, created_at)
		VALUES ('old', 1, '<html>legacy</html>', '{}', '{}', '[0,0,0,0,0,0]', 0, 0, 0, 'new_app', 'test', 1);
	`); err != nil {
		_ = legacy.Close()
		t.Fatal(err)
	}
	if err := legacy.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	legacyState, err := s.LoadState("old")
	if err != nil || legacyState.Engine != engine.EngineVanilla || legacyState.Current == nil ||
		legacyState.Current.Files != nil || legacyState.Current.CompileMS != nil || legacyState.Current.Code != "<html>legacy</html>" {
		t.Fatalf("legacy: %+v, %v", legacyState, err)
	}
	legacyMeta, err := s.Versions("old")
	if err != nil || len(legacyMeta) != 1 || legacyMeta[0].FileCount != 0 || legacyMeta[0].CompileMS != nil {
		t.Fatalf("legacy metadata: %+v, %v", legacyMeta, err)
	}
	id, err := s.CreateProjectWithEngine("owner", "React", engine.EngineReact)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"src/main.tsx": "entry", "src/App.tsx": "first"}
	timing := engine.CompileMS{ESBuild: 15, Tailwind: 4, Total: 19}
	n, err := s.SaveVersion(id, engine.Version{Code: "dev html", Files: files, CompileMS: &timing})
	if err != nil || n != 1 {
		t.Fatalf("save v1: %d, %v", n, err)
	}
	if err := s.SetPublishCode(id, n, "prod html"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveVersion(id, engine.Version{Code: "other", Files: map[string]string{"src/App.tsx": "second"}}); err != nil {
		t.Fatal(err)
	}
	restored, err := s.RestoreVersion(id, n)
	if err != nil || restored != 3 {
		t.Fatalf("restore v1: %d, %v", restored, err)
	}
	clone, err := s.CloneProject(id, "owner", "React copy")
	if err != nil {
		t.Fatal(err)
	}
	// A second Open exercises idempotency on an actual database file.
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	for _, project := range []string{id, clone} {
		state, err := reopened.LoadState(project)
		if err != nil || state.Engine != engine.EngineReact || state.Current == nil ||
			!maps.Equal(state.Current.Files, files) || state.Current.CompileMS == nil || *state.Current.CompileMS != timing {
			t.Fatalf("project %s: %+v, %v", project, state, err)
		}
		meta, err := reopened.Versions(project)
		if err != nil || len(meta) == 0 || meta[0].FileCount != len(files) || meta[0].CompileMS == nil || *meta[0].CompileMS != timing {
			t.Fatalf("metadata: %+v, %v", meta, err)
		}
		if code, err := reopened.PublishCode(project, state.Current.N); err != nil || code != "" {
			t.Fatalf("production HTML copied to new version: %q, %v", code, err)
		}
	}
	if code, err := reopened.PublishCode(id, 1); err != nil || code != "prod html" {
		t.Fatalf("published code: %q, %v", code, err)
	}
}
