package main

import (
	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/llm"
)

func fakeScript(c evalCase) llm.Client {
	check := engine.Check{ID: "A1", Desc: "添加后刷新仍显示待办", Steps: []engine.Step{
		{"op": "fill", "target": map[string]any{"testid": "todo-input"}, "value": "测试待办"},
		{"op": "click", "target": map[string]any{"testid": "todo-submit"}},
		{"op": "reload"},
		{"op": "expect_exists", "target": map[string]any{"testid": "todo-item"}},
	}}
	spec := engine.Spec{AppName: "待办清单", Summary: "新增、勾选及删除待办",
		Features: []engine.Feature{{ID: "F1", Title: "管理待办", Desc: "新建、切换和删除待办"}},
		Data:     []engine.Collection{{Collection: "todos", Fields: []string{"text", "done"}}},
		TestIDs: map[string]engine.TestID{
			"todo-input": {Desc: "待办输入"}, "todo-submit": {Desc: "提交待办"},
			"todo-count": {Desc: "待办数量"}, "todo-list": {Desc: "待办列表"},
			"todo-item": {Desc: "待办条目", Dynamic: true}, "todo-toggle": {Desc: "勾选待办", Dynamic: true},
			"todo-delete": {Desc: "删除待办", Dynamic: true},
		},
		UI: engine.UI{Layout: "单列", Style: "卡片"}, AcceptanceChecks: []engine.Check{check}, Changelog: []engine.Change{},
	}
	summary := agents.Summary{Summary: "已提交待办清单。", Suggestions: []engine.Suggestion{
		{Label: "加截止日", Route: "big_edit", Instruction: "给每条待办添加截止日期字段"},
		{Label: "改主题", Route: "small_edit", Instruction: "启用深色主题"},
		{Label: "改标题", Route: "small_edit", Instruction: "调整页面标题"},
	}}
	return llm.NewFake(
		llm.FakeReply{Kind: llm.Routing, Text: agents.Context(engine.Route{
			Route: "new_app", Reason: "需要新应用", Instruction: c.Turns[0].Message, UserFacing: "我来创建待办清单。",
		})},
		llm.FakeReply{Kind: llm.Planning, Text: agents.Context(spec)},
		llm.FakeReply{Kind: llm.Coding, Text: `<atoms-file name="index.html">` + "\n" + agents.EngineerExample() + "</atoms-file><atoms-summary>完成清单</atoms-summary>"},
		llm.FakeReply{Kind: llm.Summarizing, Text: agents.Context(summary)},
		llm.FakeReply{Kind: llm.Routing, Text: agents.Context(engine.Route{
			Route: "small_edit", Reason: "改文案", Instruction: c.Turns[1].Message, UserFacing: "我来更新标题。",
		})},
		llm.FakeReply{Kind: llm.Coding, Text: `<atoms-edit><atoms-search><h1 class="title">待办清单</h1></atoms-search><atoms-replace><h1 class="title">今日待办清单</h1></atoms-replace></atoms-edit><atoms-summary>更新了标题</atoms-summary>`},
		llm.FakeReply{Kind: llm.Summarizing, Text: agents.Context(summary)},
	)
}

func reactSmokeCase() evalCase {
	click := func(text string) engine.Step {
		return engine.Step{"op": "click", "target": map[string]any{"role": "button", "text": text}}
	}
	add := []engine.Step{
		click("新建客户"),
		{"op": "fill", "target": map[string]any{"role": "textbox", "label": "姓名"}, "value": "冒烟客户"},
		click("保存"),
		{"op": "reload"},
		{"op": "expect_text", "target": map[string]any{"role": "any", "text": "冒烟客户"}, "value": "冒烟客户"},
	}
	return evalCase{ID: "smoke-react", Title: "客户跟进", Turns: []evalTurn{
		{Message: "新建客户跟进应用", ExpectRoute: []string{"new_app"}, Golden: []engine.Check{{ID: "G1", Steps: add}}},
		{Message: "把页面标题改成客户跟进工作台", ExpectRoute: []string{"small_edit"}, Golden: []engine.Check{
			{ID: "G2", Steps: []engine.Step{{"op": "expect_text", "value": "客户跟进工作台"}}},
		}},
	}}
}

func fakeReactScript(c evalCase) llm.Client {
	step := func(op, id string) engine.Step { return engine.Step{"op": op, "target": map[string]any{"testid": id}} }
	fill := step("fill", "customer-name-input")
	fill["value"] = "冒烟客户"
	spec := engine.Spec{AppName: "客户跟进", Summary: "新增客户并持久化",
		Features: []engine.Feature{{ID: "F1", Title: "新增客户", Desc: "新增和查看客户"}},
		Data:     []engine.Collection{{Collection: "customers", Fields: []string{"name", "stage"}}},
		UI:       engine.UI{Layout: "卡片和表格", Style: "简洁"},
		TestIDs: map[string]engine.TestID{
			"app-title": {Desc: "应用标题"}, "customer-new": {Desc: "新增客户按钮"},
			"customer-name-input": {Desc: "客户姓名", Dynamic: true}, "customer-submit": {Desc: "保存按钮", Dynamic: true},
			"customer-item": {Desc: "客户行", Dynamic: true},
		},
		AcceptanceChecks: []engine.Check{{ID: "A1", Desc: "新增后刷新仍有客户", Steps: []engine.Step{
			step("click", "customer-new"), fill, step("click", "customer-submit"), {"op": "reload"}, step("expect_exists", "customer-item"),
		}}},
		Changelog: []engine.Change{},
	}
	summary := agents.Summary{Summary: "已提交客户跟进应用。", Suggestions: []engine.Suggestion{
		{Label: "加跟进时间", Route: "big_edit", Instruction: "为客户记录新增跟进时间"},
		{Label: "改主题", Route: "small_edit", Instruction: "启用深色主题"},
		{Label: "改标题", Route: "small_edit", Instruction: "调整页面标题"},
	}}
	reply := func(kind llm.Kind, v any) llm.FakeReply { return llm.FakeReply{Kind: kind, Text: agents.Context(v)} }
	return llm.NewFake(
		reply(llm.Routing, engine.Route{Route: "new_app", Reason: "需要新应用", Instruction: c.Turns[0].Message, UserFacing: "我来创建客户跟进应用。"}),
		reply(llm.Planning, spec),
		llm.FakeReply{Kind: llm.Coding, Text: agents.ReactExample()},
		reply(llm.Summarizing, summary),
		reply(llm.Routing, engine.Route{Route: "small_edit", Reason: "改文案", Instruction: c.Turns[1].Message, UserFacing: "我来更新标题。"}),
		llm.FakeReply{Kind: llm.Coding, Text: `<atoms-edit path="src/App.tsx"><atoms-search>data-testid="app-title">客户跟进</h1></atoms-search><atoms-replace>data-testid="app-title">客户跟进工作台</h1></atoms-replace></atoms-edit><atoms-summary>更新标题</atoms-summary>`},
		reply(llm.Summarizing, summary),
	)
}
