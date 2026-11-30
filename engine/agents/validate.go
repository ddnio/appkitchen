package agents

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"appkitchen/engine"
	"appkitchen/engine/design"
)

type Summary struct {
	Summary     string              `json:"summary"`
	Suggestions []engine.Suggestion `json:"suggestions"`
}

var questionID = regexp.MustCompile("^q[1-3]$")
var snapshotSeparators = regexp.MustCompile("[^a-z0-9]+")

// RepairSnapshotNames keeps planner snapshot definitions and references in sync.
func RepairSnapshotNames(decoded any) {
	const maxLength = 16
	type field struct {
		step map[string]any
		key  string
	}
	var fields []field
	names := make(map[string]string)
	used := make(map[string]bool)
	spec, _ := decoded.(map[string]any)
	checks, _ := spec["acceptance_checks"].([]any)
	for _, item := range checks {
		check, _ := item.(map[string]any)
		steps, _ := check["steps"].([]any)
		for _, item := range steps {
			step, _ := item.(map[string]any)
			for _, key := range []string{"name", "from"} {
				raw, ok := step[key].(string)
				if !ok {
					continue
				}
				fields = append(fields, field{step, key})
				// Reserve canonical names before allocating replacements.
				if len(raw) <= maxLength && len(raw) > 0 && raw[0] >= 'a' && raw[0] <= 'z' &&
					snapshotSeparators.ReplaceAllString(raw, "_") == raw {
					names[raw] = raw
					used[raw] = true
				}
			}
		}
	}
	for _, field := range fields {
		raw := field.step[field.key].(string)
		name, ok := names[raw]
		if !ok {
			base := strings.TrimLeft(snapshotSeparators.ReplaceAllString(strings.ToLower(raw), "_"), "_")
			if base == "" {
				base = "snapshot"
			}
			if base[0] < 'a' || base[0] > 'z' {
				base = "s_" + base
			}
			name = base[:min(len(base), maxLength)]
			for n := 1; used[name]; n++ {
				suffix := "_" + strconv.Itoa(n)
				name = strings.TrimRight(base[:min(len(base), maxLength-len(suffix))], "_") + suffix
			}
			names[raw] = name
			used[name] = true
		}
		field.step[field.key] = name
	}
}

func inRange(s string, max int) bool {
	n := len([]rune(strings.TrimSpace(s)))
	return n > 0 && n <= max
}

func ValidateRoute(r engine.Route) error {
	if strings.TrimSpace(r.Reason) == "" || strings.TrimSpace(r.UserFacing) == "" {
		return fmt.Errorf("reason 和 user_facing 必填")
	}
	switch r.Route {
	case "new_app", "small_edit", "big_edit":
		if strings.TrimSpace(r.Instruction) == "" {
			return fmt.Errorf("%s 需要 instruction", r.Route)
		}
	case "question":
		if strings.TrimSpace(r.Answer) == "" {
			return fmt.Errorf("question 需要 answer")
		}
	case "clarify":
		if r.Clarify == nil || len(r.Clarify.Questions) < 1 || len(r.Clarify.Questions) > 3 {
			return fmt.Errorf("clarify 需要 1 到 3 个问题")
		}
		used := map[string]bool{}
		for _, q := range r.Clarify.Questions {
			if !questionID.MatchString(q.ID) || used[q.ID] || strings.TrimSpace(q.Text) == "" ||
				len(q.Options) < 2 || len(q.Options) > 4 || q.Default < 0 || q.Default >= len(q.Options) {
				return fmt.Errorf("澄清问题 %q 不符合 ID、下标或选项约束", q.ID)
			}
			used[q.ID] = true
			for _, opt := range q.Options {
				if strings.TrimSpace(opt) == "" {
					return fmt.Errorf("澄清选项不能为空")
				}
			}
		}
	default:
		return fmt.Errorf("未知 route %q", r.Route)
	}
	if r.Clarify != nil && r.Route != "clarify" {
		return fmt.Errorf("仅 clarify 允许 clarify 字段")
	}
	if r.Answer != "" && r.Route != "question" {
		return fmt.Errorf("仅 question 允许 answer 字段")
	}
	if len(r.NewTestIDs) > 0 && r.Route != "small_edit" {
		return fmt.Errorf("仅 small_edit 可以声明 new_testids")
	}
	return engine.ValidateTestIDs(r.NewTestIDs, engine.MaxEditTestIDs)
}

