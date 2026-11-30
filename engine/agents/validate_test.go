package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"appkitchen/engine"
	"appkitchen/engine/llm"
)

func TestContextKeepsSourceCharacters(t *testing.T) {
	const source = `const state = useState<Category | "all">("all"); const visible = a && b;`
	raw := Context(map[string]string{"current_code": source})
	for _, escape := range []string{`\u003c`, `\u003e`, `\u0026`} {
		if strings.Contains(raw, escape) {
			t.Errorf("context contains %s: %s", escape, raw)
		}
	}
	var decoded map[string]string
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded["current_code"] != source {
		t.Fatalf("context did not round trip: %q, %v", raw, err)
	}
}

func TestPlannerTextAssertionsRequireDeclaredTargets(t *testing.T) {
	spec := engine.Spec{
		AppName: "公告", Summary: "展示公告", Features: []engine.Feature{{ID: "F1", Title: "公告"}},
		Data: []engine.Collection{}, UI: engine.UI{Layout: "单列", Style: "简洁"},
		TestIDs:          map[string]engine.TestID{"announcement": {Desc: "公告正文"}},
		AcceptanceChecks: []engine.Check{{ID: "A1", Desc: "公告显示"}},
	}
	for _, op := range []string{"expect_text", "expect_no_text"} {
		t.Run(op, func(t *testing.T) {
			step := engine.Step{"op": op, "value": "公告"}
			spec.AcceptanceChecks[0].Steps = []engine.Step{step}
			if err := engine.ValidateAcceptance(spec.AcceptanceChecks, spec.TestIDs); err == nil || !strings.Contains(err.Error(), "缺少 target") {
				t.Fatalf("missing target error = %v", err)
			}
			req := llm.Req{Kind: llm.Planning, Schema: SpecSchema()}
			invalid := llm.FakeReply{Kind: llm.Planning, Text: Context(spec)}
			step["target"] = map[string]any{"testid": "announcement"}
			valid := llm.FakeReply{Kind: llm.Planning, Text: Context(spec)}
			retries := 0
			acceptAll := func(engine.Spec) error { return nil }
			_, err := llm.Structured(context.Background(), llm.NewFake(invalid, valid), req, acceptAll, func(reason error) {
				retries++
				if !strings.Contains(reason.Error(), "target") {
					t.Errorf("schema error = %v", reason)
				}
			})
			if err != nil || retries != 1 || ValidateSpec(spec) != nil {
				t.Fatalf("planner retries=%d result=%v validation=%v", retries, err, ValidateSpec(spec))
			}
		})
	}
}

