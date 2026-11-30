package sqlitestore

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"appkitchen/engine"
	"appkitchen/store/memstore"
)

type phase3Store interface {
	engine.DBStore
	GetRecord(app, coll, id string) (engine.Record, error)
	QueryRecords(app, coll string, where engine.Record, sort map[string]string, limit int) ([]engine.Record, int, error)
	ListWithOrigin(app, coll string) ([]engine.Record, error)
	Collections(app string) ([]string, error)
	SeedNamespace(app string, seed map[string][]engine.Record) (int, error)
	ClearSeedData(app string) (int, error)
}

func TestConditionalCheckoutAcrossSQLiteConnections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "checkout.db")
	a, err := Open(path)
	requireOK(t, err)
	defer a.Close()
	b, err := Open(path)
	requireOK(t, err)
	defer b.Close()

	const app = "dev_checkout"
	stock, err := a.Add(app, "products", engine.Record{"stock": 5, "status": "active"})
	requireOK(t, err)
	id := stock["id"].(string)
	ops := []engine.BatchOp{
		{Op: "add", Collection: "orders", Ref: "o", Data: engine.Record{"status": "created"}},
		{Op: "add", Collection: "order_items", Data: engine.Record{"order_id": "$o.id", "label": "$$o.id",
			"nested": []any{engine.Record{"order": "$o.id"}}}},
		{Op: "update", Collection: "products", ID: id, Inc: map[string]float64{"stock": -3},
			If: map[string]any{"status": "active", "stock": engine.Record{"gte": 3, "lt": 10}}},
		{Op: "update", Collection: "orders", ID: "$o.id", Data: engine.Record{"status": "paid"},
			If: map[string]any{"status": engine.Record{"eq": "created", "ne": "paid"}}},
	}
	type outcome struct {
		results []engine.BatchResult
		err     error
	}
	done := make(chan outcome, 2)
	start := make(chan struct{})
	for _, db := range []*Store{a, b} {
		go func(db *Store) {
			<-start
			results, err := db.Batch(context.Background(), app, ops)
			done <- outcome{results, err}
		}(db)
	}
	close(start)
	var success, conflicts int
	for range 2 {
		got := <-done
		if got.err == nil {
			success++
			orderID := got.results[0].ID
			item := got.results[1].Item
			if item["order_id"] != orderID || item["label"] != "$o.id" ||
				item["nested"].([]any)[0].(map[string]any)["order"] != orderID || got.results[3].ID != orderID {
				t.Fatalf("reference results %+v", got.results)
			}
		} else {
			var failure *engine.ConditionFailedError
			if !errors.As(got.err, &failure) || failure.OpIndex != 2 || got.results != nil {
				t.Fatalf("expected rolled-back condition at index 2, got %+v", got)
			}
			conflicts++
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatalf("successes %d, conflicts %d", success, conflicts)
	}
	current, err := a.GetRecord(app, "products", id)
	requireOK(t, err)
	orders, err := a.List(app, "orders")
	requireOK(t, err)
	items, err := a.List(app, "order_items")
	requireOK(t, err)
	if current["stock"] != json.Number("2") || len(orders) != 1 || len(items) != 1 ||
		orders[0]["id"] != items[0]["order_id"] || orders[0]["status"] != "paid" {
		t.Fatalf("stock %+v orders %+v items %+v", current, orders, items)
	}
}

