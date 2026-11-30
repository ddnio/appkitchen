package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestChromeProfileReapsOnlyOwnedInactiveDirectories(t *testing.T) {
	root := t.TempDir()
	create := func() *chromeProfile {
		t.Helper()
		profile, err := createChromeProfile(root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = profile.lease.Close() })
		return profile
	}
	absent := func(path string) {
		t.Helper()
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed, got %v", path, err)
		}
	}
	present := func(path string) {
		t.Helper()
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("expected %s to be preserved, got %v", path, err)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}

	orphan := create()
	must(orphan.lease.Close())
	activeServer := create()

	// A Chrome process can still be alive after its server released the lease.
	liveProcess := create()
	must(liveProcess.lease.Close())
	cmd := exec.Command("/bin/sh", "-c", "read sentinel || :", "chrome-profile-test", "--user-data-dir="+liveProcess.path())
	stdin, err := cmd.StdinPipe()
	must(err)
	must(cmd.Start())
	t.Cleanup(func() { _ = stdin.Close(); _ = cmd.Wait() })

	singleton := create()
	must(singleton.lease.Close())
	host, err := os.Hostname()
	must(err)
	must(os.Mkdir(singleton.path(), 0700))
	must(os.Symlink(fmt.Sprintf("%s-%d", host, os.Getpid()), filepath.Join(singleton.path(), "SingletonLock")))

	unmarked, err := os.MkdirTemp(root, chromeProfilePrefix)
	must(err)
	must(os.WriteFile(filepath.Join(unmarked, chromeProfileLease), []byte("other program"), 0600))
	unrelated := filepath.Join(root, "chromedp-runner-other-app")
	must(os.Mkdir(unrelated, 0700))
	symlink := filepath.Join(root, chromeProfilePrefix+"symlink")
	must(os.Symlink(unrelated, symlink))

	must(reapChromeProfiles(root))
	absent(orphan.dir)
	for _, dir := range []string{activeServer.dir, liveProcess.dir, singleton.dir, unmarked, unrelated, symlink} {
		present(dir)
	}

	must(stdin.Close())
	must(cmd.Wait())
	must(os.Remove(filepath.Join(singleton.path(), "SingletonLock")))
	must(reapChromeProfiles(root))
	absent(liveProcess.dir)
	absent(singleton.dir)

	must(activeServer.close())
	absent(activeServer.dir)
}
