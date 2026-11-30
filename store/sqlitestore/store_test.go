package sqlitestore

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"appkitchen/engine"
	"appkitchen/engine/events"
)

func must[T any](t *testing.T, result T, err error) T {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func requireOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestPersistenceRestoreAndClone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "AppKitchen ?#.db")
	s, err := Open(path)
	requireOK(t, err)
	t.Cleanup(func() { _ = s.Close() })
	var mode string
	requireOK(t, s.db.QueryRow("PRAGMA journal_mode").Scan(&mode))
	var busy int
	requireOK(t, s.db.QueryRow("PRAGMA busy_timeout").Scan(&busy))
	if mode != "wal" || busy != 5000 {
		t.Fatalf("journal_mode=%q busy_timeout=%d", mode, busy)
	}
	id, err := s.CreateOwnedProject("alice", "原项目")
	requireOK(t, err)
	v1 := engine.Version{
		Code: "<html>第一版</html>", Spec: engine.Spec{AppName: "第一版", AcceptanceChecks: []engine.Check{{ID: "A1"}}},
		Report: engine.Report{Checks: []engine.CheckReport{{ID: "A1", Pass: true}}, MS: 7, Screenshot: []byte{1, 2, 3}},
		Score:  engine.Score{1, 1}, Route: "new_app", SourceMessage: "新建",
	}
	v1.Spec.Changelog = []engine.Change{{Version: 1, Route: "new_app", Change: "新建"}}
	n, err := s.SaveVersion(id, v1)
	if must(t, n, err) != 1 {
		t.Fatalf("first version: %d", n)
	}
	n, err = s.SaveVersion(id, engine.Version{Code: "<html>第二版</html>", Spec: engine.Spec{AppName: "第二版"}, ParentN: 1})
	if must(t, n, err) != 2 {
		t.Fatalf("second version: %d", n)
	}
	requireOK(t, s.MarkClarifyUsed(id))
	requireOK(t, s.SetPendingClarify(id, &engine.PendingClarify{RunID: "r0", Defaults: map[string]int{"q1": 1}}))
	for i := 0; i < 5; i++ {
		requireOK(t, s.SaveTurn(id, engine.Turn{RunID: fmt.Sprint(i)}))
	}
	for i := int64(1); i <= 3; i++ {
		seq, err := s.AppendEvent(events.Event{ProjectID: id, RunID: "r0", Type: events.Custom, Payload: json.RawMessage(`{"step":1}`)})
		if must(t, seq, err) != i {
			t.Fatalf("event seq = %d, want %d", seq, i)
		}
	}
	app := "dev_" + id
	row, err := s.Add(app, "zebra", engine.Record{"id": "spoof", "precise": json.Number("9007199254740993")})
	requireOK(t, err)
	_, err = s.Add(app, "alpha", nil)
	requireOK(t, err)
	_, err = s.Add("other", "other_collection", nil)
	requireOK(t, err)
	slug, version, err := s.Publish(id, 2)
	requireOK(t, err)
	if slug == "" || version != 2 {
		t.Fatalf("publication: %q v%d", slug, version)
	}
	requireOK(t, s.Close())

	reopened, err := Open(path)
	requireOK(t, err)
	s = reopened
	state, err := s.LoadState(id)
	requireOK(t, err)
	if state.Current == nil || state.Current.N != 2 || state.Spec.AppName != "第二版" || !state.ClarifyUsed ||
		state.PendingClarify.Defaults["q1"] != 1 || len(state.RecentTurns) != 3 || state.RecentTurns[0].RunID != "2" {
		t.Fatalf("reopened state: %+v", state)
	}
	history, err := s.ListEventsAfter(id, 1)
	requireOK(t, err)
	if len(history) != 2 || history[0].Seq != 2 || history[1].Seq != 3 || string(history[1].Payload) != `{"step":1}` {
		t.Fatalf("reopened event history: %+v", history)
	}
	v, err := s.RestoreVersion(id, 1)
	if must(t, v, err) != 3 {
		t.Fatalf("restored version: %d", v)
	}
	state, err = s.LoadState(id)
	requireOK(t, err)
	current := state.Current
	wantSpec := v1.Spec
	wantSpec.Changelog = append(append([]engine.Change(nil), v1.Spec.Changelog...),
		engine.Change{Version: 3, Route: "restore", Change: "恢复自 v1"})
	if current.N != 3 || current.ParentN != 1 || current.Route != "restore" || current.Code != v1.Code ||
		!reflect.DeepEqual(state.Spec, wantSpec) || !reflect.DeepEqual(current.Report, v1.Report) || current.Score != v1.Score {
		t.Fatalf("restored state: %+v", current)
	}
	version1, err := s.Version(id, 1)
	if !reflect.DeepEqual(must(t, version1, err).Spec, v1.Spec) {
		t.Fatalf("restore changed v1 spec: %+v", version1.Spec)
	}
	version2, err := s.Version(id, 2)
	if must(t, version2, err).Spec.AppName != "第二版" {
		t.Fatalf("restore changed v2: %+v", version2)
	}
	project, err := s.PublishedProject(slug)
	if must(t, project, err).PublishedVersionN != 2 || project.Owner != "alice" {
		t.Fatalf("restore changed publication: %+v", project)
	}
	colls, err := s.Collections(app)
	if !reflect.DeepEqual(must(t, colls, err), []string{"alpha", "zebra"}) {
		t.Fatalf("collections: %v", colls)
	}
	records, err := s.List(app, "zebra")
	if len(must(t, records, err)) != 1 || !reflect.DeepEqual(row, records[0]) ||
		row["id"] == "spoof" || row["precise"] != json.Number("9007199254740993") {
		t.Fatalf("records after restore: %v", records)
	}
	cloned, err := s.CloneProject(id, "bob", "副本")
	requireOK(t, err)
	cloneState, err := s.LoadState(cloned)
	requireOK(t, err)
	clone, err := s.Project(cloned)
	requireOK(t, err)
	cloneColls, err := s.Collections("dev_" + cloned)
	requireOK(t, err)
	cloneSpec := version2.Spec
	cloneSpec.Changelog = []engine.Change{{Version: 1, Route: "clone", Change: "复制自 v2"}}
	if clone.Owner != "bob" || clone.Name != "副本" || clone.PublishSlug != "" || cloneState.Current.N != 1 ||
		cloneState.Current.Code != version2.Code || !reflect.DeepEqual(cloneState.Spec, cloneSpec) || len(cloneColls) != 0 ||
		cloneState.ClarifyUsed || cloneState.PendingClarify != nil || len(cloneState.RecentTurns) != 0 {
		t.Fatalf("clone %+v state %+v collections %v", clone, cloneState, cloneColls)
	}
	requireOK(t, s.Unpublish(id))
	if _, err := s.CloneProject(id, "bob", "private"); !errors.Is(err, ErrProjectPrivate) {
		t.Fatalf("direct non-owner clone after unpublish: %v", err)
	}
}

