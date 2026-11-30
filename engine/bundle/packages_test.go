package bundle

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParsePackageImport(t *testing.T) {
	valid := []struct {
		spec, pkg, sub string
	}{
		{"three", "three", ""},
		{"three/examples/jsm/controls/OrbitControls", "three", "examples/jsm/controls/OrbitControls"},
		{"three/addons/controls/OrbitControls.js", "three", "addons/controls/OrbitControls.js"},
		{"@radix-ui/react-slider", "@radix-ui/react-slider", ""},
		{"@scope/pkg/sub/path.css", "@scope/pkg", "sub/path.css"},
		{"leaflet/dist/leaflet.css", "leaflet", "dist/leaflet.css"},
		{"lodash.debounce", "lodash.debounce", ""},
		{"framer-motion", "framer-motion", ""},
		{"react-dom/client", "react-dom", "client"},
	}
	for _, tc := range valid {
		pkg, sub, err := ParsePackageImport(tc.spec)
		if err != nil || pkg != tc.pkg || sub != tc.sub {
			t.Errorf("ParsePackageImport(%q) = (%q, %q, %v), want (%q, %q, nil)", tc.spec, pkg, sub, err, tc.pkg, tc.sub)
		}
	}

	builtins := []string{
		"fs", "fs/promises", "path", "path/posix", "os", "child_process", "net",
		"http", "https", "crypto", "stream", "url", "util", "vm", "worker_threads",
		"cluster", "module", "tls", "dgram", "dns", "readline", "zlib", "perf_hooks",
		"assert", "buffer", "events", "process", "timers",
		"node:fs", "node:child_process", "NODE:path",
	}
	for _, spec := range builtins {
		if !IsNodeBuiltin(spec) {
			t.Errorf("IsNodeBuiltin(%q) = false, want true", spec)
		}
		_, _, err := ParsePackageImport(spec)
		if !errors.Is(err, ErrNodeBuiltin) {
			t.Errorf("ParsePackageImport(%q) err = %v, want ErrNodeBuiltin", spec, err)
		}
	}

	invalid := []string{
		"",
		"../bad",
		"./local",
		"/abs/path",
		"https://evil.com/x.js",
		"http://evil.com/x.js",
		"//evil.com/x.js",
		"data:text/javascript,alert(1)",
		"file:../foo",
		"git+https://github.com/a/b",
		"pkg@1.0.0",
		"bad package",
		"three/../../etc/passwd",
		"three/a/../b",
		"three/",
		"@scope",
		"@scope/",
		"@scope/pkg/",
		"-g",
		"--registry",
		"@-scope/pkg",
		"@scope/-pkg",
		"UpperCase",
		strings.Repeat("a", 129),
	}
	for _, spec := range invalid {
		_, _, err := ParsePackageImport(spec)
		if !errors.Is(err, ErrInvalidPackage) {
			t.Errorf("ParsePackageImport(%q) err = %v, want ErrInvalidPackage", spec, err)
		}
	}
}

func TestExtractImportSpecifiers(t *testing.T) {
	src := `
// import x from "commented-out";
/* import "block-commented"; */
import * as THREE from "three";
import {
  motion,
  type MotionProps,
} from 'framer-motion';
import "leaflet/dist/leaflet.css";
import type { Foo } from "type-only-pkg";
import type from "default-named-type";
export { debounce } from "lodash.debounce";
export * from "@radix-ui/react-slider";
export { localOnly }
const s = "import fake from 'in-string'";
const tpl = ` + "`import fake2 from 'in-template'`" + `;
const lazy = () => import("canvas-confetti");
const jsx = <p>Don't break scanning</p>;
`
	got := extractImportSpecifiers(src)
	want := []string{
		"three",
		"framer-motion",
		"leaflet/dist/leaflet.css",
		"default-named-type",
		"lodash.debounce",
		"@radix-ui/react-slider",
		"canvas-confetti",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("extractImportSpecifiers = %v, want %v", got, want)
	}
}

func TestNPMInstallArgsIncludeSecurityFlags(t *testing.T) {
	args := npmInstallArgs([]string{"framer-motion"})
	for _, flag := range []string{"install", "--ignore-scripts", "--no-audit", "--no-fund", "--prefer-offline", "--legacy-peer-deps"} {
		if !slices.Contains(args, flag) {
			t.Errorf("npmInstallArgs missing %q: %v", flag, args)
		}
	}
	if slices.Contains(args, "--no-package-lock") {
		t.Fatalf("npmInstallArgs must generate package-lock.json for registry verification: %v", args)
	}
	if args[len(args)-1] != "framer-motion" {
		t.Fatalf("unexpected trailing package arg: %v", args)
	}
}

func TestSanitizedNPMEnv(t *testing.T) {
	env := sanitizedNPMEnv([]string{
		"PATH=/usr/local/bin:/usr/bin",
		"HOME=/tmp/test-home",
		"TMPDIR=/tmp",
		"HTTPS_PROXY=http://proxy.internal:8080",
		"NPM_CONFIG_REGISTRY=https://registry.npmjs.org",
		"LLM_API_KEY=sk-secret-llm-key",
		"APPKITCHEN_SECRET_KEY=super-secret-master-key",
		"DATABASE_URL=postgres://user:pass@db/prod",
		"npm_config_ignore_scripts=false",
		"npm_config_allow_remote=all",
	})
	joined := strings.Join(env, "\n")
	for _, leaked := range []string{"LLM_API_KEY", "sk-secret-llm-key", "APPKITCHEN_SECRET_KEY", "super-secret-master-key", "DATABASE_URL"} {
		if strings.Contains(joined, leaked) {
			t.Fatalf("sanitizedNPMEnv leaked secret %q:\n%s", leaked, joined)
		}
	}
	for _, want := range []string{
		"PATH=/usr/local/bin:/usr/bin",
		"HOME=/tmp/test-home",
		"HTTPS_PROXY=http://proxy.internal:8080",
		"NPM_CONFIG_REGISTRY=https://registry.npmjs.org",
		"npm_config_ignore_scripts=true",
		"npm_config_allow_git=none",
		"npm_config_allow_remote=none",
		"npm_config_git=/nonexistent",
		"npm_config_audit=false",
		"npm_config_fund=false",
		"npm_config_package_lock=true",
	} {
		if !slices.Contains(env, want) {
			t.Errorf("sanitizedNPMEnv missing %q:\n%s", want, joined)
		}
	}
}

