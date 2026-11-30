package runner_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/design"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/platform/runner"
	"appkitchen/store/sqlitestore"
)

func makeValidPNGBytes() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0x11, G: 0x88, B: 0x44, A: 0xff})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

var pngBytes = makeValidPNGBytes()

type funcImageClient func(ctx context.Context, prompt string) ([]byte, error)

func (f funcImageClient) Generate(ctx context.Context, prompt string) ([]byte, error) {
	return f(ctx, prompt)
}

func sampleIdeatorReply() string {
	return agents.Context(agents.IdeatorResult{
		Concepts: []agents.PlanConceptDraft{
			{
				ID:             "c1",
				Name:           "暖棕手作 · 柜台节奏",
				StyleDirection: "米白纸感底色配合暖棕强调色，大圆角卡片呈现饮品与实时库存，整体亲切流畅。",
				Theme:          &engine.ThemeSpec{Preset: design.Espresso, Radius: "lg", Font: "sans", Density: "compact"},
				ImagePrompt:    "PROMPT_C1 focused primary app screen of a coffee POS. App screen content only, NO browser chrome.",
			},
			{
				ID:             "c2",
				Name:           "石板青 · 专业收银",
				StyleDirection: "浅灰蓝表面与清晰边框分隔点单与结账栏，高对比状态标签确保高峰期一眼可读。",
				Theme:          &engine.ThemeSpec{Preset: design.Ledger, Radius: "md", Font: "sans", Density: "cozy"},
				ImagePrompt:    "PROMPT_C2 focused primary app screen of a slate teal POS. App screen content only, NO browser chrome.",
			},
			{
				ID:             "c3",
				Name:           "墨赭刊物 · 精品门店",
				StyleDirection: "暖纸底面配衬线标题与克制赭红点缀，弱化工具感，让菜单与下单体验如精品手冲馆般克制。",
				Theme:          &engine.ThemeSpec{Preset: design.Editorial, Radius: "lg", Font: "serif-display", Density: "cozy"},
				ImagePrompt:    "PROMPT_C3 focused primary app screen of an editorial cafe menu. App screen content only, NO browser chrome.",
			},
		},
	})
}

func makeWaitingPlanBuilder(store *sqlitestore.Store) builderFunc {
	return func(ctx context.Context, in orchestrator.RunInput) (orchestrator.RunResult, error) {
		if in.Source == "plan_approve" {
			return orchestrator.RunResult{Status: "done"}, nil
		}
		pp := &engine.PendingPlan{
			RunID:           "", // stamped by runner? wait: builderFunc runs directly without turnStore, so read active run ID below
			OriginalMessage: in.Message,
			Route:           engine.Route{Route: "new_app", Reason: "新建", Instruction: in.Message, UserFacing: "开始"},
			Spec: engine.Spec{
				AppName:  "豆仓咖啡收银",
				Summary:  "门店点单与库存扣减",
				Features: []engine.Feature{{ID: "F1", Title: "点单结账"}},
				Data:     []engine.Collection{},
				TestIDs:  map[string]engine.TestID{"checkout": {Desc: "结账"}},
				UI:       engine.UI{Layout: "左右分栏", Style: "温暖紧凑"},
				Theme:    &engine.ThemeSpec{Preset: design.Espresso},
			},
			PlainChecks: []string{"在浏览器验证：首屏正常加载且没有报错"},
			CreatedAt:   time.Now().UTC(),
		}
		// Find the active run ID persisted by Runner.Start.
		evts, err := store.ListEventsAfter(in.ProjectID, 0)
		if err != nil || len(evts) == 0 {
			return orchestrator.RunResult{}, errors.New("missing run_started event")
		}
		pp.RunID = evts[len(evts)-1].RunID
		if err := store.SetPendingPlan(in.ProjectID, pp); err != nil {
			return orchestrator.RunResult{}, err
		}
		return orchestrator.RunResult{Status: "waiting_user"}, nil
	}
}

func customEventName(e events.Event) (string, map[string]any) {
	if e.Type != events.Custom {
		return "", nil
	}
	var p struct {
		Name  string         `json:"name"`
		Value map[string]any `json:"value"`
	}
	if err := json.Unmarshal(e.Payload, &p); err != nil {
		return "", nil
	}
	return p.Name, p.Value
}

