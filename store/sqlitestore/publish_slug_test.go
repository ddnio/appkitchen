package sqlitestore

import (
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
)

func TestValidateSlug(t *testing.T) {
	valid := []string{
		"abc",
		"coffee-pos-7a2f",
		"my-app-2026",
		"a1b",
		strings.Repeat("a", 32),
	}
	for _, s := range valid {
		if err := ValidateSlug(s); err != nil {
			t.Errorf("ValidateSlug(%q) = %v, want nil", s, err)
		}
	}
	invalid := []string{
		"",
		"ab",
		strings.Repeat("a", 33),
		"My-App",
		"-abc",
		"abc-",
		"foo--bar",
		"foo_bar",
		"foo bar",
		"api", "app", "apps", "admin", "www", "static", "assets",
		"health", "login", "auth", "new", "p", "harness", "atoms", "docs", "help",
	}
	for _, s := range invalid {
		if err := ValidateSlug(s); !errors.Is(err, ErrSlugInvalid) {
			t.Errorf("ValidateSlug(%q) = %v, want ErrSlugInvalid", s, err)
		}
	}
}

func TestReadableDefaultSlugs(t *testing.T) {
	cases := []struct {
		name       string
		wantPrefix string
	}{
		{"精品咖啡收银", "coffee-pos"},
		{"客户销售系统", "crm"},
		{"私教健身排课", "gym"},
		{"仪表盘 Demo", "dash-demo"},
		{"番茄钟学习单词", "pomodoro-flashcards"},
		{"My Boba Shop!", "my-boba-shop"},
		{"未命名项目", "app"},
	}
	for _, tc := range cases {
		if got := slugPrefix(tc.name); got != tc.wantPrefix {
			t.Errorf("slugPrefix(%q) = %q, want %q", tc.name, got, tc.wantPrefix)
		}
	}

	s := openTest(t)
	id, err := s.CreateOwnedProject("o", "咖啡馆收银")
	noErr(t, err)
	_, err = s.SaveVersion(id, engine.Version{Code: "<html>v1</html>", Spec: engine.Spec{Summary: "咖啡店点单与收银台"}})
	noErr(t, err)
	src, err := s.PublicationSource(id, 0)
	noErr(t, err)
	slug, err := s.CommitPublication(id, src.N, src.Revision, artifact(t, "h-coffee", "<html>v1</html>"))
	noErr(t, err)
	if !regexp.MustCompile(`^coffee-pos-[0-9a-f]{4}$`).MatchString(slug) {
		t.Fatalf("readable slug = %q, want coffee-pos-xxxx", slug)
	}
	if err := ValidateSlug(slug); err != nil {
		t.Fatalf("generated slug %q failed validation: %v", slug, err)
	}
}

