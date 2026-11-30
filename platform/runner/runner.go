// Package runner schedules project turns and delivers their persisted event streams.
package runner

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
)

type Builder interface {
	RunTurn(ctx context.Context, in orchestrator.RunInput) (orchestrator.RunResult, error)
}

type Store interface {
	engine.Store
	BeginRun(events.Event, time.Time) (bool, error)
	FinishRun(events.Event) error
	// CommitRunVersion saves the version and the run's commit marker atomically, only while
	// the run still owns the project.
	CommitRunVersion(projectID, runID string, v engine.Version) (int, error)
	RecoverRuns() error
	ListEventsAfter(projectID string, afterSeq int64) ([]events.Event, error)
}

type quotaStore interface {
	BeginRunEventWithQuota(e events.Event, started time.Time, q *engine.RunQuotaCheck) (bool, error)
	FinishRunWithUsage(projectID, runID string, version int, ev events.Event, settlement *engine.RunUsageSettlement) error
	SettleRunUsage(s engine.RunUsageSettlement) error
	AddRunUsage(runID string, tokensIn, tokensOut, imageCount int, costUSDMicros int64, pricing *llm.PricingTable) error
}

var (
	ErrRunActive = errors.New("项目已有进行中的运行")
	ErrClosed    = errors.New("运行调度器已关闭")
)

type ActiveRun struct {
	RunID     string    `json:"run_id"`
	Status    string    `json:"status"`
	StartedAt time.Time `json:"started_at"`
}

type Runner struct {
	store   Store
	builder Builder

	ctx    context.Context
	cancel context.CancelFunc
	// mu guards only the in-memory maps below and is never held across a store call.
	mu     sync.Mutex
	wg     sync.WaitGroup
	active map[string]*turn
	subs   map[string]map[*Subscription]struct{}
	// locks admit one start, stop, finish or idle mutation per project at a time, so a slow
	// project never blocks unrelated ones.
	locks map[string]*projectLock

	visualsCfg  *PlanVisualsConfig
	visuals     map[string]*visualTask
	visualTasks map[string]map[*visualTask]struct{}
	imageSem    chan struct{}
	pricing     *llm.PricingTable
	provider    *llm.Provider
}

// SetProvider attaches an atomically-swappable LLM/image/pricing provider to the runner.
func (r *Runner) SetProvider(p *llm.Provider) {
	r.mu.Lock()
	r.provider = p
	r.mu.Unlock()
}

func (r *Runner) getProvider() *llm.Provider {
	r.mu.Lock()
	p := r.provider
	r.mu.Unlock()
	return p
}

// SetPricing configures the pricing table used to price run and visual usage.
func (r *Runner) SetPricing(p *llm.PricingTable) {
	r.mu.Lock()
	r.pricing = p
	r.mu.Unlock()
}

func (r *Runner) getPricing() *llm.PricingTable {
	r.mu.Lock()
	p := r.pricing
	prov := r.provider
	r.mu.Unlock()
	if prov != nil {
		return prov.Pricing()
	}
	if p == nil {
		return llm.DefaultPricingTable()
	}
	return p
}

type projectLock struct {
	mu   sync.Mutex
	refs int // Guarded by Runner.mu; the entry is dropped when no caller holds or waits.
}

type turn struct {
	ActiveRun
	runner       *Runner
	projectID    string
	ctx          context.Context
	cancel       context.CancelFunc
	mu           sync.Mutex
	terminal     *events.Event
	tracker      *llm.UsageTracker
	hasQuota     bool
	providerSnap *llm.ProviderSnapshot

	commitMu    sync.Mutex
	builderDone bool
	committed   int // Version committed by this run; guarded by commitMu.
}

