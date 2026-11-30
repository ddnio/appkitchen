package orchestrator

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/llm"
	"appkitchen/engine/seed"
)

// Seeder produces platform-owned demo rows for a planned spec.
type Seeder func(ctx context.Context, client llm.Client, spec engine.Spec, message string) (map[string][]engine.Record, error)

// NoSeed is a Seeder that never generates rows.
func NoSeed(context.Context, llm.Client, engine.Spec, string) (map[string][]engine.Record, error) {
	return nil, nil
}

// seedGrace bounds how long a join waits past the generator's own deadline.
const seedGrace = 2 * time.Second

// needsSeed reports whether this run regenerates demo rows: every new app, and a
// big edit that changes the collections.
func needsSeed(route string, previous, planned engine.Spec) bool {
	if len(planned.Data) == 0 {
		return false
	}
	return route == "new_app" || (route == "big_edit" && !reflect.DeepEqual(previous.Data, planned.Data))
}

type seedJob struct {
	cancel   context.CancelFunc
	done     chan struct{}
	started  time.Time
	deadline time.Time
	data     map[string][]engine.Record
	err      error
	ms       int
}

// startSeed generates demo rows alongside coding and stage-two planning.
// The caller must stop the job; it never fails the run.
func (r *run) startSeed(spec engine.Spec, message string) *seedJob {
	seeder := r.deps.Seeder
	if seeder == nil {
		seeder = seed.Generate
	}
	ctx, cancel := context.WithTimeout(r.ctx, seed.Timeout)
	started := time.Now()
	job := &seedJob{cancel: cancel, done: make(chan struct{}), started: started, deadline: started.Add(seed.Timeout + seedGrace)}
	go func() {
		started := time.Now()
		defer close(job.done)
		defer func() {
			if failure := recover(); failure != nil {
				job.data, job.err = nil, fmt.Errorf("演示数据生成崩溃：%v", failure)
			}
			job.ms = int(time.Since(started).Milliseconds())
		}()
		job.data, job.err = seeder(ctx, r.deps.LLM, spec, message)
	}()
	return job
}

// join waits for the rows without outliving the run or the seed deadline.
// Any failure yields nil rows.
func (r *run) joinSeed(job *seedJob) map[string][]engine.Record {
	if !r.awaitSeed(job) || r.ctx.Err() != nil {
		return nil
	}
	if job.err != nil {
		r.seedFailed(job.err, job.ms)
		return nil
	}
	rows := 0
	counts := make(map[string]int, len(job.data))
	for coll, records := range job.data {
		counts[coll] = len(records)
		rows += len(records)
	}
	if rows == 0 {
		return nil
	}
	r.custom("", "seed_ready", fields{"ok": true, "rows": rows, "collections": counts, "ms": job.ms})
	return job.data
}

func (r *run) awaitSeed(job *seedJob) bool {
	select {
	case <-job.done:
		return true
	default:
	}
	if remaining := time.Until(job.deadline); remaining > 0 {
		timer := time.NewTimer(remaining)
		defer timer.Stop()
		select {
		case <-job.done:
			return true
		case <-r.ctx.Done():
			return false
		case <-timer.C:
		}
	}
	// The deadline and completion can become ready together.
	select {
	case <-job.done:
		return true
	default:
		job.cancel()
		if r.ctx.Err() == nil {
			// The job has not published its result yet. Report elapsed time at cancellation.
			r.seedFailed(fmt.Errorf("演示数据生成超时：%w", context.DeadlineExceeded), int(time.Since(job.started).Milliseconds()))
		}
		return false
	}
}

func (r *run) seedFailed(err error, ms int) {
	slog.Warn("seed generation failed", "run", r.result.RunID, "project", r.in.ProjectID, "err", err)
	r.custom("", "seed_ready", fields{"ok": false, "message": err.Error(), "ms": ms})
}

// stop cancels the generator and waits briefly for it to return.
func (job *seedJob) stop() {
	job.cancel()
	timer := time.NewTimer(seedGrace)
	defer timer.Stop()
	select {
	case <-job.done:
	case <-timer.C:
		slog.Warn("seed generator ignored cancellation")
	}
}
