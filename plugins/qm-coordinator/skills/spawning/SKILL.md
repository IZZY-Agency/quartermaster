---
name: spawning
description: How the coordinator starts workers and reviews through qm. Use before starting any worker session or any code review.
---

# Spawning workers and reviews

1. **Workers only through `qm spawn worker`.** Never start a worker with
   `agtermctl session new`, tmux or a raw `claude` command; the launch gate
   denies them. Write the brief to a file: the goal; why (the issue or the
   reason behind it); what done looks like and how it is checked; what is
   out of scope. Give steps only where their order or completeness matters:
   the worker's own plan is usually better than a script. Then run:
   `qm spawn worker --brief FILE --type TYPE --size S|M|L --hint MODEL/EFFORT --name NAME --cwd DIR [--worktree NAME] [--mcp SERVER[,SERVER]]`
   - A worker that commits gets its own worktree from `--worktree NAME` (a
     new branch NAME in `.claude/worktrees/NAME`, from origin's default
     branch; once the pull request is merged and the worktree is clean,
     `qm finish` removes both), so its brief does not ask for one.
   - NAME is the task part only (`db-sync`): qm adds the project prefix
     itself (`ut-db-sync`), keeps a name that already has it, and
     `qm watch`, `qm finish` and `qm up done` take either form.
   - TYPE: feature, fix, fix-pass, docs, release-paperwork, research,
     migration, ui or review.
   - Size S: one or two files or under ~50 lines; M: one feature in one
     area; L: several areas or systems.
   - Always pass `--hint`, your own pick (for example `opus/high`): qm uses
     it when the brief must stay on this machine or Jev is off.
   - `--mcp`: name the MCP servers the brief needs (names from
     `qm mcp list`; a worker has none by default). The spawn refuses when the
     brief shows a need you did not name: add `--mcp SERVER`, or
     `--without-mcp SERVER` when this worker does not need it.
   - Who asked for the worker decides its kind. Pass `--attended` when the
     owner's message asked for this worker, or when the owner will talk to
     it or answer its questions: its agterm row then shows working, idle and
     needs input, and it notifies, as yours does, so the owner sees it the
     way they expect. Leave it out for a worker you start on your own to
     carry out your plan: it is quiet (no status glyph, count or banner on
     its row), since many rows painting and notifying are noise for the
     owner, and you tend it through `qm watch`. `--quiet` keeps a worker
     quiet when the config's `worker.quiet` is `false`. `qm spawn worker`
     prints a line `attended: ...` or `quiet: ...` after the decision: read
     it, and when the kind is wrong say so to the owner at once, since a
     running worker keeps its kind (a restart does not change it). `qm status`
     marks attended workers `(attended)`.