func New(store Store, builder Builder) (*Runner, error) {
	if store == nil || builder == nil {
		return nil, errors.New("运行调度器需要 Store 和 Builder")
	}
	if err := store.RecoverRuns(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Runner{
		store: store, builder: builder, ctx: ctx, cancel: cancel,
		active: make(map[string]*turn), subs: make(map[string]map[*Subscription]struct{}),
		locks: make(map[string]*projectLock), visuals: make(map[string]*visualTask),
		visualTasks: make(map[string]map[*visualTask]struct{}),
		imageSem:    make(chan struct{}, maxConcurrentImageGen),
	}, nil
}

// lockProject serializes admission for one project and returns its unlock function.
func (r *Runner) lockProject(projectID string) func() {
	r.mu.Lock()
	l := r.locks[projectID]
	if l == nil {
		l = &projectLock{}
		r.locks[projectID] = l
	}
	l.refs++
	r.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		r.mu.Lock()
		if l.refs--; l.refs == 0 {
			delete(r.locks, projectID)
		}
		r.mu.Unlock()
	}
}

func (r *Runner) isActive(projectID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.active[projectID] != nil
}

type turnKey struct{}

func (r *Runner) Start(in orchestrator.RunInput) (ActiveRun, error) {
	unlock := r.lockProject(in.ProjectID)
	defer unlock()
	if in.Source == "plan_approve" && in.PlanRunID != "" {
		state, err := r.store.LoadState(in.ProjectID)
		if err != nil {
			return ActiveRun{}, err
		}
		if !state.PendingPlan.MatchesRun(in.PlanRunID) {
			return ActiveRun{}, engine.ErrPlanStale
		}
	}
	if r.isActive(in.ProjectID) {
		return ActiveRun{}, ErrRunActive
	}
	if r.ctx.Err() != nil {
		return ActiveRun{}, ErrClosed
	}
	if in.Source == "" {
		in.Source = "chat"
	}
	var id [12]byte
	if _, err := rand.Read(id[:]); err != nil {
		return ActiveRun{}, err
	}
	info := ActiveRun{"run_" + hex.EncodeToString(id[:]), "running", time.Now().UTC()}
	var provSnap *llm.ProviderSnapshot
	if prov := r.getProvider(); prov != nil {
		provSnap = prov.Current()
	}
	ctx, cancel := context.WithCancel(r.ctx)
	t := &turn{ActiveRun: info, runner: r, projectID: in.ProjectID, ctx: ctx, cancel: cancel, tracker: llm.NewUsageTracker(), providerSnap: provSnap}
	e := t.event(events.RunStarted, map[string]string{"user_message": in.Message, "source": in.Source})
	var started bool
	var err error
	if qs, ok := r.store.(quotaStore); ok && in.Quota != nil {
		t.hasQuota = true
		q := *in.Quota
		if q.Kind == "" {
			q.Kind = in.Source
		}
		if q.Kind == "plan_approve" && q.ParentRunID == "" && in.PlanRunID != "" {
			q.ParentRunID = in.PlanRunID
		}
		started, err = qs.BeginRunEventWithQuota(e, info.StartedAt, &q)
	} else {
		started, err = r.store.BeginRun(e, info.StartedAt)
	}
	if err != nil || !started {
		cancel()
		if err != nil {
			return ActiveRun{}, err
		}
		return ActiveRun{}, ErrRunActive
	}
	r.mu.Lock()
	if r.ctx.Err() != nil {
		// Close began while BeginRun was writing: close the persisted run instead of starting it.
		r.mu.Unlock()
		cancel()
		stopEvent := t.event(events.RunFinished, map[string]string{"status": "stopped"})
		if t.hasQuota {
			if qs, ok := r.store.(quotaStore); ok {
				s := engine.RunUsageSettlement{
					RunID:      t.RunID,
					Outcome:    "stopped",
					DurationMS: time.Since(t.StartedAt).Milliseconds(),
				}
				_ = qs.FinishRunWithUsage(t.projectID, t.RunID, 0, stopEvent, &s)
			} else {
				_ = r.store.FinishRun(stopEvent)
			}
		} else {
			_ = r.store.FinishRun(stopEvent)
		}
		return ActiveRun{}, ErrClosed
	}
	canceledVisual := r.cancelPlanVisualsLocked(in.ProjectID)
	r.active[in.ProjectID] = t
	r.notify(e)
	// Added under mu, which Close takes before canceling, so Close always waits for this run.
	r.wg.Add(1)
	r.mu.Unlock()
	if canceledVisual != nil {
		r.reconcilePendingVisualsLocked(in.ProjectID, canceledVisual.runID, false)
	}
	runCtx := llm.WithUsageTracker(context.WithValue(ctx, turnKey{}, t), t.tracker)
	go r.run(runCtx, t, in)
	return info, nil
}

