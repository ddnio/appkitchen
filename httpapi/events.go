package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/design"
	"appkitchen/engine/events"
	"appkitchen/engine/orchestrator"
	"appkitchen/store/sqlitestore"
)

// heartbeatInterval is a variable so tests can shorten it.
var heartbeatInterval = 15 * time.Second

type runRequest struct {
	Message        string             `json:"message"`
	Source         string             `json:"source"`
	Chip           *engine.Suggestion `json:"chip"`
	ClarifyAnswers map[string]int     `json:"clarify_answers"`
	FixError       *engine.ProbeError `json:"fix_error"`
	PlanGate       bool               `json:"plan_gate"`
	AutoPlan       bool               `json:"auto_plan"`
	SkipPlanGate   bool               `json:"skip_plan_gate"`
	EditedFeatures []engine.Feature   `json:"edited_features"`
	ThemePreset    string             `json:"theme_preset"`
	ThemeRadius    string             `json:"theme_radius"`
	ThemeFont      string             `json:"theme_font"`
	ThemeDensity   string             `json:"theme_density"`
	ConceptID      string             `json:"concept_id"`
	PlanRunID      *string            `json:"plan_run_id"`
}

func (p *platform) startRun(w http.ResponseWriter, r *http.Request, project sqlitestore.Project) {
	if !p.requireRunner(w) {
		return
	}
	if p.Provider != nil && !p.Provider.Configured() {
		send(w, http.StatusServiceUnavailable, map[string]string{
			"code":  "llm_unconfigured",
			"error": "模型服务尚未配置，请联系管理员在后台完成配置",
		})
		return
	}
	var in runRequest
	if !object(w, r, &in, true) {
		return
	}
	switch in.Source {
	case "", "chat", "chip", "clarify_answer", "fix", "plan_approve":
	default:
		failure(w, 400, "不支持的运行来源")
		return
	}
	if in.Source != "plan_approve" && (len(in.EditedFeatures) > 0 || in.ThemePreset != "" ||
		in.ThemeRadius != "" || in.ThemeFont != "" || in.ThemeDensity != "" || in.ConceptID != "" || in.PlanRunID != nil) {
		failure(w, 400, "edited_features、theme_*、concept_id 和 plan_run_id 只能用于 plan_approve")
		return
	}
	switch in.ConceptID {
	case "", "c1", "c2", "c3":
	default:
		failure(w, 400, "无效的风格方案")
		return
	}
	var planRunID string
	if in.PlanRunID != nil {
		planRunID = *in.PlanRunID
		if planRunID == "" {
			platformResponse(w, 202, nil, engine.ErrPlanStale)
			return
		}
	}
	if in.ThemePreset != "" && !design.ValidPreset(in.ThemePreset) {
		failure(w, 400, "theme_preset 只能是 "+strings.Join(design.Presets(), "、"))
		return
	}
	if in.ThemeRadius != "" && !slices.Contains(design.Radii, in.ThemeRadius) {
		failure(w, 400, "theme_radius 只能是 "+strings.Join(design.Radii, "、"))
		return
	}
	if in.ThemeFont != "" && !slices.Contains(design.Fonts, in.ThemeFont) {
		failure(w, 400, "theme_font 只能是 "+strings.Join(design.Fonts, "、"))
		return
	}
	if in.ThemeDensity != "" && !slices.Contains(design.Densities, in.ThemeDensity) {
		failure(w, 400, "theme_density 只能是 "+strings.Join(design.Densities, "、"))
		return
	}
	for _, f := range in.EditedFeatures {
		if strings.TrimSpace(f.ID) == "" {
			failure(w, 400, "edited_features 每项都需要 id")
			return
		}
	}
	var quotaCheck *sqlitestore.RunQuotaCheck
	var quotaUser *sqlitestore.User
	if p.QuotaEnabled {
		effectiveQuota := p.effectiveQuotaConfig()
		kind := in.Source
		if kind == "" {
			kind = "chat"
		}
		act, ok := actorFromContext(r.Context())
		if !ok {
			act = p.resolveActor(r)
		}
		if act.user != nil {
			quotaUser = act.user
			quotaCheck = &sqlitestore.RunQuotaCheck{
				Subject:       act.user.ID,
				IsGuest:       false,
				IsAdmin:       act.user.Role == "admin",
				Kind:          kind,
				ParentRunID:   planRunID,
				PersonalLimit: act.user.DailyQuota,
				Policy:        effectiveQuota,
			}
		} else {
			quotaCheck = &sqlitestore.RunQuotaCheck{
				Subject:     p.guestSubject(r),
				IsGuest:     true,
				IsAdmin:     false,
				Kind:        kind,
				ParentRunID: planRunID,
				Policy:      effectiveQuota,
			}
		}
	}
	run, err := p.Runner.Start(orchestrator.RunInput{
		ProjectID: project.ID, Message: in.Message, Source: in.Source, Chip: in.Chip, ClarifyAnswers: in.ClarifyAnswers, FixError: in.FixError,
		PlanGate: in.PlanGate, AutoPlan: in.AutoPlan, SkipPlanGate: in.SkipPlanGate,
		EditedFeatures: in.EditedFeatures, ThemePreset: in.ThemePreset,
		ThemeRadius: in.ThemeRadius, ThemeFont: in.ThemeFont, ThemeDensity: in.ThemeDensity,
		ConceptID: in.ConceptID,
		PlanRunID: planRunID,
		Quota:     quotaCheck,
	})
	switch {
	case errors.Is(err, sqlitestore.ErrQuotaExceeded):
		st, _ := p.quotaStatusForRequest(r, quotaUser)
		send(w, http.StatusTooManyRequests, map[string]any{
			"code":  "quota_exceeded",
			"error": err.Error(),
			"quota": st,
		})
		return
	case errors.Is(err, sqlitestore.ErrTooManyConcurrentRuns):
		send(w, http.StatusTooManyRequests, map[string]string{
			"code":  "too_many_concurrent_runs",
			"error": err.Error(),
		})
		return
	case errors.Is(err, sqlitestore.ErrCapacityExhausted):
		send(w, http.StatusServiceUnavailable, map[string]string{
			"code":  "capacity_exhausted",
			"error": err.Error(),
		})
		return
	case errors.Is(err, sqlitestore.ErrGuestGenerationDisabled):
		send(w, http.StatusForbidden, map[string]string{
			"code":  "login_required",
			"error": err.Error(),
		})
		return
	case errors.Is(err, sqlitestore.ErrClarifyNotPending):
		send(w, http.StatusConflict, map[string]string{
			"code":  "clarify_not_pending",
			"error": err.Error(),
		})
		return
	}
	platformResponse(w, 202, map[string]string{"run_id": run.RunID, "status": run.Status}, err)
}