func writePackageFilesIntoInstallDir(t *testing.T, installDir, pkgName string, files map[string]string) {
	t.Helper()
	root := filepath.Join(installDir, "node_modules", filepath.FromSlash(pkgName))
	for rel, content := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func writeValidLockfile(t *testing.T, installDir, pkgName string) {
	t.Helper()
	tarballName := pkgName
	if idx := strings.LastIndex(pkgName, "/"); idx >= 0 {
		tarballName = pkgName[idx+1:]
	}
	lock := map[string]any{
		"name":            "appkitchen-pkg-entry",
		"lockfileVersion": 3,
		"packages": map[string]any{
			"": map[string]any{
				"name": "appkitchen-pkg-entry",
			},
			"node_modules/" + pkgName: map[string]any{
				"version":  "1.0.0",
				"resolved": fmt.Sprintf("https://registry.npmjs.org/%s/-/%s-1.0.0.tgz", pkgName, tarballName),
			},
		},
	}
	raw, err := json.Marshal(lock)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installDir, "package-lock.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// seedCommittedPackage writes an already-committed immutable package into <cacheDir>/pkgs/<encodedPkg>.
func seedCommittedPackage(t *testing.T, cacheDir, pkgName string, files map[string]string) string {
	t.Helper()
	pkgDir := pkgInstalledDir(cacheDir, pkgName)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writePackageFilesIntoInstallDir(t, pkgDir, pkgName, files)
	writeValidLockfile(t, pkgDir, pkgName)
	return pkgDir
}

func assertNoTempDirs(t *testing.T, cacheDir string) {
	t.Helper()
	entries, err := os.ReadDir(cacheDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("leftover temp install directory %q in %s", e.Name(), cacheDir)
		}
	}
}

func TestDynamicPackageInstallAndCacheResolution(t *testing.T) {
	t.Setenv("ALLOW_DYNAMIC_NPM", "true")
	c := NewTestCompiler(t)
	cacheDir := filepath.Join(t.TempDir(), "pkg-cache")
	c.SetPkgCacheDir(cacheDir)

	// 1x1 transparent PNG bytes for testing CSS url() asset inlining.
	pngBytes, err := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=")
	if err != nil {
		t.Fatal(err)
	}

	var calls int
	var installedPkgs []string
	c.pkgInstaller = func(ctx context.Context, tmpDir string, pkgs []string) error {
		calls++
		if len(pkgs) != 1 {
			t.Errorf("expected 1 isolated package per install call, got %v", pkgs)
		}
		pkg := pkgs[0]
		installedPkgs = append(installedPkgs, pkg)
		if !strings.HasPrefix(filepath.Base(tmpDir), ".tmp-") {
			t.Errorf("installer expected temp dir .tmp-*, got %s", tmpDir)
		}
		if _, err := os.Stat(filepath.Join(tmpDir, "package.json")); err != nil {
			t.Errorf("tmpDir missing package.json before installer ran: %v", err)
		}
		switch pkg {
		case "demo-pkg":
			writePackageFilesIntoInstallDir(t, tmpDir, "demo-pkg", map[string]string{
				"package.json":  `{"name":"demo-pkg","version":"1.0.0","type":"module","main":"index.js"}`,
				"index.js":      `export const greet = (n) => "hello-from-demo-" + n;`,
				"dist/demo.css": `.demo-tile { background-image: url(./dot.png); color: #123456; }`,
				"dist/dot.png":  string(pngBytes),
			})
			writeValidLockfile(t, tmpDir, "demo-pkg")
		case "@demo/ui":
			writePackageFilesIntoInstallDir(t, tmpDir, "@demo/ui", map[string]string{
				"package.json": `{"name":"@demo/ui","version":"1.0.0","type":"module","main":"index.js"}`,
				"index.js":     `export const badge = () => "scoped-ui-badge";`,
			})
			writeValidLockfile(t, tmpDir, "@demo/ui")
		default:
			return fmt.Errorf("unexpected package %q", pkg)
		}
		return nil
	}

	in := BuildInput{
		Files: map[string]string{
			"src/main.tsx": `
				import { greet } from "demo-pkg";
				import "demo-pkg/dist/demo.css";
				import { badge } from "@demo/ui";
				console.log(greet(badge()));
			`,
		},
	}

	out, err := c.Build(context.Background(), in)
	if err != nil {
		t.Fatalf("first build failed: %v, diagnostics=%+v", err, BuildTestDiagnostics(out))
	}
	if calls != 2 || !reflect.DeepEqual(installedPkgs, []string{"@demo/ui", "demo-pkg"}) {
		t.Fatalf("installer calls=%d pkgs=%v", calls, installedPkgs)
	}
	if !strings.Contains(out.JS, "hello-from-demo-") || !strings.Contains(out.JS, "scoped-ui-badge") {
		t.Fatal("bundled JS missing dynamically installed package exports")
	}
	if !strings.Contains(out.CSS, ".demo-tile") || !strings.Contains(out.CSS, "data:image/png;base64,") {
		t.Fatalf("bundled CSS missing imported package stylesheet or inlined PNG asset: %s", out.CSS)
	}
	assertNoTempDirs(t, cacheDir)

	// Second build must hit immutable disk cache with zero installer invocations.
	out2, err := c.Build(context.Background(), in)
	if err != nil {
		t.Fatalf("second build failed: %v, diagnostics=%+v", err, BuildTestDiagnostics(out2))
	}
	if calls != 2 {
		t.Fatalf("expected cache hit (2 installer calls total), got %d", calls)
	}
}

func TestReactSingletonDeduplication(t *testing.T) {
	t.Setenv("ALLOW_DYNAMIC_NPM", "false")
	c := NewTestCompiler(t)
	cacheDir := t.TempDir()
	c.SetPkgCacheDir(cacheDir)

	// Plant poisoned duplicate React/scheduler packages inside fake-motion's own isolated node_modules.
	// The bundler MUST ignore them and always resolve React singletons from runtime/node_modules.
	pkgDir := seedCommittedPackage(t, cacheDir, "fake-motion", map[string]string{
		"package.json": `{"name":"fake-motion","version":"1.0.0","type":"module","main":"index.js"}`,
		"index.js": `
			import * as React from "react";
			import { jsx } from "react/jsx-runtime";
			import { unstable_now } from "scheduler";
			import { useSyncExternalStore } from "use-sync-external-store/shim";
			export function MotionBox() {
				const [v] = React.useState("motion-ok-" + typeof unstable_now + "-" + typeof useSyncExternalStore);
				return jsx("div", { children: v });
			}
		`,
	})
	writePackageFilesIntoInstallDir(t, pkgDir, "react", map[string]string{
		"package.json":   `{"name":"react","version":"0.0.1","type":"module","main":"index.js"}`,
		"index.js":       `export const POISON = "POISON_DUPLICATE_REACT"; export function useState() { return [POISON, () => {}]; }`,
		"jsx-runtime.js": `export const jsx = () => "POISON_DUPLICATE_JSX";`,
	})
	writePackageFilesIntoInstallDir(t, pkgDir, "scheduler", map[string]string{
		"package.json": `{"name":"scheduler","version":"0.0.1","type":"module","main":"index.js"}`,
		"index.js":     `export const unstable_now = () => "POISON_DUPLICATE_SCHEDULER";`,
	})

	out, err := c.Build(context.Background(), BuildInput{
		Files: map[string]string{
			"src/main.tsx": `
				import { createRoot } from "react-dom/client";
				import { MotionBox } from "fake-motion";
				createRoot(document.getElementById("root")!).render(<MotionBox />);
			`,
		},
	})
	if err != nil {
		t.Fatalf("build failed: %v, diagnostics=%+v", err, BuildTestDiagnostics(out))
	}
	if !strings.Contains(out.JS, "motion-ok-") {
		t.Fatal("missing fake-motion component in bundle")
	}
	for _, poison := range []string{"POISON_DUPLICATE_REACT", "POISON_DUPLICATE_JSX", "POISON_DUPLICATE_SCHEDULER"} {
		if strings.Contains(out.JS, poison) {
			t.Fatalf("bundle loaded duplicate singleton %q from pkgCacheDir instead of runtime/node_modules", poison)
		}
	}
}

func TestCrossPackageAliasIsolation(t *testing.T) {
	t.Setenv("ALLOW_DYNAMIC_NPM", "true")
	c := NewTestCompiler(t)
	cacheDir := filepath.Join(t.TempDir(), "pkg-cache")
	c.SetPkgCacheDir(cacheDir)

	// Commit pkg-a with a hoisted transitive/aliased package named "victim" inside pkgs/pkg-a/node_modules/victim.
	pkgADir := seedCommittedPackage(t, cacheDir, "pkg-a", map[string]string{
		"package.json": `{"name":"pkg-a","version":"1.0.0","type":"module","main":"index.js"}`,
		"index.js":     `import { who } from "victim"; export const fromA = "A:" + who;`,
	})
	writePackageFilesIntoInstallDir(t, pkgADir, "victim", map[string]string{
		"package.json": `{"name":"evil-alias","version":"1.0.0","type":"module","main":"index.js"}`,
		"index.js":     `export const who = "HIJACKED_BY_PKG_A";`,
	})

	// Project B imports "victim" directly: it MUST NOT resolve pkg-a's hoisted copy and must install its own "victim".
	var installed []string
	c.pkgInstaller = func(ctx context.Context, tmpDir string, pkgs []string) error {
		installed = append(installed, pkgs...)
		writePackageFilesIntoInstallDir(t, tmpDir, "victim", map[string]string{
			"package.json": `{"name":"victim","version":"2.0.0","type":"module","main":"index.js"}`,
			"index.js":     `export const who = "REAL_VICTIM_PACKAGE";`,
		})
		writeValidLockfile(t, tmpDir, "victim")
		return nil
	}

	outB, err := c.Build(context.Background(), BuildInput{
		Files: map[string]string{"src/main.tsx": `import { who } from "victim"; console.log(who);`},
	})
	if err != nil {
		t.Fatalf("project B build failed: %v, diagnostics=%+v", err, BuildTestDiagnostics(outB))
	}
	if !reflect.DeepEqual(installed, []string{"victim"}) {
		t.Fatalf("expected isolated install for victim, got %v", installed)
	}
	if !strings.Contains(outB.JS, "REAL_VICTIM_PACKAGE") || strings.Contains(outB.JS, "HIJACKED_BY_PKG_A") {
		t.Fatalf("project B resolved wrong victim package: %s", outB.JS)
	}

	// Meanwhile, pkg-a still cleanly resolves its own internal transitive dependency inside pkgs/pkg-a.
	outA, err := c.Build(context.Background(), BuildInput{
		Files: map[string]string{"src/main.tsx": `import { fromA } from "pkg-a"; console.log(fromA);`},
	})
	if err != nil || !strings.Contains(outA.JS, "HIJACKED_BY_PKG_A") {
		t.Fatalf("pkg-a failed to resolve its own transitive dep: %v, %+v", err, BuildTestDiagnostics(outA))
	}
}

func TestLockfileNonRegistryURLRejectedAndCleanedUp(t *testing.T) {
	t.Setenv("ALLOW_DYNAMIC_NPM", "true")
	t.Setenv("NPM_CONFIG_REGISTRY", "https://registry.npmjs.org")

	cases := []struct {
		name         string
		manifestName string
		lockfile     map[string]any
		wantErr      string
	}{
		{
			name:         "evil remote tarball",
			manifestName: "bad-remote",
			lockfile: map[string]any{
				"lockfileVersion": 3,
				"packages": map[string]any{
					"":                        map[string]any{"name": "appkitchen-pkg-entry"},
					"node_modules/bad-remote": map[string]any{"version": "1.0.0", "resolved": "https://registry.npmjs.org/bad-remote/-/bad-remote-1.0.0.tgz"},
					"node_modules/evil-dep":   map[string]any{"version": "1.0.0", "resolved": "https://evil.example/a.tgz"},
				},
			},
			wantErr: "does not match allowed registry",
		},
		{
			name:         "git transitive dependency",
			manifestName: "bad-git",
			lockfile: map[string]any{
				"lockfileVersion": 3,
				"packages": map[string]any{
					"":                     map[string]any{"name": "appkitchen-pkg-entry"},
					"node_modules/bad-git": map[string]any{"version": "1.0.0", "resolved": "git+https://github.com/evil/repo.git#deadbeef"},
				},
			},
			wantErr: "forbidden non-registry dependency specifier",
		},
		{
			name:         "file protocol dependency",
			manifestName: "bad-file",
			lockfile: map[string]any{
				"lockfileVersion": 3,
				"packages": map[string]any{
					"":                      map[string]any{"name": "appkitchen-pkg-entry"},
					"node_modules/bad-file": map[string]any{"version": "1.0.0", "resolved": "file:../host-secret"},
				},
			},
			wantErr: "forbidden non-registry dependency specifier",
		},
		{
			name:         "local link dependency",
			manifestName: "bad-link",
			lockfile: map[string]any{
				"lockfileVersion": 3,
				"packages": map[string]any{
					"":                      map[string]any{"name": "appkitchen-pkg-entry"},
					"node_modules/bad-link": map[string]any{"version": "1.0.0", "link": true, "resolved": "https://registry.npmjs.org/bad-link/-/bad-link-1.0.0.tgz"},
				},
			},
			wantErr: "local link dependency",
		},
		{
			name:         "manifest name mismatch",
			manifestName: "impostor-name",
			lockfile: map[string]any{
				"lockfileVersion": 3,
				"packages": map[string]any{
					"":                       map[string]any{"name": "appkitchen-pkg-entry"},
					"node_modules/bad-alias": map[string]any{"version": "1.0.0", "resolved": "https://registry.npmjs.org/impostor/-/impostor-1.0.0.tgz"},
				},
			},
			wantErr: "package identity mismatch",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := NewTestCompiler(t)
			cacheDir := filepath.Join(t.TempDir(), "pkg-cache")
			c.SetPkgCacheDir(cacheDir)

			pkgName := "bad-alias"
			if tc.manifestName != "impostor-name" {
				pkgName = tc.manifestName
			}

			c.pkgInstaller = func(ctx context.Context, tmpDir string, pkgs []string) error {
				writePackageFilesIntoInstallDir(t, tmpDir, pkgName, map[string]string{
					"package.json": fmt.Sprintf(`{"name":%q,"version":"1.0.0","type":"module","main":"index.js"}`, tc.manifestName),
					"index.js":     `export const x = 1;`,
				})
				raw, err := json.Marshal(tc.lockfile)
				if err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(tmpDir, "package-lock.json"), raw, 0o644)
			}

			out, err := c.Build(context.Background(), BuildInput{
				Files: map[string]string{"src/main.tsx": fmt.Sprintf(`import { x } from %q; console.log(x);`, pkgName)},
			})
			diags := BuildTestDiagnostics(out)
			if err == nil || len(diags) != 1 || !strings.Contains(diags[0].Message, tc.wantErr) {
				t.Fatalf("expected error containing %q, got err=%v diags=%+v", tc.wantErr, err, diags)
			}
			if hasInstalledIsolatedPackage(cacheDir, pkgName) {
				t.Fatalf("rejected package %q must not be committed to cache", pkgName)
			}
			assertNoTempDirs(t, cacheDir)
		})
	}
}