func ValidateCoreSpec(spec engine.Spec) error {
	if strings.TrimSpace(spec.AppName) == "" || strings.TrimSpace(spec.Summary) == "" ||
		strings.TrimSpace(spec.UI.Layout) == "" || strings.TrimSpace(spec.UI.Style) == "" {
		return fmt.Errorf("app_name、summary、ui.layout 和 ui.style 必填")
	}
	if len(spec.Features) == 0 || spec.Data == nil || spec.TestIDs == nil {
		return fmt.Errorf("需要非空 features 及 data、testids 字段")
	}
	ids := map[string]bool{}
	for _, f := range spec.Features {
		if f.ID == "" || f.Title == "" || ids[f.ID] {
			return fmt.Errorf("features ID 或标题缺失或重复: %q", f.ID)
		}
		ids[f.ID] = true
	}
	collections := map[string]bool{}
	for _, coll := range spec.Data {
		if !engine.ValidCollectionName(coll.Collection) || coll.Fields == nil || collections[coll.Collection] {
			return fmt.Errorf("数据集合 %q 格式不合法、缺少 fields 或重复", coll.Collection)
		}
		collections[coll.Collection] = true
	}
	if err := ValidateDesign(spec); err != nil {
		return err
	}
	return engine.ValidateTestIDs(spec.TestIDs, engine.MaxSpecTestIDs)
}

var iconName = regexp.MustCompile(`^[A-Z][A-Za-z0-9]{1,47}$`)

const maxTaglineRunes = 40

// ValidateDesign checks the optional theme and ui design fields. Empty values are
// valid so legacy and vanilla specs keep the kit defaults.
func ValidateDesign(spec engine.Spec) error {
	if err := design.ValidateTheme(spec.Theme); err != nil {
		return err
	}
	if spec.UI.Archetype != "" && !design.ValidArchetype(spec.UI.Archetype) {
		return fmt.Errorf("ui.archetype 只能是 %s", strings.Join(design.Archetypes(), "、"))
	}
	if spec.UI.Icon != "" && !iconName.MatchString(spec.UI.Icon) {
		return fmt.Errorf("ui.icon 必须是 lucide-react 图标组件名（PascalCase）")
	}
	if len([]rune(spec.UI.Tagline)) > maxTaglineRunes {
		return fmt.Errorf("ui.tagline 不能超过 %d 字", maxTaglineRunes)
	}
	return nil
}

func ValidateSpec(spec engine.Spec) error {
	if err := ValidateCoreSpec(spec); err != nil {
		return err
	}
	return ValidateSpecChecks(spec)
}

// ValidateSpecChecks validates acceptance checks against a previously validated core spec.
func ValidateSpecChecks(spec engine.Spec) error {
	hasReload := false
	for _, check := range spec.AcceptanceChecks {
		for _, step := range check.Steps {
			if step["op"] == "reload" {
				hasReload = true
			}
		}
	}
	if len(spec.Data) > 0 && !hasReload {
		return fmt.Errorf("有数据集合时需要包含 reload 的持久化检查")
	}
	return engine.ValidateAcceptance(spec.AcceptanceChecks, spec.TestIDs)
}

func ValidateSummary(s Summary) error {
	if !inRange(s.Summary, 300) || len(s.Suggestions) != 3 {
		return fmt.Errorf("summary 必须为 1 到 300 字且恰好有 3 条建议")
	}
	for _, item := range s.Suggestions {
		if err := ValidateSuggestion(item); err != nil {
			return err
		}
	}
	return nil
}

func ValidateSuggestion(s engine.Suggestion) error {
	if !inRange(s.Label, 12) || strings.TrimSpace(s.Instruction) == "" || (s.Route != "small_edit" && s.Route != "big_edit") {
		return fmt.Errorf("建议必须有 1 到 12 字 label、instruction 和 small_edit 或 big_edit route")
	}
	if len(s.NewTestIDs) > 0 && s.Route != "small_edit" {
		return fmt.Errorf("仅 small_edit 建议使用 new_testids")
	}
	return engine.ValidateTestIDs(s.NewTestIDs, engine.MaxEditTestIDs)
}

func FallbackRoute(hasVersion bool, message string) engine.Route {
	route := "new_app"
	if hasVersion {
		route = "big_edit"
	}
	return engine.Route{Route: route, Reason: "路由回复不可用，使用默认流程", Instruction: message, UserFacing: "我会按当前需求继续。"}
}

type schema = map[string]any

func object(required []string, properties schema) schema {
	return schema{"type": "object", "required": required, "properties": properties, "additionalProperties": false}
}
func array(items any, min, max int) schema {
	out := schema{"type": "array", "items": items}
	if min >= 0 {
		out["minItems"] = min
	}
	if max >= 0 {
		out["maxItems"] = max
	}
	return out
}

var str = schema{"type": "string"}
var nonempty = schema{"type": "string", "minLength": 1}
var integer = schema{"type": "integer"}
var routes = schema{"enum": []string{"new_app", "small_edit", "big_edit", "clarify", "question"}}
var editRoutes = schema{"enum": []string{"small_edit", "big_edit"}}
var testID = object([]string{"desc", "dynamic"}, schema{"desc": nonempty, "dynamic": schema{"type": "boolean"}})

