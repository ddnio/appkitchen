package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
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
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/httpapi"
	"appkitchen/platform/runner"
	"appkitchen/store/sqlitestore"
)

func makeValidPNG(t testing.TB) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0x22, G: 0x77, B: 0xaa, A: 0xff})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeValidJPEG(t testing.TB) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.RGBA{R: 0xcc, G: 0x44, B: 0x22, A: 0xff})
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestConceptImageAuthValidationAndProjectCleanup(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plans.db")
	db, err := sqlitestore.Open(path)
	noError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	imagesDir := t.TempDir()
	runs, err := runner.New(db, runner.EngineBuilder{Deps: orchestrator.Deps{Checker: passChecker{}, Seeder: orchestrator.NoSeed}})
	noError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		noError(t, runs.Close(ctx))
	})

	h := httpapi.New(httpapi.Deps{
		Store:            db,
		Runner:           runs,
		WebDir:           t.TempDir(),
		ConceptImagesDir: imagesDir,
	})
	api := testAPI{t: t, h: h, db: db, path: path}

	// 1. Register a cookie-authenticated user and create an owned project.
	regReq := httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(`{"email":"owner@example.com","password":"password123"}`))
	regReq.Header.Set("Content-Type", "application/json")
	regRes := httptest.NewRecorder()
	h.ServeHTTP(regRes, regReq)
	if regRes.Code != http.StatusCreated {
		t.Fatalf("register status %d: %s", regRes.Code, regRes.Body.String())
	}
	var regBody struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	noError(t, json.Unmarshal(regRes.Body.Bytes(), &regBody))
	sessionCookies := regRes.Result().Cookies()
	if len(sessionCookies) == 0 || !strings.HasPrefix(regBody.User.ID, "usr_") {
		t.Fatalf("unexpected user/cookies: %+v %+v", regBody.User, sessionCookies)
	}

	userProjectID, err := db.CreateOwnedProject(regBody.User.ID, "account-app")
	noError(t, err)
	guestProjectID, err := db.CreateOwnedProject("alice", "guest-app")
	noError(t, err)

	pngData := makeValidPNG(t)
	jpegData := makeValidJPEG(t)
	runID := "run_0123456789abcdef"
	for _, pid := range []string{userProjectID, guestProjectID} {
		dir := filepath.Join(imagesDir, pid, runID)
		noError(t, os.MkdirAll(dir, 0700))
		noError(t, os.WriteFile(filepath.Join(dir, "c1.png"), pngData, 0600))
	}
	// Write a valid JPEG into c3.jpg to verify primary .jpg serving and accurate image/jpeg MIME.
	noError(t, os.WriteFile(filepath.Join(imagesDir, guestProjectID, runID, "c3.jpg"), jpegData, 0600))
	// Also place a secret file outside the project dir to verify traversal is blocked.
	noError(t, os.WriteFile(filepath.Join(imagesDir, "secret.png"), []byte("secret"), 0600))

	userImgURL := "/api/projects/" + userProjectID + "/plans/" + runID + "/concepts/c1/image"
	guestImgURL := "/api/projects/" + guestProjectID + "/plans/" + runID + "/concepts/c1/image"

	// Authenticated session cookie succeeds with proper headers.
	req := httptest.NewRequest(http.MethodGet, userImgURL, nil)
	for _, c := range sessionCookies {
		req.AddCookie(c)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), pngData) {
		t.Fatalf("cookie owner image: code=%d len=%d", w.Code, w.Body.Len())
	}
	if w.Header().Get("Content-Type") != "image/png" ||
		w.Header().Get("Cache-Control") != "private, max-age=3600" ||
		w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("unexpected headers: %v", w.Header())
	}

	// Spoofing account ID via X-Owner: usr_* MUST be rejected with 403!
	api.call(http.MethodGet, userImgURL, regBody.User.ID, "", 403)
	// Wrong owner MUST be rejected with 403!
	api.call(http.MethodGet, guestImgURL, "bob", "", 403)
	// Missing owner MUST be rejected with 403!
	api.call(http.MethodGet, guestImgURL, "", "", 403)
	// ?owner= query parameter MUST be rejected with 403!
	api.call(http.MethodGet, guestImgURL+"?owner=alice", "", "", 403)
	api.call(http.MethodGet, guestImgURL+"?owner=alice", "alice", "", 403)

	// Guest owner succeeds with X-Owner header.
	gw := api.call(http.MethodGet, guestImgURL, "alice", "", 200)
	if !bytes.Equal(gw.Body.Bytes(), pngData) {
		t.Fatalf("guest image mismatch")
	}

	// JPEG image bytes served with accurate image/jpeg MIME + nosniff.
	jpegURL := "/api/projects/" + guestProjectID + "/plans/" + runID + "/concepts/c3/image"
	jw := api.call(http.MethodGet, jpegURL, "alice", "", 200)
	if jw.Header().Get("Content-Type") != "image/jpeg" || jw.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("jpeg headers = %v", jw.Header())
	}
	if !bytes.Equal(jw.Body.Bytes(), jpegData) {
		t.Fatalf("jpeg body mismatch")
	}

	// Non-image corrupted bytes on disk must not be served as 200 image/png.
	noError(t, os.WriteFile(filepath.Join(imagesDir, guestProjectID, runID, "c2.png"), []byte("<html>not-image</html>"), 0600))
	api.call(http.MethodGet, "/api/projects/"+guestProjectID+"/plans/"+runID+"/concepts/c2/image", "alice", "", 500)
	noError(t, os.Remove(filepath.Join(imagesDir, guestProjectID, runID, "c2.png")))

	// Missing concept image returns 404.
	api.call(http.MethodGet, "/api/projects/"+guestProjectID+"/plans/"+runID+"/concepts/c2/image", "alice", "", 404)

	// Path traversal and invalid IDs must be rejected with 400 or 404 (never 200).
	for _, badPath := range []string{
		"/api/projects/" + guestProjectID + "/plans/..%2F..%2F/concepts/c1/image",
		"/api/projects/" + guestProjectID + "/plans/run_INVALID/concepts/c1/image",
		"/api/projects/" + guestProjectID + "/plans/" + runID + "/concepts/c4/image",
		"/api/projects/" + guestProjectID + "/plans/" + runID + "/concepts/..%2Fsecret/image",
		"/api/projects/" + guestProjectID + "/plans/bad_run/concepts/c1/image",
	} {
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, badPath, nil)
		r.Header.Set("X-Owner", "alice")
		h.ServeHTTP(rec, r)
		if rec.Code != 400 && rec.Code != 404 {
			t.Fatalf("bad path %q: got status %d, want 400 or 404, body=%s", badPath, rec.Code, rec.Body.String())
		}
	}

	// DELETE /api/projects/{id} cleans up concept image directory on disk.
	api.json(http.MethodDelete, "/api/projects/"+guestProjectID, "alice", "", 200)
	if _, err := os.Stat(filepath.Join(imagesDir, guestProjectID)); !os.IsNotExist(err) {
		t.Fatalf("expected concept images cleaned up on delete, err=%v", err)
	}
}

