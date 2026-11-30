package seed_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/llm"
	"appkitchen/engine/seed"
	"appkitchen/store/seeddata"
)

func posSpec() engine.Spec {
	return engine.Spec{AppName: "咖啡收银", Summary: "点单与库存", Features: []engine.Feature{{ID: "F1", Title: "点单"}},
		Data: []engine.Collection{
			{Collection: "products", Fields: []any{
				map[string]any{"name": "name", "type": "string"}, map[string]any{"name": "price", "type": "number"},
				map[string]any{"name": "stock", "type": "integer"}, map[string]any{"name": "available", "type": "boolean"},
			}},
			{Collection: "orders", Fields: map[string]any{"product_id": "string", "qty": "number", "paid_at": "date"}},
			{Collection: "notes", Fields: []string{"text", "order_ids:array"}},
		}}
}

func decode(t *testing.T, text string) any {
	t.Helper()
	decoded, err := seed.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	return decoded
}

func TestFieldsAcceptsPlannerShapes(t *testing.T) {
	for _, tc := range []struct {
		raw  any
		want []seed.Field
	}{
		{[]string{"name", "price:number"}, []seed.Field{{"name", ""}, {"price", seed.TypeNumber}}},
		{[]any{"title", map[string]any{"name": "done", "type": "boolean"}, map[string]any{"key": "due", "type": "日期"}, 3},
			[]seed.Field{{"title", ""}, {"done", seed.TypeBoolean}, {"due", seed.TypeDate}}},
		{map[string]any{"amount": map[string]any{"type": "金额"}}, []seed.Field{{"amount", seed.TypeNumber}}},
		{map[string]string{"tags": "string[]"}, []seed.Field{{"tags", seed.TypeArray}}},
		{[]any{"bad name", "ok_name:text"}, []seed.Field{{"ok_name", seed.TypeString}}},
		{"name, price", nil},
	} {
		if got := seed.Fields(tc.raw); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("Fields(%#v) = %#v, want %#v", tc.raw, got, tc.want)
		}
	}
}

func TestValidateAndNormalizeResolvesReferencesAndDropsMalformedRows(t *testing.T) {
	reply := "```json\n" + `{"seed":{
		"products":[
			{"$key":"products-1","name":"燕麦拿铁","price":28,"stock":40,"available":true,"id":"x","created_at":"2020"},
			{"$key":"products-2","name":"手冲耶加雪菲","price":"32元","stock":12},
			{"$key":"products-3","name":"可颂","price":16,"stock":30,"extra":"ignored","color":null},
			"not an object",
			{"$key":"products-1","name":"重复键","price":1}
		],
		"orders":[
			{"$key":"orders-1","product_id":{"$ref":"products-1"},"qty":2,"paid_at":"2026-11-20"},
			{"$key":"orders-2","product_id":{"$ref":"products-2"},"qty":1,"paid_at":"2026-11-21"},
			{"$key":"orders-3","product_id":"products-3","qty":1,"paid_at":"2026-11-22"},
			{"$key":"orders-4","product_id":{"$ref":"products-9"},"qty":1,"paid_at":"2026-11-22"},
			{"$key":"orders-5","product_id":{"$ref":"products-1","extra":1},"qty":1,"paid_at":"2026-11-22"},
			{"product_id":"$ref:products-3","qty":3,"paid_at":""}
		],
		"notes":[
			{"text":"周末备货","order_ids":[{"$ref":"orders-1"},"$ref:orders-3"]},
			{"text":"引用失效订单","order_ids":[{"$ref":"orders-2"}]},
			{"text":"混合列表","order_ids":[{"$ref":"orders-1"},"plain"]}
		],
		"ghosts":[{"name":"未声明集合"}]
	}}` + "\n```"
	data, stats := seed.ValidateAndNormalize(posSpec(), decode(t, reply))

	products := data["products"]
	if len(products) != 2 || products[0]["id"] != "seed_products_1" || products[1]["id"] != "seed_products_2" {
		t.Fatalf("products = %#v", products)
	}
	if _, leaked := products[0]["created_at"]; leaked || products[0]["name"] != "燕麦拿铁" {
		t.Fatalf("system fields leaked or row changed: %#v", products[0])
	}
	if _, leaked := products[1]["extra"]; leaked || products[1]["name"] != "可颂" {
		t.Fatalf("undeclared field kept: %#v", products[1])
	}

	orders := data["orders"]
	if len(orders) != 2 {
		t.Fatalf("orders = %#v", orders)
	}
	if orders[0]["product_id"] != "seed_products_1" || orders[1]["product_id"] != "seed_products_2" || orders[1]["id"] != "seed_orders_2" {
		t.Fatalf("references not resolved to kept ids: %#v", orders)
	}

	notes := data["notes"]
	if len(notes) != 1 || !reflect.DeepEqual(notes[0]["order_ids"], []any{"seed_orders_1", "seed_orders_2"}) {
		t.Fatalf("notes = %#v", notes)
	}
	if _, exists := data["ghosts"]; exists {
		t.Fatal("undeclared collection kept")
	}
	// Dropped: products-2 (bad price), "not an object", duplicate key, orders-2 (its product
	// was dropped), orders-4 (dangling), orders-5 (bad ref), the empty date, and two notes.
	if stats.Kept != 5 || stats.Dropped != 9 {
		t.Fatalf("stats = %+v", stats)
	}
}

