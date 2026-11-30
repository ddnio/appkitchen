package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/artifact"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
	"appkitchen/store/memstore"
)

type routeResult struct {
	Actual   string   `json:"actual"`
	Expected []string `json:"expected"`
	Match    bool     `json:"match"`
}

type checkTally struct {
	Passed int `json:"passed"`
	Total  int `json:"total"`
}

type caseSummary struct {
	Engine              string              `json:"engine"`
	CompileMS           []*engine.CompileMS `json:"compile_ms,omitempty"`
	Route               []routeResult       `json:"route"`
	T1Pass              bool                `json:"t1_pass"`
	T2Pass              bool                `json:"t2_pass"`
	T2GoldenPass        bool                `json:"t2_golden_pass"`
	NoRegress           bool                `json:"no_regress"`
	FirstVersionMS      *int                `json:"first_version_ms"`
	Attempts            []int               `json:"attempts"`
	TurnMS              []int               `json:"turn_ms"`
	FallbackCount       int                 `json:"fallback_count"`
	PlannerChecksPass   []checkTally        `json:"planner_checks_pass"`
	Flagged             []bool              `json:"flagged"`
	Unverified          []bool              `json:"unverified"`
	EngineerOutputChars []int               `json:"engineer_output_chars"`
	CharsPerSec         []float64           `json:"chars_per_sec"`
	PromptVersions      map[string]string   `json:"prompt_versions"`
	Golden              []engine.Report     `json:"golden"`
	Regression          *engine.Report      `json:"regression,omitempty"`
	Errors              []string            `json:"errors,omitempty"`
}

func (s caseSummary) routesMatch() bool {
	return len(s.Route) == 2 && s.Route[0].Match && s.Route[1].Match
}

type measuredClient struct {
	llm.Client
	summary *caseSummary
}

func (m measuredClient) ModelFor(kind llm.Kind) string { return llm.ModelFor(m.Client, kind) }

func (m measuredClient) Stream(ctx context.Context, req llm.Req, delta func(string)) (string, error) {
	started := time.Now()
	raw, err := m.Client.Stream(ctx, req, delta)
	if req.Kind == llm.Coding {
		count := utf8.RuneCountInString(raw)
		rate := float64(count) / time.Since(started).Seconds()
		m.summary.EngineerOutputChars = append(m.summary.EngineerOutputChars, count)
		m.summary.CharsPerSec = append(m.summary.CharsPerSec, rate)
	}
	return raw, err
}

