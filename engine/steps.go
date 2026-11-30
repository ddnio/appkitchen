package engine

import (
	"fmt"
	"math"
	"regexp"
)

var snapshotName = regexp.MustCompile("^[a-z][a-z0-9_]{0,15}$")
var testIDPattern = regexp.MustCompile("^[a-z][a-z0-9-]{1,40}$")
var acceptanceID = regexp.MustCompile("^A[1-6]$")

const (
	MaxSpecTestIDs      = 30
	MaxEditTestIDs      = 6
	MaxAcceptanceChecks = 6
	MaxAcceptanceSteps  = 12
)

func ValidateTestIDs(ids map[string]TestID, maxIDs int) error {
	if len(ids) > maxIDs {
		return fmt.Errorf("testids 最多 %d 个", maxIDs)
	}
	for id, entry := range ids {
		if !testIDPattern.MatchString(id) || entry.Desc == "" {
			return fmt.Errorf("testid %q 格式不合法或缺少 desc", id)
		}
	}
	return nil
}

// ValidateCheckSemantics is shared by planner and eval schema validation.
func ValidateCheckSemantics(checks []Check) error {
	ids := make(map[string]bool)
	for _, check := range checks {
		if ids[check.ID] {
			return fmt.Errorf("重复的 check id %s", check.ID)
		}
		ids[check.ID] = true
		snapshots := make(map[string]bool)
		for i, step := range check.Steps {
			switch step["op"] {
			case "snapshot_count", "snapshot_text":
				name, _ := step["name"].(string)
				snapshots[name] = true
			case "expect_count_delta", "expect_text_changed":
				name, _ := step["from"].(string)
				if !snapshots[name] {
					return fmt.Errorf("%s 第 %d 步的 from %q 未提前 snapshot", check.ID, i+1, name)
				}
			}
		}
	}
	return nil
}

type stepShape struct {
	required, optional []string
}

var stepShapes = map[string]stepShape{
	"fill":                    {[]string{"target", "value"}, nil},
	"select":                  {[]string{"target", "value"}, nil},
	"check":                   {[]string{"target"}, nil},
	"click":                   {[]string{"target"}, nil},
	"press_enter":             {[]string{"target"}, nil},
	"wait":                    {[]string{"ms"}, nil},
	"reload":                  {},
	"snapshot_count":          {[]string{"name", "target"}, nil},
	"snapshot_text":           {[]string{"name"}, []string{"target"}},
	"expect_exists":           {[]string{"target"}, nil},
	"expect_not_exists":       {[]string{"target"}, nil},
	"expect_text":             {[]string{"value", "target"}, nil},
	"expect_no_text":          {[]string{"value", "target"}, nil},
	"expect_count":            {[]string{"target", "eq"}, nil},
	"expect_count_delta":      {[]string{"target", "from", "delta"}, nil},
	"expect_text_changed":     {[]string{"from"}, []string{"target"}},
	"expect_visible_text_min": {[]string{"chars"}, nil},
	"expect_no_error":         {},
}

func ValidateAcceptance(checks []Check, ids map[string]TestID) error {
	if len(checks) < 1 || len(checks) > MaxAcceptanceChecks {
		return fmt.Errorf("acceptance_checks 要求 1 到 %d 条检查", MaxAcceptanceChecks)
	}
	for _, check := range checks {
		if !acceptanceID.MatchString(check.ID) || len(check.Steps) < 1 || len(check.Steps) > MaxAcceptanceSteps ||
			len([]rune(check.Desc)) < 1 || len([]rune(check.Desc)) > 80 {
			return fmt.Errorf("检查 %q 必须有 A1–A6 ID、1 到 80 字描述、1 到 %d 步", check.ID, MaxAcceptanceSteps)
		}
		for i, step := range check.Steps {
			if err := validatePlannerStep(step, ids); err != nil {
				return fmt.Errorf("%s 第 %d 步: %w", check.ID, i+1, err)
			}
		}
	}
	return ValidateCheckSemantics(checks)
}

func validatePlannerStep(step Step, ids map[string]TestID) error {
	op, _ := step["op"].(string)
	shape, ok := stepShapes[op]
	if !ok {
		return fmt.Errorf("未知 op %q", op)
	}
	fields := map[string]bool{"op": true}
	for _, key := range shape.required {
		if _, ok := step[key]; !ok {
			return fmt.Errorf("缺少 %s", key)
		}
		fields[key] = true
	}
	for _, key := range shape.optional {
		fields[key] = true
	}
	for key, value := range step {
		if !fields[key] {
			return fmt.Errorf("%s 不允许字段 %s", op, key)
		}
		valid := true
		switch key {
		case "target":
			valid = validPlannerTarget(value, ids)
		case "name", "from":
			name, _ := value.(string)
			valid = snapshotName.MatchString(name)
		case "value":
			valid = validStepValue(value, op)
		case "ms":
			valid = integerRange(value, 50, 2000)
		case "chars":
			valid = integerRange(value, 1, 500)
		case "eq":
			valid = integerRange(value, 0, math.MaxInt32)
		case "delta":
			valid = integerRange(value, math.MinInt32, math.MaxInt32)
		}
		if !valid {
			return fmt.Errorf("%s 格式不合法", key)
		}
	}
	return nil
}

func validPlannerTarget(value any, ids map[string]TestID) bool {
	target, ok := value.(map[string]any)
	if !ok || len(target) < 1 || len(target) > 2 {
		return false
	}
	id, _ := target["testid"].(string)
	if _, declared := ids[id]; !declared {
		return false
	}
	if len(target) == 1 {
		return true
	}
	return integerRange(target["nth"], 0, 20)
}

func validStepValue(value any, op string) bool {
	if text, ok := value.(string); ok {
		return text != "" || op == "fill"
	}
	list, ok := value.([]any)
	if !ok || len(list) == 0 || op != "expect_text" {
		return false
	}
	for _, item := range list {
		text, ok := item.(string)
		if !ok || text == "" {
			return false
		}
	}
	return true
}

func integerRange(value any, low, high float64) bool {
	if n, ok := value.(int); ok {
		value = float64(n)
	}
	number, ok := value.(float64)
	return ok && math.Trunc(number) == number && number >= low && number <= high
}
