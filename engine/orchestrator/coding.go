package orchestrator

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/events"
	"appkitchen/engine/extract"
	"appkitchen/engine/llm"
	"appkitchen/engine/patch"
	"appkitchen/engine/verifier/static"
)

var errArtifact = errors.New("工程师产物无效")

func (r *run) code(route engine.Route, spec engine.Spec, base, mode, repair string, allowFallback bool) (string, error) {
	var err error
	fallbackReason := ""
	for attempt := 0; attempt < 2; attempt++ {
		if err := r.ctx.Err(); err != nil {
			return "", err
		}
		code, retry, callErr := r.engineer(route, spec, base, mode, repair, fallbackReason, allowFallback && attempt == 0)
		if callErr == nil {
			return code, nil
		}
		err = callErr
		if !allowFallback || !retry || attempt != 0 {
			break
		}
		fallbackReason = callErr.Error()
		r.custom("engineer", "patch_fallback", fields{"reason": fallbackReason})
		mode = "full"
	}
	return "", err
}

func (r *run) engineer(route engine.Route, spec engine.Spec, base, mode, repair, fallback string, allowFallback bool) (string, bool, error) {
	prompt := r.eng.EngineerPrompt()
	model := llm.ModelFor(r.deps.LLM, llm.Coding)
	started := time.Now()
	r.emit(events.SubagentStarted, "engineer", fields{"prompt_version": prompt.Version, "model": model})
	context := fields{"mode": mode, "instruction": route.Instruction, "spec": spec}
	if base != "" {
		context["current_code"] = patch.Numbered(base)
	}
	if repair != "" {
		context["fix_brief"] = repair
	}
	if fallback != "" {
		context["fallback_reason"] = fallback + "。使用整写，输出完整 HTML。"
	}
	var toolID string
	var toolEnded bool
	resultEvent := func(ok bool, lines int) {
		if toolID == "" {
			return
		}
		r.emit(events.ToolCallResult, "engineer", fields{"tool_call_id": toolID, "ok": ok,
			"result": fields{"lines": lines, "mode": mode, "fallback": fallback != ""}})
	}
	end := func() {
		if toolID == "" || toolEnded {
			return
		}
		r.emit(events.ToolCallEnd, "engineer", fields{"tool_call_id": toolID})
		toolEnded = true
	}
	newParser := func() *extract.Parser {
		return extract.NewWith(extract.Callbacks{
			Start: func(tool, path string) { toolID = r.startTool("engineer", tool, path); toolEnded = false },
			Args:  func(value string) { r.emitter.Delta(events.ToolCallArgs, "engineer", toolID, value) },
			End:   end,
		}, r.eng.ParserOptions())
	}
	parser := newParser()
	req := llm.Req{Kind: llm.Coding, Model: model, Messages: []llm.Message{
		{Role: "system", Content: prompt.System()}, {Role: "user", Content: agents.Context(context)},
	}, ResetStream: func(reason error) {
		end()
		resultEvent(false, 0)
		toolID = ""
		parser = newParser()
		r.engineerError("stream_reset", reason, true)
	}}
	raw, err := r.deps.LLM.Stream(r.ctx, req, func(delta string) { parser.Feed(delta) })
	out, parseErr := parser.Finish()
	if out.Outside != "" {
		slog.Debug("engineer output outside artifact tags", "run_id", r.result.RunID, "text", out.Outside)
	}
	retry := false
	kind := "parse_error"
	code := ""
	switch {
	case err != nil:
		if raw != "" && (errors.Is(parseErr, extract.ErrTruncated) || errors.Is(err, io.ErrUnexpectedEOF)) {
			err = runError("parse_error", fmt.Errorf("%w: %w", errArtifact, extract.ErrTruncated))
			retry = true
			kind = "truncation"
		} else {
			err = runError("llm_error", err)
			kind = "llm_error"
		}
	case parseErr != nil:
		err = runError("parse_error", fmt.Errorf("%w: %w", errArtifact, parseErr))
		retry = errors.Is(parseErr, extract.ErrTruncated) || mode == "patch"
		if errors.Is(parseErr, extract.ErrTruncated) {
			kind = "truncation"
		}
	case mode == "patch" && out.TaggedFile:
		mode = "full"
		fallback = "工程师在补丁模式返回了完整 HTML，直接采用整写结果"
		r.custom("engineer", "patch_fallback", fields{"reason": fallback})
		code = out.HTML
	case mode == "patch":
		code, err = patch.Apply(base, out.Edits)
		if err != nil {
			err = runError("parse_error", fmt.Errorf("%w: %w", errArtifact, err))
			retry = true
			kind = "patch_mismatch"
		}
	case out.HTML == "":
		err = runError("parse_error", fmt.Errorf("%w: 整写模式需要完整 HTML", errArtifact))
	default:
		code = out.HTML
	}
	if err != nil {
		resultEvent(false, 0)
		r.engineerError(kind, err, retry && allowFallback)
		return "", retry, err
	}
	code = static.Normalize(code)
	resultEvent(true, static.LineCount(code))
	r.emit(events.SubagentFinished, "engineer", fields{"ms": int(time.Since(started).Milliseconds()), "summary": agents.Limit(out.Summary, 200)})
	return code, false, nil
}
