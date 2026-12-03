package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"testing"

	"github.com/IZZY-Agency/quartermaster/internal/watch"
)

// Every way qm watch ends writes one line on stderr saying why (#151).
func TestWatchExitSaysWhy(t *testing.T) {
	cases := []struct {
		name string
		why  string
		err  error
		sig  int
		code int
		line string
	}{
		{"event", watch.WhyEvent, nil, 0, 0, "qm watch: ended: an event was reported\n"},
		{"check-in", watch.WhyCheckin, nil, 0, 0, "qm watch: ended: check-in\n"},
		{"nothing", watch.WhyNothing, nil, 0, 0, "qm watch: ended: nothing left to wait for\n"},
		{"timeout", watch.WhyTimeout, nil, 0, 0, "qm watch: ended: timeout\n"},
		{"sigterm", "", context.Canceled, int(syscall.SIGTERM), 143, "qm watch: ended: SIGTERM (exit 143)\n"},
		{"sigint", "", context.Canceled, int(syscall.SIGINT), 130, "qm watch: ended: SIGINT (exit 130)\n"},
		{"sighup", "", context.Canceled, int(syscall.SIGHUP), 129, "qm watch: ended: SIGHUP (exit 129)\n"},
		{"sigusr1", "", context.Canceled, int(syscall.SIGUSR1), 128 + int(syscall.SIGUSR1), "qm watch: ended: SIGUSR1 (exit "},
		{"canceled, no signal", "", context.Canceled, 0, 130, "qm watch: ended: SIGINT (exit 130)\n"},
		{"error", "", errors.New("disk on fire"), 0, 1, "qm watch: disk on fire\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var errb bytes.Buffer
			if code := watchExitWhy(c.why, c.err, c.sig, &errb); code != c.code {
				t.Fatalf("exit %d", code)
			}
			if !strings.HasPrefix(errb.String(), c.line) || strings.Count(errb.String(), "\n") != 1 {
				t.Fatalf("stderr %q", errb.String())
			}
		})
	}
}

func TestSignalNameUnknown(t *testing.T) {
	if got := signalName(syscall.Signal(16)); got != "signal 16" {
		t.Fatalf("%q", got)
	}
}

// A user signal sent to qm watch ends it by name, as SIGTERM and SIGINT do.
func TestWatchEndsNamedOnUserSignal(t *testing.T) {
	if signal.Ignored(syscall.SIGUSR1) {
		t.Skip("SIGUSR1 is ignored here")
	}
	m := newUpMachine(t)
	m.worker(t, m.project(t), "w")
	blockProcs(t, func() { _ = syscall.Kill(os.Getpid(), syscall.SIGUSR1) })
	var out, errb bytes.Buffer
	code := runWatch([]string{"--silent", "100000h"}, &out, &errb)
	if code != 128+int(syscall.SIGUSR1) || !strings.Contains(errb.String(), "qm watch: ended: SIGUSR1") {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
}