func TestSpecAndEditLimits(t *testing.T) {
	ids := make(map[string]engine.TestID)
	for i := 1; i <= 30; i++ {
		ids[fmt.Sprintf("control-%d", i)] = engine.TestID{Desc: "测试控件"}
	}
	var checks []engine.Check
	for i := 1; i <= 6; i++ {
		check := engine.Check{ID: fmt.Sprintf("A%d", i), Desc: "验收控件"}
		for j := 1; j <= 12; j++ {
			check.Steps = append(check.Steps, engine.Step{
				"op": "expect_exists", "target": map[string]any{"testid": fmt.Sprintf("control-%d", j)},
			})
		}
		checks = append(checks, check)
	}
	spec := engine.Spec{
		AppName: "控件", Summary: "展示控件", Features: []engine.Feature{{ID: "F1", Title: "控件"}},
		Data: []engine.Collection{}, TestIDs: ids, UI: engine.UI{Layout: "单列", Style: "简洁"}, AcceptanceChecks: checks,
	}
	requireSpec := func() {
		t.Helper()
		if err := ValidateSpec(spec); err != nil {
			t.Fatal(err)
		}
		reply := llm.FakeReply{Kind: llm.Planning, Text: Context(spec)}
		req := llm.Req{Kind: llm.Planning, Schema: SpecSchema()}
		if _, err := llm.Structured(context.Background(), llm.NewFake(reply), req, ValidateSpec, nil); err != nil {
			t.Fatal(err)
		}
	}
	requireSpec()
	ids["control-over"] = engine.TestID{Desc: "超限控件"}
	if err := ValidateSpec(spec); err == nil {
		t.Fatal("accepted 31 testids")
	}
	delete(ids, "control-over")
	spec.AcceptanceChecks = append(checks, engine.Check{ID: "A7", Desc: "超限检查", Steps: checks[0].Steps})
	if err := ValidateSpec(spec); err == nil {
		t.Fatal("accepted seven checks")
	}
	spec.AcceptanceChecks = checks
	checks[0].Steps = append(checks[0].Steps, checks[0].Steps[0])
	if err := ValidateSpec(spec); err == nil {
		t.Fatal("accepted 13 steps")
	}
	checks[0].Steps = checks[0].Steps[:12]
	checks[0].ID = "A7"
	if err := ValidateSpec(spec); err == nil {
		t.Fatal("accepted A7")
	}

	newIDs := make(map[string]engine.TestID)
	for i := 1; i <= 6; i++ {
		newIDs[fmt.Sprintf("new-control-%d", i)] = engine.TestID{Desc: "新增控件"}
	}
	route := engine.Route{Route: "small_edit", Reason: "调整", Instruction: "加控件", UserFacing: "开始调整", NewTestIDs: newIDs}
	req := llm.Req{Kind: llm.Routing, Schema: RouteSchema}
	client := llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: Context(route)})
	if _, err := llm.Structured(context.Background(), client, req, ValidateRoute, nil); err != nil {
		t.Fatal(err)
	}
	item := engine.Suggestion{Label: "加控件", Route: route.Route, Instruction: route.Instruction, NewTestIDs: newIDs}
	if err := ValidateSuggestion(item); err != nil {
		t.Fatal(err)
	}
	newIDs["new-control-over"] = engine.TestID{Desc: "超限控件"}
	if ValidateRoute(route) == nil || ValidateSuggestion(item) == nil {
		t.Fatal("accepted seven new_testids")
	}
}

func TestRouteSchemaAcceptsNullInactiveFields(t *testing.T) {
	const raw = `{"route":"small_edit","reason":"仅改标题","instruction":"修改标题","user_facing":"我会更新标题","clarify":null,"answer":null}`
	client := llm.NewFake(llm.FakeReply{Kind: llm.Routing, Text: raw})
	route, err := llm.Structured(context.Background(), client, llm.Req{Kind: llm.Routing, Schema: RouteSchema}, ValidateRoute, nil)
	if err != nil || route.Route != "small_edit" || route.Clarify != nil || route.Answer != "" {
		t.Fatalf("route=%+v err=%v", route, err)
	}
}

func TestRouteStillRequiresActiveFields(t *testing.T) {
	for _, route := range []string{"clarify", "question"} {
		t.Run(route, func(t *testing.T) {
			raw := `{"route":"` + route + `","reason":"需处理","instruction":"","user_facing":"我会处理","clarify":null,"answer":null}`
			reply := llm.FakeReply{Kind: llm.Routing, Text: raw}
			client := llm.NewFake(reply, reply)
			_, err := llm.Structured[engine.Route](context.Background(), client, llm.Req{Kind: llm.Routing, Schema: RouteSchema}, ValidateRoute, nil)
			var parseErr *llm.ParseError
			if !errors.As(err, &parseErr) {
				t.Fatalf("expected validation failure, got %v", err)
			}
		})
	}
}

func TestPlannerSpecDoesNotIncludeChangelog(t *testing.T) {
	const raw = `{"app_name":"公告","summary":"展示公告","features":[{"id":"F1","title":"公告"}],"data":[],"testids":{"announcement":{"desc":"公告正文","dynamic":false}},"ui":{"layout":"单列","style":"卡片"},"acceptance_checks":[{"id":"A1","desc":"首屏可见","steps":[{"op":"expect_exists","target":{"testid":"announcement"}}]}]}`
	req := llm.Req{Kind: llm.Planning, Schema: SpecSchema()}
	client := llm.NewFake(llm.FakeReply{Kind: llm.Planning, Text: raw})
	spec, err := llm.Structured(context.Background(), client, req, ValidateSpec, nil)
	if err != nil || spec.Changelog != nil {
		t.Fatalf("spec=%+v err=%v", spec, err)
	}

	reply := llm.FakeReply{Kind: llm.Planning, Text: raw[:len(raw)-1] + `,"changelog":[]}`}
	_, err = llm.Structured(context.Background(), llm.NewFake(reply, reply), req, ValidateSpec, nil)
	var parseErr *llm.ParseError
	if !errors.As(err, &parseErr) {
		t.Fatalf("expected schema rejection of changelog, got %v", err)
	}
}

