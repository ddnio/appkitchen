package orchestrator_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
)

func dataSpec() engine.Spec {
	s := spec()
	s.Data = []engine.Collection{{Collection: "todos", Fields: []any{"title", "done:boolean"}}}
	s.AcceptanceChecks = []engine.Check{{ID: "A1", Desc: "刷新后列表仍在", Steps: []engine.Step{
		{"op": "expect_exists", "target": map[string]any{"testid": "todo-list"}}, {"op": "reload"},
		{"op": "expect_exists", "target": map[string]any{"testid": "todo-list"}},
	}}}
	return s
}

var seedRows = map[string][]engine.Record{"todos": {{"id": "seed_todos_1", "title": "给绿萝浇水", "done": false}}}

// codingSignal closes coding when the engineer's first request arrives.
type codingSignal struct {
	llm.Client
	coding chan struct{}
	once   sync.Once
}

func (c *codingSignal) Stream(ctx context.Context, req llm.Req, delta func(string)) (string, error) {
	if req.Kind == llm.Coding {
		c.once.Do(func() { close(c.coding) })
	}
	return c.Client.Stream(ctx, req, delta)
}

func seedEvents(t *testing.T, list []events.Event) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, ev := range list {
		var payload struct {
			Name  string
			Value map[string]any
		}
		_ = json.Unmarshal(ev.Payload, &payload)
		if ev.Type == events.Custom && payload.Name == "seed_ready" {
			out = append(out, payload.Value)
		}
	}
	return out
}

func TestSeedRunsAlongsideCodingAndJoinsBeforeCommit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client := &codingSignal{Client: llm.NewFake(fake(llm.Routing, newRoute), fake(llm.Planning, dataSpec()),
		fake(llm.Coding, full(markup)), fake(llm.Summarizing, summary)), coding: make(chan struct{})}
	var seeded atomic.Bool
	d, store, id, ev := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		if !strings.HasPrefix(in.AppPrefix, "verify-") {
			t.Errorf("checks must run in a clean verify namespace, got %q", in.AppPrefix)
		}
		return goodReport(in), nil
	}))
	d.Seeder = func(ctx context.Context, _ llm.Client, planned engine.Spec, message string) (map[string][]engine.Record, error) {
		if planned.Data[0].Collection != "todos" || message != "做一个清单" {
			return nil, errors.New("seeder did not receive the planned spec")
		}
		// A sequential pipeline never reaches coding while this waits.
		select {
		case <-client.coding:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		time.Sleep(20 * time.Millisecond)
		seeded.Store(true)
		return seedRows, nil
	}
	result, err := orchestrator.Run(ctx, d, orchestrator.RunInput{ProjectID: id, Message: "做一个清单"})
	if err != nil || result.Status != "done" || result.Version != 1 || !seeded.Load() {
		t.Fatalf("run %+v err %v seeded %v", result, err, seeded.Load())
	}
	state, _ := store.LoadState(id)
	if !reflect.DeepEqual(state.Current.Seed, seedRows) {
		t.Fatalf("committed seed = %#v", state.Current.Seed)
	}
	ready := seedEvents(t, *ev)
	if len(ready) != 1 || ready[0]["ok"] != true || ready[0]["rows"] != float64(1) {
		t.Fatalf("seed_ready events = %+v", ready)
	}
}

func TestSeedFailureNeverFailsTheBuild(t *testing.T) {
	for name, seeder := range map[string]orchestrator.Seeder{
		"error": func(context.Context, llm.Client, engine.Spec, string) (map[string][]engine.Record, error) {
			return nil, errors.New("fast model unavailable")
		},
		"panic": func(context.Context, llm.Client, engine.Spec, string) (map[string][]engine.Record, error) {
			panic("boom")
		},
		"empty": orchestrator.NoSeed,
	} {
		t.Run(name, func(t *testing.T) {
			client := llm.NewFake(fake(llm.Routing, newRoute), fake(llm.Planning, dataSpec()), fake(llm.Coding, full(markup)), fake(llm.Summarizing, summary))
			d, store, id, ev := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) { return goodReport(in), nil }))
			d.Seeder = seeder
			result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做一个清单"})
			if err != nil || result.Status != "done" || result.Version != 1 {
				t.Fatalf("run %+v err %v", result, err)
			}
			state, _ := store.LoadState(id)
			if state.Current.Seed != nil || state.Current.Flagged {
				t.Fatalf("version = %+v", state.Current)
			}
			ready := seedEvents(t, *ev)
			if name == "empty" {
				if len(ready) != 0 {
					t.Fatalf("empty seed reported %+v", ready)
				}
				return
			}
			if len(ready) != 1 || ready[0]["ok"] != false || ready[0]["message"] == "" {
				t.Fatalf("seed_ready events = %+v", ready)
			}
		})
	}
}

