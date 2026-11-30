package runner_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/platform/runner"
	"appkitchen/store/sqlitestore"
)

func TestRunnerProviderSnapshotIsolationAndLateConfiguredVisuals(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	projectID, err := db.CreateOwnedProject("usr_prov", "ProvApp")
	if err != nil {
		t.Fatal(err)
	}
	qCfg := sqlitestore.QuotaConfig{DefaultDailyCredits: 100, GuestDailyCredits: 10, Timezone: time.UTC}

	// Start with pricing v1 ($2.50/1M input on strong model).
	p1 := llm.BuildPricingTable(llm.Models{Fast: "m-fast", Strong: "m-strong"}, "off", llm.PricingConfig{
		FastInputPer1MUSD:    0.5,
		FastOutputPer1MUSD:   2.0,
		StrongInputPer1MUSD:  2.5,
		StrongOutputPer1MUSD: 10.0,
		ImagePerUnitUSD:      0.015,
	})
	prov := llm.NewProvider(&llm.ProviderSnapshot{
		Chat:    llm.NewFake(),
		Models:  llm.Models{Fast: "m-fast", Strong: "m-strong"},
		Pricing: p1,
		Version: 1,
		Source:  "db",
	})

	started := make(chan struct{})
	release := make(chan struct{})
	r, err := runner.New(db, builderFunc(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		select {
		case <-started:
		default:
			close(started)
			<-release
		}
		if tr := llm.TrackerFromContext(ctx); tr != nil {
			// 4,000 input tokens on m-strong: v1 = 10,000 micros (1 credit), v2 = 100,000 micros (10 credits).
			tr.RecordLLM("m-strong", false, 4000, 0)
		}
		return orchestrator.RunResult{Status: "done", Version: 1}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)
	r.SetProvider(prov)

	sub, err := r.Subscribe(projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	run1, err := r.Start(orchestrator.RunInput{
		ProjectID: projectID,
		Message:   "first",
		Source:    "chat",
		Quota:     &sqlitestore.RunQuotaCheck{Subject: "usr_prov", Kind: "chat", Policy: qCfg},
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started

	// Hot-swap pricing to 10x ($25.00/1M) while run1 is in-flight.
	p2 := llm.BuildPricingTable(llm.Models{Fast: "m-fast", Strong: "m-strong"}, "off", llm.PricingConfig{
		FastInputPer1MUSD:    0.5,
		FastOutputPer1MUSD:   2.0,
		StrongInputPer1MUSD:  25.0,
		StrongOutputPer1MUSD: 100.0,
		ImagePerUnitUSD:      0.015,
	})
	prov.Swap(&llm.ProviderSnapshot{
		Chat:    llm.NewFake(),
		Models:  llm.Models{Fast: "m-fast", Strong: "m-strong"},
		Pricing: p2,
		Version: 2,
		Source:  "db",
	})
	close(release)

	waitRunFinished(t, sub, run1.RunID)
	st1, err := db.GetQuotaStatus("usr_prov", false, false, nil, qCfg)
	if err != nil {
		t.Fatal(err)
	}
	if st1.Used != 1 {
		t.Fatalf("in-flight run1 should settle on v1 pricing (1 credit), got quota status %+v", st1)
	}

	// Second run starts AFTER swap and settles on v2 pricing!
	run2, err := r.Start(orchestrator.RunInput{
		ProjectID: projectID,
		Message:   "second",
		Source:    "chat",
		Quota:     &sqlitestore.RunQuotaCheck{Subject: "usr_prov", Kind: "chat", Policy: qCfg},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitRunFinished(t, sub, run2.RunID)
	st2, err := db.GetQuotaStatus("usr_prov", false, false, nil, qCfg)
	if err != nil {
		t.Fatal(err)
	}
	if st2.Used != 11 {
		t.Fatalf("post-swap run2 should settle on v2 pricing (+10 credits -> total 11), got quota status %+v", st2)
	}
}

func TestPlanVisualsActivateAfterLateProviderConfiguration(t *testing.T) {
	db, err := sqlitestore.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	projectID, err := db.CreateOwnedProject("usr_vis", "VisApp")
	if err != nil {
		t.Fatal(err)
	}

	// Boot with UNCONFIGURED provider (Chat == nil).
	prov := llm.NewProvider(nil)
	var lastRunID string
	r, err := runner.New(db, builderFunc(func(ctx context.Context, in orchestrator.RunInput) (orchestrator.RunResult, error) {
		state, _ := db.LoadState(in.ProjectID)
		_ = state
		// Persist a pending plan matching the active run ID from events.
		evts, _ := db.ListEventsAfter(in.ProjectID, 0)
		runID := ""
		if len(evts) > 0 {
			runID = evts[len(evts)-1].RunID
		}
		lastRunID = runID
		_ = db.SetPendingPlan(in.ProjectID, &engine.PendingPlan{
			RunID:           runID,
			OriginalMessage: in.Message,
			Spec:            engine.Spec{AppName: "LateVis", Summary: "Demo"},
		})
		return orchestrator.RunResult{Status: "waiting_user"}, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer stopRunner(t, r)
	r.SetProvider(prov)
	r.EnablePlanVisuals(runner.PlanVisualsConfig{
		Provider:  prov,
		ImagesDir: t.TempDir(),
	})

	// Now admin hot-configures LLM + Image + Pricing without restarting!
	prov.Swap(&llm.ProviderSnapshot{
		Chat:       llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: sampleIdeatorReply(), PromptTokens: 1000, CompletionTokens: 500}),
		Image:      trackingImageClient{png: makeTinyPNG(t)},
		Models:     llm.Models{Fast: "fast-hot", Strong: "strong-hot"},
		ImageModel: llm.DefaultImageModel,
		Pricing:    llm.DefaultPricingTable(),
		Version:    1,
		Source:     "db",
	})

	sub, err := r.Subscribe(projectID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()

	run, err := r.Start(orchestrator.RunInput{ProjectID: projectID, Message: "make app", Source: "chat"})
	if err != nil {
		t.Fatal(err)
	}

	// Wait for concepts_ready event triggered dynamically from hot-configured provider!
	deadline := time.After(5 * time.Second)
	gotConceptsReady := false
	for !gotConceptsReady {
		select {
		case <-sub.Ready():
			batch, err := sub.Read()
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range batch {
				if e.Type == events.Custom && e.RunID == run.RunID {
					var p struct {
						Name string `json:"name"`
					}
					if json.Unmarshal(e.Payload, &p) == nil && p.Name == "concepts_ready" {
						gotConceptsReady = true
					}
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for concepts_ready after late provider config (lastRunID=%s)", lastRunID)
		}
	}
}

func waitRunFinished(t *testing.T, sub *runner.Subscription, runID string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case <-sub.Ready():
			batch, err := sub.Read()
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range batch {
				if e.RunID == runID && (e.Type == events.RunFinished || e.Type == events.RunError) {
					return
				}
			}
		case <-deadline:
			t.Fatalf("timed out waiting for run %s", runID)
		}
	}
}
