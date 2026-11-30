package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/design"
	"appkitchen/engine/events"
	"appkitchen/engine/extract"
	"appkitchen/engine/llm"
	"appkitchen/engine/patch"
	"appkitchen/engine/verifier/static"
)

const (
	codingRequestTimeout     = 15 * time.Minute
	compileFixRequestTimeout = 15 * time.Minute
	maxReactResumes          = 3
)

func reactContext(spec engine.Spec, base map[string]string, mode, instruction, repair string) string {
	var doc strings.Builder
	doc.WriteString("<project engine=\"react\">\n")
	for _, path := range sortedPaths(base) {
		content := base[path]
		fmt.Fprintf(&doc, "<file path=%q>\n%s", path, content)
		if !strings.HasSuffix(content, "\n") {
			doc.WriteByte('\n')
		}
		doc.WriteString("</file>\n")
	}
	fmt.Fprintf(&doc, "<spec>%s</spec>\n", agents.Context(spec))
	writeDesign(&doc, spec)
	fmt.Fprintf(&doc, "</project>\n<task mode=%q>%s</task>", mode, instruction)
	if repair != "" {
		fmt.Fprintf(&doc, "\n<fix_brief>%s</fix_brief>", repair)
	}
	return doc.String()
}

const demoDataNotice = "常规业务表的演示数据由平台在首次打开时自动写入，无需在代码里编造示例业务记录；数据库为空时渲染清晰的 EmptyState。仅当用户需求明确要求内置/预置具体内容（如预置卡片、展示型作品项目）时，按需求提供初始内容。"

// writeDesign adds the platform theme, the chosen layout guide and the demo-data
// rule. Specs without design fields or collections render nothing extra.
func writeDesign(doc *strings.Builder, spec engine.Spec) {
	var attrs []string
	attr := func(name, value string) {
		if value != "" {
			attrs = append(attrs, fmt.Sprintf("%s=\"%s\"", name, html.EscapeString(value)))
		}
	}
	if spec.Theme != nil {
		theme := design.Resolve(*spec.Theme)
		attr("preset", theme.Preset)
		attr("radius", theme.Radius)
		attr("font", theme.Font)
		attr("density", theme.Density)
	}
	guide := design.ArchetypeGuide(spec.UI.Archetype)
	if guide != "" {
		attr("archetype", spec.UI.Archetype)
	}
	attr("icon", spec.UI.Icon)
	attr("tagline", spec.UI.Tagline)
	if len(attrs) > 0 {
		fmt.Fprintf(doc, "<theme %s />\n", strings.Join(attrs, " "))
	}
	if guide != "" {
		fmt.Fprintf(doc, "<layout archetype=%q>\n%s\n</layout>\n", spec.UI.Archetype, strings.TrimSpace(guide))
	}
	if len(spec.Data) > 0 {
		fmt.Fprintf(doc, "<demo_data>%s</demo_data>\n", demoDataNotice)
	}
}