func TestPlanApproveConceptIDValidationHTTP(t *testing.T) {
	markup := "<!doctype html>\n<html>\n<head><title>清单</title></head>\n<body>\n<p data-testid=\"todo-list\">待办清单</p>\n</body>\n</html>"
	core := engine.Spec{AppName: "清单", Summary: "待办清单",
		Features: []engine.Feature{{ID: "F1", Title: "添加待办"}},
		Data:     []engine.Collection{}, TestIDs: map[string]engine.TestID{"todo-list": {Desc: "待办列表"}},
		UI: engine.UI{Layout: "单列", Style: "简洁"}, Theme: &engine.ThemeSpec{Preset: design.Presets()[0]}}
	checks := agents.PlannerChecks{AcceptanceChecks: []engine.Check{{ID: "A1", Desc: "列表存在",
		Steps: []engine.Step{{"op": "expect_exists", "target": map[string]any{"testid": "todo-list"}}}}}}
	client := &planClient{calls: map[string]int{}, replies: map[string]string{
		string(llm.Routing):     agents.Context(engine.Route{Route: "new_app", Reason: "新建", Instruction: "做一个清单", UserFacing: "开始。"}),
		"spec":                  agents.Context(core),
		"planner_checks":        agents.Context(checks),
		string(llm.Coding):      `<atoms-file name="index.html">` + markup + "</atoms-file><atoms-summary>完成</atoms-summary>",
		string(llm.Summarizing): agents.Context(agents.Summary{Summary: "已完成。"}),
	}}
	api := newTestAPI(t, runner.EngineBuilder{Deps: orchestrator.Deps{LLM: client, Checker: passChecker{}, Seeder: orchestrator.NoSeed}})
	id, err := api.db.CreateOwnedProject("alice", "concept-http")
	noError(t, err)
	path := "/api/projects/" + id

	// concept_id disallowed outside plan_approve.
	api.json("POST", path+"/runs", "alice", `{"message":"hi","concept_id":"c1"}`, 400)
	// Invalid concept_id disallowed on plan_approve.
	api.json("POST", path+"/runs", "alice", `{"source":"plan_approve","concept_id":"c4"}`, 400)
	api.json("POST", path+"/runs", "alice", `{"source":"plan_approve","concept_id":"../c1"}`, 400)

	// Propose a plan, attach concepts, approve with concept_id c2.
	api.json("POST", path+"/runs", "alice", `{"message":"做一个清单","plan_gate":true}`, 202)
	detail := waitIdle(t, api, path)
	planRunID := detail["state"].(map[string]any)["pending_plan"].(map[string]any)["run_id"].(string)

	noError(t, api.db.UpdatePendingPlan(id, planRunID, func(pp *engine.PendingPlan) bool {
		pp.ConceptsStatus = "ready"
		pp.Concepts = []engine.PlanConcept{
			{ID: "c1", Name: "原方案", StyleDirection: "原风格", Theme: &engine.ThemeSpec{Preset: design.Espresso}},
			{ID: "c2", Name: "海洋蓝方案", StyleDirection: "海蓝清爽卡片风格", Theme: &engine.ThemeSpec{Preset: design.Ocean, Radius: "lg", Font: "sans", Density: "cozy"}},
			{ID: "c3", Name: "森林绿方案", StyleDirection: "自然绿色风格", Theme: &engine.ThemeSpec{Preset: design.Grove}},
		}
		return true
	}))

	api.json("POST", path+"/runs", "alice", `{"source":"plan_approve","plan_run_id":"`+planRunID+`","concept_id":"c2"}`, 202)
	doneDetail := waitIdle(t, api, path)
	specMap := doneDetail["state"].(map[string]any)["spec"].(map[string]any)
	uiMap := specMap["ui"].(map[string]any)
	themeMap := specMap["theme"].(map[string]any)
	if uiMap["style"] != "海蓝清爽卡片风格" || themeMap["preset"] != design.Ocean || themeMap["radius"] != "lg" {
		t.Fatalf("concept c2 was not applied: ui=%v theme=%v", uiMap, themeMap)
	}
}

