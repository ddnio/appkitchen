package orchestrator

import (
	"context"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
)

const plannerChecksTimeout = 120 * time.Second

type checksResult struct {
	checks agents.PlannerChecks
	err    error
	ms     int
}

func (r *run) startPlannerChecks(route engine.Route, message string, core, previous engine.Spec) (await func() ([]engine.Check, error), cancel context.CancelFunc) {
	ctx, cancel := context.WithCancel(r.ctx)
	prompt := r.deps.Prompts.PlannerChecks
	req := llm.Req{
		Kind: llm.Planning, Model: llm.ModelFor(r.deps.LLM, llm.Planning),
		SchemaName: "planner_checks", Schema: agents.PlannerChecksSchema(),
		Messages: []llm.Message{
			{Role: "system", Content: prompt.System()},
			{Role: "user", Content: agents.Context(fields{"user_message": message, "instruction": route.Instruction, "route": route.Route, "spec": core})},
		},
	}
	validate := func(answer agents.PlannerChecks) error {
		// Validate the new checks before carrying forward the eligible regressions.
		if err := engine.ValidateAcceptance(answer.AcceptanceChecks, core.TestIDs); err != nil {
			return err
		}
		checked := core
		checked.AcceptanceChecks = answer.AcceptanceChecks
		if route.Route == "big_edit" {
			checked.AcceptanceChecks = carryAcceptanceChecks(previous.AcceptanceChecks, checked.AcceptanceChecks, checked.TestIDs)
		}
		return agents.ValidateSpecChecks(checked)
	}
	call := func(req llm.Req) checksResult {
		started := time.Now()
		attemptCtx, stop := context.WithTimeout(ctx, plannerChecksTimeout)
		defer stop()
		var invalid error
		// The structured client normally retries invalid output immediately.
		// Defer that retry to the caller, after it reaches the verification join.
		answer, err := llm.StructuredWithRepair(attemptCtx, r.deps.LLM, req, agents.RepairSnapshotNames, validate, func(reason error) {
			invalid = &llm.ParseError{Err: reason}
			stop()
		})
		if invalid != nil {
			err = invalid
		}
		return checksResult{checks: answer, err: err, ms: int(time.Since(started).Milliseconds())}
	}
	r.emit(events.SubagentStarted, "planner", fields{"prompt_version": prompt.Version, "model": req.Model})
	done := make(chan checksResult, 1)
	go func() { done <- call(req) }()
	return func() ([]engine.Check, error) {
		var result checksResult
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case result = <-done:
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if result.err != nil {
			r.emit(events.SubagentError, "planner", fields{"message": result.err.Error(), "will_retry": true})
			retry := req
			retry.Messages = followUp(req.Messages, "", "上次验收规划失败："+result.err.Error()+"。只输出修正后的 acceptance_checks JSON。")
			firstMS := result.ms
			result = call(retry)
			result.ms += firstMS
		}
		if result.err != nil {
			r.emit(events.SubagentError, "planner", fields{"message": result.err.Error(), "will_retry": false})
			return nil, classifyLLM(result.err)
		}
		r.emit(events.SubagentFinished, "planner", fields{"ms": result.ms, "summary": agents.Limit(agents.Context(result.checks), 200)})
		return result.checks.AcceptanceChecks, nil
	}, cancel
}
