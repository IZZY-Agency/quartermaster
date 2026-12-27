//go:build darwin || linux

package main

import (
	"syscall"
	"unsafe"
)

// isForeground says whether this process is in the foreground process group of
// the terminal fd, the one that can read it (tcgetpgrp against getpgrp). False
// when it cannot be told.
func isForeground(fd uintptr) bool {
	var pgrp int32
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(syscall.TIOCGPGRP), uintptr(unsafe.Pointer(&pgrp)))
	return e == 0 && int(pgrp) == syscall.Getpgrp()
}
