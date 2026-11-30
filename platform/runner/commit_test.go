package runner

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/orchestrator"
	"appkitchen/store/sqlitestore"
)

type commitBuilder struct {
	proceed <-chan struct{}
	result  chan<- error
}

func (b commitBuilder) RunTurn(ctx context.Context, in orchestrator.RunInput) (orchestrator.RunResult, error) {
	<-b.proceed
	t := ctx.Value(turnKey{}).(*turn)
	store := turnStore{Store: t.runner.store, turn: t}
	n, err := store.SaveVersion(in.ProjectID, engine.Version{Code: "late output", ParentN: 1})
	b.result <- err
	return orchestrator.RunResult{Version: n}, err
}

func TestStopBeforeCommitPreservesCurrentVersion(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id, err := db.CreateProject("cancel commit")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveVersion(id, engine.Version{Code: "existing version"}); err != nil {
		t.Fatal(err)
	}

	proceed, result := make(chan struct{}), make(chan error, 1)
	r, err := New(db, commitBuilder{proceed, result})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := r.Close(ctx); err != nil {
			t.Error(err)
		}
	}()
	_, err = r.Start(orchestrator.RunInput{ProjectID: id})
	if err != nil {
		close(proceed)
		t.Fatal(err)
	}
	stopped := r.Stop(id)
	close(proceed)
	if !stopped {
		t.Fatal("stop did not find active builder")
	}
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("late SaveVersion = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled builder did not return")
	}
	state, err := db.LoadState(id)
	if err != nil || state.Current == nil || state.Current.N != 1 || state.Current.Code != "existing version" {
		t.Fatalf("Current after stop: %+v, %v", state.Current, err)
	}
}

// A Stop that arrives after the commit point cancels the rest of the run (the summary) but the
// run still finishes as done with its committed version, never as stopped or failed.
func TestStopAfterCommitFinishesDone(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id, err := db.CreateProject("stop after commit")
	if err != nil {
		t.Fatal(err)
	}
	committed, release := make(chan int, 1), make(chan struct{})
	r, err := New(db, builderFunc(func(ctx context.Context, in orchestrator.RunInput) (orchestrator.RunResult, error) {
		t := ctx.Value(turnKey{}).(*turn)
		store := turnStore{Store: t.runner.store, turn: t}
		n, err := store.SaveVersion(in.ProjectID, engine.Version{
			Code: "<html>committed</html>",
			Seed: map[string][]engine.Record{"tasks": {{"id": "seed_tasks_1", "title": "demo"}}},
		})
		if err != nil {
			return orchestrator.RunResult{}, err
		}
		committed <- n
		<-release
		<-ctx.Done() // The summary step observes the Stop.
		return orchestrator.RunResult{Version: n}, ctx.Err()
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = r.Close(ctx)
	}()
	if _, err := r.Start(orchestrator.RunInput{ProjectID: id}); err != nil {
		t.Fatal(err)
	}
	n := <-committed
	if !r.Stop(id) {
		t.Fatal("stop did not reach the running summary")
	}
	close(release)
	items, err := db.ListWithOrigin("dev_"+id, "tasks")
	if err != nil || len(items) != 1 || items[0]["id"] != "seed_tasks_1" || items[0]["_origin"] != "seed" {
		t.Fatalf("v1 commit did not seed data: %+v, %v", items, err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for r.Active(id) != nil {
		if time.Now().After(deadline) {
			t.Fatal("run did not finish")
		}
		time.Sleep(5 * time.Millisecond)
	}
	list, err := db.ListEventsAfter(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	last := list[len(list)-1]
	var payload map[string]any
	_ = json.Unmarshal(last.Payload, &payload)
	if last.Type != events.RunFinished || payload["status"] != "done" || payload["version"] != float64(n) {
		t.Fatalf("terminal after Stop-at-commit: %s %s", last.Type, last.Payload)
	}
	if state, err := db.LoadState(id); err != nil || state.Current == nil || state.Current.N != n {
		t.Fatalf("state %+v, %v", state.Current, err)
	}
}

type builderFunc func(context.Context, orchestrator.RunInput) (orchestrator.RunResult, error)

func (b builderFunc) RunTurn(ctx context.Context, in orchestrator.RunInput) (orchestrator.RunResult, error) {
	return b(ctx, in)
}