func (p *platform) stopRun(w http.ResponseWriter, r *http.Request, project sqlitestore.Project) {
	stopped := p.Runner != nil && p.Runner.Stop(project.ID)
	send(w, 200, map[string]bool{"ok": true, "stopped": stopped})
}

func afterSequence(w http.ResponseWriter, r *http.Request, sse bool) (int64, bool) {
	parse := func(value string) (int64, error) {
		if value == "" {
			return 0, nil
		}
		return strconv.ParseInt(value, 10, 64)
	}
	after, err := parse(r.URL.Query().Get("after_seq"))
	if err != nil || after < 0 {
		failure(w, 400, "after_seq 必须为非负整数")
		return 0, false
	}
	if sse {
		last, err := parse(r.Header.Get("Last-Event-ID"))
		if err != nil || last < 0 {
			failure(w, 400, "Last-Event-ID 必须为非负整数")
			return 0, false
		}
		after = max(after, last)
	}
	return after, true
}

func (p *platform) listEvents(w http.ResponseWriter, r *http.Request, project sqlitestore.Project) {
	after, ok := afterSequence(w, r, false)
	if !ok {
		return
	}
	list, err := p.Store.ListEventsAfter(project.ID, after)
	platformResponse(w, 200, map[string]any{"events": list}, err)
}

func (p *platform) streamEvents(w http.ResponseWriter, r *http.Request, project sqlitestore.Project, auth sseAuth) {
	if !p.requireRunner(w) {
		return
	}
	after, ok := afterSequence(w, r, true)
	if !ok {
		return
	}
	sub, err := p.Runner.Subscribe(project.ID, after)
	if err != nil {
		platformResponse(w, 200, nil, err)
		return
	}
	defer sub.Close()
	controller := http.NewResponseController(w)
	deadline := func() error {
		return controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
	}
	if deadline() != nil {
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}

	stillAuthorized := func() bool {
		if auth.viaCookie {
			u, err := p.Store.SessionUser(auth.rawToken)
			if err != nil || u.ID != auth.ownerID {
				return false
			}
		}
		if _, err := p.ownedProject(project.ID, auth.ownerID); err != nil {
			return false
		}
		return true
	}
	flush := func() bool {
		return deadline() == nil && controller.Flush() == nil && controller.SetWriteDeadline(time.Time{}) == nil
	}
	writeBatch := func() bool {
		if !stillAuthorized() {
			return false
		}
		batch, err := sub.Read()
		if err != nil {
			return false
		}
		for _, e := range batch {
			if deadline() != nil || writeEvent(w, e) != nil {
				return false
			}
		}
		return flush()
	}
	if !writeBatch() {
		return
	}
	ticker := time.NewTicker(heartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-sub.Ready():
			if !writeBatch() {
				return
			}
		case <-ticker.C:
			if !stillAuthorized() {
				return
			}
			if deadline() != nil {
				return
			}
			// A named event (not an SSE comment) so EventSource listeners observe it.
			// It carries no id, so Last-Event-ID resumption is unaffected.
			if _, err := io.WriteString(w, "event: heartbeat\ndata: {}\n\n"); err != nil || !flush() {
				return
			}
		}
	}
}

func writeEvent(w io.Writer, e events.Event) error {
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	if e.Seq != 0 {
		_, err := fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", e.Seq, e.Type, data)
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Type, data)
	return err
}
