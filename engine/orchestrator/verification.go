package orchestrator

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/artifact"
	"appkitchen/engine/events"
	"appkitchen/engine/extract"
	"appkitchen/engine/verifier/antigame"
	"appkitchen/engine/verifier/brief"
	"appkitchen/engine/verifier/lint"
)

const (
	maxCompileFixes        = 2
	maxCompileFixTransport = 1
	maxCandidates          = 3
)

type candidate struct {
	src     artifact.Source
	doc     *artifact.Document
	attempt int
	score   engine.Score
	report  engine.Report
}

func (r *run) candidates(state ProjectState, route engine.Route, spec *engine.Spec, joinChecks func() error, seedForVerification ...func() map[string][]engine.Record) (*candidate, error) {
	var best *candidate
	var previous *brief.Problem
	var lintRepair bool
	var lastErr error
	multi := r.eng.ParserOptions().Multi
	base := artifact.Source{Engine: r.eng.Name(), Theme: spec.Theme}
	demoRows := func() map[string][]engine.Record {
		if state.Current != nil && reflect.DeepEqual(state.Spec.Data, spec.Data) {
			return state.Current.Seed
		}
		return nil
	}
	if len(seedForVerification) > 0 {
		demoRows = seedForVerification[0]
	}
	if state.Current != nil {
		if multi {
			base.Files = state.Current.Files
		} else {
			base.Files = map[string]string{artifact.IndexHTML: state.Current.Code}
		}
	}

	compileFixes := 0
	type cleanCheckFailure struct {
		failedStep int
		reason     string
	}
	var partialBase *artifact.Source
	var partialProblem *brief.Problem
	var prevCleanFailed map[string]cleanCheckFailure
	var prevVerifiedScore engine.Score
	hasPrevVerified := false
	for attempt := 0; attempt < maxCandidates; attempt++ {
		if err := r.ctx.Err(); err != nil {
			return nil, err
		}
		r.result.Attempts++
		var problems []brief.Problem
		if previous != nil {
			problems = []brief.Problem{*previous}
		}
		switch {
		case partialBase != nil:
			// Prefer recovered partial closed files over reverting to best.src (P1-5).
			base = *partialBase
			partialBase = nil
			if partialProblem != nil {
				problems = []brief.Problem{*partialProblem}
				partialProblem = nil
			}
		case best != nil && attempt > 0:
			base = best.src
			problems = brief.Top(best.report, 3)
		}
		repairing := attempt > 0 || r.in.Source == "fix"
		if attempt == 0 && r.in.Source == "fix" {
			issue := *r.in.FixError
			if multi && issue.File == "" && issue.Kind != "compile" {
				doc, _ := r.eng.Render(r.ctx, base, artifact.TargetVerify)
				r.eng.MapError(doc, &issue)
			}
			category := "runtime"
			if issue.Kind == "compile" {
				category = "S2"
			}
			problems = []brief.Problem{{Category: category, Message: issue.Msg, File: issue.File, Line: issue.Line}}
		}
		mode := r.eng.DefaultMode(route.Route, len(base.Files) > 0)
		repair := ""
		if repairing {
			if len(base.Files) > 0 {
				mode = r.eng.DefaultMode("repair", true)
			}
			if len(problems) > 0 {
				if err := r.stage("repairing", "verifier", attempt, func() (bool, error) {
					if multi {
						repair = brief.BuildAllFiles(problems, base.Files)
					} else {
						repair = brief.BuildAll(problems, base.Files[artifact.IndexHTML])
					}
					r.custom("verifier", "fix_brief", fields{"attempt": attempt, "category": problems[0].Category, "text": repair})
					return true, nil
				}); err != nil {
					return nil, err
				}
			}
		}
		trial := &candidate{attempt: attempt, src: artifact.Source{Engine: base.Engine, Theme: spec.Theme}}
		var codingErr error
		var conversation fileConversation
		// Unified outer-loop retry predicate so coding's emitted will_retry matches the actual loop decision.
		retryArtifact := multi && !lintRepair && attempt < maxCandidates-1 && (best != nil || (route.Route == "new_app" && attempt == 0) || len(base.Files) > 0)
		if err := r.stage("coding", "engineer", attempt, func() (bool, error) {
			if multi {
				trial.src.Files, conversation, codingErr = r.codeFiles(route, *spec, base.Files, mode, repair, retryArtifact)
			} else {
				var code string
				code, codingErr = r.code(route, *spec, base.Files[artifact.IndexHTML], mode, repair, !lintRepair)
				trial.src.Files = map[string]string{artifact.IndexHTML: code}
			}
			return codingErr == nil, nil
		}); err != nil {
			return nil, err
		}
		if codingErr != nil {
			if lintRepair {
				return best, nil
			}
			lastErr = codingErr
			if multi {
				if !retryArtifact || !errors.Is(codingErr, errArtifact) {
					break
				}
				category := "parse_error"
				if errors.Is(codingErr, extract.ErrTruncated) {
					category = "truncated"
				}
				prob := &brief.Problem{Category: category, Message: codingErr.Error()}
				// Carry already-written closed files forward in a separate partial snapshot so
				// attempt+1 builds on them instead of reverting to an older best.src (A1 / P1-5).
				if len(trial.src.Files) > 0 {
					snapshot := artifact.Source{Engine: base.Engine, Theme: spec.Theme, Files: trial.src.Files}
					partialBase = &snapshot
					partialProblem = prob
				}
				previous = prob
				continue
			}
			if best == nil && !errors.Is(codingErr, errArtifact) {
				return nil, codingErr
			}
			previous = &brief.Problem{Category: "truncated", Message: codingErr.Error()}
			continue
		}
		if err := r.verify(trial, spec, joinChecks, demoRows, &conversation, &compileFixes, !lintRepair); err != nil {
			return nil, err
		}
		if repairing && len(base.Files) != 0 {
			var baseReport engine.Report
			if best != nil {
				baseReport = best.report
			} else if state.Current != nil {
				baseReport = state.Current.Report
			}
			if suspect, reason := antigame.CheckRepairDiff(base.Files, trial.src.Files, *spec, baseReport); suspect {
				r.custom("verifier", "suspect_gaming", fields{"attempt": attempt, "reason": reason, "severity": "warn"})
			}
		}
		if trial.report.Unverified {
			if best != nil && best.report.Passed(len(spec.AcceptanceChecks)) {
				return best, nil
			}
			return trial, nil
		}
		if best == nil || trial.score.Better(best.score) {
			best = trial
		}
		// Short-circuit when only non-blocking static issues (S4) remain after compile_fix.
		// If blocking compile errors remain (S1/S2/S3/S5) and attempts remain, continue to repair in patch mode (A5).
		if lintRepair || (multi && len(trial.report.Issues) != 0 && !hasBlockingStaticIssues(trial.report.Issues)) {
			return best, nil
		}
		if trial.report.Passed(len(spec.AcceptanceChecks)) {
			if lint.ErrorCount(trial.report.Lint) == 0 || route.Route == "small_edit" {
				return best, nil
			}
			lintRepair = route.Route == "new_app"
		}
		zeroLoadErrors := len(trial.report.Issues) == 0 &&
			trial.report.Load.FirstError == nil &&
			trial.report.Load.ErrorCount == 0 &&
			!trial.report.Load.Blank &&
			len(trial.report.Load.MissingTestIDs) == 0
		currentCleanFailed := make(map[string]cleanCheckFailure)
		if zeroLoadErrors {
			for _, chk := range trial.report.Checks {
				if chk.Pass || chk.Error != nil {
					continue
				}
				currentCleanFailed[chk.ID] = cleanCheckFailure{failedStep: chk.FailedStep, reason: chk.Reason}
			}
		}
		// Tighten check_suspect circuit breaker (P2-5): only trip when overall score did NOT improve,
		// failing checks did not shrink, and every previously failed clean check repeated at the exact
		// same (id, failed_step, reason).
		var repeatedCleanIDs []string
		if hasPrevVerified && !trial.score.Better(prevVerifiedScore) && len(prevCleanFailed) > 0 && len(currentCleanFailed) >= len(prevCleanFailed) {
			allRepeated := true
			for id, prevFail := range prevCleanFailed {
				currFail, ok := currentCleanFailed[id]
				if !ok || currFail != prevFail {
					allRepeated = false
					break
				}
				repeatedCleanIDs = append(repeatedCleanIDs, id)
			}
			if !allRepeated {
				repeatedCleanIDs = nil
			}
		}
		prevCleanFailed = currentCleanFailed
		prevVerifiedScore = trial.score
		hasPrevVerified = true
		if len(repeatedCleanIDs) > 0 {
			sort.Strings(repeatedCleanIDs)
			r.custom("verifier", "check_suspect", fields{"attempt": attempt, "checks": repeatedCleanIDs})
			break
		}
		next := brief.First(trial.report)
		if brief.Same(previous, next) {
			break
		}
		previous = next
	}
	if best == nil {
		if lastErr == nil {
			lastErr = errors.New("没有可提交的候选版本")
		}
		return nil, lastErr
	}
	return best, nil
}