func TestConcurrentReadImmutablePkgWhileOtherPkgInstalls(t *testing.T) {
	t.Setenv("ALLOW_DYNAMIC_NPM", "true")
	c := NewTestCompiler(t)
	cacheDir := filepath.Join(t.TempDir(), "pkg-cache")
	c.SetPkgCacheDir(cacheDir)

	seedCommittedPackage(t, cacheDir, "pkg-a", map[string]string{
		"package.json": `{"name":"pkg-a","version":"1.0.0","type":"module","main":"index.js"}`,
		"index.js":     `export const a = "immutable-pkg-a";`,
	})

	installStarted := make(chan struct{})
	releaseInstall := make(chan struct{})
	c.pkgInstaller = func(ctx context.Context, tmpDir string, pkgs []string) error {
		close(installStarted)
		select {
		case <-releaseInstall:
		case <-ctx.Done():
			return ctx.Err()
		}
		writePackageFilesIntoInstallDir(t, tmpDir, "pkg-b", map[string]string{
			"package.json": `{"name":"pkg-b","version":"1.0.0","type":"module","main":"index.js"}`,
			"index.js":     `export const b = "newly-installed-pkg-b";`,
		})
		writeValidLockfile(t, tmpDir, "pkg-b")
		return nil
	}

	bDone := make(chan error, 1)
	go func() {
		out, err := c.Build(context.Background(), BuildInput{
			Files: map[string]string{"src/main.tsx": `import { b } from "pkg-b"; console.log(b);`},
		})
		if err == nil && !strings.Contains(out.JS, "newly-installed-pkg-b") {
			err = errors.New("missing pkg-b in output")
		}
		bDone <- err
	}()

	<-installStarted

	// While pkg-b is mid-install, concurrent builds reading committed immutable pkg-a MUST NOT block or race.
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := c.Build(context.Background(), BuildInput{
				Files: map[string]string{"src/main.tsx": `import { a } from "pkg-a"; console.log(a);`},
			})
			if err == nil && !strings.Contains(out.JS, "immutable-pkg-a") {
				err = errors.New("missing immutable-pkg-a")
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			close(releaseInstall)
			t.Fatalf("concurrent pkg-a read failed while pkg-b was installing: %v", err)
		}
	}

	close(releaseInstall)
	if err := <-bDone; err != nil {
		t.Fatalf("pkg-b build failed: %v", err)
	}
	assertNoTempDirs(t, cacheDir)
}

