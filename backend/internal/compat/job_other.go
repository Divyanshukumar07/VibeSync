//go:build !windows

package compat

import (
	"os"
	"os/exec"
	"syscall"
)

type jobGuard struct{}

func newJobGuard() *jobGuard         { return nil }
func (j *jobGuard) attach(*exec.Cmd) {}
func (j *jobGuard) close()           {}
func hideWindow(*exec.Cmd)           {}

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
	flags := os.O_RDWR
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
