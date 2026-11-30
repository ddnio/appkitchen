package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCaseSchemaAndSemanticRules(t *testing.T) {
	schema, err := schemaCompiler()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseCase(smoke, schema); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, key, replacement, want string }{
		{"additional", "\"title\":", "\"unexpected\":true,\"title\":", "additionalProperties"},
		{"planner target", "\"placeholder\": \"要做什么？\"", "\"testid\": \"todo-input\"", "oneOf"},
		{"missing snapshot", "{\"op\": \"expect_text\", \"value\": \"今日待办清单\"}", "{\"op\":\"expect_text_changed\",\"from\":\"missing\"}", "未提前 snapshot"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.Replace(string(smoke), tc.key, tc.replacement, 1)
			if _, err := parseCase([]byte(raw), schema); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, wanted %s", err, tc.want)
			}
		})
	}
	valid, err := parseCase(smoke, schema)
	if err != nil {
		t.Fatal(err)
	}
	valid.Turns[0].Golden = append(valid.Turns[0].Golden, valid.Turns[0].Golden[0])
	duplicate, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseCase(duplicate, schema); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatal(err)
	}
}
