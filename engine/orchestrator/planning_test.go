package orchestrator_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
)

type plannerTimeoutClient struct {
	llm.Client
	attempts int
	failures int
	cancel   context.CancelFunc
}

func (c *plannerTimeoutClient) Complete(ctx context.Context, req llm.Req) (string, error) {
	if req.Kind == llm.Planning {
		c.attempts++
		if c.attempts <= c.failures {
			if c.cancel != nil {
				c.cancel()
			}
			return "", fmt.Errorf("planner request: %w", context.DeadlineExceeded)
		}
	}
	return c.Client.Complete(ctx, req)
}

func TestPlanningRetryRespectsRunContext(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		failures     int
		attempts     int
		cancel       bool
		wantRetry    []bool
	}{
		{name: "transient deadline", status: "done", failures: 1, attempts: 2, wantRetry: []bool{true}},
		{name: "second deadline", status: "failed", failures: 2, attempts: 2, wantRetry: []bool{true, false}},
		{name: "parent canceled", status: "stopped", failures: 1, attempts: 1, cancel: true, wantRetry: []bool{false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			client := &plannerTimeoutClient{
				Client: llm.NewFake(fake(llm.Routing, newRoute), fake(llm.Planning, spec()), fake(llm.Coding, full(markup)),
					fake(llm.Summarizing, summary)),
				failures: tc.failures,
			}
			if tc.cancel {
				client.cancel = cancel
			}
			d, _, id, emitted := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
				return goodReport(in), nil
			}))
			result, err := orchestrator.Run(ctx, d, orchestrator.RunInput{ProjectID: id, Message: "做清单"})
			if result.Status != tc.status || client.attempts != tc.attempts {
				t.Fatalf("result %+v, attempts %d, err %v", result, client.attempts, err)
			}
			if tc.status == "failed" {
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("expected final deadline, got %v", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			var retries []bool
			for _, event := range *emitted {
				if event.Agent != "planner" || event.Type != events.SubagentError {
					continue
				}
				var payload struct {
					WillRetry bool `json:"will_retry"`
				}
				if err := json.Unmarshal(event.Payload, &payload); err != nil {
					t.Fatal(err)
				}
				retries = append(retries, payload.WillRetry)
			}
			if !reflect.DeepEqual(retries, tc.wantRetry) {
				t.Fatalf("planner will_retry values %v, want %v", retries, tc.wantRetry)
			}
		})
	}
}

func TestBigEditCarriesRetainedAcceptanceChecks(t *testing.T) {
	makeCheck := func(id, text, target string) engine.Check {
		return engine.Check{ID: id, Desc: text, Steps: []engine.Step{
			{"op": "expect_text", "target": map[string]any{"testid": target}, "value": text},
		}}
	}
	planned := spec()
	planned.AcceptanceChecks = []engine.Check{
		makeCheck("A1", "new behavior", "todo-list"),
		makeCheck("A3", "already covered", "todo-list"),
		makeCheck("A5", "new result", "todo-list"),
	}
	previous := spec()
	previous.TestIDs["old-button"] = engine.TestID{Desc: "removed"}
	previous.AcceptanceChecks = []engine.Check{
		makeCheck("A1", "retained first", "todo-list"),
		makeCheck("A2", "removed feature", "old-button"),
		makeCheck("A3", "already covered", "todo-list"),
		makeCheck("A4", "retained second", "todo-list"),
		makeCheck("A5", "retained third", "todo-list"),
		makeCheck("A6", "cannot fit", "todo-list"),
	}
	want := append([]engine.Check{}, planned.AcceptanceChecks...)
	want = append(want,
		makeCheck("A2", "retained first", "todo-list"),
		makeCheck("A4", "retained second", "todo-list"),
		makeCheck("A6", "retained third", "todo-list"),
	)
	for _, tc := range []struct {
		name   string
		before engine.Spec
		want   []engine.Check
	}{
		{name: "retained, deduplicated and re-IDed", before: previous, want: want},
		{name: "invalid legacy check falls back to planner", before: withInvalidLegacyCheck(previous), want: planned.AcceptanceChecks},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := llm.NewFake(fake(llm.Planning, planned), fake(llm.Coding, full(markup)), fake(llm.Summarizing, summary))
			d, store, id, _ := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
				if !reflect.DeepEqual(in.Checks, tc.want) {
					t.Fatalf("Chrome checks %+v, want %+v", in.Checks, tc.want)
				}
				return goodReport(in), nil
			}))
			if _, err := store.SaveVersion(id, engine.Version{Code: markup, Spec: tc.before}); err != nil {
				t.Fatal(err)
			}
			result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{
				ProjectID: id, Source: "chip", Chip: &engine.Suggestion{Label: "大改", Route: "big_edit", Instruction: "扩充清单"},
			})
			if err != nil || result.Status != "done" || result.Version != 2 {
				t.Fatalf("result %+v, err %v", result, err)
			}
			state, err := store.LoadState(id)
			if err != nil || !reflect.DeepEqual(state.Spec.AcceptanceChecks, tc.want) {
				t.Fatalf("stored checks %+v, err %v", state.Spec.AcceptanceChecks, err)
			}
		})
	}
}