func TestPlannerRepairsSnapshotNamesBeforeSchemaValidation(t *testing.T) {
	const raw = `{
		"app_name":"公告","summary":"展示公告","features":[{"id":"F1","title":"公告"}],"data":[],
		"testids":{"announcement":{"desc":"公告正文","dynamic":false}},
		"ui":{"layout":"单列","style":"卡片"},
		"acceptance_checks":[
			{"id":"A1","desc":"计数","steps":[
				{"op":"snapshot_count","name":"completedCountBefore","target":{"testid":"announcement"}},
				{"op":"snapshot_count","name":"completedCountBetween","target":{"testid":"announcement"}},
				{"op":"snapshot_count","name":"completedcountbe","target":{"testid":"announcement"}},
				{"op":"expect_count_delta","from":"completedCountBefore","target":{"testid":"announcement"},"delta":-1},
				{"op":"expect_count_delta","from":"completedCountBetween","target":{"testid":"announcement"},"delta":0},
				{"op":"expect_count_delta","from":"completedcountbe","target":{"testid":"announcement"},"delta":1}
			]},
			{"id":"A2","desc":"文本","steps":[
				{"op":"snapshot_text","name":"completedCountBefore"},
				{"op":"expect_text_changed","from":"completedCountBefore"},
				{"op":"snapshot_text","name":"91 次 -- FINAL"},
				{"op":"expect_text_changed","from":"91 次 -- FINAL"}
			]}
		]
	}`
	req := llm.Req{Kind: llm.Planning, Schema: SpecSchema()}
	client := llm.NewFake(llm.FakeReply{Kind: llm.Planning, Text: raw})
	spec, err := llm.StructuredWithRepair(context.Background(), client, req, RepairSnapshotNames, ValidateSpec, func(err error) {
		t.Fatalf("snapshot normalization triggered a planner retry: %v", err)
	})
	if err != nil {
		t.Fatal(err)
	}
	count := spec.AcceptanceChecks[0].Steps
	for i, want := range []string{"completedcount_1", "completedcount_2", "completedcountbe"} {
		if count[i]["name"] != want || count[i+3]["from"] != want {
			t.Fatalf("snapshot name/from = %q/%q, want %q", count[i]["name"], count[i+3]["from"], want)
		}
	}
	body := spec.AcceptanceChecks[1].Steps
	if body[0]["name"] != count[0]["name"] || body[1]["from"] != count[0]["name"] ||
		body[2]["name"] != "s_91_final" || body[3]["from"] != "s_91_final" {
		t.Fatalf("unexpected text snapshot names or references: %+v", body)
	}
}

func TestCoreSpecCanOmitChecksForDataApp(t *testing.T) {
	const reply = `{
		"app_name":"公告板","summary":"新增公告","features":[{"id":"F1","title":"新增公告"}],
		"data":[{"collection":"notices","fields":["title"]}],
		"testids":{"announcement":{"desc":"公告正文","dynamic":false}},
		"ui":{"layout":"单列","style":"简洁"}
	}`
	core, err := llm.Structured(context.Background(),
		llm.NewFake(llm.FakeReply{Kind: llm.Planning, Text: reply}),
		llm.Req{Kind: llm.Planning, Schema: CoreSpecSchema()}, ValidateCoreSpec, nil)
	if err != nil || len(core.AcceptanceChecks) != 0 {
		t.Fatalf("core spec %+v, err=%v", core, err)
	}
	if err := ValidateSpec(core); err == nil {
		t.Fatal("full spec validator accepted a data app without acceptance checks")
	}
	core.Data[0].Collection = "invalid collection"
	if err := ValidateCoreSpec(core); err == nil {
		t.Fatal("core spec validator accepted an invalid collection")
	}
}
