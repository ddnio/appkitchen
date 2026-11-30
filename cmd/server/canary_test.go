package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func brokenRuntime(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tailwind-sidecar.mjs"), []byte("process.stdin.resume();"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// An explicit runtime whose canary fails stops startup instead of advertising react_ready.
func TestStartCompilerRejectsBrokenExplicitRuntime(t *testing.T) {
	compiler, err := startCompiler(context.Background(), brokenRuntime(t))
	if err == nil || compiler != nil || !strings.Contains(err.Error(), "canary") {
		t.Fatalf("broken runtime: compiler=%v err=%v", compiler, err)
	}
}

// Auto-discovery that finds a broken runtime serves vanilla with react_ready=false.
func TestStartCompilerDiscoveryFallsBack(t *testing.T) {
	dir := t.TempDir()
	if err := os.Rename(brokenRuntime(t), filepath.Join(dir, "runtime")); err != nil {
		t.Fatal(err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(wd) }()
	compiler, err := startCompiler(context.Background(), "")
	if err != nil || compiler != nil {
		t.Fatalf("discovered broken runtime: compiler=%v err=%v", compiler, err)
	}
}

func TestStartCompilerPassesCanaryOnRealRuntime(t *testing.T) {
	compiler, err := startCompiler(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if compiler == nil {
		t.Skip("no runtime/ with node_modules in this checkout")
	}
	defer compiler.Close()
}