func withInvalidLegacyCheck(spec engine.Spec) engine.Spec {
	spec.AcceptanceChecks = append([]engine.Check{}, spec.AcceptanceChecks...)
	spec.AcceptanceChecks[0].Desc = ""
	return spec
}

type splitPlannerClient struct {
	llm.Client
	onChecks func(context.Context, llm.Req) (string, error)
	onCoding func(context.Context, llm.Req) error
}

func (c splitPlannerClient) ModelFor(kind llm.Kind) string { return llm.ModelFor(c.Client, kind) }

func (c splitPlannerClient) Complete(ctx context.Context, req llm.Req) (string, error) {
	if req.SchemaName == "planner_checks" {
		return c.onChecks(ctx, req)
	}
	return c.Client.Complete(ctx, req)
}

func (c splitPlannerClient) Stream(ctx context.Context, req llm.Req, delta func(string)) (string, error) {
	if err := c.onCoding(ctx, req); err != nil {
		return "", err
	}
	return c.Client.Stream(ctx, req, delta)
}

func waitForSignal(ctx context.Context, signal <-chan struct{}) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-signal:
		return nil
	}
}

func TestPlannerChecksOverlapEngineerAndJoinBeforeChrome(t *testing.T) {
	for _, tc := range []struct {
		name  string
		first string
		fail  error
	}{
		{name: "parallel success"},
		{name: "request timeout then synchronous retry", fail: context.DeadlineExceeded},
		{name: "unlocked testid then synchronous retry", first: `{"acceptance_checks":[{"id":"A1","desc":"unexpected","steps":[{"op":"expect_exists","target":{"testid":"undeclared"}}]}]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			core := spec()
			checks := core.AcceptanceChecks
			core.AcceptanceChecks = nil
			coding, planning, coded, planned := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
			calls := 0
			client := splitPlannerClient{
				Client: llm.NewFake(fake(llm.Planning, core), fake(llm.Coding, full(markup)), fake(llm.Summarizing, summary)),
				onCoding: func(ctx context.Context, req llm.Req) error {
					close(coding)
					return waitForSignal(ctx, planning)
				},
				onChecks: func(ctx context.Context, req llm.Req) (string, error) {
					calls++
					if req.Kind != llm.Planning || req.Model != "fake-strong" ||
						!strings.HasPrefix(req.Messages[0].Content, "planner-checks@v1\n") ||
						!strings.Contains(req.Messages[1].Content, "todo-list") || !strings.Contains(req.Messages[1].Content, "扩充清单") {
						return "", fmt.Errorf("unexpected checks request: %+v", req.Messages)
					}
					if calls == 1 {
						close(planning)
						// A sequential implementation deadlocks until the test context expires.
						if err := waitForSignal(ctx, coding); err != nil {
							return "", err
						}
						if tc.fail != nil || tc.first != "" {
							return tc.first, tc.fail
						}
					} else {
						select {
						case <-coded:
						default:
							return "", errors.New("retry started before coding completed")
						}
						if len(req.Messages) != 3 || !strings.Contains(req.Messages[2].Content, "上次验收规划失败") {
							return "", errors.New("retry did not include the failing diagnostic")
						}
					}
					close(planned)
					return agents.Context(agents.PlannerChecks{AcceptanceChecks: checks}), nil
				},
			}
			previous := spec()
			previous.AcceptanceChecks[0].Desc = "保留上版列表文案"
			previous.AcceptanceChecks[0].Steps = []engine.Step{{
				"op": "expect_text", "target": map[string]any{"testid": "todo-list"}, "value": "待办清单",
			}}
			carry := previous.AcceptanceChecks[0]
			carry.ID = "A2"
			want := []engine.Check{checks[0], carry}
			chromeCalls := 0
			d, store, id, _ := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
				chromeCalls++
				select {
				case <-planned:
				default:
					t.Error("Chrome started before the check plan completed")
				}
				if !reflect.DeepEqual(in.Checks, want) {
					t.Errorf("Chrome checks %+v, want %+v", in.Checks, want)
				}
				return goodReport(in), nil
			}))
			sink := d.Sink
			d.Sink = events.SinkFunc(func(e events.Event) {
				sink.Emit(e)
				if e.Type == events.StepFinished && e.Agent == "engineer" && strings.Contains(string(e.Payload), `"step":"coding"`) {
					close(coded)
				}
			})
			if _, err := store.SaveVersion(id, engine.Version{Code: markup, Spec: previous}); err != nil {
				t.Fatal(err)
			}
			result, err := orchestrator.Run(ctx, d, orchestrator.RunInput{
				ProjectID: id, Source: "chip", Chip: &engine.Suggestion{Label: "大改", Route: "big_edit", Instruction: "扩充清单"},
			})
			if err != nil || result.Version != 2 || chromeCalls != 1 {
				t.Fatalf("result=%+v, Chrome calls=%d, err=%v", result, chromeCalls, err)
			}
			wantCalls := 1
			if tc.fail != nil || tc.first != "" {
				wantCalls++
			}
			if calls != wantCalls {
				t.Fatalf("Stage 2 calls=%d, want %d", calls, wantCalls)
			}
			state, err := store.LoadState(id)
			if err != nil || !reflect.DeepEqual(state.Spec.AcceptanceChecks, want) {
				t.Fatalf("stored checks %+v, want %+v, err=%v", state.Spec.AcceptanceChecks, want, err)
			}
		})
	}
}

func TestStopCancelsParallelPlannerWhileWaitingForChecks(t *testing.T) {
	timeout, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	ctx, cancel := context.WithCancel(timeout)
	defer cancel()
	core := spec()
	core.AcceptanceChecks = nil
	planning, canceled, staticDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	client := splitPlannerClient{
		Client:   llm.NewFake(fake(llm.Routing, newRoute), fake(llm.Planning, core), fake(llm.Coding, full(markup))),
		onCoding: func(ctx context.Context, _ llm.Req) error { return waitForSignal(ctx, planning) },
		onChecks: func(ctx context.Context, _ llm.Req) (string, error) {
			if calls.Add(1) != 1 {
				return "", errors.New("retried after Stop")
			}
			close(planning)
			<-ctx.Done()
			close(canceled)
			return "", ctx.Err()
		},
	}
	chromeCalls := 0
	d, store, id, _ := deps(t, client, checkFunc(func(context.Context, engine.VerifyInput) (engine.Report, error) {
		chromeCalls++
		return engine.Report{}, nil
	}))
	sink := d.Sink
	d.Sink = events.SinkFunc(func(e events.Event) {
		sink.Emit(e)
		if e.Type == events.StepFinished && strings.Contains(string(e.Payload), `"step":"static_check"`) {
			close(staticDone)
		}
	})
	go func() {
		if waitForSignal(timeout, staticDone) == nil {
			cancel()
		}
	}()
	result, err := orchestrator.Run(ctx, d, orchestrator.RunInput{ProjectID: id, Message: "做清单"})
	if err != nil || result.Status != "stopped" || result.Version != 0 || chromeCalls != 0 {
		t.Fatalf("result=%+v, Chrome calls=%d, err=%v", result, chromeCalls, err)
	}
	if err := waitForSignal(timeout, canceled); err != nil || calls.Load() != 1 {
		t.Fatalf("Stage 2 was not canceled correctly: calls=%d, err=%v", calls.Load(), err)
	}
	state, err := store.LoadState(id)
	if err != nil || state.Current != nil {
		t.Fatalf("Stop published a version: %+v, err=%v", state.Current, err)
	}
}

func TestFullPlannerReplySkipsStageTwo(t *testing.T) {
	client := splitPlannerClient{
		Client: llm.NewFake(fake(llm.Routing, newRoute), fake(llm.Planning, spec()), fake(llm.Coding, full(markup)),
			fake(llm.Summarizing, summary)),
		onCoding: func(context.Context, llm.Req) error { return nil },
		onChecks: func(context.Context, llm.Req) (string, error) {
			t.Error("Stage 2 was called for a complete single-shot spec")
			return "", errors.New("unexpected Stage 2")
		},
	}
	d, _, id, ev := deps(t, client, checkFunc(func(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
		if !reflect.DeepEqual(in.Checks, spec().AcceptanceChecks) {
			t.Errorf("checker received %+v", in.Checks)
		}
		return goodReport(in), nil
	}))
	result, err := orchestrator.Run(context.Background(), d, orchestrator.RunInput{ProjectID: id, Message: "做清单"})
	if err != nil || result.Status != "done" || customCount(*ev, "spec_updated") != 1 {
		t.Fatalf("result=%+v, err=%v, spec events=%d", result, err, customCount(*ev, "spec_updated"))
	}
}