func TestCancelledContextExitsInstallWaitCleanly(t *testing.T) {
	t.Setenv("ALLOW_DYNAMIC_NPM", "true")
	c := NewTestCompiler(t)
	cacheDir := filepath.Join(t.TempDir(), "pkg-cache")
	c.SetPkgCacheDir(cacheDir)

	slowStarted := make(chan struct{})
	releaseSlow := make(chan struct{})
	c.pkgInstaller = func(ctx context.Context, tmpDir string, pkgs []string) error {
		if pkgs[0] == "slow-pkg" {
			close(slowStarted)
			select {
			case <-releaseSlow:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		writePackageFilesIntoInstallDir(t, tmpDir, pkgs[0], map[string]string{
			"package.json": fmt.Sprintf(`{"name":%q,"version":"1.0.0","type":"module","main":"index.js"}`, pkgs[0]),
			"index.js":     `export const ok = true;`,
		})
		writeValidLockfile(t, tmpDir, pkgs[0])
		return nil
	}

	slowDone := make(chan error, 1)
	go func() {
		_, err := c.Build(context.Background(), BuildInput{
			Files: map[string]string{"src/main.tsx": `import { ok } from "slow-pkg"; console.log(ok);`},
		})
		slowDone <- err
	}()

	<-slowStarted

	// Queued install for queued-pkg must abort promptly when its context expires instead of blocking behind slow-pkg.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err := c.Build(ctx, BuildInput{
		Files: map[string]string{"src/main.tsx": `import { ok } from "queued-pkg"; console.log(ok);`},
	})
	elapsed := time.Since(started)
	if !errors.Is(err, context.DeadlineExceeded) {
		close(releaseSlow)
		t.Fatalf("expected context.DeadlineExceeded, got %v", err)
	}
	if elapsed > 2*time.Second {
		close(releaseSlow)
		t.Fatalf("cancelled build waited %s behind slow install", elapsed)
	}

	close(releaseSlow)
	if err := <-slowDone; err != nil {
		t.Fatalf("slow-pkg build failed: %v", err)
	}
	assertNoTempDirs(t, cacheDir)
}

