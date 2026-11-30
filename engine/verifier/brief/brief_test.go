package brief

import (
	"reflect"
	"strings"
	"testing"

	"appkitchen/engine"
)

func TestTopPrioritizesAndFormatsDistinctProblems(t *testing.T) {
	syntax := engine.Issue{Rule: "S2", Line: 2, Message: "syntax failure"}
	banned := engine.Issue{Rule: "S3", Line: 3, Message: "blocked API"}
	report := engine.Report{Issues: []engine.Issue{banned, syntax, syntax}, Checks: []engine.CheckReport{
		{ID: "A1", Pass: true},
		{ID: "A2", Reason: "total missing"},
		{ID: "A3", Reason: "history absent"},
	}}
	want := []Problem{
		{Category: "S2", Message: "syntax failure", Line: 2},
		{Category: "S3", Message: "blocked API", Line: 3},
		{Category: "acceptance", Message: "A2 total missing"},
	}
	got := Top(report, 3)
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(Top(report, 9), want) || !reflect.DeepEqual(First(report), &want[0]) {
		t.Fatalf("problems=%+v first=%+v", got, First(report))
	}
	repair := BuildAll(got, "heading\nsecond line\nthird line")
	for _, text := range []string{"S2 @L2：syntax failure", "second line", "S3 @L3：blocked API", "third line", "A2 total missing"} {
		if !strings.Contains(repair, text) {
			t.Errorf("missing %q from %q", text, repair)
		}
	}
	if strings.Contains(repair, "A3") || strings.Count(repair, "syntax failure") != 1 {
		t.Fatalf("unexpected problems: %q", repair)
	}
}

func TestTopKeepsDistinctChecksAndCollapsesSharedRuntimeErrors(t *testing.T) {
	cause := &engine.ProbeError{Line: 10, Msg: "missing handler"}
	report := engine.Report{Load: engine.LoadReport{FirstError: cause}, Checks: []engine.CheckReport{
		{ID: "A1", Reason: "missing handler", Error: cause},
		{ID: "A2", Reason: "missing button"},
		{ID: "A2", Reason: "duplicate of A2"},
		{ID: "A3", Reason: "missing button"},
	}}
	want := []Problem{
		{Category: "runtime", Message: "missing handler", Line: 10},
		{Category: "acceptance", Message: "A2 missing button"},
		{Category: "acceptance", Message: "A3 missing button"},
	}
	if got := Top(report, 3); !reflect.DeepEqual(got, want) {
		t.Fatalf("problems %+v, want %+v", got, want)
	}
	if First(engine.Report{}) != nil || len(Top(report, 0)) != 0 {
		t.Fatal("empty report or zero limit yielded a problem")
	}
}

func TestReactBriefUsesOnlyTheProblemFile(t *testing.T) {
	path := "src/components/OverviewChart.tsx"
	report := engine.Report{
		Issues: []engine.Issue{{Rule: "S2", File: path, Line: 12, Message: "Expected closing tag"}},
		Load:   engine.LoadReport{FirstError: &engine.ProbeError{File: "src/App.tsx", Line: 12, Msg: "Too many re-renders"}},
	}
	files := map[string]string{
		path:          strings.Repeat("chart\n", 11) + "here in Chart",
		"src/App.tsx": strings.Repeat("app\n", 11) + "here in App",
	}
	problems := Top(report, 3)
	if len(problems) != 2 || problems[0].File != path || problems[1].File != "src/App.tsx" {
		t.Fatalf("%+v", problems)
	}
	got := BuildFiles(problems[0], files)
	if !strings.Contains(got, "@src/components/OverviewChart.tsx:12") || !strings.Contains(got, "12| here in Chart") || strings.Contains(got, "here in App") {
		t.Fatal(got)
	}
	if got := BuildFiles(problems[1], files); !strings.Contains(got, "依赖改为稳定值") {
		t.Fatal(got)
	}
	other := problems[0]
	other.File = "src/App.tsx"
	if Same(&problems[0], &other) {
		t.Fatal("same diagnostic in a different file was collapsed")
	}
}

func TestDeadButtonExcludedFromRepairBrief(t *testing.T) {
	report := engine.Report{Issues: []engine.Issue{{Rule: "S6", File: "src/App.tsx", Line: 2}}}
	if problem := First(report); problem != nil {
		t.Fatalf("dead-button hint triggered repair: %+v", problem)
	}
}

func TestRepairBriefPrioritizesAcceptanceAndCapsLayoutFindings(t *testing.T) {
	report := engine.Report{
		Checks: []engine.CheckReport{{ID: "A3", FailedStep: 2, Reason: "仍包含文字"}},
		Lint: []engine.LintIssue{
			{Rule: "L6", Severity: "warn", Message: "目标过小"},
			{Rule: "L3", Severity: "error", Viewport: "d1280", Selector: "#cta", Message: "文字不可见"},
			{Rule: "L1", Severity: "error", Viewport: "m375", Selector: "#panel", Message: "横向溢出"},
		},
	}
	problems := Top(report, 3)
	if len(problems) != 2 || problems[0].Category != "acceptance" || problems[1].Category != "layout" ||
		!strings.Contains(problems[1].Message, "L3 d1280 #cta") {
		t.Fatalf("unexpected repair priorities: %+v", problems)
	}
}

func TestReactBriefImportHintAllowsBrowserNPM(t *testing.T) {
	got := BuildFiles(Problem{
		Category: "S3",
		File:     "src/App.tsx",
		Line:     1,
		Message:  "禁用依赖 fs（浏览器不支持 Node.js 内置模块）",
	}, map[string]string{"src/App.tsx": `import fs from "fs";`})
	if !strings.Contains(got, "浏览器可用的 npm 包") || strings.Contains(got, "只能从 react、@/components/ui、@/lib/db、lucide-react、recharts") {
		t.Fatalf("unexpected S3 import hint: %s", got)
	}
}
