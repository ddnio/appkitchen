package sqlitestore

import (
	"context"
	"database/sql"

	"appkitchen/engine"
	"appkitchen/store/seeddata"
)

func (s *Store) SeedNamespace(app string, seed map[string][]engine.Record) (int, error) {
	var count int
	err := s.transact(func(tx *sql.Tx) error {
		var err error
		count, err = seedNamespace(tx, app, seed)
		return err
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

func seedNamespace(tx *sql.Tx, app string, seed map[string][]engine.Record) (int, error) {
	if len(seed) == 0 {
		return 0, nil
	}
	result, err := tx.Exec(`
		INSERT INTO app_records(app_id, collection, id, data_json, created_at)
		VALUES (?, ?, ?, '{}', ?)
		ON CONFLICT (app_id, collection, id) DO NOTHING`, app, seeddata.MarkerCollection, seeddata.MarkerID, now())
	if err != nil {
		return 0, err
	}
	if inserted, err := result.RowsAffected(); err != nil || inserted == 0 {
		return 0, err
	}
	rows, err := seeddata.Prepare(seed, func(string, int) (string, error) { return token("r_") })
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		_, err := deleteRecord(context.Background(), tx, app, seeddata.MarkerCollection, seeddata.MarkerID)
		return 0, err
	}
	for _, row := range rows {
		if _, err := insertRecord(context.Background(), tx, app, row.Collection, row.ID, "seed", row.Data); err != nil {
			return 0, err
		}
	}
	return len(rows), nil
}

func (s *Store) ClearSeedData(app string) (int, error) {
	result, err := s.db.Exec("DELETE FROM app_records WHERE app_id = ? AND origin = 'seed'", app)
	if err != nil {
		return 0, err
	}
	count, err := result.RowsAffected()
	return int(count), err
}