func TestCommitPublicationCustomSlugLiveMigrationAndSummary(t *testing.T) {
	s := openTest(t)
	id1, err := s.CreateOwnedProject("alice", "咖啡店收银")
	noErr(t, err)
	_, err = s.SaveVersion(id1, engine.Version{
		Code: "<html>v1</html>",
		Spec: engine.Spec{AppName: "咖啡收银", Summary: "第一版摘要"},
	})
	noErr(t, err)
	_, err = s.SaveVersion(id1, engine.Version{
		Code: "<html>v2</html>",
		Spec: engine.Spec{AppName: "咖啡收银", Summary: "最新草稿摘要"},
	})
	noErr(t, err)

	// ProjectSummary picks up latest version's spec summary.
	p, err := s.Project(id1)
	noErr(t, err)
	if p.Summary != "最新草稿摘要" {
		t.Fatalf("project summary = %q, want 最新草稿摘要", p.Summary)
	}

	// First publish gets default readable slug for v1.
	src, err := s.PublicationSource(id1, 1)
	noErr(t, err)
	oldSlug, err := s.CommitPublicationWithOptions(id1, src.N, src.Revision, artifact(t, "pub-v1", "<html>v1</html>"), false, "")
	noErr(t, err)
	doc, err := s.PublishedDocument(oldSlug)
	noErr(t, err)
	if doc.Summary != "第一版摘要" {
		t.Fatalf("published document summary = %q, want 第一版摘要", doc.Summary)
	}

	// Add live data under the old slug namespace.
	_, err = s.Add("live_"+oldSlug, "orders", engine.Record{"drink": "拿铁"})
	noErr(t, err)

	// Republish with a custom slug migrates live data atomically.
	src, err = s.PublicationSource(id1, 1)
	noErr(t, err)
	newSlug, err := s.CommitPublicationWithOptions(id1, src.N, src.Revision, artifact(t, "pub-v1", "<html>v1</html>"), false, "my-coffee-shop")
	noErr(t, err)
	if newSlug != "my-coffee-shop" {
		t.Fatalf("custom slug = %q, want my-coffee-shop", newSlug)
	}
	oldRows, err := s.List("live_"+oldSlug, "orders")
	noErr(t, err)
	newRows, err := s.List("live_my-coffee-shop", "orders")
	noErr(t, err)
	if len(oldRows) != 0 || len(newRows) != 1 || newRows[0]["drink"] != "拿铁" {
		t.Fatalf("live migration failed: old=%+v new=%+v", oldRows, newRows)
	}

	// Another project cannot take the same slug.
	id2, err := s.CreateOwnedProject("bob", "另一个项目")
	noErr(t, err)
	_, err = s.SaveVersion(id2, engine.Version{Code: "<html>other</html>"})
	noErr(t, err)
	src2, err := s.PublicationSource(id2, 1)
	noErr(t, err)
	if _, err := s.CommitPublicationWithOptions(id2, src2.N, src2.Revision, artifact(t, "pub-other", "<html>other</html>"), false, "my-coffee-shop"); !errors.Is(err, ErrSlugTaken) {
		t.Fatalf("duplicate slug error = %v, want ErrSlugTaken", err)
	}
	if _, err := s.CommitPublicationWithOptions(id2, src2.N, src2.Revision, artifact(t, "pub-other", "<html>other</html>"), false, "admin"); !errors.Is(err, ErrSlugInvalid) {
		t.Fatalf("reserved slug error = %v, want ErrSlugInvalid", err)
	}
}

