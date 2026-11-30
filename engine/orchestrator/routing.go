package orchestrator

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/design"
	"appkitchen/engine/llm"
	"appkitchen/engine/verifier/brief"
)

func (r *run) route(state ProjectState) (engine.Route, string, error) {
	message := r.in.Message
	direct := func(route, reason, instruction string) engine.Route {
		return engine.Route{Route: route, Reason: reason, Instruction: instruction}
	}
	if r.in.Source == "plan_approve" {
		pp := state.PendingPlan
		if r.in.PlanRunID != "" && !pp.MatchesRun(r.in.PlanRunID) {
			return engine.Route{}, message, runError("plan_stale", engine.ErrPlanStale)
		}
		if pp == nil {
			return engine.Route{}, message, errors.New("当前没有待确认的计划")
		}
		return r.approvePlan(*pp)
	}
	if pc := state.PendingClarify; pc != nil && (r.in.Source == "chat" || r.in.Source == "clarify_answer") {
		supplement := message
		if r.in.Source == "clarify_answer" {
			parts := make([]string, 0, len(pc.Questions))
			for _, question := range pc.Questions {
				n, ok := r.in.ClarifyAnswers[question.ID]
				if !ok {
					n = pc.Defaults[question.ID]
				}
				if n < 0 || n >= len(question.Options) {
					return engine.Route{}, message, fmt.Errorf("问题 %s 的选项下标无效", question.ID)
				}
				parts = append(parts, question.Text+"="+question.Options[n])
			}
			supplement = strings.Join(parts, "；")
		}
		message = "原始需求：" + pc.OriginalMessage + "\n补充：" + supplement
		if err := r.deps.Store.SetPendingClarify(r.in.ProjectID, nil); err != nil {
			return engine.Route{}, message, err
		}
		return direct("new_app", "已收到澄清补充", message), message, nil
	}
	if pp := state.PendingPlan; pp != nil && r.in.Source == "chat" && state.Current == nil {
		message = "原始需求：" + pp.OriginalMessage + "\n修改意见：" + message
		return direct("new_app", "已收到计划修改意见", message), message, nil
	}
	switch r.in.Source {
	case "chip":
		if r.in.Chip == nil || state.Current == nil {
			return engine.Route{}, message, errors.New("建议按钮需要建议和现有版本")
		}
		route := direct(r.in.Chip.Route, "采用建议", r.in.Chip.Instruction)
		route.NewTestIDs = r.in.Chip.NewTestIDs
		if err := agents.ValidateSuggestion(*r.in.Chip); err != nil {
			return route, message, err
		}
		if message == "" {
			message = r.in.Chip.Instruction
		}
		return route, message, nil
	case "fix":
		if r.in.FixError == nil || state.Current == nil {
			return engine.Route{}, message, errors.New("修复需要报错和现有版本")
		}
		if message == "" {
			message = "修复预览报错：" + r.in.FixError.Msg
		}
		return direct("small_edit", "采用预览报错", message), message, nil
	case "clarify_answer":
		return engine.Route{}, message, errors.New("当前没有待答的澄清问题")
	case "chat":
	default:
		return engine.Route{}, message, fmt.Errorf("未知 source %q", r.in.Source)
	}
	recent := make([]TurnSummary, 0, len(state.RecentTurns))
	for _, turn := range state.RecentTurns {
		recent = append(recent, TurnSummary{agents.Limit(turn.UserMessage, 200), turn.Route, agents.Limit(turn.Summary, 160)})
	}
	features := make([]string, 0, len(state.Spec.Features))
	for _, f := range state.Spec.Features {
		features = append(features, f.Title)
	}
	var prev any
	if v := state.Current; v != nil {
		first := ""
		if issue := brief.First(v.Report); issue != nil {
			first = issue.Message
		}
		prev = fields{"flagged": v.Flagged, "unverified": v.Unverified,
			"checks_passed/total": fmt.Sprintf("%d/%d", v.Report.PassedChecks(), len(v.Spec.AcceptanceChecks)), "first_error_msg": first}
	}
	route, err := structured(r, "leader", r.deps.Prompts.Leader, llm.Routing, "route", agents.RouteSchema,
		fields{"user_message": message, "has_version": state.Current != nil, "previous_validation": prev,
			"app_name": state.Spec.AppName, "feature_titles": features, "recent_turns": recent, "clarify_used": state.ClarifyUsed}, agents.ValidateRoute, nil)
	if r.ctx.Err() != nil {
		return route, message, r.ctx.Err()
	}
	if err != nil {
		route = agents.FallbackRoute(state.Current != nil, message)
	}
	if state.Current == nil && route.Route != "new_app" && route.Route != "clarify" ||
		route.Route == "clarify" && (state.ClarifyUsed || state.Current != nil) {
		route = direct("new_app", "受项目路由规则约束", message)
	}
	return route, message, nil
}

