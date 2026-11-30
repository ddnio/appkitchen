package httpapi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/orchestrator"
	"appkitchen/httpapi"
	"appkitchen/store/memstore"
)

func TestPutReplacesWholeRecord(t *testing.T) {
	api := newTestAPI(t, nil)
	id, err := api.db.CreateOwnedProject("alice", "数据")
	noError(t, err)
	dev := "/api/db/dev_" + id + "/tasks"
	item := api.json("POST", dev, "alice", `{"title":"旧","tag":"x","n":1}`, 201)["item"].(map[string]any)
	rid := item["id"].(string)

	api.json("PUT", dev+"/"+rid, "bob", `{"title":"偷改"}`, 403)
	api.json("PUT", "/api/db/live_unpublished/tasks/"+rid, "alice", `{"title":"x"}`, 404)
	api.json("PUT", dev+"/r_missing", "alice", `{"title":"x"}`, 404)
	api.json("PUT", dev+"/"+rid, "alice", `[]`, 400)
	if allow := api.call("PUT", dev, "alice", `{}`, 405).Header().Get("Allow"); allow != "GET, POST" {
		t.Fatalf("collection Allow = %q", allow)
	}
	if allow := api.call("POST", dev+"/"+rid, "alice", "", 405).Header().Get("Allow"); allow != "GET, PUT, PATCH, DELETE" {
		t.Fatalf("record Allow = %q", allow)
	}

	put := api.json("PUT", dev+"/"+rid, "alice", `{"id":"spoof","created_at":"spoof","updated_at":"spoof","title":"新","note":null}`, 200)["item"].(map[string]any)
	if put["id"] != rid || put["created_at"] != item["created_at"] || put["updated_at"] == "spoof" ||
		put["title"] != "新" || put["note"] != nil || len(put) != 5 {
		t.Fatalf("replaced record %+v", put)
	}
	if _, ok := put["tag"]; ok {
		t.Fatalf("PUT kept a removed key: %+v", put)
	}
	items := api.json("GET", dev, "alice", "", 200)["items"].([]any)
	if len(items) != 1 || len(items[0].(map[string]any)) != 5 || items[0].(map[string]any)["title"] != "新" {
		t.Fatalf("stored items %+v", items)
	}
	// PATCH keeps shallow-merge semantics.
	patched := api.json("PATCH", dev+"/"+rid, "alice", `{"tag":"y"}`, 200)["item"].(map[string]any)
	if patched["title"] != "新" || patched["tag"] != "y" {
		t.Fatalf("patched record %+v", patched)
	}

	// The verification harness (memstore) supports PUT as well.
	harnessAPI := testAPI{t, httpapi.NewHarness(memstore.NewDB()), api.db, api.path}
	row := harnessAPI.json("POST", "/api/db/verify-x/tasks", "", `{"a":1,"b":2}`, 201)["item"].(map[string]any)
	out := harnessAPI.json("PUT", "/api/db/verify-x/tasks/"+row["id"].(string), "", `{"a":3}`, 200)["item"].(map[string]any)
	if out["a"] != float64(3) || out["b"] != nil || len(out) != 4 {
		t.Fatalf("harness PUT %+v", out)
	}
}

func TestBatchLimits(t *testing.T) {
	api := newTestAPI(t, nil)
	id, err := api.db.CreateOwnedProject("alice", "批量")
	noError(t, err)
	path := "/api/db/dev_" + id + "/_batch"
	ops := func(n int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = fmt.Sprintf(`{"op":"add","collection":"items","data":{"i":%d}}`, i)
		}
		return `{"ops":[` + strings.Join(parts, ",") + `]}`
	}
	if results := api.json("POST", path, "alice", ops(200), 200)["results"].([]any); len(results) != 200 {
		t.Fatalf("200-op batch returned %d results", len(results))
	}
	if out := api.json("POST", path, "alice", ops(201), 413); !strings.Contains(out["error"].(string), "200") {
		t.Fatal(out)
	}
	huge := `{"ops":[{"op":"add","collection":"items","data":{"s":"` + strings.Repeat("x", 1<<20) + `"}}]}`
	api.json("POST", path, "alice", huge, 413)
	if items := api.json("GET", "/api/db/dev_"+id+"/items", "alice", "", 200)["items"].([]any); len(items) != 200 {
		t.Fatalf("rejected batches wrote records: %d items", len(items))
	}
}

