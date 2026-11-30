package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	_ "image/png"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
)

const (
	ideatorTimeout        = 25 * time.Second
	maxConcurrentImageGen = 2
	conceptJPEGQuality    = 82
	maxConceptImageDim    = 4096
	maxConceptImagePixels = 16_000_000
)

// PlanVisualsConfig configures asynchronous visual concept ideation and image generation
// triggered after a gated plan enters waiting_user.
type PlanVisualsConfig struct {
	Provider  *llm.Provider
	LLM       llm.Client
	Images    llm.ImageClient
	ImagesDir string
	Prompts   agents.PromptSet
}

type visualTask struct {
	runID  string
	cancel context.CancelFunc
	done   chan struct{}
}

type pendingPlanEventUpdater interface {
	UpdatePendingPlanWithEvents(projectID, runID string, mutate func(*engine.PendingPlan) ([]events.Event, bool)) ([]events.Event, error)
}

// EnablePlanVisuals enables (or disables, when neither LLM nor Provider is available)
// non-blocking concept ideation and mood image generation for pending plans.
func (r *Runner) EnablePlanVisuals(cfg PlanVisualsConfig) {
	cfg.Prompts = cfg.Prompts.WithDefaults()
	cfg.ImagesDir = strings.TrimSpace(cfg.ImagesDir)
	r.mu.Lock()
	defer r.mu.Unlock()
	if cfg.LLM == nil && cfg.Provider == nil && r.provider == nil {
		r.visualsCfg = nil
		return
	}
	copyCfg := cfg
	r.visualsCfg = &copyCfg
}

func (r *Runner) getVisualsConfig() *PlanVisualsConfig {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.visualsCfg == nil {
		return nil
	}
	copyCfg := *r.visualsCfg
	return &copyCfg
}

// CancelPlanVisuals cancels and unregisters any active background visuals task for projectID.
func (r *Runner) CancelPlanVisuals(projectID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancelPlanVisualsLocked(projectID)
}

// CancelPlanVisualsAndWait cancels any active visual task for projectID and waits until all
// visual goroutines for projectID have exited. Callers MUST NOT hold lockProject(projectID).
func (r *Runner) CancelPlanVisualsAndWait(projectID string) {
	r.mu.Lock()
	r.cancelPlanVisualsLocked(projectID)
	var doneChans []<-chan struct{}
	for task := range r.visualTasks[projectID] {
		task.cancel()
		doneChans = append(doneChans, task.done)
	}
	r.mu.Unlock()
	for _, ch := range doneChans {
		<-ch
	}
}

func (r *Runner) cancelPlanVisualsLocked(projectID string) *visualTask {
	task := r.visuals[projectID]
	if task != nil {
		delete(r.visuals, projectID)
		task.cancel()
	}
	return task
}

// RemoveProjectVisuals deletes all persisted concept images for projectID.
func RemoveProjectVisuals(imagesDir, projectID string) error {
	imagesDir = strings.TrimSpace(imagesDir)
	projectID = strings.TrimSpace(projectID)
	if imagesDir == "" || !isSafePathSegment(projectID) {
		return nil
	}
	return os.RemoveAll(filepath.Join(imagesDir, projectID))
}

