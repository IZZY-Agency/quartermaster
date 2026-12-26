package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/IZZY-Agency/quartermaster/internal/askgate"
	"github.com/IZZY-Agency/quartermaster/internal/config"
	"github.com/IZZY-Agency/quartermaster/internal/declog"
	"github.com/IZZY-Agency/quartermaster/internal/policy"
	"github.com/IZZY-Agency/quartermaster/internal/questions"
	"github.com/IZZY-Agency/quartermaster/internal/route"
	"github.com/IZZY-Agency/quartermaster/internal/up"
)

const askUsage = `usage:
  qm ask FILE
  qm ask -

Files a question to the owner in the project's question list, where it does
not scroll away. FILE (or - for stdin) is one JSON object:
  title        one line, required
  context      what is decided and why it matters
  options      [{"text": "..."}, ...], at most 9; [] for a free-text question
  pick         your own choice, 1-based; 0 for none
  pick_reason  why
  blocks       what waits for the answer: a worker's name, an issue
  blocking     true when work is stopped by it
  visual       true when the choice is about how something looks
  link         mockups or other material (required when visual)
  issue        where the answer is recorded
The ask gate runs first: a question answerable from its context, cheap to
undo and not a product ruling is refused. A question about looks needs a
link to mockups. The ask-gate rule's switch applies: off runs no judgment,
note only logs. The project is found as qm up done finds it.

The coordinator files questions, and so does a worker the owner asked for
(attended, QM_ATTENDED=1): its question records its name as the asker, and
it then runs qm questions wait in the background for the answer. A quiet
worker, or a reviewer, is refused: it asks the coordinator by message, and
the coordinator decides what it can and files the rest.
`

const questionsUsage = `usage:
  qm questions [--all] [--json]
  qm questions ID
  qm questions withdraw ID --why TEXT
  qm questions discuss ID [--note TEXT]
  qm questions settle ID [--choice N] --note TEXT
  qm questions --panel
  qm questions collect [--hook]
  qm questions rows
  qm questions wait

Lists the project's open questions to the owner, blocking first, then oldest
first, the ones in discussion last (marked "discuss"); --all adds answered and
withdrawn ones, --json prints the stored objects. With ID, prints that
question in full. withdraw withdraws an open question that no longer matters.
Answer one with qm answer.

  discuss  the owner's: sets an open question aside to discuss it in the
           conversation, with an optional note (what D does on the page). It
           stays open; the asker is told once (the coordinator by its
           watch, an attended worker by its qm questions wait)
  settle   the asker's: records the ruling the owner gave in the
           conversation on a question in discussion; --note (required) is the
           ruling in the owner's words or a faithful summary, --choice the
           option it chose. Any other open question is answered with qm answer
  wait     an attended worker's: waits for the questions it filed, and ends
           with the first answer (the choice, the note, what it blocked) or
           set-aside, each told once; run it in the background, and its end
           wakes the worker. A worker's question shows its asker ("asked by")

In agterm, while a question is open, a Questions row under the coordinator's
row shows them as a page; qm keeps it after every change to the list.
  --panel  opens that page as a floating panel on the agterm session it runs
           for (a keymap command's, else the shell's); the project is the
           folder's, as qm up done finds it. For every project at once, docked
           in the sidebar, with counts only, see qm panel
  collect  takes the answers the page left in the coordinator pane's agterm
           mailbox; a message that is not a valid answer is dropped. --hook:
           run by agterm's message hook, for the tab AGT_SESSION_ID only
  rows     brings the Questions row of every project up to date and makes the
           missing ones (a restored row is reused; qm up note --notify runs
           this at its launch)
`

const answerCmdUsage = `usage:
  qm answer ID [--choice N] [--note TEXT]

Answers an open question: --choice is an option's number, --note free text;
a question without options takes a note alone. One of the two at least.
`

