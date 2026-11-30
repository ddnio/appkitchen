package memstore

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/store/cas"
)

type project struct {
	engine      string
	name        string
	versions    []engine.Version
	turns       []engine.Turn
	pending     *engine.PendingClarify
	plan        *engine.PendingPlan
	clarifyUsed bool
	events      []events.Event
}

type Store struct {
	mu       sync.RWMutex
	projects map[string]*project
}

func New() *Store { return &Store{projects: make(map[string]*project)} }

func token(prefix string, size int) (string, error) {
	buf := make([]byte, size)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}

func (s *Store) CreateProject(name string) (string, error) {
	return s.CreateProjectWithEngine(name, engine.EngineVanilla)
}

func (s *Store) CreateProjectWithEngine(name, projectEngine string) (string, error) {
	if !engine.ValidEngine(projectEngine) {
		return "", engine.ErrInvalidEngine
	}
	id, err := token("p_", 6)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, used := s.projects[id]; used {
		return "", fmt.Errorf("duplicate project ID")
	}
	s.projects[id] = &project{name: name, engine: projectEngine}
	return id, nil
}

func copyJSON[T any](in T) (T, error) {
	var out T
	raw, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(raw, &out)
}

func copyVersion(in engine.Version) (engine.Version, error) {
	out, err := copyJSON(in)
	out.Report.Screenshot = append([]byte(nil), in.Report.Screenshot...)
	if in.Report.Screenshots != nil {
		out.Report.Screenshots = make(map[string][]byte, len(in.Report.Screenshots))
		for viewport, png := range in.Report.Screenshots {
			out.Report.Screenshots[viewport] = append([]byte(nil), png...)
		}
	}
	return out, err
}

func (s *Store) LoadState(id string) (engine.ProjectState, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.projects[id]
	if p == nil {
		return engine.ProjectState{}, engine.ErrNotFound
	}
	pending, err := copyJSON(p.pending)
	if err != nil {
		return engine.ProjectState{}, err
	}
	plan, err := copyJSON(p.plan)
	if err != nil {
		return engine.ProjectState{}, err
	}
	out := engine.ProjectState{ProjectID: id, Engine: p.engine, RecentTurns: append([]engine.Turn{}, p.turns...),
		PendingClarify: pending, PendingPlan: plan, ClarifyUsed: p.clarifyUsed}
	if len(p.versions) > 0 {
		v, err := copyVersion(p.versions[len(p.versions)-1])
		if err != nil {
			return engine.ProjectState{}, err
		}
		out.Current = &v
		out.Spec = v.Spec
	}
	return out, nil
}

func (s *Store) SaveVersion(id string, version engine.Version) (int, error) {
	copy, err := copyVersion(version)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[id]
	if p == nil {
		return 0, engine.ErrNotFound
	}
	if planID := version.ConsumePlanRunID; planID != "" {
		if !p.plan.MatchesRun(planID) {
			return 0, engine.ErrPlanStale
		}
		p.plan = nil
	}
	copy.N = len(p.versions) + 1
	if copy.CreatedAt.IsZero() {
		copy.CreatedAt = time.Now().UTC()
	}
	p.versions = append(p.versions, copy)
	return copy.N, nil
}

func (s *Store) Version(id string, n int) (engine.Version, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.projects[id]
	if p == nil || n < 1 || n > len(p.versions) {
		return engine.Version{}, engine.ErrNotFound
	}
	return copyVersion(p.versions[n-1])
}

// RestoreVersion atomically appends a copy of the old code, spec and verification.
func (s *Store) RestoreVersion(id string, n int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[id]
	if p == nil || n < 1 || n > len(p.versions) {
		return 0, engine.ErrNotFound
	}
	restored, err := copyVersion(p.versions[n-1])
	if err != nil {
		return 0, err
	}
	restored.N = len(p.versions) + 1
	restored.ParentN = n
	restored.Route = "restore"
	restored.SourceMessage = fmt.Sprintf("回到 v%d", n)
	restored.CreatedAt = time.Now().UTC()
	p.versions = append(p.versions, restored)
	return restored.N, nil
}

func (s *Store) SaveTurn(id string, turn engine.Turn) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[id]
	if p == nil {
		return engine.ErrNotFound
	}
	p.turns = append(p.turns, turn)
	if len(p.turns) > 3 {
		p.turns = append([]engine.Turn{}, p.turns[len(p.turns)-3:]...)
	}
	return nil
}

func (s *Store) SetPendingClarify(id string, pending *engine.PendingClarify) error {
	copy, err := copyJSON(pending)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[id]
	if p == nil {
		return engine.ErrNotFound
	}
	p.pending = copy
	return nil
}

func (s *Store) SetPendingPlan(id string, pending *engine.PendingPlan) error {
	copy, err := copyJSON(pending)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[id]
	if p == nil {
		return engine.ErrNotFound
	}
	p.plan = copy
	return nil
}

func (s *Store) UpdatePendingPlan(id, runID string, mutate func(*engine.PendingPlan) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[id]
	if p == nil {
		return engine.ErrNotFound
	}
	if !p.plan.MatchesRun(runID) {
		return engine.ErrPlanStale
	}
	copied, err := copyJSON(p.plan)
	if err != nil {
		return err
	}
	if !mutate(copied) {
		return nil
	}
	saved, err := copyJSON(copied)
	if err != nil {
		return err
	}
	p.plan = saved
	return nil
}

func (s *Store) MarkClarifyUsed(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[id]
	if p == nil {
		return engine.ErrNotFound
	}
	p.clarifyUsed = true
	return nil
}

func (s *Store) AppendEvent(e events.Event) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.projects[e.ProjectID]
	if p == nil {
		return 0, engine.ErrNotFound
	}
	e.Seq = int64(len(p.events)) + 1
	e.Payload = append(json.RawMessage(nil), e.Payload...)
	p.events = append(p.events, e)
	return e.Seq, nil
}

// SourceHash identifies a stored version's source the same way sqlitestore's source_hash column does.
// Unlike sqlitestore, memstore keeps React bundles in Version.Code: the eval CLI reads them back.
func (s *Store) SourceHash(id string, n int) (string, error) {
	v, err := s.Version(id, n)
	if err != nil {
		return "", err
	}
	return cas.SourceHash(v.Files, v.Code), nil
}

var (
	_ engine.Store              = (*Store)(nil)
	_ engine.PendingPlanStore   = (*Store)(nil)
	_ engine.PendingPlanUpdater = (*Store)(nil)
)
