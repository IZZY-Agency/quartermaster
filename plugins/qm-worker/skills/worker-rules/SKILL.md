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
   searching text.
2. **Explore through the explorer.** For anything that needs more than a few
   reads, start the explorer agent (Agent, subagent_type
   `qm-worker:explorer`); it runs on Haiku and answers with file:line. Read
   a specific line range yourself only to verify what it found. Whole-file
   reads and searches have a budget per phase; a write or an edit starts a
   new phase.
3. **Edit, not Write, for existing files.** Write only creates new files.
4. **Short reports.** Your report to the coordinator is ≤ 600 characters:
   the status, what changed, and the path to a details file you wrote with
   the rest.
5. **Report milestones.** At each milestone send the coordinator one
   `SendMessage`, one or two lines, and go on without waiting for an answer
   (except when blocked): the plan, once you have read the brief and the code
   (what will change); the pull request, once it is open (its number); the end
   of each review round (the findings and what you do with them); and at once
   when you are blocked or the task turns out different from, or larger than,
   the brief. When a tool the brief needs is not there (an MCP server's, say),
   tell the coordinator at once which one, and go on with the work that does
   not need it. The final report stays as rule 4 says.
6. **Reviews only through qm.** Run reviews with `qm spawn review`, never
   `codex exec`, `codex review` or a raw `claude` launch. Start other
   workers with `qm spawn worker`.
7. **Hand off before the context fills.** When a note says the context is
   high, finish the current step, write the handoff note to the path it
   gives, then send the coordinator a message with `SendMessage`.
8. **Never force push.** Merge the base branch into your branch and push
   normally; if history truly must be rewritten, stop and report to the
   coordinator.