func TestConcurrentVersionAndEventSequences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.db")
	first, err := Open(path)
	requireOK(t, err)
	defer first.Close()
	second, err := Open(path)
	requireOK(t, err)
	defer second.Close()
	id, err := first.CreateProject("parallel")
	requireOK(t, err)

	var wg sync.WaitGroup
	const count = 24
	errs := make(chan error, count)
	for i := 0; i < count; i++ {
		s := []*Store{first, second}[i%2]
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, vErr := s.SaveVersion(id, engine.Version{Code: "<html></html>"})
			_, eErr := s.AppendEvent(events.Event{ProjectID: id, Type: events.Custom})
			errs <- errors.Join(vErr, eErr)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		requireOK(t, err)
	}
	history, err := first.ListEventsAfter(id, 0)
	requireOK(t, err)
	versions, err := first.Versions(id)
	requireOK(t, err)
	if len(history) != count || len(versions) != count {
		t.Fatalf("got %d events and %d versions", len(history), len(versions))
	}
	for i := range history {
		if history[i].Seq != int64(i+1) || versions[i].N != count-i {
			t.Fatalf("index %d: seq=%d version=%d", i, history[i].Seq, versions[i].N)
		}
	}
}

func TestRecordGuardAndPrefixCleanup(t *testing.T) {
	s, err := Open(":memory:")
	requireOK(t, err)
	defer s.Close()
	const app = "verify_run_123-A1"
	row, err := s.Add(app, "records", engine.Record{"label": "original"})
	requireOK(t, err)
	id := row["id"].(string)
	updated, err := s.Update(app, "records", id, engine.Record{"id": "fake", "created_at": "fake", "label": "updated"})
	requireOK(t, err)
	if updated["id"] != id || updated["created_at"] != row["created_at"] || updated["label"] != "updated" {
		t.Fatalf("merged record: %+v", updated)
	}
	_, err = s.Update(app, "records", id, engine.Record{"too_big": strings.Repeat("x", engine.MaxRecordBytes)})
	if !errors.Is(err, engine.ErrRecordTooLarge) {
		t.Fatalf("large update: %v", err)
	}
	rows, err := s.List(app, "records")
	if !reflect.DeepEqual(must(t, rows, err), []engine.Record{updated}) {
		t.Fatalf("failed update modified records: %+v", rows)
	}
	_, err = s.Add("verifyXrun_123-A1", "records", nil)
	requireOK(t, err)
	requireOK(t, s.DeletePrefix("verify_run_123"))
	rows, err = s.List(app, "records")
	if len(must(t, rows, err)) != 0 {
		t.Fatalf("prefix cleanup left %+v", rows)
	}
	rows, err = s.List("verifyXrun_123-A1", "records")
	if len(must(t, rows, err)) != 1 {
		t.Fatalf("prefix cleanup affected another namespace: %+v", rows)
	}
}

func TestReplaceDeletesMissingKeys(t *testing.T) {
	s, err := Open(":memory:")
	requireOK(t, err)
	defer s.Close()
	row, err := s.Add("dev_p", "items", engine.Record{"name": "a", "tag": "x", "n": 1})
	requireOK(t, err)
	id := row["id"].(string)
	replaced, err := s.Replace("dev_p", "items", id, engine.Record{"id": "fake", "created_at": "fake", "updated_at": "fake", "name": "b", "note": nil})
	requireOK(t, err)
	if replaced["id"] != id || replaced["created_at"] != row["created_at"] || replaced["updated_at"] == "fake" ||
		replaced["name"] != "b" || replaced["note"] != nil || len(replaced) != 5 {
		t.Fatalf("replaced record: %+v", replaced)
	}
	if _, ok := replaced["tag"]; ok {
		t.Fatalf("replace kept a removed key: %+v", replaced)
	}
	rows, err := s.List("dev_p", "items")
	if !reflect.DeepEqual(must(t, rows, err), []engine.Record{replaced}) {
		t.Fatalf("stored rows: %+v", rows)
	}
	if _, err := s.Replace("dev_p", "items", "r_missing", engine.Record{}); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("missing record: %v", err)
	}
}
