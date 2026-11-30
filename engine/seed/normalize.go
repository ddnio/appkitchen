package seed

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"

	"appkitchen/engine"
)

// Field is one declared collection field. Type is "" when undeclared or unknown.
type Field struct{ Name, Type string }

const (
	TypeString  = "string"
	TypeNumber  = "number"
	TypeBoolean = "boolean"
	TypeDate    = "date"
	TypeArray   = "array"
)

var fieldName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

// Fields reads the declared fields of a collection. Planners emit several shapes:
// ["name", "price:number"], [{"name":"price","type":"number"}], or {"price":"number"}.
func Fields(raw any) []Field {
	var out []Field
	add := func(name string, typ any) {
		name = strings.TrimSpace(name)
		if fieldName.MatchString(name) {
			out = append(out, Field{name, normalizeType(typ)})
		}
	}
	switch fields := raw.(type) {
	case []string:
		for _, item := range fields {
			name, typ, _ := strings.Cut(item, ":")
			add(name, typ)
		}
	case []any:
		for _, item := range fields {
			switch item := item.(type) {
			case string:
				name, typ, _ := strings.Cut(item, ":")
				add(name, typ)
			case map[string]any:
				for _, key := range []string{"name", "key", "field", "id"} {
					if name, ok := item[key].(string); ok {
						add(name, item["type"])
						break
					}
				}
			}
		}
	case map[string]string:
		for name, typ := range fields {
			add(name, typ)
		}
	case map[string]any:
		for name, typ := range fields {
			if nested, ok := typ.(map[string]any); ok {
				typ = nested["type"]
			}
			add(name, typ)
		}
	}
	return out
}

func normalizeType(raw any) string {
	typ, _ := raw.(string)
	typ = strings.ToLower(strings.TrimSpace(typ))
	switch {
	case typ == "":
		return ""
	case strings.Contains(typ, "[]") || strings.Contains(typ, "array") || strings.Contains(typ, "list") || strings.Contains(typ, "数组"):
		return TypeArray
	case strings.Contains(typ, "bool") || strings.Contains(typ, "布尔"):
		return TypeBoolean
	case strings.Contains(typ, "date") || strings.Contains(typ, "time") || strings.Contains(typ, "日期") || strings.Contains(typ, "时间"):
		return TypeDate
	case containsAny(typ, "num", "int", "float", "double", "decimal", "money", "price", "amount", "数字", "数值", "金额", "整数"):
		return TypeNumber
	case containsAny(typ, "str", "text", "enum", "文本", "字符"):
		return TypeString
	}
	return ""
}

func containsAny(s string, parts ...string) bool {
	for _, part := range parts {
		if strings.Contains(s, part) {
			return true
		}
	}
	return false
}

// Stats counts what ValidateAndNormalize kept and dropped.
type Stats struct{ Kept, Dropped int }

type row struct {
	coll, key string
	values    engine.Record
	refs      []seedRef
	alive     bool
}

type seedRef string

// ValidateAndNormalize keeps the rows that match spec.Data. A row is dropped,
// never repaired, when it is not an object, has a value of the wrong declared type,
// is too large, or references a row that does not exist. Every kept row gets a
// deterministic id ("seed_<collection>_<n>"), and "$ref" links become those ids.
func ValidateAndNormalize(spec engine.Spec, decoded any) (Data, Stats) {
	var stats Stats
	root, _ := decoded.(map[string]any)
	if inner, ok := root["seed"].(map[string]any); ok {
		root = inner
	}
	var rows []*row
	keys := make(map[seedRef]*row)
	for _, coll := range spec.Data {
		items, _ := root[coll.Collection].([]any)
		declared := Fields(coll.Fields)
		types := make(map[string]string, len(declared))
		for _, f := range declared {
			types[f.Name] = f.Type
		}
		kept, limit := 0, rowLimit(coll.Collection)
		for _, item := range items {
			if kept >= limit {
				stats.Dropped++
				continue
			}
			r, ok := parseRow(coll.Collection, item, types, len(declared) > 0)
			if !ok || (r.key != "" && keys[seedRef(r.key)] != nil) {
				stats.Dropped++
				continue
			}
			if r.key != "" {
				keys[seedRef(r.key)] = r
			}
			rows = append(rows, r)
			kept++
		}
	}
	// A bare "<entity>_id" string that names a sibling's $key is a link too.
	for _, r := range rows {
		for name, value := range r.values {
			if key, ok := value.(string); ok && strings.HasSuffix(name, "_id") && keys[seedRef(key)] != nil {
				ref := seedRef(key)
				r.refs = append(r.refs, ref)
				r.values[name] = ref
			}
		}
	}
	// Drop rows whose references cannot resolve, until no more rows fall away.
	for changed := true; changed; {
		changed = false
		for _, r := range rows {
			if r.alive && !resolvable(r, keys) {
				r.alive, changed = false, true
				stats.Dropped++
			}
		}
	}
	ids := make(map[*row]string, len(rows))
	counts := make(map[string]int)
	for _, r := range rows {
		if r.alive {
			counts[r.coll]++
			ids[r] = fmt.Sprintf("seed_%s_%d", r.coll, counts[r.coll])
		}
	}
	out := make(Data)
	for _, r := range rows {
		if !r.alive {
			continue
		}
		record := make(engine.Record, len(r.values)+1)
		for name, value := range r.values {
			record[name], _ = mapReferences(value, func(ref seedRef) any { return ids[keys[ref]] })
		}
		record["id"] = ids[r]
		out[r.coll] = append(out[r.coll], record)
		stats.Kept++
	}
	if len(out) == 0 {
		return nil, stats
	}
	return out, stats
}

