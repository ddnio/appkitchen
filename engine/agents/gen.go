//go:build ignore

package main

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	assets := map[string]string{}
	for _, name := range []string{"base.css.md", "engineer-example.html", "steps.md", "eval-case.schema.json"} {
		data, err := os.ReadFile("../../contracts/" + name)
		if err != nil {
			log.Fatal(err)
		}
		assets[name] = string(data)
	}
	files := map[string]string{"kit/README.md": "../../runtime/kit/README.md"}
	if err := filepath.WalkDir("../../contracts/react-example/src", func(path string, entry os.DirEntry, err error) error {
		if err == nil && !entry.IsDir() {
			files[strings.TrimPrefix(path, "../../contracts/")] = path
		}
		return err
	}); err != nil {
		log.Fatal(err)
	}
	for name, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			log.Fatal(err)
		}
		assets[name] = string(data)
	}
	data, err := json.MarshalIndent(assets, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("assets.gen.json", append(data, '\n'), 0644); err != nil {
		log.Fatal(err)
	}
}