func TestPublicListUsesPublishedVersionSummaryNotDraft(t *testing.T) {
	s := openTest(t)
	id, err := s.CreateOwnedProject("alice", "公开展示测试")
	noErr(t, err)
	_, err = s.SaveVersion(id, engine.Version{
		Code: "<html>v1</html>",
		Spec: engine.Spec{AppName: "应用", Summary: "公开版摘要"},
		Report: engine.Report{
			Screenshots: map[string][]byte{DesktopViewport: []byte("png-v1")},
		},
	})
	noErr(t, err)
	src, err := s.PublicationSource(id, 1)
	noErr(t, err)
	slug, err := s.CommitPublication(id, src.N, src.Revision, artifact(t, "pub-v1", "<html>v1</html>"))
	noErr(t, err)

	pubBefore, err := s.PublishedProject(slug)
	noErr(t, err)

	// Publish a second project later so it sorts first in the public gallery.
	time.Sleep(2 * time.Millisecond)
	id2, err := s.CreateOwnedProject("bob", "后发布的应用")
	noErr(t, err)
	_, err = s.SaveVersion(id2, engine.Version{Code: "<html>b1</html>", Spec: engine.Spec{AppName: "B", Summary: "B摘要"}})
	noErr(t, err)
	src2, err := s.PublicationSource(id2, 1)
	noErr(t, err)
	_, err = s.CommitPublication(id2, src2.N, src2.Revision, artifact(t, "pub-b1", "<html>b1</html>"))
	noErr(t, err)

	time.Sleep(2 * time.Millisecond)

	// Save an unpublished v2 draft with a different summary and no screenshot, AND privately rename project 1.
	_, err = s.SaveVersion(id, engine.Version{
		Code: "<html>v2 draft</html>",
		Spec: engine.Spec{AppName: "应用", Summary: "未发布草稿摘要"},
	})
	noErr(t, err)
	noErr(t, s.RenameProject(id, "私密改名草稿"))

	// Public gallery keeps project 2 first (not reordered by project 1's draft edit) and keeps project 1's pinned name/summary/timestamp.
	pubList, err := s.ListProjects("", true)
	noErr(t, err)
	if len(pubList) != 2 || pubList[0].ID != id2 || pubList[1].ID != id {
		t.Fatalf("public list order mutated by private draft edit: %+v", pubList)
	}
	if pubList[1].Name != "公开展示测试" || pubList[1].Summary != "公开版摘要" || !pubList[1].HasScreenshot || !pubList[1].UpdatedAt.Equal(pubBefore.UpdatedAt) {
		t.Fatalf("public list leaked draft metadata: %+v (want updated_at %v)", pubList[1], pubBefore.UpdatedAt)
	}

	pubProj, err := s.PublishedProject(slug)
	noErr(t, err)
	if pubProj.Name != "公开展示测试" || pubProj.Summary != "公开版摘要" || !pubProj.HasScreenshot || !pubProj.UpdatedAt.Equal(pubBefore.UpdatedAt) {
		t.Fatalf("PublishedProject leaked draft metadata: %+v", pubProj)
	}

	pubDoc, err := s.PublishedDocument(slug)
	noErr(t, err)
	if pubDoc.Name != "公开展示测试" || pubDoc.Summary != "公开版摘要" {
		t.Fatalf("PublishedDocument leaked private rename/draft: %+v", pubDoc)
	}

	ownerList, err := s.ListProjects("alice", false)
	noErr(t, err)
	if len(ownerList) != 1 || ownerList[0].Name != "私密改名草稿" || ownerList[0].Summary != "未发布草稿摘要" {
		t.Fatalf("owner list should keep latest private name & version summary: %+v", ownerList)
	}
}

