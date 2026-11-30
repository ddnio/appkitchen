package events

import (
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

const (
	RunStarted         = "RUN_STARTED"
	RunFinished        = "RUN_FINISHED"
	RunError           = "RUN_ERROR"
	StepStarted        = "STEP_STARTED"
	StepFinished       = "STEP_FINISHED"
	SubagentStarted    = "SUBAGENT_STARTED"
	SubagentFinished   = "SUBAGENT_FINISHED"
	SubagentError      = "SUBAGENT_ERROR"
	TextMessageStart   = "TEXT_MESSAGE_START"
	TextMessageContent = "TEXT_MESSAGE_CONTENT"
	TextMessageEnd     = "TEXT_MESSAGE_END"
	ToolCallStart      = "TOOL_CALL_START"
	ToolCallArgs       = "TOOL_CALL_ARGS"
	ToolCallEnd        = "TOOL_CALL_END"
	ToolCallResult     = "TOOL_CALL_RESULT"
	StateSnapshot      = "STATE_SNAPSHOT"
	Custom             = "CUSTOM"
)

type Event struct {
	Seq       int64           `json:"seq"`
	ProjectID string          `json:"project_id"`
	RunID     string          `json:"run_id"`
	TS        string          `json:"ts"`
	Type      string          `json:"type"`
	Agent     string          `json:"agent"`
	Payload   json.RawMessage `json:"payload"`
}

type Sink interface{ Emit(Event) }
type SinkFunc func(Event)

func (s SinkFunc) Emit(e Event) { s(e) }

type Appender interface{ AppendEvent(Event) (int64, error) }

type Emitter struct {
	mu               sync.Mutex
	store            Appender
	sink             Sink
	projectID, runID string
	timer            *time.Timer
	generation       uint64
	pending          *delta
	err              error
}

type delta struct{ kind, agent, key, id, text string }

func NewEmitter(store Appender, sink Sink, projectID, runID string) *Emitter {
	return &Emitter{store: store, sink: sink, projectID: projectID, runID: runID}
}

func (e *Emitter) Emit(kind, agent string, payload any) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.flush()
	e.emit(kind, agent, payload)
}

func (e *Emitter) Delta(kind, agent, id, value string) {
	if value == "" {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.pending != nil && (e.pending.kind != kind || e.pending.id != id || e.pending.agent != agent) {
		e.flush()
	}
	if e.pending == nil {
		key := "tool_call_id"
		if kind == TextMessageContent {
			key = "message_id"
		}
		e.pending = &delta{kind: kind, agent: agent, key: key, id: id}
		generation := e.generation
		e.timer = time.AfterFunc(100*time.Millisecond, func() {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.generation == generation {
				e.flush()
			}
		})
	}
	e.pending.text += value
}

func (e *Emitter) Flush() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.flush()
	return e.err
}

func (e *Emitter) flush() {
	if e.pending == nil {
		return
	}
	e.timer.Stop()
	e.generation++
	p := e.pending
	e.pending = nil
	e.emit(p.kind, p.agent, map[string]string{p.key: p.id, "delta": p.text})
}

func (e *Emitter) emit(kind, agent string, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		e.remember(err)
		return
	}
	event := Event{ProjectID: e.projectID, RunID: e.runID, TS: time.Now().UTC().Format(time.RFC3339Nano), Type: kind, Agent: agent, Payload: raw}
	if kind != StateSnapshot {
		event.Seq, err = e.store.AppendEvent(event)
		if err != nil {
			e.remember(fmt.Errorf("persist %s: %w", kind, err))
			return
		}
	}
	if e.sink != nil {
		e.sink.Emit(event)
	}
}

func (e *Emitter) remember(err error) {
	if e.err == nil {
		e.err = err
	}
}