func TestSPAIndexNoCacheAndHashedAssetsCacheable(t *testing.T) {
	db, err := sqlitestore.Open(filepath.Join(t.TempDir(), "spa.db"))
	noError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	webDir := t.TempDir()
	noError(t, os.WriteFile(filepath.Join(webDir, "index.html"), []byte("<!doctype html><html><body>spa</body></html>"), 0600))
	noError(t, os.MkdirAll(filepath.Join(webDir, "assets"), 0700))
	noError(t, os.WriteFile(filepath.Join(webDir, "assets", "index-abc123.js"), []byte("console.log('ok');"), 0600))

	h := httpapi.New(httpapi.Deps{Store: db, WebDir: webDir})

	for _, route := range []string{"/", "/index.html", "/p/p_123456789abc"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, route, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", route, rec.Code)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-cache, must-revalidate" {
			t.Fatalf("GET %s Cache-Control = %q, want %q", route, got, "no-cache, must-revalidate")
		}
	}

	assetRec := httptest.NewRecorder()
	h.ServeHTTP(assetRec, httptest.NewRequest(http.MethodGet, "/assets/index-abc123.js", nil))
	if assetRec.Code != http.StatusOK {
		t.Fatalf("GET /assets/index-abc123.js status = %d, want 200", assetRec.Code)
	}
	if got := assetRec.Header().Get("Cache-Control"); strings.Contains(got, "no-cache") || strings.Contains(got, "no-store") {
		t.Fatalf("hashed asset Cache-Control = %q, want cacheable", got)
	}
}

