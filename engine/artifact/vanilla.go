package artifact

import (
	"context"
	"fmt"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/extract"
	"appkitchen/engine/verifier/static"
	"appkitchen/harness"
)

type VanillaEngine struct {
	planner, engineer agents.Prompt
}

func (VanillaEngine) Name() string                    { return engine.EngineVanilla }
func (e VanillaEngine) EngineerPrompt() agents.Prompt { return e.engineer }
func (e VanillaEngine) PlannerPrompt() agents.Prompt  { return e.planner }
func (VanillaEngine) ParserOptions() extract.Options  { return extract.Options{} }

func (VanillaEngine) DefaultMode(route string, hasBase bool) string {
	if route == "small_edit" || (route == "repair" && hasBase) {
		return "patch"
	}
	return "full"
}

func (e VanillaEngine) CheckStatic(ctx context.Context, src Source, spec engine.Spec) ([]engine.Issue, *Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	html := src.Files[IndexHTML]
	return static.Check(html, spec.TestIDs), document(html), nil
}

func (e VanillaEngine) Render(ctx context.Context, src Source, target Target) (*Document, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	html := src.Files[IndexHTML]
	switch target {
	case TargetVerify:
		// The existing checker injects the harness into raw verification HTML.
	case TargetPreview, TargetPublish:
		var err error
		html, _, _, _, err = harness.InjectFor(html, e.Name())
		if err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unknown artifact target %q", target)
	}
	return document(html), nil
}

func (VanillaEngine) MapError(*Document, *engine.ProbeError) {}
