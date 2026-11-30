package httpapi_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/bundle"
	"appkitchen/harness"
	"appkitchen/httpapi"
	"appkitchen/store/cas"
	"appkitchen/store/memstore"
	"appkitchen/store/sqlitestore"
)

// countingCompiler returns HTML naming the build mode and label, counting calls and optionally
// blocking until gate closes.
type countingCompiler struct {
	label   string
	calls   atomic.Int32
	gate    chan struct{}
	started chan struct{}
	once    sync.Once
}

func (c *countingCompiler) Build(ctx context.Context, in bundle.BuildInput) (*bundle.BuildOutput, error) {
	c.calls.Add(1)
	if c.started != nil {
		c.once.Do(func() { close(c.started) })
	}
	if c.gate != nil {
		select {
		case <-c.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &bundle.BuildOutput{HTML: "<!doctype html>\n<html lang=\"zh-CN\"><head><meta charset=\"utf-8\">" + harness.ReactMarker +
		"</head><body><div id=\"root\"></div>\n<script>/*" + c.label + " " + string(in.Mode) + " " + in.Files["src/App.tsx"] +
		"*/</script></body></html>"}, nil
}

func reactProject(t *testing.T, api testAPI, owner string, app string) string {
	t.Helper()
	id, err := api.db.CreateProjectWithEngine(owner, "React", engine.EngineReact)
	noError(t, err)
	_, err = api.db.SaveVersion(id, engine.Version{Code: "<html>dev bundle</html>",
		Files: map[string]string{"src/main.tsx": "main", "src/App.tsx": app}})
	noError(t, err)
	return id
}

func withCompiler(api testAPI, compiler bundle.Builder, toolchain string) testAPI {
	api.h = httpapi.New(httpapi.Deps{Store: api.db, Compiler: compiler, ToolchainID: toolchain})
	return api
}

func TestBuildCacheSingleflight(t *testing.T) {
	store := memstore.NewArtifacts()
	cache := httpapi.NewBuildCache(store, "tc", 0)
	key := cache.Key(engine.EngineReact, cas.TargetPreview, "source")
	var calls atomic.Int32
	gate := make(chan struct{})
	build := func(ctx context.Context) ([]byte, error) {
		calls.Add(1)
		<-gate
		return []byte("<html>built</html>"), nil
	}
	const waiters = 50
	var wg sync.WaitGroup
	results := make(chan error, waiters)
	for range waiters {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, err := cache.Get(context.Background(), key, cas.TargetPreview, true, build)
			if err == nil {
				var html []byte
				if html, err = a.HTML(); err == nil && string(html) != "<html>built</html>" {
					err = errors.New("wrong document " + string(html))
				}
			}
			results <- err
		}()
	}
	// One extra waiter gives up on its own without disturbing the shared build.
	ctx, cancel := context.WithCancel(context.Background())
	canceled := make(chan error, 1)
	go func() {
		_, err := cache.Get(ctx, key, cas.TargetPreview, true, build)
		canceled <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancel()
	if err := <-canceled; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled waiter: %v", err)
	}
	close(gate)
	wg.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("%d builds for one key", calls.Load())
	}
	if stored, err := store.Artifact(key); err != nil || stored.Pinned {
		t.Fatalf("preview artifact stored %+v, %v", stored, err)
	}
	// After eviction the stored artifact is reused without building.
	cache.Evict()
	if _, err := cache.Get(context.Background(), key, cas.TargetPreview, true, build); err != nil || calls.Load() != 1 {
		t.Fatalf("after eviction: %v, %d builds", err, calls.Load())
	}
}

func TestBuildCacheCancelsAbandonedBuildAndBoundsBytes(t *testing.T) {
	cache := httpapi.NewBuildCache(nil, "tc", 4<<10)
	stopped := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := cache.Get(ctx, "k", cas.TargetPreview, false, func(ctx context.Context) ([]byte, error) {
			<-ctx.Done()
			close(stopped)
			return nil, ctx.Err()
		})
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("build kept running after its last waiter left")
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	// A fresh request after an abandoned build starts a new one instead of inheriting the cancel.
	if _, err := cache.Get(context.Background(), "k", cas.TargetPreview, false, func(context.Context) ([]byte, error) {
		return []byte("ok"), nil
	}); err != nil {
		t.Fatalf("rebuild after abandonment: %v", err)
	}

	random := make([]byte, 3<<10)
	for i := range random {
		random[i] = byte(i*7919 + i/13) // Poorly compressible.
	}
	for _, key := range []string{"a", "b", "c", "d"} {
		_, err := cache.Get(context.Background(), key, cas.TargetPreview, false, func(context.Context) ([]byte, error) {
			return random, nil
		})
		noError(t, err)
		if cache.Size() > 4<<10 {
			t.Fatalf("cache holds %d bytes over its 4 KiB budget", cache.Size())
		}
	}
}

