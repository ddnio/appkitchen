package memstore

import (
	"errors"
	"reflect"
	"testing"

	"appkitchen/engine"
)

func TestRestoreCopiesVersionSpec(t *testing.T) {
	s := New()
	id, err := s.CreateProject("test")
	if err != nil {
		t.Fatal(err)
	}
	old := engine.Version{Code: "first", Spec: engine.Spec{AppName: "初版", TestIDs: map[string]engine.TestID{"first-id": {Desc: "初版元素"}}}}
	next := engine.Version{Code: "second", Spec: engine.Spec{AppName: "二版", TestIDs: map[string]engine.TestID{"other-id": {Desc: "二版元素"}}}}
	for _, v := range []engine.Version{old, next} {
		if _, err := s.SaveVersion(id, v); err != nil {
			t.Fatal(err)
		}
	}
	latest, err := s.RestoreVersion(id, 1)
	if err != nil || latest != 3 {
		t.Fatalf("restore %d, %v", latest, err)
	}
	state, err := s.LoadState(id)
	if err != nil || state.Current.N != 3 || state.Current.Code != "first" || !reflect.DeepEqual(state.Spec, old.Spec) {
		t.Fatalf("invalid restored state %+v, %v", state, err)
	}
	state.Spec.TestIDs["first-id"] = engine.TestID{Desc: "modified caller state"}
	restored, err := s.Version(id, 3)
	if err != nil || !reflect.DeepEqual(restored.Spec, old.Spec) {
		t.Fatalf("snapshot changed: %+v, %v", restored, err)
	}
	second, err := s.Version(id, 2)
	if err != nil || second.Code != "second" || !reflect.DeepEqual(second.Spec, next.Spec) {
		t.Fatalf("previous changed: %+v, %v", second, err)
	}
}

func TestReplaceDeletesMissingKeys(t *testing.T) {
	db := NewDB()
	row, err := db.Add("dev_p", "items", engine.Record{"name": "a", "tag": "x"})
	if err != nil {
		t.Fatal(err)
	}
	id := row["id"].(string)
	replaced, err := db.Replace("dev_p", "items", id, engine.Record{"id": "fake", "created_at": "fake", "name": "b"})
	if err != nil {
		t.Fatal(err)
	}
	if replaced["id"] != id || replaced["created_at"] != row["created_at"] || replaced["name"] != "b" || len(replaced) != 4 {
		t.Fatalf("replaced record: %+v", replaced)
	}
	rows, _ := db.List("dev_p", "items")
	if !reflect.DeepEqual(rows, []engine.Record{replaced}) {
		t.Fatalf("stored rows: %+v", rows)
	}
	if _, err := db.Replace("dev_p", "items", "r_missing", engine.Record{}); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("missing record: %v", err)
	}
}
