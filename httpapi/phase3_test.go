package httpapi_test

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"appkitchen/engine"
)

func TestCheckoutConflictHTTPResponse(t *testing.T) {
	api := newTestAPI(t, nil)
	id, err := api.db.CreateOwnedProject("alice", "checkout")
	noError(t, err)
	app := "/api/db/dev_" + id
	stock := api.json("POST", app+"/products", "alice", `{"stock":5}`, 201)["item"].(map[string]any)
	body := fmt.Sprintf(`{"ops":[
		{"op":"add","collection":"orders","ref":"o","data":{"status":"paid"}},
		{"op":"update","collection":"products","id":%q,"if":{"stock":{"gte":3}},"inc":{"stock":-3}},
		{"op":"add","collection":"order_items","data":{"order_id":"$o.id"}}
	]}`, stock["id"])
	start := make(chan struct{})
	results := make(chan *httptest.ResponseRecorder, 2)
	for range 2 {
		go func() {
			<-start
			req := httptest.NewRequest("POST", app+"/_batch", strings.NewReader(body))
			req.Header.Set("X-Owner", "alice")
			res := httptest.NewRecorder()
			api.h.ServeHTTP(res, req)
			results <- res
		}()
	}
	close(start)
	seen := map[int]int{}
	for range 2 {
		res := <-results
		seen[res.Code]++
		if res.Code == 409 {
			var payload map[string]any
			noError(t, json.Unmarshal(res.Body.Bytes(), &payload))
			if payload["code"] != "condition_failed" || payload["op_index"] != float64(1) || payload["error"] == "" {
				t.Fatalf("conflict payload %+v", payload)
			}
		} else if res.Code != 200 {
			t.Fatalf("unexpected checkout response %d %s", res.Code, res.Body)
		}
	}
	if seen[200] != 1 || seen[409] != 1 {
		t.Fatalf("checkout statuses: %+v", seen)
	}
	current := api.json("GET", app+"/products/"+stock["id"].(string), "alice", "", 200)["item"].(map[string]any)
	orders := api.json("GET", app+"/orders", "alice", "", 200)["items"].([]any)
	items := api.json("GET", app+"/order_items", "alice", "", 200)["items"].([]any)
	if current["stock"] != float64(2) || len(orders) != 1 || len(items) != 1 ||
		items[0].(map[string]any)["order_id"] != orders[0].(map[string]any)["id"] {
		t.Fatalf("stock %+v, orders %+v, items %+v", current, orders, items)
	}
	invalidInc := fmt.Sprintf(`{"ops":[{"op":"update","collection":"products","id":%q,"inc":{"stock":null}}]}`, stock["id"])
	api.json("POST", app+"/_batch", "alice", invalidInc, 400)
}

func TestRecordAndQueryRoutes(t *testing.T) {
	api := newTestAPI(t, nil)
	id, err := api.db.CreateOwnedProject("alice", "query")
	noError(t, err)
	path := "/api/db/dev_" + id + "/items"
	var firstID string
	for i, payload := range []string{
		`{"status":"open","z":1,"a":0, "escaped.key":true}`,
		`{"status":"open","z":2,"a":3, "escaped.key":true}`,
		`{"status":"open","z":2,"a":2, "escaped.key":true}`,
		`{"status":"closed","z":4,"a":4, "escaped.key":true}`,
		`{"status":"open","z":4,"a":4, "escaped.key":1}`,
	} {
		row := api.json("POST", path, "alice", payload, 201)["item"].(map[string]any)
		if i == 0 {
			firstID = row["id"].(string)
		}
	}
	item := api.json("GET", path+"/"+firstID, "alice", "", 200)["item"].(map[string]any)
	if item["id"] != firstID || item["escaped.key"] != true {
		t.Fatalf("record %+v", item)
	}
	api.json("GET", path+"/"+firstID, "bob", "", 403)
	api.json("GET", path+"/absent", "alice", "", 404)
	route := path + "/_query"
	query := `{"where":{"status":"open","escaped.key":true},"sort":{"z":"desc","a":"asc"},"limit":2}`
	out := api.json("POST", route, "alice", query, 200)
	items := out["items"].([]any)
	if out["total"] != float64(3) || len(items) != 2 ||
		items[0].(map[string]any)["a"] != float64(2) || items[1].(map[string]any)["a"] != float64(3) {
		t.Fatalf("query result %+v", out)
	}
	count := api.json("POST", route, "alice", `{"where":{"status":"open"},"limit":0}`, 200)
	if len(count["items"].([]any)) != 0 || count["total"] != float64(4) {
		t.Fatalf("count response %+v", count)
	}
	empty := api.json("POST", route, "alice", `{"where":{"status":"missing"}}`, 200)
	if len(empty["items"].([]any)) != 0 || empty["total"] != float64(0) {
		t.Fatalf("empty query response %+v", empty)
	}
	api.json("POST", route, "bob", query, 403)
	api.json("GET", route, "alice", "", 405)
	for _, bad := range []string{`null`, `{"where":[]}`, `{"sort":{"z":"DESC"}}`, `{"limit":-1}`, `{"limit":0.5}`} {
		api.json("POST", route, "alice", bad, 400)
	}
}

