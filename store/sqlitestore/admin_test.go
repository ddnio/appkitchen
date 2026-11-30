package sqlitestore

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
)

func TestAdminOverviewStats(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	day := "2026-11-30"
	yesterday := "2026-11-29"

	// Empty DB returns zeroed stats without scan errors.
	empty, err := db.AdminOverview(day, shanghai, 500)
	if err != nil {
		t.Fatalf("AdminOverview empty: %v", err)
	}
	if empty.Day != day || empty.Timezone != "Asia/Shanghai" || empty.GlobalDailyCap != 500 ||
		empty.TodayRuns != 0 || empty.TodayCostUSD != 0 || empty.GlobalUsedCredits != 0 ||
		empty.TotalUsers != 0 || empty.TotalProjects != 0 || empty.PublishedProjects != 0 {
		t.Fatalf("unexpected empty overview: %+v", empty)
	}

	hash, err := HashPassword("password123")
	if err != nil {
		t.Fatal(err)
	}
	u1, err := db.CreateAdminUser("admin@example.com", "Admin", hash)
	if err != nil {
		t.Fatal(err)
	}
	u2, err := db.CreateUser("bob@example.com", "Bob", hash)
	if err != nil {
		t.Fatal(err)
	}

	p1, err := db.CreateOwnedProject(u1.ID, "Published App")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveVersion(p1, engine.Version{Code: "<html><body>ok</body></html>"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.Publish(p1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateOwnedProject(u2.ID, "Draft App"); err != nil {
		t.Fatal(err)
	}

	ts := time.Now().UTC().Format(authTimeLayout)
	// 1. Done charged run today: 45,000 micros ($0.045, 5 credits), 1000 in, 500 out, 2 images.
	if _, err := db.db.Exec(`
		INSERT INTO usage_ledger(run_id, subject, project_id, kind, day, cost, tokens_in, tokens_out, image_count, cost_usd_micros, status, outcome, model, duration_ms, created_at, settled_at)
		VALUES ('r_done', ?, ?, 'chat', ?, 5, 1000, 500, 2, 45000, 'charged', 'done', 'gpt-6.2-sol', 1200, ?, ?)`,
		u2.ID, p1, day, ts, ts,
	); err != nil {
		t.Fatal(err)
	}
	// 2. Refunded error run today with real upstream spend: 15,000 micros ($0.015), cost=0.
	if _, err := db.db.Exec(`
		INSERT INTO usage_ledger(run_id, subject, project_id, kind, day, cost, tokens_in, tokens_out, image_count, cost_usd_micros, status, outcome, model, duration_ms, created_at, settled_at)
		VALUES ('r_err', 'ip:guest1', '', 'chat', ?, 0, 300, 100, 0, 15000, 'refunded', 'error', 'gpt-6.2-sol', 500, ?, ?)`,
		day, ts, ts,
	); err != nil {
		t.Fatal(err)
	}
	// 3. Stopped charged run today: 20,000 micros ($0.020, 2 credits).
	if _, err := db.db.Exec(`
		INSERT INTO usage_ledger(run_id, subject, project_id, kind, day, cost, tokens_in, tokens_out, image_count, cost_usd_micros, status, outcome, model, duration_ms, created_at, settled_at)
		VALUES ('r_stop', ?, '', 'chat', ?, 2, 400, 200, 1, 20000, 'charged', 'stopped', 'gpt-6.1-terra', 300, ?, ?)`,
		u2.ID, day, ts, ts,
	); err != nil {
		t.Fatal(err)
	}
	// 4. Reserved in-flight run today (counts as 1 run + 30 credit in-flight estimate in global cap).
	if _, err := db.db.Exec(`
		INSERT INTO usage_ledger(run_id, subject, project_id, kind, day, cost, tokens_in, tokens_out, image_count, cost_usd_micros, status, outcome, model, duration_ms, created_at, settled_at)
		VALUES ('r_res', ?, '', 'chat', ?, 1, 0, 0, 0, 0, 'reserved', '', '', 0, ?, '')`,
		u1.ID, day, ts,
	); err != nil {
		t.Fatal(err)
	}
	// 5. Negative admin_grant today: MUST NOT reduce today_cost_usd, today_credits, global_used_credits, or count as a run!
	if err := db.AdminGrantCredits(AdminActor{UserID: u1.ID, IPHash: "ip:adminhash"}, u2.ID, day, 50, "bonus"); err != nil {
		t.Fatal(err)
	}
	// 6. Yesterday's run: MUST NOT be included in today stats.
	if _, err := db.db.Exec(`
		INSERT INTO usage_ledger(run_id, subject, project_id, kind, day, cost, tokens_in, tokens_out, image_count, cost_usd_micros, status, outcome, model, duration_ms, created_at, settled_at)
		VALUES ('r_yest', ?, '', 'chat', ?, 99, 9999, 9999, 9, 990000, 'charged', 'done', 'gpt-6.2-sol', 900, ?, ?)`,
		u2.ID, yesterday, ts, ts,
	); err != nil {
		t.Fatal(err)
	}

	got, err := db.AdminOverview(day, shanghai, 500)
	if err != nil {
		t.Fatalf("AdminOverview: %v", err)
	}
	if got.TodayRuns != 4 || got.TodayDoneRuns != 1 || got.TodayErrorRuns != 1 || got.TodayStoppedRuns != 1 {
		t.Fatalf("run counts = %+v", got)
	}
	// Positive micros = 45000 + 15000 + 20000 = 80000 -> $0.08
	if math.Abs(got.TodayCostUSD-0.08) > 1e-9 {
		t.Fatalf("today_cost_usd = %f, want 0.08", got.TodayCostUSD)
	}
	// TodayCredits = 5 + 2 + 1 (reserved) = 8
	if got.TodayCredits != 8 {
		t.Fatalf("today_credits = %d, want 8", got.TodayCredits)
	}
	if got.TodayTokensIn != 1700 || got.TodayTokensOut != 800 || got.TodayImages != 3 {
		t.Fatalf("tokens/images = in:%d out:%d img:%d", got.TodayTokensIn, got.TodayTokensOut, got.TodayImages)
	}
	// Distinct subjects among non-grant runs today: u2, ip:guest1, u1 -> 3.
	if got.ActiveUsersToday != 3 {
		t.Fatalf("active_users_today = %d, want 3", got.ActiveUsersToday)
	}
	if got.TotalUsers != 2 || got.TotalProjects != 2 || got.PublishedProjects != 1 {
		t.Fatalf("totals = users:%d projects:%d pub:%d", got.TotalUsers, got.TotalProjects, got.PublishedProjects)
	}
	// Global used credits = r_done (5) + r_err refunded ceil(15000/10000)=2 + r_stop (2) + 1 reserved * 30 = 39 credits.
	if got.GlobalUsedCredits != 39 {
		t.Fatalf("global_used_credits = %d, want 39", got.GlobalUsedCredits)
	}
}

func TestQuotaLedgerReconciliationAcrossOutcomes(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	u, err := db.CreateUser("reconcile@example.com", "hash", "Reconcile User")
	if err != nil {
		t.Fatal(err)
	}
	p1, _ := db.CreateOwnedProject(u.ID, "app1")
	p2, _ := db.CreateOwnedProject(u.ID, "app2")

	cfg := DefaultQuotaConfig()
	cfg.DefaultDailyCredits = 100
	day, _ := QuotaDay(time.Now(), cfg.Timezone)

	type runCase struct {
		projectID string
		runID     string
		outcome   string
		micros    int64
		wantCost  int
	}
	cases := []runCase{
		{p1, "r_done_1", "done", 110_100, 12},
		{p1, "r_stop_1", "stopped", 9_800, 1},
		{p2, "r_plan_1", "waiting_user", 25_800, 3},
		{p2, "r_stop_2", "stopped", 46_800, 5},
		{p1, "r_err_0", "error", 0, 0},
	}
	for _, tc := range cases {
		if _, err := db.BeginRunWithQuota(tc.projectID, tc.runID, "prompt", &RunQuotaCheck{
			Subject: u.ID, Kind: "chat", Policy: cfg,
		}); err != nil {
			t.Fatalf("begin %s: %v", tc.runID, err)
		}
		evType := events.RunFinished
		if tc.outcome == "error" {
			evType = events.RunError
		}
		if err := db.FinishRunWithUsage(
			tc.projectID,
			tc.runID,
			0,
			events.Event{ProjectID: tc.projectID, RunID: tc.runID, Type: evType},
			&RunUsageSettlement{
				RunID:         tc.runID,
				Outcome:       tc.outcome,
				TokensIn:      1000,
				TokensOut:     200,
				CostUSDMicros: tc.micros,
				Credits:       tc.wantCost,
				Model:         "gpt-6.2-sol",
			},
		); err != nil {
			t.Fatalf("finish %s: %v", tc.runID, err)
		}
	}
	// Async 3 concept images on r_plan_1 (+45,000 micros -> 70,800 micros -> 8 credits total for r_plan_1).
	if err := db.AddRunUsage("r_plan_1", 0, 0, 3, 45_000, llm.DefaultPricingTable()); err != nil {
		t.Fatalf("AddRunUsage: %v", err)
	}

	// Expected total integer credits across all runs: 12 + 1 + 8 + 5 + 0 = 26.
	const wantTotalCredits = 26

	quotaStatus, err := db.GetQuotaStatus(u.ID, false, false, nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if quotaStatus.Used != wantTotalCredits || quotaStatus.Remaining != 100-wantTotalCredits {
		t.Fatalf("GetQuotaStatus = %+v, want used=%d remaining=%d", quotaStatus, wantTotalCredits, 100-wantTotalCredits)
	}

	overview, err := db.AdminOverview(day, cfg.Timezone, 0)
	if err != nil {
		t.Fatal(err)
	}
	if overview.TodayCredits != wantTotalCredits || overview.GlobalUsedCredits != wantTotalCredits {
		t.Fatalf("AdminOverview mismatch: today_credits=%d global_used_credits=%d, want both=%d",
			overview.TodayCredits, overview.GlobalUsedCredits, wantTotalCredits)
	}
	if overview.TodayWaitingRuns != 1 || overview.TodayDoneRuns != 1 || overview.TodayStoppedRuns != 2 || overview.TodayErrorRuns != 1 {
		t.Fatalf("AdminOverview outcome breakdown = %+v", overview)
	}

	users, _, err := db.AdminListUsers(u.Email, 1, 10, day, 100)
	if err != nil || len(users) != 1 {
		t.Fatalf("AdminListUsers = (%+v, %v)", users, err)
	}
	if users[0].TodayUsedCredits != wantTotalCredits {
		t.Fatalf("AdminListUsers TodayUsedCredits = %d, want %d", users[0].TodayUsedCredits, wantTotalCredits)
	}
}

func TestAdminListUsersSearchPaginationAndCounts(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	hash, err := HashPassword("password123")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := db.CreateAdminUser("boss@example.com", "Boss Admin", hash)
	if err != nil {
		t.Fatal(err)
	}
	alice, err := db.CreateUser("alice@example.com", "Alice 100% Pro", hash)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := db.CreateUser("bob_dev@example.com", "Bob Builder", hash)
	if err != nil {
		t.Fatal(err)
	}

	// Set personal quota 250 on alice.
	q250 := 250
	if _, err := db.AdminUpdateUser(AdminActor{UserID: admin.ID, IPHash: "ip:a"}, alice.ID, AdminUserPatch{HasDailyQuota: true, DailyQuota: &q250}); err != nil {
		t.Fatal(err)
	}
	// Create 2 projects for alice (1 published).
	p1, _ := db.CreateOwnedProject(alice.ID, "A1")
	_, _ = db.SaveVersion(p1, engine.Version{Code: "<html></html>"})
	_, _, _ = db.Publish(p1, 1)
	_, _ = db.CreateOwnedProject(alice.ID, "A2")

	day := "2026-11-30"
	ts := time.Now().UTC().Format(authTimeLayout)
	if _, err := db.db.Exec(`
		INSERT INTO usage_ledger(run_id, subject, project_id, kind, day, cost, cost_usd_micros, status, outcome, created_at, settled_at)
		VALUES ('r_alice', ?, ?, 'chat', ?, 4, 35000, 'charged', 'done', ?, ?)`,
		alice.ID, p1, day, ts, ts,
	); err != nil {
		t.Fatal(err)
	}

	// Full list with pagination.
	page1, total, err := db.AdminListUsers("", 1, 2, day, 100)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(page1) != 2 {
		t.Fatalf("page1 len=%d total=%d, want 2/3", len(page1), total)
	}
	page2, total2, err := db.AdminListUsers("", 2, 2, day, 100)
	if err != nil {
		t.Fatal(err)
	}
	if total2 != 3 || len(page2) != 1 {
		t.Fatalf("page2 len=%d total=%d, want 1/3", len(page2), total2)
	}

	// Search by literal '%' must match only Alice, not everyone.
	matched, mTotal, err := db.AdminListUsers("100%", 1, 20, day, 100)
	if err != nil {
		t.Fatal(err)
	}
	if mTotal != 1 || len(matched) != 1 || matched[0].ID != alice.ID {
		t.Fatalf("LIKE escape search = %+v (total %d)", matched, mTotal)
	}
	aRow := matched[0]
	if aRow.DailyQuota == nil || *aRow.DailyQuota != 250 || aRow.EffectiveDailyQuota != 250 ||
		aRow.TodayUsedCredits != 4 || aRow.ProjectCount != 2 || aRow.PublishedCount != 1 {
		t.Fatalf("alice row = %+v", aRow)
	}

	// Search by case-insensitive email for bob; check default effective_daily_quota.
	bobRows, bTotal, err := db.AdminListUsers("BOB_DEV", 1, 20, day, 120)
	if err != nil {
		t.Fatal(err)
	}
	if bTotal != 1 || bobRows[0].ID != bob.ID || bobRows[0].DailyQuota != nil || bobRows[0].EffectiveDailyQuota != 120 {
		t.Fatalf("bob row = %+v (total %d)", bobRows, bTotal)
	}

	// Admin has effective_daily_quota = 0 (unlimited).
	adminRows, _, err := db.AdminListUsers("boss@example.com", 1, 20, day, 120)
	if err != nil {
		t.Fatal(err)
	}
	if len(adminRows) != 1 || adminRows[0].EffectiveDailyQuota != 0 {
		t.Fatalf("admin row = %+v", adminRows)
	}
}

func TestAdminUpdateUserInvariantsSessionsAndAudit(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	hash, err := HashPassword("password123")
	if err != nil {
		t.Fatal(err)
	}
	admin1, _ := db.CreateAdminUser("admin1@example.com", "Admin1", hash)
	user1, _ := db.CreateUser("user1@example.com", "User1", hash)

	disabled := "disabled"
	active := "active"
	roleUser := "user"
	roleAdmin := "admin"
	actorAdmin1 := AdminActor{UserID: admin1.ID, IPHash: "ip:adm"}

	// 1. Cannot disable or demote self.
	if _, err := db.AdminUpdateUser(actorAdmin1, admin1.ID, AdminUserPatch{Status: &disabled}); !errors.Is(err, ErrCannotModifySelf) {
		t.Fatalf("disable self err = %v, want ErrCannotModifySelf", err)
	}
	if _, err := db.AdminUpdateUser(actorAdmin1, admin1.ID, AdminUserPatch{Role: &roleUser}); !errors.Is(err, ErrCannotModifySelf) {
		t.Fatalf("demote self err = %v, want ErrCannotModifySelf", err)
	}

	// 2. Cannot disable or demote the last active admin (even if called by another actor ID).
	otherActor := AdminActor{UserID: "usr_other", IPHash: "ip:1"}
	if _, err := db.AdminUpdateUser(otherActor, admin1.ID, AdminUserPatch{Status: &disabled}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("disable last admin err = %v, want ErrLastAdmin", err)
	}
	if _, err := db.AdminUpdateUser(otherActor, admin1.ID, AdminUserPatch{Role: &roleUser}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("demote last admin err = %v, want ErrLastAdmin", err)
	}

	// Failed invariant checks MUST NOT create audit rows.
	audits, total, err := db.AdminListAudit(1, 20)
	if err != nil || total != 0 || len(audits) != 0 {
		t.Fatalf("expected 0 audits after rejected updates, got %d (%+v)", total, audits)
	}

	// 3. Create session for user1, then disable user1 -> session revoked atomically + audit logged.
	tok, err := db.CreateSession(user1.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SessionUser(tok); err != nil {
		t.Fatalf("expected active session before disable: %v", err)
	}
	q50 := 50
	uDisabled, err := db.AdminUpdateUser(actorAdmin1, user1.ID, AdminUserPatch{
		Status:        &disabled,
		HasDailyQuota: true,
		DailyQuota:    &q50,
	})
	if err != nil {
		t.Fatalf("disable user1: %v", err)
	}
	if uDisabled.Status != "disabled" || uDisabled.DailyQuota == nil || *uDisabled.DailyQuota != 50 {
		t.Fatalf("uDisabled = %+v", uDisabled)
	}
	if _, err := db.SessionUser(tok); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("disabled user session must be revoked, got err=%v", err)
	}

	// 4. Reset daily_quota to NULL (HasDailyQuota=true, DailyQuota=nil); omitting leaves it untouched.
	uResetQuota, err := db.AdminUpdateUser(actorAdmin1, user1.ID, AdminUserPatch{
		Status:        &active,
		HasDailyQuota: true,
		DailyQuota:    nil,
	})
	if err != nil {
		t.Fatal(err)
	}
	if uResetQuota.Status != "active" || uResetQuota.DailyQuota != nil {
		t.Fatalf("expected active + nil daily_quota, got %+v", uResetQuota)
	}

	// Negative daily_quota rejected.
	neg := -1
	if _, err := db.AdminUpdateUser(actorAdmin1, user1.ID, AdminUserPatch{HasDailyQuota: true, DailyQuota: &neg}); !errors.Is(err, ErrInvalidAdminInput) {
		t.Fatalf("negative daily_quota err = %v, want ErrInvalidAdminInput", err)
	}

	// 5. Promote user1 to admin, then admin1 can demote user1 safely because admin1 remains active admin.
	if _, err := db.AdminUpdateUser(actorAdmin1, user1.ID, AdminUserPatch{Role: &roleAdmin}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AdminUpdateUser(actorAdmin1, user1.ID, AdminUserPatch{Role: &roleUser}); err != nil {
		t.Fatal(err)
	}

	audits, total, err = db.AdminListAudit(1, 20)
	if err != nil || total != 4 || len(audits) != 4 {
		t.Fatalf("audits total=%d len=%d, want 4", total, len(audits))
	}
	if audits[0].Action != "user.update" || audits[0].ActorEmail != "admin1@example.com" || audits[0].IPHash != "ip:adm" {
		t.Fatalf("latest audit = %+v", audits[0])
	}
}

func TestAdminGrantResetPasswordRunsAndSettings(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	hash, err := HashPassword("original-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	admin, _ := db.CreateAdminUser("admin@example.com", "Admin", hash)
	member, _ := db.CreateUser("member@example.com", "Member", hash)

	cfg := QuotaConfig{DefaultDailyCredits: 10, GuestDailyCredits: 5, GlobalDailyCap: 50, Timezone: time.UTC}
	day, _ := QuotaDay(time.Now(), cfg.Timezone)

	// Consume 10 credits (exhausted).
	proj, _ := db.CreateOwnedProject(member.ID, "P")
	if _, err := db.BeginRunWithQuota(proj, "run_exhaust", "hi", &RunQuotaCheck{Subject: member.ID, Kind: "chat", Policy: cfg}); err != nil {
		t.Fatal(err)
	}
	if err := db.FinishRunWithUsage(proj, "run_exhaust", 0, events.Event{ProjectID: proj, RunID: "run_exhaust", Type: events.RunFinished}, &RunUsageSettlement{
		RunID: "run_exhaust", Outcome: "done", CostUSDMicros: 10 * llm.USDMicrosPerCredit, Credits: 10, Model: "gpt-6.2-sol",
	}); err != nil {
		t.Fatal(err)
	}
	st, err := db.GetQuotaStatus(member.ID, false, false, nil, cfg)
	if err != nil || st.Remaining != 0 {
		t.Fatalf("pre-grant quota = %+v, err=%v", st, err)
	}

	// Grant validation.
	actorAdmin := AdminActor{UserID: admin.ID, IPHash: "ip:a"}
	if err := db.AdminGrantCredits(actorAdmin, member.ID, day, 0, "bad"); !errors.Is(err, ErrInvalidAdminInput) {
		t.Fatalf("grant 0 err = %v", err)
	}
	if err := db.AdminGrantCredits(actorAdmin, member.ID, day, 10001, "bad"); !errors.Is(err, ErrInvalidAdminInput) {
		t.Fatalf("grant 10001 err = %v", err)
	}
	if err := db.AdminGrantCredits(actorAdmin, "usr_missing", day, 5, "missing"); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("grant missing err = %v", err)
	}

	// Valid grant of 6 credits -> used drops from 10 to 4, remaining rises from 0 to 6!
	if err := db.AdminGrantCredits(actorAdmin, member.ID, day, 6, "outage refund"); err != nil {
		t.Fatalf("AdminGrantCredits: %v", err)
	}
	st, err = db.GetQuotaStatus(member.ID, false, false, nil, cfg)
	if err != nil || st.Used != 4 || st.Remaining != 6 {
		t.Fatalf("post-grant quota = %+v, want used=4 remaining=6", st)
	}

	// AdminListRuns returns both the run and the grant with user_email joined.
	runs, runTotal, err := db.AdminListRuns(AdminRunFilter{Subject: member.ID, Day: day, Outcome: "done", Page: 1, Limit: 30})
	if err != nil || runTotal != 2 || len(runs) != 2 {
		t.Fatalf("AdminListRuns = %+v (total %d, err %v)", runs, runTotal, err)
	}
	if runs[0].UserEmail != "member@example.com" || runs[1].UserEmail != "member@example.com" {
		t.Fatalf("expected user_email joined on runs: %+v", runs)
	}

	// AdminResetUserPassword revokes session, updates password, never logs password in admin_audit.
	oldTok, err := db.CreateSession(member.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	tempPwd, err := db.AdminResetUserPassword(actorAdmin, member.ID)
	if err != nil {
		t.Fatalf("AdminResetUserPassword: %v", err)
	}
	if len(tempPwd) != 14 {
		t.Fatalf("temp password len = %d, want 14", len(tempPwd))
	}
	if _, err := db.SessionUser(oldTok); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("old session should be invalidated after password reset, got %v", err)
	}
	reloaded, err := db.UserByEmail("member@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(tempPwd, reloaded.PasswordHash) || VerifyPassword("original-pass-123", reloaded.PasswordHash) {
		t.Fatal("password hash was not properly rotated")
	}

	// AdminUpdateSettings atomically upserts allowed keys and logs settings.update; rejects bad keys/values.
	if err := db.AdminUpdateSettings(actorAdmin, map[string]any{"unknown_key": 1}); !errors.Is(err, ErrInvalidAdminInput) {
		t.Fatalf("unknown setting key err = %v", err)
	}
	if err := db.AdminUpdateSettings(actorAdmin, map[string]any{"daily_credit_quota": -5}); !errors.Is(err, ErrInvalidAdminInput) {
		t.Fatalf("negative quota err = %v", err)
	}
	if err := db.AdminUpdateSettings(actorAdmin, map[string]any{"registration_mode": "invite"}); !errors.Is(err, ErrInvalidAdminInput) {
		t.Fatalf("invalid registration_mode err = %v", err)
	}
	if err := db.AdminUpdateSettings(actorAdmin, map[string]any{
		"daily_credit_quota":       200,
		"guest_daily_credit_quota": 0,
		"registration_mode":        "closed",
	}); err != nil {
		t.Fatalf("AdminUpdateSettings: %v", err)
	}
	rawSettings, err := db.GetSiteSettings("daily_credit_quota", "guest_daily_credit_quota", "registration_mode")
	if err != nil {
		t.Fatal(err)
	}
	if string(rawSettings["daily_credit_quota"]) != "200" ||
		string(rawSettings["guest_daily_credit_quota"]) != "0" ||
		string(rawSettings["registration_mode"]) != `"closed"` {
		t.Fatalf("stored settings = %+v", rawSettings)
	}

	// Verify audit trail newest-first and NEVER contains tempPwd.
	audits, auditTotal, err := db.AdminListAudit(1, 20)
	if err != nil || auditTotal != 3 || len(audits) != 3 {
		t.Fatalf("audits = %+v (total %d, err %v)", audits, auditTotal, err)
	}
	if audits[0].Action != "settings.update" || audits[1].Action != "user.reset_password" || audits[2].Action != "quota.grant" {
		t.Fatalf("unexpected audit order: %+v", audits)
	}
	if audits[1].DetailJSON != "{}" || strings.Contains(audits[1].DetailJSON, tempPwd) {
		t.Fatalf("password reset audit must be {} and never contain password, got %q", audits[1].DetailJSON)
	}
}

func TestAdminWritesReverifySessionInsideTx(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	hash, err := HashPassword("password123")
	if err != nil {
		t.Fatal(err)
	}
	admin1, _ := db.CreateAdminUser("a1@example.com", "Admin1", hash)
	admin2, _ := db.CreateAdminUser("a2@example.com", "Admin2", hash)
	member, _ := db.CreateUser("member@example.com", "Member", hash)
	memberBefore, _ := db.UserByEmail("member@example.com")

	day := "2026-11-30"
	disabled := "disabled"
	roleUser := "user"

	assertAllWritesRejected := func(t *testing.T, actor AdminActor, wantErr error) {
		t.Helper()
		_, beforeAuditTotal, err := db.AdminListAudit(1, 100)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.AdminUpdateUser(actor, member.ID, AdminUserPatch{Status: &disabled}); !errors.Is(err, wantErr) {
			t.Fatalf("AdminUpdateUser err = %v, want %v", err, wantErr)
		}
		if err := db.AdminGrantCredits(actor, member.ID, day, 10, "should fail"); !errors.Is(err, wantErr) {
			t.Fatalf("AdminGrantCredits err = %v, want %v", err, wantErr)
		}
		if _, err := db.AdminResetUserPassword(actor, member.ID); !errors.Is(err, wantErr) {
			t.Fatalf("AdminResetUserPassword err = %v, want %v", err, wantErr)
		}
		if err := db.AdminUpdateSettings(actor, map[string]any{"registration_mode": "closed"}); !errors.Is(err, wantErr) {
			t.Fatalf("AdminUpdateSettings err = %v, want %v", err, wantErr)
		}

		// Verify ZERO mutations and ZERO new audit rows.
		_, afterAuditTotal, err := db.AdminListAudit(1, 100)
		if err != nil {
			t.Fatal(err)
		}
		if afterAuditTotal != beforeAuditTotal {
			t.Fatalf("rejected admin writes created audit rows: before=%d after=%d", beforeAuditTotal, afterAuditTotal)
		}
		mAfter, err := db.UserByEmail("member@example.com")
		if err != nil {
			t.Fatal(err)
		}
		if mAfter.Status != "active" || mAfter.PasswordHash != memberBefore.PasswordHash {
			t.Fatalf("member was mutated despite revoked admin session: %+v", mAfter)
		}
		var grantCount int
		if err := db.db.QueryRow("SELECT COUNT(*) FROM usage_ledger WHERE kind = 'admin_grant'").Scan(&grantCount); err != nil {
			t.Fatal(err)
		}
		if grantCount != 0 {
			t.Fatalf("expected 0 admin_grant rows, got %d", grantCount)
		}
		if _, ok, err := db.GetSiteSetting("registration_mode"); err != nil || ok {
			t.Fatalf("registration_mode should not have been written: ok=%v err=%v", ok, err)
		}
	}

	// Case 1: Logged-out admin session.
	tokLoggedOut, err := db.CreateSession(admin2.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteSession(tokLoggedOut); err != nil {
		t.Fatal(err)
	}
	assertAllWritesRejected(t, AdminActor{UserID: admin2.ID, SessionToken: tokLoggedOut, IPHash: "ip:x"}, ErrAdminSessionInvalid)

	// Case 2: Demoted admin (session still exists and active, but role='user').
	tokDemoted, err := db.CreateSession(admin2.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AdminUpdateUser(AdminActor{UserID: admin1.ID, IPHash: "ip:a1"}, admin2.ID, AdminUserPatch{Role: &roleUser}); err != nil {
		t.Fatal(err)
	}
	assertAllWritesRejected(t, AdminActor{UserID: admin2.ID, SessionToken: tokDemoted, IPHash: "ip:x"}, ErrAdminForbidden)
	assertAllWritesRejected(t, AdminActor{UserID: admin2.ID, SessionToken: tokDemoted, IPHash: "ip:x"}, ErrAdminSessionInvalid)

	// Case 3: Disabled admin (promote back first, get token, then disable).
	roleAdmin := "admin"
	if _, err := db.AdminUpdateUser(AdminActor{UserID: admin1.ID, IPHash: "ip:a1"}, admin2.ID, AdminUserPatch{Role: &roleAdmin}); err != nil {
		t.Fatal(err)
	}
	tokDisabled, err := db.CreateSession(admin2.ID, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.AdminUpdateUser(AdminActor{UserID: admin1.ID, IPHash: "ip:a1"}, admin2.ID, AdminUserPatch{Status: &disabled}); err != nil {
		t.Fatal(err)
	}
	assertAllWritesRejected(t, AdminActor{UserID: admin2.ID, SessionToken: tokDisabled, IPHash: "ip:x"}, ErrAdminSessionInvalid)

	// Case 4: Expired admin session.
	tokExpired, err := db.CreateSession(admin1.ID, -time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	assertAllWritesRejected(t, AdminActor{UserID: admin1.ID, SessionToken: tokExpired, IPHash: "ip:x"}, ErrAdminSessionInvalid)
}

func TestCreateSessionForVerifiedLoginBlocksStaleCredentialsAndDisable(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	oldHash, err := HashPassword("original-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	admin, _ := db.CreateAdminUser("admin@example.com", "Admin", oldHash)
	member, _ := db.CreateUser("member@example.com", "Member", oldHash)

	// 1. After AdminResetUserPassword rotates password_hash, CreateSessionForVerifiedLogin with oldHash MUST fail and create 0 sessions!
	if _, err := db.AdminResetUserPassword(AdminActor{UserID: admin.ID, IPHash: "ip:a"}, member.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateSessionForVerifiedLogin(member.ID, oldHash, time.Hour); !errors.Is(err, ErrCredentialsStale) {
		t.Fatalf("stale password hash err = %v, want ErrCredentialsStale", err)
	}
	var sessCount int
	if err := db.db.QueryRow("SELECT COUNT(*) FROM sessions WHERE user_id = ?", member.ID).Scan(&sessCount); err != nil {
		t.Fatal(err)
	}
	if sessCount != 0 {
		t.Fatalf("expected 0 sessions after stale login rejection, got %d", sessCount)
	}

	// 2. With the new password_hash, CreateSessionForVerifiedLogin succeeds!
	freshUser, err := db.UserByEmail("member@example.com")
	if err != nil {
		t.Fatal(err)
	}
	tok, err := db.CreateSessionForVerifiedLogin(member.ID, freshUser.PasswordHash, time.Hour)
	if err != nil || tok == "" {
		t.Fatalf("valid verified login failed: tok=%q err=%v", tok, err)
	}
	if _, err := db.SessionUser(tok); err != nil {
		t.Fatalf("created session should be valid: %v", err)
	}

	// 3. After AdminUpdateUser disables member, CreateSessionForVerifiedLogin with freshUser.PasswordHash MUST fail with ErrAccountDisabled and leave 0 sessions!
	disabled := "disabled"
	if _, err := db.AdminUpdateUser(AdminActor{UserID: admin.ID, IPHash: "ip:a"}, member.ID, AdminUserPatch{Status: &disabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CreateSessionForVerifiedLogin(member.ID, freshUser.PasswordHash, time.Hour); !errors.Is(err, ErrAccountDisabled) {
		t.Fatalf("disabled account login err = %v, want ErrAccountDisabled", err)
	}
	if err := db.db.QueryRow("SELECT COUNT(*) FROM sessions WHERE user_id = ?", member.ID).Scan(&sessCount); err != nil {
		t.Fatal(err)
	}
	if sessCount != 0 {
		t.Fatalf("expected 0 sessions for disabled user, got %d", sessCount)
	}
}
