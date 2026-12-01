package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func checkinWorker(t *testing.T) *upMachine {
	t.Helper()
	m := newUpMachine(t)
	m.worker(t, m.project(t), "w")
	liveWorker(t)
	turnHook(t, "turn-start", "UserPromptSubmit")
	return m
}

func TestWatchCheckinFlag(t *testing.T) {
	m := checkinWorker(t)
	// The worker's last tool call is on the transcript's tail.
	f, err := os.OpenFile(filepath.Join(m.claude, "projects", "p", upWorkerID+".jsonl"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	line, err := os.ReadFile(filepath.Join("testdata", "up", "tool-use-line.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(line); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	sleeps := 0
	fakeClock(t, func(n int) { sleeps = n })
	var out, errb bytes.Buffer
	if code := run([]string{"watch", "--silent", "100000h", "--interval", "1s", "--checkin", "5s"}, &out, &errb); code != 0 {
		t.Fatalf("exit %d, stderr %q", code, errb.String())
	}
	got := out.String()
	_, got, _ = strings.Cut(got, "qm watch: check-in") // after the first table
	got = "qm watch: check-in" + got
	if sleeps != 5 || !strings.Contains(got, "check-in after 5s, not an event") || !strings.Contains(got, "Bash go test ./internal/watch/... [2J") || strings.Contains(got, "\x1b") {
		t.Fatalf("sleeps %d, out:\n%q", sleeps, got)
	}
	for line := range strings.SplitSeq(got, "\n") {
		if strings.HasPrefix(line, "  w ") && !strings.Contains(line, "working") {
			t.Fatalf("line %q", line)
		}
	}
}

func TestWatchCheckinConfigAndFlagOverride(t *testing.T) {
	checkinWorker(t)
	writeConfig(t, `{"watch":{"checkin_minutes":1}}`)
	sleeps := 0
	fakeClock(t, func(n int) { sleeps = n })
	var out, errb bytes.Buffer
	if code := run([]string{"watch", "--silent", "100000h", "--interval", "10s"}, &out, &errb); code != 0 || sleeps != 6 || !strings.Contains(out.String(), "check-in after 1m") {
		t.Fatalf("exit %d, sleeps %d, stderr %q, out:\n%s", code, sleeps, errb.String(), out.String())
	}
	// --checkin 0 turns it off for one watch; --timeout still ends it.
	out.Reset()
	if code := run([]string{"watch", "--silent", "100000h", "--interval", "10s", "--checkin", "0", "--timeout", "2m"}, &out, &errb); code != 0 || strings.Contains(out.String(), "check-in") || !strings.Contains(out.String(), "timeout after 2m0s") {
		t.Fatalf("exit %d, out:\n%s", code, out.String())
	}
}

func TestWatchCheckinConfigZeroIsNone(t *testing.T) {
	checkinWorker(t)
	writeConfig(t, `{"watch":{"checkin_minutes":0}}`)
	fakeClock(t, nil)
	var out, errb bytes.Buffer
	if code := run([]string{"watch", "--silent", "100000h", "--interval", "1m", "--timeout", "20m"}, &out, &errb); code != 0 || strings.Contains(out.String(), "check-in") {
		t.Fatalf("exit %d, out:\n%s", code, out.String())
	}
}

func TestWatchBadCheckin(t *testing.T) {
	checkinWorker(t)
	var out, errb bytes.Buffer
	if code := run([]string{"watch", "--checkin", "-1s"}, &out, &errb); code != 2 || !strings.Contains(errb.String(), "--checkin must not be negative") {
		t.Fatalf("flag: exit %d, stderr %q", code, errb.String())
	}
	errb.Reset()
	writeConfig(t, `{"watch":{"checkin_minutes":-3}}`)
	if code := run([]string{"watch"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "watch.checkin_minutes is -3") {
		t.Fatalf("config: exit %d, stderr %q", code, errb.String())
	}
}

func TestWatchHelpNamesCheckin(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"watch", "-h"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "--checkin DURATION") || !strings.Contains(out.String(), "watch.checkin_minutes") {
		t.Fatalf("exit %d, out:\n%s", code, out.String())
	}
}