func collectEventsUntil(t *testing.T, sub *runner.Subscription, stop func([]events.Event) bool) []events.Event {
	t.Helper()
	var collected []events.Event
	deadline := time.After(5 * time.Second)
	for {
		batch, err := sub.Read()
		if err != nil {
			t.Fatal(err)
		}
		collected = append(collected, batch...)
		if stop(collected) {
			return collected
		}
		select {
		case <-sub.Ready():
		case <-deadline:
			t.Fatalf("timed out waiting for events; got %d events: %+v", len(collected), collected)
		}
	}
}

func TestPlanVisualsAsyncConceptsAndPartialImageFailure(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID, err := db.CreateProject("coffee")
	if err != nil {
		t.Fatal(err)
	}
	imagesDir := t.TempDir()

	r, err := runner.New(db, makeWaitingPlanBuilder(db))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)

	ideatorClient := llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: sampleIdeatorReply()})
	imgClient := funcImageClient(func(ctx context.Context, prompt string) ([]byte, error) {
		if strings.Contains(prompt, "PROMPT_C2") {
			return nil, errors.New("image provider transient 502")
		}
		return append([]byte(nil), pngBytes...), nil
	})
	r.EnablePlanVisuals(runner.PlanVisualsConfig{
		LLM:       ideatorClient,
		Images:    imgClient,
		ImagesDir: imagesDir,
	})

	sub, err := r.Subscribe(projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	active, err := r.Start(orchestrator.RunInput{ProjectID: projectID, Message: "做咖啡收银", PlanGate: true})
	if err != nil {
		t.Fatal(err)
	}

	got := collectEventsUntil(t, sub, func(list []events.Event) bool {
		ready, failed := 0, 0
		for _, e := range list {
			name, _ := customEventName(e)
			if name == "concept_image_ready" {
				ready++
			}
			if name == "concept_image_failed" {
				failed++
			}
		}
		return ready == 2 && failed == 1
	})

	var sawConceptsReady bool
	readyIDs := map[string]string{}
	failedIDs := map[string]bool{}
	for _, e := range got {
		name, val := customEventName(e)
		switch name {
		case "concepts_ready":
			sawConceptsReady = true
			if e.Agent != "planner" || e.RunID != active.RunID || val["plan_run_id"] != active.RunID {
				t.Fatalf("unexpected concepts_ready envelope: %+v %+v", e, val)
			}
			if strings.Contains(string(e.Payload), "PROMPT_C1") || strings.Contains(string(e.Payload), "image_prompt") {
				t.Fatalf("image_prompt leaked into concepts_ready payload: %s", string(e.Payload))
			}
		case "concept_image_ready":
			cid := val["concept_id"].(string)
			url := val["image_url"].(string)
			readyIDs[cid] = url
		case "concept_image_failed":
			cid := val["concept_id"].(string)
			failedIDs[cid] = true
		}
	}
	if !sawConceptsReady || len(readyIDs) != 2 || !failedIDs["c2"] {
		t.Fatalf("events summary: conceptsReady=%v ready=%v failed=%v", sawConceptsReady, readyIDs, failedIDs)
	}

	state, err := db.LoadState(projectID)
	if err != nil || state.PendingPlan == nil {
		t.Fatalf("state %+v, err %v", state, err)
	}
	pp := state.PendingPlan
	if pp.ConceptsStatus != "ready" || len(pp.Concepts) != 3 {
		t.Fatalf("pending plan concepts: status=%q concepts=%+v", pp.ConceptsStatus, pp.Concepts)
	}
	if pp.Concepts[0].ImageStatus != "ready" || pp.Concepts[1].ImageStatus != "failed" || pp.Concepts[2].ImageStatus != "ready" {
		t.Fatalf("concept statuses: %+v", pp.Concepts)
	}
	wantC1URL := "/api/projects/" + projectID + "/plans/" + active.RunID + "/concepts/c1/image"
	if pp.Concepts[0].ImageURL != wantC1URL || readyIDs["c1"] != wantC1URL {
		t.Fatalf("c1 image url: stored=%q event=%q want=%q", pp.Concepts[0].ImageURL, readyIDs["c1"], wantC1URL)
	}
	diskData, err := os.ReadFile(filepath.Join(imagesDir, projectID, active.RunID, "c1.jpg"))
	if err != nil || len(diskData) < 10 || diskData[0] != 0xff || diskData[1] != 0xd8 {
		t.Fatalf("disk c1.jpg: err=%v len=%d", err, len(diskData))
	}
	if err := runner.RemoveProjectVisuals(imagesDir, projectID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(imagesDir, projectID)); !os.IsNotExist(err) {
		t.Fatalf("expected project visuals dir removed, err=%v", err)
	}
}