type TurnSummary struct {
	Message string `json:"user_message"`
	Route   string `json:"route"`
	Summary string `json:"summary"`
}

func (r *run) clarify(route engine.Route) error {
	return r.stage("clarifying", "leader", 0, func() (bool, error) {
		questions := route.Clarify.Questions
		r.custom("leader", "clarify_card", fields{"questions": questions, "expires_in_ms": 15000})
		pc := &engine.PendingClarify{RunID: r.result.RunID, OriginalMessage: r.in.Message, Questions: questions,
			Defaults: make(map[string]int, len(questions)), CreatedAt: time.Now().UTC()}
		for _, q := range questions {
			pc.Defaults[q.ID] = q.Default
		}
		if err := r.deps.Store.SetPendingClarify(r.in.ProjectID, pc); err != nil {
			return false, err
		}
		if err := r.deps.Store.MarkClarifyUsed(r.in.ProjectID); err != nil {
			return false, err
		}
		if err := r.turn(route.Route, r.in.Message, route.UserFacing); err != nil {
			return false, err
		}
		r.result.Status = "waiting_user"
		return true, nil
	})
}

func (r *run) setPendingPlan(pp *engine.PendingPlan) error {
	plans, ok := r.deps.Store.(engine.PendingPlanStore)
	if !ok {
		if pp == nil {
			return nil
		}
		return errors.New("存储不支持计划确认")
	}
	return plans.SetPendingPlan(r.in.ProjectID, pp)
}

// proposePlan ends a gated new_app turn after stage 1 planning, waiting for plan_approve.
func (r *run) proposePlan(route engine.Route, message string, spec engine.Spec) error {
	return r.stage("plan_review", "planner", 0, func() (bool, error) {
		// Stage 2 generates acceptance checks from the approved spec.
		spec.AcceptanceChecks = []engine.Check{}
		pp := &engine.PendingPlan{RunID: r.result.RunID, OriginalMessage: message, Route: route, Spec: spec,
			PlainChecks: plainChecks(spec), CreatedAt: time.Now().UTC()}
		if err := r.setPendingPlan(pp); err != nil {
			return false, err
		}
		card := fields{"app_name": spec.AppName, "summary": spec.Summary, "features": spec.Features, "data": spec.Data,
			"theme": spec.Theme, "archetype": spec.UI.Archetype, "plain_checks": pp.PlainChecks}
		if spec.Theme != nil {
			if primary, background := design.PresetSwatch(spec.Theme.Preset); primary != "" {
				card["swatch"] = fields{"primary": primary, "background": background}
			}
		}
		r.custom("planner", "plan_proposed", card)
		if err := r.turn(route.Route, message, "已生成计划「"+spec.AppName+"」，等待确认"); err != nil {
			return false, err
		}
		r.result.Status = "waiting_user"
		return true, nil
	})
}

