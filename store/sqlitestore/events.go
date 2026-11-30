package sqlitestore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/events"
)

func appendEvent(q queryer, e events.Event) (int64, error) {
	payload := e.Payload
	if len(payload) == 0 {
		payload = json.RawMessage("{}")
	}
	if !json.Valid(payload) {
		return 0, errors.New("事件 payload 不是有效的 JSON")
	}
	var seq int64
	err := q.QueryRow(`
		INSERT INTO events(project_id, seq, run_id, ts, type, agent, payload_json)
		SELECT id, (SELECT COALESCE(MAX(seq), 0) + 1 FROM events WHERE project_id = ?),
		       ?, ?, ?, ?, ? FROM projects WHERE id = ? RETURNING seq`,
		e.ProjectID, e.RunID, e.TS, e.Type, e.Agent, string(payload), e.ProjectID).Scan(&seq)
	return seq, found(err)
}

func (s *Store) AppendEvent(e events.Event) (int64, error) { return appendEvent(s.db, e) }

func (s *Store) ListEventsAfter(id string, after int64) ([]events.Event, error) {
	rows, err := s.db.Query(`
		SELECT seq, run_id, ts, type, agent, payload_json
		FROM events WHERE project_id = ? AND seq > ? ORDER BY seq`, id, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []events.Event{}
	for rows.Next() {
		e := events.Event{ProjectID: id}
		var payload string
		if err := rows.Scan(&e.Seq, &e.RunID, &e.TS, &e.Type, &e.Agent, &payload); err != nil {
			return nil, err
		}
		e.Payload = json.RawMessage(payload)
		out = append(out, e)
	}
	return out, rows.Err()
}

// BeginRun records activity and its first event in the same transaction.
func (s *Store) BeginRun(e events.Event, started time.Time) (bool, error) {
	var inserted bool
	err := s.transact(func(tx *sql.Tx) error {
		result, err := tx.Exec(`
			INSERT INTO active_runs(project_id, run_id, started_at)
			SELECT id, ?, ? FROM projects WHERE id = ?
			ON CONFLICT(project_id) DO NOTHING`, e.RunID, started.UnixNano(), e.ProjectID)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			var exists int
			return found(tx.QueryRow("SELECT 1 FROM projects WHERE id = ?", e.ProjectID).Scan(&exists))
		}
		inserted = true
		_, err = appendEvent(tx, e)
		return err
	})
	return inserted, err
}

func (s *Store) FinishRun(e events.Event) error {
	return s.FinishRunWithUsage(e.ProjectID, e.RunID, 0, e, nil)
}

// FinishRunWithUsage atomically deletes active_runs, appends the terminal event,
// and settles usage_ledger in a single immediate SQLite transaction.
func (s *Store) FinishRunWithUsage(projectID, runID string, version int, ev events.Event, settlement *engine.RunUsageSettlement) error {
	if ev.ProjectID == "" {
		ev.ProjectID = projectID
	}
	if ev.RunID == "" {
		ev.RunID = runID
	}
	return s.transact(func(tx *sql.Tx) error {
		result, err := tx.Exec("DELETE FROM active_runs WHERE project_id = ? AND run_id = ?", projectID, runID)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			// A retry after an ambiguous commit must leave the existing
			// terminal event, and any newer active run, intact.
			var seq int64
			err := tx.QueryRow(`
				SELECT seq FROM events WHERE project_id = ? AND run_id = ? AND type IN (?, ?) LIMIT 1`,
				projectID, runID, events.RunFinished, events.RunError).Scan(&seq)
			if err != nil {
				return found(err)
			}
			if settlement != nil {
				copySettle := *settlement
				if copySettle.RunID == "" {
					copySettle.RunID = runID
				}
				if copySettle.CommittedVersion == 0 && version > 0 {
					copySettle.CommittedVersion = version
				}
				return settleRunUsageTx(tx, copySettle)
			}
			return nil
		}
		if _, err := appendEvent(tx, ev); err != nil {
			return err
		}
		if settlement != nil {
			copySettle := *settlement
			if copySettle.RunID == "" {
				copySettle.RunID = runID
			}
			if copySettle.CommittedVersion == 0 && version > 0 {
				copySettle.CommittedVersion = version
			}
			return settleRunUsageTx(tx, copySettle)
		}
		return nil
	})
}

