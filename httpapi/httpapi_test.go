package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/httpapi"
	"appkitchen/store/memstore"
)

func TestDBContract(t *testing.T) {
	handler := httpapi.New(httpapi.Deps{DB: memstore.NewDB()})
	call := func(method, path, body string, code int) map[string]any {
		t.Helper()
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if w.Code != code {
			t.Fatalf("%s %s: status %d, body %s", method, path, w.Code, w.Body.String())
		}
		var result map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if code >= 400 && result["error"] == nil {
			t.Fatalf("missing error: %v", result)
		}
		return result
	}
	path := "/api/db/verify-one/todos"
	if list := call("GET", path, "", 200)["items"].([]any); len(list) != 0 {
		t.Fatalf("items %+v", list)
	}
	first := call("POST", path, `{"text":"甲","id":"spoof","created_at":"invalid"}`, 201)["item"].(map[string]any)
	second := call("POST", path, `{"text":"乙"}`, 201)["item"].(map[string]any)
	id := first["id"].(string)
	if !regexp.MustCompile("^r_[0-9a-f]{12}$").MatchString(id) {
		t.Fatalf("id %q", id)
	}
	for _, field := range []string{"created_at", "updated_at"} {
		timestamp := first[field].(string)
		if _, err := time.Parse(time.RFC3339Nano, timestamp); err != nil || !strings.HasSuffix(timestamp, "Z") {
			t.Fatalf("%s=%q err=%v", field, timestamp, err)
		}
	}
	list := call("GET", path, "", 200)["items"].([]any)
	if len(list) != 2 || list[0].(map[string]any)["id"] != id || list[1].(map[string]any)["id"] != second["id"] {
		t.Fatalf("result not ordered: %+v", list)
	}
	changed := call("PATCH", path+"/"+id, `{"text":"更新","id":"spoof","created_at":"spoof","updated_at":"spoof"}`, 200)["item"].(map[string]any)
	if changed["id"] != id || changed["created_at"] != first["created_at"] || changed["updated_at"] == "spoof" || changed["text"] != "更新" {
		t.Fatalf("update %+v", changed)
	}
	call("PATCH", path+"/unknown", `{"text":"缺失"}`, 404)
	call("DELETE", path+"/"+id, "", 200)
	call("DELETE", path+"/"+id, "", 200)
	call("DELETE", path+"/does-not-exist", "", 200)
	for _, bad := range []string{"/api/db//todos", "/api/db/app/Bad", "/api/db/app/todos/", "/api/db/" + strings.Repeat("x", 81) + "/todos"} {
		call("GET", bad, "", 400)
	}
	for _, bad := range []string{"null", "[]", "{} {}", `{"large":"` + strings.Repeat("x", engine.MaxRecordBytes) + `"}`} {
		call("POST", path, bad, 400)
	}
	call("GET", path+"/unknown", "", 404)
	const batchPath = "/api/db/verify-one/_batch"
	rolledBack := `{"ops":[{"op":"add","collection":"todos","data":{"text":"rollback"}},{"op":"remove","collection":"todos","id":"missing"}]}`
	call("POST", batchPath, rolledBack, 404)
	if items := call("GET", path, "", 200)["items"].([]any); len(items) != 1 {
		t.Fatalf("in-memory batch only partly rolled back: %+v", items)
	}
	commit := `{"ops":[{"op":"remove","collection":"todos","id":"` + second["id"].(string) +
		`"},{"op":"add","collection":"archive","data":{"text":"乙"}}]}`
	if results := call("POST", batchPath, commit, 200)["results"].([]any); len(results) != 2 {
		t.Fatalf("in-memory batch results %+v", results)
	}
	if items := call("GET", path, "", 200)["items"].([]any); len(items) != 0 {
		t.Fatalf("in-memory batch did not remove todo: %+v", items)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/harness.html?mode=verify", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "window.atomsHarness") {
		t.Fatalf("harness status %d", w.Code)
	}
}