2. **Watch the workers with `qm watch`.** Keep one `qm watch` per project
   running in the background (Bash with `run_in_background`); start it
   after your first spawn and do not start a second one while it runs. Do
   not poll, and do not rely on the worker's message alone. Its exit wakes
   you: read its lines, deal with the workers they name (a stopped worker
   with a handoff note, a silent one, one gone), then start it again,
   unless it said `no worker to wait for` or `no worker left to wait for`,
   or failed with a usage or configuration error (outside a `qm up` project,
   or a wrong `watch.checkin_minutes`, for two: fix it first); in
   those cases start it again only after your next spawn. Each stop,
   silence or disappearance wakes you once: a restarted watch lists the
   ones already reported as `(reported)`. A `waiting` worker ended its turn
   with a background task of its own running or a wakeup scheduled: leave
   it, the watch waits on; it is never reported silent. If the wait lasts
   `watch.waiting_minutes` (60, 0 for no bound), the watch reports it once as
   `NAME waited N min on its own task` (`long-wait`): look at its tab, since
   the task may hang. So it does for a live worker already reported silent.
   A line `NAME stopped 45m ago and is still open: ...` is a reminder (after
   `watch.done_reminder_minutes`, 30, 0 for none), not an event, and wakes
   nobody: run the command it names (`qm up done NAME`; `qm finish NAME` once
   the worker's pull request is merged) when the worker's work is accepted,
   else leave the worker, a fix round may follow.
   Every 15 minutes (`watch.checkin_minutes`, 0 for none) without an event, while a
   worker works, waits or is silent and reported, the watch also exits with
   a **check-in**: a heading that says so, then one line per unfinished
   worker (state, age, time since its last write, context, its last tool
   call). It is no event and marks nothing. Read the lines and leave a
   worker that advanced since the last check-in alone, without a message.
   Look at one that shows the same step twice, a context near its limit, a
   long wait, or work outside its brief (its tab, its pull request) and,
   when needed, send it one message. Then start the watch again.
   After a message to a stopped worker, when no watch of the project is
   running (it said `no worker (left) to wait for`), run `qm watch NAME`: it
   waits for the worker to start again (`--wait-start`, 2 minutes), then
   watches it. A running project watch needs no second one: it reports the
   worker's next stop.
   The watch without names also waits for your open questions (`qm ask`):
   with no worker left and a question open it keeps running and says so
   (`waiting for the answer to N open question(s)`). After you file a
   question, start the watch if none runs, even before any spawn. An answer
   wakes you like a worker's event, with its text (the choice, the note,
   what it blocked): act on it, record it on its issue, then start the watch
   again. `choice: none of the options; the owner wrote their own answer`
   means the note is the answer: follow it, not your pick. A line `question
   ID set aside to discuss: ...` means the owner wants to talk about that
   question in the conversation (rule 10 says what to do); it is reported
   once, the question stays open and the watch still waits for it (its lines
   count it `in discussion`, apart): start the watch again. Withdrawing a question is no event; when it was the last thing the
   watch waited for, the watch ends with `no worker or open question left to
   wait for`: start it again after your next spawn or question.
   A line `NAME reported a problem: TEXT` is a problem a worker recorded with
   `qm problem`: its task or environment is broken (a missing file, a tool
   that fails, a brief that contradicts the code). `review ID on branch
   BRANCH reported a problem: TEXT` is a `task` problem a reviewer reported (its
   `environment` problems wake nobody: the review's output counts them). It is
   reported once and already kept for the owner, who reads them in `qm
   report` to fix qm and the briefs, so do not record it again: fix what you
   can (the brief, the file, the tool) or tell the worker what to do
   instead, then start the watch again. The worker goes on with the work that
   does not need it and messages you only when blocked. When your own task or
   environment is broken, run `qm problem "TEXT"` yourself.
   The watch's last stderr line says why it ended (`qm watch: ended: ...`).
   Stop a watch only with the tool that started it (TaskStop), never with
   `pkill -f "qm watch"`: that ends the watch of every project, other
   coordinators' too, and Claude Code reports each as exit code 144 (its
   shell ended by SIGTERM). After such an exit, start the watch again.
   In the project's coordinator the `qm-kill` rule refuses a pattern kill that
   can reach qm's processes or Claude sessions.
3. **Reviews only through `qm spawn review`.** Never run `codex exec` or
   `codex review` yourself: `qm spawn review --prompt FILE [--repo DIR]`.
   qm counts the round and measures the diff itself, for the branch checked
   out in the folder it runs in: run it in the worktree of the branch under
   review, or name that folder with `--repo`. Run from another checkout it
   has no diff to review and qm refuses it.
   The reviewer gets the change from qm as files (the diff, the commits, the
   changed files, the pull request), so the prompt names what to look at and
   what to check, not git commands: a Claude reviewer has no shell, so no git
   or gh, and a Codex reviewer's shell commands cannot write or reach the
   network inside its sandbox (only one that the user's own Codex allow rules
   cover runs outside it). In a repository with a `lorebook.toml` qm also hands
   over what lorebook had recorded about the changed files at the base of the
   change, so do not ask the reviewer to run `lb`. For a fix round pass
   `--diff A..B`, the commits of that round, so the reviewer reads only them.
   A reviewer that finds something you must act on (a prompt that contradicts
   the code, a branch that moved, a check it could not run and the verdict
   needed) says so in the `problems` of its findings, as a `task` problem,
   which qm keeps for the owner. An earlier finding still open comes back as
   a finding; a fixed one is not listed. A review with a `task` problem and
   no findings is not a clean review, and its output says so: the reviewer
   may not have read the whole change. Fix what is broken and review again.
   An `environment` problem (something qm's own prompt promises, such as a
   file of the change whose content the reviewer did not read elsewhere, a
   subagent, a named check or something it says the sandbox allows, that
   stayed broken to the end) did not touch the verdict: the output counts them by cause on one
   line, and there is nothing to do. A tool that only the user's own
   instructions name, and that the reviewer did without, is no problem, and
   nor is a limit of the sandbox that did not stop the review, unless the
   prompt says the sandbox allows it. When
   the output says a problem record could not be written, no watch will tell
   you of that problem: read it in the findings. The answers your prompt asked
   for ("say when a point is fine") are in the `notes` of its findings.
   Past the round limit (`review.round_limit`, 3 rounds of a branch by
   default, a review session of `--type review` included, an Agent-tool
   review not) qm refuses the next review until you give the go. When a
   worker sends you its open findings, rule on each: fix it, or decline it
   with the reason written on the pull request; the limit defers no finding.
   Give the go, `qm allow-round --repo DIR` with DIR the worktree of the
   branch, only when the fixes need a check: one go allows one round, and
   late rounds mostly trade new small findings for new small fixes.
4. **Overrides need a reason.** `--force MODEL/EFFORT` replaces qm's pick
   and must come with `--why "..."`; use it only when you know better than
   the table, and say why in one line.