func TestVersionDocContract(t *testing.T) {
	api := newTestAPI(t, nil)
	compiler := &countingCompiler{label: "A", gate: make(chan struct{})}
	api = withCompiler(api, compiler, "tc-doc")
	id := reactProject(t, api, "alice", "app source")
	server := httptest.NewServer(api.h)
	defer server.Close()
	docURL := server.URL + "/api/projects/" + id + "/versions/1/doc?target=preview"

	// 50 concurrent loads of the same document compile once.
	const loads = 50
	type result struct {
		status int
		etag   string
		body   string
		header http.Header
	}
	results := make(chan result, loads)
	var wg sync.WaitGroup
	for range loads {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest("GET", docURL, nil)
			req.Header.Set("X-Owner", "alice")
			resp, err := http.DefaultTransport.RoundTrip(req) // No transparent gzip: read raw bytes.
			if err != nil {
				results <- result{status: -1, body: err.Error()}
				return
			}
			defer resp.Body.Close()
			raw, _ := io.ReadAll(resp.Body)
			if resp.Header.Get("Content-Encoding") == "gzip" {
				r, err := gzip.NewReader(bytes.NewReader(raw))
				if err == nil {
					raw, _ = io.ReadAll(r)
				}
			}
			results <- result{resp.StatusCode, resp.Header.Get("ETag"), string(raw), resp.Header}
		}()
	}
	time.Sleep(100 * time.Millisecond)
	close(compiler.gate)
	wg.Wait()
	close(results)
	var etag string
	for r := range results {
		if r.status != 200 || r.etag == "" || (etag != "" && r.etag != etag) {
			t.Fatalf("doc load: %d %q %.200s", r.status, r.etag, r.body)
		}
		etag = r.etag
		if r.header.Get("Content-Type") != "text/html; charset=utf-8" ||
			r.header.Get("Cache-Control") != "private, no-cache" ||
			!strings.HasPrefix(r.header.Get("Content-Security-Policy"), httpapi.DocCSP) {
			t.Fatalf("doc headers %+v", r.header)
		}
		if !strings.Contains(r.body, "A verify app source") || !strings.Contains(r.body, "atoms-probe") || !strings.Contains(r.body, "atoms-db") {
			t.Fatalf("preview doc body %.300s", r.body)
		}
	}
	if n := compiler.calls.Load(); n != 1 {
		t.Fatalf("%d compiles for 50 concurrent loads", n)
	}
	if want := `default-src 'none'; script-src 'unsafe-inline' 'wasm-unsafe-eval'; style-src 'unsafe-inline'; img-src https: data: blob:; media-src data: blob:; worker-src blob:; font-src data:; connect-src 'none'`; httpapi.DocCSP != want {
		t.Fatalf("CSP %q", httpapi.DocCSP)
	}

	path := "/api/projects/" + id + "/versions/1/doc"
	// Revalidate the cached artifact without compiling again.
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("X-Owner", "alice")
	req.Header.Set("If-None-Match", etag)
	w := httptest.NewRecorder()
	api.h.ServeHTTP(w, req)
	if w.Code != http.StatusNotModified || w.Header().Get("ETag") != etag || w.Body.Len() != 0 {
		t.Fatalf("revalidation %d %q", w.Code, w.Header().Get("ETag"))
	}
	api.call("GET", path+"?owner=alice", "", "", 403)
	api.call("GET", path, "mallory", "", 403)
	api.call("GET", path+"?owner=mallory", "", "", 403)
	api.call("GET", path, "", "", 403)
	api.call("GET", path+"?target=publish", "alice", "", 400)
	api.call("GET", "/api/projects/"+id+"/versions/7/doc", "alice", "", 404)
	if n := compiler.calls.Load(); n != 1 {
		t.Fatalf("%d compiles after cached loads", n)
	}

	// /render keeps working for clients that still use srcdoc.
	render := api.json("GET", "/api/projects/"+id+"/versions/1/render", "alice", "", 200)
	html := render["html"].(string)
	lines := strings.Split(html, "\n")
	line, col := int(render["inject_line"].(float64)), int(render["inject_col"].(float64))
	if line < 1 || line > len(lines) || !strings.HasPrefix(lines[line-1][col-1:], harness.Runtime()) ||
		int(render["inject_len"].(float64)) != len(harness.Runtime()) || !strings.Contains(html, "app source") {
		t.Fatalf("render coordinates line=%d col=%d", line, col)
	}

	// A version that fails to compile yields a readable page, not a cached artifact.
	failing := withCompiler(api, publishCompiler(func(context.Context, bundle.BuildInput) (*bundle.BuildOutput, error) {
		return &bundle.BuildOutput{}, errors.New("esbuild: <bad> syntax")
	}), "tc-other")
	req = httptest.NewRequest("GET", path, nil)
	req.Header.Set("X-Owner", "alice")
	req.Header.Set("If-None-Match", "*")
	page := httptest.NewRecorder()
	failing.h.ServeHTTP(page, req)
	if page.Code != http.StatusUnprocessableEntity || !strings.Contains(page.Body.String(), "&lt;bad&gt;") ||
		page.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("compile failure page: %d %s", page.Code, page.Body)
	}
	noCompiler := withCompiler(api, nil, "tc-none")
	if out := noCompiler.json("GET", path, "alice", "", 503); out["code"] != "compiler_unavailable" {
		t.Fatal(out)
	}
}

