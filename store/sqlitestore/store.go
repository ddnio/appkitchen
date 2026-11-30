// Package sqlitestore persists engine and platform state in SQLite.
package sqlitestore

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"appkitchen/engine"
	"appkitchen/engine/events"
)

//go:embed schema.sql
var schema string

type Store struct {
	db *sql.DB
	// toolchain is stamped on new versions; empty until SetToolchainID.
	toolchain atomic.Pointer[string]
}

// SetToolchainID records the build toolchain fingerprint computed at boot.
func (s *Store) SetToolchainID(id string) { s.toolchain.Store(&id) }

func (s *Store) toolchainID() string {
	if id := s.toolchain.Load(); id != nil {
		return *id
	}
	return ""
}

var (
	_ engine.Store              = (*Store)(nil)
	_ engine.PendingPlanStore   = (*Store)(nil)
	_ engine.PendingPlanUpdater = (*Store)(nil)
	_ engine.DBStore            = (*Store)(nil)
)

func Open(path string) (*Store, error) {
	uri := url.URL{Scheme: "file"}
	if path == ":memory:" {
		uri.Opaque = path
	} else {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		uri.Path = filepath.ToSlash(absolute)
	}
	uri.RawQuery = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate"
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	// Transactions are short and all local callers share this connection.
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db}
	if err := s.transact(migrate); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error { return s.db.Close() }

type queryer interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
	Exec(string, ...any) (sql.Result, error)
}

func (s *Store) transact(fn func(*sql.Tx) error) error {
	return s.transactContext(context.Background(), fn)
}

func (s *Store) transactContext(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func token(prefix string) (string, error) {
	var b [6]byte
	_, err := rand.Read(b[:])
	return prefix + hex.EncodeToString(b[:]), err
}

func now() int64 { return time.Now().UnixNano() }

func timestamp(ns int64) time.Time { return time.Unix(0, ns).UTC() }

func found(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return engine.ErrNotFound
	}
	return err
}

func changed(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return engine.ErrNotFound
	}
	return err
}

func (s *Store) LoadState(id string) (engine.ProjectState, error) {
	state := engine.ProjectState{ProjectID: id, RecentTurns: []engine.Turn{}}
	err := s.transact(func(tx *sql.Tx) error {
		var pending, plan string
		err := tx.QueryRow("SELECT clarify_used, pending_clarify_json, pending_plan_json, engine FROM projects WHERE id = ?", id).
			Scan(&state.ClarifyUsed, &pending, &plan, &state.Engine)
		if err != nil {
			return found(err)
		}
		if err := json.Unmarshal([]byte(pending), &state.PendingClarify); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(plan), &state.PendingPlan); err != nil {
			return err
		}
		v, err := latestVersion(tx, id)
		switch {
		case err == nil:
			state.Current = &v
			state.Spec = v.Spec
		case !errors.Is(err, engine.ErrNotFound):
			return err
		}
		rows, err := tx.Query(`
			SELECT run_id, user_message, route, summary
			FROM (SELECT * FROM turns WHERE project_id = ? ORDER BY id DESC LIMIT 3)
			ORDER BY id`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var turn engine.Turn
			if err := rows.Scan(&turn.RunID, &turn.UserMessage, &turn.Route, &turn.Summary); err != nil {
				return err
			}
			state.RecentTurns = append(state.RecentTurns, turn)
		}
		return rows.Err()
	})
	return state, err
}

func (s *Store) SaveTurn(id string, turn engine.Turn) error {
	return s.transact(func(tx *sql.Tx) error {
		err := changed(tx.Exec(`
			INSERT INTO turns(project_id, run_id, user_message, route, summary)
			SELECT id, ?, ?, ?, ? FROM projects WHERE id = ?`,
			turn.RunID, turn.UserMessage, turn.Route, turn.Summary, id))
		if err != nil {
			return err
		}
		_, err = tx.Exec(`
			DELETE FROM turns WHERE project_id = ? AND id NOT IN
			(SELECT id FROM turns WHERE project_id = ? ORDER BY id DESC LIMIT 3)`, id, id)
		return err
	})
}

func (s *Store) SetPendingClarify(id string, pending *engine.PendingClarify) error {
	raw, err := json.Marshal(pending)
	if err != nil {
		return err
	}
	return changed(s.db.Exec("UPDATE projects SET pending_clarify_json = ?, updated_at = ? WHERE id = ?", string(raw), now(), id))
}

func (s *Store) SetPendingPlan(id string, pending *engine.PendingPlan) error {
	raw, err := json.Marshal(pending)
	if err != nil {
		return err
	}
	return changed(s.db.Exec("UPDATE projects SET pending_plan_json = ?, updated_at = ? WHERE id = ?", string(raw), now(), id))
}

// UpdatePendingPlan atomically updates pending_plan_json inside a SQLite transaction
// only when the stored pending plan still matches runID.
func (s *Store) UpdatePendingPlan(projectID, runID string, mutate func(*engine.PendingPlan) bool) error {
	return s.transact(func(tx *sql.Tx) error {
		var raw string
		if err := tx.QueryRow("SELECT pending_plan_json FROM projects WHERE id = ?", projectID).Scan(&raw); err != nil {
			return found(err)
		}
		var pp *engine.PendingPlan
		if err := json.Unmarshal([]byte(raw), &pp); err != nil {
			return err
		}
		if !pp.MatchesRun(runID) {
			return engine.ErrPlanStale
		}
		if !mutate(pp) {
			return nil
		}
		updated, err := json.Marshal(pp)
		if err != nil {
			return err
		}
		return changed(tx.Exec("UPDATE projects SET pending_plan_json = ?, updated_at = ? WHERE id = ?", string(updated), now(), projectID))
	})
}

// UpdatePendingPlanWithEvents atomically updates pending_plan_json and appends any events
// produced by mutate in the same SQLite transaction, only while pending_plan_json still matches runID.
func (s *Store) UpdatePendingPlanWithEvents(projectID, runID string, mutate func(*engine.PendingPlan) ([]events.Event, bool)) ([]events.Event, error) {
	var persisted []events.Event
	err := s.transact(func(tx *sql.Tx) error {
		var raw string
		if err := tx.QueryRow("SELECT pending_plan_json FROM projects WHERE id = ?", projectID).Scan(&raw); err != nil {
			return found(err)
		}
		var pp *engine.PendingPlan
		if err := json.Unmarshal([]byte(raw), &pp); err != nil {
			return err
		}
		if !pp.MatchesRun(runID) {
			return engine.ErrPlanStale
		}
		evts, ok := mutate(pp)
		if !ok {
			return nil
		}
		updated, err := json.Marshal(pp)
		if err != nil {
			return err
		}
		if err := changed(tx.Exec("UPDATE projects SET pending_plan_json = ?, updated_at = ? WHERE id = ?", string(updated), now(), projectID)); err != nil {
			return err
		}
		persisted = make([]events.Event, 0, len(evts))
		for _, e := range evts {
			seq, err := appendEvent(tx, e)
			if err != nil {
				return err
			}
			e.Seq = seq
			persisted = append(persisted, e)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return persisted, nil
}

func (s *Store) MarkClarifyUsed(id string) error {
	return changed(s.db.Exec("UPDATE projects SET clarify_used = 1, updated_at = ? WHERE id = ?", now(), id))
}
