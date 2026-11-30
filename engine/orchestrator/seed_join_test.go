package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
	"appkitchen/store/memstore"
)

func TestJoinSeedPrefersCompletedJobAfterDeadline(t *testing.T) {
	store := memstore.New()
	id, err := store.CreateProject("seed")
	if err != nil {
		t.Fatal(err)
	}
	var ready []events.Event
	r := run{ctx: context.Background(), result: &RunResult{RunID: "run_seed"},
		emitter: events.NewEmitter(store, events.SinkFunc(func(e events.Event) { ready = append(ready, e) }), id, "run_seed")}
	rows := map[string][]engine.Record{"products": {{"id": "seed_products_1", "name": "拿铁"}}}
	done := make(chan struct{})
	close(done)
	job := &seedJob{done: done, cancel: func() { t.Error("canceled a completed seed job") },
		deadline: time.Now().Add(-time.Second), ms: 321, data: rows}
	if got := r.joinSeed(job); !reflect.DeepEqual(got, rows) {
		t.Fatalf("expired completed job lost its rows: %v", got)
	}
	job.err = errors.New("seeder failed")
	if got := r.joinSeed(job); got != nil {
		t.Fatalf("failed job returned %v", got)
	}
	if err := r.emitter.Flush(); err != nil {
		t.Fatal(err)
	}
	if len(ready) != 2 {
		t.Fatalf("seed events: %+v", ready)
	}
	for i, event := range ready {
		var payload struct {
			Value struct {
				OK bool `json:"ok"`
				MS int  `json:"ms"`
			} `json:"value"`
		}
		if err := json.Unmarshal(event.Payload, &payload); err != nil || payload.Value.MS != job.ms || payload.Value.OK != (i == 0) {
			t.Fatalf("seed event %s, err %v", event.Payload, err)
		}
	}
}
