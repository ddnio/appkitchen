package runner_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/platform/runner"
	"appkitchen/store/sqlitestore"
)

type builderFunc func(context.Context, orchestrator.RunInput) (orchestrator.RunResult, error)

func (b builderFunc) RunTurn(ctx context.Context, in orchestrator.RunInput) (orchestrator.RunResult, error) {
	return b(ctx, in)
}

type gatedHistory struct {
	*sqlitestore.Store
	started chan struct{}
	read    chan struct{}
	once    sync.Once
}

func (s *gatedHistory) ListEventsAfter(id string, after int64) ([]events.Event, error) {
	s.once.Do(func() {
		close(s.started)
		<-s.read
	})
	return s.Store.ListEventsAfter(id, after)
}

func await[T any](t *testing.T, channel <-chan T) T {
	t.Helper()
	select {
	case value := <-channel:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for test synchronization")
		var zero T
		return zero
	}
}

func stopRunner(t *testing.T, r *runner.Runner) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Error(err)
	}
}

func TestSubscribeRegistersBeforeReplayAndDoesNotDropLiveEvents(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID, err := db.CreateProject("events")
	if err != nil {
		t.Fatal(err)
	}
	store := &gatedHistory{Store: db, started: make(chan struct{}), read: make(chan struct{})}
	turnContext := make(chan context.Context, 1)
	r, err := runner.New(store, builderFunc(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		turnContext <- ctx
		<-ctx.Done()
		return orchestrator.RunResult{}, ctx.Err()
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)

	in := orchestrator.RunInput{ProjectID: projectID}
	run, err := r.Start(in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Start(in); !errors.Is(err, runner.ErrRunActive) {
		t.Fatalf("parallel Start: %v", err)
	}
	ctx := await(t, turnContext)
	type subscribed struct {
		sub *runner.Subscription
		err error
	}
	done := make(chan subscribed, 1)
	go func() {
		s, err := r.Subscribe(projectID, 0)
		done <- subscribed{s, err}
	}()
	await(t, store.started)

	emit := func(typ string) {
		t.Helper()
		if err := runner.Emit(ctx, events.Event{Type: typ}); err != nil {
			t.Fatal(err)
		}
	}
	emit(events.StepStarted)
	emit(events.StateSnapshot) // Observable only if the live channel was already registered.
	emit(events.StateSnapshot)
	close(store.read)
	subscription := await(t, done)
	if subscription.err != nil {
		t.Fatal(subscription.err)
	}
	sub := subscription.sub
	defer sub.Close()
	batch, err := sub.Read()
	if err != nil || len(batch) != 4 || batch[0].Type != events.RunStarted || batch[1].Type != events.StepStarted ||
		batch[2].Seq != 0 || batch[3].Seq != 0 || batch[0].RunID != run.RunID {
		t.Fatalf("initial batch %+v, %v", batch, err)
	}
	await(t, sub.Ready())
	batch, err = sub.Read()
	if err != nil || len(batch) != 0 {
		t.Fatalf("duplicate replay batch %+v, %v", batch, err)
	}
	const burst = 500
	for i := 0; i < burst; i++ {
		emit(events.Custom)
	}
	await(t, sub.Ready())
	batch, err = sub.Read()
	if err != nil || len(batch) != burst {
		t.Fatalf("live burst: %d events, %v", len(batch), err)
	}
	for i, event := range batch {
		if event.Seq != int64(i+3) || event.RunID != run.RunID {
			t.Fatalf("live event %d: %+v", i, event)
		}
	}
	if !r.Stop(projectID) {
		t.Fatal("active run not stopped")
	}
	await(t, ctx.Done())
	await(t, sub.Ready())
	batch, err = sub.Read()
	if err != nil || len(batch) != 1 || batch[0].Type != events.RunFinished ||
		string(batch[0].Payload) != `{"status":"stopped"}` || r.Active(projectID) != nil {
		t.Fatalf("stop batch %+v, %v", batch, err)
	}
	if r.Stop(projectID) {
		t.Fatal("inactive run reported stopped")
	}
}

func TestInterruptedRunRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runner.db")
	db, err := sqlitestore.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	projectID, err := db.CreateProject("interrupted")
	if err != nil {
		t.Fatal(err)
	}
	start := events.Event{ProjectID: projectID, Type: events.RunStarted, RunID: "run_interrupted"}
	if ok, err := db.BeginRun(start, time.Now()); !ok || err != nil {
		t.Fatalf("start: %t, %v", ok, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = sqlitestore.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r, err := runner.New(db, builderFunc(func(context.Context, orchestrator.RunInput) (orchestrator.RunResult, error) {
		return orchestrator.RunResult{}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)
	history, err := db.ListEventsAfter(projectID, 0)
	if err != nil || len(history) != 2 || history[1].Type != events.RunError ||
		history[1].RunID != start.RunID || history[1].Seq != 2 || r.Active(projectID) != nil {
		t.Fatalf("recovered history %+v, %v", history, err)
	}
	var payload map[string]string
	if err := json.Unmarshal(history[1].Payload, &payload); err != nil || payload["code"] != "server_restart" {
		t.Fatalf("recovery payload %s, %v", history[1].Payload, err)
	}
	if _, err := r.Start(orchestrator.RunInput{ProjectID: projectID}); err != nil {
		t.Fatalf("start after recovery: %v", err)
	}
}

type unusedChecker struct{}

func (unusedChecker) Run(context.Context, engine.VerifyInput) (engine.Report, error) {
	return engine.Report{}, errors.New("clarification should not invoke Chrome")
}

func TestEngineBuilderUsesScheduledRunID(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	id, err := db.CreateProject("clarify")
	if err != nil {
		t.Fatal(err)
	}
	client := llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: `{
		"route":"clarify","reason":"需要确定用途","instruction":"","user_facing":"请补充用途",
		"clarify":{"questions":[{"id":"q1","text":"做什么？","options":["记账","待办"],"default":0}]}
	}`})
	r, err := runner.New(db, runner.EngineBuilder{Deps: orchestrator.Deps{LLM: client, Checker: unusedChecker{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)
	sub, err := r.Subscribe(id, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if _, err := sub.Read(); err != nil {
		t.Fatal(err)
	}
	info, err := r.Start(orchestrator.RunInput{ProjectID: id, Message: "做个应用"})
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.After(5 * time.Second)
	var history []events.Event
collect:
	for {
		select {
		case <-sub.Ready():
			batch, err := sub.Read()
			if err != nil {
				t.Fatal(err)
			}
			history = append(history, batch...)
			for _, event := range batch {
				if event.Type == events.RunFinished || event.Type == events.RunError {
					break collect
				}
			}
		case <-deadline:
			t.Fatal("engine adapter did not finish")
		}
	}
	terminal := history[len(history)-1]
	if history[0].Type != events.RunStarted || terminal.Type != events.RunFinished ||
		string(terminal.Payload) != `{"status":"waiting_user"}` {
		t.Fatalf("engine adapter terminal event %+v", terminal)
	}
	for i, event := range history {
		if event.Seq != int64(i+1) || event.RunID != info.RunID || (i > 0 && event.Type == events.RunStarted) {
			t.Fatalf("event %d did not use the scheduled identity: %+v", i, event)
		}
	}
	state, err := db.LoadState(id)
	if err != nil || state.PendingClarify == nil || state.PendingClarify.RunID != info.RunID ||
		len(state.RecentTurns) != 1 || state.RecentTurns[0].RunID != info.RunID {
		t.Fatalf("stored run identity %+v, %v", state, err)
	}
}

type retryStore struct {
	*sqlitestore.Store
	attempts chan struct{}
	healthy  atomic.Bool
	reported atomic.Bool
}

func (s *retryStore) FinishRun(event events.Event) error {
	s.attempts <- struct{}{}
	if !s.healthy.Load() {
		return errors.New("temporary disk failure")
	}
	if err := s.Store.FinishRun(event); err != nil {
		return err
	}
	if s.reported.CompareAndSwap(false, true) {
		return errors.New("commit succeeded but acknowledgement was lost")
	}
	return nil
}

func TestFinishRunRecoversWithoutDroppingActiveStateOrDuplicatingEvents(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID, err := db.CreateProject("finish retry")
	if err != nil {
		t.Fatal(err)
	}
	store := &retryStore{Store: db, attempts: make(chan struct{}, 16)}
	r, err := runner.New(store, builderFunc(func(context.Context, orchestrator.RunInput) (orchestrator.RunResult, error) {
		return orchestrator.RunResult{Status: "done"}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)
	sub, err := r.Subscribe(projectID, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if _, err := sub.Read(); err != nil {
		t.Fatal(err)
	}
	in := orchestrator.RunInput{ProjectID: projectID}
	run, err := r.Start(in)
	if err != nil {
		t.Fatal(err)
	}
	await(t, sub.Ready())
	for range 3 {
		await(t, store.attempts)
	}
	if active := r.Active(projectID); active == nil || active.RunID != run.RunID {
		t.Fatalf("undurable run state: %+v", active)
	}
	if _, err := r.Start(in); !errors.Is(err, runner.ErrRunActive) {
		t.Fatalf("new run before durable terminal event: %v", err)
	}
	store.healthy.Store(true)
	await(t, sub.Ready())
	batch, err := sub.Read()
	if err != nil || len(batch) != 1 || batch[0].Type != events.RunFinished || batch[0].RunID != run.RunID ||
		batch[0].Seq != 2 || r.Active(projectID) != nil {
		t.Fatalf("recovered completion: %+v, %v", batch, err)
	}
	if _, err := r.Start(in); err != nil {
		t.Fatalf("new run after durable terminal event: %v", err)
	}
}