type funcImageGen func(ctx context.Context, prompt string) ([]byte, error)

func (f funcImageGen) Generate(ctx context.Context, prompt string) ([]byte, error) {
	return f(ctx, prompt)
}

func TestDeleteProjectDrainsInFlightVisualsBeforeRemovingDir(t *testing.T) {
	db, err := sqlitestore.Open(filepath.Join(t.TempDir(), "drain.db"))
	noError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	imagesDir := t.TempDir()
	core := engine.Spec{
		AppName:  "清单",
		Summary:  "待办清单",
		Features: []engine.Feature{{ID: "F1", Title: "添加待办"}},
		Data:     []engine.Collection{},
		TestIDs:  map[string]engine.TestID{"todo-list": {Desc: "待办列表"}},
		UI:       engine.UI{Layout: "单列", Style: "简洁"},
		Theme:    &engine.ThemeSpec{Preset: design.Presets()[0]},
	}
	ideatorReply := agents.Context(agents.IdeatorResult{
		Concepts: []agents.PlanConceptDraft{
			{ID: "c1", Name: "一", StyleDirection: "简洁卡片", Theme: &engine.ThemeSpec{Preset: design.Espresso}, ImagePrompt: "p1"},
			{ID: "c2", Name: "二", StyleDirection: "冷静表格", Theme: &engine.ThemeSpec{Preset: design.Ledger}, ImagePrompt: "p2"},
			{ID: "c3", Name: "三", StyleDirection: "温暖纸感", Theme: &engine.ThemeSpec{Preset: design.Editorial}, ImagePrompt: "p3"},
		},
	})
	client := &planClient{calls: map[string]int{}, replies: map[string]string{
		string(llm.Routing): agents.Context(engine.Route{Route: "new_app", Reason: "新建", Instruction: "做一个清单", UserFacing: "开始。"}),
		"spec":              agents.Context(core),
	}}
	runs, err := runner.New(db, runner.EngineBuilder{Deps: orchestrator.Deps{LLM: client, Checker: passChecker{}, Seeder: orchestrator.NoSeed}})
	noError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		noError(t, runs.Close(ctx))
	})

	var started atomic.Int32
	allStarted := make(chan struct{})
	var once sync.Once
	pngData := makeValidPNG(t)

	runs.EnablePlanVisuals(runner.PlanVisualsConfig{
		LLM: llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: ideatorReply}),
		Images: funcImageGen(func(ctx context.Context, prompt string) ([]byte, error) {
			if started.Add(1) == 2 {
				once.Do(func() { close(allStarted) })
			}
			<-ctx.Done()
			// Brief delay before exiting to simulate a worker finishing right as delete runs.
			time.Sleep(30 * time.Millisecond)
			return pngData, nil
		}),
		ImagesDir: imagesDir,
	})

	h := httpapi.New(httpapi.Deps{
		Store:            db,
		Runner:           runs,
		WebDir:           t.TempDir(),
		ConceptImagesDir: imagesDir,
	})
	api := testAPI{t: t, h: h, db: db}

	projectID, err := db.CreateOwnedProject("alice", "drain-http")
	noError(t, err)
	api.json(http.MethodPost, "/api/projects/"+projectID+"/runs", "alice", `{"message":"做一个清单","plan_gate":true}`, 202)
	waitIdle(t, api, "/api/projects/"+projectID)

	select {
	case <-allStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for image generation goroutines to start")
	}

	// DELETE must drain all visual goroutines BEFORE removing <ConceptImagesDir>/<projectID>.
	api.json(http.MethodDelete, "/api/projects/"+projectID, "alice", "", 200)
	// Wait briefly to confirm no straggler recreates the directory.
	time.Sleep(50 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(imagesDir, projectID)); !os.IsNotExist(err) {
		t.Fatalf("project concept image dir recreated or left behind after delete, err=%v", err)
	}
}
