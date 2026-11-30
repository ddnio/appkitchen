package events

import (
	"encoding/json"
	"testing"
	"time"
)

type persisted []Event

func (p *persisted) AppendEvent(e Event) (int64, error) {
	e.Seq = int64(len(*p) + 1)
	*p = append(*p, e)
	return e.Seq, nil
}

func TestEmitterCoalescesAndPersistsInOrder(t *testing.T) {
	log := persisted{}
	sink := make(chan Event, 8)
	emitter := NewEmitter(&log, SinkFunc(func(e Event) { sink <- e }), "project", "run_0123456789")
	emitter.Emit(ToolCallStart, "engineer", map[string]string{"tool_call_id": "1", "tool": "write_file"})
	emitter.Delta(ToolCallArgs, "engineer", "1", "你好")
	emitter.Delta(ToolCallArgs, "engineer", "1", "世界")
	select {
	case first := <-sink:
		if first.Type != ToolCallStart || first.Seq != 1 {
			t.Fatalf("first %+v", first)
		}
	default:
		t.Fatal("tool start must be immediate")
	}
	select {
	case merged := <-sink:
		var p map[string]string
		_ = json.Unmarshal(merged.Payload, &p)
		if merged.Seq != 2 || p["delta"] != "你好世界" || p["tool_call_id"] != "1" {
			t.Fatalf("merged %+v: %+v", merged, p)
		}
	case <-time.After(time.Second):
		t.Fatal("timed emitter did not flush")
	}
	emitter.Delta(ToolCallArgs, "engineer", "1", "结尾")
	emitter.Emit(ToolCallEnd, "engineer", map[string]string{"tool_call_id": "1"})
	if err := emitter.Flush(); err != nil {
		t.Fatal(err)
	}
	if len(log) != 4 || log[2].Type != ToolCallArgs || log[3].Type != ToolCallEnd ||
		(<-sink).Seq != 3 || (<-sink).Seq != 4 {
		t.Fatalf("persisted %+v", log)
	}
}