func testIDsSchema(max int) schema {
	return schema{"type": "object", "propertyNames": schema{"pattern": "^[a-z][a-z0-9-]{1,40}$"}, "additionalProperties": testID, "maxProperties": max}
}

var suggestionSchema = object([]string{"label", "route", "instruction"}, schema{
	"label": schema{"type": "string", "minLength": 1, "maxLength": 12}, "route": editRoutes,
	"instruction": nonempty, "new_testids": testIDsSchema(engine.MaxEditTestIDs),
})

var RouteSchema = object([]string{"route", "reason", "instruction", "user_facing"}, schema{
	"route": routes, "reason": nonempty, "instruction": str, "user_facing": nonempty,
	"answer":      schema{"type": []string{"string", "null"}},
	"new_testids": testIDsSchema(engine.MaxEditTestIDs),
	"clarify": schema{"anyOf": []schema{object([]string{"questions"}, schema{"questions": array(
		object([]string{"id", "text", "options", "default"}, schema{
			"id": schema{"type": "string", "pattern": "^q[1-3]$"}, "text": nonempty, "options": array(nonempty, 2, 4), "default": integer,
		}), 1, 3)}), {"type": "null"}}},
})

var SummarySchema = object([]string{"summary", "suggestions"}, schema{
	"summary": schema{"type": "string", "minLength": 1, "maxLength": 300}, "suggestions": array(suggestionSchema, 3, 3),
})

func SpecSchema() schema {
	var source struct {
		Definitions map[string]json.RawMessage `json:"$defs"`
	}
	if err := json.Unmarshal([]byte(EvalSchema()), &source); err != nil {
		panic(err)
	}
	var step struct {
		OneOf []schema `json:"oneOf"`
	}
	if err := json.Unmarshal(source.Definitions["step"], &step); err != nil {
		panic(err)
	}
	for _, shape := range step.OneOf {
		properties := shape["properties"].(map[string]any)
		switch properties["op"].(map[string]any)["const"] {
		case "expect_text", "expect_no_text":
			shape["required"] = append(shape["required"].([]any), "target")
		}
	}
	props := schema{
		"app_name": nonempty, "summary": nonempty,
		"features": array(object([]string{"id", "title"}, schema{"id": nonempty, "title": nonempty, "desc": str}), 1, -1),
		"data":     array(object([]string{"collection", "fields"}, schema{"collection": nonempty, "fields": schema{}}), 0, -1),
		"testids":  testIDsSchema(engine.MaxSpecTestIDs),
		"ui": object([]string{"layout", "style"}, schema{"layout": nonempty, "style": nonempty,
			"archetype": schema{"enum": design.Archetypes()},
			"icon":      schema{"type": "string", "pattern": iconName.String()},
			"tagline":   schema{"type": "string", "maxLength": maxTaglineRunes},
		}),
		"theme": schema{"anyOf": []schema{object([]string{"preset"}, schema{
			"preset": schema{"enum": design.Presets()}, "accent": schema{"type": "string", "pattern": "^#[0-9a-fA-F]{6}$"},
			"radius": schema{"enum": design.Radii}, "font": schema{"enum": design.Fonts}, "density": schema{"enum": design.Densities},
		}), {"type": "null"}}},
		"acceptance_checks": array(object([]string{"id", "desc", "steps"}, schema{
			"id": schema{"pattern": "^A[1-6]$", "type": "string"}, "desc": schema{"type": "string", "minLength": 1, "maxLength": 80},
			"steps": array(step, 1, engine.MaxAcceptanceSteps),
		}), 1, engine.MaxAcceptanceChecks),
	}
	out := object([]string{"app_name", "summary", "features", "data", "testids", "ui", "acceptance_checks"}, props)
	out["$defs"] = schema{
		"target": object([]string{"testid"}, schema{"testid": nonempty, "nth": schema{"type": "integer", "minimum": 0, "maximum": 20}}),
		"text":   source.Definitions["text"], "name": source.Definitions["name"],
	}
	return out
}

// CoreSpecSchema accepts optional checks for older planners that return the full spec.
func CoreSpecSchema() schema {
	out := SpecSchema()
	out["required"] = []string{"app_name", "summary", "features", "data", "testids", "ui"}
	checks := out["properties"].(schema)["acceptance_checks"].(schema)
	checks["minItems"] = 0
	// engine.Spec marshals unset checks as null.
	out["properties"].(schema)["acceptance_checks"] = schema{"anyOf": []schema{checks, {"type": "null"}}}
	return out
}

type PlannerChecks struct {
	AcceptanceChecks []engine.Check `json:"acceptance_checks"`
}

func PlannerChecksSchema() schema {
	spec := SpecSchema()
	out := object([]string{"acceptance_checks"}, schema{"acceptance_checks": spec["properties"].(schema)["acceptance_checks"]})
	out["$defs"] = spec["$defs"]
	return out
}
