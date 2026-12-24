//go:build !windows

package compat

import (
	"errors"
	"os"
	"os/exec"
	"sync"
	"syscall"
)

type jobGuard struct {
	mu   sync.Mutex
	pids map[int]struct{}
}

func newJobGuard() *jobGuard { return &jobGuard{pids: make(map[int]struct{})} }

func (j *jobGuard) attach(cmd *exec.Cmd) {
	if j == nil || cmd.Process == nil {
		return
	}
	j.mu.Lock()
	j.pids[cmd.Process.Pid] = struct{}{}
	j.mu.Unlock()
}

func (j *jobGuard) terminate() {
	if j == nil {
		return
	}
	j.mu.Lock()
	pids := make([]int, 0, len(j.pids))
	for pid := range j.pids {
		pids = append(pids, pid)
	}
	j.pids = make(map[int]struct{})
	j.mu.Unlock()
	for _, pid := range pids {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

func (j *jobGuard) close() { j.terminate() }

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func diskFreeBytes(dir string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, false
	}
	return st.Bavail * uint64(st.Bsize), true
}

func isTransientLockErr(err error) bool {
	return errors.Is(err, syscall.EBUSY) || errors.Is(err, syscall.EAGAIN)
}

func isDiskFullErr(err error) bool {
	return errors.Is(err, syscall.ENOSPC)
}

func isReparsePoint(path string) bool {
	info, err := os.Lstat(path)
	return err != nil || info.Mode()&os.ModeSymlink != 0
}

func tryLockFile(path string, create bool) (*os.File, bool) {
	if create {
		if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
			return nil, false
		} else if err != nil && !os.IsNotExist(err) {
			return nil, false
		}
	} else {
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			return nil, false
		}
	}
	flags := os.O_RDWR | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
	if create {
		flags |= os.O_CREATE
	}
	f, err := os.OpenFile(path, flags, 0600)
	if err != nil {
		return nil, false
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, false
	}
	return f, true
}