func TestDetailOmitsVersionSource(t *testing.T) {
	api := newTestAPI(t, nil)
	id, err := api.db.CreateOwnedProject("alice", "大项目")
	noError(t, err)
	bundle := "<!doctype html><html><head></head><body><script>" + strings.Repeat("x", 3<<20) + "</script></body></html>"
	const testIDCount = 180
	spec := engine.Spec{AppName: "大项目", TestIDs: make(map[string]engine.TestID, testIDCount), AcceptanceChecks: []engine.Check{{ID: "A1"}}}
	for i := 0; i < testIDCount; i++ {
		spec.TestIDs[fmt.Sprintf("control-%03d", i)] = engine.TestID{Desc: "Point of sale form control for entering an order"}
	}
	for i := 0; i < 3; i++ {
		_, err = api.db.SaveVersion(id, engine.Version{
			Code: bundle, Files: map[string]string{"src/main.tsx": strings.Repeat("y", 40<<10)},
			Spec: spec,
		})
		noError(t, err)
	}
	w := api.call("GET", "/api/projects/"+id, "alice", "", 200)
	if size := w.Body.Len(); size >= 20_000 {
		t.Fatalf("detail is %d bytes", size)
	}
	var detail struct {
		State struct {
			Spec    engine.Spec
			Current map[string]json.RawMessage
		}
	}
	noError(t, json.Unmarshal(w.Body.Bytes(), &detail))
	if detail.State.Current["n"] == nil || detail.State.Spec.AppName != spec.AppName || len(detail.State.Spec.TestIDs) != testIDCount {
		t.Fatalf("detail lost current metadata or spec: %.300s", w.Body.String())
	}
	for _, key := range []string{"code", "files", "spec"} {
		if _, exists := detail.State.Current[key]; exists {
			t.Fatalf("state.current unexpectedly includes %s", key)
		}
	}
	if code := api.json("GET", "/api/projects/"+id+"/versions/3/code", "alice", "", 200); code["code"] != bundle {
		t.Fatal("code endpoint lost the bundle")
	}
}

func TestSSEHeartbeatIsNamedEvent(t *testing.T) {
	defer httpapi.SetHeartbeatInterval(20 * time.Millisecond)()
	api := newTestAPI(t, testBuilder(func(ctx context.Context, _ orchestrator.RunInput) (orchestrator.RunResult, error) {
		<-ctx.Done()
		return orchestrator.RunResult{}, ctx.Err()
	}))
	id, err := api.db.CreateOwnedProject("alice", "sse")
	noError(t, err)
	server := httptest.NewServer(api.h)
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", server.URL+"/api/projects/"+id+"/events?owner=alice", nil)
	noError(t, err)
	resp, err := server.Client().Do(req)
	noError(t, err)
	defer resp.Body.Close()
	read := bufio.NewReader(resp.Body)
	var frame strings.Builder
	for {
		line, err := read.ReadString('\n')
		noError(t, err)
		if line != "\n" {
			frame.WriteString(line)
			continue
		}
		if frame.String() == "event: heartbeat\ndata: {}\n" {
			break
		}
		if strings.Contains(frame.String(), "heartbeat") {
			t.Fatalf("malformed heartbeat %q", frame.String())
		}
		frame.Reset()
	}
	events := api.json("GET", "/api/projects/"+id+"/events/list", "alice", "", 200)["events"].([]any)
	if len(events) != 0 {
		t.Fatalf("heartbeat persisted events: %+v", events)
	}
}