func evaluateCase(ctx context.Context, c evalCase, dir string, checker engine.Checker, client llm.Client, prompts agents.PromptSet, registry artifact.Registry, projectEngine string) (s caseSummary, err error) {
	s.Engine = projectEngine
	if err := os.MkdirAll(dir, 0755); err != nil {
		return s, err
	}
	file, err := os.Create(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		return s, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	encoder := json.NewEncoder(file)
	var eventErr error
	var actual string
	var turnStarted time.Time
	started := time.Now()
	sink := events.SinkFunc(func(e events.Event) {
		if eventErr == nil {
			eventErr = encoder.Encode(e)
		}
		if e.Type != events.Custom {
			return
		}
		var value struct {
			Name  string          `json:"name"`
			Value json.RawMessage `json:"value"`
		}
		if json.Unmarshal(e.Payload, &value) != nil {
			return
		}
		switch value.Name {
		case "route_decided":
			if actual == "" {
				var route engine.Route
				if json.Unmarshal(value.Value, &route) == nil {
					actual = route.Route
				}
			}
		case "patch_fallback":
			s.FallbackCount++
		case "version_committed":
			if s.FirstVersionMS == nil {
				elapsed := int(time.Since(started).Milliseconds())
				s.FirstVersionMS = &elapsed
			}
		}
	})
	defer func() {
		err = errors.Join(err, eventErr)
		if err != nil {
			s.Errors = append(s.Errors, err.Error())
		}
		raw, writeErr := json.MarshalIndent(s, "", "  ")
		if writeErr == nil {
			writeErr = os.WriteFile(filepath.Join(dir, "summary.json"), append(raw, '\n'), 0644)
		}
		err = errors.Join(err, writeErr)
	}()
	s.PromptVersions = prompts.Versions()
	store := memstore.New()
	project, err := store.CreateProjectWithEngine(c.Title, projectEngine)
	if err != nil {
		return s, err
	}
	deps := orchestrator.Deps{Store: store, Sink: sink, Checker: checker, LLM: measuredClient{client, &s}, Prompts: prompts, Registry: registry}
	for i, turn := range c.Turns {
		turnStarted = time.Now()
		actual = ""
		result, runErr := orchestrator.Run(ctx, deps, orchestrator.RunInput{ProjectID: project, Message: turn.Message, Source: "chat", SkipPlanGate: true})
		attempts := result.Attempts
		if runErr == nil && result.Status == "waiting_user" {
			state, stateErr := store.LoadState(project)
			if stateErr != nil {
				return s, stateErr
			}
			if state.PendingClarify == nil {
				return s, errors.New("waiting_user 缺少澄清数据")
			}
			result, runErr = orchestrator.Run(ctx, deps, orchestrator.RunInput{ProjectID: project, Source: "clarify_answer",
				ClarifyAnswers: state.PendingClarify.Defaults, SkipPlanGate: true})
			attempts += result.Attempts
		}
		s.Route = append(s.Route, routeResult{actual, turn.ExpectRoute, slices.Contains(turn.ExpectRoute, actual)})
		s.Attempts = append(s.Attempts, attempts)
		s.TurnMS = append(s.TurnMS, int(time.Since(turnStarted).Milliseconds()))
		if runErr != nil {
			return s, runErr
		}
		if result.Status != "done" || result.Version <= 0 {
			return s, fmt.Errorf("第 %d 轮未提交版本，状态 %s", i+1, result.Status)
		}
		v, err := store.Version(project, result.Version)
		if err != nil {
			return s, err
		}
		if len(v.Files) > 0 {
			s.CompileMS = append(s.CompileMS, v.CompileMS)
			if v.Code == "" {
				doc, err := registry[projectEngine].Render(ctx, artifact.Source{Engine: projectEngine, Files: v.Files}, artifact.TargetVerify)
				if err != nil {
					return s, err
				}
				v.Code = doc.HTML
			}
		}
		s.PlannerChecksPass = append(s.PlannerChecksPass, checkTally{v.Report.PassedChecks(), len(v.Spec.AcceptanceChecks)})
		path := filepath.Join(dir, fmt.Sprintf("v%d", v.N))
		if err := os.WriteFile(path+".html", []byte(v.Code), 0644); err != nil {
			return s, err
		}
		gold, goldErr := verifyGold(ctx, checker, v, projectEngine, fmt.Sprintf("golden-%s-t%d", project, i+1), turn.Golden)
		s.Golden = append(s.Golden, gold)
		screenshot := v.Report.Screenshot
		if len(gold.Screenshot) > 0 {
			screenshot = gold.Screenshot
		}
		if len(screenshot) > 0 {
			if err := os.WriteFile(path+".png", screenshot, 0644); err != nil {
				return s, err
			}
		}
		s.Flagged = append(s.Flagged, v.Flagged)
		s.Unverified = append(s.Unverified, v.Unverified || gold.Unverified)
		pass := !v.Unverified && goldenPassed(gold, len(turn.Golden))
		if goldErr != nil {
			s.Errors = append(s.Errors, goldErr.Error())
		}
		if i == 0 {
			s.T1Pass = pass
			continue
		}
		s.T2GoldenPass = pass
		regression, regErr := verifyGold(ctx, checker, v, projectEngine, "golden-"+project+"-regress", c.Turns[0].Golden)
		s.Regression = &regression
		if regErr != nil {
			s.Errors = append(s.Errors, regErr.Error())
		}
		s.Unverified[i] = s.Unverified[i] || regression.Unverified
		s.NoRegress = !v.Unverified && goldenPassed(regression, len(c.Turns[0].Golden))
		s.T2Pass = s.T2GoldenPass && s.NoRegress
	}
	return s, nil
}

func goldenPassed(report engine.Report, total int) bool {
	return !report.Unverified && report.Load.HarnessError == nil &&
		len(report.Checks) == total && report.PassedChecks() == total
}

func verifyGold(ctx context.Context, checker engine.Checker, v engine.Version, projectEngine, prefix string, checks []engine.Check) (engine.Report, error) {
	report, err := checker.Run(ctx, engine.VerifyInput{HTML: v.Code, Engine: projectEngine, AppPrefix: prefix, StaticTestIDs: []string{}, Checks: checks, Limits: engine.DefaultLimits()})
	if err != nil {
		report.Unverified = true
		if report.Load.HarnessError == nil {
			reason := err.Error()
			report.Load.HarnessError = &reason
		}
	}
	return report, err
}
