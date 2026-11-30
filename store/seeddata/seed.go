// Package seeddata resolves cross-collection seed references for stores and exports.
package seeddata

import (
	"fmt"
	"sort"
	"strings"

	"appkitchen/engine"
)

const MarkerCollection = "_atoms_meta"
const MarkerID = "_seed_marker"

type Row struct {
	Collection string        `json:"collection"`
	ID         string        `json:"id"`
	Data       engine.Record `json:"data"`
}

// Prepare keeps ids from the seed normalizer and allocates any missing ids
// before resolving links, so input order does not constrain references.
func Prepare(seed map[string][]engine.Record, newID func(collection string, index int) (string, error)) ([]Row, error) {
	collections := make([]string, 0, len(seed))
	for collection := range seed {
		if !engine.ValidCollectionName(collection) {
			return nil, fmt.Errorf("invalid seed collection %q", collection)
		}
		collections = append(collections, collection)
	}
	sort.Strings(collections)
	refs := make(map[string]string)
	explicitIDs := make(map[string]string)
	var rows []Row
	for _, collection := range collections {
		ids := make(map[string]bool)
		for index, data := range seed[collection] {
			if data == nil {
				return nil, fmt.Errorf("invalid seed record %s:%d", collection, index)
			}
			id, ok := data["id"].(string)
			if supplied, exists := data["id"]; exists {
				if !ok || !engine.ValidRecordID(id) {
					return nil, fmt.Errorf("invalid seed id %v in %s", supplied, collection)
				}
				explicitIDs[id] = id
				explicitIDs[collection+":"+id] = id
			} else {
				var err error
				id, err = newID(collection, index)
				if err != nil {
					return nil, err
				}
			}
			if ids[id] {
				return nil, fmt.Errorf("duplicate seed id %q in %s", id, collection)
			}
			ids[id] = true
			refs[fmt.Sprintf("%s:%d", collection, index)] = id
			if label, exists := data["$key"]; exists {
				key, ok := label.(string)
				key = strings.TrimSpace(key)
				if !ok || key == "" || strings.Contains(key, ":") || refs[key] != "" {
					return nil, fmt.Errorf("invalid or duplicate seed key %v", label)
				}
				refs[key] = id
			}
			rows = append(rows, Row{Collection: collection, ID: id, Data: data})
		}
	}
	resolve := func(key string) (string, error) {
		id, ok := refs[key]
		if !ok {
			id, ok = explicitIDs[key]
			if !ok {
				return "", fmt.Errorf("unknown seed reference %q", key)
			}
		}
		return id, nil
	}
	for i := range rows {
		data := make(engine.Record, len(rows[i].Data))
		for field, value := range rows[i].Data {
			if field == "$key" || engine.IsRecordMetadata(field) {
				continue
			}
			resolved, err := resolveValue(value, resolve)
			if err != nil {
				return nil, err
			}
			data[field] = resolved
		}
		rows[i].Data = data
	}
	return rows, nil
}

func resolveValue(value any, resolve func(string) (string, error)) (any, error) {
	switch value := value.(type) {
	case string:
		if strings.HasPrefix(value, "$$ref:") {
			return value[1:], nil
		}
		if key, ok := strings.CutPrefix(value, "$ref:"); ok {
			return resolve(key)
		}
	case map[string]any:
		if key, ok := value["$ref"]; ok && len(value) == 1 {
			if name, ok := key.(string); ok {
				return resolve(name)
			}
			return nil, fmt.Errorf("invalid seed reference %v", key)
		}
		obj := make(engine.Record, len(value))
		for key, field := range value {
			var err error
			obj[key], err = resolveValue(field, resolve)
			if err != nil {
				return nil, err
			}
		}
		return obj, nil
	case []any:
		items := make([]any, len(value))
		for i, item := range value {
			var err error
			items[i], err = resolveValue(item, resolve)
			if err != nil {
				return nil, err
			}
		}
		return items, nil
	}
	return value, nil
}
