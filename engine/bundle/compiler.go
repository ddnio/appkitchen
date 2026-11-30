// Package bundle compiles a generated application into a self-contained HTML document.
package bundle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type Mode string

const (
	ModeVerify  Mode = "verify"
	ModePublish Mode = "publish"
)

type BuildInput struct {
	Files    map[string]string
	Entry    string // Defaults to src/main.tsx.
	ExtraCSS string
	Mode     Mode // Defaults to ModeVerify.
}

// BuildDiagnostic uses 1-based lines and columns, or zero for an unknown location.
type BuildDiagnostic struct {
	File    string
	Line    int
	Col     int
	Message string
}

type BuildOutput struct {
	HTML         string
	JS           string
	CSS          string
	SourceMap    []byte
	ESBuildMS    int64
	TailwindMS   int64
	JSLineOffset int // 1-based HTML line where the first JavaScript line starts.
	Diagnostics  []BuildDiagnostic
}

// Builder compiles a project for verification or publication.
type Builder interface {
	Build(context.Context, BuildInput) (*BuildOutput, error)
}

type Compiler struct {
	runtimeDir   string
	tailwind     *tailwindClient
	pkgMu        sync.Mutex
	pkgCacheDir  string
	pkgInstaller pkgInstallFunc
	installSem   chan struct{}
	inFlight     map[string]*pkgInstallFlight
}

// NewCompiler uses the given runtime, or discovers one in a parent of the working directory.
func NewCompiler(runtimeDir string) (*Compiler, error) {
	if runtimeDir == "" {
		dir, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		for {
			candidate := filepath.Join(dir, "runtime")
			if validRuntime(candidate) {
				runtimeDir = candidate
				break
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				return nil, errors.New("bundle: could not find runtime/tailwind-sidecar.mjs and runtime/node_modules")
			}
			dir = parent
		}
	}
	dir, err := filepath.Abs(runtimeDir)
	if err != nil {
		return nil, err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	if !validRuntime(dir) {
		return nil, fmt.Errorf("bundle: %s must contain tailwind-sidecar.mjs and node_modules", dir)
	}
	return &Compiler{
		runtimeDir:   dir,
		tailwind:     newTailwindClient(dir),
		pkgCacheDir:  filepath.Join(dir, ".pkg-cache"),
		pkgInstaller: defaultNPMInstall,
		installSem:   make(chan struct{}, 1),
		inFlight:     make(map[string]*pkgInstallFlight),
	}, nil
}

// RuntimeDir is the resolved runtime directory the compiler builds against.
func (c *Compiler) RuntimeDir() string { return c.runtimeDir }

// PkgCacheDir returns the directory used for on-demand npm package caching.
func (c *Compiler) PkgCacheDir() string { return c.currentPkgCacheDir() }

// SetPkgCacheDir configures the directory used to cache dynamically installed npm packages.
// Passing an empty string resets it to <runtimeDir>/.pkg-cache.
func (c *Compiler) SetPkgCacheDir(dir string) {
	c.pkgMu.Lock()
	defer c.pkgMu.Unlock()
	trimmed := strings.TrimSpace(dir)
	if trimmed == "" {
		c.pkgCacheDir = filepath.Join(c.runtimeDir, ".pkg-cache")
		return
	}
	c.pkgCacheDir = resolveCachePath(trimmed)
}

func validRuntime(dir string) bool {
	script, err := os.Stat(filepath.Join(dir, "tailwind-sidecar.mjs"))
	if err != nil || !script.Mode().IsRegular() {
		return false
	}
	modules, err := os.Stat(filepath.Join(dir, "node_modules"))
	return err == nil && modules.IsDir()
}

// Build returns a partial output with diagnostics when compilation fails.
// The caller may run builds concurrently. Tailwind requests share a small sidecar pool.
func (c *Compiler) Build(ctx context.Context, in BuildInput) (*BuildOutput, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.tailwind.checkOpen(); err != nil {
		return nil, err
	}
	out := &BuildOutput{}
	if in.Mode != "" && in.Mode != ModeVerify && in.Mode != ModePublish {
		return out, fmt.Errorf("bundle: unknown build mode %q", in.Mode)
	}
	files, paths, err := normalizeFiles(in.Files)
	if err != nil {
		return out, err
	}
	entry := in.Entry
	if entry == "" {
		entry = "src/main.tsx"
	}
	entry = cleanPath(entry)
	publish := in.Mode == ModePublish

	start := time.Now()
	cacheDir, installErrors, limitDiag, err := c.ensurePackages(ctx, files)
	if err != nil {
		return out, err
	}
	if limitDiag != "" {
		out.ESBuildMS = time.Since(start).Milliseconds()
		out.Diagnostics = []BuildDiagnostic{{Message: limitDiag}}
		return out, fmt.Errorf("esbuild: %s", limitDiag)
	}
	js, importedCSS, sourceMap, diagnostics := buildJS(c.runtimeDir, cacheDir, files, entry, publish, allowDynamicNPM(), installErrors)
	out.ESBuildMS = time.Since(start).Milliseconds()
	out.Diagnostics = diagnostics
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if len(diagnostics) > 0 {
		return out, fmt.Errorf("esbuild: %s", diagnostics[0].Message)
	}
	out.JS, out.SourceMap = js, sourceMap

	request := tailwindRequest{Files: make([]tailwindFile, 0, len(paths)), ExtraCSS: in.ExtraCSS, Minify: publish}
	for _, name := range paths {
		switch path.Ext(name) {
		case ".tsx", ".ts", ".jsx", ".js", ".css":
			request.Files = append(request.Files, tailwindFile{Path: name, Content: files[name]})
		}
	}
	response, err := c.tailwind.compile(ctx, request)
	if err != nil {
		if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			out.Diagnostics = []BuildDiagnostic{{Message: err.Error()}}
		}
		return out, err
	}
	out.TailwindMS = response.MS
	out.CSS = response.CSS
	if importedCSS != "" {
		out.CSS += "\n" + importedCSS
	}
	if totalOut := len(out.JS) + len(out.CSS); totalOut > maxOutputBundleSize {
		msg := fmt.Sprintf("compiled bundle output exceeds max size (%d > %d bytes)", totalOut, maxOutputBundleSize)
		out.Diagnostics = []BuildDiagnostic{{Message: msg}}
		return out, fmt.Errorf("esbuild: %s", msg)
	}
	out.HTML, out.JSLineOffset = assembleHTML(out.JS, out.CSS, !publish)
	return out, nil
}