func (r *run) checkStatic(c *candidate, spec engine.Spec) error {
	return r.stage("static_check", "verifier", c.attempt, func() (bool, error) {
		id := r.startTool("verifier", "static_check", "")
		issues, doc, err := r.eng.CheckStatic(r.ctx, c.src, spec)
		c.report.Issues, c.doc = issues, doc
		c.report.CompileMS = nil
		result := fields{"issues": issues}
		if err != nil && r.ctx.Err() == nil {
			msg := "编译器不可用: " + err.Error()
			c.report.Unverified = true
			c.report.Load.HarnessError = &msg
			result["harness_error"] = msg
			r.emit(events.SubagentError, "verifier", fields{"message": msg, "will_retry": false})
		} else if doc != nil && doc.Timings != nil {
			c.report.CompileMS = doc.Timings
			result["compile_ms"] = doc.Timings
		}
		passed := err == nil && len(issues) == 0
		r.endTool("verifier", id, passed, result)
		return passed, nil
	})
}

func (r *run) verify(c *candidate, spec *engine.Spec, joinChecks func() error, demoRows func() map[string][]engine.Record, conversation *fileConversation, compileFixes *int, allowCompileFix bool) error {
	started := time.Now()
	r.emit(events.SubagentStarted, "verifier", fields{"prompt_version": r.deps.Prompts.Verifier.Version, "model": "deterministic"})
	finish := func(summary string) {
		r.emit(events.SubagentFinished, "verifier", fields{"ms": int(time.Since(started).Milliseconds()), "summary": summary})
	}
	c.score[5] = -c.attempt
	if err := r.checkStatic(c, *spec); err != nil {
		return err
	}
	transportRetries := 0
	compileFixRound := 0
	for allowCompileFix && r.eng.ParserOptions().Multi && !c.report.Unverified && len(c.report.Issues) != 0 && *compileFixes < maxCompileFixes {
		compileFixRound++
		canRetryModel := *compileFixes+1 < maxCompileFixes
		canRetryTransport := transportRetries < maxCompileFixTransport || canRetryModel
		changed, transportErr, err := r.compileFixDetailed(c, conversation, compileFixRound, canRetryModel, canRetryTransport)
		if err != nil {
			return err
		}
		if transportErr && transportRetries < maxCompileFixTransport {
			transportRetries++
		} else {
			(*compileFixes)++
		}
		if changed {
			if err := r.checkStatic(c, *spec); err != nil {
				return err
			}
		}
	}
	if c.report.Unverified {
		finish("编译器不可用")
		return nil
	}
	if len(c.report.Issues) != 0 {
		finish("静态检查未通过")
		return nil
	}
	if c.doc == nil || c.doc.HTML == "" {
		msg := "验证文档为空"
		c.report.Unverified = true
		c.report.Load.HarnessError = &msg
		finish(msg)
		return nil
	}
	if err := joinChecks(); err != nil {
		return err
	}
	c.score[0] = 1
	err := r.stage("runtime_check", "verifier", c.attempt, func() (bool, error) {
		seedRows := demoRows()
		if err := r.ctx.Err(); err != nil {
			return false, err
		}
		id := r.startTool("verifier", "run_checks", "")
		report, err := r.deps.Checker.Run(r.ctx, engine.VerifyInput{
			HTML: c.doc.HTML, Engine: r.eng.Name(), AppPrefix: fmt.Sprintf("verify-%s-a%d", r.result.RunID, c.attempt),
			StaticTestIDs: spec.StaticTestIDs(), Checks: spec.AcceptanceChecks, Seed: seedRows, TestIDMode: true, Limits: engine.DefaultLimits(),
		})
		if err != nil {
			report.Unverified = true
			if report.Load.HarnessError == nil {
				msg := err.Error()
				report.Load.HarnessError = &msg
			}
		}
		if report.Load.HarnessError != nil {
			report.Unverified = true
		}
		r.mapReport(&report, c.doc)
		report.CompileMS = c.doc.Timings
		c.report = report
		if !report.Unverified {
			c.score[1] = flag(report.Load.FirstError == nil && report.Load.ErrorCount == 0)
			c.score[2] = flag(!report.Load.Blank)
			c.score[3] = flag(len(report.Load.MissingTestIDs) == 0)
			c.score[4] = report.PassedChecks()
			// Acceptance ranks first. One lint error outweighs the attempt tiebreak.
			c.score[5] -= maxCandidates * lint.ErrorCount(report.Lint)
		} else if report.Load.HarnessError != nil {
			r.emit(events.SubagentError, "verifier", fields{"message": *report.Load.HarnessError, "will_retry": false})
		}
		passed := report.Passed(len(spec.AcceptanceChecks))
		r.endTool("verifier", id, passed, report)
		return passed, nil
	})
	if err != nil {
		return err
	}
	finish(fmt.Sprintf("验收检查通过 %d/%d", c.report.PassedChecks(), len(spec.AcceptanceChecks)))
	return nil
}

func (r *run) mapReport(report *engine.Report, doc *artifact.Document) {
	// A checker may reuse the slice or error pointers in its reports.
	mapError := func(err *engine.ProbeError) *engine.ProbeError {
		if err == nil {
			return nil
		}
		mapped := *err
		r.eng.MapError(doc, &mapped)
		return &mapped
	}
	report.Load.FirstError = mapError(report.Load.FirstError)
	report.Checks = slices.Clone(report.Checks)
	for i := range report.Checks {
		report.Checks[i].Error = mapError(report.Checks[i].Error)
	}
}

func flag(yes bool) int {
	if yes {
		return 1
	}
	return 0
}
