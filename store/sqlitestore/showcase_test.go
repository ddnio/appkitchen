package sqlitestore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
)

func setupAdminActorForShowcase(t *testing.T, db *Store, email string) (User, AdminActor) {
	t.Helper()
	hash, err := HashPassword("admin-secret-123")
	if err != nil {
		t.Fatal(err)
	}
	u, err := db.CreateAdminUser(email, "Admin", hash)
	if err != nil {
		t.Fatal(err)
	}
	rawTok, _, err := db.CreateSessionWithClaim(u.ID, "", false, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	return u, AdminActor{
		UserID:       u.ID,
		SessionToken: rawTok,
		IPHash:       "ip:testadmin",
	}
}

func publishVanillaProject(t *testing.T, db *Store, owner, name, slug string, seed map[string][]engine.Record) string {
	t.Helper()
	id, err := db.CreateOwnedProject(owner, name)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.SaveVersion(id, engine.Version{
		Code: "<!doctype html><html><body>" + name + " v1</body></html>",
		Spec: engine.Spec{AppName: name, Summary: name + " summary"},
		Seed: seed,
	})
	if err != nil {
		t.Fatal(err)
	}
	src, err := db.PublicationSource(id, 1)
	if err != nil {
		t.Fatal(err)
	}
	art := artifact(t, "pub-"+slug+"-v1", "<!doctype html><html><body>"+name+"</body></html>")
	if _, err := db.CommitPublicationWithOptions(id, src.N, src.Revision, art, len(seed) > 0, slug); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestShowcaseModesOrderingAndPinnedVersionReview(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, actor := setupAdminActorForShowcase(t, db, "admin@example.com")
	userHash, err := HashPassword("user-pass-123")
	if err != nil {
		t.Fatal(err)
	}
	owner, err := db.CreateUser("maker@example.com", "Maker", userHash)
	if err != nil {
		t.Fatal(err)
	}

	// Default mode on fresh DB is "open".
	mode, err := db.GetShowcaseMode()
	if err != nil {
		t.Fatal(err)
	}
	if mode != ShowcaseModeOpen {
		t.Fatalf("default showcase_mode = %q, want open", mode)
	}

	p1 := publishVanillaProject(t, db, owner.ID, "App One", "app-one", nil)
	time.Sleep(2 * time.Millisecond)
	p2 := publishVanillaProject(t, db, owner.ID, "App Two", "app-two", nil)
	time.Sleep(2 * time.Millisecond)
	p3 := publishVanillaProject(t, db, owner.ID, "App Three", "app-three", nil)

	// Open mode before curation: newest first (p3, p2, p1).
	list, err := db.ListPublishedProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].ID != p3 || list[1].ID != p2 || list[2].ID != p1 {
		t.Fatalf("unexpected open order before curation: %+v", list)
	}

	// Feature p1 (rank 10), feature p2 (rank 5), hide p3.
	if err := db.AdminUpsertShowcaseEntry(actor, p1, ShowcaseStateFeatured, 10); err != nil {
		t.Fatal(err)
	}
	if err := db.AdminUpsertShowcaseEntry(actor, p2, ShowcaseStateFeatured, 5); err != nil {
		t.Fatal(err)
	}
	if err := db.AdminUpsertShowcaseEntry(actor, p3, ShowcaseStateHidden, 0); err != nil {
		t.Fatal(err)
	}

	// Open mode: featured sorted by rank ASC (p2 rank 5, p1 rank 10), p3 hidden.
	list, err = db.ListPublishedProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != p2 || list[1].ID != p1 {
		t.Fatalf("unexpected open order after curation: %+v", list)
	}

	// Switch to curated mode.
	if err := db.AdminSetShowcaseMode(actor, ShowcaseModeCurated); err != nil {
		t.Fatal(err)
	}
	mode, err = db.GetShowcaseMode()
	if err != nil || mode != ShowcaseModeCurated {
		t.Fatalf("showcase_mode = (%q, %v), want curated", mode, err)
	}

	// Add an uncurated p4: invisible in curated mode, visible in open mode (after featured).
	p4 := publishVanillaProject(t, db, owner.ID, "App Four", "app-four", nil)
	list, err = db.ListPublishedProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != p2 || list[1].ID != p1 {
		t.Fatalf("curated mode should only return pinned featured items, got %+v", list)
	}

	// Owner publishes v2 of p2 -> pinned_version_n (1) != published_version_n (2) -> auto-delisted in curated + needs_review=true!
	if _, err := db.SaveVersion(p2, engine.Version{Code: "<html>p2 v2</html>"}); err != nil {
		t.Fatal(err)
	}
	src2, err := db.PublicationSource(p2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CommitPublicationWithOptions(p2, src2.N, src2.Revision, artifact(t, "pub-p2-v2", "<html>p2 v2</html>"), false, "app-two"); err != nil {
		t.Fatal(err)
	}

	list, err = db.ListPublishedProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != p1 {
		t.Fatalf("republished p2 must auto-delist in curated mode until re-reviewed, got %+v", list)
	}

	adminItems, err := db.AdminListShowcase()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]AdminShowcaseItem{}
	for _, it := range adminItems {
		byID[it.ProjectID] = it
	}
	if !byID[p2].NeedsReview || byID[p2].PinnedVersionN != 1 || byID[p2].PublishedVersionN != 2 || byID[p2].OwnerEmail != "maker@example.com" {
		t.Fatalf("expected p2 needs_review=true with pinned=1 published=2, got %+v", byID[p2])
	}
	if byID[p1].NeedsReview || byID[p4].ShowcaseState != ShowcaseStateDefault || byID[p3].ShowcaseState != ShowcaseStateHidden {
		t.Fatalf("unexpected admin showcase states: p1=%+v p3=%+v p4=%+v", byID[p1], byID[p3], byID[p4])
	}

	// Switch back to open mode: p1 (valid featured) sorts before p4 and unreviewed p2.
	if err := db.AdminSetShowcaseMode(actor, ShowcaseModeOpen); err != nil {
		t.Fatal(err)
	}
	list, err = db.ListPublishedProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 || list[0].ID != p1 {
		t.Fatalf("open mode should put valid featured p1 first, got %+v", list)
	}

	// Admin re-approves p2 at v2 -> clears needs_review and restores rank 5 priority.
	if err := db.AdminUpsertShowcaseEntry(actor, p2, ShowcaseStateFeatured, 5); err != nil {
		t.Fatal(err)
	}
	if err := db.AdminSetShowcaseMode(actor, ShowcaseModeCurated); err != nil {
		t.Fatal(err)
	}
	list, err = db.ListPublishedProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != p2 || list[1].ID != p1 {
		t.Fatalf("re-approved p2 should return to curated top slot, got %+v", list)
	}

	// Admin deletes showcase entry for p1 -> removed from curated showcase.
	if err := db.AdminDeleteShowcaseEntry(actor, p1); err != nil {
		t.Fatal(err)
	}
	list, err = db.ListPublishedProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != p2 {
		t.Fatalf("after deleting p1 entry, curated list = %+v", list)
	}
}

func TestShowcaseTakedownAndResetData(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, actor := setupAdminActorForShowcase(t, db, "admin@example.com")

	seed := map[string][]engine.Record{
		"tasks": {
			{"title": "演示任务一", "done": false},
			{"title": "演示任务二", "done": true},
		},
	}
	pid := publishVanillaProject(t, db, "owner_a", "看板演示", "demo-board", seed)

	// Pollute live_demo-board with user records and delete a seed record.
	if _, err := db.Add("live_demo-board", "tasks", engine.Record{"title": "垃圾测试数据"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Add("live_demo-board", "spam", engine.Record{"msg": "junk"}); err != nil {
		t.Fatal(err)
	}
	beforeReset, err := db.List("live_demo-board", "tasks")
	if err != nil || len(beforeReset) != 3 {
		t.Fatalf("expected 3 tasks before reset, got %d (%v)", len(beforeReset), err)
	}

	// Reset data restores clean seed records and wipes spam collection.
	if err := db.AdminResetShowcaseData(actor, pid); err != nil {
		t.Fatal(err)
	}
	afterReset, err := db.List("live_demo-board", "tasks")
	if err != nil || len(afterReset) != 2 {
		t.Fatalf("expected 2 seed tasks after reset, got %+v (%v)", afterReset, err)
	}
	spamAfter, err := db.List("live_demo-board", "spam")
	if err != nil || len(spamAfter) != 0 {
		t.Fatalf("expected spam wiped after reset, got %+v (%v)", spamAfter, err)
	}

	// Takedown unpublishes project, clears live records, preserves slug tombstone, and marks hidden.
	if err := db.AdminTakedownProject(actor, pid); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PublishedProject("demo-board"); !errors.Is(err, engine.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after takedown, got %v", err)
	}
	liveAfterTakedown, err := db.List("live_demo-board", "tasks")
	if err != nil || len(liveAfterTakedown) != 0 {
		t.Fatalf("expected live records cleared after takedown, got %+v (%v)", liveAfterTakedown, err)
	}
	// Another project cannot steal the taken-down slug.
	otherID, err := db.CreateOwnedProject("owner_b", "抢注者")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveVersion(otherID, engine.Version{Code: "<html>hijack</html>"}); err != nil {
		t.Fatal(err)
	}
	otherSrc, err := db.PublicationSource(otherID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CommitPublicationWithOptions(otherID, otherSrc.N, otherSrc.Revision, artifact(t, "hijack", "<html>hijack</html>"), false, "demo-board"); !errors.Is(err, ErrSlugTaken) {
		t.Fatalf("expected ErrSlugTaken on taken-down slug tombstone, got %v", err)
	}

	// Even if original owner republishes, it MUST remain hidden in open mode!
	srcRepub, err := db.PublicationSource(pid, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CommitPublicationWithOptions(pid, srcRepub.N, srcRepub.Revision, artifact(t, "repub", "<html>repub</html>"), false, "demo-board"); err != nil {
		t.Fatal(err)
	}
	openList, err := db.ListPublishedProjects()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range openList {
		if item.ID == pid {
			t.Fatalf("taken-down project reappeared on open homepage after republish: %+v", item)
		}
	}

	// Verify audit trail contains showcase.reset_data and showcase.takedown.
	audits, _, err := db.AdminListAudit(1, 20)
	if err != nil {
		t.Fatal(err)
	}
	seenActions := map[string]bool{}
	for _, a := range audits {
		seenActions[a.Action] = true
	}
	if !seenActions["showcase.reset_data"] || !seenActions["showcase.takedown"] {
		t.Fatalf("missing expected showcase audit actions: %+v", seenActions)
	}
}

func TestShowcaseAdminSessionVerificationAndHomeExamples(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	adminUser, actor := setupAdminActorForShowcase(t, db, "admin@example.com")
	pid := publishVanillaProject(t, db, adminUser.ID, "Demo", "demo-app", nil)

	// Valid home_examples round-trip and clear.
	validExamples := `[{"id":"ex1","title":"极简记账","subtitle":"分类统计","tag":"效率","icon":"wallet","prompt":"做一个极简记账应用"}]`
	if err := db.AdminSetHomeExamples(actor, validExamples); err != nil {
		t.Fatalf("AdminSetHomeExamples valid: %v", err)
	}
	raw, ok, err := db.GetSiteSetting("home_examples")
	if err != nil || !ok {
		t.Fatalf("GetSiteSetting home_examples = (%q, %v, %v)", string(raw), ok, err)
	}
	var decoded []HomeExample
	if err := json.Unmarshal(raw, &decoded); err != nil || len(decoded) != 1 || decoded[0].ID != "ex1" {
		t.Fatalf("decoded home_examples = %+v, err=%v", decoded, err)
	}
	if err := db.AdminSetHomeExamples(actor, "null"); err != nil {
		t.Fatalf("AdminSetHomeExamples clear: %v", err)
	}
	if _, ok, err := db.GetSiteSetting("home_examples"); err != nil || ok {
		t.Fatalf("expected home_examples cleared, ok=%v err=%v", ok, err)
	}

	// Revoke admin session -> every admin showcase write must fail atomically with ErrAdminSessionInvalid and zero audit rows added.
	if err := db.DeleteSession(actor.SessionToken); err != nil {
		t.Fatal(err)
	}
	_, auditBefore, err := db.AdminListAudit(1, 50)
	if err != nil {
		t.Fatal(err)
	}
	for name, fn := range map[string]func() error{
		"mode":     func() error { return db.AdminSetShowcaseMode(actor, ShowcaseModeCurated) },
		"upsert":   func() error { return db.AdminUpsertShowcaseEntry(actor, pid, ShowcaseStateFeatured, 1) },
		"delete":   func() error { return db.AdminDeleteShowcaseEntry(actor, pid) },
		"takedown": func() error { return db.AdminTakedownProject(actor, pid) },
		"reset":    func() error { return db.AdminResetShowcaseData(actor, pid) },
		"examples": func() error { return db.AdminSetHomeExamples(actor, validExamples) },
	} {
		if err := fn(); !errors.Is(err, ErrAdminSessionInvalid) {
			t.Fatalf("%s with revoked session: got %v, want ErrAdminSessionInvalid", name, err)
		}
	}
	_, auditAfter, err := db.AdminListAudit(1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if auditAfter != auditBefore {
		t.Fatalf("revoked session wrote audit rows: before=%d after=%d", auditBefore, auditAfter)
	}
}

func TestShowcaseMigrationPreservesExistingPublishedDB(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "existing.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	publishVanillaProject(t, db, "alice", "Legacy Published", "legacy-app", nil)
	if _, err := db.db.Exec("DELETE FROM site_settings WHERE key = 'showcase_mode'"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Re-open triggers migrate(), which must seed showcase_mode="open" for DBs with published projects.
	reopened, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	raw, ok, err := reopened.GetSiteSetting("showcase_mode")
	if err != nil || !ok || string(raw) != `"open"` {
		t.Fatalf("expected migrated showcase_mode=\"open\", got (%q, %v, %v)", string(raw), ok, err)
	}
}

func TestLiveNamespaceSizeAndCapacityLimits(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// 1. 8 KiB record cap on live_* (Add, Update, Replace, Batch), while dev_* still allows >8KiB.
	bigVal := strings.Repeat("a", LiveMaxRecordBytes)
	if _, err := db.Add("dev_p1", "notes", engine.Record{"body": bigVal}); err != nil {
		t.Fatalf("dev_ namespace should allow 8KiB+ record: %v", err)
	}
	if _, err := db.Add("live_demo", "notes", engine.Record{"body": bigVal}); !errors.Is(err, ErrLiveRecordTooLarge) {
		t.Fatalf("live_ Add >8KiB: got %v, want ErrLiveRecordTooLarge", err)
	}
	rec, err := db.Add("live_demo", "notes", engine.Record{"body": "ok"})
	if err != nil {
		t.Fatal(err)
	}
	rid := rec["id"].(string)
	if _, err := db.Update("live_demo", "notes", rid, engine.Record{"body": bigVal}); !errors.Is(err, ErrLiveRecordTooLarge) {
		t.Fatalf("live_ Update >8KiB: got %v, want ErrLiveRecordTooLarge", err)
	}
	if _, err := db.Replace("live_demo", "notes", rid, engine.Record{"body": bigVal}); !errors.Is(err, ErrLiveRecordTooLarge) {
		t.Fatalf("live_ Replace >8KiB: got %v, want ErrLiveRecordTooLarge", err)
	}
	if _, err := db.Batch(context.Background(), "live_demo", []engine.BatchOp{
		{Op: "add", Collection: "notes", Data: engine.Record{"body": bigVal}},
	}); !errors.Is(err, ErrLiveRecordTooLarge) {
		t.Fatalf("live_ Batch >8KiB: got %v, want ErrLiveRecordTooLarge", err)
	}

	// 2. 2000 record cap per live_* namespace (excluding _atoms_meta).
	// Insert 1999 more rows directly in a tx (total = 2000 with `rec` above).
	if err := db.transact(func(tx *sql.Tx) error {
		ts := now()
		for i := 0; i < LiveMaxRecords-1; i++ {
			id := "r_fill_" + strings.Repeat("0", 4) + string(rune('a'+i%26)) + "_" + time.Duration(i).String()
			if _, err := tx.Exec(
				"INSERT INTO app_records(app_id, collection, id, data_json, created_at, origin) VALUES ('live_demo', 'bulk', ?, '{}', ?, 'user')",
				id, ts+int64(i),
			); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Add("live_demo", "notes", engine.Record{"body": "overflow"}); !errors.Is(err, ErrDemoCapacityReached) {
		t.Fatalf("live_ Add at cap: got %v, want ErrDemoCapacityReached", err)
	}
	if _, err := db.Batch(context.Background(), "live_demo", []engine.BatchOp{
		{Op: "add", Collection: "notes", Data: engine.Record{"body": "overflow"}},
	}); !errors.Is(err, ErrDemoCapacityReached) {
		t.Fatalf("live_ Batch add at cap: got %v, want ErrDemoCapacityReached", err)
	}
	// Updating an existing record at capacity still succeeds.
	if _, err := db.Update("live_demo", "notes", rid, engine.Record{"body": "updated"}); err != nil {
		t.Fatalf("live_ Update at capacity should succeed: %v", err)
	}
	// Removing one record and adding one in the same batch succeeds.
	if _, err := db.Batch(context.Background(), "live_demo", []engine.BatchOp{
		{Op: "remove", Collection: "notes", ID: rid},
		{Op: "add", Collection: "notes", Data: engine.Record{"body": "replacement"}},
	}); err != nil {
		t.Fatalf("live_ Batch remove+add at capacity should succeed: %v", err)
	}
}

func TestShowcaseReorderPreservesPinnedVersionAndExpectedVersionConflict(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	_, actor := setupAdminActorForShowcase(t, db, "admin@example.com")
	p1 := publishVanillaProject(t, db, "owner_a", "App One", "reorder-one", nil)
	p2 := publishVanillaProject(t, db, "owner_a", "App Two", "reorder-two", nil)
	p3 := publishVanillaProject(t, db, "owner_a", "App Three", "reorder-three", nil)

	if err := db.AdminUpsertShowcaseEntry(actor, p1, ShowcaseStateFeatured, 10); err != nil {
		t.Fatal(err)
	}
	if err := db.AdminUpsertShowcaseEntry(actor, p2, ShowcaseStateFeatured, 20); err != nil {
		t.Fatal(err)
	}

	// Owner publishes v2 on p1 -> p1 becomes needs_review=true (pinned=1, published=2).
	if _, err := db.SaveVersion(p1, engine.Version{Code: "<html>p1 v2</html>"}); err != nil {
		t.Fatal(err)
	}
	src2, err := db.PublicationSource(p1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.CommitPublicationWithOptions(p1, src2.N, src2.Revision, artifact(t, "pub-r1-v2", "<html>p1 v2</html>"), false, "reorder-one"); err != nil {
		t.Fatal(err)
	}

	// Atomic reorder swaps ranks (p1 -> 30, p2 -> 5): MUST NOT touch pinned_version_n on p1!
	if err := db.AdminReorderShowcase(actor, []ShowcaseRankUpdate{
		{ProjectID: p1, Rank: 30},
		{ProjectID: p2, Rank: 5},
	}); err != nil {
		t.Fatalf("AdminReorderShowcase: %v", err)
	}

	items, err := db.AdminListShowcase()
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]AdminShowcaseItem{}
	for _, it := range items {
		byID[it.ProjectID] = it
	}
	if byID[p1].Rank != 30 || byID[p1].PinnedVersionN != 1 || byID[p1].PublishedVersionN != 2 || !byID[p1].NeedsReview {
		t.Fatalf("reorder must preserve pinned_version_n=1 and needs_review=true on p1, got %+v", byID[p1])
	}
	if byID[p2].Rank != 5 || byID[p2].PinnedVersionN != 1 || byID[p2].NeedsReview {
		t.Fatalf("unexpected p2 after reorder: %+v", byID[p2])
	}

	// Reorder with a non-featured project p3 in the batch must fail atomically without mutating p2's rank.
	if err := db.AdminReorderShowcase(actor, []ShowcaseRankUpdate{
		{ProjectID: p2, Rank: 99},
		{ProjectID: p3, Rank: 100},
	}); !errors.Is(err, ErrInvalidAdminInput) {
		t.Fatalf("expected ErrInvalidAdminInput for non-featured p3, got %v", err)
	}
	itemsAfterFail, err := db.AdminListShowcase()
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range itemsAfterFail {
		if it.ProjectID == p2 && it.Rank != 5 {
			t.Fatalf("failed reorder leaked partial rank update on p2: %+v", it)
		}
	}

	// Featuring p1 with stale expectedVersion=1 must return ErrShowcaseVersionConflict.
	staleVer := 1
	if err := db.AdminUpsertShowcaseEntryWithVersion(actor, p1, ShowcaseStateFeatured, 1, &staleVer); !errors.Is(err, ErrShowcaseVersionConflict) {
		t.Fatalf("stale expectedVersion: got %v, want ErrShowcaseVersionConflict", err)
	}
	// Featuring p1 with current expectedVersion=2 succeeds and clears needs_review.
	curVer := 2
	if err := db.AdminUpsertShowcaseEntryWithVersion(actor, p1, ShowcaseStateFeatured, 1, &curVer); err != nil {
		t.Fatalf("matching expectedVersion: %v", err)
	}
	itemsFinal, err := db.AdminListShowcase()
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range itemsFinal {
		if it.ProjectID == p1 && (it.PinnedVersionN != 2 || it.NeedsReview || it.Rank != 1) {
			t.Fatalf("expected p1 pinned at v2 after matching expectedVersion, got %+v", it)
		}
	}
}

func TestShowcaseImportProtectsUserSlugAndSystemUserIntegrity(t *testing.T) {
	t.Run("refuses overwrite of published or unpublished non-system user slug", func(t *testing.T) {
		db, err := Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()

		userProjID := publishVanillaProject(t, db, "usr_real_user", "User Private App", "user-slug", nil)
		if _, err := db.Add("live_user-slug", "notes", engine.Record{"secret": "keep-me"}); err != nil {
			t.Fatal(err)
		}

		bundle := ShowcaseBundle{
			Slug:          "user-slug",
			Name:          "Hijack Attempt",
			PublishedName: "Hijack Attempt",
			Engine:        engine.EngineVanilla,
			Code:          "<html>hijack</html>",
			SpecJSON:      `{"app_name":"Hijack"}`,
			SeedJSON:      `{"notes":[{"secret":"wiped"}]}`,
		}

		// 1. Published user project -> rejected with ErrSlugTaken, zero mutations.
		if _, _, _, err := db.ImportShowcaseBundle(bundle, 1); !errors.Is(err, ErrSlugTaken) {
			t.Fatalf("expected ErrSlugTaken on published user slug, got %v", err)
		}
		proj, err := db.Project(userProjID)
		if err != nil || proj.Owner != "usr_real_user" || proj.Name != "User Private App" || proj.VersionCount != 1 {
			t.Fatalf("user project mutated on conflict: %+v (%v)", proj, err)
		}
		rows, err := db.List("live_user-slug", "notes")
		if err != nil || len(rows) != 1 || rows[0]["secret"] != "keep-me" {
			t.Fatalf("user live data mutated on conflict: %+v (%v)", rows, err)
		}

		// 2. Unpublished user project still holding publish_slug -> ALSO rejected with ErrSlugTaken!
		if err := db.Unpublish(userProjID); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := db.ImportShowcaseBundle(bundle, 1); !errors.Is(err, ErrSlugTaken) {
			t.Fatalf("expected ErrSlugTaken on unpublished user slug, got %v", err)
		}
		proj2, err := db.Project(userProjID)
		if err != nil || proj2.PublishedVersionN != 0 || proj2.VersionCount != 1 {
			t.Fatalf("unpublished user project mutated on conflict: %+v (%v)", proj2, err)
		}
	})

	t.Run("fails explicitly if system user email is occupied by another account", func(t *testing.T) {
		db, err := Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()

		hash, err := HashPassword("password-12345")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.CreateUser(ShowcaseSystemUserEmail, "Squatter", hash); err != nil {
			t.Fatal(err)
		}
		bundle := ShowcaseBundle{
			Slug:     "clean-demo",
			Name:     "Clean Demo",
			Engine:   engine.EngineVanilla,
			Code:     "<html>ok</html>",
			SpecJSON: `{}`,
		}
		if _, _, _, err := db.ImportShowcaseBundle(bundle, 1); err == nil {
			t.Fatal("expected explicit error when usr_showcase_sys email is already taken by another user")
		}
	})

	t.Run("fails explicitly if usr_showcase_sys is active or admin", func(t *testing.T) {
		db, err := Open(":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()

		ts := time.Now().UTC().Format(authTimeLayout)
		if _, err := db.db.Exec(
			"INSERT INTO users(id, email, name, password_hash, role, status, created_at, updated_at) VALUES (?, ?, 'Tampered', 'disabled', 'admin', 'active', ?, ?)",
			ShowcaseSystemUserID, ShowcaseSystemUserEmail, ts, ts,
		); err != nil {
			t.Fatal(err)
		}
		bundle := ShowcaseBundle{
			Slug:     "clean-demo-2",
			Name:     "Clean Demo 2",
			Engine:   engine.EngineVanilla,
			Code:     "<html>ok</html>",
			SpecJSON: `{}`,
		}
		if _, _, _, err := db.ImportShowcaseBundle(bundle, 1); err == nil {
			t.Fatal("expected explicit error when usr_showcase_sys is not (user, disabled)")
		}
	})
}

func TestEnsureDefaultShowcaseModeOverridesMigrationOnly(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "mode-override.db")
	db, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, actor := setupAdminActorForShowcase(t, db, "admin@example.com")
	publishVanillaProject(t, db, "alice", "Published", "pub-1", nil)
	if _, err := db.db.Exec("DELETE FROM site_settings WHERE key = 'showcase_mode'"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Re-open runs migrate(), inserting ('showcase_mode', '"open"', 'system_migration').
	db2, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()

	// Explicit SHOWCASE_MODE=curated MUST override system_migration default!
	if err := db2.EnsureDefaultShowcaseMode(ShowcaseModeCurated); err != nil {
		t.Fatal(err)
	}
	mode, err := db2.GetShowcaseMode()
	if err != nil || mode != ShowcaseModeCurated {
		t.Fatalf("expected EnsureDefaultShowcaseMode to override system_migration, got %q (%v)", mode, err)
	}

	// Admin explicitly switches back to "open" -> subsequent EnsureDefaultShowcaseMode("curated") MUST NOT overwrite admin choice!
	if err := db2.AdminSetShowcaseMode(actor, ShowcaseModeOpen); err != nil {
		t.Fatal(err)
	}
	if err := db2.EnsureDefaultShowcaseMode(ShowcaseModeCurated); err != nil {
		t.Fatal(err)
	}
	modeAfterAdmin, err := db2.GetShowcaseMode()
	if err != nil || modeAfterAdmin != ShowcaseModeOpen {
		t.Fatalf("EnsureDefaultShowcaseMode must not overwrite admin-set mode, got %q (%v)", modeAfterAdmin, err)
	}
}
