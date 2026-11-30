package bundle

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func NewTestCompiler(t *testing.T) *Compiler {
	t.Helper()
	compiler, err := NewCompiler("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := compiler.Close(); err != nil {
			t.Error(err)
		}
	})
	return compiler
}

func LoadTestFixture(t *testing.T, compiler *Compiler) map[string]string {
	t.Helper()
	root := filepath.Join(compiler.runtimeDir, "fixture")
	files := make(map[string]string)
	err := filepath.WalkDir(filepath.Join(root, "src"), func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, name)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = string(raw)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestBuildFixtureModes(t *testing.T) {
	c := NewTestCompiler(t)
	in := BuildInput{
		Files:    LoadTestFixture(t, c),
		Mode:     ModeVerify,
		ExtraCSS: ".g1-extra { color: red; }",
	}
	verify, err := c.Build(context.Background(), in)
	assertFixtureBuild(t, verify, err)
	if !strings.Contains(verify.HTML, "//# sourceURL=app.js") || !strings.Contains(verify.JS, "react.development.js") {
		t.Fatal("verify output is missing its source URL or development React")
	}
	sm, err := ParseSourceMap(verify.SourceMap)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ source, marker string }{
		{"src/App.tsx", "function App()"},
		{"src/components/TaskBoard.tsx", "function TaskBoard("},
	} {
		generated := strings.Index(verify.JS, tc.marker)
		original := strings.Index(in.Files[tc.source], tc.marker)
		if generated < 0 || original < 0 {
			t.Fatalf("missing %q in generated or original code", tc.marker)
		}
		line := strings.Count(verify.JS[:generated], "\n") + 1
		col := generated - strings.LastIndexByte(verify.JS[:generated], '\n')
		wantLine := strings.Count(in.Files[tc.source][:original], "\n") + 1
		mapped, ok := sm.Map(line, col)
		if !ok || mapped.File != tc.source || mapped.Line != wantLine {
			t.Errorf("map %q, got %+v, want %s:%d", tc.marker, mapped, tc.source, wantLine)
		}
	}
	p := c.tailwind.workers[len(c.tailwind.workers)-1].current()

	in.Mode = ModePublish
	publish, err := c.Build(context.Background(), in)
	assertFixtureBuild(t, publish, err)
	if len(publish.SourceMap) != 0 || strings.Contains(publish.HTML, "//# sourceURL=") ||
		len(publish.JS) >= len(verify.JS) || len(publish.CSS) >= len(verify.CSS) {
		t.Fatal("publish output should be minified and omit the source URL and source map")
	}
	if p == nil || c.tailwind.workers[len(c.tailwind.workers)-1].current() != p || c.tailwind.workers[0].current() != nil {
		t.Fatal("successful sequential requests must reuse one warm sidecar")
	}
}

func assertFixtureBuild(t *testing.T, out *BuildOutput, err error) {
	t.Helper()
	if err != nil || len(out.Diagnostics) != 0 {
		t.Fatalf("build error: %v, diagnostics: %+v", err, BuildTestDiagnostics(out))
	}
	if out.ESBuildMS <= 0 || out.TailwindMS <= 0 || len(out.JS) == 0 || out.JSLineOffset < 1 ||
		!strings.Contains(out.CSS, ".max-w-5xl") || !strings.Contains(out.CSS, ".g1-extra") {
		t.Fatalf("unexpected fixture build: esbuild=%dms, tailwind=%dms, JS=%d bytes, CSS=%d bytes, offset=%d",
			out.ESBuildMS, out.TailwindMS, len(out.JS), len(out.CSS), out.JSLineOffset)
	}
}

func BuildTestDiagnostics(out *BuildOutput) []BuildDiagnostic {
	if out == nil {
		return nil
	}
	return out.Diagnostics
}

