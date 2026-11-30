package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"regexp"
	"sort"
	"strings"
)

type BatchOp struct {
	Op         string             `json:"op"`
	Collection string             `json:"collection"`
	ID         string             `json:"id,omitempty"`
	Data       Record             `json:"data,omitempty"`
	Ref        string             `json:"ref,omitempty"`
	If         map[string]any     `json:"if,omitempty"`
	Inc        map[string]float64 `json:"inc,omitempty"`
}

type BatchResult struct {
	Op         string `json:"op"`
	Collection string `json:"collection"`
	ID         string `json:"id"`
	Item       Record `json:"item,omitempty"`
}

var ErrInvalidBatchOp = errors.New("批处理操作不合法")
var ErrInvalidQuery = errors.New("查询参数不合法")

type ConditionFailedError struct {
	OpIndex int
}

func (e *ConditionFailedError) Error() string {
	return fmt.Sprintf("批处理条件不满足（第 %d 项）", e.OpIndex+1)
}

var (
	collectionName = regexp.MustCompile("^[a-z][a-z0-9_]{0,31}$")
	refName        = regexp.MustCompile("^[A-Za-z][A-Za-z0-9_]{0,31}$")
	batchReference = regexp.MustCompile("^[$]([$]?)([A-Za-z][A-Za-z0-9_]{0,31})[.]id$")
)

func ValidCollectionName(name string) bool {
	return collectionName.MatchString(name)
}

func ValidRecordID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.ContainsAny(id, "/\\")
}

func ValidateBatchOps(ops []BatchOp) error {
	refs := make(map[string]string)
	for i, op := range ops {
		var valid bool
		switch op.Op {
		case "add":
			valid = op.Data != nil && op.If == nil && op.Inc == nil
		case "update":
			valid = ValidRecordID(op.ID) && (op.Data != nil || len(op.Inc) > 0) && op.Ref == ""
		case "remove":
			valid = ValidRecordID(op.ID) && op.Ref == "" && op.Inc == nil
		}
		if !valid || !ValidCollectionName(op.Collection) {
			return InvalidBatchOp(i, "操作、集合或字段不合法")
		}
		if _, err := ResolveBatchOp(op, refs, i); err != nil {
			return err
		}
		if op.Ref != "" {
			if _, exists := refs[op.Ref]; exists || !refName.MatchString(op.Ref) {
				return InvalidBatchOp(i, "引用名称不合法或重复")
			}
			refs[op.Ref] = "placeholder"
		}
		for _, condition := range op.If {
			if comparisons, ok := condition.(map[string]any); ok {
				if len(comparisons) == 0 {
					return InvalidBatchOp(i, "比较条件不能为空")
				}
				for operator := range comparisons {
					switch operator {
					case "eq", "ne", "gt", "gte", "lt", "lte":
					default:
						return InvalidBatchOp(i, "未知的比较运算符 "+operator)
					}
				}
			}
		}
		for field, delta := range op.Inc {
			if _, overlap := op.Data[field]; overlap || IsRecordMetadata(field) || !finite(delta) {
				return InvalidBatchOp(i, "无效或冲突的自增字段 "+field)
			}
		}
	}
	return nil
}

func InvalidBatchOp(index int, reason string) error {
	return fmt.Errorf("%w（第 %d 项）: %s", ErrInvalidBatchOp, index+1, reason)
}

func IsRecordMetadata(key string) bool {
	switch key {
	case "id", "created_at", "updated_at", "_origin":
		return true
	default:
		return false
	}
}

// ResolveRecordValues replaces exact strings within JSON objects and arrays.
// The input and its keys are preserved.
func ResolveRecordValues(value any, replace func(string) (string, error)) (any, error) {
	switch value := value.(type) {
	case string:
		return replace(value)
	case map[string]any:
		out := make(Record, len(value))
		for key, field := range value {
			var err error
			out[key], err = ResolveRecordValues(field, replace)
			if err != nil {
				return nil, err
			}
		}
		return out, nil
	case []any:
		out := make([]any, len(value))
		for i, field := range value {
			var err error
			out[i], err = ResolveRecordValues(field, replace)
			if err != nil {
				return nil, err
			}
		}
		return out, nil
	default:
		return value, nil
	}
}