func TestPreviewDocTicket(t *testing.T) {
	api := newTestAPI(t, nil)
	const app = "<html><head></head><body>ticket preview</body></html>"
	id, err := api.db.CreateOwnedProject("alice", "Ticket preview")
	noError(t, err)
	other, err := api.db.CreateOwnedProject("alice", "Another project")
	noError(t, err)
	for _, project := range []string{id, id, other} {
		_, err := api.db.SaveVersion(project, engine.Version{Code: app})
		noError(t, err)
	}
	version := "/api/projects/" + id + "/versions/1"
	doc := version + "/doc"
	endpoint := version + "/doc-ticket"
	api.call("POST", endpoint+"?owner=alice", "", "", 403)
	api.call("POST", endpoint, "mallory", "", 403)
	api.call("POST", "/api/projects/"+id+"/versions/3/doc-ticket", "alice", "", 404)
	api.call("POST", "/api/projects/missing/versions/1/doc-ticket", "alice", "", 404)

	result := api.json("POST", endpoint, "alice", "", 200)
	ticket, _ := result["ticket"].(string)
	docURL := doc + "?target=preview&ticket=" + ticket
	if ticket == "" || result["doc_url"] != docURL || result["expires_in"] != float64(300) {
		t.Fatalf("ticket response: %+v", result)
	}
	if res := api.call("GET", docURL, "", "", 200); !strings.Contains(res.Body.String(), "ticket preview") {
		t.Fatal("ticket did not serve the preview")
	}
	api.call("GET", "/api/projects/"+id+"/versions/2/doc?ticket="+ticket, "", "", 403)
	api.call("GET", "/api/projects/"+other+"/versions/1/doc?ticket="+ticket, "", "", 403)
	payload, signature, ok := strings.Cut(ticket, ".")
	if !ok || signature == "" {
		t.Fatal("ticket lacks a signature")
	}
	replacement := "A"
	if signature[0] == 'A' {
		replacement = "B"
	}
	api.call("GET", doc+"?ticket="+payload+"."+replacement+signature[1:], "", "", 403)
	api.call("GET", doc+"?ticket=invalid", "alice", "", 403)
	api.call("GET", docURL+"&owner=alice", "", "", 403)
	api.call("GET", doc+"?owner=", "alice", "", 403)
	api.call("GET", version+"?ticket="+ticket, "", "", 403)

	restarted := withCompiler(api, nil, "")
	restarted.call("GET", docURL, "", "", 403)
}

