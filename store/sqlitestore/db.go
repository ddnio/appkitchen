package sqlitestore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"appkitchen/engine"
)

const (
	// LiveMaxRecordBytes caps the encoded JSON size of a single user record in public live_* namespaces.
	LiveMaxRecordBytes = 8 * 1024
	// LiveMaxRecords caps total non-meta records in a single public live_* namespace.
	LiveMaxRecords = 2000
)

var (
	ErrLiveRecordTooLarge  = errors.New("单条记录大小超过限制")
	ErrDemoCapacityReached = errors.New("演示应用数据已达上限")
)

func isLiveNamespace(app string) bool {
	return strings.HasPrefix(app, "live_")
}

func (s *Store) Collections(appID string) ([]string, error) {
	rows, err := s.db.Query("SELECT DISTINCT collection FROM app_records WHERE app_id = ? AND collection <> '_atoms_meta' ORDER BY collection", appID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	collections := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		collections = append(collections, name)
	}
	return collections, rows.Err()
}

func (s *Store) List(app, coll string) ([]engine.Record, error) {
	return s.list(app, coll, false)
}

func (s *Store) ListWithOrigin(app, coll string) ([]engine.Record, error) {
	return s.list(app, coll, true)
}

func (s *Store) list(app, coll string, withOrigin bool) ([]engine.Record, error) {
	rows, err := s.db.Query(`
		SELECT data_json, origin FROM app_records WHERE app_id = ? AND collection = ? ORDER BY created_at, rowid`, app, coll)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []engine.Record{}
	for rows.Next() {
		var raw []byte
		var origin string
		if err := rows.Scan(&raw, &origin); err != nil {
			return nil, err
		}
		item, err := decodeRecord(raw)
		if err != nil {
			return nil, err
		}
		if withOrigin {
			item["_origin"] = origin
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Store) Add(app, coll string, obj engine.Record) (engine.Record, error) {
	if isLiveNamespace(app) {
		var item engine.Record
		err := s.transact(func(tx *sql.Tx) error {
			var err error
			item, err = addRecordTx(context.Background(), tx, app, coll, obj)
			return err
		})
		if err != nil {
			return nil, err
		}
		return item, nil
	}
	return addRecord(context.Background(), s.db, app, coll, obj)
}

type recordWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func checkLiveCapacity(ctx context.Context, tx *sql.Tx, app string) error {
	if !isLiveNamespace(app) {
		return nil
	}
	var count int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM app_records WHERE app_id = ? AND collection <> '_atoms_meta'", app).Scan(&count); err != nil {
		return err
	}
	if count >= LiveMaxRecords {
		return ErrDemoCapacityReached
	}
	return nil
}

func addRecordTx(ctx context.Context, tx *sql.Tx, app, coll string, obj engine.Record) (engine.Record, error) {
	if err := checkLiveCapacity(ctx, tx, app); err != nil {
		return nil, err
	}
	return addRecord(ctx, tx, app, coll, obj)
}

func addRecord(ctx context.Context, db recordWriter, app, coll string, obj engine.Record) (engine.Record, error) {
	id, err := token("r_")
	if err != nil {
		return nil, err
	}
	return insertRecord(ctx, db, app, coll, id, "user", obj)
}

func insertRecord(ctx context.Context, db recordWriter, app, coll, id, origin string, obj engine.Record) (engine.Record, error) {
	item := make(engine.Record, len(obj)+3)
	for key, value := range obj {
		if !engine.IsRecordMetadata(key) {
			item[key] = value
		}
	}
	at := now()
	item["id"] = id
	item["created_at"] = timestamp(at).Format(time.RFC3339Nano)
	item["updated_at"] = item["created_at"]
	raw, err := encodeRecordForApp(app, origin, item)
	if err != nil {
		return nil, err
	}
	_, err = db.ExecContext(ctx, "INSERT INTO app_records(app_id, collection, id, data_json, created_at, origin) VALUES (?, ?, ?, ?, ?, ?)",
		app, coll, id, string(raw), at, origin)
	if err != nil {
		return nil, err
	}
	return decodeRecord(raw)
}

func (s *Store) Update(app, coll, id string, patch engine.Record) (engine.Record, error) {
	var item engine.Record
	err := s.transact(func(tx *sql.Tx) error {
		var err error
		item, err = updateRecord(context.Background(), tx, app, coll, id, patch)
		return err
	})
	if err != nil {
		return nil, err
	}
	return item, nil
}

// Replace overwrites every field of a record except id and created_at; keys
// missing from data are deleted. It returns engine.ErrNotFound if the record is missing.
func (s *Store) Replace(app, coll, id string, data engine.Record) (engine.Record, error) {
	var item engine.Record
	err := s.transact(func(tx *sql.Tx) error {
		var err error
		item, err = writeRecord(context.Background(), tx, app, coll, id, data, true)
		return err
	})
	if err != nil {
		return nil, err
	}
	return item, nil
}

func updateRecord(ctx context.Context, tx *sql.Tx, app, coll, id string, patch engine.Record) (engine.Record, error) {
	return writeRecord(ctx, tx, app, coll, id, patch, false)
}

func writeRecord(ctx context.Context, tx *sql.Tx, app, coll, id string, patch engine.Record, replace bool) (engine.Record, error) {
	item, err := getRecord(ctx, tx, app, coll, id)
	if err != nil {
		return nil, err
	}
	if replace {
		item = engine.Record{"id": item["id"], "created_at": item["created_at"]}
	}
	return saveRecord(ctx, tx, app, coll, id, item, patch)
}

func saveRecord(ctx context.Context, tx *sql.Tx, app, coll, id string, item, patch engine.Record) (engine.Record, error) {
	for key, value := range patch {
		if !engine.IsRecordMetadata(key) {
			item[key] = value
		}
	}
	item["updated_at"] = timestamp(now()).Format(time.RFC3339Nano)
	updated, err := encodeRecordForApp(app, "user", item)
	if err != nil {
		return nil, err
	}
	if err := changed(tx.ExecContext(ctx, "UPDATE app_records SET data_json = ? WHERE app_id = ? AND collection = ? AND id = ?",
		string(updated), app, coll, id)); err != nil {
		return nil, err
	}
	return decodeRecord(updated)
}

func (s *Store) Remove(app, coll, id string) error {
	_, err := deleteRecord(context.Background(), s.db, app, coll, id)
	return err
}

func deleteRecord(ctx context.Context, db recordWriter, app, coll, id string) (sql.Result, error) {
	return db.ExecContext(ctx, "DELETE FROM app_records WHERE app_id = ? AND collection = ? AND id = ?", app, coll, id)
}

func (s *Store) Batch(ctx context.Context, app string, ops []engine.BatchOp) ([]engine.BatchResult, error) {
	if err := engine.ValidateBatchOps(ops); err != nil {
		return nil, err
	}
	results := make([]engine.BatchResult, 0, len(ops))
	err := s.transactContext(ctx, func(tx *sql.Tx) error {
		refs := make(map[string]string)
		for index, op := range ops {
			op, err := engine.ResolveBatchOp(op, refs, index)
			if err != nil {
				return err
			}
			result := engine.BatchResult{Op: op.Op, Collection: op.Collection, ID: op.ID}
			if op.Op == "add" {
				result.Item, err = addRecordTx(ctx, tx, app, op.Collection, op.Data)
				if err == nil {
					result.ID = result.Item["id"].(string)
					if op.Ref != "" {
						refs[op.Ref] = result.ID
					}
				}
			} else {
				result.Item, err = mutateBatchRecord(ctx, tx, app, op, index)
			}
			if err != nil {
				return err
			}
			results = append(results, result)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

func mutateBatchRecord(ctx context.Context, tx *sql.Tx, app string, op engine.BatchOp, index int) (engine.Record, error) {
	item, err := getRecord(ctx, tx, app, op.Collection, op.ID)
	if op.If != nil && errors.Is(err, engine.ErrNotFound) {
		return nil, &engine.ConditionFailedError{OpIndex: index}
	}
	if err != nil {
		return nil, err
	}
	if err := engine.CheckBatchCondition(item, op.If, index); err != nil {
		return nil, err
	}
	if op.Op == "remove" {
		return nil, changed(deleteRecord(ctx, tx, app, op.Collection, op.ID))
	}
	if err := engine.ApplyBatchIncrements(item, op.Inc, index); err != nil {
		return nil, err
	}
	return saveRecord(ctx, tx, app, op.Collection, op.ID, item, op.Data)
}

func (s *Store) DeletePrefix(prefix string) error {
	_, err := s.db.Exec("DELETE FROM app_records WHERE substr(app_id, 1, length(?)) = ?", prefix, prefix)
	return err
}

func decodeRecord(raw []byte) (engine.Record, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var item engine.Record
	err := dec.Decode(&item)
	return item, err
}

func encodeRecord(item engine.Record) ([]byte, error) {
	raw, err := json.Marshal(item)
	if err == nil && len(raw) > engine.MaxRecordBytes {
		return nil, engine.ErrRecordTooLarge
	}
	return raw, err
}

func encodeRecordForApp(app, origin string, item engine.Record) ([]byte, error) {
	raw, err := json.Marshal(item)
	if err != nil {
		return nil, err
	}
	if origin == "user" && isLiveNamespace(app) {
		if len(raw) > LiveMaxRecordBytes {
			return nil, ErrLiveRecordTooLarge
		}
		return raw, nil
	}
	if len(raw) > engine.MaxRecordBytes {
		return nil, engine.ErrRecordTooLarge
	}
	return raw, nil
}
