# Changelog

## 0.8.2

Fixes only: the ask gate when its judge fails, a damaged session file, and
texts that disagreed with the code. No routing change.

- **A question no longer scrolls away when the judge fails.** When the ask
  gate's judgment ended in an error, or the judge did not answer in time, a
  question asked in a turn a machine started passed and stayed in the
  conversation. It now goes to the question list, as when the judge is off;
  the error is still logged. The judgment gets what is left of the hook's
  time less a reserve, so the list rule can still answer.
- **One damaged session file no longer stops every project.** After a full
  disk, the file Claude Code keeps for a running session can be left with
  bytes after its content. qm then said "the running Claude sessions are not
  all known" in every project until that session exited: `qm up` and
  `qm down` started and closed nothing, and `qm finish` left scratchpads. qm
  now reads such a file by its first whole object, when that object names
  the file's own process, a session, and the start time of the process that
  runs; without that proof the file stays unread, as before.
- README: the `qm questions` row lists every subcommand, the `question-list`
  row names a failed judgment, and the comparison section says when an
  earlier session has a task type.
- Tests: a flaky test of the reviewer hook is fixed (the tests now wait for
  what a hook leaves running); no change to the product.

## 0.8.1

Two additions: a prune in `qm clean`, and a setting that stops `qm up` and
`qm down` from asking. No routing change.

- **`qm clean --yes` prunes the worktree entries whose folder is gone.** It
  runs `git worktree prune` itself, after the workers are finished, in each
  repository it looked at; `qm clean` without `--yes` names what would be
  pruned. An entry counts as pruned only when git no longer lists it, and a
  prune that fails makes the exit status 1. A repository's entries stay, with
  the reason, when a prune could lose something: git would also forget an
  entry whose folder is there; the gone folder was on a path where removable
  disks are mounted; the entry is on no branch and no branch, remote branch
  or tag contains its commit; the folder git keeps for it holds submodule
  repositories, a stopped rebase, merge or cherry-pick, refs of its own or
  staged changes; or that folder could not be read. `qm disk` says the same
  for each repository. `qm finish` does not prune. The README lists the known
  limits: the gone worktree's own HEAD log and config go with its entry, and
  a disk disconnected between the last look and the prune is pruned with the
  rest.
- **`qm up` and `qm down` without the question: `up.confirm`.** With
  `"up": {"confirm": false}` in the config, `qm up` starts the sessions and
  `qm down` closes them without asking "Proceed?" or "Close them?" when you
  run them in the foreground at a terminal. The plan is printed as before,
  and a line says the question was not asked. A background job is still
  asked, and `qm up --adopt` still asks: it takes over sessions qm did not
  start. Where there is no terminal to ask in, nothing changes: qm refuses
  and names `--yes`, so a session of an agent cannot close a project with a
  plain `qm down`. The default is `true`, which asks as before.

## 0.8.0

Disk management: qm removes what its own workers leave behind and shows what
else is left. No routing change.

- **A worktree per worker: `qm spawn worker --worktree NAME`.** qm makes the
  worker's git worktree in `.claude/worktrees/NAME` of the main checkout, on a
  new branch from origin's default branch, which it fetches first (`--branch`
  and `--base` choose others), starts the worker there and records both.
  `qm up` restores the worker there, and `qm finish` removes the worktree and
  its branch once the pull request is merged and the worktree is clean. A
  fresh worktree has no ignored files: those a `.worktreeinclude` file at the
  repository's root names are copied in, copy-on-write where the disk can. A
  folder or a branch of that name that is there already is refused; qm reuses
  and overwrites nothing. It does not go with `--type review`.
- **A finished worker's scratchpad is emptied.** `qm up done` and `qm finish`
  empty the scratchpad folders of the sessions they mark done, once the
  worker's tab is closed or gone and the worker no longer runs. The folders
  themselves stay, and no link is followed. A scratchpad is kept whole when
  it holds a git repository or worktree, when another session has the same
  folder recorded, or when a folder in it cannot be read; the line says
  which. Only a folder a worker's hooks recorded is emptied, so this starts
  with the workers spawned after the upgrade. `worker.scratch_cleanup: false`
  turns it off.
- **What is left on disk: `qm disk`.** A report of what a project's sessions
  left, `qm disk --all` for every recorded project: the extra worktrees, each
  with the reason it can or cannot be removed and the command that removes
  it; the scratchpads, recorded or not; the review folders; the handoff
  notes. Sizes are those `du` reports. It removes and writes nothing. Two
  limits: a clean filter of the repository (git LFS, say) can run during its
  `git status`, and a bare repository in an ignored folder is not seen.
- **Removing it: `qm clean`.** `qm clean` shows what would go and removes
  nothing; `qm clean --yes` removes it; `--all` does either in every recorded
  project. For each worker that is marked done, does not run and still has
  its worktree, it runs `qm finish`, on the same proof and with the same
  lines. It also removes the folders of reviews that ended more than
  `clean.reviews_days` days ago (30; `0` keeps all). Nothing without a record
  of qm is removed, nobody is marked done, and worktree entries whose folder
  is gone are named with `git worktree prune`, which stays yours to run. It
  may free little at first: it earns its keep as workers are started with
  `--worktree` and finished through qm.
- **`qm finish` leaves two more worktrees alone.** One that git has locked
  (`git worktree lock`), and one with a tracked file marked assume-unchanged
  or skip-worktree: `git status` does not show their changes.
- **A `project_mcp` key is read for the main checkout only.** A key that
  names a linked worktree's folder is no longer read, since the main
  checkout's key serves all its worktrees; `qm mcp list` marks such a key.

## 0.7.5

Fixes for a terminal that hangs, agterm or tmux. No routing change.

