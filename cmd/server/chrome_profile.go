package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	chromeProfilePrefix = "appkitchen-chrome-"
	chromeProfileMarker = "appkitchen-chrome-profile-v1\n"
	chromeProfileLease  = "owner.lock"
)

type chromeProfile struct {
	dir   string
	lease *os.File
}

func chromeProfileRoot() (string, error) {
	root := filepath.Join(os.TempDir(), fmt.Sprintf("appkitchen-chrome-profiles-%d", os.Geteuid()))
	if err := os.Mkdir(root, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return "", err
	}
	if !privateProfileFile(info, true) {
		return "", fmt.Errorf("Chrome profile 根目录不属于当前服务用户或权限不安全: %s", root)
	}
	return filepath.EvalSymlinks(root)
}

func privateProfileFile(info os.FileInfo, directory bool) bool {
	if info.IsDir() != directory || (!directory && !info.Mode().IsRegular()) || info.Mode().Perm()&0077 != 0 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Geteuid()
}

func createChromeProfile(root string) (*chromeProfile, error) {
	dir, err := os.MkdirTemp(root, chromeProfilePrefix)
	if err != nil {
		return nil, err
	}
	p := &chromeProfile{dir: dir}
	lease, err := os.OpenFile(filepath.Join(dir, chromeProfileLease), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		_ = os.Remove(dir)
		return nil, err
	}
	if err := syscall.Flock(int(lease.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lease.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	if _, err := lease.WriteString(chromeProfileMarker); err != nil {
		_ = lease.Close()
		_ = os.RemoveAll(dir)
		return nil, err
	}
	p.lease = lease
	return p, nil
}

func (p *chromeProfile) path() string { return filepath.Join(p.dir, "profile") }

func (p *chromeProfile) close() error {
	defer p.lease.Close()
	return removeInactiveChromeProfile(p.dir)
}

func reapChromeProfiles(root string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	var failures []error
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), chromeProfilePrefix) {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		if err := reapChromeProfile(dir); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func reapChromeProfile(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil || !privateProfileFile(info, true) {
		return nil
	}
	fd, err := syscall.Open(filepath.Join(dir, chromeProfileLease), syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	lease := os.NewFile(uintptr(fd), chromeProfileLease)
	defer lease.Close()
	info, err = lease.Stat()
	if err != nil || !privateProfileFile(info, false) || info.Size() != int64(len(chromeProfileMarker)) {
		return nil
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil
		}
		return err
	}
	marker := make([]byte, len(chromeProfileMarker))
	if _, err := lease.ReadAt(marker, 0); err != nil || string(marker) != chromeProfileMarker {
		return nil
	}
	return removeInactiveChromeProfile(dir)
}

func removeInactiveChromeProfile(dir string) error {
	profile := filepath.Join(dir, "profile")
	alive, err := chromeProfileInUse(profile)
	if err != nil || alive {
		return err
	}
	return os.RemoveAll(dir)
}

func chromeProfileInUse(profile string) (bool, error) {
	// Chrome can outlive the server. Check its singleton lock when present
	// and the process arguments, which also cover Chrome before lock creation.
	lock, err := os.Readlink(filepath.Join(profile, "SingletonLock"))
	switch {
	case err == nil:
		separator := strings.LastIndexByte(lock, '-')
		host, hostErr := os.Hostname()
		if separator < 1 || hostErr != nil || lock[:separator] != host {
			return true, nil
		}
		pid, err := strconv.Atoi(lock[separator+1:])
		if err != nil || pid <= 0 {
			return true, nil
		}
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			return true, nil
		}
	case !errors.Is(err, os.ErrNotExist):
		return true, nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	processes, err := exec.CommandContext(ctx, "/bin/ps", "-axww", "-o", "command=").Output()
	if err != nil {
		return true, fmt.Errorf("检查 Chrome profile 的存活进程: %w", err)
	}
	return bytes.Contains(processes, []byte("--user-data-dir="+profile)), nil
}
