package orchestrator

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/artifact"
	"appkitchen/engine/bundle"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
)

type Store = engine.Store
type Version = engine.Version
type ProjectState = engine.ProjectState
type Report = engine.Report
type ProbeError = engine.ProbeError
type Suggestion = engine.Suggestion
type Sink = events.Sink
type Checker = engine.Checker
type PromptSet = agents.PromptSet

type RunInput struct {
	ProjectID      string
	Message        string
	Source         string
	Chip           *Suggestion
	ClarifyAnswers map[string]int
	FixError       *ProbeError
	// PlanGate pauses a new_app turn after stage 1 planning with a PendingPlan.
	PlanGate bool
	// AutoPlan lets the complexity gate decide whether a new_app plan pauses for review.
	AutoPlan bool `json:"auto_plan,omitempty"`
	// SkipPlanGate bypasses PlanGate, AutoPlan, and explicit plan requests.
	SkipPlanGate bool `json:"skip_plan_gate,omitempty"`
	// EditedFeatures and Theme* edit the pending plan on a plan_approve turn.
	// Empty titles, descriptions and theme overrides keep the planned values.
	EditedFeatures []engine.Feature
	ThemePreset    string
	ThemeRadius    string `json:"theme_radius,omitempty"`
	ThemeFont      string `json:"theme_font,omitempty"`
	ThemeDensity   string `json:"theme_density,omitempty"`
	ConceptID      string `json:"concept_id,omitempty"`
	PlanRunID      string
	Quota          *engine.RunQuotaCheck `json:"-"`
}

type RunResult struct {
	RunID    string
	Status   string
	Version  int
	Report   *Report
	Attempts int
	StageMS  map[string]int
}

type Deps struct {
	Compiler bundle.Builder // Used when Registry is omitted.
	Registry artifact.Registry
	Store    Store
	Sink     Sink
	Checker  Checker
	LLM      llm.Client
	Prompts  PromptSet
	// Seeder generates demo rows in parallel with coding. Nil uses seed.Generate;
	// NoSeed disables it.
	Seeder Seeder
}

type run struct {
	eng     artifact.Engine
	ctx     context.Context
	deps    Deps
	in      RunInput
	result  *RunResult
	emitter *events.Emitter
	serial  int
	// approved is the confirmed plan of a plan_approve turn; it replaces stage 1 planning.
	approved *engine.Spec
}

type failure struct {
	code string
	err  error
}

func (e *failure) Error() string { return e.err.Error() }
func (e *failure) Unwrap() error { return e.err }

func runError(code string, err error) error { return &failure{code, err} }

const defaultRunTimeout = 20 * time.Minute

func Run(ctx context.Context, d Deps, in RunInput) (result RunResult, err error) {
	if in.Source == "" {
		in.Source = "chat"
	}
	result.StageMS = make(map[string]int)
	if ctx.Err() != nil {
		result.Status = "stopped"
		return result, nil
	}
	if d.Store == nil || d.LLM == nil || d.Checker == nil {
		result.Status = "failed"
		return result, errors.New("Store、LLM 和 Checker 都必须配置")
	}
	var id [5]byte
	if _, err = rand.Read(id[:]); err != nil {
		result.Status = "failed"
		return result, err
	}
	result.RunID = "run_" + hex.EncodeToString(id[:])
	d.Prompts = d.Prompts.WithDefaults()
	runCtx := ctx
	var cancelRun context.CancelFunc
	if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > defaultRunTimeout {
		runCtx, cancelRun = context.WithTimeout(ctx, defaultRunTimeout)
		defer cancelRun()
	}
	r := &run{ctx: runCtx, deps: d, in: in, result: &result, emitter: events.NewEmitter(d.Store, d.Sink, in.ProjectID, result.RunID)}
	r.emit(events.RunStarted, "", fields{"user_message": in.Message, "source": in.Source})
	defer func() {
		if ctx.Err() != nil {
			result.Status = "stopped"
			err = nil
		} else if runCtx.Err() != nil && err == nil {
			err = runError("timeout", runCtx.Err())
		}
		if err == nil && result.Status == "" {
			result.Status = "done"
		}
		if err != nil {
			result.Status = "failed"
			code := "internal"
			var typed *failure
			if errors.As(err, &typed) {
				code = typed.code
			} else if errors.Is(err, context.DeadlineExceeded) {
				code = "timeout"
			}
			r.emit(events.RunError, "", fields{"code": code, "message": err.Error()})
		} else {
			payload := fields{"status": result.Status}
			if result.Version > 0 {
				payload["version"] = result.Version
			}
			r.emit(events.RunFinished, "", payload)
		}
		if eventErr := r.emitter.Flush(); eventErr != nil && result.Status != "stopped" {
			result.Status = "failed"
			err = errors.Join(err, eventErr)
		}
	}()
	err = r.execute()
	return result, err
}