- **agterm that does not answer no longer blocks qm.** Every call of
  `agtermctl` has a bound of 30 seconds, so `qm spawn worker`, `qm up` and
  `qm down` end instead of waiting for ever. The bound is for an agterm that
  hangs, not a limit on speed. A call that was not answered is said to be
  so, and a change it was to make counts as not known, never as not made.
- **`qm up` does not open a second tab for a session it could not check.**
  When agterm's listing fails, times out or misses a closed window, a
  session with a recorded tab is held, not started in a new tab, and the
  line says how to go on: run `qm up` again once agterm lists every window
  (a closed one: File > Open Window), or `qm up --here` for the coordinator.
- **tmux that does not answer stops the command.** Every `tmux` call has
  the same bound. When a tmux server hangs, `qm spawn worker`, `qm up`,
  `qm down` and `qm finish` say after 30 seconds who did not answer and stop
  right there, as Ctrl-C would: nothing after that call is done. A window
  qm was opening or closing in that call may or may not have opened or
  closed, so look at what tmux shows (`tmux list-windows -a`) before you run
  qm again.
- **A new tmux session only when there is none.** `qm spawn worker` and
  `qm up` took any failure of `tmux has-session` as "no such session" and
  made a new one. Now only tmux's own answer that the session does not
  exist does; any other failure is reported and nothing is started.

## 0.7.4

Four additions for agterm and one fix. Nothing changes under tmux, and no
routing changes.

- **Every project in the sidebar: `qm panel`.** With agterm 0.48 or later,
  `qm panel` docks a page at the bottom of the sidebar of every open window:
  how many questions wait for you and how many block work, and for each
  project whose coordinator runs, its unfinished workers with a mark for the
  state, the model, the effort and the share of the compact window in use. A
  click selects that session, or the Questions row. Each model and each effort
  has a colour of its own, taken from the terminal's theme. qm refreshes the
  page in the background after its own commands and at the checks of
  `qm watch`, so no command waits for it; the time on the first line says how
  old the page is. `qm panel --off` closes it. qm reloads and closes only its
  own page: one of yours docked there is left alone.
- **One project in the sidebar: `qm focus`.** With agterm 0.49 or later, qm
  keeps a sidebar list named `qm: <project>` with the coordinator's tab and the
  tabs of the workers not marked done. `qm focus` shows it in place of the
  workspace tree and `qm focus --off` returns to the tree; nothing changes on
  screen until you run it, and no tab is moved. A list under that name is
  qm's. `up.projection: false` turns it off.
- **A worker's row shows its tier and its context.** Under its name in
  agterm's sidebar: `opus/high · 62%`, dim, orange from 15 points below the
  handoff percent and red from it on. It is written by a process of its own,
  so the worker's hook never waits for agterm. A line you or another tool set
  is left alone. `worker.info_line: false` turns it off.
- **A coordinator's row shows when it waits for you.** A coordinator has
  `qm watch` running in the background, and agterm counted that as work: its
  row stayed active after every turn. `qm up` now starts and resumes a
  coordinator under agterm with `AGTERM_CLAUDE_IGNORE_SHELLS=1`. It applies
  from the coordinator's next start. `up.ignore_shells: false` turns it off.
- **A worker's compact window is the one qm set.** Claude Code gives
  `CLAUDE_CODE_AUTO_COMPACT_WINDOW` precedence over the window a worker is
  started with, and `CLAUDE_AUTOCOMPACT_PCT_OVERRIDE` moves the point of
  compaction inside it: with either set in your environment, a worker could
  be compacted before its handoff note was due. A worker's launch line now
  unsets both; set a worker's window with `worker_window` in qm's
  configuration.

## 0.7.3

- **Reviewers get the project's memory.** When the repository keeps its
  memory in lorebook (`lorebook.toml` at its top, `lb` installed),
  `qm spawn review` hands the reviewer what was recorded about the changed
  files, as `memory.md` with the other files of the change. A change that
  contradicts a recorded decision without replacing it is a finding. The
  memory is that of the review's base commit, taken from a snapshot in the
  review's own folder: qm runs no program in the checkout under review, and a
  decision the change itself adds cannot justify the change. With no memory,
  no `lb`, an error or more than ten seconds, the review runs as before.
  `review.memory: false` switches it off; a review's record has
  `memory_bytes`.
- **A reviewer's problem is a `task` or an `environment` problem.** A `task`
  problem is what the coordinator must act on: a prompt that contradicts the
  code, a branch that moved, a check the verdict needed and could not be run.
  An `environment` problem is something qm's prompt promises the reviewer
  that stayed broken and that the verdict did not need; it has a cause from a
  short list. `qm watch` wakes the coordinator for `task` problems only,
  `qm spawn review` counts `environment` problems by cause on one line, and
  `qm report` gives them one row per cause. Older records are counted as
  "kind not recorded".
- **Reviewers stop reporting their own surroundings.** Each reviewer is told
  what is not a problem at all: a tool or file that only the user's own
  instructions name, a command that failed and then worked, a sandbox limit
  that did not stop the review. Codex reviewers no longer run commands in a
  login shell, start subagents without saved history, and are told not to
  wait for an approval nobody gives.
- **`notes` in a review's findings.** Answers the prompt asked for, and areas
  found clean, have their own field. It is printed with the result and is
  never a problem.
- **A problem record that could not be written is named.** `qm spawn review`
  (`--wait` and `--status`) says how many and why; the review stays done and
  its findings stay saved.

## 0.7.2

- **`qm report` no longer lists workers as coordinator sessions.** Every
  session that wrote a record was listed there, and workers write guard and
  problem records, so nearly the whole list was workers and their cost was
  counted twice. A coordinator is now a session `qm up` names as one, or one
  a worker's record names as its spawner; a session with a worker record is
  never listed. A line counts the workers with no recorded spawner.
