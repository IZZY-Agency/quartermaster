package route

import "fmt"

// The handoff warning (#108): qm spawn worker and qm route worker say, in one
// line, when a worker is likely to hand off to a successor (pass the share of
// its compact window at which it is told to). The rule and its figures come
// from one measurement; a later one replaces them here, and nowhere else.

// handoffMeasured is when the figures below were measured: the first sessions
// of the workers started from 2026-11-24 (the handoff at 85%) to that day.
const handoffMeasured = "2026-12-08"

// handoffRuleShare is the share of the workers the whole rule flags that
// handed off (96 of 193 in the replay): the figure for a signal with too few
// workers for one of its own.
const handoffRuleShare = 50

// handoffSignals are the rule's signals, strongest (the largest measured
// share) first. A row signal matches the decision's row; a type signal, the
// worker's type at size L. Of, for a signal with a figure of its own, is the
// count behind it; when, what differed then from the table of this qm.
// Row risk-big picked opus/xhigh when it was measured; from 0.7.0 it picks
// opus/high, so its figure says so.
var handoffSignals = []struct {
	signal  string
	row     string // a row signal
	typ     string // a type signal, at size L
	percent int    // 0: too few workers, the rule's share is said instead
	of      string
	when    string
}{
	{signal: "row risk-big", row: "risk-big", percent: 63, of: "35 of 56", when: "when the row picked opus/xhigh"},
	{signal: "feature/L", typ: "feature", percent: 55, of: "42 of 76"},
	{signal: "ui/L", typ: "ui"},
	{signal: "migration/L", typ: "migration"},
	{signal: "row m", row: "m", percent: 39, of: "28 of 72"},
}

// HandoffSignal is the strongest handoff signal of a worker decision of type
// typ and size size, "" for none: size L of type feature, ui or migration, or
// the row m or risk-big. A forced pick has no row, so only its type and size
// count. A review, as a decision or a worker of --type review, never has one.
func HandoffSignal(d Decision, typ, size string) string {
	if d.Kind != "worker" || typ == "review" {
		return ""
	}
	for _, s := range handoffSignals {
		switch {
		case s.row != "" && s.row == d.Row:
			return s.signal
		case s.typ != "" && s.typ == typ && size == "L":
			return s.signal
		}
	}
	return ""
}

// handoffAdvice is what the coordinator can do about it.
const handoffAdvice = "split the brief into independent parts with their own pull requests, or go on and expect a handoff"

// HandoffLine is the warning for a signal HandoffSignal gave: the signal, the
// share of such workers that handed off and what to do. "" for no signal. A
// signal this qm does not know (a later qm's, read from the log) is named
// with no figure.
func HandoffLine(signal string) string {
	if signal == "" {
		return ""
	}
	const head = "likely to hand off to a successor: "
	for _, s := range handoffSignals {
		if s.signal != signal {
			continue
		}
		measured := "measured " + handoffMeasured
		if s.when != "" {
			measured += ", " + s.when
		}
		switch {
		case s.row != "":
			return fmt.Sprintf("%sof the workers in row %s, %d%% did (%s, %s); %s", head, s.row, s.percent, s.of, measured, handoffAdvice)
		case s.percent != 0:
			return fmt.Sprintf("%sof the size L %s workers, %d%% did (%s, %s); %s", head, s.typ, s.percent, s.of, measured, handoffAdvice)
		default:
			return fmt.Sprintf("%sa size L %s worker; of all the workers this warning flags, %d%% did (too few size L %s workers for a figure of their own, measured %s); %s", head, s.typ, handoffRuleShare, s.typ, handoffMeasured, handoffAdvice)
		}
	}
	return head + signal + "; " + handoffAdvice
}