func TestBuildDiagnostics(t *testing.T) {
	t.Setenv("ALLOW_DYNAMIC_NPM", "false")
	c := NewTestCompiler(t)
	for _, tc := range []struct {
		name, body, message string
		line                int
	}{
		{"syntax", "\n\n\n\nconst broken = <div>{}</span>;", "does not match", 5},
		{"external-url", `import x from "https://evil.com/x.js"; console.log(x);`, "external URL imports are forbidden", 1},
		{"node-builtin", `import fs from "fs"; console.log(fs);`, "Node.js built-in module", 1},
		{"node-protocol-builtin", `import cp from "node:child_process"; console.log(cp);`, "Node.js built-in module", 1},
		{"invalid-package-traversal", `import x from "three/../../package.json"; console.log(x);`, "invalid npm package name", 1},
		{"kit-traversal", `import x from "@/../package.json"; console.log(x);`, "cannot resolve alias", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := c.Build(context.Background(), BuildInput{Files: map[string]string{
				"src/main.tsx":                `import "./components/Broken";`,
				"./src/components/Broken.tsx": tc.body,
			}})
			diagnostics := BuildTestDiagnostics(out)
			if err == nil || len(diagnostics) != 1 {
				t.Fatalf("expected a build diagnostic, got %v, %+v", err, diagnostics)
			}
			d := diagnostics[0]
			if d.File != "src/components/Broken.tsx" || d.Line != tc.line || d.Col < 1 || !strings.Contains(d.Message, tc.message) {
				t.Fatalf("unexpected diagnostic: %+v", d)
			}
		})
	}
	if busyProcesses(c) != 0 {
		t.Fatal("a JavaScript compile failure must not start the sidecar")
	}
}

func TestVirtualResolutionAndHTMLEscaping(t *testing.T) {
	c := NewTestCompiler(t)
	out, err := c.Build(context.Background(), BuildInput{
		Entry: "/src/main",
		Files: map[string]string{
			"./src/main.tsx": `
				import { Button } from "@/components/ui/Button";
				import { cn } from "@/lib/cn";
				import value from "./folder";
				import "./custom.css";
				document.body.append(cn(value, "</ScRiPt>"));
				console.log(<Button />);
			`,
			"/src/folder/index.ts": `export { default } from "../shared.jsx";`,
			"src/shared.jsx":       `export default "project value";`,
			"src/lib/cn.ts":        `export const cn = (...parts: string[]) => "project alias " + parts.join(" ");`,
			"src/custom.css":       `.scanned { content: "w-[119px]"; }`,
		},
		ExtraCSS: `.closing { content: "</StYlE>"; }`,
	})
	if err != nil {
		t.Fatalf("%v, %+v", err, BuildTestDiagnostics(out))
	}
	if !strings.Contains(out.JS, "project alias") || !strings.Contains(out.JS, "project value") {
		t.Fatal("project files and project alias should take precedence")
	}
	if !strings.Contains(out.CSS, `.w-\[119px\]`) || !strings.Contains(out.CSS, ".scanned") {
		t.Fatal("CSS imports should be inlined and scanned for Tailwind classes")
	}
	if !strings.Contains(out.HTML, `<\/ScRiPt>`) || !strings.Contains(out.HTML, `<\/StYlE>`) ||
		strings.Count(strings.ToLower(out.HTML), "</script>") != 1 ||
		strings.Count(strings.ToLower(out.HTML), "</style>") != 1 {
		t.Fatal("inline content terminated its script or style element")
	}
	lines := strings.Split(out.HTML, "\n")
	if got := lines[out.JSLineOffset-1]; got != scriptTag+strings.SplitN(out.JS, "\n", 2)[0] {
		t.Fatalf("offset points to %q", got)
	}
}