- **A review counts for the worker whose session ran it.** Until now a review
  was tied to a worker only by the branch logged when the worker was spawned,
  so a worker spawned on the main checkout got none. The branch still places
  a review nobody's session claims; a review neither places is not linked,
  and a line under `WORKERS` says how many are linked and how many are not.
- **qm records who did what, from this version on.** A worker's record names
  the session that spawned it. A review's record names the session that
  called it, when it began, the pull request under review, and whether its
  range ends off the checkout's branch. An `up` record names the session's
  role. Records of older versions hold none of this, and the report counts
  them as not recorded: nothing is guessed.
- **`qm report --baseline` keeps a worker that logged a record**, and with
  `--project` its P1+P2 medians take only the workers of those projects.
- **README: the measured section's sentence on coordinator sessions quoted a
  wrong figure** (it counted workers). It now quotes none.

## 0.7.1

- **`qm up` and `qm down` answer in seconds in a project with hundreds of
  finished workers.** They took about half a minute before they printed
  anything: the plan searched every Claude Code project folder for each
  worker's transcript, and asked git for the branch and the trust of the
  same few folders once per worker. Each is now asked once.
- **The plan of `qm up` no longer lists finished workers.** One line counts
  them ("787 finished workers not shown"), and `qm up --all` lists them.
  `qm up` also stops writing a record to the decision log for each finished
  worker at every run.
- **Workers and reviewers follow Claude Code's current model.** qm passes
  the model by its name (`opus`, `sonnet`, `fable`, `haiku`), which Claude
  Code resolves to its current version, so a new model reaches workers and
  Claude reviewers when you update Claude Code. Until now qm passed fixed
  ids and stayed on Opus 5.5 and Sonnet 5.5. A worker started before this
  release is resumed on the current version too.
- **`models` pins a model to one version.** To hold a name on one version,
  for a measurement say, set `"models": {"opus": "claude-opus-5-5"}` in the
  config. The decision says so, `qm up` restores the worker on the same
  model, and `qm status` lists what each name gets. A `models` that is
  wrong starts no worker and no review, and says why.
- **Changed: an explicit `--fallback-model` with a model id.** Only the
  model's name there is read as the coordinator's own model. An id of the
  same model leaves the coordinator's `--model` in place, with a note:
  when it is the version the name stands for, claude refuses to start.

## 0.7.0

- **A worker you asked for puts its questions on the question list.** An
  attended worker (started with `--attended`, or with `worker.quiet` false)
  asks you on the same list as the coordinator, under the same rule and
  gate: a question in a turn you started in its tab stays in its
  conversation, one in any other turn goes to the list. The page,
  `qm questions` and the coordinator's restart summary say which worker
  asked ("asked by"). The answer goes back to that worker: it waits with
  `qm questions wait` in the background and the answer wakes it. The
  coordinator's watch prints each ruling once, with nothing to do, or takes
  the question over when the worker no longer runs. A quiet worker still
  asks the coordinator by message, and `qm ask` refuses it. `qm answer` and
  `qm questions discuss` are refused in every session qm started: they are
  yours.
- **A worker you ask for is attended, and qm says which kind it started.**
  The coordinator's skill tells attended from quiet by who asked: a worker
  you asked for, will talk to or whose questions you answer is attended and
  shows its status in agterm like any session of yours; one the coordinator
  starts to carry out its own plan stays quiet. `qm spawn worker`, its
  `--dry-run` and `qm route worker` print the kind in a line after the
  decision (`attended: ...` or `quiet: ...`) with the flag for the other
  kind, and the table of `qm status` and `qm watch` marks an attended worker
  (`"attended"` in `qm status --json`). A running worker keeps its kind
  until it is started again.
- **A limit on review rounds.** A branch's reviews stop after
  `review.round_limit` rounds (3 by default, `0` for no limit). A round past
  the limit is refused before a reviewer starts: the worker sends the
  coordinator the open findings, the coordinator rules on each, and gives
  the go for one more round with `qm allow-round [--repo DIR]` when the
  fixes need a check. One go lets one round run. `qm route review` only
  warns, and reviews run as Claude Code Agent calls are outside the limit.
- **`qm problem`: a record of what is broken.** A worker that finds its task
  or environment broken (a missing file, a tool that fails without an error,
  a brief that contradicts the code) runs `qm problem "TEXT"` and goes on
  with the work that does not need it; a reviewer reports the same in a
  `problems` field of its findings. `qm watch` tells the coordinator each
  new problem once, `qm report` groups them in a `PROBLEMS` section, and a
  review with problems and no findings is not shown as a clean review.
- **Guard counts in `qm report`.** The decision log keeps one record for
  every denial and every note of the guards that soften (`read-budget`,
  `raw-launch-gate`), with the rule and nothing of the session's text. A new
  `GUARD COUNTS` section counts them per rule: denials, notes, softenings
  and sessions.
- **The worker table picks opus/high for research and for big risky work.**
  `research` was sonnet/medium, or opus/medium with the design left open;
  risky work of size L or with an open design was opus/xhigh. The downshift
  ladder starts at opus/high, so research still steps down to opus/medium
  when usage is above 90%.
- **A warning when a worker is likely to hand off.** `qm spawn worker` and
  `qm route worker` say so in one line for a size L feature, ui or migration
  and for the rows `m` and `risk-big`, with the measured share of such
  workers that handed off to a successor. Nothing else changes: split the
  brief, or go on and expect the handoff. The decision log records the
  signal (`handoff_warning`); `worker.handoff_warning: false` turns the
  line off.
- **Briefs and worker rules say why.** The coordinator's skill says what a
  brief holds: the goal, why it matters, what done looks like and how it is
  checked, and what is out of scope, with steps only where the order
  matters. Each worker rule gives its reason, and a short report has a
  target size in place of a hard cap.