func TestPlanVisualsCanceledOnPlanApprove(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID, err := db.CreateProject("cancel-test")
	if err != nil {
		t.Fatal(err)
	}
	imagesDir := t.TempDir()

	r, err := runner.New(db, makeWaitingPlanBuilder(db))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)

	var startedCount atomic.Int32
	allStarted := make(chan struct{})
	var startedOnce sync.Once
	var canceledCount atomic.Int32
	allCanceled := make(chan struct{})
	var canceledOnce sync.Once

	imgClient := funcImageClient(func(ctx context.Context, prompt string) ([]byte, error) {
		if startedCount.Add(1) == 2 {
			startedOnce.Do(func() { close(allStarted) })
		}
		<-ctx.Done()
		if canceledCount.Add(1) == 2 {
			canceledOnce.Do(func() { close(allCanceled) })
		}
		return nil, ctx.Err()
	})
	r.EnablePlanVisuals(runner.PlanVisualsConfig{
		LLM:       llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: sampleIdeatorReply()}),
		Images:    imgClient,
		ImagesDir: imagesDir,
	})

	sub, err := r.Subscribe(projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	planRun, err := r.Start(orchestrator.RunInput{ProjectID: projectID, Message: "做咖啡收银", PlanGate: true})
	if err != nil {
		t.Fatal(err)
	}

	// Wait until concepts_ready has emitted and all 3 image generations are in flight.
	collectEventsUntil(t, sub, func(list []events.Event) bool {
		for _, e := range list {
			if name, _ := customEventName(e); name == "concepts_ready" {
				return true
			}
		}
		return false
	})
	await(t, allStarted)

	// Starting plan_approve MUST immediately cancel in-flight image generations.
	if _, err := r.Start(orchestrator.RunInput{
		ProjectID: projectID,
		Source:    "plan_approve",
		PlanRunID: planRun.RunID,
		ConceptID: "c2",
	}); err != nil {
		t.Fatal(err)
	}

	await(t, allCanceled)

	// Wait for the approval turn to finish and ensure no concept_image_failed was emitted.
	allEvents, err := db.ListEventsAfter(projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range allEvents {
		if name, _ := customEventName(e); name == "concept_image_failed" || name == "concept_image_ready" {
			t.Fatalf("unexpected image event after cancellation: %+v", e)
		}
	}
}

func TestPlanVisualsDisabledImagesKeepsHonestTextCards(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID, err := db.CreateProject("no-img")
	if err != nil {
		t.Fatal(err)
	}

	r, err := runner.New(db, makeWaitingPlanBuilder(db))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)

	r.EnablePlanVisuals(runner.PlanVisualsConfig{
		LLM:       llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: sampleIdeatorReply()}),
		Images:    nil,
		ImagesDir: t.TempDir(),
	})

	sub, err := r.Subscribe(projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	if _, err := r.Start(orchestrator.RunInput{ProjectID: projectID, Message: "做咖啡收银", PlanGate: true}); err != nil {
		t.Fatal(err)
	}

	collectEventsUntil(t, sub, func(list []events.Event) bool {
		for _, e := range list {
			if name, _ := customEventName(e); name == "concepts_ready" {
				return true
			}
		}
		return false
	})

	state, err := db.LoadState(projectID)
	if err != nil || state.PendingPlan == nil || len(state.PendingPlan.Concepts) != 3 {
		t.Fatalf("state %+v, err %v", state, err)
	}
	for _, c := range state.PendingPlan.Concepts {
		if c.ImageStatus != "disabled" || c.ImageURL != "" {
			t.Fatalf("expected disabled image status, got %+v", c)
		}
	}
}

type funcLLMClient func(ctx context.Context, req llm.Req) (string, error)

func (f funcLLMClient) Complete(ctx context.Context, req llm.Req) (string, error) {
	return f(ctx, req)
}

func (f funcLLMClient) Stream(ctx context.Context, req llm.Req, onDelta func(string)) (string, error) {
	text, err := f(ctx, req)
	if err == nil && onDelta != nil && text != "" {
		onDelta(text)
	}
	return text, err
}