type fields = map[string]any

func (r *run) emit(kind, agent string, payload any) { r.emitter.Emit(kind, agent, payload) }
func (r *run) custom(agent, name string, value any) {
	r.emit(events.Custom, agent, fields{"name": name, "value": value})
}

func (r *run) newID(prefix string) string {
	r.serial++
	return fmt.Sprintf("%s_%s_%d", prefix, r.result.RunID, r.serial)
}

func (r *run) message(text string) {
	if text == "" {
		return
	}
	id := r.newID("msg")
	r.emit(events.TextMessageStart, "leader", fields{"message_id": id, "role": "assistant"})
	r.emitter.Delta(events.TextMessageContent, "leader", id, text)
	r.emit(events.TextMessageEnd, "leader", fields{"message_id": id})
}

func (r *run) stage(step, agent string, attempt int, action func() (bool, error)) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	started := time.Now()
	r.emit(events.StepStarted, agent, fields{"step": step, "attempt": attempt})
	ok, err := action()
	if ctxErr := r.ctx.Err(); ctxErr != nil && err == nil {
		err = ctxErr
	}
	ms := int(time.Since(started).Milliseconds())
	r.result.StageMS[step] += ms
	r.emit(events.StepFinished, agent, fields{"step": step, "attempt": attempt, "ok": ok && err == nil, "ms": ms})
	return err
}