// ResolveBatchOp resolves references using ids from earlier successful adds.
func ResolveBatchOp(op BatchOp, refs map[string]string, index int) (BatchOp, error) {
	resolve := func(value string) (string, error) {
		match := batchReference.FindStringSubmatch(value)
		if match == nil {
			return value, nil
		}
		if match[1] == "$" {
			return value[1:], nil
		}
		id, ok := refs[match[2]]
		if !ok {
			return "", InvalidBatchOp(index, "未知或前向引用 "+value)
		}
		return id, nil
	}
	id, err := resolve(op.ID)
	if err != nil {
		return op, err
	}
	op.ID = id
	if op.Data != nil {
		data, err := ResolveRecordValues(op.Data, resolve)
		if err != nil {
			return op, err
		}
		op.Data = data.(Record)
	}
	return op, nil
}

// CheckBatchCondition evaluates predicates against the pre-mutation record.
func CheckBatchCondition(item Record, predicates map[string]any, index int) error {
	for key, condition := range predicates {
		value, exists := item[key]
		if !exists || !matchesCondition(value, condition) {
			return &ConditionFailedError{OpIndex: index}
		}
	}
	return nil
}

func matchesCondition(value, condition any) bool {
	comparisons, ok := condition.(map[string]any)
	if !ok {
		return EqualRecordValue(value, condition)
	}
	for operator, operand := range comparisons {
		switch operator {
		case "eq", "ne":
			if EqualRecordValue(value, operand) != (operator == "eq") {
				return false
			}
		default:
			result, comparable := compareScalar(value, operand)
			if !comparable || (operator == "gt" && result <= 0) ||
				(operator == "gte" && result < 0) || (operator == "lt" && result >= 0) ||
				(operator == "lte" && result > 0) {
				return false
			}
		}
	}
	return true
}

func ApplyBatchIncrements(item Record, increments map[string]float64, index int) error {
	for field, delta := range increments {
		number, ok := recordNumber(item[field])
		sum := number + delta
		if !ok || !finite(sum) {
			return InvalidBatchOp(index, "自增字段缺失、非数字或结果超出范围: "+field)
		}
		item[field] = sum
	}
	return nil
}

func finite(number float64) bool { return !math.IsNaN(number) && !math.IsInf(number, 0) }

func recordNumber(value any) (float64, bool) {
	if n, ok := value.(json.Number); ok {
		f, err := n.Float64()
		return f, err == nil && finite(f)
	}
	if value == nil {
		return 0, false
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return float64(v.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return float64(v.Uint()), true
	case reflect.Float32, reflect.Float64:
		return v.Float(), finite(v.Float())
	default:
		return 0, false
	}
}

func compareScalar(a, b any) (int, bool) {
	if x, ok := recordNumber(a); ok {
		if y, ok := recordNumber(b); ok {
			switch {
			case x < y:
				return -1, true
			case x > y:
				return 1, true
			default:
				return 0, true
			}
		}
	}
	if x, ok := a.(string); ok {
		if y, ok := b.(string); ok {
			return strings.Compare(x, y), true
		}
	}
	return 0, false
}

func EqualRecordValue(a, b any) bool {
	if result, ok := compareScalar(a, b); ok {
		return result == 0
	}
	switch a := a.(type) {
	case map[string]any:
		b, ok := b.(map[string]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for key, value := range a {
			other, exists := b[key]
			if !exists || !EqualRecordValue(value, other) {
				return false
			}
		}
		return true
	case []any:
		b, ok := b.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i, value := range a {
			if !EqualRecordValue(value, b[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}

type SortField struct {
	Field     string
	Direction string
}

// SortFields gives map-based store callers a deterministic priority.
// HTTP callers instead preserve the order of the sort object's keys.
func SortFields(fields map[string]string) []SortField {
	order := make([]SortField, 0, len(fields))
	for field, direction := range fields {
		order = append(order, SortField{field, direction})
	}
	sort.Slice(order, func(i, j int) bool { return order[i].Field < order[j].Field })
	return order
}

func ValidateRecordQuery(order []SortField, limit int) error {
	if limit < -1 {
		return ErrInvalidQuery
	}
	for _, key := range order {
		if key.Direction != "asc" && key.Direction != "desc" {
			return ErrInvalidQuery
		}
	}
	return nil
}

// CompareRecordValues mirrors SQLite's sorting of top-level JSON scalars.
func CompareRecordValues(a, b any) int {
	if result, ok := compareScalar(a, b); ok {
		return result
	}
	rank := func(value any) int {
		if _, ok := recordNumber(value); ok {
			return 1
		}
		switch value.(type) {
		case bool:
			return 2
		case string:
			return 3
		case []any, map[string]any:
			return 4
		default:
			return 0
		}
	}
	if delta := rank(a) - rank(b); delta != 0 {
		return delta
	}
	if a == nil {
		return 0
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return strings.Compare(string(x), string(y))
}
