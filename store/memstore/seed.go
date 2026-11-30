package memstore

import (
	"maps"
	"slices"
	"sort"
	"time"

	"appkitchen/engine"
	"appkitchen/store/seeddata"
)

func (db *DB) SeedNamespace(app string, seed map[string][]engine.Record) (int, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	if len(seed) == 0 || len(db.apps[app][seeddata.MarkerCollection]) != 0 {
		return 0, nil
	}
	rows, err := seeddata.Prepare(seed, func(string, int) (string, error) { return token("r_", 6) })
	if len(rows) == 0 || err != nil {
		return 0, err
	}
	staged := make(map[string][]storedRecord)
	for _, row := range rows {
		if _, ok := staged[row.Collection]; !ok {
			staged[row.Collection] = slices.Clone(db.apps[app][row.Collection])
		}
		if _, err := insertRecord(staged, row.Collection, row.ID, "seed", row.Data); err != nil {
			return 0, err
		}
	}
	staged[seeddata.MarkerCollection] = []storedRecord{{
		id: seeddata.MarkerID, created: time.Now().UTC(), raw: []byte("{}"), origin: "user",
	}}
	if db.apps[app] == nil {
		db.apps[app] = staged
	} else {
		maps.Copy(db.apps[app], staged)
	}
	return len(rows), nil
}

func (db *DB) ClearSeedData(app string) (int, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	count := 0
	for coll, rows := range db.apps[app] {
		remaining := slices.DeleteFunc(rows, func(row storedRecord) bool { return row.origin == "seed" })
		count += len(rows) - len(remaining)
		db.apps[app][coll] = remaining
	}
	return count, nil
}

func (db *DB) Collections(app string) ([]string, error) {
	db.mu.Lock()
	defer db.mu.Unlock()
	names := []string{}
	for coll, rows := range db.apps[app] {
		if coll != seeddata.MarkerCollection && len(rows) != 0 {
			names = append(names, coll)
		}
	}
	sort.Strings(names)
	return names, nil
}
