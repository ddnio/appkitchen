package runner_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"appkitchen/engine/events"
	"appkitchen/engine/orchestrator"
	"appkitchen/platform/runner"
	"appkitchen/store/sqlitestore"
)

// slowStore blocks BeginRun of one project until released.
type slowStore struct {
	*sqlitestore.Store
	slow       string
	afterStart bool
	entered    chan struct{}
	release    chan struct{}
	once       sync.Once
}

func (s *slowStore) hold(projectID string) {
	if projectID != s.slow {
		return
	}
	s.once.Do(func() { close(s.entered) })
	<-s.release
}

func (s *slowStore) BeginRun(e events.Event, at time.Time) (bool, error) {
	if !s.afterStart {
		s.hold(e.ProjectID)
	}
	started, err := s.Store.BeginRun(e, at)
	if s.afterStart && started && err == nil {
		s.hold(e.ProjectID)
	}
	return started, err
}

func TestSlowProjectDoesNotBlockOthers(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	slowID, err := db.CreateProject("slow")
	if err != nil {
		t.Fatal(err)
	}
	fastID, err := db.CreateProject("fast")
	if err != nil {
		t.Fatal(err)
	}
	store := &slowStore{Store: db, slow: slowID, entered: make(chan struct{}), release: make(chan struct{})}
	r, err := runner.New(store, builderFunc(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		<-ctx.Done()
		return orchestrator.RunResult{}, ctx.Err()
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)

	slowStarted := make(chan error, 1)
	go func() {
		_, err := r.Start(orchestrator.RunInput{ProjectID: slowID})
		slowStarted <- err
	}()
	await(t, store.entered)

	// While the slow project's BeginRun is stuck in the store, unrelated projects proceed.
	done := make(chan error, 1)
	go func() {
		if _, err := r.Start(orchestrator.RunInput{ProjectID: fastID}); err != nil {
			done <- err
			return
		}
		r.Stop(fastID)
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a slow project's admission blocked an unrelated project")
	}
	if r.Active(slowID) != nil {
		t.Fatal("slow project registered before BeginRun returned")
	}
	// The same project is still serialized: an idle mutation waits for the pending start.
	mutated := make(chan error, 1)
	go func() { mutated <- r.WhileIdle(slowID, func() error { return nil }) }()
	select {
	case err := <-mutated:
		t.Fatalf("WhileIdle overtook the pending start: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	close(store.release)
	if err := await(t, slowStarted); err != nil {
		t.Fatal(err)
	}
	if err := await(t, mutated); !errors.Is(err, runner.ErrRunActive) {
		t.Fatalf("WhileIdle during the slow run = %v", err)
	}
	r.Stop(slowID)
}

func TestWhileIdleIsPerProject(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a, _ := db.CreateProject("a")
	b, _ := db.CreateProject("b")
	r, err := runner.New(db, builderFunc(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		return orchestrator.RunResult{Status: "done"}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)
	inside, release := make(chan struct{}), make(chan struct{})
	held := make(chan error, 1)
	go func() {
		held <- r.WhileIdle(a, func() error {
			close(inside)
			<-release
			return nil
		})
	}()
	await(t, inside)
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for range 10 {
		wg.Add(2)
		go func() { defer wg.Done(); errs <- r.WhileIdle(b, func() error { return nil }) }()
		go func() {
			defer wg.Done()
			if _, err := r.Start(orchestrator.RunInput{ProjectID: b}); err != nil && !errors.Is(err, runner.ErrRunActive) {
				errs <- err
			}
		}()
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("project b waited for project a's idle mutation")
	}
	close(errs)
	for err := range errs {
		if err != nil && !errors.Is(err, runner.ErrRunActive) {
			t.Fatal(err)
		}
	}
	close(release)
	if err := await(t, held); err != nil {
		t.Fatal(err)
	}
}

func TestStopWaitsForDurableStartToRegister(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id, err := db.CreateProject("stop during admission")
	if err != nil {
		t.Fatal(err)
	}
	store := &slowStore{Store: db, slow: id, afterStart: true, entered: make(chan struct{}), release: make(chan struct{})}
	r, err := runner.New(store, builderFunc(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		<-ctx.Done()
		return orchestrator.RunResult{}, ctx.Err()
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)
	release := sync.OnceFunc(func() { close(store.release) })
	defer release()

	started := make(chan error, 1)
	go func() {
		_, err := r.Start(orchestrator.RunInput{ProjectID: id})
		started <- err
	}()
	await(t, store.entered)
	history, err := db.ListEventsAfter(id, 0)
	if err != nil || len(history) != 1 || history[0].Type != events.RunStarted || r.Active(id) != nil {
		t.Fatalf("expected a durable start pending registration: %+v, %v", history, err)
	}

	stopped := make(chan bool, 1)
	go func() { stopped <- r.Stop(id) }()
	select {
	case ok := <-stopped:
		t.Fatalf("Stop overtook registration: %v", ok)
	case <-time.After(50 * time.Millisecond):
	}
	release()
	if err := await(t, started); err != nil {
		t.Fatal(err)
	}
	if !await(t, stopped) {
		t.Fatal("Stop missed the durably started run")
	}
}