func init() {
	commands["ask"] = command{"file a question to the owner: qm ask FILE", runAsk}
	commands["questions"] = command{"list the questions to the owner: qm questions [--all] [--json] [ID]", runQuestions}
	commands["answer"] = command{"answer a question: qm answer ID [--choice N] [--note TEXT]", runAnswer}
}

// askDeps are what qm ask judges a question with: Jev (nil when off), the
// privacy gate, whether Jev is QM_FAKE_JEV's fixture, and the ask-gate
// rule's mode (on, note or off), which qm ask follows as the hook does.
type askDeps struct {
	ask  route.Asker
	gate route.Gater
	fake bool
	mode string
}

// askJev builds qm ask's askDeps. Tests replace it.
var askJev = func() (askDeps, error) {
	d, err := routeDeps()
	if err != nil {
		return askDeps{}, err
	}
	cfg, err := config.Load()
	if err != nil {
		return askDeps{}, err
	}
	return askDeps{ask: d.ask, gate: d.gate, fake: d.fake, mode: cfg.Rule("ask-gate")}, nil
}

// askGateTimeout bounds the privacy gate and Jev at filing.
const askGateTimeout = 90 * time.Second

// errRefused: qm ask refused the question, and said why.
var errRefused = errors.New("refused")

// questionExit maps a question command's error to its exit code: 2 (with the
// usage) on bad usage, 1 otherwise.
func questionExit(of, usage string, err error, stderr io.Writer) int {
	switch {
	case err == nil, errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errRefused), errors.Is(err, errQuiet):
		return 1
	case errors.Is(err, errUsage):
		printErr(stderr, of, err)
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	printErr(stderr, of, err)
	return 1
}

// helpFirst prints usage when args start with -h or --help.
func helpFirst(args []string, usage string, stdout io.Writer) bool {
	if isHelp(args) {
		_, _ = fmt.Fprint(stdout, usage)
		return true
	}
	return false
}

// questionsProject is the project the question commands work on.
func questionsProject() (up.Project, error) {
	p, ok, err := projectHere()
	if err != nil {
		return up.Project{}, err
	}
	if !ok {
		return up.Project{}, errors.New("no qm up project here: run qm up in the project's folder, or set QM_PROJECT_ID")
	}
	return p, nil
}

// logQuestion appends a question record: the question's id and numbers,
// never its text. A record that cannot be written is said on stderr.
func logQuestion(stderr io.Writer, p up.Project, action, id string, detail map[string]any) {
	b, _ := json.Marshal(detail)
	err := declog.Append(route.Record{
		Time: time.Now().UTC(), Kind: "question", Project: p.Root, UpProject: p.ID,
		Name: id, Action: action, Detail: string(b),
	})
	if err != nil {
		printErr(stderr, "qm: decision log", err)
	}
}

func runAsk(args []string, stdout, stderr io.Writer) int {
	if helpFirst(args, askUsage, stdout) {
		return 0
	}
	return questionExit("qm ask", askUsage, askMain(args, stdout, stderr), stderr)
}

