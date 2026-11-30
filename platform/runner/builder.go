package runner

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/engine/llm"
	"appkitchen/engine/orchestrator"
)

// EngineBuilder adapts the orchestrator to Builder.
type EngineBuilder struct {
	Deps     orchestrator.Deps
	Provider *llm.Provider
}

func (b EngineBuilder) RunTurn(ctx context.Context, in orchestrator.RunInput) (orchestrator.RunResult, error) {
	deps := b.Deps
	t, ok := ctx.Value(turnKey{}).(*turn)
	if b.Provider != nil {
		var snap *llm.ProviderSnapshot
		if ok && t.providerSnap != nil {
			snap = t.providerSnap
		} else {
			snap = b.Provider.Current()
		}
		deps.LLM = snap.Chat
	}
	if ok {
		deps.Store = turnStore{Store: t.runner.store, turn: t}
		deps.Sink = events.SinkFunc(func(e events.Event) {
			if e.Type == events.StateSnapshot {
				_, _ = t.append(e)
			}
		})
	}
	result, err := orchestrator.Run(ctx, deps, in)
	if ok {
		result.RunID = t.RunID
	}
	return result, err
}

type turnStore struct {
	engine.Store
	turn *turn
}

func (s turnStore) AppendEvent(e events.Event) (int64, error) { return s.turn.append(e) }

// SaveVersion commits the version and consumes its bound plan atomically.
// A Stop that wins leaves the current version and pending plan untouched.
func (s turnStore) SaveVersion(id string, v engine.Version) (int, error) {
	s.turn.commitMu.Lock()
	if err := s.turn.ctx.Err(); err != nil {
		s.turn.commitMu.Unlock()
		return 0, err
	}
	if id != s.turn.projectID {
		s.turn.commitMu.Unlock()
		return 0, errors.New("不能为其他项目提交版本")
	}
	n, err := s.turn.runner.store.CommitRunVersion(id, s.turn.RunID, v)
	if err == nil {
		s.turn.committed = n
	}
	s.turn.commitMu.Unlock()
	if err == nil && v.ConsumePlanRunID != "" {
		s.turn.runner.cleanupConsumedPlanVisuals(id)
	}
	return n, err
}

func (s turnStore) SaveTurn(id string, t engine.Turn) error {
	t.RunID = s.turn.RunID
	return s.Store.SaveTurn(id, t)
}

func (s turnStore) SetPendingClarify(id string, pending *engine.PendingClarify) error {
	if pending != nil {
		copy := *pending
		copy.RunID = s.turn.RunID
		pending = &copy
	}
	return s.Store.SetPendingClarify(id, pending)
}

// SetPendingPlan stamps the plan with the public run ID. It fails when the runner's
// store cannot hold plans, so a gated run never ends waiting without one.
func (s turnStore) SetPendingPlan(id string, pending *engine.PendingPlan) error {
	plans, ok := s.Store.(engine.PendingPlanStore)
	if !ok {
		return errors.New("存储不支持计划确认")
	}
	if pending != nil {
		copy := *pending
		copy.RunID = s.turn.RunID
		pending = &copy
	}
	return plans.SetPendingPlan(id, pending)
}

// Emit records an event for the turn running in ctx. The runner assigns its
// project, run ID and sequence. STATE_SNAPSHOT is delivered only to live clients.
func Emit(ctx context.Context, e events.Event) error {
	t, ok := ctx.Value(turnKey{}).(*turn)
	if !ok {
		return errors.New("当前 context 没有运行中的构建")
	}
	_, err := t.append(e)
	return err
}

func (t *turn) append(e events.Event) (int64, error) {
	e.ProjectID, e.RunID, e.Seq = t.projectID, t.RunID, 0
	if e.TS == "" {
		e.TS = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if len(e.Payload) == 0 {
		e.Payload = []byte("{}")
	}
	if !json.Valid(e.Payload) || e.Type == "" || strings.ContainsAny(e.Type, "\r\n") {
		return 0, errors.New("事件类型或 payload 不合法")
	}
	switch e.Type {
	case events.RunStarted:
		// Start has already persisted this event with the public run ID.
		return 0, nil
	case events.RunError, events.RunFinished:
		// Publish completion once the Builder returns and activity has cleared.
		e.Payload = append(json.RawMessage(nil), e.Payload...)
		t.mu.Lock()
		t.terminal = &e
		t.mu.Unlock()
		return 0, nil
	case events.StateSnapshot:
		e.Payload = append(json.RawMessage(nil), e.Payload...)
		t.runner.mu.Lock()
		defer t.runner.mu.Unlock()
		t.runner.notify(e)
		return 0, nil
	default:
		seq, err := t.runner.store.AppendEvent(e)
		if err != nil {
			return 0, err
		}
		e.Seq = seq
		t.runner.mu.Lock()
		defer t.runner.mu.Unlock()
		t.runner.notify(e)
		return seq, nil
	}
}