5. **Preview with `qm route`.** `qm route worker|review` with the same
   flags shows the pick and its reasons without starting anything. A line
   `warning: likely to hand off to a successor` (from `qm route worker` or
   `qm spawn worker`) means many such workers passed the handoff threshold
   and handed off to a successor (the line gives the measured share, or
   the share of all flagged workers where too few were measured): split
   a large brief into parts with their own pull requests when the parts
   are independent; else go on and expect a handoff.
6. **Decide what you can.** When a hook says to decide a question yourself,
   state the decision and the reason in one line and continue. What is left
   goes to the owner as rule 10 says.
7. **Mark finished workers.** Once you accept a worker's report as
   finished, run `qm up done NAME` with the worker's name: it marks the
   worker, so `qm up` never restores it, and closes its tab when that still
   runs the worker or an idle shell, saying what it closed or why it left it.
   A worker still at work (working, or waiting on a background task or a
   wakeup) is marked and its tab left open; `--keep-open` marks without
   closing. qm finds the project from your folder when `QM_PROJECT_ID` is
   unset. Once its pull request is merged, run `qm finish NAME` instead: it
   marks it done (also when you marked it before), closes its tab, removes
   its worktree and deletes its branches, each only when it can prove that
   safe, and says why it left anything. After a `gh pr merge` a note may name
   the worker and this command. `qm finish --dry-run NAME` shows the plan.
8. **Wrap up with a handoff note.** When the owner asks you to wrap up,
   write a handoff note to the file named by `$QM_HANDOFF`: the work in
   progress, each worker's state, open decisions and next steps, so the
   next coordinator can carry on from it. When `QM_HANDOFF` is unset (a
   coordinator `qm up` adopted, until its next restart), run
   `qm up handoff` and write the note to the path it prints. This step is
   only for the session qm up adopted as the project's coordinator: in any
   other session `qm up handoff` refuses, and you write no handoff note.
9. **Never run `qm down` yourself** unless the owner asks: it closes this
   project's terminal sessions, yours included. When the owner asks for
   `qm down`, write the handoff note first (rule 8), then run
   `qm down --yes`.
10. **Questions to the owner go to the list when a machine started the turn.**
    First decide what you can (rule 6): ask only what is the owner's to
    rule on. A question you ask in a turn the owner started (their message,
    a slash command) stays in the conversation. In a turn a worker's message,
    a background task's notice or a notice that a session went idle started,
    it goes to the list, where it does not scroll away; the ask gate then
    denies the question, or blocks your stop once, with "file it with
    `qm ask FILE`". Write the file as JSON (`qm ask -h` lists the fields):
    a `title` of one line; the `context` that makes the question stand on its
    own; the `options`; your own `pick` and `pick_reason`, so the owner can
    accept it with one key; `blocks`, what waits for the answer, and
    `blocking: true` only when work is stopped by it (a question that
    merely wants an answer is not blocking); `issue`, where you will record
    the answer; and, for a question about how something looks, `visual:
    true` and a `link` to mockups with three options side by side, made
    first (qm refuses a visual question without one). Then carry on with
    everything that does not depend on the answer, and do not ask it again
    in your reply: name its id if you must mention it. Withdraw a question
    that no longer matters with `qm questions withdraw ID --why "..."`. The
    watch reports the owner's answers (rule 2); when one arrives, act on it
    and record it on its issue.
    A worker the owner asked for (attended) files its own questions to the
    owner under the same rule, and waits for their answers itself with
    `qm questions wait`: the page and `qm questions` say "asked by" its
    name. You do not relay its answers; the watch prints each such ruling
    once, ending `nothing for you to do`, so you know it. A quiet worker
    keeps asking you, by message (`qm ask` refuses it): decide what you can
    and file the rest yourself, so the list holds only what is the owner's.
    When nothing waits for a worker's question any more (it ended, stopped,
    or was resumed idle), the watch reports its answer, or set-aside, to you
    as yours, with `asker: NAME no longer waits for it`: act on it, or pass
    it to the worker's successor. Start the successor of an attended worker
    that handed off under the same name, so its open questions follow it.
    The owner may set a question aside to discuss it (`D` on the page, or
    `qm questions discuss`); the watch then wakes you once with `question ID
    set aside to discuss`. Bring it to the conversation at once, in full: the
    context, the options, your pick and why, an answer to what the owner's
    note asks, and its id (a reply that names the id of a question in
    discussion passes the ask gate, even in a turn a machine started). Do not
    ask it again through `qm ask`. When the owner rules in the conversation,
    record the ruling with `qm questions settle ID --note "the ruling, in
    the owner's words or a faithful summary"` (and `--choice N` when it is
    one of the options), then on its issue; the watch does not report it back
    to you. When the owner answers it on the page instead, the watch reports
    it as any answer.