func isSafePathSegment(seg string) bool {
	return seg != "" && seg != "." && seg != ".." && !strings.ContainsAny(seg, `/\`)
}

func cleanupSupersededVisuals(imagesDir, projectID, keepRunID string) {
	imagesDir = strings.TrimSpace(imagesDir)
	projectID = strings.TrimSpace(projectID)
	keepRunID = strings.TrimSpace(keepRunID)
	if imagesDir == "" || !isSafePathSegment(projectID) || !isSafePathSegment(keepRunID) {
		return
	}
	projectDir := filepath.Join(imagesDir, projectID)
	entries, err := os.ReadDir(projectDir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("读取旧概念图目录失败", "project_id", projectID, "error", err)
		}
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == keepRunID {
			continue
		}
		if err := os.RemoveAll(filepath.Join(projectDir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("清理过期概念图目录失败", "project_id", projectID, "dir", name, "error", err)
		}
	}
}

func (r *Runner) cleanupConsumedPlanVisuals(projectID string) {
	cfg := r.getVisualsConfig()
	if cfg == nil || cfg.ImagesDir == "" {
		return
	}
	r.CancelPlanVisualsAndWait(projectID)
	if err := RemoveProjectVisuals(cfg.ImagesDir, projectID); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("清理已消费计划概念图失败", "project_id", projectID, "error", err)
	}
}

func isWaitingUserEvent(e events.Event) bool {
	if e.Type != events.RunFinished {
		return false
	}
	var payload struct {
		Status string `json:"status"`
	}
	return json.Unmarshal(e.Payload, &payload) == nil && payload.Status == "waiting_user"
}

// preparePlanVisuals runs under lockProject (WITHOUT r.mu held). If the finished waiting_user
// run owns an unpopulated PendingPlan and plan visuals are enabled, it atomically marks
// ConceptsStatus="pending" and returns a closure to register and start the goroutine under r.mu.
func (r *Runner) preparePlanVisuals(projectID, planRunID string) func() {
	cfg := r.getVisualsConfig()
	if cfg == nil {
		return nil
	}
	prov := cfg.Provider
	if prov == nil {
		prov = r.getProvider()
	}
	var provSnap *llm.ProviderSnapshot
	if prov != nil {
		provSnap = prov.Current()
		if provSnap == nil || provSnap.Chat == nil {
			return nil
		}
		cfg.LLM = provSnap.Chat
		cfg.Images = provSnap.Image
	}
	if cfg.LLM == nil {
		return nil
	}
	if _, ok := r.store.(engine.PendingPlanUpdater); !ok {
		return nil
	}
	state, err := r.store.LoadState(projectID)
	if err != nil || !state.PendingPlan.MatchesRun(planRunID) || len(state.PendingPlan.Concepts) > 0 {
		return nil
	}
	err = r.updatePendingPlan(projectID, planRunID, func(pp *engine.PendingPlan) bool {
		if len(pp.Concepts) > 0 {
			return false
		}
		if pp.ConceptsStatus == "pending" {
			return false
		}
		pp.ConceptsStatus = "pending"
		return true
	})
	if err != nil {
		return nil
	}
	spec := state.PendingPlan.Spec
	originalMessage := state.PendingPlan.OriginalMessage
	return func() {
		if r.ctx.Err() != nil {
			return
		}
		r.cancelPlanVisualsLocked(projectID)
		visCtx, visCancel := context.WithCancel(r.ctx)
		task := &visualTask{runID: planRunID, cancel: visCancel, done: make(chan struct{})}
		r.visuals[projectID] = task
		if r.visualTasks[projectID] == nil {
			r.visualTasks[projectID] = make(map[*visualTask]struct{})
		}
		r.visualTasks[projectID][task] = struct{}{}
		r.wg.Add(1)
		go r.runPlanVisuals(visCtx, task, *cfg, provSnap, projectID, planRunID, spec, originalMessage)
	}
}

func (r *Runner) updatePendingPlan(projectID, runID string, mutate func(*engine.PendingPlan) bool) error {
	updater, ok := r.store.(engine.PendingPlanUpdater)
	if !ok {
		return errors.New("存储不支持原子更新待确认计划")
	}
	return updater.UpdatePendingPlan(projectID, runID, mutate)
}

func makeCustomEvent(projectID, runID, ts, agent, name string, value any) (events.Event, error) {
	payload, err := json.Marshal(map[string]any{"name": name, "value": value})
	if err != nil {
		return events.Event{}, err
	}
	return events.Event{
		ProjectID: projectID,
		RunID:     runID,
		TS:        ts,
		Type:      events.Custom,
		Agent:     agent,
		Payload:   payload,
	}, nil
}

// commitVisualTransition serializes a visual state update and its SSE event(s) under
// lockProject(projectID), checking ctx.Err() == nil inside the lock so a canceled task
// can never write or broadcast stale state after Start/Stop/Close.
func (r *Runner) commitVisualTransition(ctx context.Context, projectID, runID string, mutate func(*engine.PendingPlan) ([]events.Event, bool)) (bool, error) {
	unlock := r.lockProject(projectID)
	defer unlock()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return r.updatePendingPlanAndBroadcastLocked(projectID, runID, mutate)
}

func (r *Runner) updatePendingPlanAndBroadcastLocked(projectID, runID string, mutate func(*engine.PendingPlan) ([]events.Event, bool)) (bool, error) {
	if atomicUpdater, ok := r.store.(pendingPlanEventUpdater); ok {
		var didChange bool
		persisted, err := atomicUpdater.UpdatePendingPlanWithEvents(projectID, runID, func(pp *engine.PendingPlan) ([]events.Event, bool) {
			evts, changed := mutate(pp)
			didChange = changed
			return evts, changed
		})
		if err != nil {
			return false, err
		}
		if len(persisted) > 0 {
			r.mu.Lock()
			for _, e := range persisted {
				r.notify(e)
			}
			r.mu.Unlock()
		}
		return didChange, nil
	}
	var toEmit []events.Event
	var didChange bool
	if err := r.updatePendingPlan(projectID, runID, func(pp *engine.PendingPlan) bool {
		evts, changed := mutate(pp)
		if !changed {
			return false
		}
		didChange = true
		toEmit = evts
		return true
	}); err != nil {
		return false, err
	}
	for _, e := range toEmit {
		seq, err := r.store.AppendEvent(e)
		if err != nil {
			return didChange, err
		}
		e.Seq = seq
		r.mu.Lock()
		r.notify(e)
		r.mu.Unlock()
	}
	return didChange, nil
}

// reconcilePendingVisuals flips any remaining "pending" concepts_status or image_status
// on projectID/runID to "failed" without emitting SSE events (used on Close).
func (r *Runner) reconcilePendingVisuals(projectID, runID string) {
	unlock := r.lockProject(projectID)
	defer unlock()
	r.reconcilePendingVisualsLocked(projectID, runID, false)
}

// reconcilePendingVisualsLocked must be called while holding lockProject(projectID).
func (r *Runner) reconcilePendingVisualsLocked(projectID, runID string, emitEvents bool) {
	if _, ok := r.store.(engine.PendingPlanUpdater); !ok {
		return
	}
	_, err := r.updatePendingPlanAndBroadcastLocked(projectID, runID, func(pp *engine.PendingPlan) ([]events.Event, bool) {
		nowTS := time.Now().UTC().Format(time.RFC3339Nano)
		changed := false
		var evts []events.Event
		if pp.ConceptsStatus == "pending" {
			pp.ConceptsStatus = "failed"
			changed = true
			if emitEvents {
				if e, err := makeCustomEvent(projectID, runID, nowTS, "planner", "concepts_failed", map[string]any{
					"plan_run_id": runID,
				}); err == nil {
					evts = append(evts, e)
				}
			}
		}
		for i := range pp.Concepts {
			if pp.Concepts[i].ImageStatus == "pending" {
				pp.Concepts[i].ImageStatus = "failed"
				changed = true
				if emitEvents {
					if e, err := makeCustomEvent(projectID, runID, nowTS, "planner", "concept_image_failed", map[string]any{
						"plan_run_id": runID,
						"concept_id":  pp.Concepts[i].ID,
					}); err == nil {
						evts = append(evts, e)
					}
				}
			}
		}
		return evts, changed
	})
	if err != nil && !errors.Is(err, engine.ErrPlanStale) && !errors.Is(err, engine.ErrNotFound) {
		slog.Warn("收敛待确认计划视觉状态失败", "project_id", projectID, "run_id", runID, "error", err)
	}
}

func (r *Runner) waitForOtherVisualTasks(ctx context.Context, projectID string, current *visualTask) bool {
	r.mu.Lock()
	var prev []<-chan struct{}
	for task := range r.visualTasks[projectID] {
		if task == current {
			continue
		}
		task.cancel()
		prev = append(prev, task.done)
	}
	r.mu.Unlock()
	for _, ch := range prev {
		select {
		case <-ch:
		case <-ctx.Done():
			return false
		}
	}
	return true
}

func (r *Runner) runPlanVisuals(ctx context.Context, task *visualTask, cfg PlanVisualsConfig, provSnap *llm.ProviderSnapshot, projectID, planRunID string, spec engine.Spec, originalMessage string) {
	tracker := llm.NewUsageTracker()
	ctx = llm.WithUsageTracker(ctx, tracker)
	defer func() {
		pricing := r.getPricing()
		if provSnap != nil && provSnap.Pricing != nil {
			pricing = provSnap.Pricing
		}
		snap := tracker.Snapshot(pricing)
		if snap.PromptTokens > 0 || snap.CompletionTokens > 0 || snap.ImageCount > 0 || snap.CostUSDMicros > 0 {
			if qs, ok := r.store.(quotaStore); ok {
				if err := qs.AddRunUsage(planRunID, snap.PromptTokens, snap.CompletionTokens, snap.ImageCount, snap.CostUSDMicros, pricing); err != nil {
					slog.Warn("追加视觉生成用量失败", "project_id", projectID, "run_id", planRunID, "error", err)
				}
			}
		}
		r.mu.Lock()
		if r.visuals[projectID] == task {
			delete(r.visuals, projectID)
		}
		if tasks := r.visualTasks[projectID]; tasks != nil {
			delete(tasks, task)
			if len(tasks) == 0 {
				delete(r.visualTasks, projectID)
			}
		}
		r.mu.Unlock()
		task.cancel()
		close(task.done)
		r.wg.Done()
	}()

	if !r.waitForOtherVisualTasks(ctx, projectID, task) {
		return
	}
	if cfg.ImagesDir != "" {
		cleanupSupersededVisuals(cfg.ImagesDir, projectID, planRunID)
	}

	ideatorCtx, ideatorCancel := context.WithTimeout(ctx, ideatorTimeout)
	defer ideatorCancel()

	input := map[string]any{
		"app_name":     spec.AppName,
		"summary":      spec.Summary,
		"features":     spec.Features,
		"data":         spec.Data,
		"ui":           spec.UI,
		"theme":        spec.Theme,
		"user_message": originalMessage,
	}
	req := llm.Req{
		Kind:       llm.Routing,
		Model:      llm.ModelFor(cfg.LLM, llm.Routing),
		SchemaName: "plan_concepts",
		Schema:     agents.IdeatorSchema(),
		MaxTokens:  1600,
		Timeout:    ideatorTimeout,
		Messages: []llm.Message{
			{Role: "system", Content: cfg.Prompts.Ideator.System()},
			{Role: "user", Content: agents.Context(input)},
		},
	}

	res, err := llm.Structured(ideatorCtx, cfg.LLM, req, agents.ValidateIdeatorResult, nil)
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		slog.Warn("视觉风格构思失败", "project_id", projectID, "run_id", planRunID, "error", err)
		if _, failErr := r.commitVisualTransition(ctx, projectID, planRunID, func(pp *engine.PendingPlan) ([]events.Event, bool) {
			if len(pp.Concepts) > 0 || pp.ConceptsStatus == "failed" {
				return nil, false
			}
			pp.ConceptsStatus = "failed"
			e, err := makeCustomEvent(projectID, planRunID, time.Now().UTC().Format(time.RFC3339Nano), "planner", "concepts_failed", map[string]any{
				"plan_run_id": planRunID,
			})
			if err != nil {
				return nil, true
			}
			return []events.Event{e}, true
		}); failErr != nil && !errors.Is(failErr, context.Canceled) && !errors.Is(failErr, engine.ErrPlanStale) {
			slog.Warn("记录 concepts_failed 失败", "project_id", projectID, "run_id", planRunID, "error", failErr)
		}
		return
	}

	if ctx.Err() != nil {
		return
	}

	concepts := res.PlanConcepts()
	hasImages := cfg.Images != nil && cfg.ImagesDir != ""
	for i := range concepts {
		if hasImages {
			concepts[i].ImageStatus = engine.ConceptImagePending
		} else {
			concepts[i].ImageStatus = engine.ConceptImageDisabled
		}
	}

	_, err = r.commitVisualTransition(ctx, projectID, planRunID, func(pp *engine.PendingPlan) ([]events.Event, bool) {
		pp.Concepts = cloneConcepts(concepts)
		pp.ConceptsStatus = engine.ConceptsStatusReady
		e, err := makeCustomEvent(projectID, planRunID, time.Now().UTC().Format(time.RFC3339Nano), "planner", "concepts_ready", map[string]any{
			"plan_run_id": planRunID,
			"concepts":    concepts,
		})
		if err != nil {
			return nil, true
		}
		return []events.Event{e}, true
	})
	if err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, engine.ErrPlanStale) {
			slog.Warn("保存并广播 concepts_ready 失败", "project_id", projectID, "run_id", planRunID, "error", err)
		}
		return
	}

	if !hasImages {
		return
	}

	// Acquire global imageSem sequentially in canonical c1 -> c2 -> c3 order so the
	// primary concept (c1) always starts first and global proxy bandwidth stays bounded.
	var imgWG sync.WaitGroup
	for _, concept := range concepts {
		select {
		case r.imageSem <- struct{}{}:
		case <-ctx.Done():
			imgWG.Wait()
			return
		}
		c := concept
		imgWG.Add(1)
		go func() {
			defer imgWG.Done()
			defer func() { <-r.imageSem }()
			r.generateConceptImage(ctx, cfg, projectID, planRunID, c)
		}()
	}
	imgWG.Wait()
}

func encodeConceptJPEG(raw []byte) ([]byte, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("概念图格式无效: %w", err)
	}
	if format != "png" && format != "jpeg" {
		return nil, fmt.Errorf("不支持的概念图格式: %s", format)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxConceptImageDim || cfg.Height > maxConceptImageDim ||
		int64(cfg.Width)*int64(cfg.Height) > maxConceptImagePixels {
		return nil, fmt.Errorf("概念图尺寸超限: %dx%d", cfg.Width, cfg.Height)
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("解码概念图失败: %w", err)
	}
	// Composite onto a solid white background so transparent PNGs never turn dark in JPEG.
	bounds := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), img, bounds.Min, draw.Over)

	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: conceptJPEGQuality}); err != nil {
		return nil, fmt.Errorf("编码概念图 JPEG 失败: %w", err)
	}
	return buf.Bytes(), nil
}

func (r *Runner) generateConceptImage(ctx context.Context, cfg PlanVisualsConfig, projectID, planRunID string, concept engine.PlanConcept) {
	markFailed := func() {
		if ctx.Err() != nil {
			return
		}
		_, err := r.commitVisualTransition(ctx, projectID, planRunID, func(pp *engine.PendingPlan) ([]events.Event, bool) {
			for i := range pp.Concepts {
				if pp.Concepts[i].ID == concept.ID {
					if pp.Concepts[i].ImageStatus == engine.ConceptImageReady || pp.Concepts[i].ImageStatus == engine.ConceptImageFailed {
						return nil, false
					}
					pp.Concepts[i].ImageStatus = engine.ConceptImageFailed
					e, err := makeCustomEvent(projectID, planRunID, time.Now().UTC().Format(time.RFC3339Nano), "planner", "concept_image_failed", map[string]any{
						"plan_run_id": planRunID,
						"concept_id":  concept.ID,
					})
					if err != nil {
						return nil, true
					}
					return []events.Event{e}, true
				}
			}
			return nil, false
		})
		if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, engine.ErrPlanStale) {
			slog.Warn("记录 concept_image_failed 失败", "project_id", projectID, "run_id", planRunID, "concept_id", concept.ID, "error", err)
		}
	}

	if ctx.Err() != nil {
		return
	}
	imgBytes, err := cfg.Images.Generate(ctx, concept.ImagePrompt)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		slog.Warn("生成风格概念图失败", "project_id", projectID, "run_id", planRunID, "concept_id", concept.ID, "error", err)
		markFailed()
		return
	}

	encodedBytes, err := encodeConceptJPEG(imgBytes)
	if err != nil {
		slog.Warn("转码风格概念图失败", "project_id", projectID, "run_id", planRunID, "concept_id", concept.ID, "error", err)
		markFailed()
		return
	}
	imgPath := filepath.Join(cfg.ImagesDir, projectID, planRunID, concept.ID+".jpg")
	if err := writeFileAtomic(imgPath, encodedBytes); err != nil {
		if ctx.Err() != nil {
			return
		}
		slog.Warn("保存风格概念图失败", "project_id", projectID, "run_id", planRunID, "concept_id", concept.ID, "error", err)
		markFailed()
		return
	}

	imageURL := fmt.Sprintf("/api/projects/%s/plans/%s/concepts/%s/image", projectID, planRunID, concept.ID)
	changed, err := r.commitVisualTransition(ctx, projectID, planRunID, func(pp *engine.PendingPlan) ([]events.Event, bool) {
		for i := range pp.Concepts {
			if pp.Concepts[i].ID == concept.ID {
				pp.Concepts[i].ImageStatus = engine.ConceptImageReady
				pp.Concepts[i].ImageURL = imageURL
				e, err := makeCustomEvent(projectID, planRunID, time.Now().UTC().Format(time.RFC3339Nano), "planner", "concept_image_ready", map[string]any{
					"plan_run_id": planRunID,
					"concept_id":  concept.ID,
					"image_url":   imageURL,
				})
				if err != nil {
					return nil, true
				}
				return []events.Event{e}, true
			}
		}
		return nil, false
	})
	if err != nil || !changed {
		if rmErr := os.Remove(imgPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			slog.Warn("清理已取消概念图文件失败", "project_id", projectID, "run_id", planRunID, "path", imgPath, "error", rmErr)
		}
		return
	}
}

func cloneConcepts(in []engine.PlanConcept) []engine.PlanConcept {
	out := make([]engine.PlanConcept, len(in))
	for i, c := range in {
		out[i] = c
		if c.Theme != nil {
			t := *c.Theme
			out[i].Theme = &t
		}
	}
	return out
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		if err := os.Remove(tmpPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("清理概念图临时文件失败", "path", tmpPath, "error", err)
		}
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		if rmErr := os.Remove(tmpPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			slog.Warn("清理概念图临时文件失败", "path", tmpPath, "error", rmErr)
		}
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		if rmErr := os.Remove(tmpPath); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			slog.Warn("清理概念图临时文件失败", "path", tmpPath, "error", rmErr)
		}
		return err
	}
	return nil
}