// canaryFiles is a one-file app that needs React from node_modules, the JSX runtime and one
// arbitrary Tailwind utility, so a passing canary proves esbuild resolution, Node and the sidecar.
var canaryFiles = map[string]string{"src/main.tsx": `import { createRoot } from "react-dom/client";
createRoot(document.getElementById("root")!).render(<p className="p-[3px]">ok</p>);
`}

// Canary runs a tiny real build. The server advertises react_ready only after it passes,
// so an empty node_modules or a missing node binary is reported at startup.
func (c *Compiler) Canary(ctx context.Context) error {
	out, err := c.Build(ctx, BuildInput{Files: canaryFiles, Mode: ModePublish})
	if err != nil {
		return fmt.Errorf("bundle canary: %w", err)
	}
	if !strings.Contains(out.JS, "createRoot") || !strings.Contains(out.CSS, `.p-\[3px\]`) ||
		!strings.Contains(out.HTML, `<div id="root">`) {
		return errors.New("bundle canary: build output is missing React, Tailwind CSS or the document shell")
	}
	return nil
}

func (c *Compiler) Close() error {
	return c.tailwind.close()
}

func normalizeFiles(input map[string]string) (map[string]string, []string, error) {
	files := make(map[string]string, len(input))
	paths := make([]string, 0, len(input))
	for original, content := range input {
		name := cleanPath(original)
		if !localPath(name) {
			return nil, nil, fmt.Errorf("bundle: invalid project path %q", original)
		}
		if _, exists := files[name]; exists {
			return nil, nil, fmt.Errorf("bundle: duplicate project path %q", name)
		}
		files[name] = content
		paths = append(paths, name)
	}
	slices.Sort(paths)
	return files, paths, nil
}

func cleanPath(name string) string {
	return path.Clean(strings.TrimLeft(strings.ReplaceAll(name, "\\", "/"), "/"))
}

func localPath(name string) bool {
	return name != "." && name != ".." && !strings.HasPrefix(name, "../") &&
		!strings.HasPrefix(name, "/") && !strings.ContainsAny(name, "\x00\\")
}