func (r *Runner) run(ctx context.Context, t *turn, in orchestrator.RunInput) {
	defer r.wg.Done()
	defer t.cancel()
	result, err := r.builder.RunTurn(ctx, in)
	t.commitMu.Lock()
	e := t.completion(ctx, result, err)
	committedVersion := t.committed
	t.builderDone = true
	t.cancel()
	t.commitMu.Unlock()

	pricing := r.getPricing()
	if t.providerSnap != nil && t.providerSnap.Pricing != nil {
		pricing = t.providerSnap.Pricing
	}
	snap := t.tracker.Snapshot(pricing)
	settlement := engine.RunUsageSettlement{
		RunID:            t.RunID,
		Outcome:          eventOutcome(e),
		CommittedVersion: committedVersion,
		TokensIn:         snap.PromptTokens,
		TokensOut:        snap.CompletionTokens,
		ImageCount:       snap.ImageCount,
		CostUSDMicros:    snap.CostUSDMicros,
		Credits:          snap.Credits,
		Model:            snap.PrimaryModel,
		DurationMS:       time.Since(t.StartedAt).Milliseconds(),
	}
	if t.hasQuota && e.Type == events.RunFinished {
		e = withCostPoints(e, settledCostPoints(settlement))
	}
	r.finish(e, t.hasQuota, settlement)
}

func eventOutcome(e events.Event) string {
	if e.Type == events.RunError {
		return "error"
	}
	var payload struct {
		Status string `json:"status"`
	}
	if json.Unmarshal(e.Payload, &payload) == nil && payload.Status != "" {
		return payload.Status
	}
	return "done"
}

func settledCostPoints(u engine.RunUsageSettlement) int {
	switch {
	case u.Outcome == "error" && u.CommittedVersion == 0:
		return 0
	case u.Outcome == "stopped":
		if u.CostUSDMicros == 0 && u.Credits == 0 && u.TokensIn == 0 && u.TokensOut == 0 && u.ImageCount == 0 {
			return 0
		}
	}
	cost := llm.CreditsForUSDMicros(u.CostUSDMicros)
	if cost <= 0 {
		cost = u.Credits
	}
	if cost < 1 {
		cost = 1
	}
	return cost
}

func withCostPoints(e events.Event, costPoints int) events.Event {
	var payload map[string]any
	if len(e.Payload) == 0 || json.Unmarshal(e.Payload, &payload) != nil || payload == nil {
		payload = map[string]any{}
	}
	payload["cost_points"] = costPoints
	if raw, err := json.Marshal(payload); err == nil {
		e.Payload = raw
	}
	return e
}