// approvePlan resumes a pending plan with the user's direct edits and no replanning.
func (r *run) approvePlan(pp engine.PendingPlan) (engine.Route, string, error) {
	route, message := pp.Route, pp.OriginalMessage
	spec := pp.Spec
	if r.in.ConceptID != "" {
		switch r.in.ConceptID {
		case "c1", "c2", "c3":
		default:
			return engine.Route{}, message, errors.New("无效的风格方案")
		}
		if len(pp.Concepts) > 0 {
			var matched *engine.PlanConcept
			for i := range pp.Concepts {
				if pp.Concepts[i].ID == r.in.ConceptID {
					matched = &pp.Concepts[i]
					break
				}
			}
			if matched == nil {
				return engine.Route{}, message, errors.New("无效的风格方案")
			}
			if matched.Theme != nil {
				if err := design.ValidateTheme(matched.Theme); err != nil {
					return engine.Route{}, message, err
				}
				theme := *matched.Theme
				if theme.Preset == "" && spec.Theme != nil {
					theme.Preset = spec.Theme.Preset
				}
				if theme.Preset == "" {
					theme.Preset = design.Resolve(theme).Preset
				}
				spec.Theme = &theme
			}
			if style := strings.TrimSpace(matched.StyleDirection); style != "" {
				spec.UI.Style = style
			}
		}
	}
	overrides := engine.ThemeSpec{
		Preset:  r.in.ThemePreset,
		Radius:  r.in.ThemeRadius,
		Font:    r.in.ThemeFont,
		Density: r.in.ThemeDensity,
	}
	if err := applyPlanEdits(&spec, r.in.EditedFeatures, overrides); err != nil {
		return engine.Route{}, message, err
	}
	if extra := strings.TrimSpace(r.in.Message); extra != "" {
		message += "\n补充：" + extra
		route.Instruction += "\n用户补充：" + extra
	}
	route.Reason, route.UserFacing = "用户已确认计划", "计划已确认，开始编写代码。"
	r.approved = &spec
	return route, message, nil
}

func applyPlanEdits(spec *engine.Spec, edits []engine.Feature, overrides engine.ThemeSpec) error {
	if len(edits) > 0 {
		spec.Features = append([]engine.Feature{}, spec.Features...)
	}
	for _, edit := range edits {
		index := -1
		for i, f := range spec.Features {
			if f.ID == edit.ID {
				index = i
				break
			}
		}
		if index < 0 {
			return fmt.Errorf("计划中没有功能 %s", edit.ID)
		}
		if title := strings.TrimSpace(edit.Title); title != "" {
			spec.Features[index].Title = title
		}
		if desc := strings.TrimSpace(edit.Desc); desc != "" {
			spec.Features[index].Desc = desc
		}
	}
	if overrides.Preset != "" || overrides.Radius != "" || overrides.Font != "" || overrides.Density != "" {
		if err := design.ValidateTheme(&overrides); err != nil {
			return err
		}
		theme := engine.ThemeSpec{}
		if spec.Theme != nil {
			theme = *spec.Theme
		}
		if overrides.Preset != "" {
			// The chosen preset's own primary colour replaces any planned accent.
			theme.Preset, theme.Accent = overrides.Preset, ""
		}
		if overrides.Radius != "" {
			theme.Radius = overrides.Radius
		}
		if overrides.Font != "" {
			theme.Font = overrides.Font
		}
		if overrides.Density != "" {
			theme.Density = overrides.Density
		}
		if theme.Preset == "" {
			theme.Preset = design.Resolve(theme).Preset
		}
		spec.Theme = &theme
	}
	return agents.ValidateCoreSpec(*spec)
}

// plainChecks derives 3–6 plain-language browser checks shown on the plan card.
func plainChecks(spec engine.Spec) []string {
	const prefix = "在浏览器验证："
	checks := []string{prefix + "首屏正常加载且没有报错"}
	for _, f := range spec.Features {
		if len(checks) == 4 {
			break
		}
		checks = append(checks, prefix+"可以完成「"+agents.Limit(f.Title, 24)+"」")
	}
	if len(spec.Data) > 0 {
		checks = append(checks, prefix+"新增记录并刷新页面后数据保留")
	}
	if len(checks) < 3 {
		checks = append(checks, prefix+"主要按钮点击后页面有响应")
	}
	return append(checks, prefix+"手机宽度（375px）下页面不出现横向滚动")
}

func (r *run) turn(route, message, summary string) error {
	return r.deps.Store.SaveTurn(r.in.ProjectID, engine.Turn{
		RunID: r.result.RunID, UserMessage: message, Route: route, Summary: summary,
	})
}
