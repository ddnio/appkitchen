package artifact

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/bundle"
	"appkitchen/engine/extract"
	"appkitchen/engine/verifier/static"
)

var ErrCompilerUnavailable = errors.New("缺少 React 编译器")

type ReactEngine struct {
	compiler          bundle.Builder
	planner, engineer agents.Prompt
}

func (ReactEngine) Name() string                    { return engine.EngineReact }
func (e ReactEngine) EngineerPrompt() agents.Prompt { return e.engineer }
func (e ReactEngine) PlannerPrompt() agents.Prompt  { return e.planner }
func (ReactEngine) ParserOptions() extract.Options  { return extract.Options{Multi: true} }

func (ReactEngine) DefaultMode(route string, hasBase bool) string {
	if route == "new_app" && !hasBase {
		return "full"
	}
	return "patch"
}

func (e ReactEngine) Ready() error {
	if e.compiler == nil {
		return ErrCompilerUnavailable
	}
	return nil
}

func (e ReactEngine) CheckStatic(ctx context.Context, src Source, spec engine.Spec) ([]engine.Issue, *Document, error) {
	if err := e.Ready(); err != nil {
		return nil, nil, err
	}
	out, issues, err := static.CheckFiles(ctx, themed{e.compiler, src.ThemeCSS()}, src.Files, spec.TestIDs)
	return issues, compiledDocument(out), err
}

func (e ReactEngine) Render(ctx context.Context, src Source, target Target) (*Document, error) {
	if err := e.Ready(); err != nil {
		return nil, err
	}
	mode := bundle.ModeVerify
	switch target {
	case TargetVerify, TargetPreview:
	case TargetPublish:
		mode = bundle.ModePublish
	default:
		return nil, fmt.Errorf("unknown artifact target %q", target)
	}
	out, err := e.compiler.Build(ctx, bundle.BuildInput{Files: src.Files, Mode: mode, ExtraCSS: src.ThemeCSS()})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, errors.New("编译器没有返回结果")
	}
	return compiledDocument(out), nil
}

// themed adds the theme stylesheet to builds made on the engine's behalf.
type themed struct {
	bundle.Builder
	css string
}

func (b themed) Build(ctx context.Context, in bundle.BuildInput) (*bundle.BuildOutput, error) {
	if in.ExtraCSS == "" {
		in.ExtraCSS = b.css
	} else if b.css != "" {
		in.ExtraCSS = b.css + "\n" + in.ExtraCSS
	}
	return b.Builder.Build(ctx, in)
}

func compiledDocument(out *bundle.BuildOutput) *Document {
	if out == nil {
		return nil
	}
	doc := document(out.HTML)
	doc.SourceMap, doc.JSLineOffset = out.SourceMap, out.JSLineOffset
	doc.Timings = &engine.CompileMS{ESBuild: out.ESBuildMS, Tailwind: out.TailwindMS, Total: out.ESBuildMS + out.TailwindMS}
	return doc
}

func (ReactEngine) MapError(doc *Document, e *engine.ProbeError) {
	if e == nil || e.File != "" {
		return
	}
	if doc != nil {
		out := &bundle.BuildOutput{SourceMap: doc.SourceMap, JSLineOffset: doc.JSLineOffset}
		if loc, ok := bundle.MapRuntimeError(out, e.Line, e.Col, e.Source); ok && strings.HasPrefix(loc.File, "src/") {
			e.File, e.Line, e.Col = loc.File, loc.Line, loc.Col
			return
		}
	}
	e.Line, e.Col = 0, 0
	e.Msg += "（位于 React/组件库内部，检查传入的 props 与 hook 调用）"
}
