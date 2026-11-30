package httpapi_test

import (
	"net/http"
	"strings"
	"testing"

	"appkitchen/engine"
)

func TestBatchEndpointAndNamespaceIsolation(t *testing.T) {
	api := newTestAPI(t, nil)
	id, err := api.db.CreateOwnedProject("alice", "库存")
	noError(t, err)
	other, err := api.db.CreateOwnedProject("bob", "其他库存")
	noError(t, err)
	project := "/api/projects/" + id
	_, err = api.db.SaveVersion(id, engine.Version{Code: "<html><body>库存</body></html>"})
	noError(t, err)
	slug := api.json("POST", project+"/publish", "alice", "{}", 200)["publish_slug"].(string)
	dev, live := "/api/db/dev_"+id, "/api/db/live_"+slug
	const batch = "/_batch"
	const ops = `{"ops":[{"op":"add","collection":"stock","data":{"quantity":2}},{"op":"add","collection":"orders","data":{"title":"新订单"}}]}`

	api.json("POST", dev+batch+"?owner=alice", "bob", ops, 403)
	api.json("POST", "/api/db/dev_"+other+batch, "alice", ops, 403)
	api.json("POST", "/api/db/live_invalid"+batch, "alice", ops, 404)
	api.json("POST", "/api/db/verify_test"+batch, "alice", ops, 404)
	if allow := api.call("GET", dev+batch, "alice", "", 405).Header().Get("Allow"); allow != http.MethodPost {
		t.Fatalf("batch Allow = %q", allow)
	}
	if out := api.json("POST", dev+batch, "alice", `{"ops":[]}`, 200)["results"].([]any); len(out) != 0 {
		t.Fatalf("empty batch results %+v", out)
	}
	for _, invalid := range []string{
		`{"ops":null}`, `{"ops":[]}{}`, `{"ops":[{"op":"add","collection":"Bad","data":{}}]}`,
		`{"ops":[{"op":"add","collection":"stock","data":[]}]}`,
		`{"ops":[{"op":"update","collection":"stock","id":"../bad","data":{}}]}`,
	} {
		api.json("POST", dev+batch, "alice", invalid, 400)
	}
	tooLarge := `{"ops":[{"op":"add","collection":"stock","data":{"large":"` + strings.Repeat("x", engine.MaxRecordBytes) + `"}}]}`
	api.json("POST", dev+batch, "alice", tooLarge, 400)
	if items := api.json("GET", dev+"/stock", "alice", "", 200)["items"].([]any); len(items) != 0 {
		t.Fatalf("unauthorized or invalid batch wrote records: %+v", items)
	}

	results := api.json("POST", dev+batch, "alice", ops, 200)["results"].([]any)
	if len(results) != 2 {
		t.Fatalf("results %+v", results)
	}
	first := results[0].(map[string]any)
	rid := first["id"].(string)
	if first["op"] != "add" || first["collection"] != "stock" || first["item"].(map[string]any)["id"] != rid ||
		results[1].(map[string]any)["collection"] != "orders" {
		t.Fatalf("results %+v", results)
	}
	api.json("POST", live+batch, "", `{"ops":[{"op":"update","collection":"stock","id":"`+rid+`","data":{}}]}`, 404)
	liveOps := `{"ops":[{"op":"add","collection":"stock","data":{"quantity":9}}]}`
	api.json("POST", live+batch, "", liveOps, 200)
	rollback := `{"ops":[{"op":"update","collection":"stock","id":"` + rid +
		`","data":{"quantity":1}},{"op":"remove","collection":"orders","id":"missing"}]}`
	api.json("POST", dev+batch, "alice", rollback, 404)
	for _, tc := range []struct {
		base, owner string
		quantity    float64
	}{{dev, "alice", 2}, {live, "", 9}} {
		rows := api.json("GET", tc.base+"/stock", tc.owner, "", 200)["items"].([]any)
		if len(rows) != 1 || rows[0].(map[string]any)["quantity"] != tc.quantity {
			t.Fatalf("%s stock: %+v", tc.base, rows)
		}
	}
	data := api.json("GET", project+"/data", "alice", "", 200)["collections"].(map[string]any)
	if len(data) != 2 || len(data["orders"].([]any)) != 1 {
		t.Fatalf("data viewer collections %+v", data)
	}
	api.json("DELETE", project+"/publish", "alice", "", 200)
	api.json("POST", live+batch, "", liveOps, 404)
}
