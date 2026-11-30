package memstore

import (
	"context"
	"sort"

	"appkitchen/engine"
)

func findRecord(rows []storedRecord, id string) (*storedRecord, engine.Record, error) {
	for i := range rows {
		if rows[i].id == id {
			item, err := decodeRecord(rows[i].raw)
			return &rows[i], item, err
		}
	}
	return nil, nil, engine.ErrNotFound
}

func (db *DB) GetRecord(app, coll, id string) (engine.Record, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	_, item, err := findRecord(db.apps[app][coll], id)
	return item, err
}

// QueryRecords uses -1 for no limit and zero to return only the count.
func (db *DB) QueryRecords(app, coll string, where engine.Record, order map[string]string, limit int) ([]engine.Record, int, error) {
	return db.QueryRecordsOrdered(context.Background(), app, coll, where, engine.SortFields(order), limit)
}

func (db *DB) QueryRecordsOrdered(ctx context.Context, app, coll string, where engine.Record, order []engine.SortField, limit int) ([]engine.Record, int, error) {
	if err := engine.ValidateRecordQuery(order, limit); err != nil {
		return nil, 0, err
	}
	db.mu.Lock()
	rows := append([]storedRecord(nil), db.apps[app][coll]...)
	db.mu.Unlock()
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].created.Before(rows[j].created) })

	items := []engine.Record{}
	total := 0
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		if limit == 0 && len(where) == 0 {
			return items, len(rows), nil
		}
		item, err := decodeRecord(row.raw)
		if err != nil {
			return nil, 0, err
		}
		if matchesRecord(item, where) {
			total++
			if limit != 0 {
				items = append(items, item)
			}
		}
	}
	if len(order) != 0 {
		sort.SliceStable(items, func(i, j int) bool {
			for _, key := range order {
				delta := engine.CompareRecordValues(items[i][key.Field], items[j][key.Field])
				if delta != 0 {
					if key.Direction == "desc" {
						return delta > 0
					}
					return delta < 0
				}
			}
			return false
		})
	}
	if limit >= 0 && len(items) > limit {
		items = items[:limit]
	}
	return items, total, nil
}

func matchesRecord(item, where engine.Record) bool {
	for field, expected := range where {
		value, exists := item[field]
		if !exists || !engine.EqualRecordValue(value, expected) {
			return false
		}
	}
	return true
}