func sortedPaths[V any](files map[string]V) []string {
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

type fileConversation struct {
	req llm.Req
	raw string
}

func (r *run) codeFiles(route engine.Route, spec engine.Spec, base map[string]string, mode, repair string, retryArtifact bool) (map[string]string, fileConversation, error) {
	prompt := r.eng.EngineerPrompt()
	model := llm.ModelFor(r.deps.LLM, llm.Coding)
	started := time.Now()
	r.emit(events.SubagentStarted, "engineer", fields{"prompt_version": prompt.Version, "model": model})
	req := llm.Req{Kind: llm.Coding, Model: model, MaxTokens: 32000, Timeout: codingRequestTimeout, Messages: []llm.Message{
		{Role: "system", Content: prompt.System()},
		{Role: "user", Content: reactContext(spec, base, mode, route.Instruction, repair)},
	}}
	conversation := fileConversation{req: req}
	var files map[string]string
	var summary string
	var err error
	if mode == "full" {
		files, summary, err = r.newReactFiles(&conversation)
	} else {
		files, summary, err = r.editReactFiles(&conversation, base)
	}
	if err != nil {
		kind := "patch_mismatch"
		var responseErr *codingResponseError
		if errors.As(err, &responseErr) {
			kind = responseErr.kind
		}
		r.engineerError(kind, err, retryArtifact && errors.Is(err, errArtifact))
		return files, conversation, err
	}
	r.emit(events.SubagentFinished, "engineer", fields{"ms": int(time.Since(started).Milliseconds()), "summary": agents.Limit(summary, 200)})
	return files, conversation, nil
}

func (r *run) engineerError(kind string, err error, retry bool) {
	r.emit(events.SubagentError, "engineer", fields{"kind": kind, "message": err.Error(), "will_retry": retry && r.ctx.Err() == nil})
}

type codingResponseError struct {
	kind string
	err  error
}

func (e *codingResponseError) Error() string { return e.err.Error() }
func (e *codingResponseError) Unwrap() error { return e.err }

type filesReply struct {
	out    extract.Output
	raw    string
	err    *codingResponseError
	report func(map[string]string, func(string) bool)
}

func (r *run) streamFiles(req llm.Req, mode string, onReset func(extract.Output) []llm.Message) filesReply {
	type toolCall struct{ id, path string }
	var calls []toolCall
	var open string
	report := func(files map[string]string, applied func(string) bool) {
		for _, call := range calls {
			ok := applied != nil && applied(call.path)
			lines := 0
			if ok {
				lines = static.LineCount(files[call.path])
			}
			r.emit(events.ToolCallResult, "engineer", fields{"tool_call_id": call.id, "ok": ok,
				"result": fields{"file": call.path, "lines": lines, "mode": mode}})
		}
	}
	newParser := func() *extract.Parser {
		return extract.NewWith(extract.Callbacks{
			Start: func(tool, path string) {
				open = r.startTool("engineer", tool, path)
				calls = append(calls, toolCall{open, path})
			},
			Args: func(delta string) { r.emitter.Delta(events.ToolCallArgs, "engineer", open, delta) },
			End: func() {
				r.emit(events.ToolCallEnd, "engineer", fields{"tool_call_id": open})
				open = ""
			},
		}, r.eng.ParserOptions())
	}
	parser := newParser()
	var resume []llm.Message
	req.ResetStream = func(reason error) {
		out, _ := parser.Finish()
		if onReset == nil {
			report(nil, nil)
		} else {
			resume = onReset(out)
			closed := make(map[string]string, len(out.Files))
			for _, file := range out.Files {
				closed[file.Path] = file.Content
			}
			report(closed, func(path string) bool { _, ok := closed[path]; return ok })
		}
		calls = nil
		parser = newParser()
		r.engineerError("stream_reset", reason, true)
	}
	if onReset != nil {
		req.ResumeStream = func() []llm.Message { return resume }
	}
	raw, err := r.deps.LLM.Stream(r.ctx, req, func(delta string) { parser.Feed(delta) })
	out, parseErr := parser.Finish()
	reply := filesReply{out: out, raw: raw, report: report}
	switch {
	case r.ctx.Err() != nil:
		reply.err = &codingResponseError{"canceled", r.ctx.Err()}
	case errors.Is(err, llm.ErrStreamTruncated) || errors.Is(parseErr, extract.ErrTruncated) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		(raw != "" && (errors.Is(err, llm.ErrStreamIdle) || errors.Is(err, context.DeadlineExceeded))):
		reply.err = &codingResponseError{"truncation", artifactError(extract.ErrTruncated)}
	case err != nil:
		reply.err = &codingResponseError{"llm_error", runError("llm_error", err)}
	case parseErr != nil:
		reply.err = &codingResponseError{"parse_error", artifactError(parseErr)}
	}
	return reply
}

func artifactError(err error) error {
	return runError("parse_error", fmt.Errorf("%w: %w", errArtifact, err))
}

func (r *run) newReactFiles(conversation *fileConversation) (map[string]string, string, error) {
	req := conversation.req
	received := make(map[string]string)
	pending := make(map[string]bool)
	history := req.Messages
	keep := func(out extract.Output) map[string]bool {
		closed := make(map[string]bool, len(out.Files))
		for _, file := range out.Files {
			closed[file.Path] = true
			if _, exists := received[file.Path]; !exists {
				received[file.Path] = file.Content
			}
			delete(pending, file.Path)
		}
		if _, exists := received[out.UnclosedFile]; !exists && out.UnclosedFile != "" {
			pending[out.UnclosedFile] = true
		}
		return closed
	}
	materialize := func() (map[string]string, error) {
		if len(received) == 0 {
			return nil, nil
		}
		out := extract.Output{}
		for _, path := range sortedPaths(received) {
			out.Files = append(out.Files, extract.File{Path: path, Content: received[path]})
		}
		return patch.ApplyFiles(nil, out, "full")
	}
	resume := func(messages []llm.Message, out extract.Output) []llm.Message {
		paths := sortedPaths(received)
		content := "上次输出中断。继续输出完整的 <atoms-file> 块和最后的总结。"
		if len(paths) > 0 {
			content = "上次输出中断。已完整接收：" + strings.Join(paths, "、") +
				"。仅输出尚未接收的文件（包括上次未闭合的文件）的完整 <atoms-file> 块，最后输出总结。"
		}
		if len(pending) > 0 {
			content += "待补全：" + strings.Join(sortedPaths(pending), "、") + "。"
		}
		var missingEntries []string
		for _, entry := range []string{"src/main.tsx", "src/App.tsx"} {
			if received[entry] == "" && !pending[entry] {
				missingEntries = append(missingEntries, entry)
			}
		}
		if len(missingEntries) > 0 {
			content += "另外仍缺少必需入口文件：" + strings.Join(missingEntries, "、") + "，请务必一并完整输出。"
		}
		var previous strings.Builder
		for _, file := range out.Files {
			fmt.Fprintf(&previous, "<atoms-file path=%q>\n%s\n</atoms-file>\n", file.Path, file.Content)
		}
		return followUp(messages, previous.String(), content)
	}
	resumeCount := 0
	for {
		req.Messages = history
		reply := r.streamFiles(req, "full", func(out extract.Output) []llm.Message {
			keep(out)
			history = resume(history, out)
			return history
		})
		closed := keep(reply.out)
		hasDisallowedOps := len(reply.out.Edits)+len(reply.out.Deletes) > 0
		if hasDisallowedOps && (reply.err == nil || errors.Is(reply.err, errArtifact)) {
			reply.err = &codingResponseError{"parse_error", artifactError(errors.New("新建模式只能输出 atoms-file"))}
		}
		summaryOnly := reply.err != nil && errors.Is(reply.err, extract.ErrNoFiles) && reply.out.Summary != "" &&
			received["src/main.tsx"] != "" && received["src/App.tsx"] != ""
		// Unconditional entrypoint invariant (A3): on every path where newReactFiles thinks it finished,
		// ensure required entrypoints src/main.tsx and src/App.tsx exist. If either is missing, add it
		// to pending so a targeted continuation turn runs (up to maxReactResumes) while preserving all
		// already-received closed files.
		if len(received) > 0 && (reply.err == nil || summaryOnly || errors.Is(reply.err, extract.ErrNoFiles)) {
			for _, entry := range []string{"src/main.tsx", "src/App.tsx"} {
				if received[entry] == "" {
					pending[entry] = true
				}
			}
		}
		if len(pending) > 0 && (reply.err == nil || summaryOnly || errors.Is(reply.err, extract.ErrNoFiles)) {
			summaryOnly = false
			reply.err = &codingResponseError{"truncation", artifactError(fmt.Errorf("%w：%s", extract.ErrTruncated, strings.Join(sortedPaths(pending), "、")))}
		}
		if reply.err == nil || errors.Is(reply.err, extract.ErrTruncated) || (!hasDisallowedOps && len(closed) > 0) {
			reply.report(received, func(path string) bool { return closed[path] })
		} else {
			reply.report(nil, nil)
		}
		// An interrupted summary may leave only a summary to emit on continuation.
		if reply.err == nil || summaryOnly {
			if len(received) > extract.MaxFilesPerOutput {
				return nil, "", &codingResponseError{"parse_error", artifactError(fmt.Errorf("一次最多操作 %d 个文件", extract.MaxFilesPerOutput))}
			}
			conversation.req.Messages, conversation.raw = history, reply.raw
			files, err := materialize()
			return files, reply.out.Summary, err
		}
		if !errors.Is(reply.err, extract.ErrTruncated) || resumeCount >= maxReactResumes || r.ctx.Err() != nil {
			var partial map[string]string
			if !hasDisallowedOps && len(received) > 0 && len(received) <= extract.MaxFilesPerOutput {
				if files, err := materialize(); err == nil {
					partial = files
				}
			}
			return partial, reply.out.Summary, reply.err
		}
		r.engineerError("truncation", reply.err, true)
		history = resume(history, reply.out)
		resumeCount++
	}
}

// applyClosedPartial merges only valid, closed <atoms-file> and <atoms-edit> blocks from an
// interrupted or errored patch reply onto base without applying deletes or polluting conversation.
func applyClosedPartial(base map[string]string, out extract.Output) (map[string]string, map[string]bool, bool) {
	if len(out.Files) == 0 && len(out.Edits) == 0 {
		return base, nil, false
	}
	partial := extract.Output{Files: out.Files, Edits: out.Edits}
	files, failures, err := patch.ApplyFilesPartial(base, partial, "patch")
	if err != nil {
		return base, nil, false
	}
	failed := failedEdits(failures)
	applied := make(map[string]bool, len(out.Files)+len(out.Edits))
	for _, f := range out.Files {
		applied[f.Path] = true
	}
	for _, e := range out.Edits {
		if len(failed[e.Path]) == 0 {
			applied[e.Path] = true
		}
	}
	if len(applied) == 0 || maps.Equal(base, files) {
		return base, nil, false
	}
	return files, applied, true
}

func closedPatchText(out extract.Output, applied map[string]bool) string {
	var b strings.Builder
	for _, f := range out.Files {
		if applied[f.Path] {
			fmt.Fprintf(&b, "<atoms-file path=%q>\n%s\n</atoms-file>\n", f.Path, f.Content)
		}
	}
	for _, e := range out.Edits {
		if applied[e.Path] {
			fmt.Fprintf(&b, "<atoms-edit path=%q><atoms-search>%s</atoms-search><atoms-replace>%s</atoms-replace></atoms-edit>\n", e.Path, e.Search, e.Replace)
		}
	}
	return b.String()
}

func (r *run) editReactFiles(conversation *fileConversation, base map[string]string) (map[string]string, string, error) {
	req := conversation.req
	current := maps.Clone(base)
	if current == nil {
		current = make(map[string]string)
	}
	partialApplied := false
	pendingUnclosed := ""
	reply := r.streamFiles(req, "patch", nil)
	if reply.err != nil && errors.Is(reply.err, extract.ErrTruncated) && r.ctx.Err() == nil {
		if merged, applied, changed := applyClosedPartial(current, reply.out); changed {
			current = merged
			partialApplied = true
			pendingUnclosed = reply.out.UnclosedFile
			reply.report(current, func(path string) bool { return applied[path] })
			instruction := "上次补丁输出中断。已完整应用：" + strings.Join(sortedPaths(applied), "、") + "。仅继续输出尚未完成的修改"
			if pendingUnclosed != "" {
				instruction += "（待补全：" + pendingUnclosed + "）"
			}
			instruction += "，最后输出总结。"
			req.Messages = followUp(req.Messages, closedPatchText(reply.out, applied), instruction)
		} else {
			reply.report(nil, nil)
		}
		r.engineerError("truncation", reply.err, true)
		reply = r.streamFiles(req, "patch", nil)
	}
	if reply.err != nil {
		if partialApplied && errors.Is(reply.err, extract.ErrNoFiles) && reply.out.Summary != "" && pendingUnclosed == "" {
			reply.report(nil, nil)
			conversation.req.Messages, conversation.raw = req.Messages, reply.raw
			return current, reply.out.Summary, nil
		}
		if r.ctx.Err() == nil {
			if merged, applied, changed := applyClosedPartial(current, reply.out); changed {
				current = merged
				partialApplied = true
				reply.report(current, func(path string) bool { return applied[path] })
			} else {
				reply.report(nil, nil)
			}
		} else {
			reply.report(nil, nil)
		}
		if partialApplied {
			return current, "", reply.err
		}
		return nil, "", reply.err
	}
	conversation.req.Messages, conversation.raw = req.Messages, reply.raw
	files, failures, err := patch.ApplyFilesPartial(current, reply.out, "patch")
	if err != nil {
		reply.report(nil, nil)
		if partialApplied {
			return current, "", artifactError(err)
		}
		return nil, "", artifactError(err)
	}
	failed := failedEdits(failures)
	reply.report(files, func(path string) bool { return len(failed[path]) == 0 })
	summary := reply.out.Summary
	if len(failures) == 0 || r.ctx.Err() != nil {
		return files, summary, r.ctx.Err()
	}
	r.engineerError("patch_mismatch", failures[0], true)
	req.Messages = followUp(req.Messages, reply.raw, retryBrief(reply.out.Edits, failures))
	retry := r.streamFiles(req, "patch", nil)
	if retry.err == nil {
		conversation.req.Messages, conversation.raw = req.Messages, retry.raw
		var accepted map[string]bool
		files, accepted = retryFailedEdits(files, reply.out.Edits, failed, retry.out)
		retry.report(files, func(path string) bool { return accepted[path] })
		if retry.out.Summary != "" {
			summary = retry.out.Summary
		}
	} else {
		var accepted map[string]bool
		if r.ctx.Err() == nil && (len(retry.out.Files) > 0 || len(retry.out.Edits) > 0) {
			files, accepted = retryFailedEdits(files, reply.out.Edits, failed, extract.Output{Files: retry.out.Files, Edits: retry.out.Edits})
		}
		if len(accepted) > 0 {
			retry.report(files, func(path string) bool { return accepted[path] })
		} else {
			retry.report(nil, nil)
		}
	}
	if len(failed) == 0 || r.ctx.Err() != nil {
		return files, summary, r.ctx.Err()
	}

	if retry.err != nil {
		r.engineerError(retry.err.kind, retry.err, true)
	} else {
		r.engineerError("patch_mismatch", errors.New("定向补丁仍有未解决的文件"), true)
	}
	paths := sortedPaths(failed)
	retryPrev := retry.raw
	if retry.err != nil {
		retryPrev = ""
	}
	req.Messages = followUp(req.Messages, retryPrev, rewriteBrief(files, paths))
	rewrite := r.streamFiles(req, "patch", nil)
	if rewrite.err != nil {
		accepted := make(map[string]bool, len(paths))
		if r.ctx.Err() == nil {
			for _, file := range rewrite.out.Files {
				if _, pending := failed[file.Path]; !pending {
					continue
				}
				updated, _, applyErr := patch.ApplyFilesPartial(files, extract.Output{Files: []extract.File{file}}, "patch")
				if applyErr != nil {
					continue
				}
				files = updated
				accepted[file.Path] = true
				delete(failed, file.Path)
			}
		}
		if len(accepted) > 0 {
			rewrite.report(files, func(path string) bool { return accepted[path] })
		} else {
			rewrite.report(nil, nil)
		}
		if len(failed) == 0 {
			return files, summary, nil
		}
		return files, summary, rewrite.err
	}
	conversation.req.Messages, conversation.raw = req.Messages, rewrite.raw
	accepted := make(map[string]bool, len(paths))
	for _, file := range rewrite.out.Files {
		if _, pending := failed[file.Path]; !pending {
			continue
		}
		files, _, err = patch.ApplyFilesPartial(files, extract.Output{Files: []extract.File{file}}, "patch")
		if err != nil {
			continue
		}
		accepted[file.Path] = true
		delete(failed, file.Path)
	}
	rewrite.report(files, func(path string) bool { return accepted[path] })
	if len(failed) > 0 {
		return files, summary, artifactError(fmt.Errorf("定向整写未修复 %s", strings.Join(sortedPaths(failed), "、")))
	}
	if rewrite.out.Summary != "" {
		summary = rewrite.out.Summary
	}
	return files, summary, nil
}

func followUp(messages []llm.Message, previous, instruction string) []llm.Message {
	next := slices.Clone(messages)
	if previous != "" {
		next = append(next, llm.Message{Role: "assistant", Content: previous})
	}
	return append(next, llm.Message{Role: "user", Content: instruction})
}

func failedEdits(failures []patch.EditFailure) map[string][]int {
	failed := make(map[string][]int)
	for _, failure := range failures {
		failed[failure.Path] = append(failed[failure.Path], failure.Index)
	}
	return failed
}

func retryBrief(edits []extract.Edit, failures []patch.EditFailure) string {
	var brief strings.Builder
	brief.WriteString("只修正以下失败的补丁。按每个文件的列出顺序，为每个失败补丁输出一个修正后的 <atoms-edit>，或为该失败文件输出一个完整 <atoms-file>。同文件中未列出的补丁会保留。不要输出其他文件或删除操作。\n")
	for _, failure := range failures {
		edit := edits[failure.Index]
		fmt.Fprintf(&brief, "<failed_edit path=%q>\n%s\n<atoms-search>%s</atoms-search>\n<atoms-replace>%s</atoms-replace>\n<nearest>\n%s\n</nearest>\n</failed_edit>\n",
			failure.Path, failure.Reason, edit.Search, edit.Replace, failure.Nearest)
	}
	return brief.String()
}

// Retry replaces only the failed hunks, and replays their file's other hunks
// against the same base. A full-file response supersedes all hunks for that file.
func retryFailedEdits(files map[string]string, original []extract.Edit, failed map[string][]int, retry extract.Output) (map[string]string, map[string]bool) {
	replacements := make(map[string][]extract.Edit)
	rewrites := make(map[string]extract.File)
	originals := make(map[string][]int)
	for index, edit := range original {
		if _, pending := failed[edit.Path]; pending {
			originals[edit.Path] = append(originals[edit.Path], index)
		}
	}
	for _, edit := range retry.Edits {
		replacements[edit.Path] = append(replacements[edit.Path], edit)
	}
	for _, file := range retry.Files {
		rewrites[file.Path] = file
	}
	accepted := make(map[string]bool)
	for _, path := range sortedPaths(failed) {
		indices := failed[path]
		var out extract.Output
		switch {
		case rewrites[path].Path != "":
			out.Files = []extract.File{rewrites[path]}
		case len(replacements[path]) == len(indices):
			next := 0
			for _, i := range originals[path] {
				edit := original[i]
				if next < len(indices) && indices[next] == i {
					edit = replacements[path][next]
					next++
				}
				out.Edits = append(out.Edits, edit)
			}
		default:
			continue
		}
		updated, failures, err := patch.ApplyFilesPartial(files, out, "patch")
		if err == nil && len(failures) == 0 {
			files = updated
			accepted[path] = true
			delete(failed, path)
		}
	}
	return files, accepted
}

func rewriteBrief(files map[string]string, paths []string) string {
	var brief strings.Builder
	brief.WriteString("只为以下仍待修复的路径各输出一个完整 <atoms-file> 块，包含该文件原始任务和失败补丁所需的全部修改。不要输出其他路径、补丁或删除操作。\n")
	for _, path := range paths {
		fmt.Fprintf(&brief, "<file path=%q>\n%s\n</file>\n", path, files[path])
	}
	return brief.String()
}

func isBlockingStaticIssue(issue engine.Issue) bool {
	return issue.Rule != "S4"
}

func blockingStaticIssues(issues []engine.Issue) []engine.Issue {
	var blocking []engine.Issue
	for _, issue := range issues {
		if isBlockingStaticIssue(issue) {
			blocking = append(blocking, issue)
		}
	}
	return blocking
}

func hasBlockingStaticIssues(issues []engine.Issue) bool {
	for _, issue := range issues {
		if isBlockingStaticIssue(issue) {
			return true
		}
	}
	return false
}

// compileFix appends one diagnostics-only request to the engineer conversation.
// File changes that applied successfully are kept even if another file fails or truncates.
func (r *run) compileFix(c *candidate, conversation *fileConversation, round int) (changed bool, err error) {
	changed, _, err = r.compileFixDetailed(c, conversation, round, round < maxCompileFixes, round < maxCompileFixes)
	return changed, err
}

func (r *run) compileFixDetailed(c *candidate, conversation *fileConversation, round int, canRetryModel, canRetryTransport bool) (changed bool, transportErr bool, err error) {
	err = r.stage("compile_fix", "engineer", round, func() (bool, error) {
		// Two-tier diagnostics (A5): when blocking compile errors exist (S1/S2/S3/S5),
		// send ONLY blocking issues so the model isn't flooded with S4 testid complaints.
		issues := blockingStaticIssues(c.report.Issues)
		if len(issues) == 0 {
			issues = c.report.Issues
		}
		var diagnostics strings.Builder
		diagnostics.WriteString("<diagnostics>\n")
		filesWithIssues := make(map[string]bool)
		for _, issue := range issues {
			file := issue.File
			if file == "" {
				file = "project"
			} else {
				filesWithIssues[file] = true
			}
			fmt.Fprintf(&diagnostics, "%s:%d: %s\n", file, issue.Line, issue.Message)
		}
		diagnostics.WriteString("</diagnostics>")
		r.custom("engineer", "compile_fix", fields{"round": round, "attempt": c.attempt, "diagnostics": issues, "files": sortedPaths(filesWithIssues)})
		req := conversation.req
		req.Messages = followUp(req.Messages, conversation.raw, diagnostics.String())
		// Active streams are guarded by idleTimeout; allow ample wall-clock room for large repairs.
		req.Timeout = compileFixRequestTimeout
		req.MaxTokens = 24000
		started := time.Now()
		r.emit(events.SubagentStarted, "engineer", fields{"prompt_version": r.eng.EngineerPrompt().Version, "model": req.Model})
		reply := r.streamFiles(req, "patch", nil)
		if reply.err != nil {
			transportErr = reply.err.kind == "truncation" || reply.err.kind == "llm_error"
			// Monotonic retention (A1): salvage any valid closed files/edits before the truncation/timeout
			// into c.src.Files without polluting conversation history with the truncated raw text.
			if r.ctx.Err() == nil {
				if merged, applied, partialChanged := applyClosedPartial(c.src.Files, reply.out); partialChanged {
					c.src.Files = merged
					changed = true
					reply.report(merged, func(path string) bool { return applied[path] })
				} else {
					reply.report(nil, nil)
				}
			} else {
				reply.report(nil, nil)
			}
			willRetry := canRetryModel
			if transportErr {
				willRetry = canRetryTransport
			}
			r.engineerError(reply.err.kind, reply.err, willRetry)
			return false, nil
		}
		conversation.req.Messages, conversation.raw = req.Messages, reply.raw
		files, failures, err := patch.ApplyFilesPartial(c.src.Files, reply.out, "patch")
		if err != nil {
			reply.report(nil, nil)
			r.engineerError("patch_mismatch", err, canRetryModel)
			return false, nil
		}
		failed := failedEdits(failures)
		reply.report(files, func(path string) bool { return len(failed[path]) == 0 })
		changed = !maps.Equal(c.src.Files, files)
		if changed {
			c.src.Files = files
		}
		switch {
		case len(failures) != 0:
			r.engineerError("patch_mismatch", failures[0], canRetryModel)
		case !changed:
			r.engineerError("patch_mismatch", errors.New("补丁未修改文件"), canRetryModel)
		default:
			r.emit(events.SubagentFinished, "engineer", fields{"ms": int(time.Since(started).Milliseconds()), "summary": agents.Limit(reply.out.Summary, 200)})
		}
		return changed && len(failures) == 0, nil
	})
	return changed, transportErr, err
}