func (r *Runner) finish(e events.Event, hasQuota bool, settlement engine.RunUsageSettlement) {
	delay := 25 * time.Millisecond
	for attempt := 1; ; attempt++ {
		err := r.persistCompletion(e, hasQuota, settlement)
		if err == nil {
			return
		}
		if attempt == 3 || r.ctx.Err() != nil {
			slog.Error("完成构建状态持久化失败", "project_id", e.ProjectID, "run_id", e.RunID, "error", err)
		}
		// Keep the turn registered until the terminal event commits. If the
		// server closes first, startup recovery owns the persisted active row.
		timer := time.NewTimer(delay)
		select {
		case <-r.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if attempt < 3 {
			delay *= 2
		} else {
			delay = time.Second
		}
	}
}

func (r *Runner) persistCompletion(e events.Event, hasQuota bool, settlement engine.RunUsageSettlement) error {
	unlock := r.lockProject(e.ProjectID)
	defer unlock()
	if hasQuota {
		if qs, ok := r.store.(quotaStore); ok {
			if err := qs.FinishRunWithUsage(e.ProjectID, e.RunID, settlement.CommittedVersion, e, &settlement); err != nil {
				return err
			}
		} else if err := r.store.FinishRun(e); err != nil {
			return err
		}
	} else if err := r.store.FinishRun(e); err != nil {
		return err
	}
	var launchVisuals func()
	if isWaitingUserEvent(e) {
		launchVisuals = r.preparePlanVisuals(e.ProjectID, e.RunID)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.active, e.ProjectID)
	if launchVisuals != nil {
		launchVisuals()
	}
	r.notify(e)
	return nil
}

// completion is called with commitMu held. Once a version is committed the run is done:
// a Stop or failure after the commit point cannot pair that version with a failed terminal state.
func (t *turn) completion(ctx context.Context, result orchestrator.RunResult, err error) events.Event {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.committed > 0 && !t.finishedDone() {
		return t.event(events.RunFinished, map[string]any{"status": "done", "version": t.committed})
	}
	if t.terminal != nil {
		return *t.terminal
	}
	if ctx.Err() != nil {
		return t.event(events.RunFinished, map[string]string{"status": "stopped"})
	}
	if err != nil {
		return t.event(events.RunError, map[string]string{"code": "internal", "message": err.Error()})
	}
	status := result.Status
	if status == "" {
		status = "done"
	}
	payload := map[string]any{"status": status}
	if result.Version > 0 {
		payload["version"] = result.Version
	}
	return t.event(events.RunFinished, payload)
}

// finishedDone reports whether the recorded terminal event is a successful finish. t.mu is held.
func (t *turn) finishedDone() bool {
	if t.terminal == nil || t.terminal.Type != events.RunFinished {
		return false
	}
	var payload struct {
		Status string `json:"status"`
	}
	return json.Unmarshal(t.terminal.Payload, &payload) == nil && payload.Status == "done"
}

func (t *turn) event(kind string, payload any) events.Event {
	raw, _ := json.Marshal(payload)
	return events.Event{
		ProjectID: t.projectID, RunID: t.RunID, TS: time.Now().UTC().Format(time.RFC3339Nano),
		Type: kind, Payload: raw,
	}
}

func (r *Runner) Active(projectID string) *ActiveRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t := r.active[projectID]; t != nil {
		info := t.ActiveRun
		return &info
	}
	return nil
}

func (r *Runner) Stop(projectID string) bool {
	unlock := r.lockProject(projectID)
	defer unlock()
	r.mu.Lock()
	canceledVisual := r.cancelPlanVisualsLocked(projectID)
	t := r.active[projectID]
	r.mu.Unlock()
	visualStopped := false
	if canceledVisual != nil {
		visualStopped = true
		r.reconcilePendingVisualsLocked(projectID, canceledVisual.runID, true)
	}
	if t == nil {
		return visualStopped
	}
	t.commitMu.Lock()
	defer t.commitMu.Unlock()
	if t.builderDone {
		return visualStopped
	}
	t.cancel()
	return true
}

// WhileIdle serializes a platform mutation with the start of the project's next turn.
// Only that project's admission is held while mutate writes.
func (r *Runner) WhileIdle(projectID string, mutate func() error) error {
	unlock := r.lockProject(projectID)
	defer unlock()
	if r.isActive(projectID) {
		return ErrRunActive
	}
	return mutate()
}

func (r *Runner) Close(ctx context.Context) error {
	type canceledVisual struct {
		projectID string
		runID     string
	}
	var canceled []canceledVisual
	r.mu.Lock()
	for id, task := range r.visuals {
		canceled = append(canceled, canceledVisual{projectID: id, runID: task.runID})
		delete(r.visuals, id)
		task.cancel()
	}
	for _, tasks := range r.visualTasks {
		for task := range tasks {
			task.cancel()
		}
	}
	r.cancel()
	r.mu.Unlock()
	done := make(chan struct{})
	go func() {
		r.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		for _, item := range canceled {
			r.reconcilePendingVisuals(item.projectID, item.runID)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