func TestPlanVisualsIdeatorFailureEmitsConceptsFailed(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID, err := db.CreateProject("ideator-fail")
	if err != nil {
		t.Fatal(err)
	}

	r, err := runner.New(db, makeWaitingPlanBuilder(db))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)

	r.EnablePlanVisuals(runner.PlanVisualsConfig{
		LLM: funcLLMClient(func(ctx context.Context, req llm.Req) (string, error) {
			return "", errors.New("upstream ideator 503")
		}),
		ImagesDir: t.TempDir(),
	})

	sub, err := r.Subscribe(projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	active, err := r.Start(orchestrator.RunInput{ProjectID: projectID, Message: "做咖啡收银", PlanGate: true})
	if err != nil {
		t.Fatal(err)
	}

	got := collectEventsUntil(t, sub, func(list []events.Event) bool {
		for _, e := range list {
			if name, _ := customEventName(e); name == "concepts_failed" {
				return true
			}
		}
		return false
	})

	var matched bool
	for _, e := range got {
		name, val := customEventName(e)
		if name == "concepts_failed" && e.RunID == active.RunID && val["plan_run_id"] == active.RunID {
			matched = true
		}
	}
	if !matched {
		t.Fatalf("expected concepts_failed for %s, got %+v", active.RunID, got)
	}
	state, err := db.LoadState(projectID)
	if err != nil || state.PendingPlan == nil || state.PendingPlan.ConceptsStatus != "failed" {
		t.Fatalf("pending plan after ideator failure: %+v, err=%v", state.PendingPlan, err)
	}
}

func TestPlanVisualsStopReconcilesAndReturnsTrue(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID, err := db.CreateProject("stop-visuals")
	if err != nil {
		t.Fatal(err)
	}
	imagesDir := t.TempDir()

	r, err := runner.New(db, makeWaitingPlanBuilder(db))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)

	c1Done := make(chan struct{})
	var c2c3Started atomic.Int32
	bothStarted := make(chan struct{})
	var once sync.Once

	imgClient := funcImageClient(func(ctx context.Context, prompt string) ([]byte, error) {
		if strings.Contains(prompt, "PROMPT_C1") {
			return append([]byte(nil), pngBytes...), nil
		}
		if c2c3Started.Add(1) == 2 {
			once.Do(func() { close(bothStarted) })
		}
		<-ctx.Done()
		// Even if a misbehaving image client returns bytes right as ctx cancels,
		// commitVisualTransition must not write or broadcast after Stop.
		return append([]byte(nil), pngBytes...), nil
	})
	r.EnablePlanVisuals(runner.PlanVisualsConfig{
		LLM:       llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: sampleIdeatorReply()}),
		Images:    imgClient,
		ImagesDir: imagesDir,
	})

	sub, err := r.Subscribe(projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	planRun, err := r.Start(orchestrator.RunInput{ProjectID: projectID, Message: "做咖啡收银", PlanGate: true})
	if err != nil {
		t.Fatal(err)
	}

	collectEventsUntil(t, sub, func(list []events.Event) bool {
		for _, e := range list {
			name, val := customEventName(e)
			if name == "concept_image_ready" && val["concept_id"] == "c1" {
				close(c1Done)
				return true
			}
		}
		return false
	})
	<-c1Done
	await(t, bothStarted)

	// No build turn is active, only visuals; Stop MUST return true and reconcile c2/c3 to failed.
	if stopped := r.Stop(projectID); !stopped {
		t.Fatal("Stop returned false while plan visuals were active; want true")
	}
	// Drain workers to make sure late return cannot overwrite or emit stale ready events.
	r.CancelPlanVisualsAndWait(projectID)

	got := collectEventsUntil(t, sub, func(list []events.Event) bool {
		failed := map[string]bool{}
		for _, e := range list {
			name, val := customEventName(e)
			if name == "concept_image_failed" && val["plan_run_id"] == planRun.RunID {
				failed[val["concept_id"].(string)] = true
			}
		}
		return failed["c2"] && failed["c3"]
	})
	for _, e := range got {
		name, val := customEventName(e)
		if name == "concept_image_ready" && val["concept_id"] != "c1" {
			t.Fatalf("stale concept_image_ready emitted after Stop: %+v", e)
		}
	}

	state, err := db.LoadState(projectID)
	if err != nil || state.PendingPlan == nil {
		t.Fatalf("state %+v, err=%v", state, err)
	}
	if state.PendingPlan.Concepts[0].ImageStatus != "ready" ||
		state.PendingPlan.Concepts[1].ImageStatus != "failed" ||
		state.PendingPlan.Concepts[2].ImageStatus != "failed" {
		t.Fatalf("concepts after Stop = %+v, want [ready, failed, failed]", state.PendingPlan.Concepts)
	}
}

