package runner

import "appkitchen/engine/events"

type Subscription struct {
	runner    *Runner
	projectID string
	ready     chan struct{}
	snapshots []events.Event // Protected by runner.mu.

	// Read is called by one stream writer.
	replay []events.Event
	after  int64
}

// Subscribe registers a live listener before querying SQLite for replay. The
// listener is a coalesced wake-up so slow clients can catch up from durable
// storage even if they miss the individual live notifications.
func (r *Runner) Subscribe(projectID string, afterSeq int64) (*Subscription, error) {
	s := &Subscription{runner: r, projectID: projectID, after: afterSeq, ready: make(chan struct{}, 1)}
	r.mu.Lock()
	if r.subs[projectID] == nil {
		r.subs[projectID] = make(map[*Subscription]struct{})
	}
	r.subs[projectID][s] = struct{}{}
	r.mu.Unlock()

	var err error
	s.replay, err = r.store.ListEventsAfter(projectID, afterSeq)
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Subscription) Ready() <-chan struct{} { return s.ready }

// Read first returns the replay. Subsequent reads after Ready catch up from it.
func (s *Subscription) Read() ([]events.Event, error) {
	s.runner.mu.Lock()
	snapshots := s.snapshots
	s.snapshots = nil
	s.runner.mu.Unlock()

	batch := s.replay
	s.replay = nil
	if batch == nil {
		var err error
		batch, err = s.runner.store.ListEventsAfter(s.projectID, s.after)
		if err != nil {
			return nil, err
		}
	}
	out := batch[:0]
	for _, e := range batch {
		if e.Seq <= s.after {
			continue
		}
		s.after = e.Seq
		out = append(out, e)
	}
	return append(out, snapshots...), nil
}

func (s *Subscription) Close() {
	r := s.runner
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.subs[s.projectID], s)
	if len(r.subs[s.projectID]) == 0 {
		delete(r.subs, s.projectID)
	}
}

// notify is called with r.mu held, after durable events are committed.
func (r *Runner) notify(e events.Event) {
	for s := range r.subs[e.ProjectID] {
		if e.Type == events.StateSnapshot {
			s.snapshots = append(s.snapshots, e)
		}
		select {
		case s.ready <- struct{}{}:
		default:
		}
	}
}
