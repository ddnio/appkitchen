package memstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"appkitchen/engine"
)

type DB struct {
	mu   sync.Mutex
	apps map[string]map[string][]storedRecord
}

type storedRecord struct {
	id      string
	created time.Time
	raw     []byte
	origin  string
}

func NewDB() *DB { return &DB{apps: make(map[string]map[string][]storedRecord)} }

func decodeRecord(raw []byte) (engine.Record, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var row engine.Record
	err := dec.Decode(&row)
	return row, err
}

func encodeRecord(row engine.Record) ([]byte, error) {
	raw, err := json.Marshal(row)
	if err == nil && len(raw) > engine.MaxRecordBytes {
		return nil, engine.ErrRecordTooLarge
	}
	return raw, err
}

func (db *DB) List(app, coll string) ([]engine.Record, error) {
	return db.list(app, coll, false)
}

func (db *DB) ListWithOrigin(app, coll string) ([]engine.Record, error) {
	return db.list(app, coll, true)
}

func (db *DB) list(app, coll string, withOrigin bool) ([]engine.Record, error) {
	db.mu.Lock()
	rows := append([]storedRecord(nil), db.apps[app][coll]...)
	db.mu.Unlock()
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].created.Before(rows[j].created) })
	items := make([]engine.Record, 0, len(rows))
	for _, row := range rows {
		item, err := decodeRecord(row.raw)
		if err != nil {
			return nil, err
		}
		if withOrigin {
			item["_origin"] = row.origin
		}
		items = append(items, item)
	}
	return items, nil
}

func (db *DB) Add(app, coll string, obj engine.Record) (engine.Record, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if db.apps[app] == nil {
		db.apps[app] = make(map[string][]storedRecord)
	}
	return addRecord(db.apps[app], coll, obj)
}

func addRecord(collections map[string][]storedRecord, coll string, obj engine.Record) (engine.Record, error) {
	id, err := token("r_", 6)
	if err != nil {
		return nil, err
	}
	return insertRecord(collections, coll, id, "user", obj)
}

func insertRecord(collections map[string][]storedRecord, coll, id, origin string, obj engine.Record) (engine.Record, error) {
	item := make(engine.Record, len(obj)+3)
	for key, value := range obj {
		if !engine.IsRecordMetadata(key) {
			item[key] = value
		}
	}
	now := time.Now().UTC()
	item["id"] = id
	item["created_at"] = now.Format(time.RFC3339Nano)
	item["updated_at"] = item["created_at"]
	raw, err := encodeRecord(item)
	if err != nil {
		return nil, err
	}
	collections[coll] = append(collections[coll], storedRecord{id, now, raw, origin})
	return decodeRecord(raw)
}

func (db *DB) Update(app, coll, id string, patch engine.Record) (engine.Record, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	return updateRecord(db.apps[app][coll], id, patch)
}

// Replace overwrites every field of a record except id and created_at; keys
// missing from data are deleted. It returns engine.ErrNotFound if the record is missing.
func (db *DB) Replace(app, coll, id string, data engine.Record) (engine.Record, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	return writeRecord(db.apps[app][coll], id, data, true)
}

func updateRecord(rows []storedRecord, id string, patch engine.Record) (engine.Record, error) {
	return writeRecord(rows, id, patch, false)
}

func writeRecord(rows []storedRecord, id string, patch engine.Record, replace bool) (engine.Record, error) {
	row, item, err := findRecord(rows, id)
	if err != nil {
		return nil, err
	}
	if replace {
		item = engine.Record{"id": item["id"], "created_at": item["created_at"]}
	}
	return saveRecord(row, item, patch)
}

func saveRecord(row *storedRecord, item, patch engine.Record) (engine.Record, error) {
	for key, value := range patch {
		if !engine.IsRecordMetadata(key) {
			item[key] = value
		}
	}
	item["updated_at"] = time.Now().UTC().Format(time.RFC3339Nano)
	raw, err := encodeRecord(item)
	if err != nil {
		return nil, err
	}
	row.raw = raw
	return decodeRecord(raw)
}

func (db *DB) Remove(app, coll, id string) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	removeRecord(db.apps[app], coll, id)
	return nil
}

func removeRecord(collections map[string][]storedRecord, coll, id string) error {
	rows := collections[coll]
	for i, row := range rows {
		if row.id == id {
			collections[coll] = slices.Delete(rows, i, i+1)
			return nil
		}
	}
	return engine.ErrNotFound
}

func (db *DB) Batch(ctx context.Context, app string, ops []engine.BatchOp) ([]engine.BatchResult, error) {
	if err := engine.ValidateBatchOps(ops); err != nil {
		return nil, err
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	staged := make(map[string][]storedRecord)
	results := make([]engine.BatchResult, 0, len(ops))
	refs := make(map[string]string)
	for index, op := range ops {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, ok := staged[op.Collection]; !ok {
			staged[op.Collection] = slices.Clone(db.apps[app][op.Collection])
		}
		op, err := engine.ResolveBatchOp(op, refs, index)
		if err != nil {
			return nil, err
		}
		result := engine.BatchResult{Op: op.Op, Collection: op.Collection, ID: op.ID}
		if op.Op == "add" {
			result.Item, err = addRecord(staged, op.Collection, op.Data)
			if err == nil {
				result.ID = result.Item["id"].(string)
				if op.Ref != "" {
					refs[op.Ref] = result.ID
				}
			}
		} else {
			result.Item, err = mutateBatchRecord(staged, op, index)
		}
		if err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(staged) > 0 {
		if db.apps[app] == nil {
			db.apps[app] = staged
		} else {
			maps.Copy(db.apps[app], staged)
		}
	}
	return results, nil
}

func mutateBatchRecord(collections map[string][]storedRecord, op engine.BatchOp, index int) (engine.Record, error) {
	row, item, err := findRecord(collections[op.Collection], op.ID)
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
		return nil, removeRecord(collections, op.Collection, op.ID)
	}
	if err := engine.ApplyBatchIncrements(item, op.Inc, index); err != nil {
		return nil, err
	}
	return saveRecord(row, item, op.Data)
}

func (db *DB) DeletePrefix(prefix string) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	for app := range db.apps {
		if strings.HasPrefix(app, prefix) {
			delete(db.apps, app)
		}
	}
	return nil
}

var _ engine.DBStore = (*DB)(nil)