func resolvable(r *row, keys map[seedRef]*row) bool {
	for _, ref := range r.refs {
		if target := keys[ref]; target == nil || !target.alive || target == r {
			return false
		}
	}
	return true
}

func parseRow(coll string, item any, types map[string]string, strict bool) (*row, bool) {
	object, ok := item.(map[string]any)
	if !ok {
		return nil, false
	}
	// Checked before ids exist, so no kept row can link to an oversized one.
	if encoded, err := json.Marshal(object); err != nil || len(encoded) > MaxRowBytes {
		return nil, false
	}
	r := &row{coll: coll, values: engine.Record{}, alive: true}
	if key, exists := object["$key"]; exists {
		text, ok := key.(string)
		if !ok || strings.TrimSpace(text) == "" {
			return nil, false
		}
		r.key = strings.TrimSpace(text)
	}
	for name, value := range object {
		switch name {
		case "$key", "id", "created_at", "updated_at":
			continue
		}
		typ, declared := types[name]
		if (strict && !declared) || !fieldName.MatchString(name) || value == nil {
			continue // Unknown or empty fields are omitted, not fatal.
		}
		normalized, valid := mapReferences(value, func(ref seedRef) any {
			r.refs = append(r.refs, ref)
			return ref
		})
		if !valid || !typed(normalized, typ) {
			return nil, false
		}
		r.values[name] = normalized
	}
	if len(r.values) == 0 {
		return nil, false
	}
	return r, true
}

// mapReferences walks every retained value. The first pass records dependencies
// as seedRefs, and the second replaces them with the surviving rows' IDs.
func mapReferences(value any, resolve func(seedRef) any) (any, bool) {
	switch value := value.(type) {
	case seedRef:
		return resolve(value), true
	case string:
		text := strings.TrimSpace(value)
		if key, ok := strings.CutPrefix(text, "$ref:"); ok {
			if key = strings.TrimSpace(key); key != "" {
				return resolve(seedRef(key)), true
			}
			return nil, false
		}
		return value, text != "$ref"
	case map[string]any:
		if raw, exists := value["$ref"]; exists {
			key, ok := raw.(string)
			key = strings.TrimSpace(key)
			if !ok || key == "" || len(value) != 1 {
				return nil, false
			}
			return resolve(seedRef(key)), true
		}
		object := make(map[string]any, len(value))
		for name, item := range value {
			mapped, ok := mapReferences(item, resolve)
			if !ok {
				return nil, false
			}
			object[name] = mapped
		}
		return object, true
	case []any:
		items := make([]any, len(value))
		directRefs := 0
		for i, item := range value {
			mapped, ok := mapReferences(item, resolve)
			if !ok {
				return nil, false
			}
			if _, isRef := mapped.(seedRef); isRef {
				directRefs++
			}
			items[i] = mapped
		}
		// Direct reference lists cannot mix references and ordinary values.
		return items, directRefs == 0 || directRefs == len(items)
	}
	return value, true
}

func typed(value any, typ string) bool {
	switch typ {
	case TypeNumber:
		n, ok := value.(float64)
		return ok && !math.IsNaN(n) && !math.IsInf(n, 0)
	case TypeBoolean:
		_, ok := value.(bool)
		return ok
	case TypeString, TypeDate:
		if _, ok := value.(seedRef); ok {
			return typ == TypeString
		}
		s, ok := value.(string)
		return ok && (typ == TypeString || strings.TrimSpace(s) != "")
	case TypeArray:
		_, ok := value.([]any)
		return ok
	}
	return true
}
