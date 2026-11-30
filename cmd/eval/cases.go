package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v5"
	"appkitchen/engine"
	"appkitchen/engine/agents"
)

//go:embed testdata/smoke.json
var smoke []byte

type evalCase struct {
	ID    string     `json:"id"`
	Title string     `json:"title"`
	Notes string     `json:"notes"`
	Turns []evalTurn `json:"turns"`
}
type evalTurn struct {
	Message     string         `json:"message"`
	ExpectRoute []string       `json:"expect_route"`
	Golden      []engine.Check `json:"golden"`
}

func schemaCompiler() (*jsonschema.Schema, error) {
	compiler := jsonschema.NewCompiler()
	compiler.Draft = jsonschema.Draft2020
	const path = "https://appkitchen.invalid/eval-case.schema.json"
	if err := compiler.AddResource(path, strings.NewReader(agents.EvalSchema())); err != nil {
		return nil, err
	}
	return compiler.Compile(path)
}

func parseCase(raw []byte, schema *jsonschema.Schema) (evalCase, error) {
	var c evalCase
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	var decoded any
	if err := dec.Decode(&decoded); err != nil {
		return c, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return c, fmt.Errorf("只允许一个 JSON 对象")
	}
	if err := schema.Validate(decoded); err != nil {
		return c, err
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, err
	}
	for i, turn := range c.Turns {
		if err := engine.ValidateCheckSemantics(turn.Golden); err != nil {
			return c, fmt.Errorf("turn %d: %w", i+1, err)
		}
	}
	return c, nil
}

func loadCases(dir string, useSmoke bool, filter string) ([]evalCase, error) {
	schema, err := schemaCompiler()
	if err != nil {
		return nil, err
	}
	if useSmoke {
		c, err := parseCase(smoke, schema)
		if err != nil {
			return nil, err
		}
		return filterCases([]evalCase{c}, filter)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var cases []evalCase
	ids := map[string]bool{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		// With an explicit selection, avoid opening unrelated case files.
		if filter != "" && !selected(strings.TrimSuffix(entry.Name(), ".json"), filter) {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		c, err := parseCase(raw, schema)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if ids[c.ID] {
			return nil, fmt.Errorf("重复题目 ID %s", c.ID)
		}
		ids[c.ID] = true
		cases = append(cases, c)
	}
	return filterCases(cases, filter)
}

func selected(id, filter string) bool {
	for _, key := range strings.Split(filter, ",") {
		key = strings.TrimSpace(key)
		if id == key || strings.HasPrefix(id, key+"-") {
			return true
		}
	}
	return false
}

func filterCases(cases []evalCase, filter string) ([]evalCase, error) {
	if len(cases) == 0 {
		return nil, fmt.Errorf("没有找到评测用例")
	}
	if filter == "" {
		return cases, nil
	}
	for _, key := range strings.Split(filter, ",") {
		found := false
		for _, c := range cases {
			if selected(c.ID, key) {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("找不到用例 %q", strings.TrimSpace(key))
		}
	}
	var filtered []evalCase
	for _, c := range cases {
		if selected(c.ID, filter) {
			filtered = append(filtered, c)
		}
	}
	return filtered, nil
}
