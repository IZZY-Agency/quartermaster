//go:build !linux

package main

import "syscall"

// sessionOf is the session of process pid, 0 for this one.
func sessionOf(pid int) (int, error) { return syscall.Getsid(pid) }