func TestPlanVisualsCloseReconcilesPendingStatus(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID, err := db.CreateProject("close-reconcile")
	if err != nil {
		t.Fatal(err)
	}

	r, err := runner.New(db, makeWaitingPlanBuilder(db))
	if err != nil {
		t.Fatal(err)
	}

	started := make(chan struct{})
	var once sync.Once
	r.EnablePlanVisuals(runner.PlanVisualsConfig{
		LLM: funcLLMClient(func(ctx context.Context, req llm.Req) (string, error) {
			once.Do(func() { close(started) })
			<-ctx.Done()
			return "", ctx.Err()
		}),
		ImagesDir: t.TempDir(),
	})

	if _, err := r.Start(orchestrator.RunInput{ProjectID: projectID, Message: "做咖啡收银", PlanGate: true}); err != nil {
		t.Fatal(err)
	}
	await(t, started)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}

	state, err := db.LoadState(projectID)
	if err != nil || state.PendingPlan == nil {
		t.Fatalf("state %+v, err=%v", state, err)
	}
	if state.PendingPlan.ConceptsStatus != "failed" {
		t.Fatalf("ConceptsStatus after Close = %q, want failed", state.PendingPlan.ConceptsStatus)
	}
}

func TestPlanVisualsCancelAndWaitDrainsGoroutines(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID, err := db.CreateProject("drain-test")
	if err != nil {
		t.Fatal(err)
	}
	imagesDir := t.TempDir()

	r, err := runner.New(db, makeWaitingPlanBuilder(db))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)

	var inFlight atomic.Int32
	allStarted := make(chan struct{})
	var once sync.Once
	var exited atomic.Int32

	r.EnablePlanVisuals(runner.PlanVisualsConfig{
		LLM: llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: sampleIdeatorReply()}),
		Images: funcImageClient(func(ctx context.Context, prompt string) ([]byte, error) {
			if inFlight.Add(1) == 2 {
				once.Do(func() { close(allStarted) })
			}
			<-ctx.Done()
			// Simulate brief unwinding before exiting.
			time.Sleep(40 * time.Millisecond)
			exited.Add(1)
			return nil, ctx.Err()
		}),
		ImagesDir: imagesDir,
	})

	if _, err := r.Start(orchestrator.RunInput{ProjectID: projectID, Message: "做咖啡收银", PlanGate: true}); err != nil {
		t.Fatal(err)
	}
	await(t, allStarted)

	r.CancelPlanVisualsAndWait(projectID)
	if got := exited.Load(); got != 2 {
		t.Fatalf("CancelPlanVisualsAndWait returned while workers still running: exited=%d, want 2", got)
	}
}

