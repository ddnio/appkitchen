package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyDataDirWritable(t *testing.T) {
	t.Run("writable dir succeeds and cleans up probe file", func(t *testing.T) {
		dir := t.TempDir()
		if err := verifyDataDirWritable(dir); err != nil {
			t.Fatalf("verifyDataDirWritable(%q) unexpected error: %v", dir, err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".write-probe-") {
				t.Fatalf("leftover probe file %q in %s", entry.Name(), dir)
			}
		}
	})

	t.Run("read-only dir returns actionable error", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("running as root bypasses read-only directory mode checks")
		}
		dir := filepath.Join(t.TempDir(), "readonly-data")
		if err := os.MkdirAll(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

		err := verifyDataDirWritable(dir)
		if err == nil {
			t.Fatalf("expected error for read-only dir %s, got nil", dir)
		}
		msg := err.Error()
		for _, want := range []string{
			dir,
			fmt.Sprintf("uid=%d", os.Geteuid()),
			fmt.Sprintf("gid=%d", os.Getegid()),
			"sudo chown -R 10001:10001 ./data",
		} {
			if !strings.Contains(msg, want) {
				t.Errorf("error %q missing expected substring %q", msg, want)
			}
		}
	})
}