func TestPublishedDocRevalidatesLiveHash(t *testing.T) {
	api := newTestAPI(t, nil)
	id, err := api.db.CreateOwnedProject("alice", "App")
	noError(t, err)
	for _, body := range []string{"original", "replacement"} {
		_, err := api.db.SaveVersion(id, engine.Version{Code: "<html><head></head><body>" + body + "</body></html>"})
		noError(t, err)
	}
	publish := "/api/projects/" + id + "/publish"
	path := api.json("POST", publish, "alice", "{\"version_n\":1}", 200)["url"].(string) + "/doc"
	live := api.call("GET", path, "", "", 200)
	etag := live.Header().Get("ETag")
	if etag == "" {
		t.Fatal("published doc lacks ETag")
	}
	pinned := path + "?h=" + strings.Trim(etag, "\"")
	warm := api.call("GET", pinned, "", "", 200)
	if warm.Header().Get("Cache-Control") != "public, no-cache" || warm.Header().Get("ETag") != etag {
		t.Fatalf("pinned doc headers: %+v", warm.Header())
	}
	api.call("GET", path+"?h=foreign", "", "", 404)
	api.call("GET", path+"?h=", "", "", 404)

	revalidate := func(status int) {
		t.Helper()
		req := httptest.NewRequest("GET", pinned, nil)
		req.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		api.h.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("pinned doc revalidation: %d, want %d", w.Code, status)
		}
	}
	revalidate(304)
	api.call("DELETE", publish, "alice", "", 200)
	revalidate(404)
	api.call("POST", publish, "alice", "{\"version_n\":2}", 200)
	revalidate(404)
}

func TestPublishedReactDocOmitsProbe(t *testing.T) {
	api := newTestAPI(t, nil)
	compiler := &countingCompiler{label: "A"}
	api = withCompiler(api, compiler, "tc")
	id := reactProject(t, api, "alice", "live app")
	pub := api.json("POST", "/api/projects/"+id+"/publish", "alice", "", 200)
	url := pub["url"].(string)
	shell := api.call("GET", url, "", "", 200).Body.String()
	if strings.Contains(shell, "live app") || !strings.Contains(shell, "/atoms-host.js") {
		t.Fatalf("shell %.400s", shell)
	}
	doc := api.call("GET", url+"/doc", "", "", 200)
	body := doc.Body.String()
	if !strings.Contains(body, "A publish live app") || !strings.Contains(body, "atoms-db") || !strings.Contains(body, harness.PublishRuntime()) {
		t.Fatalf("published doc %.300s", body)
	}
	for _, probe := range []string{"atoms-probe", "MutationObserver", "console.error"} {
		if strings.Contains(body, probe) {
			t.Fatalf("published React doc contains probe code %q", probe)
		}
	}
	if strings.Contains(body, ".btn-primary") {
		t.Fatal("published React doc contains the vanilla theme")
	}
	host := api.call("GET", "/atoms-host.js", "", "", 200)
	if host.Header().Get("Content-Type") != "text/javascript; charset=utf-8" || !strings.Contains(host.Body.String(), "AtomsHost") {
		t.Fatalf("atoms-host.js %q", host.Header())
	}
}

func TestImmutablePublishSurvivesToolchainBumpEvictionAndRestart(t *testing.T) {
	api := newTestAPI(t, nil)
	cache := httpapi.NewBuildCache(api.db, "tc-A", 0)
	api.h = httpapi.New(httpapi.Deps{Store: api.db, Compiler: &countingCompiler{label: "toolchain-A"}, Cache: cache})
	id := reactProject(t, api, "alice", "src")
	url := api.json("POST", "/api/projects/"+id+"/publish", "alice", "", 200)["url"].(string)
	before := api.call("GET", url+"/doc", "", "", 200)
	if !strings.Contains(before.Body.String(), "toolchain-A publish") {
		t.Fatal(before.Body)
	}
	cache.Evict()

	// A new toolchain rebuilds previews but never touches the live app, even without a compiler.
	bumped := &countingCompiler{label: "toolchain-B"}
	api = withCompiler(api, bumped, "tc-B")
	preview := api.call("GET", "/api/projects/"+id+"/versions/1/doc", "alice", "", 200)
	if !strings.Contains(preview.Body.String(), "toolchain-B verify") {
		t.Fatal("preview did not rebuild under the new toolchain")
	}
	after := api.call("GET", url+"/doc", "", "", 200)
	if after.Body.String() != before.Body.String() || after.Header().Get("ETag") != before.Header().Get("ETag") {
		t.Fatal("published artifact changed after a toolchain bump")
	}
	if bumped.calls.Load() != 1 {
		t.Fatalf("toolchain bump recompiled the publication: %d builds", bumped.calls.Load())
	}

	// Restart: a new Store and handler without any compiler or runtime still serve the pinned bytes.
	reopened, err := sqlitestore.Open(api.path)
	noError(t, err)
	defer reopened.Close()
	restarted := testAPI{t, httpapi.New(httpapi.Deps{Store: reopened, ToolchainID: "tc-C"}), reopened, api.path}
	page := restarted.call("GET", url+"/doc", "", "", 200)
	if page.Body.String() != before.Body.String() {
		t.Fatal("published artifact changed after restart")
	}
	// Republishing the same version under the new toolchain is a new, separately pinned artifact.
	api.json("POST", "/api/projects/"+id+"/publish", "alice", `{"version_n":1}`, 200)
	if body := api.call("GET", url+"/doc", "", "", 200).Body.String(); !strings.Contains(body, "toolchain-B publish") {
		t.Fatal("republish did not switch to the new build")
	}
}

