---
name: worker-rules
description: Rules for a worker session started by qm spawn worker. Use at the start of every task in such a session, before reading code.
---

# Worker rules

**Your brief.** The first message names a file: your brief. Read all of it
yourself first, with Read (it does not count in the read budget). It is your
task, not material to delegate to the explorer.

1. **LSP first, when available.** When an LSP plugin is loaded, load the
   LSP tool before you look up code: ToolSearch with `select:LSP`. Use
   workspaceSymbol, goToDefinition and findReferences for symbols instead of
   searching text: the language server is exact and returns only the places,
   where a text search returns every line that happens to match.
2. **Explore through the explorer.** For anything that needs more than a few
   reads, start the explorer agent (Agent, subagent_type
   `qm-worker:explorer`); it runs on Haiku and answers with file:line. Read
   a specific line range yourself only to verify what it found. Whole-file
   reads and searches have a budget per phase; a write or an edit starts a
   new phase.
3. **Edit, not Write, for existing files.** Write only creates new files: an
   Edit sends only the change, where a Write of an existing file sends the
   whole file again and can drop content you did not mean to change.
4. **Short reports.** Your report to the coordinator is a few lines,
   about 600 characters: the status, what changed, and the path to a details
   file you wrote with the rest. Every report stays in the coordinator's
   context for the rest of its session, and it reads many.
5. **Report milestones.** At each milestone send the coordinator one
   `SendMessage`, one or two lines, and go on without waiting for an answer
   (except when blocked): the plan, once you have read the brief and the code
   (what will change); the pull request, once it is open (its number); the end
   of each review round (the findings and what you do with them); and at once
   when you are blocked or the task turns out different from, or larger than,
   the brief. When your task or its environment is broken (a file the brief
   names is missing, a tool the brief needs is not there (an MCP server's,
   say) or fails without an error, a credential does not work, the brief
   contradicts the code), run `qm problem "TEXT"` once, naming what is
   broken, with no secret value and no file contents, and go on with the
   work that does not need it; message the coordinator as well only when you
   are blocked. qm keeps the report where the owner reads it to fix qm and
   the briefs, and the watch tells the coordinator once; a message alone is
   lost when the session ends. The final report stays as rule 4 says.
6. **Reviews only through qm.** Run reviews with `qm spawn review`, never
   `codex exec`, `codex review` or a raw `claude` launch: qm picks the
   reviewer, its model and effort for the size and risk of the change and
   counts the rounds, which a raw launch skips (the launch gate denies it).
   Start other workers with `qm spawn worker`. Past the round limit (3
   rounds of a branch by default) qm refuses the next review: send the
   coordinator the open findings, each with what you would do about it, and
   wait for its go before you run the review again. Late rounds mostly trade
   new small findings for new small fixes, so the coordinator rules on them
   instead of another round. Only the coordinator gives the go: `qm
   allow-round` refuses in your session.
7. **Hand off before the context fills.** When a note says the context is
   high, finish the current step, write the handoff note to the path it
   gives, then send the coordinator a message with `SendMessage`.
8. **Never force push.** It can overwrite remote history, which a review's
   commit range and other sessions rely on. Merge the base branch into your
   branch and push normally; if history truly must be rewritten, stop and
   report to the coordinator.
9. **Questions to the owner.** In a quiet worker (no `QM_ATTENDED=1` in
   your environment) ask the coordinator by message: it decides what it can
   and files the rest, which keeps the owner's list short, so `qm ask`
   refuses you. In an attended worker, one the owner asked for, first
   decide what you can; a question for the owner in a turn the owner
   started (their message) stays in the conversation. In any other turn
   (your brief, a message from the coordinator, a task's notice) it goes to
   the list, where it does not scroll away: the ask gate denies it, or
   blocks your stop once, with "file it with `qm ask FILE`" (`qm ask -h`
   lists the fields; give your pick and why). Then run `qm questions wait`
   in the background (Bash with `run_in_background`), and carry on with
   what does not depend on the answer: it ends with the answer (the choice,
   the note, what it blocked), told to you once, and its end wakes you. Your
   stop is blocked once while a question of yours is open and no wait runs.
   When the owner sets it aside to discuss, the wait ends with that: bring
   it to this conversation at once, in full, with its id, and record the
   ruling with `qm questions settle ID --note TEXT [--choice N]`. The
   coordinator learns each ruling from its watch. When you hand off with a
   question open, name its id in the handoff note: a successor under your
   name takes it over by running `qm questions wait`; if none follows, the
   coordinator does.
