package sqlitestore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"strings"

	"appkitchen/engine"
	"modernc.org/sqlite"
)

type recordReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func (s *Store) GetRecord(app, coll, id string) (engine.Record, error) {
	return getRecord(context.Background(), s.db, app, coll, id)
}

func getRecord(ctx context.Context, db recordReader, app, coll, id string) (engine.Record, error) {
	var raw []byte
	if err := db.QueryRowContext(ctx,
		"SELECT data_json FROM app_records WHERE app_id = ? AND collection = ? AND id = ?",
		app, coll, id).Scan(&raw); err != nil {
		return nil, found(err)
	}
	return decodeRecord(raw)
}

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("atoms_json_equal", 2,
		func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
			var values [2]any
			for i, arg := range args {
				raw, ok := arg.(string)
				if !ok {
					return false, nil
				}
				dec := json.NewDecoder(strings.NewReader(raw))
				dec.UseNumber()
				if err := dec.Decode(&values[i]); err != nil {
					return nil, err
				}
			}
			return engine.EqualRecordValue(values[0], values[1]), nil
		})
}

// QueryRecords uses -1 for no limit and zero to return only the count.
func (s *Store) QueryRecords(app, coll string, where engine.Record, sort map[string]string, limit int) ([]engine.Record, int, error) {
	return s.QueryRecordsOrdered(context.Background(), app, coll, where, engine.SortFields(sort), limit)
}

func (s *Store) QueryRecordsOrdered(ctx context.Context, app, coll string, where engine.Record, order []engine.SortField, limit int) ([]engine.Record, int, error) {
	if err := engine.ValidateRecordQuery(order, limit); err != nil {
		return nil, 0, err
	}
	filter := "r.app_id = ? AND r.collection = ?"
	args := []any{app, coll}
	if len(where) != 0 {
		raw, err := json.Marshal(where)
		if err != nil {
			return nil, 0, engine.ErrInvalidQuery
		}
		filter += queryFieldFilters
		args = append(args, string(raw))
	}
	items := []engine.Record{}
	var total int
	if limit == 0 {
		err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM app_records r WHERE "+filter, args...).Scan(&total)
		return items, total, err
	}

	var ordering strings.Builder
	for _, key := range order {
		direction := " ASC, "
		if key.Direction == "desc" {
			direction = " DESC, "
		}
		ordering.WriteString(`COALESCE((SELECT CASE type WHEN 'integer' THEN 1 WHEN 'real' THEN 1
			WHEN 'false' THEN 2 WHEN 'true' THEN 2 WHEN 'text' THEN 3
			WHEN 'array' THEN 4 WHEN 'object' THEN 4 ELSE 0 END
			FROM json_each(r.data_json) WHERE key = ?), 0)` + direction)
		ordering.WriteString(`(SELECT value FROM json_each(r.data_json) WHERE key = ?)` + direction)
		args = append(args, key.Field, key.Field)
	}
	ordering.WriteString("r.created_at, r.rowid")
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, `
		WITH matches AS MATERIALIZED (SELECT r.rowid FROM app_records r WHERE `+filter+`),
		page AS (
			SELECT r.data_json, row_number() OVER (ORDER BY `+ordering.String()+`) AS seq
			FROM matches JOIN app_records r ON r.rowid = matches.rowid
			ORDER BY seq LIMIT ?
		)
		SELECT page.data_json, total FROM (SELECT count(*) AS total FROM matches)
		LEFT JOIN page ON TRUE ORDER BY page.seq`, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw, &total); err != nil {
			return nil, 0, err
		}
		if raw != nil {
			item, err := decodeRecord(raw)
			if err != nil {
				return nil, 0, err
			}
			items = append(items, item)
		}
	}
	return items, total, rows.Err()
}

// Compare each requested key against a present field with the same JSON type.
// SQLite's integer and real types both represent the JSON number type.
const queryFieldFilters = ` AND NOT EXISTS (
	SELECT 1 FROM json_each(?) AS wanted
	WHERE NOT EXISTS (
		SELECT 1 FROM json_each(r.data_json) AS field
		WHERE field.key = wanted.key AND CASE
			WHEN wanted.type IN ('integer', 'real')
				THEN field.type IN ('integer', 'real') AND field.value = wanted.value
			WHEN field.type <> wanted.type THEN FALSE
			WHEN wanted.type IN ('array', 'object') THEN atoms_json_equal(field.value, wanted.value)
			ELSE field.value IS wanted.value
		END
	)
)`