func TestPhase3StoreParity(t *testing.T) {
	sqlite, err := Open(":memory:")
	requireOK(t, err)
	defer sqlite.Close()
	for name, db := range map[string]phase3Store{"sqlite": sqlite, "memory": memstore.NewDB()} {
		t.Run(name, func(t *testing.T) {
			const app = "app"
			one, err := db.Add(app, "rows", engine.Record{"status": "open", "stock": 5, "_origin": "seed", "nullable": nil, "object": engine.Record{"n": 1}})
			requireOK(t, err)
			two, err := db.Add(app, "rows", engine.Record{"status": "open", "stock": 2, "nullable": false})
			requireOK(t, err)
			_, err = db.Add(app, "rows", engine.Record{"status": "open", "stock": "5"})
			requireOK(t, err)
			id := one["id"].(string)
			found, err := db.GetRecord(app, "rows", id)
			requireOK(t, err)
			if !reflect.DeepEqual(one, found) || found["_origin"] != nil {
				t.Fatalf("get %+v, original %+v", found, one)
			}
			if _, err := db.GetRecord(app, "rows", "missing"); !errors.Is(err, engine.ErrNotFound) {
				t.Fatalf("missing record: %v", err)
			}
			rows, total, err := db.QueryRecords(app, "rows", engine.Record{"status": "open"}, map[string]string{"stock": "asc"}, 1)
			requireOK(t, err)
			if total != 3 || len(rows) != 1 || rows[0]["id"] != two["id"] {
				t.Fatalf("filtered sorted page %+v, total %d", rows, total)
			}
			for _, filter := range []engine.Record{
				{"nullable": nil}, {"stock": 5.0}, {"object": engine.Record{"n": json.Number("1.0")}},
			} {
				rows, total, err := db.QueryRecords(app, "rows", filter, nil, 0)
				requireOK(t, err)
				if len(rows) != 0 || total != 1 {
					t.Errorf("filter %+v: rows %+v, total %d", filter, rows, total)
				}
			}
			for _, invalid := range []engine.BatchOp{
				{Op: "add", Collection: "rows", Ref: "o", Data: engine.Record{}},
				{Op: "add", Collection: "rows", Data: engine.Record{"link": "$unknown.id"}},
				{Op: "add", Collection: "rows", Data: engine.Record{"link": "$later.id"}},
				{Op: "update", Collection: "rows", ID: id, Inc: map[string]float64{"stock": math.Inf(1)}},
				{Op: "update", Collection: "rows", ID: id, Inc: map[string]float64{"text": 1}},
				{Op: "update", Collection: "rows", ID: id, Data: engine.Record{"stock": 2}, Inc: map[string]float64{"stock": -1}},
				{Op: "remove", Collection: "rows", ID: id, If: engine.Record{"stock": engine.Record{"bad": 3}}},
			} {
				ops := []engine.BatchOp{
					{Op: "add", Collection: "staged", Ref: "o", Data: engine.Record{}},
					invalid,
					{Op: "add", Collection: "staged", Ref: "later", Data: engine.Record{}},
				}
				if results, err := db.Batch(context.Background(), app, ops); !errors.Is(err, engine.ErrInvalidBatchOp) || results != nil {
					t.Fatalf("op %+v: results %+v, error %v", invalid, results, err)
				}
			}
			for _, predicate := range []engine.Record{{"stock": "5"}, {"stock": engine.Record{"gt": "1"}},
				{"missing": engine.Record{"ne": 1}}, {"status": engine.Record{"eq": "closed"}}} {
				_, err := db.Batch(context.Background(), app, []engine.BatchOp{
					{Op: "add", Collection: "staged", Data: engine.Record{}},
					{Op: "remove", Collection: "rows", ID: id, If: predicate},
				})
				var conflict *engine.ConditionFailedError
				if !errors.As(err, &conflict) || conflict.OpIndex != 1 {
					t.Fatalf("predicate %+v: %v", predicate, err)
				}
			}
			_, err = db.Batch(context.Background(), app, []engine.BatchOp{
				{Op: "remove", Collection: "rows", ID: "missing", If: engine.Record{}},
			})
			var conflict *engine.ConditionFailedError
			if !errors.As(err, &conflict) || conflict.OpIndex != 0 {
				t.Fatalf("missing conditional target: %v", err)
			}
			staged, err := db.List(app, "staged")
			requireOK(t, err)
			if len(staged) != 0 {
				t.Fatalf("staged mutations survived: %+v", staged)
			}
		})
		t.Run(name+"/seed", func(t *testing.T) {
			const app = "seed_namespace"
			user, err := db.Add(app, "parents", engine.Record{"name": "existing user row"})
			requireOK(t, err)
			seed := map[string][]engine.Record{
				"children": {{"parent_id": engine.Record{"$ref": "p"}, "refs": []any{"$ref:parents:0"}, "literal": "$$ref:p"}},
				"parents":  {{"id": "seed_parents_1", "$key": "p", "name": "demo"}},
			}
			bad := map[string][]engine.Record{"parents": {{"name": strings.Repeat("x", engine.MaxRecordBytes)}}}
			if n, err := db.SeedNamespace(app, bad); n != 0 || !errors.Is(err, engine.ErrRecordTooLarge) {
				t.Fatalf("failed seed %+v, error %v", n, err)
			}
			inserted, err := db.SeedNamespace(app, seed)
			requireOK(t, err)
			if inserted != 2 {
				t.Fatalf("seed inserted %d after rollback", inserted)
			}
			children, err := db.ListWithOrigin(app, "children")
			requireOK(t, err)
			if len(children) != 1 || children[0]["parent_id"] != "seed_parents_1" ||
				children[0]["refs"].([]any)[0] != "seed_parents_1" || children[0]["literal"] != "$ref:p" ||
				children[0]["_origin"] != "seed" {
				t.Fatalf("seed links or origin %+v", children)
			}
			names, err := db.Collections(app)
			requireOK(t, err)
			if !reflect.DeepEqual(names, []string{"children", "parents"}) {
				t.Fatalf("seed marker leaked: %+v", names)
			}
			inserted, err = db.SeedNamespace(app, seed)
			requireOK(t, err)
			if inserted != 0 {
				t.Fatalf("duplicate seed inserted %d", inserted)
			}
			_, err = db.Update(app, "parents", "seed_parents_1", engine.Record{"name": "edited demo", "_origin": "user"})
			requireOK(t, err)
			deleted, err := db.ClearSeedData(app)
			requireOK(t, err)
			if deleted != 2 {
				t.Fatalf("deleted %d demo rows", deleted)
			}
			parents, err := db.ListWithOrigin(app, "parents")
			requireOK(t, err)
			if len(parents) != 1 || parents[0]["id"] != user["id"] || parents[0]["_origin"] != "user" {
				t.Fatalf("preserved rows %+v", parents)
			}
			inserted, err = db.SeedNamespace(app, seed)
			requireOK(t, err)
			if inserted != 0 {
				t.Fatalf("seed respawned after clear: %d", inserted)
			}
		})
	}
}
