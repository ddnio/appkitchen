// Package artifact adapts the supported source formats to the build pipeline.
package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"slices"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/bundle"
	"appkitchen/engine/design"
	"appkitchen/engine/extract"
)

const IndexHTML = "index.html"

type Source struct {
	Engine string
	Files  map[string]string
	// Theme is rendered into the compiled stylesheet. Nil keeps the kit default.
	Theme *engine.ThemeSpec
}

// ThemeCSS is the extra stylesheet this source compiles with.
func (s Source) ThemeCSS() string { return design.RenderExtraCSS(s.Theme) }

func (s Source) Hash() string {
	paths := make([]string, 0, len(s.Files))
	for path := range s.Files {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	hash := sha256.New()
	for _, path := range paths {
		io.WriteString(hash, path)
		hash.Write([]byte{0})
		io.WriteString(hash, s.Files[path])
	}
	// Unthemed sources keep their historical hash.
	if css := s.ThemeCSS(); css != "" {
		io.WriteString(hash, "\x00theme\x00")
		io.WriteString(hash, css)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

type Target string

const (
	TargetVerify  Target = "verify"
	TargetPreview Target = "preview"
	TargetPublish Target = "publish"
)

type Document struct {
	HTML         string
	Hash         string // SHA-256 of the rendered HTML.
	SourceMap    []byte
	JSLineOffset int
	Timings      *engine.CompileMS
}

func document(html string) *Document {
	digest := sha256.Sum256([]byte(html))
	return &Document{HTML: html, Hash: hex.EncodeToString(digest[:])}
}

type Engine interface {
	Name() string
	EngineerPrompt() agents.Prompt
	PlannerPrompt() agents.Prompt
	DefaultMode(route string, hasBase bool) string
	ParserOptions() extract.Options
	CheckStatic(ctx context.Context, src Source, spec engine.Spec) ([]engine.Issue, *Document, error)
	Render(ctx context.Context, src Source, target Target) (*Document, error)
	MapError(doc *Document, e *engine.ProbeError)
}

type Registry map[string]Engine

func NewRegistry(compiler bundle.Builder, prompts agents.PromptSet) Registry {
	prompts = prompts.WithDefaults()
	vanilla := VanillaEngine{planner: prompts.Planner, engineer: prompts.Engineer}
	react := ReactEngine{compiler: compiler, planner: prompts.ReactPlanner, engineer: prompts.ReactEngineer}
	return Registry{vanilla.Name(): vanilla, react.Name(): react}
}
