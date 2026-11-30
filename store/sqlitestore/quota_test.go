package sqlitestore

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
)

func TestQuotaConcurrentRaceLastCredit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "quota-race.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Create 10 projects for the same user.
	projects := make([]string, 10)
	for i := range projects {
		id, err := db.CreateOwnedProject("usr_race", fmt.Sprintf("p%d", i))
		if err != nil {
			t.Fatal(err)
		}
		projects[i] = id
	}

	cfg := QuotaConfig{DefaultDailyCredits: 10, GuestDailyCredits: 5, Timezone: time.UTC}
	// Pre-consume 9 credits (90,000 micros), leaving exactly 1 credit.
	day, _ := QuotaDay(time.Now(), cfg.Timezone)
	if _, err := db.db.Exec(`
		INSERT INTO usage_ledger(run_id, subject, project_id, kind, day, cost, cost_usd_micros, status, created_at)
		VALUES ('run_prev', 'usr_race', ?, 'chat', ?, 9, 90000, 'charged', ?)`,
		projects[0], day, time.Now().UTC().Format(authTimeLayout),
	); err != nil {
		t.Fatal(err)
	}

	var succeeded atomic.Int32
	var exceeded atomic.Int32
	var otherErr atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, pid := range projects {
		wg.Add(1)
		go func(idx int, projectID string) {
			defer wg.Done()
			<-start
			_, err := db.BeginRunWithQuota(projectID, fmt.Sprintf("run_race_%d", idx), "build", &RunQuotaCheck{
				Subject: "usr_race",
				IsGuest: false,
				Kind:    "chat",
				Policy:  cfg,
			})
			switch {
			case err == nil:
				succeeded.Add(1)
			case errors.Is(err, ErrQuotaExceeded):
				exceeded.Add(1)
			default:
				otherErr.Add(1)
				t.Errorf("unexpected err: %v", err)
			}
		}(i, pid)
	}
	close(start)
	wg.Wait()

	if succeeded.Load() != 1 || exceeded.Load() != 9 || otherErr.Load() != 0 {
		t.Fatalf("race results: succeeded=%d exceeded=%d other=%d, want 1/9/0", succeeded.Load(), exceeded.Load(), otherErr.Load())
	}

	// Verify zero overspend and only 1 active_runs row and 1 event row.
	var activeCount, eventCount int
	if err := db.db.QueryRow("SELECT COUNT(*) FROM active_runs").Scan(&activeCount); err != nil {
		t.Fatal(err)
	}
	if err := db.db.QueryRow("SELECT COUNT(*) FROM events").Scan(&eventCount); err != nil {
		t.Fatal(err)
	}
	if activeCount != 1 || eventCount != 1 {
		t.Fatalf("active_runs=%d events=%d, want 1/1", activeCount, eventCount)
	}
	status, err := db.GetQuotaStatus("usr_race", false, false, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if status.Used != 10 || status.Remaining != 0 || status.Limit != 10 {
		t.Fatalf("post-race quota status = %+v", status)
	}
}

