package engine

import (
	"context"
	"errors"
	"sort"
	"time"

	"appkitchen/engine/events"
)

type TestID struct {
	Desc    string `json:"desc"`
	Dynamic bool   `json:"dynamic"`
}

type Feature struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Desc  string `json:"desc,omitempty"`
}

type Collection struct {
	Collection string `json:"collection"`
	Fields     any    `json:"fields"`
}

type ThemeSpec struct {
	Preset  string `json:"preset,omitempty"`
	Accent  string `json:"accent,omitempty"`
	Radius  string `json:"radius,omitempty"`
	Font    string `json:"font,omitempty"`
	Density string `json:"density,omitempty"`
}

type UI struct {
	Layout    string `json:"layout"`
	Style     string `json:"style"`
	Archetype string `json:"archetype,omitempty"`
	Icon      string `json:"icon,omitempty"`
	Tagline   string `json:"tagline,omitempty"`
}

type Change struct {
	Version int    `json:"version"`
	Route   string `json:"route"`
	Change  string `json:"change"`
}

type Spec struct {
	AppName          string            `json:"app_name"`
	Summary          string            `json:"summary"`
	Features         []Feature         `json:"features"`
	Data             []Collection      `json:"data"`
	TestIDs          map[string]TestID `json:"testids"`
	UI               UI                `json:"ui"`
	Theme            *ThemeSpec        `json:"theme,omitempty"`
	AcceptanceChecks []Check           `json:"acceptance_checks"`
	Changelog        []Change          `json:"changelog,omitempty"`
}