func TestSlugRetirementDirtyNamespaceAndDeleteCleanup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "slug-retire.db")
	s, err := Open(path)
	noErr(t, err)
	defer s.Close()

	// Project A publishes as alpha-app, adds live data, then renames to beta-app.
	idA, err := s.CreateOwnedProject("alice", "项目 A")
	noErr(t, err)
	_, err = s.SaveVersion(idA, engine.Version{Code: "<html>A</html>"})
	noErr(t, err)
	srcA, err := s.PublicationSource(idA, 1)
	noErr(t, err)
	slugA, err := s.CommitPublicationWithOptions(idA, srcA.N, srcA.Revision, artifact(t, "a-v1", "<html>A</html>"), false, "alpha-app")
	noErr(t, err)
	if slugA != "alpha-app" {
		t.Fatalf("got slug %q, want alpha-app", slugA)
	}
	_, err = s.Add("live_alpha-app", "items", engine.Record{"name": "from-alpha"})
	noErr(t, err)

	srcA, err = s.PublicationSource(idA, 1)
	noErr(t, err)
	slugA, err = s.CommitPublicationWithOptions(idA, srcA.N, srcA.Revision, artifact(t, "a-v1", "<html>A</html>"), false, "beta-app")
	noErr(t, err)
	if slugA != "beta-app" {
		t.Fatalf("got slug %q, want beta-app", slugA)
	}

	// Project B cannot hijack A's retired slug alpha-app.
	idB, err := s.CreateOwnedProject("bob", "项目 B")
	noErr(t, err)
	_, err = s.SaveVersion(idB, engine.Version{Code: "<html>B</html>"})
	noErr(t, err)
	srcB, err := s.PublicationSource(idB, 1)
	noErr(t, err)
	if _, err := s.CommitPublicationWithOptions(idB, srcB.N, srcB.Revision, artifact(t, "b-v1", "<html>B</html>"), false, "alpha-app"); !errors.Is(err, ErrSlugTaken) {
		t.Fatalf("project B claiming retired slug error = %v, want ErrSlugTaken", err)
	}

	// Project A can safely rename back to its own reserved slug alpha-app.
	srcA, err = s.PublicationSource(idA, 1)
	noErr(t, err)
	slugA, err = s.CommitPublicationWithOptions(idA, srcA.N, srcA.Revision, artifact(t, "a-v1", "<html>A</html>"), false, "alpha-app")
	noErr(t, err)
	if slugA != "alpha-app" {
		t.Fatalf("project A rename back = %q, want alpha-app", slugA)
	}
	rows, err := s.List("live_alpha-app", "items")
	noErr(t, err)
	if len(rows) != 1 || rows[0]["name"] != "from-alpha" {
		t.Fatalf("project A live rows after rename back = %+v", rows)
	}

	// Dirty orphan rows in live_dirty-slug block claiming dirty-slug.
	_, err = s.Add("live_dirty-slug", "notes", engine.Record{"secret": "orphan"})
	noErr(t, err)
	srcB, err = s.PublicationSource(idB, 1)
	noErr(t, err)
	if _, err := s.CommitPublicationWithOptions(idB, srcB.N, srcB.Revision, artifact(t, "b-v1", "<html>B</html>"), false, "dirty-slug"); !errors.Is(err, ErrSlugTaken) {
		t.Fatalf("claiming dirty orphan namespace error = %v, want ErrSlugTaken", err)
	}

	// Simulate an orphan row left in A's retired beta-app namespace, then delete A:
	// DeleteProject must clean up ALL reserved_slugs and live_<slug> app_records for A.
	_, err = s.Add("live_beta-app", "items", engine.Record{"name": "stale-tab-write"})
	noErr(t, err)
	noErr(t, s.DeleteProject(idA))

	for _, ns := range []string{"live_alpha-app", "live_beta-app"} {
		remaining, err := s.List(ns, "items")
		noErr(t, err)
		if len(remaining) != 0 {
			t.Fatalf("DeleteProject left records in %s: %+v", ns, remaining)
		}
	}
	// Even after A is deleted, its retired slugs remain tombstoned so an
	// already-open tab for A can never target another project's live data.
	for _, retired := range []string{"alpha-app", "beta-app"} {
		srcB, err = s.PublicationSource(idB, 1)
		noErr(t, err)
		if _, err := s.CommitPublicationWithOptions(idB, srcB.N, srcB.Revision, artifact(t, "b-v1", "<html>B</html>"), false, retired); !errors.Is(err, ErrSlugTaken) {
			t.Fatalf("after deletion of A, claiming retired slug %q error = %v, want ErrSlugTaken", retired, err)
		}
	}
	// B can still claim a fresh unused slug cleanly.
	srcB, err = s.PublicationSource(idB, 1)
	noErr(t, err)
	gotB, err := s.CommitPublicationWithOptions(idB, srcB.N, srcB.Revision, artifact(t, "b-v1", "<html>B</html>"), false, "gamma-app")
	noErr(t, err)
	if gotB != "gamma-app" {
		t.Fatalf("B got %q, want gamma-app", gotB)
	}

	// Simulate pre-migration DB where reserved_slugs lacks B's slug; reopening must backfill it.
	_, err = s.db.Exec("DELETE FROM reserved_slugs")
	noErr(t, err)
	noErr(t, s.Close())

	reopened, err := Open(path)
	noErr(t, err)
	defer reopened.Close()
	var reservedOwner string
	err = reopened.db.QueryRow("SELECT project_id FROM reserved_slugs WHERE slug = ?", "gamma-app").Scan(&reservedOwner)
	noErr(t, err)
	if reservedOwner != idB {
		t.Fatalf("backfilled reserved_slugs owner = %q, want %q", reservedOwner, idB)
	}
}
