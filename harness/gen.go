//go:build ignore

package main

import (
	"log"
	"os"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

type asset struct {
	path, tag string
	loader    api.Loader
}

func main() {
	// The vanilla theme is never injected into React apps: its unlayered rules
	// override every Tailwind v4 @layer utility.
	theme := build(asset{"inject/base.css", "style", api.LoaderCSS})
	bridge := build(asset{"inject/bridge.js", "script", api.LoaderJS})
	runtime := bridge + build(asset{"inject/probe.js", "script", api.LoaderJS})
	if len(theme)+len(runtime) >= 24*1024 {
		log.Fatal("injection must be smaller than 24 KB")
	}
	write("vanilla-theme.gen.txt", theme)
	write("runtime.gen.txt", runtime)
	// Published apps get the bridge only: no console.error hook or MutationObserver.
	write("publish-runtime.gen.txt", bridge)
	write("export-runtime.gen.txt", build(asset{"inject/export.js", "script", api.LoaderJS}))
}

func build(file asset) string {
	raw, err := os.ReadFile(file.path)
	if err != nil {
		log.Fatal(err)
	}
	opts := api.TransformOptions{Loader: file.loader, MinifyWhitespace: true, MinifySyntax: true, LegalComments: api.LegalCommentsNone}
	if file.loader == api.LoaderJS {
		opts.Format = api.FormatIIFE
	}
	if file.path == "inject/probe.js" {
		opts.MinifyIdentifiers = true // Keep the expanded probe within the injection budget.
	}
	res := api.Transform(string(raw), opts)
	if len(res.Errors) != 0 {
		log.Fatalf("%s: %v", file.path, res.Errors)
	}
	body := strings.TrimSpace(string(res.Code))
	if strings.ContainsAny(body, "\r\n") || strings.Contains(strings.ToLower(body), "</"+file.tag) {
		log.Fatalf("%s cannot be inlined on one line", file.path)
	}
	return "<" + file.tag + ">" + body + "</" + file.tag + ">"
}

func write(name, content string) {
	if err := os.WriteFile(name, []byte(content), 0644); err != nil {
		log.Fatal(err)
	}
}