// ErrRunNotActive means the run no longer owns its project, so it may not commit.
var ErrRunNotActive = errors.New("运行已结束，不能再提交版本")

// CommitRunVersion saves a run's version and records the commit marker in one transaction.
// It only succeeds while runID still owns the project's active_runs row, and at most once per run.
func (s *Store) CommitRunVersion(projectID, runID string, v engine.Version) (int, error) {
	var n int
	err := s.transact(func(tx *sql.Tx) error {
		var committed int
		err := tx.QueryRow("SELECT committed_n FROM active_runs WHERE project_id = ? AND run_id = ?", projectID, runID).Scan(&committed)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrRunNotActive
		}
		if err != nil {
			return err
		}
		if committed > 0 {
			return fmt.Errorf("运行已提交 v%d", committed)
		}
		if n, err = s.appendVersion(tx, projectID, v); err != nil {
			return err
		}
		_, err = tx.Exec("UPDATE active_runs SET committed_n = ? WHERE project_id = ? AND run_id = ?", n, projectID, runID)
		return err
	})
	return n, err
}

// RecoverRuns completes runs interrupted before the last process could close them.
// A run that already committed its version finishes as done; others end with server_restart.
func (s *Store) RecoverRuns() error {
	return s.transact(func(tx *sql.Tx) error {
		at := time.Now().UTC().Format(time.RFC3339Nano)
		_, err := tx.Exec(`
			INSERT INTO events(project_id, seq, run_id, ts, type, agent, payload_json)
			SELECT project_id, (SELECT COALESCE(MAX(seq), 0) + 1 FROM events WHERE project_id = active_runs.project_id),
			       run_id, ?, ?, '', '{"code":"server_restart","message":"服务重启，构建已中断"}'
			FROM active_runs WHERE committed_n = 0`, at, events.RunError)
		if err != nil {
			return err
		}
		_, err = tx.Exec(`
			INSERT INTO events(project_id, seq, run_id, ts, type, agent, payload_json)
			SELECT project_id, (SELECT COALESCE(MAX(seq), 0) + 1 FROM events WHERE project_id = active_runs.project_id),
			       run_id, ?, ?, '', json_object('status', 'done', 'version', committed_n)
			FROM active_runs WHERE committed_n > 0`, at, events.RunFinished)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(`
			UPDATE usage_ledger
			SET status = 'refunded', cost = 0, outcome = 'server_restart', settled_at = ?
			WHERE status = 'reserved' AND run_id IN (SELECT run_id FROM active_runs WHERE committed_n = 0)`, at); err != nil {
			return err
		}
		if _, err := tx.Exec(`
			UPDATE usage_ledger
			SET status = 'charged',
			    cost = MAX(1, (CASE WHEN cost_usd_micros > 0 THEN cost_usd_micros ELSE 10000 END + 9999) / 10000),
			    cost_usd_micros = CASE WHEN cost_usd_micros > 0 THEN cost_usd_micros ELSE 10000 END,
			    outcome = 'done',
			    settled_at = ?
			WHERE status = 'reserved' AND run_id IN (SELECT run_id FROM active_runs WHERE committed_n > 0)`, at); err != nil {
			return err
		}
		// Any reserved row without an active_runs entry whose RUN_FINISHED(done|waiting_user)
		// event already committed must be settled as charged rather than refunded.
		if _, err := tx.Exec(`
			UPDATE usage_ledger
			SET status = 'charged',
			    cost = MAX(1, (CASE WHEN cost_usd_micros > 0 THEN cost_usd_micros ELSE 10000 END + 9999) / 10000),
			    cost_usd_micros = CASE WHEN cost_usd_micros > 0 THEN cost_usd_micros ELSE 10000 END,
			    outcome = COALESCE((
			        SELECT json_extract(ev.payload_json, '$.status')
			        FROM events ev
			        WHERE ev.run_id = usage_ledger.run_id
			          AND ev.type = ?
			          AND json_valid(ev.payload_json)
			          AND json_extract(ev.payload_json, '$.status') IN ('done', 'waiting_user')
			        ORDER BY ev.seq DESC LIMIT 1
			    ), 'done'),
			    settled_at = ?
			WHERE status = 'reserved'
			  AND run_id NOT IN (SELECT run_id FROM active_runs)
			  AND EXISTS (
			      SELECT 1 FROM events ev
			      WHERE ev.run_id = usage_ledger.run_id
			        AND ev.type = ?
			        AND json_valid(ev.payload_json)
			        AND json_extract(ev.payload_json, '$.status') IN ('done', 'waiting_user')
			  )`, events.RunFinished, at, events.RunFinished); err != nil {
			return err
		}
		if _, err := tx.Exec(`
			UPDATE usage_ledger
			SET status = 'refunded', cost = 0, outcome = 'server_restart', settled_at = ?
			WHERE status = 'reserved' AND run_id NOT IN (SELECT run_id FROM active_runs)`, at); err != nil {
			return err
		}
		_, err = tx.Exec("DELETE FROM active_runs")
		if err != nil {
			return err
		}
		return recoverPendingPlanVisuals(tx, at)
	})
}