func askMain(args []string, stdout, stderr io.Writer) error {
	if len(args) != 1 || (strings.HasPrefix(args[0], "-") && args[0] != "-") {
		return fmt.Errorf("%w: qm ask takes one question file", errUsage)
	}
	var in io.Reader = os.Stdin
	if args[0] != "-" {
		f, err := os.Open(args[0])
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	d, err := questions.ParseDraft(in)
	if err != nil {
		return err
	}
	if err := d.Validate(); err != nil {
		return err
	}
	asker, err := askerHere()
	if err != nil {
		printLine(stderr, "qm ask: %s", err)
		return errRefused
	}
	p, err := questionsProject()
	if err != nil {
		return err
	}
	if d.Visual && !d.HasLink() {
		logQuestion(stderr, p, "refused-visual", "", map[string]any{"by": "field"})
		printLine(stderr, "qm ask: %s", visualRefusal)
		return errRefused
	}

	detail := map[string]any{"options": len(d.Options), "blocking": d.Blocking}
	deps, err := askJev()
	switch {
	case err != nil:
		// Jev and the gate cannot be built (a broken config): the question
		// goes through, as with a failing call.
		gateFailed(stderr, p, "setup", err, detail)
	case deps.ask == nil:
		detail["gate"] = "off"
	case deps.mode != "on" && deps.mode != "note":
		detail["gate"] = "rule-off"
	default:
		if deps.fake {
			detail["fake_jev"] = true
		}
		if err := judgeQuestion(stderr, p, d, deps, detail); err != nil {
			return err
		}
	}
	if asker != "" {
		detail["by"] = "worker"
	}
	q, err := questions.FileBy(p.ID, asker, d, time.Now())
	if err != nil {
		return err
	}
	logQuestion(stderr, p, "filed", q.ID, detail)
	printLine(stdout, "filed question %s: %s", q.ID, q.Title)
	printLine(stdout, "the owner sees it in qm questions, and answers with qm answer %s", q.ID)
	if asker != "" {
		printLine(stdout, "run qm questions wait in the background (Bash with run_in_background): it ends with the answer and wakes you")
	}
	refreshPage(stderr, p, &q)
	return nil
}

// judgeQuestion runs the ask gate, and the visual judgment when the
// question is neither marked visual nor linked, over d; it fills detail with
// the answers. errRefused when the gate or the visual judgment refuses; a
// failing call is logged and lets the question through.
func judgeQuestion(stderr io.Writer, p up.Project, d questions.Draft, deps askDeps, detail map[string]any) error {
	extra := map[string]policy.Question(nil)
	if !d.Visual && !d.HasLink() {
		extra = policy.AskVisual
	}
	ctx, cancel := context.WithTimeout(context.Background(), askGateTimeout)
	v, err := askgate.Judge(ctx, deps.ask, deps.gate, d.Context, d.GateText(), extra)
	cancel()
	switch {
	case err != nil:
		// A failing call never refuses: the question goes through.
		gateFailed(stderr, p, askgate.Stage(err), err, detail)
		return nil
	case v.Local:
		detail["gate"] = "local"
		return nil
	}
	detail["gate"] = "jev"
	detail["answerable"], detail["cheap"], detail["ruling"] = v.Answerable(), v.Cheap(), v.Ruling()
	if extra != nil {
		detail["visual"] = v.Noul("about_looks")
	}
	refusal, action, would := "", "", ""
	switch {
	case v.Deny():
		refusal, action, would = askgate.Reason, "refused-gate", "gate"
	case extra != nil && v.Noul("about_looks") >= policy.YesAt:
		detail["by"] = "jev"
		refusal, action, would = visualRefusal, "refused-visual", "visual"
	default:
		return nil
	}
	if deps.mode == "note" {
		// Note mode only logs what the rule would have done.
		detail["would_refuse"] = would
		return nil
	}
	logQuestion(stderr, p, action, "", detail)
	printLine(stderr, "qm ask: %s", refusal)
	return errRefused
}

// gateFailed records that the gate could not judge a question, which goes
// through: an error record naming the stage that failed (its text may quote
// the question, so it stays on stderr), and "error" as the filing's gate.
func gateFailed(stderr io.Writer, p up.Project, stage string, err error, detail map[string]any) {
	if stage == "" {
		stage = "setup"
	}
	_ = declog.Append(route.Record{Time: time.Now().UTC(), Kind: "error", Rule: "ask", UpProject: p.ID, Detail: stage + " failed"})
	printErr(stderr, "qm ask: the gate could not judge the question, filed without it", err)
	detail["gate"] = "error"
}

// visualRefusal is what qm ask says to a question about looks without a link.
const visualRefusal = "a question about how something looks needs mockups first: draw three options, " +
	"put their link in \"link\" (and \"visual\": true), then ask again"

func runQuestions(args []string, stdout, stderr io.Writer) int {
	if helpFirst(args, questionsUsage, stdout) {
		return 0
	}
	return questionExit("qm questions", questionsUsage, questionsMain(args, stdout, stderr), stderr)
}

func questionsMain(args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 {
		switch args[0] {
		case "withdraw":
			return withdrawMain(args[1:], stdout, stderr)
		case "discuss":
			return discussMain(args[1:], stdout, stderr)
		case "settle":
			return settleMain(args[1:], stdout, stderr)
		case "collect":
			return collectMain(args[1:], stdout, stderr)
		case "rows":
			return rowsMain(args[1:], stderr)
		case "wait":
			return waitMain(args[1:], stdout, stderr)
		}
	}
	var all, asJSON, panel bool
	fs := flag.NewFlagSet("qm questions", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&all, "all", false, "")
	fs.BoolVar(&asJSON, "json", false, "")
	fs.BoolVar(&panel, "panel", false, "")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	if panel {
		if all || asJSON || len(pos) > 0 {
			return fmt.Errorf("%w: qm questions --panel takes nothing else", errUsage)
		}
		return panelMain(stderr)
	}
	if len(pos) > 1 || (len(pos) == 1 && (all || asJSON)) {
		return fmt.Errorf("%w: qm questions takes --all and --json, or one question id", errUsage)
	}
	p, err := questionsProject()
	if err != nil {
		return err
	}
	if len(pos) == 1 {
		q, err := questions.Load(p.ID, pos[0])
		if err != nil {
			return err
		}
		showQuestion(stdout, q, time.Now())
		return nil
	}
	qs, bad := questions.List(p.ID)
	shown := []questions.Question{}
	for _, q := range qs {
		if all || q.State == questions.StateOpen {
			shown = append(shown, q)
		}
	}
	questions.Sort(shown)
	if asJSON {
		if err := printJSON(stdout, shown); err != nil {
			return err
		}
	} else {
		if len(shown) == 0 {
			if all {
				printLine(stdout, "no questions")
			} else {
				printLine(stdout, "no open questions")
			}
		}
		now := time.Now()
		for _, q := range shown {
			mark := ""
			switch {
			case q.State != questions.StateOpen:
				mark = q.State
			case q.InDiscussion():
				mark = "discuss"
			case q.Blocking:
				mark = "blocking"
			}
			by := ""
			if !q.ByCoordinator() {
				by = " (asked by " + q.Asker + ")"
			}
			printLine(stdout, "%-10s %4s %-9s %s%s", q.ID, questions.Age(now.Sub(q.Created)), mark, q.Title, by)
		}
	}
	for _, err := range bad {
		printErr(stderr, "qm questions", err)
	}
	if len(bad) > 0 {
		return errQuiet
	}
	return nil
}

// parseInterspersed parses fs's flags wherever they stand among args and
// returns the other arguments, in order.
func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return pos, nil
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// optionText is option n of q as the owner reads it, "N. text".
func optionText(q questions.Question, n int) string {
	if n < 1 || n > len(q.Options) {
		return fmt.Sprintf("%d", n)
	}
	return fmt.Sprintf("%d. %s", n, q.Options[n-1].Text)
}

// showQuestion prints q in full; every text read from its file is printed
// without control characters (plain.Line, a line at a time).
func showQuestion(w io.Writer, q questions.Question, now time.Time) {
	printLine(w, "%s: %s", q.ID, q.Title)
	printLine(w, "state: %s, filed %s ago (%s)", q.State, questions.Age(now.Sub(q.Created)), q.Created.UTC().Format(time.RFC3339))
	if !q.ByCoordinator() {
		printLine(w, "asked by: %s", q.Asker)
	}
	if ctx := strings.TrimSpace(q.Context); ctx != "" {
		_, _ = fmt.Fprintln(w)
		for l := range strings.SplitSeq(ctx, "\n") {
			printLine(w, "  %s", l)
		}
	}
	if len(q.Options) > 0 {
		_, _ = fmt.Fprintln(w)
		printLine(w, "options:")
		for i := range q.Options {
			printLine(w, "  %s", optionText(q, i+1))
		}
	}
	_, _ = fmt.Fprintln(w)
	if q.Pick > 0 {
		reason := ""
		if q.PickReason != "" {
			reason = " (" + q.PickReason + ")"
		}
		printLine(w, "pick: %d%s", q.Pick, reason)
	}
	if q.Blocks != "" || q.Blocking {
		blocks, mark := q.Blocks, ""
		if blocks == "" {
			blocks = "-"
		}
		if q.Blocking {
			mark = " (blocking)"
		}
		printLine(w, "blocks: %s%s", blocks, mark)
	}
	if q.Link != "" {
		printLine(w, "link: %s", q.Link)
	}
	if q.Issue != "" {
		printLine(w, "issue: %s", q.Issue)
	}
	if d := q.Discussion; d != nil {
		since := d.Since.UTC().Format(time.RFC3339)
		if q.InDiscussion() {
			printLine(w, "in discussion since %s (%s ago), via %s", since, questions.Age(now.Sub(d.Since)), d.Via)
		} else {
			printLine(w, "set aside to discuss: %s, via %s", since, d.Via)
		}
		if d.Note != "" {
			printLine(w, "discussion note: %s", d.Note)
		}
	}
	switch q.State {
	case questions.StateAnswered:
		if a := q.Answer; a != nil {
			if a.Choice > 0 {
				printLine(w, "answer: %s", optionText(q, a.Choice))
			} else if len(q.Options) > 0 {
				printLine(w, "answer: none of the options; the owner's own answer")
			}
			if a.Note != "" {
				printLine(w, "note: %s", a.Note)
			}
			printLine(w, "answered: %s, via %s", q.AnsweredAt.UTC().Format(time.RFC3339), a.Via)
		}
	case questions.StateWithdrawn:
		printLine(w, "withdrawn: %s: %s", q.WithdrawnAt.UTC().Format(time.RFC3339), q.WithdrawnReason)
	}
}

func withdrawMain(args []string, stdout, stderr io.Writer) error {
	var why string
	fs := flag.NewFlagSet("qm questions withdraw", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&why, "why", "", "")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	if len(pos) != 1 || strings.TrimSpace(why) == "" {
		return fmt.Errorf("%w: qm questions withdraw takes one question id and --why TEXT", errUsage)
	}
	p, err := questionsProject()
	if err != nil {
		return err
	}
	if err := askersOnly(p.ID, pos[0]); err != nil {
		return err
	}
	q, err := questions.Withdraw(p.ID, pos[0], why, time.Now())
	if err != nil {
		return err
	}
	logQuestion(stderr, p, "withdrawn", q.ID, map[string]any{"seconds": int(q.WithdrawnAt.Sub(q.Created) / time.Second)})
	printLine(stdout, "withdrew question %s: %s", q.ID, q.Title)
	refreshPage(stderr, p, nil)
	return nil
}

func runAnswer(args []string, stdout, stderr io.Writer) int {
	if helpFirst(args, answerCmdUsage, stdout) {
		return 0
	}
	return questionExit("qm answer", answerCmdUsage, answerMain(args, stdout, stderr), stderr)
}

func answerMain(args []string, stdout, stderr io.Writer) error {
	var choice int
	var note string
	fs := flag.NewFlagSet("qm answer", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.IntVar(&choice, "choice", 0, "")
	fs.StringVar(&note, "note", "", "")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	if len(pos) != 1 {
		return fmt.Errorf("%w: qm answer takes one question id", errUsage)
	}
	if choice == 0 && strings.TrimSpace(note) == "" {
		return fmt.Errorf("%w: give --choice N, --note TEXT or both", errUsage)
	}
	p, err := questionsProject()
	if err != nil {
		return err
	}
	if err := ownersOnly("qm answer"); err != nil {
		return err
	}
	q, err := questions.AnswerQuestion(p.ID, pos[0], choice, note, "terminal", time.Now())
	if err != nil {
		return err
	}
	logAnswer(stderr, p, q, choice, note, "terminal")
	printAnswer(stdout, q, choice, note)
	refreshPage(stderr, p, nil)
	return nil
}

// logAnswer records the answer of q, given via terminal or page.
func logAnswer(stderr io.Writer, p up.Project, q questions.Question, choice int, note, via string) {
	detail := map[string]any{
		"seconds": int(q.AnsweredAt.Sub(q.Created) / time.Second),
		"choice":  choice, "note": note != "", "via": via,
	}
	if q.Pick > 0 {
		detail["pick"] = choice == q.Pick
	}
	logQuestion(stderr, p, "answered", q.ID, detail)
}

// printAnswer says what answer q took.
func printAnswer(stdout io.Writer, q questions.Question, choice int, note string) {
	switch {
	case choice > 0:
		printLine(stdout, "answered question %s (%s): %s", q.ID, q.Title, optionText(q, choice))
	case len(q.Options) > 0:
		printLine(stdout, "answered question %s (%s) with your own answer, none of the options", q.ID, q.Title)
	default:
		printLine(stdout, "answered question %s (%s) with a note", q.ID, q.Title)
	}
	if note != "" {
		printLine(stdout, "note: %s", note)
	}
}

func discussMain(args []string, stdout, stderr io.Writer) error {
	var note string
	fs := flag.NewFlagSet("qm questions discuss", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&note, "note", "", "")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	if len(pos) != 1 {
		return fmt.Errorf("%w: qm questions discuss takes one question id and an optional --note TEXT", errUsage)
	}
	p, err := questionsProject()
	if err != nil {
		return err
	}
	if err := ownersOnly("qm questions discuss"); err != nil {
		return err
	}
	q, err := questions.Discuss(context.Background(), p.ID, pos[0], note, "terminal", time.Now())
	if err != nil {
		return err
	}
	logQuestion(stderr, p, "discussed", q.ID, map[string]any{"note": note != "", "via": "terminal"})
	printDiscuss(stdout, q)
	refreshPage(stderr, p, nil)
	return nil
}

// printDiscuss says that q was set aside to discuss.
func printDiscuss(stdout io.Writer, q questions.Question) {
	printLine(stdout, "set aside question %s (%s) to discuss in the conversation", q.ID, q.Title)
}

func settleMain(args []string, stdout, stderr io.Writer) error {
	var choice int
	var note string
	fs := flag.NewFlagSet("qm questions settle", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.IntVar(&choice, "choice", 0, "")
	fs.StringVar(&note, "note", "", "")
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		return fmt.Errorf("%w: %v", errUsage, err)
	}
	if len(pos) != 1 || strings.TrimSpace(note) == "" {
		return fmt.Errorf("%w: qm questions settle takes one question id, --note TEXT (the owner's ruling) and an optional --choice N", errUsage)
	}
	p, err := questionsProject()
	if err != nil {
		return err
	}
	if err := askersOnly(p.ID, pos[0]); err != nil {
		return err
	}
	q, err := questions.Settle(context.Background(), p.ID, pos[0], choice, note, time.Now())
	if err != nil {
		return err
	}
	logAnswer(stderr, p, q, choice, note, questions.ViaConversation)
	if choice > 0 {
		printLine(stdout, "settled question %s (%s): %s", q.ID, q.Title, optionText(q, choice))
	} else {
		printLine(stdout, "settled question %s (%s) with the ruling in the note", q.ID, q.Title)
	}
	printLine(stdout, "note: %s", note)
	refreshPage(stderr, p, nil)
	return nil
}