func TestPlanVisualsSupersededCleanupAndConsumeCleanup(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID, err := db.CreateProject("cleanup-test")
	if err != nil {
		t.Fatal(err)
	}
	imagesDir := t.TempDir()

	markup := "<!doctype html>\n<html><head><title>咖啡</title></head><body><p data-testid=\"checkout\">结账</p></body></html>"
	core := engine.Spec{
		AppName:  "豆仓咖啡收银",
		Summary:  "门店点单与库存扣减",
		Features: []engine.Feature{{ID: "F1", Title: "点单结账"}},
		Data:     []engine.Collection{},
		TestIDs:  map[string]engine.TestID{"checkout": {Desc: "结账"}},
		UI:       engine.UI{Layout: "左右分栏", Style: "温暖紧凑"},
		Theme:    &engine.ThemeSpec{Preset: design.Espresso},
	}
	checks := agents.PlannerChecks{AcceptanceChecks: []engine.Check{{
		ID:   "A1",
		Desc: "结账存在",
		Steps: []engine.Step{
			{"op": "expect_exists", "target": map[string]any{"testid": "checkout"}},
		},
	}}}

	orchClient := funcLLMClient(func(ctx context.Context, req llm.Req) (string, error) {
		switch {
		case req.SchemaName == "route":
			return agents.Context(engine.Route{Route: "new_app", Reason: "新建", Instruction: "做咖啡收银", UserFacing: "开始"}), nil
		case req.SchemaName == "spec":
			return agents.Context(core), nil
		case req.SchemaName == "planner_checks":
			return agents.Context(checks), nil
		case req.Kind == llm.Coding:
			return `<atoms-file name="index.html">` + markup + "</atoms-file><atoms-summary>完成</atoms-summary>", nil
		case req.Kind == llm.Summarizing:
			return agents.Context(agents.Summary{Summary: "完成"}), nil
		default:
			return sampleIdeatorReply(), nil
		}
	})

	builder := runner.EngineBuilder{Deps: orchestrator.Deps{
		LLM:     orchClient,
		Checker: noopPassChecker{},
		Seeder:  orchestrator.NoSeed,
	}}
	r, err := runner.New(db, builder)
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)

	r.EnablePlanVisuals(runner.PlanVisualsConfig{
		LLM: funcLLMClient(func(ctx context.Context, req llm.Req) (string, error) {
			return sampleIdeatorReply(), nil
		}),
		Images: funcImageClient(func(ctx context.Context, prompt string) ([]byte, error) {
			return append([]byte(nil), pngBytes...), nil
		}),
		ImagesDir: imagesDir,
	})

	sub, err := r.Subscribe(projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	// Plan 1: wait for all 3 images.
	run1, err := r.Start(orchestrator.RunInput{ProjectID: projectID, Message: "做咖啡收银", PlanGate: true})
	if err != nil {
		t.Fatal(err)
	}
	collectEventsUntil(t, sub, func(list []events.Event) bool {
		n := 0
		for _, e := range list {
			name, val := customEventName(e)
			if name == "concept_image_ready" && val["plan_run_id"] == run1.RunID {
				n++
			}
		}
		return n == 3
	})
	if _, err := os.Stat(filepath.Join(imagesDir, projectID, run1.RunID, "c1.jpg")); err != nil {
		t.Fatalf("expected run1 images on disk: %v", err)
	}

	// Plan 2 (replan): run1 directory MUST be cleaned up while run2 images are kept.
	run2, err := r.Start(orchestrator.RunInput{ProjectID: projectID, Message: "改成极简风格", PlanGate: true})
	if err != nil {
		t.Fatal(err)
	}
	collectEventsUntil(t, sub, func(list []events.Event) bool {
		n := 0
		for _, e := range list {
			name, val := customEventName(e)
			if name == "concept_image_ready" && val["plan_run_id"] == run2.RunID {
				n++
			}
		}
		return n == 3
	})
	if _, err := os.Stat(filepath.Join(imagesDir, projectID, run1.RunID)); !os.IsNotExist(err) {
		t.Fatalf("expected superseded run1 dir removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(imagesDir, projectID, run2.RunID, "c1.jpg")); err != nil {
		t.Fatalf("expected run2 images kept: %v", err)
	}

	// Approve plan 2: committing the version consumes pending plan and removes <ImagesDir>/<projectID>.
	approveRun, err := r.Start(orchestrator.RunInput{
		ProjectID: projectID,
		Source:    "plan_approve",
		PlanRunID: run2.RunID,
		ConceptID: "c2",
	})
	if err != nil {
		t.Fatal(err)
	}
	collectEventsUntil(t, sub, func(list []events.Event) bool {
		for _, e := range list {
			if e.RunID == approveRun.RunID && e.Type == events.RunFinished {
				return true
			}
		}
		return false
	})
	if _, err := os.Stat(filepath.Join(imagesDir, projectID)); !os.IsNotExist(err) {
		t.Fatalf("expected project visuals dir cleaned up after plan consumption, err=%v", err)
	}
}

type noopPassChecker struct{}

func (noopPassChecker) Run(_ context.Context, in engine.VerifyInput) (engine.Report, error) {
	report := engine.Report{Screenshots: map[string][]byte{"d1280": pngBytes, "m375": pngBytes}}
	for _, c := range in.Checks {
		report.Checks = append(report.Checks, engine.CheckReport{ID: c.ID, Pass: true, FailedStep: -1})
	}
	return report, nil
}

func TestPlanVisualsGlobalImageConcurrencyCap(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	imagesDir := t.TempDir()

	r, err := runner.New(db, makeWaitingPlanBuilder(db))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)

	var current atomic.Int32
	var maxSeen atomic.Int32
	var total atomic.Int32
	capReached := make(chan struct{})
	release := make(chan struct{})
	var capOnce sync.Once

	r.EnablePlanVisuals(runner.PlanVisualsConfig{
		LLM: funcLLMClient(func(ctx context.Context, req llm.Req) (string, error) {
			return sampleIdeatorReply(), nil
		}),
		Images: funcImageClient(func(ctx context.Context, prompt string) ([]byte, error) {
			cur := current.Add(1)
			defer current.Add(-1)
			for {
				prev := maxSeen.Load()
				if cur <= prev || maxSeen.CompareAndSwap(prev, cur) {
					break
				}
			}
			if cur == 2 {
				capOnce.Do(func() { close(capReached) })
			}
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			total.Add(1)
			return append([]byte(nil), pngBytes...), nil
		}),
		ImagesDir: imagesDir,
	})

	// Launch 3 projects (3 concepts each = 9 concurrent image requests).
	projects := make([]string, 3)
	subs := make([]*runner.Subscription, 3)
	for i := range projects {
		pid, err := db.CreateProject("cap-" + string(rune('a'+i)))
		if err != nil {
			t.Fatal(err)
		}
		projects[i] = pid
		sub, err := r.Subscribe(pid, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Close()
		subs[i] = sub
		if _, err := r.Start(orchestrator.RunInput{ProjectID: pid, Message: "做咖啡收银", PlanGate: true}); err != nil {
			t.Fatal(err)
		}
	}

	await(t, capReached)
	// Give queued goroutines a brief moment to prove none exceed the global semaphore capacity of 2.
	time.Sleep(50 * time.Millisecond)
	if peak := maxSeen.Load(); peak > 2 {
		t.Fatalf("peak concurrent ImageGen calls = %d, want <= 2", peak)
	}
	close(release)

	for i, sub := range subs {
		collectEventsUntil(t, sub, func(list []events.Event) bool {
			n := 0
			for _, e := range list {
				if name, _ := customEventName(e); name == "concept_image_ready" {
					n++
				}
			}
			return n == 3
		})
		_ = i
	}
	if total.Load() != 9 {
		t.Fatalf("total completed image calls = %d, want 9", total.Load())
	}
	if peak := maxSeen.Load(); peak != 2 {
		t.Fatalf("peak concurrent ImageGen calls = %d, want 2", peak)
	}
}

func TestPlanVisualsC1PriorityStartsBeforeC3(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID, err := db.CreateProject("c1-priority")
	if err != nil {
		t.Fatal(err)
	}
	imagesDir := t.TempDir()

	r, err := runner.New(db, makeWaitingPlanBuilder(db))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)

	var mu sync.Mutex
	var wave1 []string
	twoStarted := make(chan struct{})
	release := make(chan struct{})

	r.EnablePlanVisuals(runner.PlanVisualsConfig{
		LLM: llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: sampleIdeatorReply()}),
		Images: funcImageClient(func(ctx context.Context, prompt string) ([]byte, error) {
			mu.Lock()
			if len(wave1) < 2 {
				wave1 = append(wave1, prompt)
				if len(wave1) == 2 {
					close(twoStarted)
				}
			}
			mu.Unlock()
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			return append([]byte(nil), pngBytes...), nil
		}),
		ImagesDir: imagesDir,
	})

	sub, err := r.Subscribe(projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	if _, err := r.Start(orchestrator.RunInput{ProjectID: projectID, Message: "做咖啡收银", PlanGate: true}); err != nil {
		t.Fatal(err)
	}
	await(t, twoStarted)
	mu.Lock()
	gotWave1 := append([]string(nil), wave1...)
	mu.Unlock()
	close(release)

	sawC1 := false
	sawC3 := false
	for _, p := range gotWave1 {
		if strings.Contains(p, "PROMPT_C1") {
			sawC1 = true
		}
		if strings.Contains(p, "PROMPT_C3") {
			sawC3 = true
		}
	}
	if !sawC1 || sawC3 {
		t.Fatalf("expected c1 in first wave and c3 queued behind global cap, wave1=%v", gotWave1)
	}
	collectEventsUntil(t, sub, func(list []events.Event) bool {
		n := 0
		for _, e := range list {
			if name, _ := customEventName(e); name == "concept_image_ready" {
				n++
			}
		}
		return n == 3
	})
}