func (r *run) execute() error {
	state, err := r.deps.Store.LoadState(r.in.ProjectID)
	if err != nil {
		return err
	}
	registry := r.deps.Registry
	if registry == nil {
		registry = artifact.NewRegistry(r.deps.Compiler, r.deps.Prompts)
	}
	name := state.Engine
	if name == "" {
		name = engine.EngineVanilla
	}
	r.eng = registry[name]
	if r.eng == nil {
		return runError("invalid_engine", engine.ErrInvalidEngine)
	}
	var route engine.Route
	message := r.in.Message
	err = r.stage("routing", "leader", 0, func() (bool, error) {
		var routeErr error
		route, message, routeErr = r.route(state)
		if routeErr != nil {
			return false, routeErr
		}
		r.custom("leader", "route_decided", route)
		return true, nil
	})
	if err != nil {
		return err
	}
	switch route.Route {
	case "clarify":
		return r.clarify(route)
	case "question":
		return r.stage("answering", "leader", 0, func() (bool, error) {
			r.message(route.Answer)
			return true, r.turn(route.Route, message, route.Answer)
		})
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	if eng, ok := r.eng.(interface{ Ready() error }); ok {
		if err := eng.Ready(); err != nil {
			return runError("compiler_unavailable", fmt.Errorf("编译器不可用：%w", err))
		}
	}
	r.message(route.UserFacing)
	spec := state.Spec
	spec.Changelog = nil
	var diff []string
	var awaitChecks func() ([]engine.Check, error)
	var seeding *seedJob
	publishSpec := func() {
		diff = specDiff(state.Spec, spec)
		r.custom("planner", "spec_updated", fields{"spec": spec, "diff": diff})
	}
	planned := route.Route == "new_app" || route.Route == "big_edit"
	switch {
	case planned && r.approved != nil:
		// The user confirmed this stage 1 plan; skip planning and build it.
		spec = *r.approved
		publishSpec()
	case planned:
		err = r.stage("planning", "planner", 0, func() (bool, error) {
			oldSpec := any(nil)
			if route.Route == "big_edit" {
				oldSpec = spec
			}
			answer, err := structured(r, "planner", r.eng.PlannerPrompt(), llm.Planning, "spec", agents.CoreSpecSchema(),
				fields{"instruction": route.Instruction, "user_message": message, "previous_spec": oldSpec, "engine": r.eng.Name()},
				func(spec engine.Spec) error {
					if len(spec.AcceptanceChecks) != 0 {
						return agents.ValidateSpec(spec)
					}
					return agents.ValidateCoreSpec(spec)
				}, agents.RepairSnapshotNames)
			if err != nil {
				return false, classifyLLM(err)
			}
			if route.Route == "big_edit" {
				carryDesign(&answer, state.Spec)
			}
			if route.Route == "big_edit" && len(answer.AcceptanceChecks) != 0 {
				answer.AcceptanceChecks = carryAcceptanceChecks(state.Spec.AcceptanceChecks, answer.AcceptanceChecks, answer.TestIDs)
			}
			spec = answer
			publishSpec()
			return true, nil
		})
		if err != nil {
			return err
		}
		if route.Route == "new_app" && !r.in.SkipPlanGate &&
			(r.in.PlanGate || (r.in.AutoPlan && (explicitPlanRequest(message) || shouldAutoGatePlan(spec)))) {
			return r.proposePlan(route, message, spec)
		}
	}
	if planned {
		if needsSeed(route.Route, state.Spec, spec) {
			seeding = r.startSeed(spec, message)
			defer seeding.stop()
		}
		if len(spec.AcceptanceChecks) == 0 {
			var cancel context.CancelFunc
			awaitChecks, cancel = r.startPlannerChecks(route, message, spec, state.Spec)
			defer cancel()
		}
	} else if len(route.NewTestIDs) > 0 {
		spec.TestIDs = make(map[string]engine.TestID, len(state.Spec.TestIDs)+len(route.NewTestIDs))
		for id, value := range state.Spec.TestIDs {
			spec.TestIDs[id] = value
		}
		for id, value := range route.NewTestIDs {
			if _, exists := spec.TestIDs[id]; exists {
				continue
			}
			spec.TestIDs[id] = value
		}
		if err := engine.ValidateTestIDs(spec.TestIDs, engine.MaxSpecTestIDs); err != nil {
			return runError("parse_error", err)
		}
		diff = specDiff(state.Spec, spec)
		r.custom("leader", "spec_updated", fields{"spec": spec, "diff": diff})
	}

	joinChecks := func() error {
		if awaitChecks == nil {
			return nil
		}
		checks, err := awaitChecks()
		if err != nil {
			return err
		}
		if route.Route == "big_edit" {
			checks = carryAcceptanceChecks(state.Spec.AcceptanceChecks, checks, spec.TestIDs)
		}
		spec.AcceptanceChecks = checks
		awaitChecks = nil
		diff = specDiff(state.Spec, spec)
		r.custom("", "checks_ready", fields{"spec": spec, "diff": diff})
		return nil
	}
	var seedJoined bool
	var resolvedSeed map[string][]engine.Record
	getSeed := func() map[string][]engine.Record {
		if seedJoined {
			return resolvedSeed
		}
		seedJoined = true
		switch {
		case seeding != nil:
			resolvedSeed = r.joinSeed(seeding)
		case state.Current != nil && reflect.DeepEqual(state.Spec.Data, spec.Data):
			// The collections are unchanged, so the previous demo rows still fit.
			resolvedSeed = state.Current.Seed
		}
		return resolvedSeed
	}
	best, err := r.candidates(state, route, &spec, joinChecks, getSeed)
	if err != nil {
		return err
	}
	if err := joinChecks(); err != nil {
		return err
	}
	version := Version{Spec: spec, Route: route.Route, SourceMessage: message,
		Report: best.report, Score: best.score, Unverified: best.report.Unverified,
		Flagged: !best.report.Passed(len(spec.AcceptanceChecks)), CreatedAt: time.Now().UTC()}
	if state.PendingPlan != nil {
		version.ConsumePlanRunID = state.PendingPlan.RunID
	}
	if r.eng.ParserOptions().Multi {
		version.Files = best.src.Files
		if best.doc != nil {
			version.Code = best.doc.HTML
			version.CompileMS = best.doc.Timings
		}
	} else {
		version.Code = best.src.Files[artifact.IndexHTML]
	}
	if state.Current != nil {
		version.ParentN = state.Current.N
	}
	version.Seed = getSeed()
	version.Spec.Changelog = append(append([]engine.Change{}, state.Spec.Changelog...),
		engine.Change{Version: version.ParentN + 1, Route: route.Route, Change: agents.Limit(route.Instruction, 120)})
	err = r.stage("commit", "", best.attempt, func() (bool, error) {
		no, err := r.deps.Store.SaveVersion(r.in.ProjectID, version)
		if err != nil {
			if errors.Is(err, engine.ErrPlanStale) {
				return false, runError("plan_stale", err)
			}
			return false, err
		}
		version.N = no
		r.result.Version = no
		r.result.Report = &version.Report
		payload := fields{"version": no, "flagged": version.Flagged, "score": version.Score, "unverified": version.Unverified}
		if version.CompileMS != nil {
			payload["compile_ms"] = version.CompileMS
		}
		r.custom("", "version_committed", payload)
		return true, nil
	})
	if err != nil {
		return err
	}
	return r.stage("summarizing", "leader", best.attempt, func() (bool, error) {
		answer, err := structured(r, "leader", r.deps.Prompts.Summary, llm.Summarizing, "summary", agents.SummarySchema,
			fields{"route": route, "diff": diff, "report": version.Report, "repairs": r.result.Attempts - 1}, agents.ValidateSummary, nil)
		if ctxErr := r.ctx.Err(); ctxErr != nil {
			return false, ctxErr
		}
		if err != nil {
			answer = fallbackSummary(version)
		}
		regression := state.Current != nil && versionWorse(version, *state.Current)
		if regression {
			warning := fmt.Sprintf("本版验证结果低于 v%d。", state.Current.N)
			answer.Summary = warning + agents.Limit(answer.Summary, 300-len([]rune(warning)))
			restore := engine.Suggestion{Label: fmt.Sprintf("回到 v%d", state.Current.N), Route: "big_edit",
				Instruction: fmt.Sprintf("恢复 v%d 的代码和规格书", state.Current.N)}
			if len(answer.Suggestions) > 0 {
				answer.Suggestions[0] = restore
			} else {
				answer.Suggestions = []engine.Suggestion{restore}
			}
		}
		r.message(answer.Summary)
		if len(answer.Suggestions) > 0 {
			r.custom("leader", "suggestions", fields{"items": answer.Suggestions})
		}
		return true, r.turn(route.Route, message, answer.Summary)
	})
}

var explicitPlanPhrases = []string{
	"先看计划",
	"先出计划",
	"先给计划",
	"先出个计划",
	"先看方案",
	"先出方案",
	"先给方案",
	"先出个方案",
	"plan first",
	"show plan",
}

var (
	explicitPlanNegationsZH = []string{"不要", "不用", "别", "跳过", "无需", "不需"}
	explicitPlanNegationsEN = []string{"don't", "dont", "do not", "no", "skip"}
)

func isASCIIAlnum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

func clauseHasPlanNegation(prefix string) bool {
	for _, neg := range explicitPlanNegationsZH {
		if neg == "别" {
			rest := prefix
			for {
				idx := strings.Index(rest, neg)
				if idx < 0 {
					break
				}
				if !strings.HasSuffix(rest[:idx], "特") {
					return true
				}
				rest = rest[idx+len(neg):]
			}
			continue
		}
		if strings.Contains(prefix, neg) {
			return true
		}
	}
	for _, neg := range explicitPlanNegationsEN {
		search := prefix
		for {
			idx := strings.Index(search, neg)
			if idx < 0 {
				break
			}
			beforeOK := idx == 0 || !isASCIIAlnum(search[idx-1])
			end := idx + len(neg)
			afterOK := end == len(search) || !isASCIIAlnum(search[end])
			if beforeOK && afterOK {
				return true
			}
			search = search[end:]
		}
	}
	return false
}

func isClauseBreak(r rune) bool {
	switch r {
	case ',', '，', '.', '。', ';', '；', '!', '！', '?', '？', '\n', '\r', '、':
		return true
	}
	return false
}

func explicitPlanRequest(msg string) bool {
	lower := strings.ToLower(strings.TrimSpace(msg))
	if lower == "" {
		return false
	}
	for _, clause := range strings.FieldsFunc(lower, isClauseBreak) {
		for _, phrase := range explicitPlanPhrases {
			search := clause
			offset := 0
			for {
				idx := strings.Index(search, phrase)
				if idx < 0 {
					break
				}
				prefix := clause[:offset+idx]
				if !clauseHasPlanNegation(prefix) {
					return true
				}
				advance := idx + len(phrase)
				search = search[advance:]
				offset += advance
			}
		}
	}
	return false
}

func shouldAutoGatePlan(spec engine.Spec) bool {
	return len(spec.Data) >= 3 || len(spec.Features) >= 6 || (len(spec.Data) >= 2 && len(spec.Features) >= 4)
}

// carryDesign keeps the previous theme and layout when a big-edit plan omits them.
func carryDesign(planned *engine.Spec, previous engine.Spec) {
	if planned.Theme == nil && previous.Theme != nil {
		theme := *previous.Theme
		planned.Theme = &theme
	}
	for _, field := range [][2]*string{{&planned.UI.Archetype, &previous.UI.Archetype}, {&planned.UI.Icon, &previous.UI.Icon}, {&planned.UI.Tagline, &previous.UI.Tagline}} {
		if *field[0] == "" {
			*field[0] = *field[1]
		}
	}
}

func structured[T any](r *run, agent string, prompt agents.Prompt, kind llm.Kind, name string, schema, input any, validate func(T) error, repair llm.JSONRepair) (T, error) {
	started := time.Now()
	model := llm.ModelFor(r.deps.LLM, kind)
	r.emit(events.SubagentStarted, agent, fields{"prompt_version": prompt.Version, "model": model})
	req := llm.Req{Kind: kind, Model: model, SchemaName: name, Schema: schema, Messages: []llm.Message{
		{Role: "system", Content: prompt.System()}, {Role: "user", Content: agents.Context(input)},
	}}
	retryRequest := func(err error) bool {
		return kind == llm.Planning && r.ctx.Err() == nil && errors.Is(err, context.DeadlineExceeded)
	}
	answer, err := llm.StructuredWithRequestRetry(r.ctx, r.deps.LLM, req, repair, validate, retryRequest, func(reason error) {
		r.emit(events.SubagentError, agent, fields{"message": reason.Error(), "will_retry": true})
	})
	if err != nil {
		r.emit(events.SubagentError, agent, fields{"message": err.Error(), "will_retry": false})
	} else {
		r.emit(events.SubagentFinished, agent, fields{"ms": int(time.Since(started).Milliseconds()), "summary": agents.Limit(agents.Context(answer), 200)})
	}
	return answer, err
}

func classifyLLM(err error) error {
	var invalid *llm.ParseError
	if errors.As(err, &invalid) {
		return runError("parse_error", err)
	}
	return runError("llm_error", err)
}

func carryAcceptanceChecks(previous, planned []engine.Check, ids map[string]engine.TestID) []engine.Check {
	if len(previous) == 0 || len(planned) >= engine.MaxAcceptanceChecks {
		return planned
	}
	merged := append([]engine.Check{}, planned...)
	used := make(map[string]bool, engine.MaxAcceptanceChecks)
	for _, check := range planned {
		used[check.ID] = true
	}
	var free []string
	for slot := 1; slot <= engine.MaxAcceptanceChecks; slot++ {
		id := fmt.Sprintf("A%d", slot)
		if !used[id] {
			free = append(free, id)
		}
	}
	for _, check := range previous {
		if len(free) == 0 {
			break
		}
		if !targetsRetained(check, ids) {
			continue
		}
		duplicate := false
		for _, kept := range merged {
			if reflect.DeepEqual(check.Steps, kept.Steps) {
				duplicate = true
				break
			}
		}
		if duplicate {
			continue
		}
		check.ID = free[0]
		free = free[1:]
		merged = append(merged, check)
	}
	if err := engine.ValidateAcceptance(merged, ids); err != nil {
		return planned
	}
	return merged
}

func targetsRetained(check engine.Check, ids map[string]engine.TestID) bool {
	for _, step := range check.Steps {
		if value, exists := step["target"]; exists {
			target, _ := value.(map[string]any)
			id, _ := target["testid"].(string)
			if _, retained := ids[id]; !retained {
				return false
			}
		}
	}
	return true
}

func specDiff(previous, current engine.Spec) []string {
	diff := []string{}
	before, after := make(map[string]string), make(map[string]string)
	for _, f := range previous.Features {
		before[f.ID] = f.Title
	}
	for _, f := range current.Features {
		after[f.ID] = f.Title
	}
	for id, title := range after {
		if old, exists := before[id]; !exists {
			diff = append(diff, "+"+id+" "+title)
		} else if old != title {
			diff = append(diff, "~"+id+" "+old+" → "+title)
		}
	}
	for id, title := range before {
		if _, exists := after[id]; !exists {
			diff = append(diff, "-"+id+" "+title)
		}
	}
	for id := range current.TestIDs {
		if _, exists := previous.TestIDs[id]; !exists {
			diff = append(diff, "+testid "+id)
		}
	}
	for id := range previous.TestIDs {
		if _, exists := current.TestIDs[id]; !exists {
			diff = append(diff, "-testid "+id)
		}
	}
	sort.Strings(diff)
	return diff
}

func fallbackSummary(v Version) agents.Summary {
	return agents.Summary{
		Summary: summaryText(v),
		Suggestions: []engine.Suggestion{
			{Label: "添加键盘快捷键", Route: "small_edit", Instruction: "为最常用的操作增加键盘快捷键，并标注按键"},
			{Label: "加入操作指引", Route: "small_edit", Instruction: "在现有界面提供可展开的简短指引，说明如何完成主要操作"},
			{Label: "跟随系统外观", Route: "small_edit", Instruction: "增加跟随系统深色或浅色外观的选项"},
		},
	}
}

func summaryText(v Version) string {
	if v.Unverified {
		return fmt.Sprintf("已保存 v%d，浏览器检查还没完成。", v.N)
	}
	if v.Flagged {
		return fmt.Sprintf("已保存 v%d，还有功能需要修复。", v.N)
	}
	return fmt.Sprintf("已保存 v%d，主要功能可以正常使用。", v.N)
}

func versionWorse(current, old Version) bool {
	if current.Unverified {
		return false
	}
	a, b := current.Score, old.Score
	a[5], b[5] = 0, 0
	return b.Better(a)
}

func (r *run) startTool(agent, tool, file string) string {
	id := r.newID("tool")
	payload := fields{"tool_call_id": id, "tool": tool}
	if file != "" {
		payload["file"] = file
	}
	r.emit(events.ToolCallStart, agent, payload)
	return id
}

func (r *run) endTool(agent, id string, ok bool, result any) {
	r.emit(events.ToolCallEnd, agent, fields{"tool_call_id": id})
	r.emit(events.ToolCallResult, agent, fields{"tool_call_id": id, "ok": ok, "result": result})
}