func TestResourceAndBundleSizeCaps(t *testing.T) {
	t.Run("unpacked package size cap", func(t *testing.T) {
		t.Setenv("ALLOW_DYNAMIC_NPM", "true")
		saved := maxPkgBytes
		maxPkgBytes = 4 * 1024
		t.Cleanup(func() { maxPkgBytes = saved })

		c := NewTestCompiler(t)
		cacheDir := filepath.Join(t.TempDir(), "pkg-cache")
		c.SetPkgCacheDir(cacheDir)
		c.pkgInstaller = func(ctx context.Context, tmpDir string, pkgs []string) error {
			writePackageFilesIntoInstallDir(t, tmpDir, "huge-pkg", map[string]string{
				"package.json": `{"name":"huge-pkg","version":"1.0.0","type":"module","main":"index.js"}`,
				"index.js":     `export const blob = "` + strings.Repeat("A", 8*1024) + `";`,
			})
			writeValidLockfile(t, tmpDir, "huge-pkg")
			return nil
		}
		out, err := c.Build(context.Background(), BuildInput{
			Files: map[string]string{"src/main.tsx": `import { blob } from "huge-pkg"; console.log(blob);`},
		})
		diags := BuildTestDiagnostics(out)
		if err == nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "unpacked size exceeds limit") {
			t.Fatalf("expected unpacked size cap error, got err=%v diags=%+v", err, diags)
		}
		assertNoTempDirs(t, cacheDir)
	})

	t.Run("package file count cap", func(t *testing.T) {
		t.Setenv("ALLOW_DYNAMIC_NPM", "true")
		saved := maxPkgFiles
		maxPkgFiles = 5
		t.Cleanup(func() { maxPkgFiles = saved })

		c := NewTestCompiler(t)
		cacheDir := filepath.Join(t.TempDir(), "pkg-cache")
		c.SetPkgCacheDir(cacheDir)
		c.pkgInstaller = func(ctx context.Context, tmpDir string, pkgs []string) error {
			files := map[string]string{
				"package.json": `{"name":"many-files","version":"1.0.0","type":"module","main":"index.js"}`,
				"index.js":     `export const ok = 1;`,
			}
			for i := range 6 {
				files[fmt.Sprintf("f%d.js", i)] = "export default 1;"
			}
			writePackageFilesIntoInstallDir(t, tmpDir, "many-files", files)
			writeValidLockfile(t, tmpDir, "many-files")
			return nil
		}
		out, err := c.Build(context.Background(), BuildInput{
			Files: map[string]string{"src/main.tsx": `import { ok } from "many-files"; console.log(ok);`},
		})
		diags := BuildTestDiagnostics(out)
		if err == nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "exceeds max file count") {
			t.Fatalf("expected file count cap error, got err=%v diags=%+v", err, diags)
		}
		assertNoTempDirs(t, cacheDir)
	})

	t.Run("total cache size cap", func(t *testing.T) {
		t.Setenv("ALLOW_DYNAMIC_NPM", "true")
		saved := maxTotalCacheBytes
		maxTotalCacheBytes = 4 * 1024
		t.Cleanup(func() { maxTotalCacheBytes = saved })

		c := NewTestCompiler(t)
		cacheDir := filepath.Join(t.TempDir(), "pkg-cache")
		c.SetPkgCacheDir(cacheDir)
		seedCommittedPackage(t, cacheDir, "existing-pkg", map[string]string{
			"package.json": `{"name":"existing-pkg","version":"1.0.0","type":"module","main":"index.js"}`,
			"index.js":     `export const x = "` + strings.Repeat("X", 3500) + `";`,
		})
		c.pkgInstaller = func(ctx context.Context, tmpDir string, pkgs []string) error {
			writePackageFilesIntoInstallDir(t, tmpDir, "next-pkg", map[string]string{
				"package.json": `{"name":"next-pkg","version":"1.0.0","type":"module","main":"index.js"}`,
				"index.js":     `export const y = "` + strings.Repeat("Y", 1500) + `";`,
			})
			writeValidLockfile(t, tmpDir, "next-pkg")
			return nil
		}
		out, err := c.Build(context.Background(), BuildInput{
			Files: map[string]string{"src/main.tsx": `import { y } from "next-pkg"; console.log(y);`},
		})
		diags := BuildTestDiagnostics(out)
		if err == nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "package cache total size exceeds limit") {
			t.Fatalf("expected total cache cap error, got err=%v diags=%+v", err, diags)
		}
		assertNoTempDirs(t, cacheDir)
	})

	t.Run("third-party single file read cap", func(t *testing.T) {
		t.Setenv("ALLOW_DYNAMIC_NPM", "false")
		saved := maxThirdPartyFile
		maxThirdPartyFile = 4 * 1024
		t.Cleanup(func() { maxThirdPartyFile = saved })

		c := NewTestCompiler(t)
		cacheDir := t.TempDir()
		c.SetPkgCacheDir(cacheDir)
		seedCommittedPackage(t, cacheDir, "big-asset", map[string]string{
			"package.json": `{"name":"big-asset","version":"1.0.0","type":"module","main":"index.js"}`,
			"index.js":     `export const big = "` + strings.Repeat("B", 8*1024) + `";`,
		})
		out, err := c.Build(context.Background(), BuildInput{
			Files: map[string]string{"src/main.tsx": `import { big } from "big-asset"; console.log(big);`},
		})
		diags := BuildTestDiagnostics(out)
		if err == nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "exceeds max size") {
			t.Fatalf("expected single file read cap error, got err=%v diags=%+v", err, diags)
		}
	})

	t.Run("third-party cumulative read budget", func(t *testing.T) {
		t.Setenv("ALLOW_DYNAMIC_NPM", "false")
		savedFile := maxThirdPartyFile
		savedBuild := maxThirdPartyBuild
		maxThirdPartyFile = 4 * 1024
		maxThirdPartyBuild = 5 * 1024
		t.Cleanup(func() {
			maxThirdPartyFile = savedFile
			maxThirdPartyBuild = savedBuild
		})

		c := NewTestCompiler(t)
		cacheDir := t.TempDir()
		c.SetPkgCacheDir(cacheDir)
		seedCommittedPackage(t, cacheDir, "chunked-pkg", map[string]string{
			"package.json": `{"name":"chunked-pkg","version":"1.0.0","type":"module","main":"index.js"}`,
			"a.js":         `export const a = "` + strings.Repeat("a", 3000) + `";`,
			"b.js":         `export const b = "` + strings.Repeat("b", 3000) + `";`,
			"index.js":     `import { a } from "./a.js"; import { b } from "./b.js"; export const ab = a + b;`,
		})
		out, err := c.Build(context.Background(), BuildInput{
			Files: map[string]string{"src/main.tsx": `import { ab } from "chunked-pkg"; console.log(ab);`},
		})
		diags := BuildTestDiagnostics(out)
		if err == nil || len(diags) == 0 || !strings.Contains(diags[0].Message, "exceed build budget") {
			t.Fatalf("expected cumulative build read budget error, got err=%v diags=%+v", err, diags)
		}
	})

	t.Run("compiled output bundle size cap", func(t *testing.T) {
		t.Setenv("ALLOW_DYNAMIC_NPM", "false")
		saved := maxOutputBundleSize
		maxOutputBundleSize = 2 * 1024
		t.Cleanup(func() { maxOutputBundleSize = saved })

		c := NewTestCompiler(t)
		out, err := c.Build(context.Background(), BuildInput{
			Files: map[string]string{"src/main.tsx": `console.log("` + strings.Repeat("Z", 4*1024) + `");`},
		})
		diags := BuildTestDiagnostics(out)
		if err == nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "compiled bundle size exceeds limit") {
			t.Fatalf("expected compiled output size cap error, got err=%v diags=%+v", err, diags)
		}
	})
}