func recoverPendingPlanVisuals(tx *sql.Tx, at string) error {
	rows, err := tx.Query(`
		SELECT id, pending_plan_json
		FROM projects
		WHERE pending_plan_json IS NOT NULL AND pending_plan_json != '' AND pending_plan_json != 'null'`)
	if err != nil {
		return err
	}
	type rowItem struct {
		id  string
		raw string
	}
	var items []rowItem
	for rows.Next() {
		var item rowItem
		if err := rows.Scan(&item.id, &item.raw); err != nil {
			rows.Close()
			return err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}

	for _, item := range items {
		var pp *engine.PendingPlan
		if err := json.Unmarshal([]byte(item.raw), &pp); err != nil || pp == nil {
			continue
		}
		changedPlan := false
		var evts []events.Event
		if pp.ConceptsStatus == "pending" {
			pp.ConceptsStatus = "failed"
			changedPlan = true
			if pp.RunID != "" {
				payload, err := json.Marshal(map[string]any{
					"name":  "concepts_failed",
					"value": map[string]any{"plan_run_id": pp.RunID},
				})
				if err != nil {
					return err
				}
				evts = append(evts, events.Event{
					ProjectID: item.id,
					RunID:     pp.RunID,
					TS:        at,
					Type:      events.Custom,
					Agent:     "planner",
					Payload:   payload,
				})
			}
		}
		for i := range pp.Concepts {
			if pp.Concepts[i].ImageStatus == "pending" {
				pp.Concepts[i].ImageStatus = "failed"
				changedPlan = true
				if pp.RunID != "" {
					payload, err := json.Marshal(map[string]any{
						"name": "concept_image_failed",
						"value": map[string]any{
							"plan_run_id": pp.RunID,
							"concept_id":  pp.Concepts[i].ID,
						},
					})
					if err != nil {
						return err
					}
					evts = append(evts, events.Event{
						ProjectID: item.id,
						RunID:     pp.RunID,
						TS:        at,
						Type:      events.Custom,
						Agent:     "planner",
						Payload:   payload,
					})
				}
			}
		}
		if !changedPlan {
			continue
		}
		updated, err := json.Marshal(pp)
		if err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE projects SET pending_plan_json = ?, updated_at = ? WHERE id = ?", string(updated), now(), item.id); err != nil {
			return err
		}
		for _, e := range evts {
			if _, err := appendEvent(tx, e); err != nil {
				return err
			}
		}
	}
	return nil
}