func TestQuotaConcurrencyCapAndEntryOnlyGate(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	cfg := QuotaConfig{DefaultDailyCredits: 100, GuestDailyCredits: 15, Timezone: time.UTC}

	// Guest max 1 concurrent run.
	gp1, err := db.CreateOwnedProject("own_g", "gp1")
	if err != nil {
		t.Fatal(err)
	}
	gp2, err := db.CreateOwnedProject("own_g", "gp2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.BeginRunWithQuota(gp1, "run_g1", "hi", &RunQuotaCheck{Subject: "ip:guest1", IsGuest: true, Kind: "chat", Policy: cfg}); err != nil {
		t.Fatalf("guest run 1 failed: %v", err)
	}
	if _, err := db.BeginRunWithQuota(gp2, "run_g2", "hi", &RunQuotaCheck{Subject: "ip:guest1", IsGuest: true, Kind: "chat", Policy: cfg}); !errors.Is(err, ErrTooManyConcurrentRuns) {
		t.Fatalf("guest run 2 err = %v, want ErrTooManyConcurrentRuns", err)
	}

	// Registered user max 2 concurrent runs.
	up1, _ := db.CreateOwnedProject("usr_u", "up1")
	up2, _ := db.CreateOwnedProject("usr_u", "up2")
	up3, _ := db.CreateOwnedProject("usr_u", "up3")
	for i, pid := range []string{up1, up2} {
		if _, err := db.BeginRunWithQuota(pid, fmt.Sprintf("run_u%d", i+1), "hi", &RunQuotaCheck{Subject: "usr_u", Kind: "chat", Policy: cfg}); err != nil {
			t.Fatalf("user run %d failed: %v", i+1, err)
		}
	}
	if _, err := db.BeginRunWithQuota(up3, "run_u3", "hi", &RunQuotaCheck{Subject: "usr_u", Kind: "chip", Policy: cfg}); !errors.Is(err, ErrTooManyConcurrentRuns) {
		t.Fatalf("user run 3 err = %v, want ErrTooManyConcurrentRuns", err)
	}

	// Concurrency cap ALWAYS applies even to plan_approve/clarify_answer.
	pPlan, _ := db.CreateOwnedProject("own_g", "p_plan")
	if err := db.SetPendingPlan(pPlan, &engine.PendingPlan{RunID: "run_plan_parent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.BeginRunWithQuota(pPlan, "run_approve_conc", "approve", &RunQuotaCheck{
		Subject:     "ip:guest1",
		IsGuest:     true,
		Kind:        "plan_approve",
		ParentRunID: "run_plan_parent",
		Policy:      cfg,
	}); !errors.Is(err, ErrTooManyConcurrentRuns) {
		t.Fatalf("plan_approve while guest already has 1 active run err = %v, want ErrTooManyConcurrentRuns", err)
	}
	// Finish guest's active run so guest has 0 concurrent runs now.
	if err := db.FinishRunWithUsage(gp1, "run_g1", 0, events.Event{ProjectID: gp1, RunID: "run_g1", Type: events.RunFinished}, &RunUsageSettlement{
		RunID: "run_g1", Outcome: "done", CostUSDMicros: 150_000, Credits: 15,
	}); err != nil {
		t.Fatal(err)
	}

	// Forged plan_approve / clarify_answer with no pending state MUST fail cleanly with zero active_runs or ledger rows.
	pNoPending, _ := db.CreateOwnedProject("own_g", "p_nopending")
	if _, err := db.BeginRunWithQuota(pNoPending, "run_forged_plan", "approve", &RunQuotaCheck{
		Subject: "ip:guest1", IsGuest: true, Kind: "plan_approve", ParentRunID: "run_fake", Policy: cfg,
	}); !errors.Is(err, engine.ErrPlanStale) {
		t.Fatalf("forged plan_approve err = %v, want ErrPlanStale", err)
	}
	if _, err := db.BeginRunWithQuota(pNoPending, "run_forged_clarify", "answer", &RunQuotaCheck{
		Subject: "ip:guest1", IsGuest: true, Kind: "clarify_answer", Policy: cfg,
	}); !errors.Is(err, ErrClarifyNotPending) {
		t.Fatalf("forged clarify_answer err = %v, want ErrClarifyNotPending", err)
	}
	var forgedActive, forgedLedger int
	if err := db.db.QueryRow("SELECT COUNT(*) FROM active_runs WHERE project_id = ?", pNoPending).Scan(&forgedActive); err != nil {
		t.Fatal(err)
	}
	if err := db.db.QueryRow("SELECT COUNT(*) FROM usage_ledger WHERE run_id IN ('run_forged_plan','run_forged_clarify')").Scan(&forgedLedger); err != nil {
		t.Fatal(err)
	}
	if forgedActive != 0 || forgedLedger != 0 {
		t.Fatalf("forged continuations left rows: active=%d ledger=%d", forgedActive, forgedLedger)
	}

	// (a) First plan_approve on a real pending plan succeeds even with 0 remaining credits (and even GuestDailyCredits=0).
	exhaustedCfg := QuotaConfig{DefaultDailyCredits: 1, GuestDailyCredits: 15, Timezone: time.UTC}
	if _, err := db.BeginRunWithQuota(pPlan, "run_approve_1", "approve", &RunQuotaCheck{
		Subject: "ip:guest1", IsGuest: true, Kind: "plan_approve", ParentRunID: "run_plan_parent", Policy: exhaustedCfg,
	}); err != nil {
		t.Fatalf("first plan_approve should bypass personal quota, got: %v", err)
	}
	// Simulate user stopping/failing before commit (pending plan remains on project).
	if err := db.FinishRunWithUsage(pPlan, "run_approve_1", 0, events.Event{ProjectID: pPlan, RunID: "run_approve_1", Type: events.RunError}, &RunUsageSettlement{
		RunID: "run_approve_1", Outcome: "error", CommittedVersion: 0,
	}); err != nil {
		t.Fatal(err)
	}
	// (b) Replaying plan_approve on the SAME pending plan after stop/error is blocked with ErrQuotaExceeded when remaining is 0!
	if _, err := db.BeginRunWithQuota(pPlan, "run_approve_replay", "approve", &RunQuotaCheck{
		Subject: "ip:guest1", IsGuest: true, Kind: "plan_approve", ParentRunID: "run_plan_parent", Policy: exhaustedCfg,
	}); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("replayed plan_approve err = %v, want ErrQuotaExceeded", err)
	}

	// Same once-only exemption + replay block for clarify_answer on a real PendingClarify.
	pClarify, _ := db.CreateOwnedProject("own_g", "p_clarify")
	if err := db.SetPendingClarify(pClarify, &engine.PendingClarify{RunID: "run_clarify_parent"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.BeginRunWithQuota(pClarify, "run_clarify_1", "answer", &RunQuotaCheck{
		Subject: "ip:guest1", IsGuest: true, Kind: "clarify_answer", Policy: exhaustedCfg,
	}); err != nil {
		t.Fatalf("first clarify_answer should bypass personal quota, got: %v", err)
	}
	if err := db.FinishRunWithUsage(pClarify, "run_clarify_1", 0, events.Event{ProjectID: pClarify, RunID: "run_clarify_1", Type: events.RunFinished}, &RunUsageSettlement{
		RunID: "run_clarify_1", Outcome: "done", TokensIn: 1000, TokensOut: 500, CostUSDMicros: 25_000, Credits: 3, Model: "gpt-6.2-sol",
	}); err != nil {
		t.Fatal(err)
	}
	var settledCost int
	var settledStatus, settledParent string
	if err := db.db.QueryRow("SELECT status, cost, parent_run_id FROM usage_ledger WHERE run_id = 'run_clarify_1'").Scan(&settledStatus, &settledCost, &settledParent); err != nil {
		t.Fatal(err)
	}
	if settledStatus != "charged" || settledCost != 3 || settledParent != "run_clarify_parent" {
		t.Fatalf("clarify_answer ledger = (%q, %d, %q), want (charged, 3, run_clarify_parent)", settledStatus, settledCost, settledParent)
	}
	if _, err := db.BeginRunWithQuota(pClarify, "run_clarify_replay", "answer", &RunQuotaCheck{
		Subject: "ip:guest1", IsGuest: true, Kind: "clarify_answer", Policy: exhaustedCfg,
	}); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("replayed clarify_answer err = %v, want ErrQuotaExceeded", err)
	}
}

