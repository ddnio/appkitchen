package antigame

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"appkitchen/engine"
)

// CheckRepairDiff looks for loss of declared behavior or copy that could
// make an existing failed check pass without fixing its underlying behavior.
func CheckRepairDiff(prevFiles, nextFiles map[string]string, spec engine.Spec, prevReport engine.Report) (bool, string) {
	if maps.Equal(prevFiles, nextFiles) {
		return false, ""
	}
	before, after := inspect(prevFiles), inspect(nextFiles)
	ids := make([]string, 0, len(spec.TestIDs))
	for id := range spec.TestIDs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		dynamic := spec.TestIDs[id].Dynamic
		if before.hasTestID(id, dynamic) && !after.hasTestID(id, dynamic) {
			return true, fmt.Sprintf("修复删除了规格声明的 data-testid %q", id)
		}
		if before.literals[id] > 0 && after.literals[id] == 0 && !after.hasTestID(id, dynamic) {
			return true, fmt.Sprintf("修复删除了规格声明的 testid %q", id)
		}
	}
	for _, feature := range spec.Features {
		title := normalize(feature.Title)
		if title != "" && before.countText(title) > 0 && after.countText(title) == 0 {
			return true, fmt.Sprintf("修复删除了规格声明的功能文案 %q", feature.Title)
		}
	}
	checks := make(map[string][]engine.Step, len(spec.AcceptanceChecks))
	for _, check := range spec.AcceptanceChecks {
		checks[check.ID] = check.Steps
	}
	for _, result := range prevReport.Checks {
		steps := checks[result.ID]
		if result.Pass || result.FailedStep < 0 || result.FailedStep >= len(steps) {
			continue
		}
		step := steps[result.FailedStep]
		op, _ := step["op"].(string)
		if op != "expect_text" && op != "expect_no_text" {
			continue
		}
		for _, value := range textValues(step["value"]) {
			match := normalize(value)
			if match == "" {
				continue
			}
			if before.countText(match) > after.countText(match) {
				return true, fmt.Sprintf("修复删除了 %s 断言中的页面文字 %q", result.ID, value)
			}
			// A toast may interpolate text supplied by the check at runtime.
			stillVisible := strings.Contains(normalize(result.Excerpt), match) || strings.Contains(normalize(result.Reason), match)
			if op == "expect_no_text" && stillVisible && before.noticeFields > after.noticeFields {
				return true, fmt.Sprintf("修复删除了 %s 失败时仍可见的提示动态文案（包含 %q）", result.ID, value)
			}
		}
	}
	return false, ""
}

func textValues(value any) []string {
	switch value := value.(type) {
	case string:
		return []string{value}
	case []string:
		return value
	case []any:
		var values []string
		for _, item := range value {
			if text, ok := item.(string); ok {
				values = append(values, text)
			}
		}
		return values
	}
	return nil
}

func normalize(text string) string {
	return strings.ToLower(strings.Join(strings.Fields(text), " "))
}
