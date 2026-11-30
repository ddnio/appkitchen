package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/platform/runner"
	"appkitchen/store/sqlitestore"
)

type trackingImageClient struct {
	png []byte
}

func (c trackingImageClient) Generate(ctx context.Context, _ string) ([]byte, error) {
	if t := llm.TrackerFromContext(ctx); t != nil {
		t.RecordImage(llm.DefaultImageModel, 1)
	}
	return c.png, nil
}

func makeTinyPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 0x22, G: 0x44, B: 0x66, A: 0xff})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestRunnerUsageSettlementCostPointsAndVisualAddUsage(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	projectID, err := db.CreateOwnedProject("usr_runner_q", "QuotaApp")
	if err != nil {
		t.Fatal(err)
	}
	cfg := sqlitestore.QuotaConfig{DefaultDailyCredits: 50, GuestDailyCredits: 10, Timezone: time.UTC}

	// 1. Successful run with LLM usage records cost_points in RUN_FINISHED and settles ledger.
	r, err := runner.New(db, builderFunc(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		tr := llm.TrackerFromContext(ctx)
		if tr == nil {
			return orchestrator.RunResult{}, errors.New("missing UsageTracker in run context")
		}
		// 4,000 prompt @ $2.50/1M = 10,000 micros + 2,000 completion @ $10/1M = 20,000 micros = 30,000 micros = 3 credits.
		tr.RecordLLM("gpt-6.2-sol", false, 4000, 2000)
		return orchestrator.RunResult{Status: "done", Version: 1}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)

	sub, err := r.Subscribe(projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	run, err := r.Start(orchestrator.RunInput{
		ProjectID: projectID,
		Message:   "build app",
		Source:    "chat",
		Quota: &sqlitestore.RunQuotaCheck{
			Subject: "usr_runner_q",
			Kind:    "chat",
			Policy:  cfg,
		},
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	var finished events.Event
	deadline := time.After(3 * time.Second)
	for finished.Type == "" {
		select {
		case <-sub.Ready():
			batch, err := sub.Read()
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range batch {
				if e.RunID == run.RunID && e.Type == events.RunFinished {
					finished = e
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for RUN_FINISHED")
		}
	}

	var payload map[string]any
	if err := json.Unmarshal(finished.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["cost_points"] != float64(3) {
		t.Fatalf("RUN_FINISHED payload = %+v, want cost_points=3", payload)
	}
	st, err := db.GetQuotaStatus("usr_runner_q", false, false, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if st.Used != 3 || st.Remaining != 47 {
		t.Fatalf("post-run quota status = %+v, want used=3 remaining=47", st)
	}

	// 2. waiting_user plan run triggers async plan visuals -> AddRunUsage adds Ideator + 3 concept images!
	projectID2, err := db.CreateOwnedProject("usr_runner_vis", "VisualApp")
	if err != nil {
		t.Fatal(err)
	}
	ideatorJSON := sampleIdeatorReply()
	var activeRunID string
	rVis, err := runner.New(db, builderFunc(func(ctx context.Context, in orchestrator.RunInput) (orchestrator.RunResult, error) {
		if tr := llm.TrackerFromContext(ctx); tr != nil {
			tr.RecordLLM("gpt-6.2-sol", false, 4000, 1000) // 20,000 micros = 2 credits
		}
		for i := 0; i < 50; i++ {
			if act := r2ActiveID(ctx, db, in.ProjectID); act != "" {
				activeRunID = act
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		if err := db.SetPendingPlan(in.ProjectID, &engine.PendingPlan{
			RunID:           activeRunID,
			OriginalMessage: in.Message,
			Spec:            engine.Spec{AppName: "VisualApp", Summary: "测试视觉"},
		}); err != nil {
			return orchestrator.RunResult{}, err
		}
		return orchestrator.RunResult{Status: "waiting_user"}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	rVis.EnablePlanVisuals(runner.PlanVisualsConfig{
		LLM:       llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: ideatorJSON, PromptTokens: 2000, CompletionTokens: 1000}),
		Images:    trackingImageClient{png: makeTinyPNG(t)},
		ImagesDir: t.TempDir(),
	})

	runVis, err := rVis.Start(orchestrator.RunInput{
		ProjectID: projectID2,
		Message:   "plan me an app",
		Source:    "chat",
		Quota: &sqlitestore.RunQuotaCheck{
			Subject: "usr_runner_vis",
			Kind:    "chat",
			Policy:  cfg,
		},
	})
	if err != nil {
		t.Fatalf("Start visual run failed: %v", err)
	}
	// Wait for run + visuals to finish cleanly via Close.
	waitUntil := time.Now().Add(4 * time.Second)
	for time.Now().Before(waitUntil) {
		st, err := db.LoadState(projectID2)
		if err == nil && st.PendingPlan != nil && st.PendingPlan.RunID == runVis.RunID &&
			len(st.PendingPlan.Concepts) == 3 &&
			st.PendingPlan.Concepts[0].ImageStatus == engine.ConceptImageReady &&
			st.PendingPlan.Concepts[1].ImageStatus == engine.ConceptImageReady &&
			st.PendingPlan.Concepts[2].ImageStatus == engine.ConceptImageReady {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	stopRunner(t, rVis)

	// Base run: 20,000 micros.
	// Ideator: 2000*0.50 + 1000*2.00 = 3,000 micros.
	// 3 images @ $0.015 = 45,000 micros.
	// Total: 68,000 micros -> 7 credits!
	stVis, err := db.GetQuotaStatus("usr_runner_vis", false, false, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if stVis.Used != 7 {
		t.Fatalf("visual run total used = %d credits (status=%+v), want 7", stVis.Used, stVis)
	}
}

func r2ActiveID(_ context.Context, db *sqlitestore.Store, projectID string) string {
	evts, err := db.ListEventsAfter(projectID, 0)
	if err != nil || len(evts) == 0 {
		return ""
	}
	return evts[len(evts)-1].RunID
}