func TestClearSeedAndPublishOptIn(t *testing.T) {
	api := newTestAPI(t, nil)
	id, err := api.db.CreateOwnedProject("alice", "seeded")
	noError(t, err)
	project := "/api/projects/" + id
	dev := "/api/db/dev_" + id + "/tasks"
	const code = "<html><body>seed demo</body></html>"
	seedV1 := map[string][]engine.Record{"tasks": {{"id": "seed_tasks_1", "title": "demo one"}}}
	seedV2 := map[string][]engine.Record{"tasks": {{"id": "seed_tasks_1", "title": "demo two"}}}
	_, err = api.db.SaveVersion(id, engine.Version{Code: code, Seed: seedV1})
	noError(t, err)
	_, err = api.db.SaveVersion(id, engine.Version{Code: code, Seed: seedV2})
	noError(t, err)
	version, err := api.db.Version(id, 1)
	noError(t, err)
	if version.Seed["tasks"][0]["title"] != "demo one" {
		t.Fatalf("stored version seed %+v", version.Seed)
	}
	api.json("POST", dev, "alice", `{"title":"user data","_origin":"seed"}`, 201)
	shown := api.json("GET", project+"/data", "alice", "", 200)["collections"].(map[string]any)
	rows := shown["tasks"].([]any)
	if len(shown) != 1 || len(rows) != 2 || rows[0].(map[string]any)["title"] != "demo one" ||
		rows[0].(map[string]any)["_origin"] != "seed" || rows[1].(map[string]any)["_origin"] != "user" {
		t.Fatalf("data listing %+v", shown)
	}
	clear := project + "/data/seed"
	api.json("DELETE", clear+"?env=dev", "bob", "", 403)
	api.json("DELETE", clear+"?env=invalid", "alice", "", 400)
	api.json("DELETE", clear+"?env=live", "alice", "", 404)
	if n := api.json("DELETE", clear, "alice", "", 200)["deleted"]; n != float64(1) {
		t.Fatalf("deleted dev count %v", n)
	}
	if n := api.json("DELETE", clear, "alice", "", 200)["deleted"]; n != float64(0) {
		t.Fatalf("second clear count %v", n)
	}
	remaining := api.json("GET", dev, "alice", "", 200)["items"].([]any)
	if len(remaining) != 1 || remaining[0].(map[string]any)["title"] != "user data" {
		t.Fatalf("remaining dev data %+v", remaining)
	}
	publish := project + "/publish"
	slug := api.json("POST", publish, "alice", `{}`, 200)["publish_slug"].(string)
	live := "/api/db/live_" + slug + "/tasks"
	if items := api.json("GET", live, "", "", 200)["items"].([]any); len(items) != 0 {
		t.Fatalf("publication seeded by default: %+v", items)
	}
	api.json("POST", publish, "alice", `{"version_n":1,"include_seed":true}`, 200)
	item := api.json("GET", live+"/seed_tasks_1", "", "", 200)["item"].(map[string]any)
	if item["title"] != "demo one" || item["_origin"] != nil {
		t.Fatalf("selected live seed %+v", item)
	}
	api.json("POST", live, "", `{"title":"live user"}`, 201)
	api.json("POST", publish, "alice", `{"include_seed":true}`, 200)
	count := api.json("POST", live+"/_query", "", `{"limit":0}`, 200)["total"]
	if count != float64(2) {
		t.Fatalf("live data count %v after repeat publish", count)
	}
	if n := api.json("DELETE", clear+"?env=live", "alice", "", 200)["deleted"]; n != float64(1) {
		t.Fatalf("deleted live count %v", n)
	}
	api.json("POST", publish, "alice", `{"include_seed":true}`, 200)
	if items := api.json("GET", live, "", "", 200)["items"].([]any); len(items) != 1 || items[0].(map[string]any)["title"] != "live user" {
		t.Fatalf("live data after clear and publish %+v", items)
	}
	api.json("DELETE", publish, "alice", "", 200)
	api.json("GET", live+"/seed_tasks_1", "", "", 404)
	api.json("POST", live+"/_query", "", `{}`, 404)
}
