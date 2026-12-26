package main

import "syscall"

// sessionOf is the session of process pid, 0 for this one. Linux's syscall
// package has no Getsid, so the call is made by number.
func sessionOf(pid int) (int, error) {
	sid, _, errno := syscall.RawSyscall(syscall.SYS_GETSID, uintptr(pid), 0, 0)
	if errno != 0 {
		return 0, errno
	}
	return int(sid), nil
}