func TestStopCancelsSeedGeneratorWithoutLeaking(t *testing.T) {
	for _, stopAt := range []string{"join", "verification"} {
		t.Run(stopAt, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started, exited := make(chan struct{}), make(chan struct{})
			var seedErr error
			client := llm.NewFake(fake(llm.Routing, newRoute), fake(llm.Planning, dataSpec()), fake(llm.Coding, full(markup)), fake(llm.Summarizing, summary))
			d, store, id, _ := deps(t, client, checkFunc(func(checkCtx context.Context, in engine.VerifyInput) (engine.Report, error) {
				if stopAt == "verification" {
					cancel()
					return engine.Report{}, checkCtx.Err()
				}
				return goodReport(in), nil
			}))
			d.Seeder = func(seedCtx context.Context, _ llm.Client, _ engine.Spec, _ string) (map[string][]engine.Record, error) {
				defer close(exited)
				close(started)
				if stopAt == "verification" {
					return map[string][]engine.Record{"tasks": {{"title": "演示任务"}}}, nil
				}
				// Stop arrives while the orchestrator waits for the seed rows before verification.
				go func() { time.Sleep(50 * time.Millisecond); cancel() }()
				<-seedCtx.Done()
				seedErr = seedCtx.Err()
				return nil, seedErr
			}
			result, err := orchestrator.Run(ctx, d, orchestrator.RunInput{ProjectID: id, Message: "做一个清单"})
			if err != nil || result.Status != "stopped" || result.Version != 0 {
				t.Fatalf("run %+v err %v", result, err)
			}
			// Run waits for the generator, so it has already returned.
			select {
			case <-exited:
			default:
				t.Fatal("seed goroutine still running after Run returned")
			}
			if stopAt == "join" && !errors.Is(seedErr, context.Canceled) {
				t.Fatalf("seed context error = %v", seedErr)
			}
			if state, _ := store.LoadState(id); state.Current != nil {
				t.Fatalf("stopped run committed %+v", state.Current)
			}
		})
	}
}

func TestSeedRegeneratesOnlyWhenCollectionsChange(t *testing.T) {
	bigRoute := engine.Route{Route: "big_edit", Reason: "大改", Instruction: "扩充清单", UserFacing: "开始改。"}
	themed := dataSpec()
	themed.Theme = &engine.ThemeSpec{Preset: "grove", Radius: "lg"}
	themed.UI.Archetype, themed.UI.Icon, themed.UI.Tagline = "tracker-list", "ListChecks", "每天清空待办"
	sameData := dataSpec() // The planner omitted every design field.
	changed := dataSpec()
	changed.Data = append(changed.Data, engine.Collection{Collection: "tags", Fields: []any{"name"}})

	client := llm.NewFake(
		fake(llm.Routing, newRoute), fake(llm.Planning, themed), fake(llm.Coding, full(markup)), fake(llm.Summarizing, summary),
		fake(llm.Routing, bigRoute), fake(llm.Planning, sameData), fake(llm.Coding, full(markup)), fake(llm.Summarizing, summary),
		fake(llm.Routing, bigRoute), fake(llm.Planning, changed), fake(llm.Coding, full(markup)), fake(llm.Summarizing, summary),
	)
	d, store, id, _ := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) { return goodReport(in), nil }))
	var calls atomic.Int32
	d.Seeder = func(_ context.Context, _ llm.Client, planned engine.Spec, _ string) (map[string][]engine.Record, error) {
		calls.Add(1)
		return map[string][]engine.Record{"todos": {{"id": "seed_todos_1", "title": planned.Data[len(planned.Data)-1].Collection}}}, nil
	}
	run := func(want int) engine.ProjectState {
		t.Helper()
		result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "改一下"})
		if err != nil || result.Version != want {
			t.Fatalf("run %+v err %v", result, err)
		}
		state, _ := store.LoadState(id)
		return state
	}
	first := run(1)
	second := run(2)
	if calls.Load() != 1 || !reflect.DeepEqual(second.Current.Seed, first.Current.Seed) {
		t.Fatalf("unchanged collections: calls=%d seed=%#v", calls.Load(), second.Current.Seed)
	}
	if second.Spec.Theme == nil || *second.Spec.Theme != *themed.Theme || second.Spec.UI.Archetype != "tracker-list" ||
		second.Spec.UI.Icon != "ListChecks" || second.Spec.UI.Tagline != "每天清空待办" {
		t.Fatalf("big edit dropped the design: %+v %+v", second.Spec.UI, second.Spec.Theme)
	}
	third := run(3)
	if calls.Load() != 2 || third.Current.Seed["todos"][0]["title"] != "tags" {
		t.Fatalf("changed collections: calls=%d seed=%#v", calls.Load(), third.Current.Seed)
	}
}