func TestPlanVisualsTransparentPNGAndOversizedImageGuard(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	projectID, err := db.CreateProject("image-guard")
	if err != nil {
		t.Fatal(err)
	}
	imagesDir := t.TempDir()

	r, err := runner.New(db, makeWaitingPlanBuilder(db))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)

	// Build a 4x4 fully transparent PNG (alpha=0) to verify white background compositing.
	transImg := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	var transBuf bytes.Buffer
	if err := png.Encode(&transBuf, transImg); err != nil {
		t.Fatal(err)
	}
	transparentPNG := transBuf.Bytes()

	// Valid-CRC oversized 10000x10000 PNG IHDR header (rejected by dimension guard before pixel allocation).
	ihdr := []byte{
		'I', 'H', 'D', 'R',
		0x00, 0x00, 0x27, 0x10,
		0x00, 0x00, 0x27, 0x10,
		0x08, 0x02, 0x00, 0x00, 0x00,
	}
	var oversizedPNG []byte
	oversizedPNG = append(oversizedPNG, 0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d)
	oversizedPNG = append(oversizedPNG, ihdr...)
	oversizedPNG = binary.BigEndian.AppendUint32(oversizedPNG, crc32.ChecksumIEEE(ihdr))

	r.EnablePlanVisuals(runner.PlanVisualsConfig{
		LLM: llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: sampleIdeatorReply()}),
		Images: funcImageClient(func(ctx context.Context, prompt string) ([]byte, error) {
			if strings.Contains(prompt, "PROMPT_C1") {
				return append([]byte(nil), transparentPNG...), nil
			}
			if strings.Contains(prompt, "PROMPT_C2") {
				return append([]byte(nil), oversizedPNG...), nil
			}
			return []byte("<html>corrupt-not-image</html>"), nil
		}),
		ImagesDir: imagesDir,
	})

	sub, err := r.Subscribe(projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	active, err := r.Start(orchestrator.RunInput{ProjectID: projectID, Message: "做咖啡收银", PlanGate: true})
	if err != nil {
		t.Fatal(err)
	}

	collectEventsUntil(t, sub, func(list []events.Event) bool {
		ready, failed := 0, 0
		for _, e := range list {
			name, _ := customEventName(e)
			if name == "concept_image_ready" {
				ready++
			}
			if name == "concept_image_failed" {
				failed++
			}
		}
		return ready == 1 && failed == 2
	})

	state, err := db.LoadState(projectID)
	if err != nil || state.PendingPlan == nil {
		t.Fatalf("load state: %+v err=%v", state, err)
	}
	if state.PendingPlan.Concepts[0].ImageStatus != engine.ConceptImageReady ||
		state.PendingPlan.Concepts[1].ImageStatus != engine.ConceptImageFailed ||
		state.PendingPlan.Concepts[2].ImageStatus != engine.ConceptImageFailed {
		t.Fatalf("unexpected concept image statuses: %+v", state.PendingPlan.Concepts)
	}

	// Verify c1.jpg exists and was composited onto white (not black).
	jpgBytes, err := os.ReadFile(filepath.Join(imagesDir, projectID, active.RunID, "c1.jpg"))
	if err != nil {
		t.Fatalf("read c1.jpg: %v", err)
	}
	decoded, format, err := image.Decode(bytes.NewReader(jpgBytes))
	if err != nil || format != "jpeg" {
		t.Fatalf("decode c1.jpg: format=%q err=%v", format, err)
	}
	cr, cg, cb, _ := decoded.At(2, 2).RGBA()
	if cr < 0xf000 || cg < 0xf000 || cb < 0xf000 {
		t.Fatalf("expected transparent PNG composited onto white, got RGB=(%d,%d,%d)", cr>>8, cg>>8, cb>>8)
	}
	// Oversized c2 and corrupt c3 MUST NOT leave files on disk.
	for _, cid := range []string{"c2", "c3"} {
		for _, ext := range []string{".jpg", ".png"} {
			if _, err := os.Stat(filepath.Join(imagesDir, projectID, active.RunID, cid+ext)); !os.IsNotExist(err) {
				t.Fatalf("rejected concept %s left file %s on disk", cid, cid+ext)
			}
		}
	}
}