func TestSlowPublishNeverResurrectsUnpublishedApp(t *testing.T) {
	for _, previouslyPublished := range []bool{false, true} {
		name := "first publish"
		if previouslyPublished {
			name = "republish"
		}
		t.Run(name, func(t *testing.T) {
			api := newTestAPI(t, nil)
			fast := &countingCompiler{label: "fast"}
			api = withCompiler(api, fast, "tc")
			id := reactProject(t, api, "alice", "v1")
			path := "/api/projects/" + id
			if previouslyPublished {
				api.json("POST", path+"/publish", "alice", "", 200)
			}

			slow := &countingCompiler{label: "slow", gate: make(chan struct{}), started: make(chan struct{})}
			api = withCompiler(api, slow, "tc-slow")
			published := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				req := httptest.NewRequest("POST", path+"/publish", strings.NewReader("{}"))
				req.Header.Set("X-Owner", "alice")
				w := httptest.NewRecorder()
				api.h.ServeHTTP(w, req)
				published <- w
			}()
			select {
			case <-slow.started:
			case <-time.After(5 * time.Second):
				t.Fatal("publish never started compiling")
			}
			// Unpublish lands while the publish build is in flight; it is not blocked by it.
			api.json("DELETE", path+"/publish", "alice", "", 200)
			close(slow.gate)
			w := <-published
			if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "publication_conflict") {
				t.Fatalf("slow publish after unpublish: %d %s", w.Code, w.Body)
			}
			p, err := api.db.Project(id)
			noError(t, err)
			if p.PublishSlug != "" || p.PublishedVersionN != 0 {
				t.Fatalf("unpublished app resurrected: %+v", p.ProjectSummary)
			}
			if published := api.json("GET", "/api/projects?scope=published", "", "", 200)["projects"].([]any); len(published) != 0 {
				t.Fatalf("published list %+v", published)
			}
		})
	}
}

func TestConcurrentPublishAndUnpublishInvariant(t *testing.T) {
	api := newTestAPI(t, nil)
	api = withCompiler(api, &countingCompiler{label: "c"}, "tc")
	id := reactProject(t, api, "alice", "v1")
	path := "/api/projects/" + id
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			method := "POST"
			if i%2 == 1 {
				method = "DELETE"
			}
			req := httptest.NewRequest(method, path+"/publish", strings.NewReader("{}"))
			req.Header.Set("X-Owner", "alice")
			w := httptest.NewRecorder()
			api.h.ServeHTTP(w, req)
			if w.Code != 200 && w.Code != http.StatusConflict {
				t.Errorf("%s publish: %d %s", method, w.Code, w.Body)
			}
		}()
	}
	wg.Wait()
	// The final state is consistent: either live with a pinned artifact, or fully offline.
	api.json("DELETE", path+"/publish", "alice", "", 200)
	p, err := api.db.Project(id)
	noError(t, err)
	if p.PublishSlug != "" || p.PublishedVersionN != 0 {
		t.Fatalf("after final unpublish: %+v", p.ProjectSummary)
	}
	url := api.json("POST", path+"/publish", "alice", "", 200)["url"].(string)
	api.call("GET", url+"/doc", "", "", 200)
}
