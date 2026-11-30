package sqlitestore

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"appkitchen/engine"
)

func TestBatchCommitsOrderedChanges(t *testing.T) {
	db, err := Open(":memory:")
	requireOK(t, err)
	defer db.Close()
	const app = "dev_checkout"
	stock, err := db.Add(app, "stock", engine.Record{"quantity": 2})
	requireOK(t, err)
	cart, err := db.Add(app, "cart", engine.Record{"sku": "A"})
	requireOK(t, err)
	stockID, cartID := stock["id"].(string), cart["id"].(string)
	large := strings.Repeat("x", 200*1024)
	results, err := db.Batch(context.Background(), app, []engine.BatchOp{
		{Op: "update", Collection: "stock", ID: stockID, Data: engine.Record{"quantity": 1, "id": "spoof", "created_at": "spoof"}},
		{Op: "update", Collection: "stock", ID: stockID, Data: engine.Record{"status": "sold"}},
		{Op: "add", Collection: "orders", Data: engine.Record{"sku": "A", "note": large}},
		{Op: "remove", Collection: "cart", ID: cartID},
	})
	requireOK(t, err)
	if len(results) != 4 ||
		results[0].ID != stockID || results[0].Item["id"] != stockID || results[0].Item["created_at"] != stock["created_at"] ||
		results[1].Item["quantity"] != json.Number("1") || results[1].Item["status"] != "sold" ||
		results[2].Op != "add" || results[2].Collection != "orders" || results[2].ID == "" ||
		results[2].Item["id"] != results[2].ID || results[2].Item["note"] != large ||
		!reflect.DeepEqual(results[3], engine.BatchResult{Op: "remove", Collection: "cart", ID: cartID}) {
		t.Fatal("batch returned unexpected ordered results or metadata")
	}
	for coll, want := range map[string][]engine.Record{
		"stock": {results[1].Item}, "orders": {results[2].Item}, "cart": {},
	} {
		rows, err := db.List(app, coll)
		if !reflect.DeepEqual(must(t, rows, err), want) {
			t.Errorf("%s does not match committed results", coll)
		}
	}
}

func TestBatchRollsBackEveryMutationOnError(t *testing.T) {
	db, err := Open(":memory:")
	requireOK(t, err)
	defer db.Close()
	const app = "dev_checkout"
	stock, err := db.Add(app, "stock", engine.Record{"quantity": 2})
	requireOK(t, err)
	cart, err := db.Add(app, "cart", engine.Record{"sku": "A"})
	requireOK(t, err)
	stockID, cartID := stock["id"].(string), cart["id"].(string)
	for _, tc := range []struct {
		name string
		op   engine.BatchOp
		want error
	}{
		{"missing update", engine.BatchOp{Op: "update", Collection: "stock", ID: "missing", Data: engine.Record{}}, engine.ErrNotFound},
		{"missing remove", engine.BatchOp{Op: "remove", Collection: "stock", ID: "missing"}, engine.ErrNotFound},
		{"oversize update", engine.BatchOp{Op: "update", Collection: "stock", ID: stockID,
			Data: engine.Record{"large": strings.Repeat("x", engine.MaxRecordBytes)}}, engine.ErrRecordTooLarge},
		{"invalid operation", engine.BatchOp{Op: "list", Collection: "stock"}, engine.ErrInvalidBatchOp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			results, err := db.Batch(context.Background(), app, []engine.BatchOp{
				{Op: "update", Collection: "stock", ID: stockID, Data: engine.Record{"quantity": 1}},
				{Op: "remove", Collection: "cart", ID: cartID},
				{Op: "add", Collection: "orders", Data: engine.Record{"sku": "A"}},
				tc.op,
			})
			if !errors.Is(err, tc.want) || results != nil {
				t.Fatalf("partial results %+v, error %v", results, err)
			}
			for coll, want := range map[string][]engine.Record{"stock": {stock}, "cart": {cart}, "orders": {}} {
				rows, err := db.List(app, coll)
				if !reflect.DeepEqual(must(t, rows, err), want) {
					t.Errorf("%s survived rollback with rows %+v", coll, rows)
				}
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	ops := []engine.BatchOp{{Op: "add", Collection: "orders", Data: engine.Record{}}}
	if results, err := db.Batch(ctx, app, ops); !errors.Is(err, context.Canceled) || results != nil {
		t.Fatalf("canceled results %+v, error %v", results, err)
	}
	rows, err := db.List(app, "orders")
	if len(must(t, rows, err)) != 0 {
		t.Fatalf("canceled write persisted: %+v", rows)
	}
}