## 0.6.4

- **Your own answer on the Questions page.** A question with options ends
  with one more option, "My own answer" (key `0`). It opens the text field
  and is sent as your answer alone, never together with the coordinator's
  pick; the watch tells the coordinator that you chose none of the options.
  When a note goes with an option, the button says so ("Answer, with the
  note").
- **Set a question aside to discuss it.** `D` on the page ("Discuss
  instead"), or `qm questions discuss ID [--note TEXT]`, moves a question
  under "In discussion" and goes on to the next one; a note you typed goes
  with it. The question stays open and can be answered at any time. The
  watch wakes the coordinator once, which brings the question to the
  conversation and records the ruling you give there with
  `qm questions settle ID --note TEXT [--choice N]`. The page, `qm status`,
  `qm watch` and the watch gate count such questions apart ("2 open, 1 in
  discussion"), and the summary a restarted coordinator reads names them.
- **Fixed: an answer shown as not taken.** `qm questions collect` no longer
  counts the coordinator pane's mailbox as read when it may have left the
  page's messages unread: with 32 or more messages of other mail ahead of
  them, or more mail than one collect reads. It says so, and the page keeps
  showing what it sent as sent.

## 0.6.3

- **Under agterm, qm works in the workspace you are in.** `qm up` no longer
  moves the tab into a workspace named after the project, and no command
  creates a workspace. The coordinator stays in its tab (`--here`, or
  `up.coordinator_tab: "here"`) or opens right after the tab `qm up` runs
  in; a worker or a restored session opens right after the tab of the
  session that starts it. A project has no workspace of its own under
  agterm: if you want one per project, make it and run `qm up` there. An
  explicit `qm spawn worker --workspace ID` still decides. tmux is
  unchanged: the project is a tmux session.
- **A tab is found by its id, wherever it is.** `qm up`, `qm down`,
  `qm finish` and `qm up done` look for a recorded tab in every workspace of
  every agterm window, so a tab you dragged to another workspace is still
  reused or closed. A tab not found while a window could not be read (a
  closed window, say) is not known, never gone: it is left alone, it stays
  recorded, and the line names the window to reopen. A split tab, a hidden
  split included, is never reused, and a tab with companion sessions is
  never closed. `qm finish` and `qm up done` leave a tab alone when the
  project no longer holds it for that worker.
- **Adoption moves nothing.** `qm up --adopt` records every adopted tab
  where it is. Projects that share a workspace can each be adopted, and two
  workspaces of one name are no obstacle.
- **The worker name prefix follows the folder.** Under agterm
  `worker.name_prefix: auto` is the project's saved name, which is its
  folder's name. A project adopted earlier into a workspace of another name
  carried that workspace's name: its next `qm up` renames it once to the
  folder's name and says so, and a worker named before is still found by
  either name. A worker whose project's state cannot be read is not spawned
  under another prefix: the spawn says why.
- **README.** "After two weeks of use" gives the measured result of 17 days
  with quartermaster against the baseline: the figures show no saving, and
  none is claimed.

## 0.6.2

- **Questions between teammates, a trial.** A new plugin, `qm-teammate`, is
  for a teammate who does not run qm: it needs only `gh`, no qm and no
  hooks. Its skill `questions` asks another person's Claude Code session
  through an issue in a private questions repository, finds the questions
  addressed to you, answers them and closes them. `/qm-teammate:setup` sets
  a project up: for the first person it walks through the questions
  repository, its files and labels and the teammates, and writes the
  `## Teammate questions` section of the project's `CLAUDE.md`, each change
  after your go; for everyone else it checks their side and changes nothing.
  The plugin carries the files for the questions repository.
- **`qm watch` says why it ended.** A watch that ends writes one line on
  stderr with the reason, and it ends, named, on SIGHUP, SIGUSR1 and SIGUSR2
  too. A watch that ended with exit code 144 and no output had been ended by
  a SIGTERM: 144 is Claude Code's code for a background shell killed that
  way.
- **A coordinator does not end qm or Claude sessions by a pattern.** The new
  coordinator rule `qm-kill` denies a project's coordinator a kill by pattern
  or by name of qm's processes or of Claude sessions (`pkill -f "qm watch"`,
  `killall claude`): such a kill ended the watches of other projects. Other
  pattern kills, and sessions that are not a coordinator, are untouched. The
  rule has an off switch in the config, like the others.
- **Overrides are counted.** The decision record keeps the table's own pick
  when `--force` or the coordinator's hint replaced it, and `qm report` has
  an OVERRIDES section: for each row, how many picks were overridden, to a
  stronger or a weaker tier, and the most frequent target. A forced pick is
  still judged for the record, through the same privacy gate, and never
  changes or fails the spawn. The report prints "no data" where a side has
  none, not 0.
- **No error text in a decision record.** A decision's reasons are fixed
  phrases: when the privacy helper, gitleaks or Jev fails, the reason says
  which one, and the error's own text, which can quote the brief, goes only
  to the terminal of the command. `qm up` rewrites the reasons of an earlier
  version the same way when it copies a record. `SECURITY.md` lists what the
  decision log holds.
- **A time limit on every judgment.** A worker's or a review's judgment ends
  after one minute, forced or not; the pick is then the one qm makes with
  Jev off, and its reason says so. The privacy helper and gitleaks are ended
  with their children.
- **A restored worker counts once in `qm report`.** A worker that `qm up`
  restored, replaced or resumed is one worker in every table: its cost,
  compactions and pull requests are added up across its sessions, and its
  reviews stay with it.

## 0.6.1

- **MCP servers chosen per worker.** A worker started without any MCP
  server unless the config named one file for the whole repository
  (`project_mcp`). Now the config has a catalogue, `mcp`, of named servers,
  and `qm spawn worker --mcp NAME[,NAME]` gives a worker the ones its task
  needs; the default is still none. `qm mcp add NAME` writes an entry from an
  address (`--url`), a file (`--file`) or a server of your Claude Code config
  (`--from-claude`, which keeps its login), with the texts that show a brief
  needs it (`--match`); `qm mcp list` and `qm mcp remove NAME` do the rest.
  A spawn whose brief matches a server that was not named is refused and
  says so, with the two ways on: `--mcp NAME`, or `--without-mcp NAME`. The
  spawn's decision line names the worker's servers, the choice is kept in
  the decision record, and `qm up` restores a worker with its servers only
  while each is still the entry it was given. A server's tool definitions
  load on demand, so a server adds little to a worker's start.
- **Account connectors too.** A server of the claude.ai account (a mailbox,
  a drive) cannot be given through a file. `qm mcp add NAME --connector
  ADDRESS` adds one by its exact address; a worker given one starts with an
  allowlist that names exactly its servers. qm refuses that spawn when
  anything it can read could widen the allowlist or put another server under
  the same name or address (another settings file's allowlist, a managed
  policy, a definition in the project), and when it cannot tell. Every worker
  with a server is checked again by `qm mcp-launch` just before Claude Code
  starts. The README says what remains outside qm's reach.
- **Workers are quiet in agterm.** The row of a worker `qm spawn worker`
  starts no longer shows a status glyph, a red count or a banner: you do not
  tend it, the coordinator does. The tint `qm watch` gives a worker's row
  stays, and so do the coordinator's own row and the Questions row. A worker
  you asked for and will work in yourself is started `--attended` and
  behaves like any session you tend; the coordinator decides at spawn, the
  choice is kept, and `qm up` restores it. `worker.quiet` (`true`) is the
  default for workers without a flag, and `--quiet` forces it.
- **One lock for the config.** `qm init`, `qm init --undo` and `qm mcp` write
  the config under one lock, so none overwrites another's change.

## 0.6.0

- **The coordinator's questions to you live in a list.** A question that ended
  a coordinator's reply scrolled away under its workers' messages. The
  coordinator now files it with `qm ask FILE`: a title, the context, the
  options, its own pick and the reason, and what waits for the answer.
  `qm questions` lists the open ones, blocking first, then oldest;
  `qm questions ID` shows one in full; `qm answer ID --choice N --note TEXT`
  answers it from a terminal; `qm questions withdraw ID --why TEXT` withdraws
  one that no longer matters. The ask gate's three judgments run when a
  question is filed, so one the coordinator can decide itself is refused, and
  a question about how something looks is refused until it links to mockups.
  Every filing, refusal, answer and withdrawal is in the decision log, and
  open questions are listed in the summary a new coordinator gets from
  `qm up`.
- **The Questions page in agterm.** While a project has an open question, a
  `Questions` row sits under the coordinator's row with the open count, and is
  marked as needing attention only while a blocking question is open. Its page
  lists the questions and takes a choice and a note from the keyboard; it
  follows the terminal's theme. `qm questions --panel` opens the same page as
  a floating panel, for a key of your own (the README has the `keymap.conf`
  line). `qm questions collect` takes the page's answers into the list;
  `qm init` offers a `hooks.conf` line that runs it when an answer is sent,
  and `qm questions rows` brings the rows up to date after agterm relaunches.
  Question text reaches the page as data only. Without agterm nothing
  changes: the terminal commands are the whole interface.
- **`qm watch` waits for answers.** A watch without names also reads the
  project's questions. An answer is an event: it is printed once, with the
  question's title, the chosen option's text, the note and what it blocked,
  and it ends the watch, which wakes the coordinator. Open questions keep the
  watch running when no worker is left; a check-in counts them and names the
  blocking ones; `qm status` has a `Questions:` line. The watch also collects
  the page's answers. The `watch-gate` rule refuses the stop once when
  questions are open and no watch of the whole project runs.
- **A question asked while you are away goes to the list.** A new coordinator
  rule, `question-list`, needs no TypeSafe key. A question the coordinator
  asks in a turn that a worker's message or a background task's notice started
  is denied once, or its stop blocked once, with "file it with `qm ask FILE`".
  A question in a turn you started stays in the conversation, and a turn whose
  origin the transcript does not tell is treated as yours. The rule has its
  own `on`, `note` and `off`.
- **A waiting worker is not silent.** A worker that ended its turn with a
  background task of its own running, or a wakeup scheduled, was reported
  silent after `watch.silent_minutes`. It now has its own bound,
  `watch.waiting_minutes` (60; `0` for none), and is reported once, as
  "NAME waited N min on its own task" (state `long-wait`).
- **A reminder for workers never marked done.** `qm watch` names each worker
  that stopped, was reported and has stayed stopped for longer than
  `watch.done_reminder_minutes` (30; `0` for none) without being marked done,
  with the command that closes it: with an event, in a check-in and when the
  watch ends. It is no event and wakes nobody.
- **The watch gate covers an adopted coordinator.** A coordinator that
  `qm up --adopt` took over and that has not restarted was not gated. The rule
  now finds the project from the session's folder and gates only the session
  qm recorded as its coordinator, by its session id, until the next restart.

## 0.5.0

- **A resumed coordinator gets the config's model.** `qm up` gave
  `up.coordinator_model` only to a coordinator that started from scratch. A
  resumed one came back on the model its session was saved on: Opus, for a
  session started before qm set a model, one last answered by the fallback, or
  one whose `/model` change had no reply saved after it. The config now
  decides at every start, resumed or not, unless the coordinator's own claude
  arguments name a model or a fallback, and `qm up` says which model a resumed
  coordinator starts with. A `/model` change inside a session lasts until the
  next `qm up`; to keep another model for one project, give it once
  (`qm up -- --model opus`).
- **`qm watch` checks in.** While a worker works, waits or is silent, a watch
  with no event now exits after `watch.checkin_minutes` (15; `0` for none;
  `--checkin DURATION` for one watch) with one line per unfinished worker: its
  state, age, time since its last write, context size and last tool call. A
  check-in is no event and marks nothing; the coordinator reads it, looks at a
  worker that seems stuck or off course, and starts the watch again.
- **The coordinator cannot end a turn with unwatched workers.** A new
  coordinator rule, `watch-gate`, refuses the stop once when workers work,
  wait or are silent and no `qm watch` covers them, and says to start one. A
  running watch holds a lock on a record of its own under the state folder's
  `watch/running/`, so a watch that was killed leaves nothing stale. A
  coordinator `qm up` adopted and has not restarted yet is not gated.
- **Workers report milestones.** A worker sends the coordinator one short
  message when it has a plan, when its pull request is open, after each review
  round, and at once when it is blocked or the task differs from the brief.
- **`qm up done NAME` closes the worker's tab.** After the mark it closes the
  terminal session of a stopped worker, or the idle shell of one that is gone,
  with the proof `qm finish` uses, and says what it closed or why it left it.
  A worker that still works, waits or is silent is marked and left open;
  `--keep-open` marks only.
- **A note after a merge.** A new coordinator rule, `merge-note`: after a
  `gh pr merge` that succeeded, when exactly one worker is on that pull
  request, it names the worker and `qm finish NAME`. It makes no network call.
- **Workers cannot force push.** A new worker rule, `force-push`, refuses a
  `git push` that can overwrite remote history, in any spelling: `-f` alone or
  among other short flags (`-qf`), `--force`, `--force-with-lease`,
  `--force-if-includes`, `--mirror` and a `+refspec`, also behind `rtk`, a
  path to git or a wrapper. A plain push and a deletion pass.
- The launch gate, `pattern-kill` and `force-push` do not follow a `case`
  statement inside a substitution; the README says so.

## 0.4.1

- **Reviewers get the change from qm.** Before a review, qm writes the change
  into the review's folder: the diff (`change.diff`), the commits, the changed
  files and, when the branch has an open pull request at that commit, its
  title and body. The prompt points to them, and to the repository's
  `CLAUDE.md` and `AGENTS.md`. A Claude reviewer has no Bash: a hook or rule
  that rewrites `git` (most Claude reviews had their git calls denied) no
  longer leaves it without the diff. It loads only your user settings, so the
  reviewed repository's own settings and hooks do not run in it.
- **`qm spawn review --diff A..B`** (and `qm route review`) reviews one range,
  for example the commits of a fix round; the size used to route follows it.
  An empty range, a diff over 20 MB, and `A..B` where A is not an ancestor
  of B (after a rebase) are refused before anything starts.
- **Workers survive `brew upgrade`.** A worker's plugin folder and the qm
  folder on its PATH are Homebrew's `opt/quartermaster` link when that link is
  the running qm, so an upgrade no longer removes them from under running
  workers (their hooks used to fail until restarted).
- Every file in a review's folder is readable by you only, Codex's reply
  included.

## 0.4.0

- **`qm finish NAME`** cleans up a worker whose pull request is merged, in
  one step: it marks the worker done, closes its tab, removes its worktree,
  deletes its local and remote branch and fast-forwards the main checkout,
  each only when it can prove that safe, and says why it left anything.
  `--dry-run` prints the plan and changes nothing. The coordinator skill now
  runs it after a merge.
- **`qm watch NAME` waits for a stopped worker.** With names, a worker already
  reported stopped is waited for, up to `--wait-start` (2 minutes; `0` to not
  wait), to work again, then watched as usual; so a coordinator can run it
  right after a message to a stopped worker.
- **Worker names carry the project.** `qm spawn worker` puts the project's
  prefix in front of `--name` (`db-sync` becomes `<project>-db-sync`), so a
  worker's tab, `qm status` line and notifications show its project. The
  prefix is the project's workspace name, or a short one per repository in
  `project_name_prefix`; `worker.name_prefix: ""` turns it off, and a name
  that already has it is kept. `qm finish`, `qm up done` and `qm watch` take
  the short name too, and refuse one that two unfinished workers answer to.

## 0.3.0

- **Colours in agterm.** Coordinator tabs are purple and worker tabs teal,
  in `qm up` (also `--here` and `--adopt`) and `qm spawn worker`. `qm watch`
  turns a worker's tab orange when it stops, yellow when it goes silent and
  red when it is gone, and gives its colour back when it works again. A tab
  you tinted by hand is left alone; `qm up done` and `qm down` take qm's
  colours off the tabs that stay open. `tint.*` changes or removes them.
- **The coordinator's model.** A coordinator `qm up` starts from scratch runs
  on `up.coordinator_model` (`fable`) and falls back to
  `up.coordinator_fallback` (`opus`); `qm up` prints both. An explicit
  `--model` or `--fallback-model` wins. One that started on the default gets
  the fallback again when it is resumed. Needs Claude Code 2.1.170; an
  earlier one starts without either.
- **After agterm quits without `qm down`.** `qm up note` lists, from any
  folder, the projects whose sessions ended that way and the line that
  restores each. `qm init` offers an agterm launch hook that sends their names
  as one notification, and `qm init --undo` removes it.
- **Codex usage is read from Codex.** Before a review and in `qm status`, qm
  asks Codex for its current usage (`codex app-server`, cached for 5 minutes;
  `codex.usage_read: false` turns it off). Both limit windows count, and `qm
  status` shows the window, where the figure is from and how old it is.
- **Several Codex accounts.** A usage limit counts only for the account that
  hit it, so switching accounts takes effect at once (within 5 minutes with a
  login kept in a keyring). When you switch during a review and the run
  fails, the review is tried once more on Codex under the new account. Two
  members of one workspace count as two.
- **`waiting` workers.** A worker that ended its turn while its own background
  task runs, or a wakeup is scheduled, shows as `waiting` in `qm watch` and
  `qm status`, and is no longer reported as stopped. `qm watch` keeps waiting
  for a live worker it reported as silent.
- **Briefs are off the command line.** qm keeps a copy of a worker's brief in
  its state folder and the first prompt points to it; so do the note and the
  summary `qm up` starts a fresh session with. A brief with a line longer than
  one Read returns is refused; a large one is read in parts.
- **Workers cannot end processes by a pattern.** A new worker rule,
  `pattern-kill`, refuses `pkill`, `killall`, and `kill` fed by `pgrep` or
  `ps`: they match other Claude sessions too.
- **Starts that cannot be taken or repeated.** `qm up` and `qm spawn worker`
  hold a session's id before it starts, so an adoption never claims it in
  between, and a start that stopped in the middle is recovered by the next `qm
  up`. A worker spawned again after a launch without an answer is restored
  once, and `qm up done` ends both.
- **Nothing starts on incomplete data.** While the session file of a running
  claude process, or Claude Code's sessions folder, cannot be read, `qm up`
  starts and adopts nothing, and names the file and how to recover. An
  adoption records, moves and pins an agterm tab only when the session's own
  process is in its foreground.
- **tmux, tested against a real one** (in a container; still experimental). A
  window is idle only when nothing but a waiting shell, or a finished command,
  is in it. Workspace names and folders are never expanded or run by tmux, and
  a name it cannot take is refused. A window moved, renamed, linked or changed
  by hand is left open, and qm says so. A socket that may not be used is an
  error.
- The launch gate also finds a launch after a shift in arithmetic, or after a
  here-document in a substitution that bash ends early.
- A hook whose input never ends gives up at its time limit.
- The release scripts check the version and submission name they are given and
  check signatures before running a binary; CI actions are pinned by commit.
- **A coordinator started by a version file** of Claude Code's installer
  (`.../claude/versions/<version>`) is recognised, so its workers get its
  permission flag. One run by `node`, or by the npm package's own binary, is
  not: its workers prompt, as before.
- **Inherited variables no longer steer git.** A `GIT_*` variable in qm's
  environment does not decide which repository git answers for, or whether a
  folder counts as trusted. `qm up` asks GitHub about a worker's branch only
  in the worker's own repository, whatever `GH_REPO` says.
- **Control characters and line breaks** in names, folders and titles no
  longer reach the terminal or a notification.
- A project state file whose folder does not match its id is refused as
  unreadable, with the recovery; `qm up` refuses a project folder whose name
  is not valid UTF-8; `qm report` refuses positional arguments.
- Terminal ids are read only in their own shape and only from a process's
  environment; a session id with glob characters finds no other session's
  transcript; an over-long line in a Codex rollout is skipped, and a rollout
  whose account cannot be told gives no usage reading.

## 0.2.2

- **The coordinator in the tab `qm up` runs in.** `qm up --here` starts the
  workers first, then replaces itself with the coordinator in the current
  tab, and records that tab so `qm down` closes it last. `--new-tab` keeps a
  new tab for one run, and `up.coordinator_tab` (`new` or `here`) sets the
  default. Without a terminal, `here` from the config falls back to a new
  tab with a note. In a terminal that is neither agterm nor tmux the
  coordinator still starts in place, so `--here` also works with no
  launcher.
- **Ending a session from the coordinator.** Tell the coordinator to wrap up
  and run `qm down`: it writes its handoff note, then runs `qm down --yes`,
  which closes the workers' tabs and then its own.
- **Workers hand off later.** A worker is told to finish its step and write
  a handoff note at 85% of its compact window, up from 70%, which stopped
  workers that were close to done. `worker.handoff_percent` sets the share,
  and `qm status` shows it.
- `qm down` leaves an agterm tab open when it is split into several panes:
  closing it would end what runs beside the session.
- A lone `--` among the coordinator's claude arguments is refused: it would
  end claude's options before the ones `qm up` sets.
- `qm up --dry-run` says where the coordinator would start.

## 0.2.1

A hardening release, after an audit of the code.

- **The worker's permission flag comes from a verified coordinator.** `qm
  spawn worker` copies the flag only from the nearest `claude` among its own
  parent processes, checked to run a claude executable; `CLAUDE_PID` must
  name that same process. In every other case the worker gets no flag and
  prompts, and `qm status` says why.
- **Names and ids are checked before they become file names or command
  arguments.** Worker names, project ids, branches and folders read from
  qm's state and decision log are validated where they are read and again
  where files are written. An unusable field is cleared with a `note:` and
  the rest of the project goes on.
- **A restored worker follows the config, not its Record.** `qm up` gives it
  this qm's own plugin folder, and its MCP config only when `project_mcp`
  still names that file.
- **Redaction covers more.** Long hex keys, keys with well-known vendor
  prefixes, values of credential fields, IPv6 addresses, non-ASCII and
  fullwidth email forms, more phone forms, and person names regardless of
  case, width or zero-width characters. A placeholder already in the text
  can no longer pass for one redaction wrote. Versions after `@`, timestamps
  in file names and UUIDs are no longer redacted.
- **An invalid `privacy.clients` entry is a config error** (an empty
  `replace`, or a `pattern` that can match empty text), and keeps all text on
  your machine until it is fixed.
- **The launch gate reads wrapped launches.** It sees a `claude` or `codex`
  launch behind `env`, `sudo`, `nice`, `xargs`, `find -exec`, `eval` and
  similar wrappers, shell reserved words, command substitutions and quoting.
  A `codex` run with a prompt is denied like `codex exec`. Commands hidden in
  an interpreter's string (`python3 -c`, say) are outside what it reads.
- **One bad line or file no longer breaks a command.** An overlong line in
  the decision log is skipped; a very long last line in a transcript no
  longer hides the lines before it; the decision log is not opened through a
  symbolic link; two simultaneous appends can no longer leave a blank line.
- **An unreadable project state file says how to recover.** It still stops
  first runs and adoptions, since qm cannot tell which sessions that project
  holds, and the error now names the file and the command that moves it
  aside.
- Sweeps of qm's state folders remove only their own files, and never a lock
  file.

## 0.2.0

- **`qm watch` and worker states.** `qm watch` waits in the background until a
  worker stops, goes silent or goes away, then says which and exits, so a
  coordinator that runs it is woken instead of waiting on a worker that will
  never report. `qm status` lists the project's workers with their state,
  context size and model. Both read new turn hooks in the `qm-worker` plugin;
  every stop, silence and disappearance is reported once. With a notifier
  configured, each event is also sent through it (the worker's name and state
  only).
- **Adopting workers later.** `qm up --adopt` on a project that already has
  state adds running sessions started by hand as workers and restores nothing.
  In a terminal it asks which; with `--yes` or without a terminal it takes only
  the ones a worker Record names. A plain `qm up` prints a one-line note when
  such sessions exist.
- **Stricter adoption and restore.** Two projects cannot adopt the same
  session, workspace or tab; a worker is never given a tab another session
  owns; a restored worker's permission is capped at the running coordinator's
  and never raised; detection that runs out of time is an error, not an empty
  list. `qm up` and `qm down` look at a terminal again right before they close
  it and leave it open when it changed.
- **`qm init` repairs an earlier install.** It repoints a status line left by
  another `qm`, and `qm status` says when the status line runs a `qm` that is
  gone.
- The tmux launcher is labelled experimental: it is covered by the automated
  tests, and agterm is the launcher qm is used with day to day.
- `qm spawn review` prints a note when the branch it runs on has no diff
  against its base, the sign of a review started in the wrong folder.

## 0.1.1

- **`qm init` names the right plugin marketplace.** Run inside a quartermaster
  checkout, an installed `qm` printed the checkout's path in
  `/plugin marketplace add`. It now prints `IZZY-Agency/quartermaster` unless
  `qm` itself was built and run from that checkout's `bin/`.
- The README links claude-tg, thanks agterm, and has the badges and the
  "How this repository is maintained" section.

## 0.1.0

First release.

- **Worker routing.** `qm route worker` and `qm spawn worker` pick a model and
  effort for each worker from the task's type and size, the risk it carries and,
  when you have a TypeSafe key, Jev's judgments of the brief. `qm spawn worker`
  then starts a lean worker in agterm or tmux and logs the decision. A forced
  tier needs a reason.
- **Review routing.** `qm route review` and `qm spawn review` send a review to
  Codex, with an explicit model and effort, while your Codex limit has room, and
  to Claude after. The review runs in the background with reading tools only
  and returns structured findings (`--wait` waits for them). By default the
  round comes from qm's decision log and the diff size from git.
- **Privacy gate.** Before anything goes to TypeSafe, secrets, emails, phone
  numbers, IPv4 addresses other than loopback, tokens, your home folder, the
  client names you list in `privacy.clients` and (with the optional macOS
  helper) person names are replaced by placeholders. Text that is still private stays on your machine.
- **Two Claude Code plugins.** `qm-coordinator`, installed from this
  repository's plugin marketplace, gates raw worker and review launches, sets the
  model of review sub-agents, and (with a TypeSafe key) stops questions the
  coordinator can answer itself and flags lasting rules you state. `qm-worker`
  is loaded into workers by `qm spawn worker`: it sends code reading to a Haiku
  explorer, budgets exploration reads, nudges towards the LSP and `Edit`, and
  asks the worker to hand off before its context fills. Every rule has an
  on/note/off switch, and the read budget and the launch gate, after blocking
  work three times in a phase, soften to a note for a while.
- **Status-line limits.** `qm statusline` records Claude's 5-hour and 7-day
  usage from the status line and passes the line through to your own status
  command. Above 90% of the 5-hour limit, decisions for briefs without risk
  move one tier down.
- **`qm report`.** Prints what workers cost and how their reviews went, by tier
  and by worker, and with `--baseline` flags routing rows that did worse than
  your earlier sessions.
- **`qm init`, `qm init --undo` and `qm status`.** Set up the config, offer the
  status-line wrapper, and print the plugin commands; undo puts back what init
  changed; status shows what is on and off, and why.
- **`qm up` and `qm down`.** `qm up` starts a project's coordinator and, after a
  restart, restores the coordinator and its workers (resuming or starting fresh
  from a handoff note, whichever costs less), never starting a live session
  twice. `qm up done NAME` marks a worker finished. `qm down` records each
  session's context and last activity, then closes the project's terminal
  sessions.
- **Adopting running sessions.** A first `qm up` in a project that already
  has Claude sessions running takes them over (`--adopt`, or by asking)
  without restarting them; `--new` starts a new coordinator beside them. After
  an agterm restart, `qm up` resumes each session in its restored tab.
- **Optional providers.** TypeSafe, Codex, gitleaks, the Apple Foundation Model
  helper, agterm, tmux, a notifier and the official LSP plugins are all
  optional: a missing one turns its feature off and `qm status` says so.
- macOS (arm64, x86_64) and Linux (arm64, x86_64). The Foundation Model helper is
  macOS only.