func TestMicroUSDAccumulationBonusGrantAndSettlements(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	cfg := QuotaConfig{DefaultDailyCredits: 10, GuestDailyCredits: 5, Timezone: time.UTC}
	p1, _ := db.CreateOwnedProject("usr_m", "p1")
	p2, _ := db.CreateOwnedProject("usr_m", "p2")

	// Two small runs costing 3,000 + 4,000 = 7,000 micros -> 1 credit total (not 2!).
	if _, err := db.BeginRunWithQuota(p1, "run_small_1", "q1", &RunQuotaCheck{Subject: "usr_m", Kind: "chat", Policy: cfg}); err != nil {
		t.Fatal(err)
	}
	if err := db.SettleRunUsage(RunUsageSettlement{RunID: "run_small_1", Outcome: "done", TokensIn: 2000, TokensOut: 1000, CostUSDMicros: 3_000, Credits: 1}); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishRun(events.Event{ProjectID: p1, RunID: "run_small_1", Type: events.RunFinished}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.BeginRunWithQuota(p2, "run_small_2", "q2", &RunQuotaCheck{Subject: "usr_m", Kind: "chat", Policy: cfg}); err != nil {
		t.Fatal(err)
	}
	if err := db.SettleRunUsage(RunUsageSettlement{RunID: "run_small_2", Outcome: "done", TokensIn: 2000, TokensOut: 1500, CostUSDMicros: 4_000, Credits: 1}); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishRun(events.Event{ProjectID: p2, RunID: "run_small_2", Type: events.RunFinished}); err != nil {
		t.Fatal(err)
	}
	st, err := db.GetQuotaStatus("usr_m", false, false, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	// Each settled run is billed its integer credit cost (1 + 1 = 2) so daily quota matches per-run timeline pills.
	if st.Used != 2 || st.Remaining != 8 {
		t.Fatalf("per-run credit reconciliation: got %+v, want used=2 remaining=8", st)
	}

	// Stopped with partial usage -> charged; stopped with zero usage -> refunded; error with no commit -> refunded.
	if _, err := db.BeginRunWithQuota(p1, "run_stop_partial", "s1", &RunQuotaCheck{Subject: "usr_m", Kind: "chat", Policy: cfg}); err != nil {
		t.Fatal(err)
	}
	if err := db.SettleRunUsage(RunUsageSettlement{RunID: "run_stop_partial", Outcome: "stopped", TokensIn: 1000, TokensOut: 400, CostUSDMicros: 12_000, Credits: 2}); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishRun(events.Event{ProjectID: p1, RunID: "run_stop_partial", Type: events.RunFinished}); err != nil {
		t.Fatal(err)
	}

	if _, err := db.BeginRunWithQuota(p2, "run_stop_zero", "s2", &RunQuotaCheck{Subject: "usr_m", Kind: "chat", Policy: cfg}); err != nil {
		t.Fatal(err)
	}
	if err := db.SettleRunUsage(RunUsageSettlement{RunID: "run_stop_zero", Outcome: "stopped"}); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishRun(events.Event{ProjectID: p2, RunID: "run_stop_zero", Type: events.RunFinished}); err != nil {
		t.Fatal(err)
	}

	if _, err := db.BeginRunWithQuota(p1, "run_err_refund", "e1", &RunQuotaCheck{Subject: "usr_m", Kind: "chat", Policy: cfg}); err != nil {
		t.Fatal(err)
	}
	if err := db.SettleRunUsage(RunUsageSettlement{RunID: "run_err_refund", Outcome: "error", CommittedVersion: 0, TokensIn: 500, CostUSDMicros: 5_000, Model: "gpt-6.2-sol"}); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishRun(events.Event{ProjectID: p1, RunID: "run_err_refund", Type: events.RunError}); err != nil {
		t.Fatal(err)
	}

	// Total charged credits = 1 + 1 + 2 = 4 (run_stop_zero and run_err_refund are refunded).
	st, err = db.GetQuotaStatus("usr_m", false, false, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if st.Used != 4 || st.Remaining != 6 {
		t.Fatalf("after stop/error settlements: got %+v, want used=4 remaining=6", st)
	}
	// Error row still persisted tokens_in & cost_usd_micros for audit.
	var errStatus string
	var errTokensIn int
	var errMicros int64
	if err := db.db.QueryRow("SELECT status, tokens_in, cost_usd_micros FROM usage_ledger WHERE run_id = 'run_err_refund'").Scan(&errStatus, &errTokensIn, &errMicros); err != nil {
		t.Fatal(err)
	}
	if errStatus != "refunded" || errTokensIn != 500 || errMicros != 5_000 {
		t.Fatalf("error row = (%q, %d, %d)", errStatus, errTokensIn, errMicros)
	}

	// AddRunUsage adds async visual usage atomically and updates cost on charged row.
	if err := db.AddRunUsage("run_small_1", 1000, 500, 3, 45_000, llm.DefaultPricingTable()); err != nil {
		t.Fatal(err)
	}
	// run_small_1 now has 3000 + 45000 = 48000 micros -> cost = 5 credits.
	var updatedCost, updatedImages int
	var updatedMicros int64
	if err := db.db.QueryRow("SELECT cost, image_count, cost_usd_micros FROM usage_ledger WHERE run_id = 'run_small_1'").Scan(&updatedCost, &updatedImages, &updatedMicros); err != nil {
		t.Fatal(err)
	}
	if updatedCost != 5 || updatedImages != 3 || updatedMicros != 48_000 {
		t.Fatalf("AddRunUsage result = (cost=%d img=%d micros=%d)", updatedCost, updatedImages, updatedMicros)
	}
	// AddRunUsage on refunded row must NOT change status or cost.
	if err := db.AddRunUsage("run_err_refund", 100, 100, 1, 15_000, llm.DefaultPricingTable()); err != nil {
		t.Fatal(err)
	}
	var refundedStatus string
	var refundedCost int
	if err := db.db.QueryRow("SELECT status, cost FROM usage_ledger WHERE run_id = 'run_err_refund'").Scan(&refundedStatus, &refundedCost); err != nil {
		t.Fatal(err)
	}
	if refundedStatus != "refunded" || refundedCost != 0 {
		t.Fatalf("AddRunUsage altered refunded row: status=%q cost=%d", refundedStatus, refundedCost)
	}
	// AddRunUsage on unknown run_id returns nil and does not insert an orphan row.
	if err := db.AddRunUsage("run_nonexistent", 100, 100, 1, 15_000, llm.DefaultPricingTable()); err != nil {
		t.Fatal(err)
	}
	var orphanCount int
	if err := db.db.QueryRow("SELECT COUNT(*) FROM usage_ledger WHERE run_id = 'run_nonexistent'").Scan(&orphanCount); err != nil {
		t.Fatal(err)
	}
	if orphanCount != 0 {
		t.Fatalf("AddRunUsage inserted orphan row")
	}

	// Admin negative bonus grant reduces used, floored at 0.
	day, _ := QuotaDay(time.Now(), cfg.Timezone)
	if _, err := db.db.Exec(`
		INSERT INTO usage_ledger(run_id, subject, project_id, kind, day, cost, cost_usd_micros, status, created_at)
		VALUES ('grant_1', 'usr_m', '', 'admin_grant', ?, -100, -1000000, 'charged', ?)`,
		day, time.Now().UTC().Format(authTimeLayout),
	); err != nil {
		t.Fatal(err)
	}
	st, err = db.GetQuotaStatus("usr_m", false, false, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if st.Used != 0 || st.Remaining != 10 {
		t.Fatalf("after bonus grant: got %+v, want used=0 remaining=10", st)
	}
}

func TestRecoverRunsRefundsReservedAndChargesCommitted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recover-quota.db")
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	pUncommitted, _ := db.CreateOwnedProject("usr_rec", "uncommitted")
	pCommitted, _ := db.CreateOwnedProject("usr_rec", "committed")

	cfg := DefaultQuotaConfig()
	if _, err := db.BeginRunWithQuota(pUncommitted, "run_uncommitted", "hi", &RunQuotaCheck{Subject: "usr_rec", Kind: "chat", Policy: cfg}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.BeginRunWithQuota(pCommitted, "run_committed", "hi", &RunQuotaCheck{Subject: "usr_rec", Kind: "chat", Policy: cfg}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CommitRunVersion(pCommitted, "run_committed", engine.Version{Code: "<html></html>"}); err != nil {
		t.Fatal(err)
	}
	// Also test a reserved row WITHOUT an active_runs row whose RUN_FINISHED(done) already committed:
	// RecoverRuns MUST settle it as charged (not refunded).
	pFinished, _ := db.CreateOwnedProject("usr_rec_done", "finished_orphaned")
	if _, err := db.BeginRunWithQuota(pFinished, "run_already_done", "hi", &RunQuotaCheck{Subject: "usr_rec_done", Kind: "chat", Policy: cfg}); err != nil {
		t.Fatal(err)
	}
	// Simulate crash after FinishRun committed RUN_FINISHED(done) without settling usage_ledger.
	if err := db.FinishRun(events.Event{
		ProjectID: pFinished,
		RunID:     "run_already_done",
		TS:        time.Now().UTC().Format(time.RFC3339Nano),
		Type:      events.RunFinished,
		Payload:   []byte(`{"status":"done","version":1}`),
	}); err != nil {
		t.Fatal(err)
	}
	// Add recorded positive micros to verify cost calculation uses MAX(1, ceil(cost_usd_micros/10000)).
	if _, err := db.db.Exec("UPDATE usage_ledger SET cost_usd_micros = 45000 WHERE run_id = 'run_already_done'"); err != nil {
		t.Fatal(err)
	}

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.RecoverRuns(); err != nil {
		t.Fatal(err)
	}

	var st1, out1 string
	var cost1 int
	if err := db.db.QueryRow("SELECT status, cost, outcome FROM usage_ledger WHERE run_id = 'run_uncommitted'").Scan(&st1, &cost1, &out1); err != nil {
		t.Fatal(err)
	}
	if st1 != "refunded" || cost1 != 0 || out1 != "server_restart" {
		t.Fatalf("uncommitted recovered row = (%q, %d, %q)", st1, cost1, out1)
	}

	var st2, out2 string
	var cost2 int
	if err := db.db.QueryRow("SELECT status, cost, outcome FROM usage_ledger WHERE run_id = 'run_committed'").Scan(&st2, &cost2, &out2); err != nil {
		t.Fatal(err)
	}
	if st2 != "charged" || cost2 != 1 || out2 != "done" {
		t.Fatalf("committed recovered row = (%q, %d, %q)", st2, cost2, out2)
	}

	var st3, out3 string
	var cost3 int
	if err := db.db.QueryRow("SELECT status, cost, outcome FROM usage_ledger WHERE run_id = 'run_already_done'").Scan(&st3, &cost3, &out3); err != nil {
		t.Fatal(err)
	}
	if st3 != "charged" || cost3 != 5 || out3 != "done" {
		t.Fatalf("already-finished recovered row = (%q, %d, %q), want (charged, 5, done)", st3, cost3, out3)
	}
}

func TestQuotaTimezoneAdminBypassAndGlobalCaps(t *testing.T) {
	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	// 2026-11-30 16:30:00 UTC is 2026-12-01 00:30:00 Asia/Shanghai.
	instant := time.Date(2026, 11, 30, 16, 30, 0, 0, time.UTC)
	dayUTC, resetUTC := QuotaDay(instant, time.UTC)
	daySH, resetSH := QuotaDay(instant, shanghai)
	if dayUTC != "2026-11-30" || resetUTC.Format(time.RFC3339) != "2026-12-01T00:00:00Z" {
		t.Fatalf("UTC day=%s reset=%s", dayUTC, resetUTC.Format(time.RFC3339))
	}
	if daySH != "2026-12-01" || resetSH.Format(time.RFC3339) != "2026-12-01T16:00:00Z" {
		t.Fatalf("Shanghai day=%s reset=%s", daySH, resetSH.Format(time.RFC3339))
	}

	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	p1, _ := db.CreateOwnedProject("usr_admin", "a1")
	p2, _ := db.CreateOwnedProject("usr_admin", "a2")
	p3, _ := db.CreateOwnedProject("own_g", "g1")

	// GuestDailyCredits == 0 -> ErrGuestGenerationDisabled.
	disabledGuestCfg := QuotaConfig{DefaultDailyCredits: 10, GuestDailyCredits: 0, Timezone: time.UTC}
	if _, err := db.BeginRunWithQuota(p3, "run_g_disabled", "hi", &RunQuotaCheck{Subject: "ip:g1", IsGuest: true, Kind: "chat", Policy: disabledGuestCfg}); !errors.Is(err, ErrGuestGenerationDisabled) {
		t.Fatalf("disabled guest err = %v, want ErrGuestGenerationDisabled", err)
	}

	// Admin bypasses personal quota (even with DefaultDailyCredits=1), but obeys GlobalDailyCap (including incoming 30-credit estimate)!
	capCfg := QuotaConfig{DefaultDailyCredits: 1, GuestDailyCredits: 5, GlobalDailyCap: 31, GuestGlobalDailyCap: 30, Timezone: time.UTC}
	if _, err := db.BeginRunWithQuota(p1, "run_adm_1", "hi", &RunQuotaCheck{Subject: "usr_admin", IsAdmin: true, Kind: "chat", Policy: capCfg}); err != nil {
		t.Fatalf("admin run 1 failed: %v", err)
	}
	if err := db.FinishRunWithUsage(p1, "run_adm_1", 0, events.Event{ProjectID: p1, RunID: "run_adm_1", Type: events.RunFinished}, &RunUsageSettlement{
		RunID: "run_adm_1", Outcome: "done", CostUSDMicros: 20_000, Credits: 2,
	}); err != nil {
		t.Fatal(err)
	}
	// Global spend is 2 + incoming 30 = 32 > 31 -> even admin gets ErrCapacityExhausted!
	if _, err := db.BeginRunWithQuota(p2, "run_adm_2", "hi", &RunQuotaCheck{Subject: "usr_admin", IsAdmin: true, Kind: "chat", Policy: capCfg}); !errors.Is(err, ErrCapacityExhausted) {
		t.Fatalf("admin run 2 over global cap err = %v, want ErrCapacityExhausted", err)
	}
	// Raise global cap to 60 -> admin succeeds despite DefaultDailyCredits=1 and having used 2!
	// While admin's run_adm_2 is reserved (in-flight estimate = 30), total = 2 + 30 = 32 <= 60.
	capCfg.GlobalDailyCap = 60
	capCfg.GuestGlobalDailyCap = 30
	if _, err := db.BeginRunWithQuota(p2, "run_adm_2", "hi", &RunQuotaCheck{Subject: "usr_admin", IsAdmin: true, Kind: "chat", Policy: capCfg}); err != nil {
		t.Fatalf("admin bypass personal quota failed: %v", err)
	}
	if err := db.FinishRunWithUsage(p2, "run_adm_2", 0, events.Event{ProjectID: p2, RunID: "run_adm_2", Type: events.RunFinished}, &RunUsageSettlement{
		RunID: "run_adm_2", Outcome: "done", CostUSDMicros: 10_000, Credits: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// Guest global cap of 30: guest 1 (0 + 30 <= 30) succeeds; guest 2 (30 + 30 = 60 > 30) immediately hits ErrCapacityExhausted!
	if _, err := db.BeginRunWithQuota(p3, "run_guest_cap1", "hi", &RunQuotaCheck{Subject: "ip:g1", IsGuest: true, Kind: "chat", Policy: capCfg}); err != nil {
		t.Fatalf("guest cap run 1 failed: %v", err)
	}
	p4, _ := db.CreateOwnedProject("own_g2", "g2")
	if _, err := db.BeginRunWithQuota(p4, "run_guest_cap2", "hi", &RunQuotaCheck{Subject: "ip:g2", IsGuest: true, Kind: "chat", Policy: capCfg}); !errors.Is(err, ErrCapacityExhausted) {
		t.Fatalf("guest cap run 2 err = %v, want ErrCapacityExhausted", err)
	}
	// Multi-subject concurrency against GlobalDailyCap=60: spend=3, guest 1 in-flight=30 -> incoming user A (+30) makes 63 > 60 -> REJECTED!
	pUserA, _ := db.CreateOwnedProject("usr_a", "ua")
	pUserB, _ := db.CreateOwnedProject("usr_b", "ub")
	if _, err := db.BeginRunWithQuota(pUserA, "run_ua_over", "hi", &RunQuotaCheck{Subject: "usr_a", Kind: "chat", Policy: capCfg}); !errors.Is(err, ErrCapacityExhausted) {
		t.Fatalf("user A pushing total to 63/60 should fail with ErrCapacityExhausted, got %v", err)
	}
	// Exact boundary GlobalDailyCap=63: 3 + 30 + 30 = 63 <= 63 -> ACCEPTED! Then user B (93 > 63) -> REJECTED!
	capCfg.GlobalDailyCap = 63
	if _, err := db.BeginRunWithQuota(pUserA, "run_ua_1", "hi", &RunQuotaCheck{Subject: "usr_a", Kind: "chat", Policy: capCfg}); err != nil {
		t.Fatalf("user A at exact boundary 63/63 failed: %v", err)
	}
	if _, err := db.BeginRunWithQuota(pUserB, "run_ub_1", "hi", &RunQuotaCheck{Subject: "usr_b", Kind: "chat", Policy: capCfg}); !errors.Is(err, ErrCapacityExhausted) {
		t.Fatalf("user B multi-subject global concurrency err = %v, want ErrCapacityExhausted", err)
	}
	// Refunded run with positive cost_usd_micros STILL advances global cap (while negative admin bonus grant does NOT offset it!).
	if err := db.FinishRunWithUsage(p3, "run_guest_cap1", 0, events.Event{ProjectID: p3, RunID: "run_guest_cap1", Type: events.RunError}, &RunUsageSettlement{
		RunID: "run_guest_cap1", Outcome: "error", CommittedVersion: 0, CostUSDMicros: 570_000, // 57 credits of real upstream spend before error!
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishRunWithUsage(pUserA, "run_ua_1", 0, events.Event{ProjectID: pUserA, RunID: "run_ua_1", Type: events.RunFinished}, &RunUsageSettlement{
		RunID: "run_ua_1", Outcome: "done", CostUSDMicros: 10_000, Credits: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// Insert a huge negative admin bonus grant (-1000 credits): must NOT offset GlobalDailyCap!
	dayNow, _ := QuotaDay(time.Now(), capCfg.Timezone)
	if _, err := db.db.Exec(`
		INSERT INTO usage_ledger(run_id, subject, project_id, kind, day, cost, cost_usd_micros, status, created_at)
		VALUES ('grant_neg', 'usr_b', '', 'admin_grant', ?, -1000, -10000000, 'charged', ?)`,
		dayNow, time.Now().UTC().Format(authTimeLayout),
	); err != nil {
		t.Fatal(err)
	}
	// Global real positive spend is now: 2 + 1 + 57 (refunded!) + 1 = 61, plus incoming 30 = 91 > 63 -> user B still hits ErrCapacityExhausted!
	if _, err := db.BeginRunWithQuota(pUserB, "run_ub_2", "hi", &RunQuotaCheck{Subject: "usr_b", Kind: "chat", Policy: capCfg}); !errors.Is(err, ErrCapacityExhausted) {
		t.Fatalf("refunded positive spend + negative grant should still hit ErrCapacityExhausted, got %v", err)
	}
	// Meanwhile guest 1's personal quota was refunded (0 used)!
	g1St, err := db.GetQuotaStatus("ip:g1", true, false, nil, capCfg)
	if err != nil {
		t.Fatal(err)
	}
	if g1St.Used != 0 || g1St.Remaining != 5 {
		t.Fatalf("refunded guest personal quota should be 0 used, got %+v", g1St)
	}
}

func TestAuthAdminPromoteDisableAndMigration(t *testing.T) {
	// Test idempotent migration from legacy users table lacking role/status/daily_quota/last_login_at.
	path := filepath.Join(t.TempDir(), "legacy-auth.db")
	rawDB, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`
		CREATE TABLE projects (id TEXT PRIMARY KEY, owner TEXT NOT NULL, name TEXT NOT NULL, publish_slug TEXT UNIQUE, published_version_n INTEGER NOT NULL DEFAULT 0, clarify_used INTEGER NOT NULL DEFAULT 0, pending_clarify_json TEXT NOT NULL DEFAULT 'null', created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL);
		CREATE TABLE versions (project_id TEXT NOT NULL, n INTEGER NOT NULL, code TEXT NOT NULL, spec_json TEXT NOT NULL, report_json TEXT NOT NULL, screenshot_png BLOB, score_json TEXT NOT NULL, flagged INTEGER NOT NULL, unverified INTEGER NOT NULL, parent_n INTEGER NOT NULL, route TEXT NOT NULL, source_message TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(project_id, n));
		CREATE TABLE active_runs (project_id TEXT PRIMARY KEY, run_id TEXT NOT NULL, started_at INTEGER NOT NULL);
		CREATE TABLE app_records (app_id TEXT NOT NULL, collection TEXT NOT NULL, id TEXT NOT NULL, data_json TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY(app_id, collection, id));
		CREATE TABLE reserved_slugs (slug TEXT PRIMARY KEY, project_id TEXT NOT NULL, created_at TEXT NOT NULL);
		CREATE TABLE users (id TEXT PRIMARY KEY, email TEXT NOT NULL UNIQUE, name TEXT NOT NULL, password_hash TEXT NOT NULL, created_at TEXT NOT NULL, updated_at TEXT NOT NULL);
		INSERT INTO users(id, email, name, password_hash, created_at, updated_at) VALUES ('usr_legacy1', 'legacy@example.com', 'Legacy', 'h', '2026-01-01T00:00:00.000000000Z', '2026-01-01T00:00:00.000000000Z');
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawDB.Close()

	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open legacy DB: %v", err)
	}
	defer db.Close()

	legacy, err := db.UserByEmail("legacy@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if legacy.Role != "user" || legacy.Status != "active" || legacy.DailyQuota != nil {
		t.Fatalf("migrated legacy user = %+v", legacy)
	}

	// Promote legacy user to admin.
	promoted, err := db.PromoteUserToAdmin("LEGACY@example.com")
	if err != nil || promoted.Role != "admin" {
		t.Fatalf("PromoteUserToAdmin = %+v, %v", promoted, err)
	}

	// CreateAdminUser.
	hash, err := HashPassword("admin-secret-123")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := db.CreateAdminUser("boss@example.com", "Boss", hash)
	if err != nil || admin.Role != "admin" || admin.Status != "active" {
		t.Fatalf("CreateAdminUser = %+v, %v", admin, err)
	}

	// CreateSession stamps last_login_at.
	tok, err := db.CreateSession(admin.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	sessUser, err := db.SessionUser(tok)
	if err != nil || sessUser.Role != "admin" || sessUser.LastLoginAt == "" {
		t.Fatalf("SessionUser = %+v, %v", sessUser, err)
	}

	// DisableUser revokes sessions and blocks SessionUser immediately.
	if err := db.DisableUser(admin.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SessionUser(tok); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("disabled user SessionUser err = %v, want ErrNotFound", err)
	}
	// Even if a session row were inserted directly while disabled, SessionUser's active join still rejects it.
	if _, err := db.CreateSession(admin.ID, time.Hour); err != nil {
		t.Fatal(err)
	}
	// Re-check via another token: CreateSession inserts a session row, SessionUser must still reject!
	tok2, err := db.CreateSession(admin.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SessionUser(tok2); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("disabled user with active session row still rejected: err = %v", err)
	}
}

func TestLegacyPhaseADBMigratesParentRunID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy-phase-a.db")
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	// Seed a 2cbd746-era usage_ledger table WITHOUT parent_run_id plus an existing ledger row.
	if _, err := raw.Exec(`
		CREATE TABLE usage_ledger (
			run_id TEXT PRIMARY KEY,
			subject TEXT NOT NULL,
			project_id TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			day TEXT NOT NULL,
			cost INTEGER NOT NULL DEFAULT 0,
			tokens_in INTEGER NOT NULL DEFAULT 0,
			tokens_out INTEGER NOT NULL DEFAULT 0,
			image_count INTEGER NOT NULL DEFAULT 0,
			cost_usd_micros INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL CHECK (status IN ('reserved','charged','refunded')),
			outcome TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			settled_at TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO usage_ledger(run_id, subject, project_id, kind, day, cost, cost_usd_micros, status, created_at)
		VALUES ('run_old', 'usr_1', 'p_old', 'chat', '2026-11-30', 5, 50000, 'charged', '2026-11-30T00:00:00Z');
	`); err != nil {
		raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}

	// Opening with current sqlitestore.Open MUST succeed and add parent_run_id + index cleanly.
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open legacy Phase A DB failed: %v", err)
	}
	var parentRunID string
	if err := db.db.QueryRow(`SELECT parent_run_id FROM usage_ledger WHERE run_id = 'run_old'`).Scan(&parentRunID); err != nil {
		db.Close()
		t.Fatalf("query parent_run_id after migration: %v", err)
	}
	if parentRunID != "" {
		db.Close()
		t.Fatalf("expected empty parent_run_id for legacy row, got %q", parentRunID)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopening the upgraded DB must also succeed cleanly.
	db2, err := Open(path)
	if err != nil {
		t.Fatalf("re-open upgraded DB failed: %v", err)
	}
	defer db2.Close()
}