func TestTailwindRestartsAfterDeath(t *testing.T) {
	c := NewTestCompiler(t)
	in := BuildInput{Files: map[string]string{"src/main.tsx": `document.body.textContent = "w-[127px]";`}}
	ctx := context.Background()
	if out, err := c.Build(ctx, in); err != nil {
		t.Fatalf("first build: %v, %+v", err, BuildTestDiagnostics(out))
	}
	w := c.tailwind.workers[len(c.tailwind.workers)-1]
	p := w.current()
	if err := p.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-p.done
	out, err := c.Build(ctx, in)
	if err != nil || w.current() == p || w.current() == nil || !strings.Contains(out.CSS, `.w-\[127px\]`) {
		t.Fatalf("restart: %v, %+v", err, BuildTestDiagnostics(out))
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Build(ctx, in); !errors.Is(err, errCompilerClosed) {
		t.Fatalf("build after Close: %v", err)
	}
}

func TestTailwindConcurrentRequestsAndQueuedDeadline(t *testing.T) {
	c := NewTestCompiler(t)
	var held []*tailwindWorker
	for range c.tailwind.workers {
		w, err := c.tailwind.acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, w)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	_, err := c.tailwind.compile(ctx, tailwindRequest{})
	cancel()
	for _, w := range held {
		c.tailwind.release(w)
	}
	if !errors.Is(err, context.DeadlineExceeded) || busyProcesses(c) != 0 {
		t.Fatalf("queued build should time out without starting a process, got %v", err)
	}

	for _, tc := range []struct{ own, other string }{{"129px", "131px"}, {"131px", "129px"}} {
		t.Run(tc.own, func(t *testing.T) {
			t.Parallel()
			out, err := c.Build(context.Background(), BuildInput{Files: map[string]string{
				"src/main.tsx": `document.body.textContent = "w-[` + tc.own + `]";`,
			}})
			if err != nil {
				t.Fatalf("build: %v, %+v", err, BuildTestDiagnostics(out))
			}
			if !strings.Contains(out.CSS, `.w-\[`+tc.own+`\]`) || strings.Contains(out.CSS, `.w-\[`+tc.other+`\]`) {
				t.Fatal("Tailwind classes leaked across requests or came from a different request")
			}
		})
	}
}

func TestTailwindDeadlineStopsBlockedProcess(t *testing.T) {
	c := NewTestCompiler(t)
	w, restore := soleWorker(t, c)
	p, err := startTailwind(exec.Command("node", "-e", "process.stdin.resume()"))
	if err != nil {
		t.Fatal(err)
	}
	w.setProcess(p)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.tailwind.compile(ctx, tailwindRequest{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked sidecar returned %v", err)
	}
	select {
	case <-p.done:
	default:
		t.Fatal("timed out sidecar is still running")
	}
	if w.current() != nil {
		t.Fatal("timed out sidecar must be discarded")
	}
	restore()
	out, err := c.Build(context.Background(), BuildInput{Files: map[string]string{
		"src/main.tsx": `document.body.textContent = "w-[137px]";`,
	}})
	if err != nil || !strings.Contains(out.CSS, `.w-\[137px\]`) {
		t.Fatalf("build after deadline: %v, %+v", err, BuildTestDiagnostics(out))
	}
}

func TestTailwindRequestTimeoutRecyclesSidecar(t *testing.T) {
	c := NewTestCompiler(t)
	saved := sidecarTimeout
	sidecarTimeout = 150 * time.Millisecond
	t.Cleanup(func() { sidecarTimeout = saved })
	w, restore := soleWorker(t, c)
	p, err := startTailwind(exec.Command("node", "-e", "process.stdin.resume()"))
	if err != nil {
		t.Fatal(err)
	}
	w.setProcess(p)
	started := time.Now()
	if _, err := c.tailwind.compile(context.Background(), tailwindRequest{}); !errors.Is(err, errSidecarTimeout) {
		t.Fatalf("wedged sidecar returned %v", err)
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("timeout took %s; it must not retry against a second wedged process", elapsed)
	}
	select {
	case <-p.done:
	default:
		t.Fatal("timed out sidecar is still running")
	}
	if w.current() != nil {
		t.Fatal("timed out sidecar must be discarded")
	}
	restore()
	sidecarTimeout = saved
	out, err := c.Build(context.Background(), BuildInput{Files: map[string]string{
		"src/main.tsx": `document.body.textContent = "w-[139px]";`,
	}})
	if err != nil || !strings.Contains(out.CSS, `.w-\[139px\]`) {
		t.Fatalf("build after timeout: %v, %+v", err, BuildTestDiagnostics(out))
	}
}

// busyProcesses counts workers that currently own a Node process.
func busyProcesses(c *Compiler) int {
	count := 0
	for _, w := range c.tailwind.workers {
		if w.current() != nil {
			count++
		}
	}
	return count
}

// soleWorker holds every other worker so the next compile is served by the returned one.
func soleWorker(t *testing.T, c *Compiler) (*tailwindWorker, func()) {
	t.Helper()
	var held []*tailwindWorker
	for range c.tailwind.workers {
		w, err := c.tailwind.acquire(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, w)
	}
	sole := held[len(held)-1]
	c.tailwind.release(sole)
	released := false
	restore := func() {
		if released {
			return
		}
		released = true
		for _, w := range held[:len(held)-1] {
			c.tailwind.release(w)
		}
	}
	t.Cleanup(restore)
	return sole, restore
}

// A wedged sidecar holds only its own worker: another project's build completes meanwhile,
// and the wedged worker is recycled on its own timeout.
func TestTailwindPoolIsolatesHungWorker(t *testing.T) {
	c := NewTestCompiler(t)
	saved := sidecarTimeout
	sidecarTimeout = 3 * time.Second
	t.Cleanup(func() { sidecarTimeout = saved })
	w, restore := soleWorker(t, c)
	wedged, err := startTailwind(exec.Command("node", "-e", "process.stdin.resume()"))
	if err != nil {
		t.Fatal(err)
	}
	w.setProcess(wedged)
	hung := make(chan error, 1)
	go func() {
		_, err := c.tailwind.compile(context.Background(), tailwindRequest{})
		hung <- err
	}()
	// Wait until the wedged worker is checked out before releasing the healthy one.
	deadline := time.Now().Add(2 * time.Second)
	for {
		c.tailwind.idleMu.Lock()
		idle := len(c.tailwind.idle)
		c.tailwind.idleMu.Unlock()
		if idle == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("wedged worker was never checked out")
		}
		time.Sleep(5 * time.Millisecond)
	}
	restore()

	started := time.Now()
	out, err := c.Build(context.Background(), BuildInput{Files: map[string]string{
		"src/main.tsx": `document.body.textContent = "w-[141px]";`,
	}})
	if err != nil || !strings.Contains(out.CSS, `.w-\[141px\]`) {
		t.Fatalf("healthy worker build: %v, %+v", err, BuildTestDiagnostics(out))
	}
	if elapsed := time.Since(started); elapsed >= sidecarTimeout {
		t.Fatalf("healthy build waited %s behind the wedged worker", elapsed)
	}
	select {
	case err := <-hung:
		t.Fatalf("wedged request returned early: %v", err)
	default:
	}
	if err := <-hung; !errors.Is(err, errSidecarTimeout) {
		t.Fatalf("wedged request = %v, want timeout", err)
	}
	if w.current() != nil {
		t.Fatal("wedged worker kept its process")
	}
}

func TestTailwindPoolConcurrentBuilds(t *testing.T) {
	c := NewTestCompiler(t)
	const builds = 8
	errs := make(chan error, builds)
	for i := range builds {
		go func() {
			width := 150 + i
			out, err := c.Build(context.Background(), BuildInput{Files: map[string]string{
				"src/main.tsx": `document.body.textContent = "w-[` + strconv.Itoa(width) + `px]";`,
			}})
			if err == nil && !strings.Contains(out.CSS, `.w-\[`+strconv.Itoa(width)+`px\]`) {
				err = errors.New("missing utility for " + strconv.Itoa(width))
			}
			for j := range builds {
				if j != i && err == nil && strings.Contains(out.CSS, `.w-\[`+strconv.Itoa(150+j)+`px\]`) {
					err = errors.New("utility leaked across concurrent requests")
				}
			}
			errs <- err
		}()
	}
	for range builds {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if n := busyProcesses(c); n < 1 || n > tailwindPoolSize {
		t.Fatalf("pool owns %d processes, want 1..%d", n, tailwindPoolSize)
	}
}

func TestCanary(t *testing.T) {
	c := NewTestCompiler(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := c.Canary(ctx); err != nil {
		t.Fatal(err)
	}
}

// Runtimes that pass the cheap directory check but cannot build must fail the canary.
func TestCanaryFailsOnBrokenRuntime(t *testing.T) {
	canary := func(t *testing.T, c *Compiler) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := c.Canary(ctx)
		if err == nil {
			t.Fatal("canary passed on a broken runtime")
		}
		t.Log(err)
	}
	t.Run("empty node_modules", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "node_modules"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "tailwind-sidecar.mjs"), []byte("process.stdin.resume();"), 0o644); err != nil {
			t.Fatal(err)
		}
		c, err := NewCompiler(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		canary(t, c)
	})
	// The remaining cases keep the real node_modules (esbuild passes) and break the sidecar.
	for _, tc := range []struct{ name, script string }{
		{"crashing sidecar", "process.exit(3);"},
		{"silent sidecar", "process.stdin.on('data', () => {});"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			saved := sidecarTimeout
			sidecarTimeout = time.Second
			t.Cleanup(func() { sidecarTimeout = saved })
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "tailwind-sidecar.mjs"), []byte(tc.script), 0o644); err != nil {
				t.Fatal(err)
			}
			c := NewTestCompiler(t)
			c.tailwind = newTailwindClient(dir)
			canary(t, c)
		})
	}
	t.Run("missing node binary", func(t *testing.T) {
		c := NewTestCompiler(t)
		t.Setenv("PATH", t.TempDir())
		canary(t, c)
	})
}