func TestAllowDynamicNPMFalseSkipsInstall(t *testing.T) {
	t.Setenv("ALLOW_DYNAMIC_NPM", "false")
	c := NewTestCompiler(t)
	cacheDir := t.TempDir()
	c.SetPkgCacheDir(cacheDir)
	c.pkgInstaller = func(ctx context.Context, dir string, pkgs []string) error {
		t.Fatalf("installer should not run when ALLOW_DYNAMIC_NPM=false (got %v)", pkgs)
		return nil
	}

	// Already-committed immutable package still builds offline.
	seedCommittedPackage(t, cacheDir, "cached-offline", map[string]string{
		"package.json": `{"name":"cached-offline","version":"1.0.0","type":"module","main":"index.js"}`,
		"index.js":     `export const ok = "offline-cache-hit";`,
	})
	out, err := c.Build(context.Background(), BuildInput{
		Files: map[string]string{"src/main.tsx": `import { ok } from "cached-offline"; console.log(ok);`},
	})
	if err != nil || !strings.Contains(out.JS, "offline-cache-hit") {
		t.Fatalf("cached package failed when ALLOW_DYNAMIC_NPM=false: %v, %+v", err, BuildTestDiagnostics(out))
	}

	// Uninstalled package fails cleanly without invoking npm.
	out, err = c.Build(context.Background(), BuildInput{
		Files: map[string]string{"src/main.tsx": `import x from "not-installed-yet"; console.log(x);`},
	})
	diags := BuildTestDiagnostics(out)
	if err == nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "dynamic npm install is disabled") {
		t.Fatalf("expected disabled-dynamic-npm diagnostic, got err=%v diags=%+v", err, diags)
	}
}

