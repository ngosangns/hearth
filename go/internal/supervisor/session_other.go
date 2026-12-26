//go:build !linux

package supervisor

import "syscall"

func sessionOf(pid int64) (int, error) { return syscall.Getsid(int(pid)) }