func (s Spec) StaticTestIDs() []string {
	ids := []string{}
	for id, item := range s.TestIDs {
		if !item.Dynamic {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// Step keeps the distinction between missing fields and meaningful zero values.
type Step map[string]any

type Check struct {
	ID    string `json:"id"`
	Desc  string `json:"desc,omitempty"`
	Steps []Step `json:"steps"`
}

type ProbeError struct {
	File   string `json:"file,omitempty"`
	Source string `json:"source,omitempty"`
	Kind   string `json:"kind"`
	Msg    string `json:"msg"`
	Line   int    `json:"line"`
	Col    int    `json:"col"`
}

type Issue struct {
	File    string `json:"file,omitempty"`
	Rule    string `json:"rule"`
	Message string `json:"message"`
	Line    int    `json:"line"`
	Col     int    `json:"col"`
}

type LoadReport struct {
	FirstError     *ProbeError `json:"first_error"`
	ErrorCount     int         `json:"error_count"`
	Blank          bool        `json:"blank"`
	VisibleChars   int         `json:"visible_chars"`
	MissingTestIDs []string    `json:"missing_testids"`
	HarnessError   *string     `json:"harness_error"`
}

type CheckReport struct {
	ID         string      `json:"id"`
	Pass       bool        `json:"pass"`
	FailedStep int         `json:"failed_step"`
	Reason     string      `json:"reason"`
	Error      *ProbeError `json:"error"`
	Excerpt    string      `json:"excerpt"`
}

type LintRect struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
	W float64 `json:"w"`
	H float64 `json:"h"`
}

type LintIssue struct {
	Rule     string    `json:"rule"`
	Severity string    `json:"severity"` // "error" | "warn"
	Viewport string    `json:"viewport"` // "d1280" | "m375"
	Message  string    `json:"message"`
	Selector string    `json:"selector,omitempty"`
	Rect     *LintRect `json:"rect,omitempty"`
}

type Report struct {
	CompileMS   *CompileMS        `json:"compile_ms,omitempty"`
	Load        LoadReport        `json:"load"`
	Checks      []CheckReport     `json:"checks"`
	MS          int               `json:"ms"`
	Issues      []Issue           `json:"issues,omitempty"`
	Lint        []LintIssue       `json:"lint,omitempty"`
	Unverified  bool              `json:"unverified,omitempty"`
	Screenshot  []byte            `json:"-"`
	Screenshots map[string][]byte `json:"-"`
}

func (r Report) PassedChecks() int {
	count := 0
	for _, c := range r.Checks {
		if c.Pass {
			count++
		}
	}
	return count
}

func (r Report) Passed(total int) bool {
	return !r.Unverified && len(r.Issues) == 0 && r.Load.HarnessError == nil &&
		r.Load.FirstError == nil && r.Load.ErrorCount == 0 && !r.Load.Blank &&
		len(r.Load.MissingTestIDs) == 0 && r.PassedChecks() == total && len(r.Checks) == total
}

type VerifyInput struct {
	HTML          string              `json:"html"`
	Engine        string              `json:"engine,omitempty"`
	AppPrefix     string              `json:"app_prefix"`
	StaticTestIDs []string            `json:"static_testids"`
	Checks        []Check             `json:"checks"`
	Seed          map[string][]Record `json:"seed,omitempty"`
	TestIDMode    bool                `json:"testid_mode"`
	Limits        Limits              `json:"limits"`
}

type Limits struct {
	SettleMaxMS  int `json:"settle_max_ms"`
	QuietMS      int `json:"quiet_ms"`
	LocateMS     int `json:"locate_ms"`
	StepSettleMS int `json:"step_settle_ms"`
	CheckMS      int `json:"check_ms"`
}

func DefaultLimits() Limits {
	return Limits{2000, 300, 1000, 1000, 15000}
}

type Checker interface {
	Run(context.Context, VerifyInput) (Report, error)
}

type Question struct {
	ID      string   `json:"id"`
	Text    string   `json:"text"`
	Options []string `json:"options"`
	Default int      `json:"default"`
}

type Clarify struct {
	Questions []Question `json:"questions"`
}

type Route struct {
	Route       string            `json:"route"`
	Reason      string            `json:"reason"`
	Instruction string            `json:"instruction"`
	UserFacing  string            `json:"user_facing"`
	Answer      string            `json:"answer,omitempty"`
	Clarify     *Clarify          `json:"clarify,omitempty"`
	NewTestIDs  map[string]TestID `json:"new_testids,omitempty"`
}

type Suggestion struct {
	Label       string            `json:"label"`
	Route       string            `json:"route"`
	Instruction string            `json:"instruction"`
	NewTestIDs  map[string]TestID `json:"new_testids,omitempty"`
}

type PendingClarify struct {
	RunID           string         `json:"run_id"`
	OriginalMessage string         `json:"original_message"`
	Questions       []Question     `json:"questions"`
	Defaults        map[string]int `json:"defaults"`
	CreatedAt       time.Time      `json:"created_at"`
}

const (
	ConceptsStatusPending = "pending"
	ConceptsStatusReady   = "ready"
	ConceptsStatusFailed  = "failed"

	ConceptImagePending  = "pending"
	ConceptImageReady    = "ready"
	ConceptImageFailed   = "failed"
	ConceptImageDisabled = "disabled"
)

type PlanConcept struct {
	ID             string     `json:"id"`
	Name           string     `json:"name"`
	StyleDirection string     `json:"style_direction"`
	Theme          *ThemeSpec `json:"theme,omitempty"`
	ImagePrompt    string     `json:"-"` // kept internal, never sent to client
	ImageStatus    string     `json:"image_status,omitempty"` // pending|ready|failed|disabled
	ImageURL       string     `json:"image_url,omitempty"`
}

type PendingPlan struct {
	RunID           string        `json:"run_id"`
	OriginalMessage string        `json:"original_message"`
	Route           Route         `json:"route"`
	Spec            Spec          `json:"spec"`
	PlainChecks     []string      `json:"plain_checks"`
	Concepts        []PlanConcept `json:"concepts,omitempty"`
	ConceptsStatus  string        `json:"concepts_status,omitempty"`
	CreatedAt       time.Time     `json:"created_at"`
}

// MatchesRun reports whether id identifies the pending proposal.
func (p *PendingPlan) MatchesRun(id string) bool { return p != nil && p.RunID == id }

var ErrPlanStale = errors.New("计划已更新或失效，请刷新后重试")

type Turn struct {
	RunID       string `json:"run_id"`
	UserMessage string `json:"user_message"`
	Route       string `json:"route"`
	Summary     string `json:"summary"`
}

// Score is ordered lexicographically, with booleans represented by 0 and 1.
type Score [6]int

func (s Score) Better(other Score) bool {
	for index, value := range s {
		if value != other[index] {
			return value > other[index]
		}
	}
	return false
}

type CompileMS struct {
	ESBuild  int64 `json:"esbuild_ms"`
	Tailwind int64 `json:"tailwind_ms"`
	Total    int64 `json:"total_ms,omitempty"`
}

type Version struct {
	Files         map[string]string   `json:"files,omitempty"`
	Seed          map[string][]Record `json:"seed,omitempty"`
	CompileMS     *CompileMS          `json:"compile_ms,omitempty"`
	N             int                 `json:"n"`
	Code          string              `json:"code"`
	Spec          Spec                `json:"spec"`
	Route         string              `json:"route"`
	SourceMessage string              `json:"source_message"`
	Flagged       bool                `json:"flagged"`
	Unverified    bool                `json:"unverified"`
	Score         Score               `json:"score"`
	Report        Report              `json:"report"`
	ParentN       int                 `json:"parent_n"`
	CreatedAt     time.Time           `json:"created_at"`

	// ConsumePlanRunID binds the commit to the pending plan it supersedes.
	ConsumePlanRunID string `json:"-"`
}

type ProjectState struct {
	Engine         string          `json:"engine"`
	ProjectID      string          `json:"project_id"`
	Current        *Version        `json:"current"`
	Spec           Spec            `json:"spec"`
	RecentTurns    []Turn          `json:"recent_turns"`
	PendingClarify *PendingClarify `json:"pending_clarify"`
	PendingPlan    *PendingPlan    `json:"pending_plan,omitempty"`
	ClarifyUsed    bool            `json:"clarify_used"`
}

type PendingPlanStore interface {
	SetPendingPlan(projectID string, pp *PendingPlan) error
}

type PendingPlanUpdater interface {
	UpdatePendingPlan(projectID, runID string, mutate func(*PendingPlan) bool) error
}

type Store interface {
	CreateProject(name string) (string, error)
	LoadState(projectID string) (ProjectState, error)
	SaveVersion(projectID string, v Version) (int, error)
	SaveTurn(projectID string, t Turn) error
	SetPendingClarify(projectID string, pc *PendingClarify) error
	MarkClarifyUsed(projectID string) error
	AppendEvent(events.Event) (int64, error)
}

const (
	EngineVanilla = "vanilla"
	EngineReact   = "react"
)

var ErrInvalidEngine = errors.New("engine 只能是 vanilla 或 react")

func ValidEngine(name string) bool {
	return name == EngineVanilla || name == EngineReact
}

var ErrNotFound = errors.New("not found")
var ErrRecordTooLarge = errors.New("记录不能超过 256KB")

const MaxRecordBytes = 256 * 1024

type Record = map[string]any

type DBStore interface {
	List(app, coll string) ([]Record, error)
	Add(app, coll string, obj Record) (Record, error)
	Update(app, coll, id string, patch Record) (Record, error)
	Remove(app, coll, id string) error
	Batch(ctx context.Context, app string, ops []BatchOp) ([]BatchResult, error)
	DeletePrefix(prefix string) error
}
