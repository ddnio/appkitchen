// Package seed generates platform-owned demo records for a spec's collections.
// Generated apps never seed themselves; the platform applies these rows to
// development and screenshot namespaces, never to acceptance-check namespaces.
package seed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"appkitchen/engine"
	"appkitchen/engine/agents"
	"appkitchen/engine/llm"
)

// Kind routes seed requests to the fast model.
const Kind llm.Kind = "seeding"

const (
	Timeout   = 45 * time.Second
	MaxTokens = 4000
	// MaxRows caps the rows kept per collection; the prompt asks for 4–8.
	MaxRows = 12
	// MaxRowBytes caps one encoded seed record.
	MaxRowBytes = 8 * 1024
)

// Data maps a collection name to its seed records.
type Data = map[string][]engine.Record

// ErrNoRows reports a reply in which no row survived validation.
var ErrNoRows = errors.New("演示数据没有可用记录")

const system = `seed@v1
你是演示数据生成器。为给定应用的每个数据集合生成真实、贴合领域的中文演示数据，只返回 JSON 对象：{"seed":{"<collection>":[记录, ...]}}。
- 每个集合 4–8 条记录。只使用该集合 fields 列出的字段名，值类型与字段类型一致：数字写 JSON 数字（不带单位和货币符号），布尔写 true/false，日期写 "YYYY-MM-DD" 或 RFC3339 字符串，并落在 today 之前 30 天内。
- app_settings、settings、config、preferences、app_config、user_settings、theme_settings 是单例集合，最多生成 1 条记录。
- 每条记录带 "$key"，格式为 "<collection>-<序号>"（如 "customers-1"），全局唯一。
- 字符串关联字段（如 customer_id、product_id）写 {"$ref":"目标记录的 $key"}，只能引用本次生成的记录；先生成被引用的集合。数字字段不能引用记录。
- 不要输出 id、created_at、updated_at 字段，不要输出注释或 Markdown。
- 内容具体可信：真实感的中文姓名、商品、地点、备注和金额；状态、分类类字段覆盖多种取值，让首屏的统计、筛选和图表都有内容。数量和金额符合该领域的常识。
- 不要出现"示例""测试""demo""xxx"等占位字样。`

// Request builds the fast-model request for a spec.
func Request(client llm.Client, spec engine.Spec, userMessage string) llm.Req {
	collections := make([]map[string]any, 0, len(spec.Data))
	for _, coll := range spec.Data {
		collections = append(collections, map[string]any{"collection": coll.Collection, "fields": coll.Fields})
	}
	features := make([]string, 0, len(spec.Features))
	for _, f := range spec.Features {
		features = append(features, f.Title)
	}
	input := map[string]any{
		"app_name": spec.AppName, "summary": spec.Summary, "features": features,
		"user_message": agents.Limit(userMessage, 600), "collections": collections,
		"today": time.Now().Format("2006-01-02"),
	}
	return llm.Req{
		Kind: Kind, Model: llm.ModelFor(client, Kind), SchemaName: "seed", Schema: Schema(spec),
		MaxTokens: MaxTokens, Timeout: Timeout,
		Messages: []llm.Message{{Role: "system", Content: system}, {Role: "user", Content: agents.Context(input)}},
	}
}

// Schema is the loose response schema; ValidateAndNormalize does the real checks.
func Schema(spec engine.Spec) map[string]any {
	properties := make(map[string]any, len(spec.Data))
	for _, coll := range spec.Data {
		properties[coll.Collection] = map[string]any{"type": "array", "items": map[string]any{"type": "object"}, "maxItems": rowLimit(coll.Collection)}
	}
	return map[string]any{
		"type": "object", "required": []string{"seed"},
		"properties": map[string]any{"seed": map[string]any{"type": "object", "properties": properties}},
	}
}

func rowLimit(collection string) int {
	switch strings.ToLower(collection) {
	case "app_settings", "settings", "config", "preferences", "app_config", "user_settings", "theme_settings":
		return 1
	default:
		return MaxRows
	}
}

// Generate asks the fast model for demo rows and returns only rows that match the
// spec. It returns nil without calling the model when the spec has no collections.
func Generate(ctx context.Context, client llm.Client, spec engine.Spec, userMessage string) (Data, error) {
	if len(spec.Data) == 0 {
		return nil, nil
	}
	if client == nil {
		return nil, errors.New("缺少 LLM 客户端")
	}
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	text, err := client.Complete(ctx, Request(client, spec, userMessage))
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	decoded, err := Parse(text)
	if err != nil {
		return nil, err
	}
	data, _ := ValidateAndNormalize(spec, decoded)
	if len(data) == 0 {
		return nil, ErrNoRows
	}
	return data, nil
}

// Parse extracts the outermost JSON object from a model reply.
func Parse(text string) (any, error) {
	start, end := strings.IndexByte(text, '{'), strings.LastIndexByte(text, '}')
	if start < 0 || end < start {
		return nil, fmt.Errorf("演示数据不是 JSON 对象")
	}
	var decoded any
	if err := json.Unmarshal([]byte(text[start:end+1]), &decoded); err != nil {
		return nil, fmt.Errorf("演示数据 JSON 无效：%w", err)
	}
	return decoded, nil
}