func TestValidateAndNormalizeCapsRowsAndAcceptsBareCollections(t *testing.T) {
	spec := engine.Spec{Data: []engine.Collection{{Collection: "habits", Fields: []string{"name", "streak:number"}}}}
	rows := make([]any, 0, 20)
	for i := range 20 {
		rows = append(rows, map[string]any{"name": "早起", "streak": float64(i)})
	}
	data, stats := seed.ValidateAndNormalize(spec, map[string]any{"habits": rows})
	if len(data["habits"]) != seed.MaxRows || stats.Dropped != 20-seed.MaxRows {
		t.Fatalf("kept %d rows, stats %+v", len(data["habits"]), stats)
	}
	if data, _ := seed.ValidateAndNormalize(spec, []any{}); data != nil {
		t.Fatal("non-object reply produced data")
	}
	huge := map[string]any{"habits": []any{map[string]any{"name": strings.Repeat("长", seed.MaxRowBytes)}}}
	if data, _ := seed.ValidateAndNormalize(spec, huge); data != nil {
		t.Fatal("oversized row kept")
	}
}

func TestSeedRejectsNestedMalformedReferencesAndNumericLinks(t *testing.T) {
	spec := engine.Spec{Data: []engine.Collection{
		{Collection: "app_settings", Fields: []string{"theme"}},
		{Collection: "entries", Fields: []string{"values:array", "rank:number", "parent_id:string"}},
	}}
	reply := `{"seed":{
		"app_settings":[{"$key":"settings","theme":"light"},{"$key":"extra","theme":"dark"}],
		"entries":[
			{"rank":1,"values":[{"items":["$ref:settings"]}]},
			{"$key":"bad_array","values":["plain","$ref: "]},
			{"values":["plain","$ref:settings"]},
			{"$key":"bad_nested","values":[{"items":[{"$ref":7}]}]},
			{"$key":"bad_number","rank":{"$ref":"settings"}},
			{"rank":"seed_app_settings_1"},
			{"parent_id":{"$ref":"bad_array"}},
			{"parent_id":{"$ref":"bad_nested"}},
			{"parent_id":{"$ref":"bad_number"}},
			{"parent_id":{"$ref":"extra"}}
		]
	}}`
	seeds, stats := seed.ValidateAndNormalize(spec, decode(t, reply))
	if stats != (seed.Stats{Kept: 2, Dropped: 10}) || len(seeds["app_settings"]) != 1 || seeds["app_settings"][0]["theme"] != "light" {
		t.Fatalf("normalized seed %#v, stats %+v", seeds, stats)
	}
	want := []any{map[string]any{"items": []any{"seed_app_settings_1"}}}
	if got := seeds["entries"][0]["values"]; !reflect.DeepEqual(got, want) {
		t.Fatalf("nested reference: %#v, want %#v", got, want)
	}
	rows, err := seeddata.Prepare(seeds, func(string, int) (string, error) {
		return "", errors.New("normalized rows should have IDs")
	})
	if err != nil || len(rows) != 2 {
		t.Fatalf("prepare %+v, err %v", rows, err)
	}
}