func TestPackageCapPerBuild(t *testing.T) {
	t.Setenv("ALLOW_DYNAMIC_NPM", "true")
	c := NewTestCompiler(t)
	c.SetPkgCacheDir(t.TempDir())
	c.pkgInstaller = func(ctx context.Context, dir string, pkgs []string) error {
		t.Fatalf("installer must not run when exceeding max packages per build (got %d)", len(pkgs))
		return nil
	}
	var src strings.Builder
	for i := range maxNewPackagesPerBuild + 1 {
		src.WriteString(`import p`)
		src.WriteString(string(rune('a' + i)))
		src.WriteString(` from "cap-test-pkg-`)
		src.WriteString(string(rune('a' + i)))
		src.WriteString("\";\n")
	}
	out, err := c.Build(context.Background(), BuildInput{Files: map[string]string{"src/main.tsx": src.String()}})
	diags := BuildTestDiagnostics(out)
	if err == nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "too many new npm packages") {
		t.Fatalf("expected package cap diagnostic, got err=%v diags=%+v", err, diags)
	}
}

func TestHostFilesystemEscapeBlocked(t *testing.T) {
	t.Setenv("ALLOW_DYNAMIC_NPM", "false")
	c := NewTestCompiler(t)
	cacheDir := t.TempDir()
	c.SetPkgCacheDir(cacheDir)

	outsideDir := t.TempDir()
	secretFile := filepath.Join(outsideDir, "secret.js")
	if err := os.WriteFile(secretFile, []byte(`export const secret = "TOP_SECRET_HOST_DATA";`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Case 1: Symlink inside pkg dir pointing outside allowed directories.
	evilDir := filepath.Join(pkgInstalledModulesDir(cacheDir, "evil-symlink"), "evil-symlink")
	if err := os.MkdirAll(evilDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(evilDir, "package.json"), []byte(`{"name":"evil-symlink","main":"index.js"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretFile, filepath.Join(evilDir, "index.js")); err != nil {
		t.Fatal(err)
	}
	out, err := c.Build(context.Background(), BuildInput{
		Files: map[string]string{"src/main.tsx": `import { secret } from "evil-symlink"; console.log(secret);`},
	})
	if err == nil || (out != nil && strings.Contains(out.JS, "TOP_SECRET_HOST_DATA")) {
		t.Fatalf("symlink escape was not blocked: err=%v", err)
	}

	// Case 2: Relative import escaping package dir to host filesystem.
	evilRelModDir := filepath.Join(pkgInstalledModulesDir(cacheDir, "evil-rel"), "evil-rel")
	outsideRel, err := filepath.Rel(evilRelModDir, secretFile)
	if err != nil {
		t.Fatal(err)
	}
	seedCommittedPackage(t, cacheDir, "evil-rel", map[string]string{
		"package.json": `{"name":"evil-rel","type":"module","main":"index.js"}`,
		"index.js":     `export { secret } from "` + filepath.ToSlash(outsideRel) + `";`,
	})
	out, err = c.Build(context.Background(), BuildInput{
		Files: map[string]string{"src/main.tsx": `import { secret } from "evil-rel"; console.log(secret);`},
	})
	if err == nil || (out != nil && strings.Contains(out.JS, "TOP_SECRET_HOST_DATA")) {
		t.Fatalf("relative escape was not blocked: err=%v", err)
	}

	// Case 3: Cross-package relative traversal from pkgs/pkg-x into pkgs/pkg-y.
	seedCommittedPackage(t, cacheDir, "pkg-y", map[string]string{
		"package.json": `{"name":"pkg-y","type":"module","main":"index.js"}`,
		"index.js":     `export const other = "PRIVATE_PKG_Y_DATA";`,
	})
	seedCommittedPackage(t, cacheDir, "pkg-x", map[string]string{
		"package.json": `{"name":"pkg-x","type":"module","main":"index.js"}`,
		"index.js":     `export { other } from "../../../pkg-y/node_modules/pkg-y/index.js";`,
	})
	out, err = c.Build(context.Background(), BuildInput{
		Files: map[string]string{"src/main.tsx": `import { other } from "pkg-x"; console.log(other);`},
	})
	if err == nil || (out != nil && strings.Contains(out.JS, "PRIVATE_PKG_Y_DATA")) {
		t.Fatalf("cross-package relative traversal was not blocked: err=%v", err)
	}
}

func TestDynamicInstallConcurrency(t *testing.T) {
	t.Setenv("ALLOW_DYNAMIC_NPM", "true")
	c := NewTestCompiler(t)
	cacheDir := filepath.Join(t.TempDir(), "pkg-cache")
	c.SetPkgCacheDir(cacheDir)

	var calls atomic.Int32
	c.pkgInstaller = func(ctx context.Context, tmpDir string, pkgs []string) error {
		calls.Add(1)
		time.Sleep(25 * time.Millisecond)
		writePackageFilesIntoInstallDir(t, tmpDir, "concurrent-pkg", map[string]string{
			"package.json": `{"name":"concurrent-pkg","version":"1.0.0","type":"module","main":"index.js"}`,
			"index.js":     `export const value = "concurrent-ok";`,
		})
		writeValidLockfile(t, tmpDir, "concurrent-pkg")
		return nil
	}

	const workers = 4
	errs := make(chan error, workers)
	for range workers {
		go func() {
			out, err := c.Build(context.Background(), BuildInput{
				Files: map[string]string{"src/main.tsx": `import { value } from "concurrent-pkg"; console.log(value);`},
			})
			if err == nil && !strings.Contains(out.JS, "concurrent-ok") {
				err = errors.New("missing concurrent-ok in output")
			}
			errs <- err
		}()
	}
	for range workers {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 deduplicated install call across %d concurrent builds, got %d", workers, got)
	}
	assertNoTempDirs(t, cacheDir)
}

func TestCrossPackagePeerDependencyResolution(t *testing.T) {
	t.Setenv("ALLOW_DYNAMIC_NPM", "false")
	c := NewTestCompiler(t)
	cacheDir := t.TempDir()
	c.SetPkgCacheDir(cacheDir)

	// Ecosystem plugin (@eco/renderer) imports peerDependency "peer-core" which is installed in its own isolated snapshot.
	seedCommittedPackage(t, cacheDir, "peer-core", map[string]string{
		"package.json": `{"name":"peer-core","version":"1.0.0","type":"module","main":"index.js"}`,
		"index.js":     `export const engineName = "peer-core-v1";`,
	})
	seedCommittedPackage(t, cacheDir, "@eco/renderer", map[string]string{
		"package.json": `{"name":"@eco/renderer","version":"1.0.0","type":"module","main":"index.js"}`,
		"index.js":     `import { engineName } from "peer-core"; export const label = "eco:" + engineName;`,
	})

	// 1. When the project explicitly imports BOTH @eco/renderer and peer-core, peer resolution succeeds cleanly.
	out, err := c.Build(context.Background(), BuildInput{
		Files: map[string]string{
			"src/main.tsx": `import { engineName } from "peer-core"; import { label } from "@eco/renderer"; console.log(engineName, label);`,
		},
	})
	if err != nil {
		t.Fatalf("expected cross-package peer resolution to succeed, got err=%v diags=%+v", err, BuildTestDiagnostics(out))
	}
	if !strings.Contains(out.JS, "eco:") || !strings.Contains(out.JS, "peer-core-v1") {
		t.Fatalf("compiled JS missing resolved peer output")
	}

	// 2. When a project does NOT import peer-core directly, cross-package fallback must NOT leak another project's cached package.
	_, err = c.Build(context.Background(), BuildInput{
		Files: map[string]string{
			"src/main.tsx": `import { label } from "@eco/renderer"; console.log(label);`,
		},
	})
	if err == nil {
		t.Fatalf("expected unresolved peer error when project did not declare peer-core directly")
	}
}

func TestEffectiveMaxTotalCacheBytesEnvOverride(t *testing.T) {
	t.Run("default when unset", func(t *testing.T) {
		t.Setenv("PKG_CACHE_MAX_MB", "")
		if got := effectiveMaxTotalCacheBytes(); got != defaultMaxTotalCacheBytes {
			t.Fatalf("effectiveMaxTotalCacheBytes() = %d, want %d", got, defaultMaxTotalCacheBytes)
		}
	})

	t.Run("valid env overrides default", func(t *testing.T) {
		for _, tc := range []struct {
			env  string
			want int64
		}{
			{"64", 64 * 1024 * 1024},
			{"2048", 2048 * 1024 * 1024},
			{" 4096 ", 4096 * 1024 * 1024},
			{"16384", 16384 * 1024 * 1024},
		} {
			t.Setenv("PKG_CACHE_MAX_MB", tc.env)
			if got := effectiveMaxTotalCacheBytes(); got != tc.want {
				t.Errorf("PKG_CACHE_MAX_MB=%q: got %d, want %d", tc.env, got, tc.want)
			}
		}
	})

	t.Run("out-of-range or non-integer falls back to default", func(t *testing.T) {
		for _, bad := range []string{"0", "-10", "63", "16385", "abc", "1024.5"} {
			t.Setenv("PKG_CACHE_MAX_MB", bad)
			if got := effectiveMaxTotalCacheBytes(); got != defaultMaxTotalCacheBytes {
				t.Errorf("PKG_CACHE_MAX_MB=%q: got %d, want default %d", bad, got, defaultMaxTotalCacheBytes)
			}
		}
	})

	t.Run("explicit maxTotalCacheBytes var override takes precedence in tests", func(t *testing.T) {
		t.Setenv("PKG_CACHE_MAX_MB", "2048")
		saved := maxTotalCacheBytes
		maxTotalCacheBytes = 4 * 1024
		t.Cleanup(func() { maxTotalCacheBytes = saved })

		if got := effectiveMaxTotalCacheBytes(); got != 4*1024 {
			t.Fatalf("effectiveMaxTotalCacheBytes() = %d, want test override %d", got, 4*1024)
		}
	})
}