func TestValidateAndNormalizeKeepsUndeclaredFieldShapes(t *testing.T) {
	spec := engine.Spec{Data: []engine.Collection{{Collection: "entries", Fields: "自由格式"}}}
	data, _ := seed.ValidateAndNormalize(spec, map[string]any{"entries": []any{
		map[string]any{"title": "第一篇", "tags": []any{"生活"}, "bad key": 1},
	}})
	if len(data["entries"]) != 1 || data["entries"][0]["title"] != "第一篇" || data["entries"][0]["bad key"] != nil {
		t.Fatalf("entries = %#v", data)
	}
}

func TestGenerateUsesFastModelRequest(t *testing.T) {
	var captured llm.Req
	client := completeFunc(func(ctx context.Context, req llm.Req) (string, error) {
		captured = req
		if _, ok := ctx.Deadline(); !ok {
			t.Error("seed request has no deadline")
		}
		return `{"seed":{"products":[{"$key":"products-1","name":"美式","price":18,"stock":5}],"orders":[],"notes":[]}}`, nil
	})
	data, err := seed.Generate(context.Background(), client, posSpec(), "做个咖啡店收银")
	if err != nil || len(data["products"]) != 1 {
		t.Fatalf("data = %#v, err = %v", data, err)
	}
	if captured.Kind != seed.Kind || captured.MaxTokens != 4000 || captured.Timeout != 45*time.Second ||
		!strings.HasPrefix(captured.Messages[0].Content, "seed@v1") || !strings.Contains(captured.Messages[1].Content, "做个咖啡店收银") ||
		!strings.Contains(captured.Messages[1].Content, `"collection":"orders"`) {
		t.Fatalf("request = %+v", captured)
	}
	if model := llm.ModelFor(llm.NewFake(), seed.Kind); model != "fake-fast" {
		t.Fatalf("seed kind maps to %q, want the fast model", model)
	}
}

func TestGenerateSkipsEmptySpecsAndReportsFailures(t *testing.T) {
	called := false
	never := completeFunc(func(context.Context, llm.Req) (string, error) { called = true; return "", nil })
	if data, err := seed.Generate(context.Background(), never, engine.Spec{Data: []engine.Collection{}}, "x"); data != nil || err != nil || called {
		t.Fatalf("empty spec: data=%v err=%v called=%v", data, err, called)
	}

	llmErr := errors.New("upstream down")
	for name, tc := range map[string]struct {
		client llm.Client
		want   error
	}{
		"llm error":  {completeFunc(func(context.Context, llm.Req) (string, error) { return "", llmErr }), llmErr},
		"not json":   {completeFunc(func(context.Context, llm.Req) (string, error) { return "抱歉", nil }), nil},
		"no rows":    {completeFunc(func(context.Context, llm.Req) (string, error) { return `{"seed":{"products":[1,2]}}`, nil }), seed.ErrNoRows},
		"nil client": {nil, nil},
	} {
		data, err := seed.Generate(context.Background(), tc.client, posSpec(), "x")
		if data != nil || err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
			t.Errorf("%s: data=%v err=%v", name, data, err)
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	blocking := completeFunc(func(ctx context.Context, _ llm.Req) (string, error) {
		cancel()
		<-ctx.Done()
		return "", ctx.Err()
	})
	if _, err := seed.Generate(ctx, blocking, posSpec(), "x"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled generate: %v", err)
	}
}

type completeFunc func(context.Context, llm.Req) (string, error)

func (f completeFunc) Complete(ctx context.Context, req llm.Req) (string, error) { return f(ctx, req) }
func (f completeFunc) Stream(ctx context.Context, req llm.Req, _ func(string)) (string, error) {
	return f(ctx, req)
}
