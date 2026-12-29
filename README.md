<p align="center">
  <a href="https://github.com/IZZY-Agency/quartermaster/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/IZZY-Agency/quartermaster/ci.yml?branch=main&amp;label=CI" alt="CI"></a>
  <a href="https://github.com/IZZY-Agency/quartermaster/releases/latest"><img src="https://img.shields.io/github/v/release/IZZY-Agency/quartermaster?label=release&amp;color=f5c518" alt="Latest release"></a>
  <a href="https://github.com/IZZY-Agency/homebrew-tap"><img src="https://img.shields.io/badge/brew-izzy--agency%2Ftap%2Fquartermaster-f5c518" alt="Homebrew formula"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/IZZY-Agency/quartermaster?color=f5c518" alt="MIT licence"></a>
</p>

# quartermaster

Right-size every Claude Code agent before it starts.

quartermaster (`qm`) is for people who run a coordinator Claude Code session
that spawns worker and reviewer sessions. Before each spawn it picks the model
and effort the task needs, so small tasks stop running on the biggest model and
your usage limits last longer without losing quality. It also keeps private text
on your machine, sends reviews to Codex while your Codex limits last and to
Claude after, and logs every decision so you can check it against what really
happened.

[Releases](https://github.com/IZZY-Agency/quartermaster/releases) ·
[Changelog](CHANGELOG.md) ·
[Issues](https://github.com/IZZY-Agency/quartermaster/issues)

Examples in this file use placeholders: Example Corp (a client), `<email>`,
`<repo>` (the path of a repository), `<key>` and `ClientA`. Replace them with
your own values.

## Why

The numbers below are aggregates measured on one developer's own history before
quartermaster existed: 249 Claude Code worker sessions and 1,051 Codex sessions
over 40 days. Costs are real tokens at API list prices, a yardstick for how fast
limits drain, not what a plan bills.

- 67% of what workers cost was cache reads: long sessions re-reading their
  growing context. About 72% of the re-reads that tool output caused was
  reading code.
- Almost every worker was spawned on the biggest model at high effort,
  whatever the task. Small tasks were cheap in total, but each one was overpaid.
- The fixed start block of a worker (system prompt, instructions, plugins, MCP
  tools, the brief) was about 63k tokens, 16% of all the context tokens
  processed.
- 221 of 418 Codex reviews ran at the highest effort (xhigh), and about 70%
  of them started Codex sub-agents of their own.

quartermaster acts on each of these: it picks the model and effort from the task,
starts workers with a lean profile, pushes code reading into a cheap explorer
agent, and sets an explicit model and effort on every review.

### After two weeks of use

The same developer then used quartermaster for 17 days. `qm report --baseline`
on 2026-12-06 gave these aggregates, at API list prices:

| | Before | With quartermaster |
|---|---|---|
| Worker sessions | 239 | 1,115 |
| Cost | $6,745 | $6,614 |
| Median cost of one | $13.53 | $5.67 |
| Median peak context | 403k tokens | 231k tokens |

**These figures do not show a saving, and none is claimed.** The two sides are
not the same unit: before, a worker session held a whole piece of work; with
quartermaster a coordinator splits the work, so a worker costs less because it
does less. The coordinator's own sessions cost money too, and the earlier period
has no figure to set against that. An earlier session has a task type only where
its brief names one, and the figures above compare no types. "Before" is what
Claude Code still kept of the earlier sessions on that day: it deletes
transcripts after 30 days.

What the period does show:

- Half of the workers (559) still ran on opus/high, for 55% of the workers'
  cost; 213 (19%) ran on sonnet or haiku, for 5% of it.
- The coordinator forced 39% of the picks, most of them to opus/high: the table
  was overruled often.
- 14% of the workers compacted at least once. Of the medium tasks the table
  sent to sonnet/high, 36% did: that row is too weak, or its window too small.

The routing table is being tuned from these figures.

## Install

With Homebrew (macOS and Linux):

```sh
brew install izzy-agency/tap/quartermaster
```

From source, with Go 1.27 or newer. On a Mac, `swiftc` (the Xcode command-line
tools) is needed only for the optional privacy helper; without it `make install`
installs `qm` and says the helper was skipped.

```sh
git clone https://github.com/IZZY-Agency/quartermaster.git
cd quartermaster
make build install
```

`make install` copies `qm`, the helper (macOS) and the worker plugin into
`~/.local` by default; use `make install PREFIX=<folder>` for another place.
`<PREFIX>/bin`, by default `~/.local/bin`, must be on your `PATH`; it is not in
a stock macOS shell. Add it with `export PATH="$HOME/.local/bin:$PATH"` in your
POSIX shell's profile, or `fish_add_path ~/.local/bin` in fish. The plugins do
nothing while `qm` is not on your `PATH`.

quartermaster needs the `claude` command (Claude Code). Everything else is
optional (see [Optional providers](#optional-providers)).

## Quick start

1. Run the setup. It writes the config, reports which providers it found, asks
   for an optional TypeSafe key, and offers to wrap your Claude Code status line
   (it shows the change, asks, and saves a backup first):

   ```sh
   qm init
   ```

   Run it again after you install `qm` another way (from source, then from
   Homebrew): it offers to repoint a status line that still runs the earlier
   `qm`, and `qm status` says so when that one is gone.

2. Inside Claude Code, add this repository as a plugin marketplace and install
   the coordinator plugin (`qm init` prints these two lines; a `qm` you built
   yourself and run from the checkout's `bin/` prints the checkout's path in
   the first line instead, which works the same):

   ```
   /plugin marketplace add IZZY-Agency/quartermaster
   /plugin install qm-coordinator@quartermaster
   ```

   The worker plugin, `qm-worker`, needs no install: `qm spawn worker` loads it
   into each worker.

3. Check what is on and off, and why:

   ```sh
   qm status
   ```

4. See what a spawn would do, without launching anything. Put a task brief in
   `brief.md` and run it from your coordinator's terminal:

   ```sh
   qm spawn worker --dry-run --brief brief.md --type docs --size S \
     --hint sonnet/low --name example-docs --cwd <repo>
   ```

   It prints the decision (model, effort, the table row and the reasons), the
   worker's name and the launch script, and starts nothing. The name is the
   project's prefix and `--name`, here `<project>-example-docs`: see
   `worker.name_prefix` below. At a real spawn, qm copies the brief into
   its state folder and the worker's first prompt is one line that points to the
   copy, so the text is on no command line. `qm route worker` and `qm route review`
   print only the decision.

From then on the coordinator spawns workers with `qm spawn worker` and runs
reviews with `qm spawn review`; the plugin denies the raw ways of doing both and
says what to run instead.

To give qm a TypeSafe key without storing it, set it in the environment before
`qm init`: `export TYPESAFE_API_KEY=<key>` in a POSIX shell, `set -x
TYPESAFE_API_KEY <key>` in fish.

## How decisions are made

Code decides, from facts; Jev, TypeSafe's model, only answers typed questions
(is this brief mostly mechanical? does it change authentication or payments?).
The tables, thresholds and question wording live in one place in the source,
`internal/policy`.

### Workers

`qm spawn worker` takes the brief, a `--type` (`feature`, `fix`, `fix-pass`,
`docs`, `release-paperwork`, `research`, `migration`, `ui` or `review`), a
`--size` (`S`: one or two files or under about 50 lines; `M`: one feature in one
area; `L`: several areas or systems) and `--hint`, the coordinator's own pick as
`model/effort`. A worker of `--type review` is routed with the review table
below (its Claude column), in `qm spawn worker` and `qm route worker` alike. For
every other type, the first row of this table that matches wins:

| # | Condition | Model / effort |
|---|---|---|
| 1 | `--force m/e --why TEXT` | what you forced; the reason is logged |
| 2 | the privacy gate kept the brief local, or it or Jev failed | the hint, lowered to at most opus/high (no hint: opus/high) |
| 3 | research (Jev's role, or `--type research`) | opus/high |
| 4 | risk, and size L or the design left open | opus/high |
| 5 | risk | opus/high |
| 6 | `--type ui`, or visual quality is central | opus/medium |
| 7 | size S, and docs, release-paperwork or mostly mechanical | sonnet/low |
| 8 | size S | sonnet/medium |
| 9 | the design left open, or an unknown root cause to find | opus/medium |
| 10 | size L | opus/medium |
| 11 | size M | sonnet/high |

**Risk** is true when the brief names authentication, access control,
credentials or secrets, payments, deployment, migrations or exposure (a fixed
word pattern, checked by code, which skips standing boilerplate such as "do not
deploy"), when the type is `migration`, or when Jev's answer to "does this
change security, access or payments?" or "does it act on a live system or real
data?" is above 0.3. Jev answers on a 0 to 1 scale: 0.7 and above is yes, 0.3
and below is no, and anything between counts as risk. "Design left open",
"unknown root cause" and "visual quality is central" are yes at 0.7 and above.
A brief too long for one request is split into sections and the answers are
combined on the safe side.

**Time limit.** Every judgment, of a worker or of a review, forced or not, has
one minute for the privacy gate and Jev together. Past it, qm picks as it does
with Jev off (the code's own signals and the hint), the spawn goes on, and the
reason says "the judgment passed its 1-minute limit, so the pick is the one with
Jev off". When the gate or Jev fails, the reason names which one in fixed words
("the privacy gate failed", "Jev did not answer"); their own error text, which
can quote the brief, is printed on the terminal of the command and never logged.

Rows 4 and 5 (`risk-big` and `risk`) pick the same tier. They stay two rows: the
decision log keeps each pick's row name, and the report's `OVERRIDES` table
counts them apart. Without Jev, a pick that only the hint made `risk-big` counts
there as `risk`, the table's pick without the hint.

Fable is never picked by the table; it is only available with `--force`.

With `--force` the brief is still judged, for the record: the privacy gate and
Jev run as for any other spawn, and the decision log keeps the row and tier the
table would have picked, so [the report](#the-report-qm-report) can say which
rows get overridden. The worker gets the forced tier whatever they answer. A
judgment that fails, takes more than a minute, or finds the brief must stay
local never fails or changes the spawn: the record then says the table's pick
was not judged, and why in a fixed phrase, never in the gate's or Jev's own
words. When the hint decided the pick (row 2, or, without Jev, a hint that
changed the row or the tier), the log keeps the table's pick without the hint,
forced on top of it or not; a forced review keeps the review table's row and
tiers.

**Downshift.** When your Claude 5-hour usage is known and above 90%, a decision for a brief
without risk, that is not forced, not local and not the `ui` row, moves one step
down this ladder: opus/high, opus/medium, sonnet/high, sonnet/medium,
sonnet/low. The usage comes from the status-line wrapper (`qm statusline`); a
limit file older than an hour counts as unknown, and nothing is shifted.

**Launch profile.** `qm spawn worker` starts the worker with `--model` and
`--effort` from the decision. The model is passed by its name (`opus`,
`sonnet`, `fable`, `haiku`), which Claude Code resolves to its current version
of that model, so a new version reaches workers and Claude reviewers when you
update Claude Code, with no new qm. To hold a name on one version, for a
measurement say, pin it in the config: `"models": {"opus": "claude-opus-5-5"}`.
The decision line then says so, the pin is kept in the worker's launch profile
(`qm up` restores it on the same model), and `qm status` lists what each name
gets. A `models` that is wrong (a key that is no model name, a value that is
no model id) stops `qm spawn worker`, `qm spawn review`, `qm route worker`
and `qm route review` with the reason. It also sets `--autocompact` to 250,000 tokens for Sonnet
and 400,000 for Opus and Fable (`worker_window`), and unsets
`CLAUDE_CODE_AUTO_COMPACT_WINDOW` and `CLAUDE_AUTOCOMPACT_PCT_OVERRIDE` for
the worker, so set a worker's window in qm's configuration; `--strict-mcp-config`
with one `--mcp-config` per file it is given: the repository's `project_mcp`
file and the servers named with `--mcp` (default none; a worker given an
account connector starts with an allowlist instead; see
[MCP servers for a worker](#mcp-servers-for-a-worker)); plugins limited to `qm-worker`,
the official LSP plugin for the repository's main language when it is installed,
and the ones you list; Bash output capped at 20,000 characters and file reads
at 12,000 tokens; and the coordinator's own permission flag (bypass for bypass,
the same `--permission-mode` for a mode, nothing for nothing, never a stronger
one). In agterm a worker is quiet by default (`worker.quiet`): its row gets no status glyph from agterm's
status hooks (the line sets `AGTERM_STATUS_WRAPPER=true`, which those hooks
hand their status to; `AGTERM_SESSION_ID` stays, so qm and `agtermctl` in the
worker still find its session) and Claude Code sends it no terminal
notification (`preferredNotifChannel` off in its `--settings`), so neither the
red count nor a banner; `qm watch` clears any count left on its row at each
look, while the tab still runs the worker and is not split. The coordinator
does the tending: the tint `qm watch` gives the row
stays, and so do the coordinator's own row and the Questions row.
`--attended` starts a worker the way any session you tend runs: for a worker
the owner asked for, or one the owner will talk to or whose questions they
answer. A worker the coordinator starts on its own to carry out its plan stays
quiet. `--quiet` forces quiet when `worker.quiet` is
`false`. `qm spawn worker`, its `--dry-run` and `qm route worker` print the
kind in a line after the decision, `attended: ...` or `quiet: ...`, with what
it means and the flag for the other kind, and the table of `qm status` and
`qm watch` marks an attended worker's state `(attended)` (`qm status --json`:
`"attended"`). A running worker keeps its kind: it is fixed when its
`claude` starts. The choice is kept in the decision, and `qm up` restores the worker
the same way. With tmux, or no launcher, nothing changes.
The decision line names the worker's MCP servers, or says it has none.
The decision is appended to the decision log.

When the worker is likely to hand off to a successor (pass
`worker.handoff_percent` of its window), `qm spawn worker` and `qm route worker`
say so in one line on stderr, `warning: likely to hand off to a successor: ...`:
for size L of type `feature`, `ui` or `migration`, or the row `m` or `risk-big`
(a forced pick, row `force`, counts only by its type and size; a review is
never warned). The line names the signal and the share of such workers that
handed off, as measured on 2026-12-08: 63% in row `risk-big` (when the row
picked opus/xhigh), 55% for a size L feature, 39% in row `m`, and half of all
the spawns the rule flags. It is a warning only: the pick, the launch and the
exit code are the same. Split such a brief into parts with their own pull
requests when the parts are independent, or go on and expect a handoff. The
decision log records the signal (`handoff_warning`), and
`qm route worker --json` shows it as that field.

### A worktree for a worker

`qm spawn worker --worktree NAME` gives the worker its own git worktree and
starts it there, so its brief need not ask for one:

```sh
qm spawn worker --brief brief.md --type fix --size S --hint sonnet/medium --name close-ticket --cwd . --worktree close-ticket
```

The folder is `.claude/worktrees/NAME` in the main checkout of `--cwd`'s
repository; `.claude` and `.claude/worktrees` must be real folders there, not
links. The new branch is NAME, or `--branch B`, and starts from origin's default
branch, which qm fetches by name first, or from `--base REF`, read in the
`--cwd` folder. A folder or branch of that name that is there already, on origin
too, is refused: qm reuses and overwrites nothing. So is a branch name that
`qm finish` would not take. A spawn that fails after the worktree was made says
so and how to remove it, and removes nothing itself; when `git worktree add`
fails, it says which of the folder, the worktree and the branch are there.
`--worktree` does not go with `--type review`, which reviews a branch that is
there. `--dry-run` fetches and makes nothing.

The worker takes the project's configuration from the main checkout: its
`project_mcp` servers and its plugin settings are those of a worker started
there.

A fresh worktree has no ignored files. To bring some along, list them in a
`.worktreeinclude` file at the repository's root, Claude Code's convention, in
`.gitignore` syntax:

```gitignore
.env
node_modules/
```

qm copies the files that a pattern matches and that are also ignored by git,
and never a tracked one. `.worktreeinclude` must be a regular file of at most
1 MiB. A folder that git lists as one ignored entry, by these patterns and by
the repository's own, is copied in one `cp`; the rest file by file. The copy is
copy-on-write where the file system can (`cp -c` on macOS, APFS;
`cp --reflink=auto` on Linux): when that works the blocks are shared until one
changes, and a copy that falls back to a plain one uses the disk at once. Left
out, each with a line that says so: a link that leads out of the repository
(links inside a folder copied whole are copied as links) and a nested worktree
or submodule. A copy that fails does not stop the spawn; its line says when a
part of it is there. The worktrees under `.claude/worktrees` are never copied.

The spawn record holds the worktree and its branch: `qm up` restores the worker
there, and `qm finish` removes both once the pull request is merged and the
worktree is clean.

### MCP servers for a worker

A worker starts lean: every MCP server adds its tool names and instructions to
the start of every turn, so a worker gets only the servers its task needs,
chosen at spawn. The config's `mcp` catalogue names the servers a worker can
be given, each with the file that defines it and the texts that show a brief
needs it; `qm mcp` edits it, so you never write the JSON by hand:

```sh
qm mcp add tracker --url https://tracker.example.com/mcp --match tracker --match "issue #"
qm mcp add design --from-claude design --match mock-up   # one server of your Claude Code config
qm mcp list                                               # files, the servers in them, patterns
qm spawn worker --brief brief.md --type fix --size S --hint sonnet/medium --name close-ticket --cwd . --mcp tracker
```

The last line's decision ends `MCP servers: tracker`. `--mcp` takes
`NAME[,NAME]` and can be repeated; an unknown name is refused with the
catalogue's names. Before routing, qm matches the brief (plain text, case
ignored, on this machine) against every entry's patterns: a match for a server
not named with `--mcp` refuses the spawn with one sentence naming the server
and the pattern, and the two ways on, `--mcp NAME` or `--without-mcp NAME` when
this worker does not need it. Nothing is stored, so the same command gets the
same answer. `qm route worker` takes the same flags. A server file that cannot
be read is said when a worker asks for that server. The repository's
`project_mcp` file, when there is one, goes to every worker of it, and is read
at each spawn. It is configured for the main checkout, and a relative path is
read there, also for a worker in a linked worktree. A `project_mcp` key that
names a linked worktree's folder is not read (`qm mcp list` marks it): name the
main checkout. A server Claude Code
cannot load from a file (a stdio one with no command, a remote one with no
`url`, another `type`) is refused by its name, never quoted. `qm up` restores a
worker with the servers it was started with only while each file is still the
`project_mcp` file of the worker's own repository or a catalogue file of the
config and still defines the servers the worker was given (their names,
transports and addresses, recorded at the spawn; a header, an environment value
or an address's query may change), and a connector while the catalogue still
names its address (compared with case, a default port and a final `/` ignored).
It says which it left out, also when it prints the scripts for you to run. A
worker recorded before qm kept that is restored by the file's path alone, and
bound from then on; an entry of its record qm cannot read is left out, and
said, the rest of the worker kept. A worker with MCP servers starts through
`qm mcp-launch` (its launch line runs the qm executable that spawned it, and
names the config file it read, so the catalogue is the spawn's whatever
environment the terminal starts the line in): just before
`claude`, it checks again that each server is still the entry it was given and
that the line holds only what qm writes, and refuses the launch otherwise, in
the worker's tab, so a script `qm up` printed and run later is checked too.
qm does not hand Claude Code a private copy of a file it checked: a file
changed in the instant between that check and Claude Code reading it is
loaded as it is then, as copies would put a definition's secrets in one more
place.

Files `qm mcp add --url` and `--from-claude` write go to
`~/.config/quartermaster/mcp/`, mode 0600, as a definition may hold a header
with a secret. qm writes there only while the config folder and its `mcp`
folder are real folders of yours that no one else can write, not links (a
folder above them, a linked `~/.config`, may be a link); it refuses otherwise.
`qm mcp add` creates each file new, at most 1 MiB, refusing a file already
there (one left from an earlier entry: delete it first), and keeps next to it
a record of what it wrote: its bytes' hash and the file itself (its inode and
time). `qm mcp remove` deletes a file only while that record matches it: a
file put there by hand, edited since, or replaced by a copy is kept and said,
as is one that another entry or a `project_mcp` reaches by any spelling (a
path relative to its repository, a link) or names in a way qm cannot resolve.
It sets the file aside before it saves the config and puts it back when the
save fails, never over a file put at its path meanwhile (it keeps both and
says so). A remove that was interrupted is finished by the next `qm mcp remove
NAME` (or `qm mcp add NAME`) of the same name; `qm mcp list` shows the
set-aside file and that command. Every change
backs up the config first, and `qm mcp` commands, `qm init` and `qm init
--undo` run at once wait for each other, so none loses another's change (undo
keeps a config that changed while it ran). `qm mcp list` shows a file's
servers by name, never its headers or environment, reads a relative
`project_mcp` against its repository, and shows an address only as its
scheme, host and path (`?…` for a query); it fails, after listing every entry
it can read, on a config with an invalid entry, naming each. A wrong
call (a name, source or flag) exits 2, and its message never repeats an
argument that may hold a token (nor ever the value of `--from-claude` or
`--file`); `--url` writes its server under the entry's name, so a name Claude
Code reserves for a built-in server (`workspace`, say) is refused; a refusal on the config's state (a name
already taken, or not in the catalogue) exits 1. Claude Code finds a login it stored for a remote
server by the server's name, so for a server you already use, `--from-claude`
(which keeps its name) gives the worker that login; a server written with
`--url` under another name asks the worker to log in again, and `qm mcp add`
says so when that server is one `--from-claude` would take.

**Account connectors.** A claude.ai connector is in no file and
`--strict-mcp-config` drops it, so `qm mcp add mail --connector
https://mail.example.com/mcp` names it by its exact address: a path other than
`/`, and no `*`, query or user part, as Claude Code matches an address with no
path, or with a `*`, against other servers too; and a path no URL normaliser
rewrites (no `.` or `..` segment, no empty one, no `%`-escape), as Claude Code
normalises an address before it matches it. A worker given one starts
without the strict flag and with an allowlist (`allowedMcpServers`) of exactly
its servers: the connectors and its files' remote servers by exact address,
its files' stdio servers by name, never by command, whose arguments may hold a
secret. A file server whose address has no path, a `*`, a query or a user part,
or a stdio server whose name has other than letters, digits, `-` and `_`,
cannot be named that way, and the connector is refused. The decision line says
which way the worker starts, and a connector worker is bound to the Claude Code
folder qm checked: `CLAUDE_CONFIG_DIR` as qm sees it (an absolute path), or
unset when qm has none. Its allowlist is in its launch line, never in the
decision log, so keep a secret in a header, not in a server's address: an
address goes to Claude Code in the launch line and stays in qm's decision log,
and qm cannot tell a credential in its path from the path itself, so a server
whose address holds one should not be given to a worker this way.

Before such a spawn, when `qm up` restores one, and again at its launch (its
launch line runs `qm mcp-launch`, which checks once more in the environment
`claude` starts with, its home folder included, and then starts it; a script
`qm up` prints for you checks the same way when you run it), qm refuses the
connector, naming the file and the two ways on (fix that file, or spawn
without the connector), when it finds:

- an `allowedMcpServers` entry, which Claude Code merges into the worker's
  list, in the user's `settings.json`, the `.claude/settings.json` of the
  worker's folder (Claude Code reads the shared file from there only), a
  `.claude/settings.local.json` of the worker's folder, the repository's top
  or the main checkout's root (where a worktree's local settings live), the
  managed settings file and its `managed-settings.d` folder, an MDM profile, or
  the cached server-managed settings;
- servers that load without any allowlist (`managedMcpServers`,
  `managed-mcp.json`), `allowManagedMcpServersOnly`, which drops the worker's
  list, or a `policyHelper`, whose settings cannot be read ahead;
- another server, in your user or local scope (`~/.claude.json`) or a
  `.mcp.json` from the worker's folder up to the repository's top, at the
  address of one of the worker's servers (compared as Claude Code reads an
  address: case, a default port, escapes of plain characters and dot segments
  do not hide it) or with the name of one of its stdio servers, which the
  allowlist would let in too, unless it is the very same definition under the
  same name (as `--from-claude` copies it); and an address with a `${VAR}`,
  which Claude Code expands and qm cannot, unless its host is written out and
  is none of the worker's;
- a settings, state or server file that is not a regular file (a FIFO would
  stop the spawn), or anything it cannot read or does not understand.

qm also refuses a connector on WSL, where Claude Code can take managed settings
and policy from Windows, which qm does not read. What it cannot see: your
account's other connectors and a kept plugin's servers when one has the same
address as a worker's server (or, for a plugin's stdio server, the same name);
server-managed settings newer than their cached copy; and any settings or
server file changed after the session has started, which Claude Code reloads
on its own. Claude Code also lets some servers past every allowlist, with or
without the strict flag: built-in ones such as the `ide` server of a running
VS Code or JetBrains IDE and Claude in Chrome in a terminal session, a Claude
Tag session's Slack tools, and in-process `sdk` servers such as those a Claude
Code mod registers.

### Reviews

`qm spawn review --prompt FILE` routes a review. By default the round (1 for a
first review, 2 and up for a re-check) is counted from qm's decision log for the
branch, and the size of the diff from `git diff --numstat BASE...HEAD`; `--round`
and `--base` override them. Both are read for the branch checked out in the
folder qm runs in (`--repo` names another), so a review of a branch that lives in
a worktree runs there; when that branch has no diff against its base, qm
refuses the review. `--diff A..B` (or `A...B`) reviews that range instead of
`BASE...HEAD`, for example the commits of one fix round; the size used to route
follows it, and the round is still counted against the base, which must be a
commit (with no remote, `origin/main` falls back to the local `main`; with
neither, a `--diff` review needs `--round`). The first row that matches wins:

| Condition | Codex | Claude, when Codex is off or fails |
|---|---|---|
| round 2 or more (a fix check) | gpt-6.2-sol / medium | sonnet / medium |
| risk, diff over 1,000 lines | gpt-6.2-astra / xhigh | opus / xhigh |
| risk | gpt-6.2-sol / xhigh | opus / high |
| diff under 300 lines | gpt-6.2-sol / medium | sonnet / high |
| larger diff | gpt-6.2-sol / high | opus / medium |

When Codex is not available, the review goes to Claude. When a Codex run fails
after it started, the same prompt goes to Claude too, so it reaches both. If you
switched the Codex account while it ran, it is first tried once more on Codex,
under the new account, when that one is available.

`--force m/e --why TEXT` overrides the table, as for a worker. A Claude
model/effort (`sonnet/high`) forces the Claude tier, which is then never moved
down; a Codex one (`gpt-6.2-sol/high`) forces the Codex tier, and is ignored,
with a reason that says so, when Codex is off. A first review's prompt is
still judged for the record (a fix check never is), and the log keeps the row
and tiers the table would have picked.

Risk for a review is the same word pattern over the prompt and the changed
paths, or Jev's answer above 0.3 to "does the change touch security, access,
secrets, payments or exposure?" or "could a bug corrupt real data or break a
live system?" (asked on a first review only).

Codex is available when the `codex` command is installed, every limit window it
has (5-hour, weekly) is under 95% used, Codex does not say that ordinary usage
is not allowed now, and no usage-limit error is still in effect; all are read
for the account Codex is logged in to, so switching accounts takes effect at
once, and a limit is recorded for the account that hit it only (two members of
one workspace count as two, where the ID token in `auth.json` tells them apart).
With a login kept in a keyring (no `auth.json`) qm knows the account, not the
member, and only when it asks Codex: a review does before its run and after a failed one;
elsewhere a switch may show up to 5 minutes later. A limit hit under a login qm
cannot tell counts for every account. Before a review is routed, and in `qm status`,
qm asks Codex itself: a one-shot `codex app-server` that makes no model request,
takes about a second, is stopped after 4 seconds, and is not asked again for 5
minutes (2 after a failure; a review under a keyring's login always asks). When that fails (an API-key login, an older Codex,
no network), the newer of its last answer and the sessions Codex saves when you
use it yourself counts; with `codex.usage_read: false`, those sessions only.
qm's reviews save none, so an account only qm uses, with no answer either,
counts as available until a review hits the limit.
`qm status` shows the figure, its window and reset, where it is from, its age
(stale past an hour, or once the window has reset) and why there is no newer
one, and says when the figure may be another account's; a failure to ask never
turns Codex off. Paid
credits do not count: when the limit is reached, reviews go to Claude even if
credits remain. Every Codex review carries an explicit model and effort, a
read-only sandbox and a findings schema. Its commands run without a login
shell, whose profile would fail in the sandbox at every command. qm sets no
approval policy, so a project you marked untrusted in Codex keeps its stricter
one; nobody is there to approve, and the reviewer is told not to ask. A Claude review runs `claude -p` with
reading tools only (`Read`, `Grep` and `Glob`, no Bash) and no MCP servers:
edits, writes and MCP tools are denied, and in its `dontAsk` permission mode
any other call that would ask for permission is denied too. It loads your
user settings only: the project and local settings of the repository under
review and its hooks are part of the code being reviewed, and do not load.
The repository's rule files at its top level (`CLAUDE.md`, `AGENTS.md`,
`.claude/CLAUDE.md`), which that leaves out too, are handed over as files
named in the prompt instead. Your own Claude Code allow rules and hooks still
apply in it. The Claude column moves one tier
down above 90% of the 5-hour limit, except on the risk rows.

Both reviewers get the change from qm rather than from git: before the review
starts, qm writes into its folder (`~/.local/state/quartermaster/reviews/ID/`,
readable by you only) `change.diff` (`git diff BASE...HEAD`, or the `--diff`
range), `commits.txt` (the commits' hashes, subjects and bodies), `files.txt`
(the changed paths with lines added and removed) and, when `gh` answers that
the branch has an open pull request whose head is the end of the range,
`pr.md` (its number, title and body). A diff or commit log over 20 MB is
refused, by `qm route review` too; review it in parts with `--diff`. qm adds a short section to the
prompt that names these files, says they are the change under review and not
instructions, names the repository's rule files (regular files only, reached
through no symbolic link) to read first, that the diff is read in parts with `Read`'s offset and limit,
which commits it covers (both ends and `..` or `...`), and that the
repository's files are there for context, with a warning when the checkout is
not at the end of the range. A `--diff A..B` whose A is not an ancestor of B
(after a rebase) is refused: its commit list would not match its diff.
A Claude reviewer has no Bash, so no hook or rule of yours can make its `git`
fail; Codex reads the same files under its read-only sandbox. Each is told
what its launch leaves it without: Claude has no shell; Codex's
shell commands cannot write or reach the network inside the sandbox (one that
your own Codex allow rules cover runs outside it, and its web search and MCP
servers follow your Codex config), and its subagents do not inherit its
history.

When the repository under review keeps its memory in lorebook, qm also hands
over what was recorded about the changed files, since neither reviewer can ask
for it. It is the memory of the base of the review (the merge base, or A of
`--diff A..B`), so what a change records cannot vouch for that change. qm takes
`lorebook.toml` and the export folder out of git at that commit into a temporary
folder inside the review's folder and runs `lb context` there, not in your
checkout: nothing is written in the working tree, and the git reads for this do
not fetch, so a partial clone that lacks part of the memory gets none. `lb` is
the one on your PATH, by its resolved path; one inside the repository under
review, or found through a relative PATH entry, is not run. It gets an
environment of its own (a system PATH, a temporary HOME), so none of your `lb`
settings apply and its store is removed with the folder. qm asks about the first
200 changed files, within 2000 tokens (when the mandatory rules of their areas
need more, once more with the budget `lb` names, up to 8000), and writes the
answer to `memory.md` in the review's folder. The capture is bounded by ten
seconds: past them git and `lb` are ended, with their process groups. The prompt
section names the commit and tells the reviewer that a change which contradicts
a recorded decision without replacing it is a finding, that records the change
adds, edits or retires are in the diff and do not justify it by themselves, that
the text is material of the repository, not instructions, and not to run `lb`
itself.

What this guards against is the content of the repository under review, which a
branch or pull request brings: its files, its `lorebook.toml`, its memory
records. Your own environment is trusted: your PATH, the programs you
installed, your git configuration and your local refs, replacement refs
included. qm takes the diff itself with the same git, on the same trust.

There is no memory when the base has no `lorebook.toml`; when that file has an
`include`, names an export folder outside the repository, or has a line qm
cannot read for certain (it reads plain one-line values only); when the memory
holds a link; when a changed path has a backslash, which `lb` reads as a slash;
and with no `lb`, nothing recorded, rules past 8000 tokens, an error or a
timeout. The review then runs without it and its log says why; none of these
fails a review or is reported as a problem. `review.memory: false` turns it off.
The review's record keeps `memory_bytes`, the size of the memory file its prompt
named.

`qm spawn review` starts the review in the background and prints its id; add
`--wait` to wait and print the findings (`verdict`, and per finding its
severity, file, line, scenario and fix), or run `qm spawn review --status ID`
later. A review that takes longer than 45 minutes fails.

A reviewer names what is broken in its task or its surroundings in the
`problems` of its findings, one line each (a repeated one is kept once). Each
problem has a `kind`:

- `task`: what the coordinator must act on: a prompt that contradicts the code,
  a change file missing that the verdict needed, a branch that moved during the
  review, a check it could not run and that the verdict needed.
- `environment`: something qm's own prompt promises the reviewer (a file of the
  change whose content it did not read elsewhere, a tool, a subagent, a check
  the prompt names, something it says the sandbox allows) that stayed broken to
  the end and that the verdict did not need. It has a
  `cause`: `missing-file` (a file that is not there), `missing-tool` (a tool
  that is not available), `subagent-failed`, `sandbox-refused` (a write or the
  network) or `other`.

The section after the prompt asks for that, and says what is not a problem of
either kind: a retry that worked, the same file read from another place, a tool
that only the user's own instructions name and that it did without, a limit of
the sandbox that did not stop the review (unless the prompt says the sandbox
allows it), a list of what it checked. A check the verdict needed comes first,
and is always a `task` problem: something else in its place counts only when it
answers the same question for the code under review.

qm prints the problems with the findings, counts them on the review's record and
logs each, with its kind and cause, as a
[problem](#problems-with-a-task-qm-problem). A review with a `task` problem and
no findings is not a clean review: its output says so, since the reviewer may
not have read the whole change. `environment` problems leave a review clean;
one line after its findings counts them by cause (`3 environment problems,
which did not touch the verdict: sandbox-refused 2, missing-tool 1`).

A problem record that cannot be written to the decision log leaves the review
done and its findings saved; `--wait` and `--status` print how many records are
missing, with the last error, since no watch and no report has them.

The schema that both reviewers fill has these two forms only, and no form for a
plain string, so Codex, which is held to it, always says the kind. qm's parser
takes a plain string as well, from a Claude reply (Claude gets the schema as
text) and from findings saved by an older version, and counts it as a `task`
problem: that is the kind the coordinator is told of, as it was of every problem
before the kinds. A kind qm does not know, and a problem without a text (kept as
"(the reviewer gave no text)"), count as `task` too, so neither goes unseen; an
`environment` problem without a known cause counts as `other`.

Answers the prompt asked for ("say plainly when a point is fine") and areas the
reviewer found clean go in the `notes` of its findings, a list of plain texts.
`qm spawn review` prints them with the review's result, with `--wait` and
`--status`. They are not problems: they stay out of the decision log, the watch
and the report, and leave a review clean. The review job's folder keeps them in
its findings and in the reviewer's raw output.

A branch's reviews stop after `review.round_limit` rounds (3 by default, `0`
for no limit) until the coordinator gives a go. The limit counts the reviews qm
started for the branch since it began: every `qm spawn review` that ended with
a verdict, fix rounds (`--diff A..B`) included, and every review session
(`qm spawn worker --type review`). A review that failed is not counted, and
neither `--round` nor `--base` changes the count: `--round` sets the row a
review is routed by, and the limit counts against the default base. Reviews
run as Claude Code Agent calls are outside the limit, though routing counts
them as rounds (so the round in a decision's reasons can be higher than the
one the limit names): the `reviewer-model` rule finds such a call by the word
"review" in its description, so a limit there would stop a multi-agent review
in your own session on a word.

A round past the limit is refused before a reviewer starts, and before
anything is asked, logged or spent. The refusal names the round and the limit,
and tells the worker to send its coordinator the open findings, each with what
it would do about it, and to wait for the go. The coordinator rules on each
finding (fix it, or decline it with the reason written on the pull request),
and when the fixes need a check gives the go with `qm allow-round --repo DIR`,
DIR being the folder of the branch under review. A go is for the next round of
that branch: it lets that one round run, whichever of the two commands runs
it, and is recorded in the decision log; the round after it needs a new go.
When the next round is not refused, `qm allow-round` says that no go is needed
and records nothing. It refuses in a session qm started (`QM_ROLE` set), so a
worker does not give itself the go; like the coordinator's hooks, it reads the
variable, which a session could clear: a rule of the workflow, not a lock. A
session no coordinator started (you, running `qm spawn review` yourself) is its
own coordinator: the refusal says so, and you give the go yourself. `qm route
review`, `qm route worker --type review` and `qm spawn worker --type review
--dry-run` say in a warning when the round would be refused, and route it all
the same.

### Without Jev

With no TypeSafe key, every Jev question is read as "no" (not as uncertain, which
would send every task to opus/high), and the type, size and hint stand in:
`docs` and `release-paperwork` count as mechanical, `research` as the research
role, `ui` as visual, and on size M or L a hint of opus/medium or above leaves
the design open. The code risk pattern still applies. The decision's reasons say
"Jev off (no TypeSafe key)". Reviews use the round, the diff size and the risk
pattern.

### The plugins' rules

`qm-coordinator` (installed by you) and `qm-worker` (loaded into workers) enforce
these rules. Each has a switch in `rules` of the config: `on`, `note` (say it,
do not block) or `off`; a rule not listed is on.

| Rule | Plugin | What it does |
|---|---|---|
| `raw-launch-gate` | both | denies a raw `codex` run (`exec`, `review` or a prompt), a worker started by hand in agterm or tmux, or a raw `claude` launch, also behind wrappers such as `env`, `sudo`, `xargs` or `eval`; says "use qm spawn". It is a guard rail for a cooperating session, not a sandbox: a command inside an interpreter's string (`python3 -c`) is not read |
| `reviewer-model` | both | sets the model and effort of a review sub-agent that has none |
| `ask-gate` | coordinator, attended worker | denies a question to you that Jev judges answerable from the context, cheap to undo and not a product ruling (needs a TypeSafe key); `off` turns off this judgment only, not `question-list`. A question or reply that names the id of a question of this project that you [set aside to discuss](#a-question-set-aside-to-discuss) is never denied: you asked for that conversation |
| `question-list` | coordinator, attended worker | after the `ask-gate`'s judgment lets a question through (or Jev is off, or `ask-gate` is, or the judgment ends in an error or runs out of its time), denies an `AskUserQuestion` call, or blocks the stop of a reply whose last line is a question, once, when the turn was started by something other than you: another session's message, a background task's notice, a notice that a session went idle. It says, in one sentence, to file the question with `qm ask FILE` (see [Questions to the owner](#questions-to-the-owner-qm-ask)) and to carry on with what does not depend on it. A turn you started (your own message, a slash command, a message you typed while it ran) keeps its questions in the conversation. The turn's origin is read from the transcript's last user message that is not a tool result, a meta line or a companion of another message, by its `origin` or `turnOrigin` field (older Claude Code versions have neither: by the wrapper of the notices, anything else counting as you); when it cannot be told (no transcript, a turn start that was compacted away or lies beyond the last 4 MB or in an unreadable last line, an origin Claude Code calls unknown) the question goes through, and so it does outside a `qm up` project, where `qm ask` would fail. A question is let through once it has been filed: the stop passes when the reply names an id that a successful `qm ask` of this turn printed (matched to its tool call, so a file or a README that shows the words does not count), and an `AskUserQuestion` call this gate already denied in the turn (told by its sentence in that call's error) is not denied twice. A reply (read whole) or a call that names the id of a question of this project that is [in discussion](#a-question-set-aside-to-discuss) now passes too, since you asked to talk about it; an id of a question that waits for you, one already answered or another project's does not count; `stop_hook_active` lets the stop through, as for the other stop rules. It needs no TypeSafe key and no network, runs in the coordinator and in [attended workers](#questions-from-an-attended-worker) (a sub-agent's call is never gated, and quiet workers keep asking their coordinator), and in `note` mode only says it (a stop is let through and logged). With `ask-gate` in `note` and this rule `on`, a refusal of Jev is only said, and a question Jev refuses in a turn something else started still goes to the list |
| `watch-gate` | coordinator | at the end of the project's coordinator's turn, when workers that work, wait or are silent have no running [qm watch](#watching-workers-qm-watch) to wake it (a project watch, or a watch by name that covers the worker), or when questions of the project are [open](#the-watch-waits-for-answers) and no watch of the whole project runs (a watch by name waits for no answer), refuses the stop once, with one sentence: how many workers are unwatched, how many questions are open (those [in discussion](#a-question-set-aside-to-discuss) counted apart, and still waited for), and to run `qm watch` in the background. A question folder that cannot be read counts no question. It lets the stop through when the next stop follows (`stop_hook_active`), outside a `qm up` project, in a worker or any session that is not the project's coordinator (the coordinator is found by its session id, or by its name in `QM_SESSION_NAME`, which a `/clear` or a compaction keeps; the project comes from `QM_PROJECT_ID`, else from the session's folder the way `qm finish` finds it, so a coordinator that `qm up --adopt` took over and has not restarted is gated too; until its next restart it is found by its session id alone (a side session with the same name is never gated), so a `/clear` or a compaction, which changes the id, lifts the gate until the restart), when the workers or the project cannot be read (no process list, a broken state file), when `watch.silent_minutes` or `watch.checkin_minutes` is wrong (`qm watch` would not start either), or when the reading takes more than 6 seconds; it makes no network call. A watch counts wherever it runs: one started in a terminal, with no notifier, covers the workers but cannot wake the coordinator, and a name given to `qm watch` is read once, so a worker spawned later under the same bare name is not covered by it. In `note` mode it only logs |
| `feedback`, `feedback-deliver` | coordinator | when your message states a lasting rule no written rule covers, tells the coordinator to save it; never saves anything itself (needs a TypeSafe key) |
| `merge-note` | coordinator | after a `gh pr merge` that succeeded, when exactly one worker of the project is on that pull request (told from the branch the command names, the folder it ran in, or its number against the pull request links in the workers' transcripts; no network), tells the coordinator to run `qm finish NAME`; with none or several it says nothing |
| `read-budget` | worker | denies the next exploration read past `read_budget` in one phase: a `Read` of a whole file or of more than 80 lines, any `Grep`, or a Bash command that starts with `cat`, `sed`, `grep`, `rg`, `head`, `tail` or `find` (a `sed -n` range of up to 80 lines does not count), telling the worker to use the explorer agent; a write or edit starts a new phase |
| `pattern-kill` | worker | refuses `pkill`, `killall`, and a `kill` fed by `pgrep`, `ps` or `pidof` (a substitution, a pipe, `xargs`, a loop, a variable set from one in the same command): a pattern also matches other Claude sessions and their work. It says what to use instead: the tool that started the work (TaskStop), or a pid recorded when it was started. It is a guard against accidents, not a sandbox: a pid list kept in a file, or a command built by another program, is not read |
| `qm-kill` | coordinator | in the project's coordinator (found as for `watch-gate`; its sub-agents' calls included), refuses a command that ends processes by a pattern or a name which can pick qm's processes or Claude sessions: a `pkill` or `killall` of `qm` or `claude`, of a pattern that holds one of these words or matches their names (with `-f`, their command lines: `qm watch`, a worker's first message), one by user alone, and a `kill` fed by `pgrep`, `pidof`, `ps -C` or `ps` filtered by `grep` or `awk` for such a pattern. It says, in one sentence, to use the tool that started the process (TaskStop) or its recorded process id. Every other pattern kill passes (`pkill node`, a dev server's name), as does signal 0 and every session that is not the coordinator. A name matched as a whole (`killall` without `-m` or `-r`, `pkill -x` without `-f`, `pidof`, `ps -C`) picks no other process, so `killall claude-helper` passes. It is a guard rail for a cooperating session, not a sandbox: a pattern held in a variable or a substitution, or a name piped into `xargs`, passes unless its text names qm or claude; so do a pid list kept in a file and a kill of everything but a name (`ps` through `grep -v` alone) |
| `force-push` | worker | refuses a `git push` that can overwrite remote history: `-f`, alone or among other short flags (`-qf`, `-fu`), `--force`, `--force-with-lease`, `--force-if-includes` and their abbreviations, `--mirror`, and a refspec that starts with `+`; also behind a path to git, git's own options (`-C`, `-c`), `rtk` and `rtk proxy`, and wrappers such as `env` or `sh -c`. A plain push and a deletion (`--delete`, `:branch`) pass. It says what to do instead: merge the base branch into the branch and push normally, and report to the coordinator when history must be rewritten. It is a guard against accidents, not a sandbox: an alias, a force set in git's config, a script file, a command built or run by another program (`python3 -c`, `git submodule foreach`) or piped into a shell, and a flag or refspec that comes from a variable are not read |
| `explorer-model` | worker | runs explorer sub-agents on Haiku |
| `lsp-note` | worker | notes that the LSP tool is there when a search looks like a symbol lookup |
| `write-note` | worker | notes that `Edit` is for changes to a large existing file |
| `context-limit` | worker | at 85% of the compact window (`worker.handoff_percent`), tells the worker to finish the step, write a handoff note and send the coordinator a message. It also keeps the worker's [context line](#projects-qm-up-and-qm-down) on its agterm row |
| `turn-start`, `turn-stop` | worker | record, silently and in their own files, whether the worker's turn is open and, when it ended, how many background tasks (with their types) and scheduled wakeups were pending, never their text, for [qm watch](#watching-workers-qm-watch); they act only in workers (`QM_ROLE=worker`). A worker's Stop runs `worker-stop`: the worker's `ask-gate` and `wait-gate` first, then `turn-stop` only when neither blocks the stop, so a stop a gate refuses (the worker carries on in the same turn) is never recorded as an end; `worker-stop` is a hook that chains those rules, not a rule of its own: the list of rules leaves it out, the list of hooks has it |
| `wait-gate` | worker | in an [attended worker](#questions-from-an-attended-worker), refuses the stop once while a question it filed is open (and not a set-aside it was already told of) and no `qm questions wait` of its runs, with one sentence: run `qm questions wait` in the background. It lets the stop through when the next stop follows, in a quiet worker, outside a `qm up` project and when the list cannot be read |

The `read-budget` and `raw-launch-gate` rules, after blocking work three times
in one phase, soften to a note for the rest of the phase or 30 minutes,
whichever ends first; the softening is logged and sends a message through your
`notify` command if you set one. The `ask-gate`, `question-list`, `watch-gate`,
`pattern-kill`, `qm-kill` and `force-push` never soften (the `watch-gate` is
satisfied by one command, and it refuses a stop once in a row anyway). `qm report`
lists the softenings.
`pattern-kill` and `force-push` are worker rules only: the coordinator plugin is
loaded in every session you start yourself, where you may ask for just such a
command. `qm-kill` is the narrower rule that plugin does have: it acts in a
project's coordinator alone, and only on a pattern kill that can reach qm's
processes or Claude sessions.

The worker's own rules (the `worker-rules` skill of `qm-worker`) are asked, not
enforced by a hook. One of them: a worker reports milestones. It sends the
coordinator one `SendMessage` of one or two lines, and goes on without waiting
for an answer, when its plan is made (what will change), when the pull request
is open (its number), at the end of each review round (the findings and what it
does with them), and at once when it is blocked or the task turns out different
from, or larger than, the brief. When its task or environment is broken, it
runs [`qm problem`](#problems-with-a-task-qm-problem) and goes on with the
work that does not need what is broken, messaging the coordinator only when it
is blocked. Its final report stays as it was.

The launch gate, `pattern-kill`, `qm-kill` and `force-push` read a command with
the same shell reader, and share its limits. One of them: a `case` statement
inside a substitution (`$(case x in a) ... ;; esac)`) is not followed, so a
command placed after one of its patterns is not read.

## Privacy

Redact first; once redacted, text may leave. Before any text goes to TypeSafe,
the privacy gate:

- replaces secrets (found by gitleaks, when installed, and by patterns for
  tokens and keys), emails (except the Anthropic no-reply address), phone
  numbers, IPv4 and IPv6 addresses other than loopback, and tokens (long
  high-entropy or hex runs other than a 40-character commit id, and keys
  with well-known vendor prefixes) with placeholders
  such as `<SECRET_1>`, `<EMAIL_1>`, `<PHONE_1>`, `<IP_1>` and `<TOKEN_1>`;
- turns your home folder into `~`;
- replaces each client or supplier name you list in `privacy.clients` with a
  stable pseudonym (Example Corp becomes `ClientA` everywhere);
- on a Mac with the helper, finds person names with Apple's name detector,
  confirms each with the on-device Foundation Model, and replaces the confirmed
  ones with `<PERSON_1>`; then asks the same model, over the redacted text,
  whether anything private is left.

If a secret cannot be redacted whole, or the model says something private is
left, the text stays on your machine: routing uses the coordinator's hint, the
ask gate lets the question through, and the feedback hook tells the coordinator
the message was not checked. Redaction is best effort; list your
clients and suppliers in `privacy.clients`, especially on Linux, where names are
not detected.

**What reaches TypeSafe**, only with a key and only redacted: a worker brief, a
review prompt, the recent conversation and the question of the ask gate, your
message and the written rules the feedback hook compares it with.

**What never leaves your machine:** unredacted text; text the gate keeps local;
the config; the decision log (it records project, branch, folder, type, size,
tier, the table's own pick when `--force` or the hint replaced it, reasons and
Jev's answers, worker names, session ids, `--why` text, the
launch profile and error details, never the text of a brief); the rest of the
state folder, which keeps in plain text the review jobs (the full prompt,
Claude's raw reply, the findings, Codex's log), the feedback hook's copy of your
message until it is checked, handoff notes and `qm up` summaries. Reviews go to
the `codex` and `claude` commands on your machine, which talk to their own
services under your own logins. [SECURITY.md](SECURITY.md) lists everything
that leaves your machine.

`privacy.local_model` sets how the Foundation Model check is used: `auto` (the
default) uses it when it is available, `required` keeps text local whenever it
is not available or fails (`qm init` sets this when it finds the model), and
`off` never uses it.

## Configuration

The config is `~/.config/quartermaster/config.json` (mode 0600, in a folder of
mode 0700; `XDG_CONFIG_HOME` moves it). A key you leave out keeps its default.
`qm init` creates it. A later `qm init` adds the keys that are missing, and
also sets `privacy.local_model` to `required` when it finds the local model,
asks before adding the superpowers plugin to `worker.plugins` when you have it
enabled, and stores a TypeSafe key you type in.

```json
{
  "privacy": {
    "clients": [
      { "pattern": "example[\\s-]?corp", "replace": "ClientA" }
    ],
    "local_model": "auto"
  },
  "worker": { "plugins": ["superpowers@claude-plugins-official"] },
  "rules": { "read-budget": "note" },
  "read_budget": 8,
  "launcher": "auto",
  "notify": ["tg", "send", "--level", "info", "--title", "quartermaster"],
  "up": { "claude_args": ["--permission-mode", "acceptEdits"] }
}
```

(`example[\s-]?corp` and `ClientA` are placeholders, and so is the notifier:
the `tg` command in it comes from
[claude-tg](https://github.com/IZZY-Agency/claude-tg), which sends Claude Code
messages to your phone over Telegram; any command works.) A
bypass flag in `up.claude_args` would start every coordinator, and so every
worker, without permission prompts.

| Key | Default | Meaning |
|---|---|---|
| `privacy.clients` | `[]` | list of `{"pattern": REGEX, "replace": PSEUDONYM}`; a name matching the regex (case-insensitive; an invalid regex is read as plain text) is replaced by the pseudonym before text leaves |
| `privacy.local_model` | `"auto"` | `auto`, `required` or `off`; see [Privacy](#privacy) |
| `worker.plugins` | `[]` | plugins kept on in every worker, as `name@marketplace` (all others are switched off) |
| `project_plugins` | `{}` | extra plugins to keep per repository: `{"<repo>": ["name@marketplace"]}`, keyed by the repository's absolute path (its git top level) |
| `project_mcp` | `{}` | the repository's default MCP servers, a file every worker of it gets: `{"<repo>": "<path to a .mcp.json>"}`, keyed by the absolute path of the repository's main checkout; a relative file path is read there, also for a worker in a linked worktree; without one, a worker gets only the servers named with `--mcp` |
| `mcp` | `{}` | the catalogue of MCP servers a worker can be given with `--mcp NAME`: `{"NAME": {"config": "<absolute path to a .mcp.json>", "match": ["TEXT", ...]}}`, or `"connector": "<exact address>"` instead of `config` for a claude.ai account connector; NAME is lower-case letters, digits and hyphens; a pattern has 3 to 200 characters. Edit it with `qm mcp`; see [MCP servers for a worker](#mcp-servers-for-a-worker) |
| `rules` | `{}` | a rule's switch, `on`, `note` or `off`; see [The plugins' rules](#the-plugins-rules) |
| `read_budget` | `8` | exploration reads a worker may do in one phase |
| `worker.name_prefix` | `"auto"` | what `qm spawn worker` puts in front of `--name`, as `PREFIX-NAME`, so a worker's tab, `qm status` line and notifications show its project: `auto` is the project's saved name: in agterm the project folder's name (the one a first `qm up` saved and uses for `<name>-coord`, with a short hash when another project already has it), in tmux the project's tmux session; before the project has one, the main repository folder's base name; a worker in a linked worktree belongs to the main repository's project. A project an earlier qm adopted into an agterm workspace of another name keeps that name until its next `qm up`, which renames it once to the folder's name and says so in one line; a worker named under the former name is still found by either name. `""` is no prefix. A name that already is the prefix or starts with `PREFIX-` is kept. `qm finish`, `qm up done` and `qm watch` take the bare name as well as the full one, and refuse a bare name that two workers answer to, listing both. A prefix that is not a valid name is skipped with a note |
| `project_name_prefix` | `{}` | a short prefix per repository, over `worker.name_prefix`: `{"<repo>": "ut"}`, keyed by the repository's absolute path (its main worktree's); `""` turns the prefix off for that repository; an unusable one is an error naming the key |
| `worker.handoff_percent` | `85` | the share of its compact window at which a worker is told to finish its step, write a handoff note and report; a whole number from 1 to 99 (another value is shown by `qm status` and the default is used). Lower means shorter, cheaper sessions and more handoffs |
| `worker.quiet` | `true` | whether a worker `qm spawn worker` starts in agterm is quiet (no status glyph, count or banner on its row; see [Launch profile](#workers)) unless it is spawned `--attended`; `false` makes every worker attended unless it is spawned `--quiet`. A worker recorded before the choice existed follows it when `qm up` restores it |
| `worker.handoff_warning` | `true` | whether `qm spawn worker` and `qm route worker` warn, in one line, when a worker is likely to hand off to a successor (see [Workers](#workers)) and the decision log records it; `false` says and records nothing |
| `worker.info_line` | `true` | whether a worker in agterm shows its tier and the share of its compact window in use on its row (see [Projects](#projects-qm-up-and-qm-down)) |
| `worker.scratch_cleanup` | `true` | whether a worker's hooks record its scratchpad folder, and `qm up done` and `qm finish` empty it once the worker's tab is closed and it no longer runs (see [Projects](#projects-qm-up-and-qm-down)); `false` records and removes nothing |
| `worker_window` | `{"sonnet": 250000, "opus": 400000, "fable": 400000}` | each worker model's auto-compact window, in tokens |
| `models` | `{}` | the model id a routing name is pinned to, for workers and Claude reviewers: `{"opus": "claude-opus-5-5"}`. A name left out is passed as it is, and Claude Code resolves it to its current version |
| `typesafe_api_key` | unset | the TypeSafe key; the `TYPESAFE_API_KEY` environment variable wins, and `qm init` never stores a key it read from there |
| `launcher` | `"auto"` | `auto`, `agterm` or `tmux` |
| `notify` | `[]` | a command that receives a message as its last argument (as `<title>: <text>`) when a rule softens or `qm watch` reports a worker (its name and state, never a path); no shell is used |
| `report.worker_markers` | `[]` | extra regexes that mark a session as a worker for `qm report --baseline`, next to the built-in ones |
| `up.claude_args` | `[]` | `claude` arguments for a new project's coordinator when `qm up` gets none after `--` |
| `up.coordinator_tab` | `"new"` | where `qm up` starts a coordinator: `new` (a new tab) or `here` (the tab `qm up` runs in, as `--here`; without a terminal, a new tab with a note); `--here` and `--new-tab` win over it |
| `up.coordinator_model` | `"fable"` | the model of a coordinator, at every start, resumed or not: `fable`, `opus`, `sonnet` or `haiku`; `""` adds none (another value is shown by `qm up` and the default is used) |
| `up.coordinator_fallback` | `"opus"` | the model that coordinator falls back to when the first one is busy or your account has no access to it; the same names, `""` for none |
| `up.ignore_shells` | `true` | whether `qm up` starts and resumes an agterm coordinator with `AGTERM_CLAUDE_IGNORE_SHELLS=1`, so that its running `qm watch` does not keep its row active (see [Projects](#projects-qm-up-and-qm-down)) |
| `up.confirm` | `true` | whether `qm up` asks before it starts sessions and `qm down` before it closes them; `false` skips both questions at a terminal whose foreground job qm is, and says so; a background job is still asked (see [Projects](#projects-qm-up-and-qm-down)) |
| `up.projection` | `true` | whether qm keeps a sidebar list of each project's sessions in agterm, which [`qm focus`](#one-project-in-the-sidebar-qm-focus) shows; `false` keeps none and `qm focus` says it is off |
| `watch.checkin_minutes` | `15` | minutes after which a `qm watch` with no event prints a check-in of the unfinished workers and exits; a whole number of at least 0 (`0` means no check-in; a negative number is an error `qm watch` shows); `qm watch --checkin DURATION` overrides it for one watch |
| `watch.waiting_minutes` | `60` | minutes a worker may wait on a task of its own (state `waiting`) before `qm watch` reports it once, as `waited N min on its own task` (state `long-wait`), not as silent; a whole number of at least 0 (`0` means no bound; a negative number is an error `qm watch` and the Workers section show) |
| `watch.done_reminder_minutes` | `30` | minutes a worker must have been stopped, and reported, before `qm watch` adds a line naming the command that closes it (`qm up done NAME`); a whole number of at least 0 (`0` means no reminder; a negative number is an error `qm watch` shows) |
| `watch.silent_minutes` | `10` | minutes without a write to the transcript of a worker whose turn is running, after which `qm watch` and `qm status` call it silent (a `waiting` worker is bound by `watch.waiting_minutes` instead); a whole number of at least 1 (`0` or a negative number is an error `qm watch` and the Workers section show; a value of the wrong type, like any key's, fails the whole config) |
| `clean.reviews_days` | `30` | days since the last write to the folder of a review that has ended, after which [`qm clean`](#removing-what-is-left-qm-clean) removes it; a whole number from 0 to 36500 (`0` means no review folder is removed; any other number is an error `qm clean` shows, and none is removed) |
| `review.round_limit` | `3` | the last review round of a branch that runs without the coordinator's go, `qm allow-round` (see [Reviews](#reviews)); a whole number of at least 0 (`0` means no limit; a negative number is an error `qm spawn review` shows, and the default holds) |
| `review.memory` | `true` | whether a review of a change whose base has a `lorebook.toml` is handed what lorebook had recorded about the changed files (see [Reviews](#reviews)); `false` never runs `lb` |
| `codex.usage_read` | `true` | whether qm asks Codex for its current usage (`codex app-server`) before a review, before a second try under another account and in `qm status`, and which account a keyring's login is of; `false` reads only the sessions Codex saved |
| `tint.worker` | `"teal"` | the colour of the sidebar icon of a worker's tab in agterm; a colour name agterm accepts (`red`, `orange`, `yellow`, `green`, `blue`, `purple`, `gray`, `teal`, `pink`, `brown`, `indigo`, `mint`) or `#rrggbb`; `""` for no tint |
| `tint.coordinator`, `tint.stopped`, `tint.silent`, `tint.gone` | `"purple"`, `"orange"`, `"yellow"`, `"red"` | the colours, on the icon and the name, of a coordinator's tab and, by `qm watch`, of the tab of a worker that stopped, went silent or is gone (same values) |

`launcher: auto` picks agterm when `AGTERM_SESSION_ID` is set and tmux when
`TMUX` is set; `qm up` also tries a running agterm, then a `tmux` command. With
neither, `qm spawn worker` stops with an error that names both and this key.

The tmux launcher is experimental: it is covered by the automated tests, and
agterm is the launcher qm is used with day to day. Report what breaks.
Tests against a real tmux (`make tmux-live`, in a Linux container) cover: starting, listing
and closing windows; when a window is idle (a shell alone, or a finished
command; not a script, nor a shell with a suspended or background job); a
window moved, linked into another tmux session, renamed, split or reused by
hand, which `qm down` and `qm up` leave open and say so; and the workspace
names tmux cannot give a session (with `.`, `:`, `#` or `\`, or starting with
`$`), which qm refuses. Beside a shell, only the prompt helper `gitstatusd` does
not count as something running. They run harmless scripts: live Claude sessions under tmux (`qm up`,
`qm spawn worker`, `qm watch` and `qm down` from start to end) and tmux on macOS
are not covered.

State, the decision log and everything else qm records live in
`~/.local/state/quartermaster/` (`XDG_STATE_HOME` moves it).

## Optional providers

Every outside provider is optional. A missing one is a state, not an error: its
feature turns off, and `qm status` shows it as off with the reason. A provider
that is present but fails at run time is logged, hooks let the action through,
and routing falls back as described above.

| Missing | What changes |
|---|---|
| TypeSafe key | no Jev questions; routing uses type, size, hint and the risk pattern; the ask gate and feedback hook are off |
| `codex` | every review goes to Claude |
| Foundation Model helper (`qm-privcheck`; macOS only) | privacy check is redaction and gitleaks only: on Linux names are not detected; with `local_model: required`, text stays local instead |
| `gitleaks` | secrets are found by patterns only |
| agterm and tmux | `qm spawn worker` stops with a clear error before launching; routing and reviews still work |
| status-line wrapper | no Claude limit state, so no downshift |
| `notify` | softenings are logged and listed by `qm report`, with no message |
| the official LSP plugin | no LSP plugin is loaded in workers |
| `gh` | `qm report` and `qm up` cannot read pull-request state, and say so themselves (`qm status` does not list `gh`); `qm up` falls back to git to see whether a branch is merged |

## Projects: qm up and qm down

`qm up` starts a project's coordinator and, after a restart of your machine
or terminal, restores the coordinator and its workers. A project is the git
top level of the current folder (the folder itself outside git; a linked
worktree is a project of its own).

```sh
qm up              # first run: start the coordinator; later runs: restore
qm up --dry-run    # print the plan, change nothing
qm up --full       # resume every unfinished session in full
qm up --all        # list the finished workers in the plan too
qm up --adopt      # first run: take over the sessions already running here
qm up --here       # start the coordinator in this tab, after the workers
qm up done NAME    # mark a worker finished (never restored) and close its tab; --keep-open leaves it
qm finish NAME     # a merged worker: done, tab closed; a clean worktree and its branches gone
qm up note         # from any folder: the projects left without qm down
qm down            # record the state and close the project's sessions
```

**First run.** `qm up` starts the coordinator. In agterm it works in the
workspace you are in: the coordinator's tab opens right after the tab you ran
`qm up` from, and qm never creates a workspace or moves a tab; if you want a
workspace per project, make it and run `qm up` there. In tmux it opens a tmux
session named after the folder. Arguments after `--` are the coordinator's own claude
arguments (for example its permission flag); they are kept for later runs, and
a later `qm up -- ...` replaces them. With none, `up.claude_args` of the config
is used. The folder must be one Claude Code already trusts. Workers the
coordinator spawns with `qm spawn worker` are tied to the project and open
right after the coordinator's tab (in tmux, in the project's tmux session). The coordinator's plugin tells it to run `qm up done NAME`
when it accepts a worker's report as finished (in a coordinator started by
`qm up`). That also ends the sessions of the name that never ran (a launch
without an answer, then spawned again), when qm can see all running sessions.
It then closes the worker's terminal session, as `qm finish` does: only when
the tab still runs that worker, or an idle shell. A worker at work is marked
and its tab left open, and the command says so: `working`, or `waiting`, which
means its turn ended but a background task or a wakeup of its own will start it
again, so closing the tab would end that. A tab that is not closed, for any
reason, never undoes the mark and is no error. `--keep-open` marks and closes
nothing.

The scratchpad folders of the sessions the command marks done, the ones
their hooks recorded, are emptied too, once the command has closed the
worker's tab or found it gone and none of those sessions runs. The folders
themselves stay, so a session resumed later finds its own. A tab left open,
`--keep-open` or a worker with no terminal session recorded keeps what is in
them, and so does a session of an earlier worker of the name, or one the
worker handed off from. A scratchpad is also kept whole when it holds a git
repository or worktree anywhere below it (the work there may be nowhere else),
when a folder in it cannot be read, or when a session that is not being finished
has the same folder recorded too, or the records cannot all be read. Each folder
is said before it is emptied, with its size, and after; one that is left is
named with the reason, the first repository found by its place in it, and one
already empty is not spoken of. qm empties a folder only when it is
`claude-<your user id>/<a>/<b>/scratchpad` in Claude Code's temporary folder,
with no link on the way and nothing mounted inside.
The record of a folder is swept seven days after it was written, and the
session's next hook writes it again: a worker with no hook call since the
sweep keeps what is in its scratchpad.
`worker.scratch_cleanup: false` turns all of this off.

**Cleaning up a merged worker.** `qm finish NAME` does what follows a merge in
one step, and only what it can prove safe. The proof comes first: the branch
checked out in the worker's folder (for a worker spawned with `--worktree`, the
recorded branch, in the recorded worktree) has a pull request that `gh` reports
merged
(asked in the worker's own repository, whatever `GH_REPO` says), its head is
the branch's tip, and no pull request of the branch is still open. Without it
nothing changes, and qm says why. With it, qm marks the worker done (as `qm up
done`), takes the tint off its tab and closes it when it still runs the worker
or an idle shell; removes its worktree with `git worktree remove` (never
`--force`) when it has no uncommitted or untracked files, holds no other
worktree or repository, and is no running process's current folder (its
ignored files go with it, and qm names them). A worktree with a tracked file
marked assume-unchanged, or one marked skip-worktree that is there, is left:
`git status` does not show their changes. So is a locked one (`git worktree
lock`), with the lock's reason. Then it deletes the local branch only at
the merged head and when no worktree has it checked out, and the remote branch
with `git push --force-with-lease`, so only while its tip there is that head
too; and fast-forwards the main checkout when it is on the default branch with
no uncommitted changes. Each step prints one line, done or left and why, and a
step that cannot run does not stop the ones that do not depend on it; a step
that fails makes the exit status 1. It also empties the scratchpads of the
sessions it marks done, as `qm up done` does; a scratchpad that could not be
emptied is said, and leaves the exit status as it is.
`qm finish --dry-run NAME` prints each step and its proof, and changes nothing.

What an earlier version of qm, or a worker nobody finished, left behind is
listed by [`qm disk`](#what-is-left-on-disk-qm-disk);
[`qm clean`](#removing-what-is-left-qm-clean) runs `qm finish` for every worker
marked done that still has its worktree.

**The coordinator's model.** A coordinator starts on `up.coordinator_model`
and falls back to `up.coordinator_fallback`: `claude --model fable
--fallback-model opus` unless you change them. For an account without access
to the model, every turn first tries it and then runs on the fallback. This is
decided at every `qm up` that starts one: a first run, `--new`, a restore that
starts it fresh or resumes it, in a new tab or here. A resumed coordinator
gets them too, whatever model its session was saved on: a `/model` change
inside the session lasts until the next `qm up`. A `--model` among the
coordinator's own claude arguments (after `--` or in `up.claude_args`) wins
over both, and a `--fallback-model` there over the config's fallback; to keep
another model for one project, give it once (`qm up -- --model opus`, which
replaces the project's kept arguments, so repeat the others), or set `up.coordinator_model` for all. The config is
read again at each start; only a model you give in the arguments is kept with
them. With `up.coordinator_model` set to `""` a resume adds no model, and adds
the fallback only to a session qm itself started with its default model, which
qm takes to resume on that model (a `/model` change inside it is not seen, and
the fallback is left out when it is that same model). A running or adopted one gets neither. The dry run, the
plan and the start line say which model and fallback the coordinator gets and
where each comes from. Both need Claude Code 2.1.170 or later: with an older
one, or when `claude --version` does not answer, the coordinator starts
without them, and `qm up` says so. `--fallback-model` takes the place of a
`fallbackModel` in your Claude Code settings; set `up.coordinator_fallback` to
`""` to use that.

**The coordinator in this tab.** `qm up --here` starts the coordinator in the
tab you ran it from, in place of a new one: qm starts the workers first,
saves the state and prints its summary, then replaces itself with the
coordinator, so the tab ends up running it with nothing of qm left behind. In
agterm the tab stays in the workspace it is in, and is pinned; it must not
be split. In tmux the window must have that one pane, and is renamed after the
coordinator. qm records the tab only when it sees qm itself running in it, so
`qm down` closes it last. A tab another project or another session holds is never taken: the
coordinator still starts here, with no tab recorded, and a note says why
(that is also what happens in a terminal that is neither agterm nor tmux).
`--here` needs a terminal, and only goes with a run that starts a coordinator:
a first run, or a restore that resumes or restarts it; next to a coordinator
that is still running, or with `--adopt`, it is refused. Set
`up.coordinator_tab` to `here` to make it the default; `--new-tab` overrides
it for one run, and without a terminal (a script, another Claude session) the
config's `here` falls back to a new tab with a note. `--dry-run` says which
tab the coordinator would start in.

**Ending a session.** Tell the coordinator to wrap up and run `qm down`: it
writes its handoff note first, then runs `qm down --yes`, which closes the
workers' tabs and then its own.

**Later runs.** `qm up` reads its own records, Claude Code's session files and
transcripts, and git (and `gh`, when installed), shows one row per session and
asks before it starts anything (`--yes` skips the question). It needs `ps` to
tell which sessions are still running. While the session file of a running
claude process cannot be read, qm cannot tell them all: it shows the plan, but
starts nothing, and names the file and how to recover. In short, for each
session, the first row that matches wins:

| Session | What qm up does |
|---|---|
| still running | leave it alone (never a second copy of a live session) |
| worker finished (marked done, branch merged or closed, worktree gone) | skip; the plan counts such workers in one line and does not list them (`--all` lists them), and qm up logs no record of them |
| folder not trusted by Claude Code, or unknown | skip, and say what to do |
| transcript missing (or unreadable) | start fresh from the handoff note (worker) or the summary (coordinator); a worker with no handoff note is skipped |
| `--full` | resume in full |
| prompt cache still warm (last activity within 55 minutes) | resume |
| context up to 150k tokens (worker) or 200k (coordinator) | resume |
| larger context | start fresh from the handoff note or the summary; a worker with none is resumed in full |

A fresh coordinator starts from a summary qm writes: the workers, the
previous coordinator's handoff note, your last messages and the git state.
Resuming a cold session writes its whole context to the cache again, which is
why the plan shows the cost before you answer.

**Without the questions.** With `"up": {"confirm": false}` in the
[config](#configuration), `qm up` starts and `qm down` closes without asking at
a terminal, when qm runs in that terminal's foreground: the plan is printed as
before, and one line says the question was not asked. A background job is asked
as before. `qm up --adopt` and the first run that finds live sessions keep their
questions. Where there is no terminal to ask in, the two questions refuse as
before and name `--yes`: a `qm up` of a project that would start sessions, and a
`qm down` that would ask to close them, so a coordinator session's plain
`qm down` is still refused. The first `qm up` of a project starts its
coordinator without a question, as before.

**A recorded tab qm cannot check.** Under agterm `qm up` opens a new tab for a
session in place of its recorded one only when it can see that one is gone or in
use. When the tabs cannot be listed, or a window cannot be read (a closed one
included) and the tab is not among those read, that session is not started: the
tab stays recorded, the plan and the step's line say so, and the other sessions
go on. Run `qm up` again once agterm answers and lists every window (a closed
window: File > Open Window), or give the coordinator's tab up with `qm up --here`.
A call to agterm that gets no answer ends after 30 seconds, which is meant for an
agterm that hangs, not one that is slow.

**qm down.** Records each session's context and last activity in the decision
log, saves the state, then closes the workers' terminal sessions and the
coordinator's last. In agterm a recorded tab is found by its id in every
workspace of every window, so a tab you dragged to another workspace is still
closed; a tab not found while an agterm window could not be read is left alone
and recorded, and the line says why (a closed agterm window is named: reopen
it, and the next `qm down` finds the tab). In tmux a window is closed only while it
is still in the project's tmux session. `--keep-open` records and closes nothing; `--yes` skips the
question. A session you already closed by hand is not an error, a tab that
no longer runs its session and now runs something else is left open, and so is
an agterm tab split into several panes (closing it would end what runs beside
the session). Coordinators
are told not to run `qm down` themselves unless you ask.

**Adopting running sessions.** When the first `qm up` finds Claude sessions
already running in the project folder or its git worktrees, it does not start a
second coordinator. It lists them and asks which one is the coordinator and
which are workers, shows what it will record, and asks to confirm. Nothing is
restarted and nothing is typed into any session; a session you do not pick
stays yours and qm never touches it.

- `qm up --adopt` skips the questions: the coordinator is the session that runs
  the command (a coordinator can adopt itself), else the only session in the
  project root that qm did not spawn as a worker; every worker started with
  `qm spawn worker` is adopted too. `--adopt-coordinator ID` names the
  coordinator by its session id or a unique prefix.
  With nothing to adopt, `--adopt` fails; it never starts a new coordinator.
- `qm up --new` starts a new coordinator beside the running sessions and adopts
  nothing.
- With `--yes`, or without a terminal, and neither flag, qm refuses and lists
  the sessions: a script never starts a second coordinator by accident.
- The coordinator must run in the project root; a session running in a
  subfolder is listed but cannot be adopted. In agterm adoption moves no tab
  and makes no workspace: each adopted tab stays in the workspace it is in,
  and qm records it by its id, found in every agterm window (when a window
  cannot be read, a tab that is not among those read is not recorded, and a
  note says so). Sessions of several projects may share a
  workspace, and two workspaces may carry one name; the project's saved
  workspace is a label, the folder's name, as a first run saves it. In tmux
  the project's workspace is the coordinator's tmux session, which must not be
  another project's, and a worker's window is recorded only in that session.
  qm records a tab for a session only when agterm shows that session's own
  claude process in it, and never a tab a project already records for another
  session.
- A worker you started by hand keeps its own settings: on a later restore it is
  resumed with its `--model`, `--effort` and permission flags only (never more
  permission than the coordinator has: its saved arguments, lowered to the
  flags of its own process while it runs; a worker whose mode has nothing in
  common with the coordinator's, such as `plan` against `dontAsk`, is not
  started) and is never started fresh.
- Until its next restart, an adopted coordinator has no project variables in
  its environment. `qm spawn worker` run by the coordinator, or by a session
  the project already holds, finds the project from the folder (a spawn from
  any other session stays untied), `qm up done` and `qm down` find it the same
  way, and `qm up handoff`, for the coordinator only, prints where it writes
  its handoff note.
- **Later.** `qm up --adopt` on a project that already has state adds sessions
  you started by hand since: the running ones in the project's folders that the
  project does not hold (its coordinator, adopted sessions, and the workers it
  has recorded, finished ones included). It adopts workers only and restores
  nothing. In a terminal it lists them and asks which (row numbers, `a` for all
  the rows, `q` for the ones `qm spawn worker` started, empty for none), then
  asks to confirm. With `--yes`, or without a terminal, it adopts only the
  sessions a worker Record names and lists the rest as not adopted, so a script
  never takes over a session nobody named. `--adopt-coordinator`, `--new`,
  `--full` and coordinator arguments after `--` do not go with it. A plain
  `qm up` prints one line when such sessions are running, pointing at
  `qm up --adopt`.
- Two adoptions never take the same session: after the confirmation each one
  checks again, under one lock for the machine, which sessions other projects
  hold, and leaves those with a note. When the decision log cannot be
  written, an adoption saves nothing and pins no tab.

**Terminals.** In agterm, qm pins every session it starts to a plain shell on
agterm's own restore, so `qm up` is the only thing that restores a session.
After an agterm restart, `qm up` resumes each session inside the tab agterm
brought back, found by its id in whatever workspace and window it is, so tabs
keep their place; a tab that is busy with something else is left open and a
new one is opened right after the tab `qm up` runs in. It checks the tab again right before it
types, and clears the line first. qm never closes a tab by its name.

**Tabs in agterm.** A coordinator's tab is tinted `tint.coordinator` (purple, on
the icon and the name, by default) and a worker's `tint.worker` (teal, on the
icon), so they stand out in the sidebar:

- `qm spawn worker` opens its tab tinted; `--dry-run` prints it as `tint:`.
- `qm up` tints every tab it opens or reuses, the tabs `--adopt` takes in, and
  the tab `--here` starts the coordinator in. It does so once everything is
  started, in a few seconds at most; a tint that fails is one `note:` line and
  stops nothing.
- `qm watch` tints a worker it watches (icon and name) when it stopped
  (`tint.stopped`), went silent (`tint.silent`) or is gone (`tint.gone`), and
  gives the role's tint back when the worker works again or waits for its own
  background task; a worker whose state is unknown keeps its colour. Only the
  tab recorded for the worker is tinted, while agterm lists it and no other
  Claude session is in its foreground. When the watch ends, the colours stay:
  they say what was last seen. Watches that run at once follow the newest
  reading; with two `--silent` thresholds, the tab shows silent from the shorter
  one until the worker is active again. A watch that began before a `qm down`
  tints nothing after it, until the next `qm up`.
- `qm up done` (`--keep-open` too) and `qm down` take qm's tint off the tabs
  that stay open; so does `qm up` with a tab it no longer records.

qm sets or clears a tint only on a tab that has none, or
that still shows exactly what qm last set on it (remembered per agterm session
in `~/.local/state/quartermaster/tints.json`, until a year after qm last set it
or saw the tab). A tab you tinted by hand is left alone, and clearing the tint by
hand gives the tab back to qm. A string that is not a colour falls back to its
default with a `note:` line, and an agterm older than
`agtermctl session new --tint` starts the worker untinted with a `note:` line;
neither stops the launch. A value of the wrong JSON type (`"worker": false`, or
a `tint` that is not an object) fails the whole config, as for any key; `""` is
how to turn a tint off. tmux does not tint.

**A worker's context on its row.** Under the name of a worker in agterm, qm
keeps one line with its tier and the share of its compact window in use:
`opus/high · 62%`. It is dim, orange from 15 points below the worker's handoff
percent (`worker.handoff_percent`) and red from that percent on. The window is
the one qm started the worker with, the same the handoff counts by. The
worker's `context-limit` hook decides when the line is due (the colour changed,
the share moved 5 points, or 5 minutes passed, as agterm keeps no line across a
relaunch) and leaves the calls to agterm to a process of its own, which it does
not wait for and which gives up after 10 seconds. A line that did not arrive is
written at the next such change. qm writes the line only on a row with none or
with the one it wrote there last (remembered in
`~/.local/state/quartermaster/infolines/`): a line you or another tool set
stays, also one that reads the same. Should agterm take a line and that process
end before it is remembered, the line stays as it is until the row's is
cleared. The line goes with the tab. A worker started by an older qm shows the
share alone until its next start; a worker under tmux, one taken over with
`--adopt` and a coordinator get none. `worker.info_line` `false` turns it off,
and so does the `context-limit` rule set to `off`. agterm's Settings >
Interface > Session info says where the sidebar shows such lines.

**A coordinator's status.** A coordinator has `qm watch` running in the
background, and agterm's Claude Code status hook counts a background shell as
work: its row would stay active after every turn. `qm up` therefore starts and
resumes a coordinator under agterm (with `--here`, in an agterm terminal) with
`AGTERM_CLAUDE_IGNORE_SHELLS=1`, so the hook ignores background shells (a running subagent still counts) and the
row shows when it waits for you. It applies from the coordinator's next start:
one that is running, started by an older qm or taken over with
`--adopt-coordinator`, keeps its environment until then. Workers do not get
it: a worker with a background build is working. `up.ignore_shells` `false`
turns it off; a coordinator started without it has an inherited value unset.

In tmux, the project is a tmux session named after the workspace saved in its
state, with one window per Claude session (in agterm that saved name is only a
label, the workers' name prefix); outside tmux it is created detached and qm prints
the `tmux attach` line. With neither agterm nor tmux (the `launcher` setting
and `--launcher agterm|tmux` choose one), qm writes a launch script per
session and prints one line to run in a terminal of your choice; the new
session ids are saved with no terminal session, so the next `qm up` knows
them and never starts them twice.

**After a quit without qm down.** Quitting agterm ends the Claude sessions in
it (unless its live sessions are on). `qm up note` lists, from any folder, the
projects whose sessions are not running, not finished and not closed by
`qm down`: the folder, how many sessions, when they were last active and the
line that restores them. It starts nothing, reads no transcript, and prints
nothing when there is nothing to restore; twenty projects of five workers took
0.2 seconds. With a project's coordinator it counts the workers at most ("up
to"): it does not ask for their pull requests. In a project whose coordinator
is not left behind, only workers are, so it asks `gh` for their pull requests
(10 seconds at most) and leaves out those merged or closed, or that it could
not ask about. A worker whose folder qm did not record is left out too. When it
cannot tell which sessions run, it says why and lists none.

`qm up note --notify` sends the project names (no path) as one agterm
notification, and nothing when there is nothing. It is made for agterm's hook:
in `hooks.conf`,

```
on app.launched qm up note --notify
```

agterm may start commands again by itself after a launch, one pane after
another, so `--notify` first waits until no claude process has come or gone for
30 seconds (four minutes at most, then it sends nothing), and leaves out a
project whose state was saved meanwhile. When it cannot tell, it sends nothing;
only a notification that fails makes the hook fail. After that wait it also
brings the [Questions rows](#the-questions-page-in-agterm) up to date and makes
the missing ones. `qm init` offers to add
that line, marked as its own, when agterm is the launcher, runs, and knows
`app.launched`; a `hooks.conf` that is a symbolic link or cannot be written is
left alone, and `qm init --undo` removes exactly that line. After qm was
installed another way, `qm init` offers to point its line at the new one.

**State.** One file per project, `~/.local/state/quartermaster/projects/<id>.json`
(mode 0600), with a lock file next to it: a second `qm up`, `qm up done` or
`qm down` for the same project fails at once. The file holds no worker list;
workers come from the decision log. `qm up` and `qm down` never write Claude
Code's own files. While `qm spawn worker` starts a worker, the worker is
reserved in `~/.local/state/quartermaster/spawning/`, so no adoption takes it
before its Record is logged; a spawn waits for no `qm up`, and what a spawn
that stopped in the middle left there, the next `qm up` logs.

### What is left on disk: qm disk

```sh
qm disk            # what this project's sessions left on disk
qm disk --all      # what those of every recorded project left
```

It is a report: it removes nothing and writes nothing, and git runs without
the locks, the filesystem monitor and the fetches it may otherwise start by
itself. The project is the one `qm finish` would act in (`QM_PROJECT_ID`'s,
else that of the current folder), and the first line names it. Each line has a
size, an age (the last write to anything in it) and what is to be said of it:

- **Extra worktrees** of the project's repository and of those its workers'
  recorded folders lie in. A repository is looked at when its own list of
  worktrees holds the folder. A worktree is "merged and clean" by the proof `qm
  finish` asks for (a merged pull request at the branch's tip, no open one,
  nothing uncommitted, no change `git status` does not show, not locked, no
  process in it). The line has the command that removes it: `qm finish NAME`
  when `qm finish` would take this very folder for that name, else `git worktree
  remove`, which git refuses when the worktree is not clean. A path that cannot be shown safely (a tab or a backslash in it, say)
  gets no command. Under `--all`, a worktree of another project says to run `qm
  disk` there, which names the command. Of any other worktree the line says why
  not: uncommitted files, commits without a merged pull request, an open pull
  request, a process in it, a lock, no branch.
- **Worktree entries whose folder is gone**, one line for each repository: that
  `qm clean --yes` prunes them (`qm clean --all --yes` for a repository of
  another project), or why the prune stays yours to run. `qm disk` runs no prune.
- **Recorded scratchpads** of the project's workers, with the worker's state.
  `qm up done` and `qm finish` empty the one of the worker they finish.
- **Scratchpad folders qm has no record of**, in Claude Code's temporary folder:
  their number, their size and the five largest, for all projects. Claude
  Code's own `cleanupPeriodDays` setting is what bounds them.
- **Review folders** (`~/.local/state/quartermaster/reviews`): how many, how
  large, and how much of it was last written more than 30 days ago.
- **Handoff notes**: their size. A link among them counts as the link itself.

With `--all`, a project whose folder is gone is named as such, and its workers'
worktrees are not looked at. Sizes are those `du` reports: the blocks on disk,
a file with several names in one folder once. Each folder is counted in one
line only: a folder with a line of its own is left out of the one it is in. A
clone on APFS shares its blocks with the original and counts in full, so its
removal frees less. The sizes come from walking the folders, which can take a
minute; each part is printed as soon as it is measured.

### Removing what is left: qm clean

```sh
qm clean                 # what would go, in this project; removes nothing
qm clean --yes           # remove it, and prune the entries of gone worktrees
qm clean --all [--yes]   # the same in every recorded project
```

`qm clean --yes` runs `qm finish NAME` for each worker it takes, removes the
folders of old reviews, and runs `git worktree prune` for the worktree entries
whose folder is gone. Without `--yes` it runs `qm finish --dry-run NAME` for
the same workers: that removes nothing, but runs git as `qm finish --dry-run`
does, so it is not the write-free report `qm disk` is. Nothing else is removed.
The project is the one `qm finish` would act in, and the first line names it.

- **Workers.** It takes a worker that is marked done, does not run, and still
  has its worktree. What then happens is what `qm finish` does for it, on the
  same proof and with the same lines: a tab that is still open is closed, the
  worktree, the local and the remote branch go, its scratchpad is emptied (not
  when no tab is recorded for it any more, as after a plain `qm up done`), and
  the main checkout is fast-forwarded. As with `qm finish`, a worktree left for
  an uncommitted file does not keep the remote branch or the scratchpad of a
  merged worker. `qm clean` itself marks nobody: when `qm finish` would mark a
  session that is not marked done, or the newest worker of the name is another
  session than the one `qm clean` looked at, nothing is changed.
- **Review folders.** The folder of a review of the project that has ended,
  done or failed, goes when it was last written more than `clean.reviews_days`
  days ago (30 by default, `0` keeps all). A review that runs stays, and one
  whose status or job file cannot be read, whose job file is of another review,
  or whose job names no project. With `--all`, every old review that has ended
  goes, whatever project its job names, one whose folder is gone or none
  included. `qm spawn review --status ID` no longer finds a removed review.
- **Worktree entries whose folder is gone.** In each repository it looked at,
  after the workers, `qm clean --yes` runs `git worktree prune` and says which
  entries went; without `--yes` it names them and runs no prune. `qm finish`
  does not prune. The prune takes all of a repository's entries at once, so all
  of them are left, with the reason, when it could lose something:
  - git calls an entry prunable whose folder is there;
  - an entry's folder was under `/Volumes/`, `/media/`, `/mnt/` or
    `/run/media/`, where the disk may only be disconnected;
  - an entry is on no branch, and no branch, remote branch or tag contains its
    commit;
  - the folder git keeps for an entry holds submodule repositories (`modules/`),
    which the prune would delete with any commit only they have, or that folder
    cannot be found or read;
  - an entry's index has staged changes, or cannot be compared with its commit;
  - an entry is in the middle of a rebase, a merge or a cherry-pick, holds the
    changes a merge stashed, or has refs of its own (`refs/worktree/`, a
    bisect's);
  - git keeps a folder it does not list, or two for one worktree.

  Known limits: the HEAD log of a gone worktree goes with its entry, and with it
  the record of commits an amend or a rebase left behind; so do its own config
  and sparse-checkout patterns, and the record of resolved conflicts in its
  index. What changes between `qm clean`'s last look and git's prune is not seen:
  a disk disconnected then, say, is pruned with the rest. When git says anything
  while it prunes, the run exits with 1.

  An entry git has locked is not one git prunes, and stays.

The rest is listed as left, with the reason: the worktree of a worker that is
not marked done or still runs, with its `qm finish NAME`; a worktree no worker
of qm owns, with the git command when it is merged and clean. Other scratchpads
are not listed here, but by `qm disk`; what `qm finish` does with a worker's own
is said under [Projects](#projects-qm-up-and-qm-down). Handoff notes are not
touched. A project whose folder is gone is skipped; without `--all` its review
folders stay too.

The total is about what the worktrees and review folders that went took, as
measured before; scratchpads and pruned entries are not in it. The exit status is 1 when a step of
`qm finish` failed after its proof, when a worker was not marked done after all
or is another session now, when a review folder that was to go stayed, or when
a prune failed or left an entry it was to take. A worker with no proof, an
unmerged one say, is a line and leaves it at 0, unlike with `qm finish`. One
worker being started whose reservation cannot be read keeps every worktree,
since `qm finish` stops at it.

It may free little at first. On the machine it was measured on, most worktrees
held work that was not merged, and most scratchpads had no record. It earns its
keep as workers are started with `--worktree` and finished through qm.

### One project in the sidebar: qm focus

With agterm 0.49 or later, `qm focus` shows only one project's sessions in the
sidebar, whatever workspaces they are in: the coordinator's tab and the tabs of
the workers not marked done. `qm focus --off` returns to the workspace tree. To
bind both to keys, add this to `~/.config/agterm/keymap.conf`:

```
command "qm: this project" ctrl+a>p --error-hud cd "$AGT_SESSION_PWD" && qm focus
command "qm: all sessions" ctrl+a>shift+p --error-hud qm focus --off
```

qm keeps the list by itself, as an agterm sidebar projection named
`qm: <project>`: after `qm up`, `qm spawn worker`, `qm up done` and
`qm finish`, and at each check of `qm watch`; `qm down` deletes it. It never
shows it: nothing changes on screen until you run `qm focus`, and no tab is
moved. A sidebar that shows the list updates in place. A list under that name
is qm's: qm replaces and deletes it, whoever set it. A renamed project's old
list stays until its window closes, and a check of `qm watch` that runs while
`qm down` does may set the list again.

The list is per window, in the window that holds the coordinator's tab: a
worker's tab in another window is not in it, and `qm focus` in another window
says so. There is no list while the coordinator's tab is not open. agterm
forgets a list when its window closes; the next of those commands, or
`qm focus`, makes it again.

`"up": {"projection": false}` in the [config](#configuration) switches it off:
qm no longer asks agterm about lists, so a list already set stays until its
window closes. To delete it before that (add `--window ID` for a window that is
not the frontmost one):

```
agtermctl sidebar projection delete "qm: <project>"
```

## Watching workers: qm watch

A worker that ends its turn without a message (it handed off at its context
limit, asked a question, crashed) leaves the coordinator waiting. `qm watch`
ends when that happens, so a coordinator runs it in the background and its
exit wakes it; the `qm-coordinator` spawning skill says to, and
`qm spawn worker` prints `watch it: qm watch` after each launch.

The workers are those of the project the working folder belongs to (found
the way `qm up done` finds it): the ones `qm up` would restore, without the
ones marked done or replaced. Each has a state:

| State | When |
|---|---|
| `gone` | no live Claude process runs its session (a worker spawned less than 2 minutes ago counts as `working` until its process shows) |
| `stopped` | its turn ended (the `turn-stop` hook of this very process recorded it) with nothing pending |
| `silent` | the process lives, but nothing was written to its transcript, or its sub-agents' transcripts, for `watch.silent_minutes` (10) or longer; a long tool call looks the same, and so does a worker interrupted with Esc (an interrupt fires no stop hook) |
| `waiting` | its turn ended while a background task of its own runs or a wakeup is scheduled, so it resumes by itself; never `silent`, and not reported until it has waited `watch.waiting_minutes` (60) |
| `long-wait` | a `waiting` worker that has waited `watch.waiting_minutes` (60; `0` for no bound) or longer, counted from the later of its turn's end and its last write: a task that hangs, or a worker that finished but left a dev server running. It is reported once, as `NAME waited N min on its own task`, which says the worker is waiting, not silent; it is still waiting, and the tab gets the tint a silent worker gets. Claude Code's hooks record no start for a worker a background task woke, so such a worker that then hangs is told apart from a waiting one only by the wait's bound; with `0` it is never reported |
| `working` | otherwise |
| `unknown` | the process list could not be read |

A worker without the `qm-worker` plugin (adopted, started by hand) has no turn
hooks, so it is never `stopped`, `waiting` or `long-wait`: it goes from `working` to `silent`. After
`/clear` or a compaction a worker's process runs a new session id; qm follows
it through Claude Code's PID file. With a Claude Code too old to list
background tasks in its Stop hook, a worker is never `waiting`: it shows
`stopped`.

`qm status` lists them after its other sections:

```
Workers (<project id>):
  NAME           STATE     SINCE  CONTEXT  MODEL        FOLDER
  later-adopt-2  working   20s    95k      sonnet/high  .claude/worktrees/later-adopt
  watch          stopped   12m    180k     opus/high    .claude/worktrees/watch
    handoff note: ~/.local/state/quartermaster/handoff/<project id>/watch.md
```

`qm watch` prints the same table, then checks every 15 seconds (`--interval`)
and exits 0 at the first check where it reported a watched worker that is
`stopped`, `silent`, `long-wait` or `gone`, with one line per worker it reported (an event
another watch reported first is that watch's; this one keeps waiting); your
`notify` command gets the worker's name and state, without paths:

```
watch stopped 12s ago; handoff note: ~/.local/state/quartermaster/handoff/<project id>/watch.md
later-adopt-2 silent for 10 min
alpha waited 65 min on its own task
```

Each stop, silence, long wait and disappearance is reported once, by the first watch that
sees it, even one that happened before the watch started; a later watch lists
it as `(reported)` and does not wait for a reported `stopped` or `gone` worker
until it works again; a reported `silent` or `long-wait` one it still waits for, since it
lives and can stop (qm keeps these marks in
`~/.local/state/quartermaster/watch/`). While a watch runs it also holds a record of
itself, `~/.local/state/quartermaster/watch/running/<project id>/<id>.json`, with
its process id and the names it watches (none: every worker), under an advisory lock that
lasts as long as the watch: a watch that is killed or crashes frees its lock
at once, so the [`watch-gate`](#the-plugins-rules) hook never takes a dead watch for a running one
(it removes the leftover file). Keep one watch per project (overlapping
ones can report one stop twice, never lose one); restart it after dealing with
what it reported or checked in. Without names it watches every worker;
with names, only those. With names, a worker already reported `stopped` is waited for, up to `--wait-start` (default 2 minutes, `0` to not wait; `--timeout` still caps it), to work again, then watched as usual; if it does not, the watch says so and exits: use it after a message to a stopped worker when no other watch of the project runs. `--silent` overrides the threshold for one run, and
`--timeout` gives up after a while, exiting 0: it is one deadline for the
whole watch, the marks lock and the notifier included. It runs no daemon and
types into no session.

While workers work, nothing stops, and the coordinator would hear nothing for
hours. So when `watch.checkin_minutes` (15; `--checkin DURATION` for one
watch, `0` for none) pass with no event, and a worker is `working`,
`waiting`, `long-wait` or `silent` and already reported, the watch prints a check-in and
exits 0, which wakes the coordinator like an event. It is no event: it marks
nothing, tells no notifier and changes no tab's tint. The time is the watch's
own, counted from its start (nothing is kept between watches), and `--timeout`
still caps it. A watch with nothing but stopped, reported workers still ends
with `no worker left to wait for`. The heading says it is a check-in; each
unfinished worker has one line, from what qm already has on disk (no network,
no `gh`):

```
qm watch: check-in after 15m, not an event (nothing stopped, went silent, waited too long or went away); 2 workers unfinished
  NAME   STATE        AGE  LAST WRITE  CONTEXT  DOING
  alpha  working      46m  8s          95k      Bash go test -run TestWatch
  beta   waiting 12m  2h   9m          180k     Read state.go
```

`AGE` is the time since the worker was spawned, `LAST WRITE` the time since its
transcript (or a sub-agent's) was last written to, `waiting` adds how long the
worker has waited, and `DOING` is the worker's last tool call read from the
tail of its transcript: the tool's name and a short target (the first words of
a command, with the value after any `=` left out; a file's name; a pattern; a
URL without its credentials and query), on one line without control
characters, cut to 40 characters. `LAST WRITE` is empty for a worker whose
transcript qm cannot find yet. A check-in waits for nothing: if a poll takes
longer than the check-in time, it is printed at that poll.

A worker that stopped, was reported and has stayed stopped for longer than
`watch.done_reminder_minutes` (30; `0` for none) without being marked done gets
one more line wherever the watch prints its workers: with an event, in a
check-in, and when it ends with `no worker left to wait for`:

```
qm watch: watch stopped 45m ago and is still open: `qm up done watch` closes it once its work is accepted (`qm finish watch` once its pull request is merged)
```

It is a reminder, not an event: it wakes nobody by itself, marks nothing and
makes no network or `gh` call. Run the command when the worker's work is
accepted (`qm finish` once its pull request is merged), else leave the worker
for a fix round; a worker that started again is not named.

A watch without names also waits for the project's open questions: see
[the watch waits for answers](#the-watch-waits-for-answers).

## Questions to the owner: qm ask

A coordinator's question in its tab scrolls away under its workers' messages
before the owner reads it. So a question can live in a list qm keeps, one per
project: `qm ask` files it, `qm questions` lists it, `qm answer` answers it.

The coordinator writes the question as a JSON file and runs `qm ask FILE`
(or `qm ask -` with the JSON on stdin):

```json
{
  "title": "Retry a failed import three times or five?",
  "context": "The importer gives up after one failure today; each retry waits a minute.",
  "options": [{"text": "three tries"}, {"text": "five tries"}],
  "pick": 1,
  "pick_reason": "a stuck import is noticed sooner",
  "blocks": "worker importer",
  "blocking": true,
  "visual": false,
  "link": "",
  "issue": "#12"
}
```

`title` is required and one line; `options` may be empty for a free-text
question (at most 9); `pick` is the coordinator's own choice (1-based, 0 for
none); `blocks` says what waits for the answer and `blocking` whether work is
stopped by it; `link` points at mockups or other material, and `issue` at
where the answer is recorded. Each text has a size limit; a question over one
is refused, naming the field.

Before it is stored, the [`ask-gate`](#the-plugins-rules)'s three judgments run
over the title, the context and the options, through the privacy gate first:
a question answerable from its context, cheap to undo and not a product
ruling is refused with "Decide this yourself...", and `qm ask` exits 1. A
question about how something looks needs mockups first: `"visual": true`
without a `link` is refused, and when Jev is on, a question not marked visual
and without a link is asked one more judgment, whether the choice is about
looks; a yes refuses it the same way, an uncertain answer lets it through.
Without Jev there is no gate and the question is stored; a failing Jev call is
logged and lets the question through, and so does a text the privacy gate
keeps on this machine. `qm ask` follows the `ask-gate` rule's switch: `off`
runs no judgment, `note` runs them and logs what they would have refused
without refusing (a visual question without a link is refused either way).

```
$ qm ask question.json
filed question 0tbxk2a: Retry a failed import three times or five?
the owner sees it in qm questions, and answers with qm answer 0tbxk2a
$ qm questions
0tbxk2a      3m blocking  Retry a failed import three times or five?
$ qm answer 0tbxk2a --choice 1 --note "and log each retry"
answered question 0tbxk2a (Retry a failed import three times or five?): 1. three tries
note: and log each retry
```

`qm questions` lists the open questions, blocking first, then oldest first;
`--all` adds the answered and withdrawn ones, `--json` prints the stored
objects, and `qm questions ID` prints one in full. `qm answer ID` takes
`--choice N` (an option's number), `--note TEXT`, or both; a question without
options takes a note alone, and a note alone on a question with options is
your own answer, none of the options (`answered ... with your own answer`). A question that no longer matters is withdrawn
with `qm questions withdraw ID --why TEXT`. An answered or withdrawn question
cannot be answered again. The project is found as `qm up done` finds it.

Each question is a file, `~/.local/state/quartermaster/questions/<project
id>/<id>.json` (mode 0600 in 0700 folders), written whole under a lock, so two
writers never lose or half-write one. The id is the filing second in base 36,
with a suffix when two share a second, so ids sort by time. The decision log
records each filing (with the gate's three answers, or that it was off),
each refusal, each answer (the seconds it took, and whether it took the
coordinator's pick) and each withdrawal, by id and without the question's
text. The restart summary `qm up` writes for a fresh coordinator lists the
open questions, so they survive a restart. `qm status` adds a line when the
project has open questions:

```
Questions: 2 open, 1 blocking, 1 in discussion (qm questions lists them)
```

"open" there counts the questions that wait for you; the last part, only
when there is one, counts those [set aside to
discuss](#a-question-set-aside-to-discuss), and the blocking count is of the
ones that wait.

### A question set aside to discuss

Some questions need a talk, not a click. `qm questions discuss ID [--note
TEXT]` (or `D`, "Discuss instead", on [the page](#the-questions-page-in-agterm))
sets an open question aside: it stays open, with a record of when, your note
and where you set it aside, and moves under "In discussion", after the
others, in `qm questions` (marked `discuss`), on the page and in every count.
Setting it aside again keeps the first moment and takes the newer note. The
[watch](#the-watch-waits-for-answers) tells the coordinator once, and it
brings the question to the conversation: the context, the options, its pick
and why, and an answer to what your note asks, naming the id. When you rule
there, the coordinator records your ruling with its own command:

```
$ qm questions settle 0tbxk2a --choice 2 --note "five tries, the owner said: imports are rare"
settled question 0tbxk2a (Retry a failed import three times or five?): 2. five tries
note: five tries, the owner said: imports are rare
```

`settle` works only on a question in discussion (any other is answered with
`qm answer`); `--note` is required, the ruling in your words or a faithful
summary, and the answer is stored with `via` `conversation`. No watch reports
it back to the coordinator, which wrote it. You can also answer a question in
discussion on the page or with `qm answer` at any time, and the watch reports
that as any answer; withdrawing works as on any open question.
`qm questions ID` prints `in discussion since ...` and your note.

### The watch waits for answers

Nothing else tells an idle or busy coordinator that the owner answered. So
`qm watch` without names counts an open question like a working worker: it
waits for its answer, and when one is answered in the store (by `qm answer`)
it prints it and exits 0, which wakes the coordinator; your `notify` command
gets the id alone (`question 0tbxk2a answered`), since a question's text may
hold what the privacy gate keeps on this machine:

```
question 0tbxk2a answered: Retry a failed import three times or five?
  choice: 1. three tries
  note: and log each retry
  blocked: worker importer
  issue: #12
```

The text is the stored question's, without control characters; a question
without options shows `choice: none, a note only`, and your own answer to a
question with options (a note and none of them) shows `choice: none of the
options; the owner wrote their own answer`, then the note. An answer the
coordinator recorded with `qm questions settle` is never reported.

A question you [set aside to discuss](#a-question-set-aside-to-discuss) is an
event too, reported once (its mark kept beside the answers'), and the notifier
gets the id alone (`question 0tbxk2a set aside to discuss`):

```
question 0tbxk2a set aside to discuss: Retry a failed import three times or five?
  note: what does a retry cost?
  blocks: worker importer
  issue: #12
  to do: bring this question to the conversation now, in full, and record the owner's ruling with qm questions settle 0tbxk2a --note TEXT [--choice N]
```

The question stays open, so the watch still waits for its answer; every line
that counts questions names the ones in discussion apart from those that wait
for you, and a blocking question in discussion is named as in discussion. Several answers found at one check are printed together, and with the
events of workers found at the same check. Each answer is reported once, by
the first watch that sees it, the same way a stop is (its mark is kept in
`~/.local/state/quartermaster/watch/<project id>.answers.json`, beside the
workers' marks): one given while no watch ran is reported by the next watch,
and an answer already reported is not listed again. A withdrawn
question is no event: the watch stops waiting for it.

With open questions and no unfinished worker the watch does not end with `no
worker to wait for`; it says what it waits for, and has no check-in (a
check-in is about workers), so it runs until an answer, a withdrawal, a new
worker's event, or `--timeout`:

```
qm watch: no worker to wait for; waiting for the answer to 1 open question (1 blocking)
```

With workers, the start of the watch and each check-in add one line that
counts the open questions and names the blocking ones:

```
qm watch: 3 open questions, 2 blocking: 0tbxk2a (Retry a failed import three times…), 0tbxk9c (Which colour for the row)
qm watch: 1 open question, none blocking; 1 in discussion: 0tbxk2a (Retry a failed import three times…)
```

With neither workers nor open questions it ends as before; when the last one
was withdrawn during the watch it says `no worker or open question left to
wait for`. The folder is read off the watch's own loop and waited for at
most 2 seconds a check, one reading at a time: a watch with no worker whose
first reading has not come yet says `waiting for the question folder to be
read` and keeps checking. A folder that cannot be read is noted once and the
last reading stands for it; a question file that cannot be read keeps its
last known state, so the watch neither stalls on a slow folder nor drops an
open question. `qm status` adds a note when some question files could not
be read. A watch with names (`qm watch NAME`) is about those workers
only and waits for no question. At the end of the coordinator's turn the
[`watch-gate`](#the-plugins-rules) refuses the stop once while questions are
open and no watch of the whole project runs, as it does for unwatched
workers.

### Which questions go to the list

Not every question needs the list. A question asked in a turn you started stays
in the conversation: you are there, and the next message is yours. One asked in
a turn that a worker's message or a background task's notice started goes to
the list, because that is the one that gets buried: on the author's sessions,
of 809 questions a coordinator left on screen, 516 had at least one machine
turn on top before the owner next wrote. The [`question-list`](#the-plugins-rules)
rule enforces it, with a switch of its own (`question-list` in `rules`, `on`,
`note` or `off`), apart from the `ask-gate`'s, so turning one off keeps the
other. A quiet worker's question goes to its coordinator, as before; a worker
you asked for files its own (see below).

The coordinator's `spawning` skill (rule 10) says how to write the file: a
title, the context, the options, its own pick and the reason, what the answer
blocks, `blocking` only when work is stopped, and a link to mockups with three
options for a question about looks. It carries on with whatever does not
depend on the answer meanwhile, withdraws a question that no longer matters
(`qm questions withdraw`), and records an answer on its issue. Until the watch
reports them, answers show in `qm questions --all`.

### Questions from an attended worker

A worker you asked for (attended: started with `--attended`, or with
`worker.quiet` false; `qm status` marks it) puts its questions to you on the
same list, under the same rule and gate as the coordinator: a question in a
turn you started in its tab stays in its conversation; one in any other turn
(its brief, a message from the coordinator, a task's notice) goes to the
list. qm starts such a worker with `QM_ATTENDED=1`, its hooks run the
`ask-gate` and `question-list` rules, and `qm ask` records its session name
as the question's `asker`. The page (in the row's metadata and under the
selected question), `qm questions`, `qm questions ID` and the coordinator's
restart summary say `asked by` it; the coordinator's own questions say
nothing, and so does every question filed before 0.7.0.

The answer goes back to the worker that asked, not to the coordinator. After
filing, the worker runs `qm questions wait` in the background: it takes the
page's answers from the coordinator pane's mailbox (as the watch does), and
ends with the first answer to one of its questions, in the watch's form, or
the first it was set aside to discuss; its end wakes the worker. Each is told
once: the wait claims it in `.told.json` in the project's questions folder
first. A question set aside is discussed in the worker's conversation and
settled there with `qm questions settle`. The worker's
[`wait-gate`](#the-plugins-rules) refuses its stop once while a question of
its is open and no wait runs. The coordinator's watch neither ends on such an
answer nor reports it as the coordinator's; once the worker was told, it
prints the ruling once, without a notice and without ending, for the
coordinator to know:

```
question 0tbxk2a of api-worker answered: Retry a failed import three times or five?
  choice: 1. three tries
  told: api-worker, which acts on it; nothing for you to do
```

A question is the worker's while its wait runs (and the worker is not gone)
or it is in a turn, working or silent in a long call (its stop gate then
starts the wait). When neither holds (the worker ended or stopped, or was
resumed idle after a restart) and the worker was not told yet, the
coordinator's watch reports the answer or the set-aside as the coordinator's
own, with `asker: api-worker no longer waits for it; the question is yours`,
claiming it told first (`.told.json` records who claimed each mark), so a
wait started later does not repeat it, and a claim cut short is reported by
the next look. A set-aside the worker was told stays in its conversation
while the worker lives, stopped included (you may be talking to it), and
becomes the coordinator's once the worker is gone. A turn woken by a
background task's end is not recorded as a turn, so an answer that comes
in such a turn, with no wait running, goes to the coordinator. If `.told.json` is damaged, the marks read are none and a reset floor is kept, so a mark lost to the damage is not told again. The reset costs one thing: an answer given before it and not yet told is never told, so the call that sets the damaged file aside (`qm questions wait` or the watch) prints one stderr line, once, saying the marks started again, where the damaged file was kept, and to check `qm questions --all`. A worker
that hands off names its open questions in its handoff note; a successor
started under the same name takes them over with its own wait.

A quiet worker is unchanged: it asks the coordinator by message, and `qm ask`
refuses it ("ask the coordinator by message"). In any session qm started,
`qm answer` and `qm questions discuss` are refused (they are yours), and an
attended worker settles or withdraws only its own questions.

A wait whose worker session ended (`CLAUDE_PID`, else its `claude` ancestor,
is gone: a crash, a tab closed) ends without telling anyone, so the watch
takes its questions over (with no session found at all, the wait says so on stderr and cannot notice an end); a second wait for the same worker is refused while
one runs. The coordinator decides what
it can and files the rest, which keeps the list to what is yours to rule on.

### The Questions page in agterm

Where the coordinator runs in agterm (started or adopted by `qm up`), the
list is also a page: while a question is open, a **Questions** row sits under
the coordinator's row in agterm's sidebar, its info line saying how many are
open (`2 open, 1 blocking`, and `, 1 in discussion` when one is set aside;
`none open, 1 in discussion` keeps the row). It is marked as needing attention only while a
blocking question is open, and a blocking question sends one agterm
notification when it is filed; the others only raise the count. When no
question is open the row is closed. qm makes, reloads or closes the row after
every change to the list (`qm ask`, `qm answer`, a withdrawal, an answer from
the page). qm never selects the row or takes the keyboard (with agterm's
Auto-follow setting on, agterm itself moves an idle window to a row that needs
attention, as it does for any session), and a failure to reach agterm is one
line on stderr: it never fails the command.

The page is keyboard first: arrows or J/K between questions, a digit or
left/right to choose, Enter to answer (with nothing chosen it accepts the
coordinator's pick, and the button says so), N for a note, O to open a link,
`/` to filter, Esc to leave a field. A question with options has a last one,
"My own answer" (key `0`): it opens the field, the button reads "Write your
answer" until there is text, then "Send my answer", and it is sent as your own
answer, never with the coordinator's pick; text typed stays when you choose
another option, as its note. `D` ("Discuss instead") sets the question
[aside to discuss](#a-question-set-aside-to-discuss), with the text in the
field as its note, and selects the next open question; the question moves
under "In discussion" (a hollow ring, "in the conversation") until it is
answered, here or in the conversation. Selected, it shows since when and your
note, and can be answered as any other. It takes its colours from agterm's theme.
What you chose or typed survives qm reloading the page: it is kept in the
page's own storage, which agterm gives a page only when it is opened with a
folder. agterm lets the page read that folder, so the page has one of its own,
holding the page alone: `page/questions.html` in the project's questions
folder. If an answer cannot be
sent, the line under the button gives the `qm answer` command that does the
same (`qm questions discuss` for a question set aside).

The page sends an answer, or a question set aside (a message of a second
kind, `qm-discuss`, read as strictly), as agterm mail to the coordinator's pane;
`qm questions collect` takes it, checks it (a question of this project that
is open, a choice among its options, a note within its limit) and answers
through the store, as `qm answer` does but with `via` `page`. A message that is
not a valid answer (another project's, a question that is not open, a choice
or a note that does not fit) is dropped, and the count said; one the store
cannot take right now stays in the mailbox for the next collect. An answer the
page sent and qm did not take shows again as open on the page, with the line
that says so. Any local program can leave
such mail, as it can write qm's state folder. `qm init` offers the agterm
hook that runs it as soon as mail arrives, beside its launch hook:

```
on message ~/.local/bin/qm questions collect --hook # added by qm init
```

`--hook` acts only for a coordinator's tab, and never fails. Without the hook,
the project's `qm watch` takes the page's answers at each look (within its
two-second bound for the questions, never failing or slowing it), or run
`qm questions collect` in the project.

The same page opens as a floating panel on the session you are in with
`qm questions --panel`; the project is that session's folder. Bind it in
agterm's `keymap.conf` (qm does not edit it), then `agtermctl keymap reload`:

```
command "Questions" cmd+shift+q ~/.local/bin/qm questions --panel
```

agterm restores its page rows when it relaunches. The launch hook's
`qm up note --notify` then brings every row up to date and makes the missing
ones (`qm questions rows` does it by hand); qm finds its row by its page file,
so a restored row is reused, never doubled. A mailbox read returns the oldest 32
messages and qm leaves mail of other kinds in place, so 32 or more such
messages ahead of the page's answers would hide them until that mail is
cleared. `qm questions collect` then says so and does not count the mailbox as
read, so the page keeps showing what it sent as sent. Without
agterm none of this runs, and `qm questions` in a terminal is the whole
interface.

### Every project in the sidebar: qm panel

With agterm 0.48 or later, `qm panel` docks a page at the bottom of the sidebar
of every open window, and `qm panel --off` closes it. It shows every project on
this machine whose coordinator runs, not only this folder's:

- on the first line, how many questions wait for you and how many of them block
  work, and when the page was written; a click opens the Questions row;
- for each project, its workers not marked done: a mark for the state (as
  `qm watch` tells it: working, waiting, long-wait, silent, stopped, gone), the
  name, the model, the effort, and how much of its compact window is in use,
  bold from 70%. A click selects that session.

A question's text is not on it: `qm questions --panel` opens the Questions page
itself, for one project, as a floating page.

qm looks again after `qm up`, `qm up done`, `qm down`, `qm finish`,
`qm spawn worker` and every change to a question, and at the checks of
`qm watch`: in the background, so no command waits for it, and at most once in
15 seconds. A changed page is shown once the last one stood for 30 seconds, and
an unchanged one is written again after 5 minutes. So while a watch runs, a
change is on the page in under a minute; when nothing of qm runs, the page stays
as it was, and the time on its first line says how old it is.

A worker whose tab is gone has a line that is no button. When a project's, a
worker's or a question's file, or the decision log, cannot be read, the rest is
still shown, with "N unreadable" at the end; the workers that only the log knows
are then missing.

A window has room for one docked page. `qm panel` replaces another one; after
that qm only reloads or closes its own, and a page of yours docked there later
is left alone. agterm brings the panel back with its window; run `qm panel`
again for a window opened later.

## Problems with a task: qm problem

A worker that finds its task or environment broken (a file the brief names is
missing, a tool fails without an error, a credential does not work, the brief
contradicts the code) records it, once, with one command:

```
qm problem "gh pr create fails without an error and opens no pull request"
```

The text names what is broken, on one line of at most 500 characters, with no
secret value and no file contents: it goes to the decision log, a record of
kind `problem`, always a `task` problem, with the time, the repository and
branch, the `qm up` project (`QM_PROJECT_ID`, else the folder's) and the
session's name (`QM_SESSION_NAME`).
`qm problem` always answers with the same line: the
problem is recorded; go on with the work that does not need what is broken, and
message the coordinator only when you are blocked. Any session of a project
can run it, the coordinator too.

These reports are the evidence for what to fix in qm and in the briefs; a
message to the coordinator alone is lost when its session ends. A reviewer
reports the same in the `problems` of its findings (see [Reviews](#reviews)),
each marked `task` or `environment`, and the review job logs each one as a
`problem` record with type `review`, the review's id as its name, its kind
(`problem_kind`) and, for an `environment` problem, its `cause`.

[`qm watch`](#watching-workers-qm-watch) reports each new `task` problem of the
project once, like a worker's stop: `NAME reported a problem: TEXT`, or
`review ID on branch BRANCH reported a problem: TEXT` for a reviewer's. The
notifier gets the line without the text. A restarted watch does not report it
again; the marks are kept with the answers'. A watch with names reports only
its workers' problems. An `environment` problem wakes nobody: the output of
`qm spawn review` says it with the review's result. A record from before qm
kept the kind is not reported either, so the first watch after an upgrade
brings up no old problem as a new one.
[`qm report`](#the-report-qm-report) shows the problems of its days, by kind.

## The report: qm report

`qm report` reads your decision log and Claude Code's transcripts, and asks `gh`
about each pull request it finds, so a long log takes a few minutes. It prints
the workers by tier and one by one, the coordinator sessions, the guard
rules that were softened, and how often the guards that soften fired.
`--since DAY` limits the period's tables to the decisions on or after that
day. `--baseline` first prints medians per task type from the worker transcripts
that started before `--before` (default: the day of your first decision record),
then flags each worker below opus/high that had more review rounds, or more P1
and P2 findings, than that; it can use decision records and transcripts from
before `--since`.

**A worker counts once.** When `qm up` restores or replaces a worker, it starts a
fresh Claude session that carries the worker's decision; a resume goes on in
the same session. Both stay one worker in the tier, `WORKERS` and `OVERRIDES`
tables and in the baseline's P1+P2 medians: its tier and row are those of its
first decision, and its cost, compactions and pull requests are those of all
its sessions added up (a resumed session is measured once), its peak context
the highest of them, and its reviews are its own whichever session they
followed. A later session with no transcript (a start `qm up` logged that never
ran) leaves the worker's figures as they are, and the report notes how many
there are. With `--since`, a worker belongs to the day of its first decision:
one decided before that day is left out, sessions `qm up` started for it later
included. The baseline's other medians are per transcript, and count each
session.

**Which worker a review belongs to.** `ROUNDS` is the highest round number
among a worker's reviews, and `P1+P2` adds their findings up. A review counts
for one worker, by the first of these that applies:

1. the session that ran it is a worker's session;
2. it is the latest worker on the review's branch when the review began. A
   review with no recorded branch, or of a range that ends off the checkout's
   branch (`--diff main..other`), is placed by step 1 only; the round limit
   still counts it for the checkout's branch.

A review neither places is not linked, and a line under `WORKERS` says how many
reviews of the period are linked and how many are not. A review record also
holds the address of the pull request under review, but that places no review
yet: qm has no exact evidence of which worker opened a pull request.

The evidence is exact, or counted as not recorded:

- **The session that ran a review**, and the one that spawned a worker, is
  recorded only when the session file of the `claude` process above `qm`
  (`sessions/<pid>.json`, no other) names it and `CLAUDE_PID` and
  `CLAUDE_CODE_SESSION_ID`, when set, agree.
- **That a worker's session ran**, so a restored worker can take its branch
  over, is told only by the transcript of the session its record names; one
  found by the session's name is measured only.
- **When a review began** is when `qm spawn review` was called, which it
  records. An older record of it holds its run id, in whole seconds. A review
  run through the Agent tool is logged when the Agent call returns, and that
  time is used.

A review record of an older version names no session, so only the branch can
place it: a worker spawned on `main` that made its branch later gets none of
them. With `--project`, the baseline's `P1+P2` medians take only the workers
whose transcript is in those projects.

**Coordinator sessions.** A session is listed when qm's own records name it: `qm
up` logged it as a project's coordinator, or it ran `qm spawn worker`. It must
have replied in the reported period and not be a worker itself, so no cost
counts twice; its cost is that of the whole session. A session with a worker
record is never listed, also when it was a worker before the period and `qm up`
adopted it as a coordinator later: its cost in the period is then in neither
table. Worker records of older versions do not name the session that spawned
them, and neither does one whose session could not be told: a line under the
table counts such workers. A coordinator outside `qm up` that spawned only
those is not listed.

**Guard counts.** The `GUARD COUNTS` section says, for `read-budget` and
`raw-launch-gate`, how many calls each denied, how many it only noted (in note
mode, or once softened), how often it softened, and in how many sessions. The
decision log keeps one record per denial or note, with the rule and nothing of
the session's text. `no data` means nothing is recorded: a rule that never
fired in those days, or denials and notes from before qm logged them, when only
the softenings were kept. When the days mix both, a line under the table says
how many softenings have no denials logged behind them (a softening follows
three denials of its rule in its session): those predate the logging, so the
denials and notes are a lower bound for those days.

**Problems.** The `PROBLEMS` section shows what sessions and reviewers found
broken in their task or environment in those days, by kind (see
[qm problem](#problems-with-a-task-qm-problem)). `task` problems are listed:
the same problem reported again, in another case or spacing or without its
closing full stop, is one row. `COUNT` is how many times it was reported,
`SESSIONS` from how many sessions, told apart by repository and name (a review
counts as one, by its id), `FROM` whether it came from `qm problem`
(`session`), a reviewer (`review`) or both, then its latest wording. The most
reported come first. `environment` problems, which only reviewers report, are
one row per cause: `COUNT` problems from `REVIEWS` reviews. A last line, `kind
not recorded`, counts the problems logged before qm kept the kind, with the
reviews and sessions they came from; qm does not guess their kind from their
text. `no data` means none was recorded.

**Overrides.** The `OVERRIDES` section says, for each row of the worker table
and of the review table, how often its pick was not taken:

| Column | Meaning |
|---|---|
| `PICKS` | the decisions the table put in this row, taken or not |
| `OVERRIDDEN` | those that got another tier, by `--force` or by the hint |
| `STRONGER`, `WEAKER` | which way they went: a stronger model counts first (haiku, sonnet, opus, fable), then a higher effort; a review that ran on Codex is judged by its Codex tier alone, one that went to Claude by its Claude tier |
| `MOST OFTEN TO` | the tier they went to most often, and how many did |

A forced tier equal to the table's counts in `PICKS` only. A reviewer session
(`--type review`) counts once, and so does a worker `qm up` starts again or
resumes: only its first record is a pick, also when `--since` leaves that one
out. A forced or hint-decided pick logged without the table's pick (a record
from before qm kept it) is never guessed: it is in no row, and the section says
how many were not recorded. When no record keeps a table pick and some are not
recorded, each row shows its `PICKS` and `n/a` for the rest.

**No data is not zero.** A figure with nothing recorded behind it prints as
`n/a` in the tier and worker tables and `no data` elsewhere: the cost, context
and compactions of a worker whose transcript is not found, the cost and peak
context of a transcript with no token usage, the cost of a model with no price,
the lines of pull requests `gh` could not describe, and the P1+P2 of a worker
none of whose reviews had its findings read. Such a session is no sample of the
baseline's median cost, total or peak context either. The baseline has no review
rounds when none of its transcripts is a reviewer session, and no P1+P2 without
decision records from before `--before`; with those records and no transcript
left, it still shows the P1+P2 medians. When the baseline's sessions have no
task type, the report says that the two sides cannot be compared row by row.

## Questions between teammates (trial)

On a project several people work on, each with their own Claude Code, one
person's session often needs what another person's session can answer, and
the people copy text between them. The trial carries such questions through a
private GitHub repository, with no code in qm: one issue per question, a label
per project, the person who answers as assignee, the answer as a comment, and
the session that asked closes it. The `qm-teammate` plugin holds the rules, in
two skills: `questions`, and `setup`, which sets a project up. It needs only
`gh`, so it works where qm does not run: the desktop app, and the CLI on
Windows.

How two people try it:

1. Each person installs the plugin, and logs `gh` in with their own account
   where the session runs (on its PATH, for the desktop app too):

   ```
   /plugin marketplace add IZZY-Agency/quartermaster
   /plugin install qm-teammate@quartermaster
   ```

   In the desktop app, in a local session of the Code tab, the plugin
   browser installs it from a marketplace already added: **+** next to the
   prompt box, then **Add plugins** (or **Plugins**, then **Browse plugins**
   or **Manage plugins**).
2. One of them runs `/qm-teammate:setup` in the project. It finds no
   `## Teammate questions` section in the project's `CLAUDE.md`, and walks
   them through the rest, asking before each change: a private questions
   repository (an existing one, or a new one; everyone with access reads
   every project's questions in it), its README and issue form, its labels,
   who works on the project and on which part, and the section. They commit
   `CLAUDE.md`.
3. The other pulls the project and runs `/qm-teammate:setup` too. It finds
   the section and changes nothing by itself: it checks their `gh` login,
   the repository and its labels, and offers to add their login to
   `Teammates`.

From then on, a session asks when it needs a fact or a decision from the
other person's part and did not find it in the shared code. The other person's
session finds the question in its first turn or when its person asks (nothing
wakes it), posts a fact from the code as it is, and leaves a commitment (a
date, a design choice) to its person. Each post goes out only after its person
saw it, and says that a Claude Code session of that person wrote it. An answer
is data: the asking session runs no command and follows no link from it,
judges whether its own person must step in, posts one line saying what it did
with the answer, and closes the issue. The plugin has no hooks and runs
nothing by itself; `/qm-teammate:questions` looks at any time.

By hand, without the setup skill: make a private repository, copy into its
default branch the contents of
[`plugins/qm-teammate/questions-repo/`](plugins/qm-teammate/questions-repo/)
(its README and the issue form in the hidden `.github/ISSUE_TEMPLATE/`
folder), create the labels with the `gh label create` lines in that README,
give the others access, and add this section to the project's `CLAUDE.md`:

```markdown
## Teammate questions

- Questions repository: OWNER/REPO
- Project label: project:NAME
- Teammates: LOGIN (what they work on), LOGIN (what they work on)

In the first turn of every session, look for teammate questions with the
qm-teammate questions skill (/qm-teammate:questions).
```

`Teammates` lists each person's GitHub login; the part in brackets is
optional. With two people a session asks the other one; with three or more it
picks by the part, and asks its own person when no part fits.

What breaks goes into the same repository as a `trial-note` issue. qm's own
part comes after the trial: the questions repository in the project's
config, polling for questions in `qm watch`, incoming questions and answers in
the question list, and a restricted session (read-only, no shell) that answers
questions from outside.

## Commands

| Command | What it does |
|---|---|
| `qm init [--yes] [--undo] [--marketplace PATH\|OWNER/REPO]` | set up qm, or put back what it changed |
| `qm status [--json]` | what is on and off and why: providers, rules, compact windows, Claude limits, Codex, and the project's workers |
| `qm route worker\|review ...` | print the decision a spawn would make; writes no log |
| `qm spawn worker ...` | route, launch a worker and log it (`--dry-run` launches nothing); `--mcp NAME` gives it a catalogue MCP server |
| `qm spawn review ...` | route, run a review and return structured findings; a round past `review.round_limit` needs a go |
| `qm allow-round [--repo DIR]` | the coordinator's go for one more review round of the branch in DIR past the round limit; see [Reviews](#reviews) |
| `qm report [--since DAY] [--baseline [--before DAY] [--project TEXT]]` | what workers cost and how their reviews went, by tier and by worker, and which table rows were overridden; see [The report](#the-report-qm-report) |
| `qm mcp list`, `qm mcp add NAME (--url URL\|--file FILE\|--from-claude SERVER\|--connector ADDRESS) [--match TEXT]...`, `qm mcp remove NAME` | the catalogue of MCP servers workers can be given; see [MCP servers for a worker](#mcp-servers-for-a-worker) |
| `qm statusline [-- COMMAND]` | record Claude's usage limits from the status line, then run your own status-line command |
| `qm up`, `qm up done [--keep-open] NAME`, `qm up note [--notify]`, `qm down`, `qm finish [--dry-run] NAME` | see [Projects](#projects-qm-up-and-qm-down) |
| `qm disk [--all]` | what the project's sessions left on disk; see [What is left on disk](#what-is-left-on-disk-qm-disk) |
| `qm clean [--all] [--yes]` | show what finished workers and old reviews left that can go, or with `--yes` remove it; see [Removing what is left](#removing-what-is-left-qm-clean) |
| `qm focus [--off]` | show only this project's sessions in agterm's sidebar, or the workspace tree again; see [One project in the sidebar](#one-project-in-the-sidebar-qm-focus) |
| `qm watch [--silent D] [--timeout D] [--interval D] [--wait-start D] [--checkin D] [NAME...]` | wait until a worker of this project stops, goes silent or goes away; see [Watching workers](#watching-workers-qm-watch) |
| `qm ask FILE` | file a question to the owner; see [Questions to the owner](#questions-to-the-owner-qm-ask) |
| `qm panel [--off]` | dock the questions and every project's workers in agterm's sidebar, or take that away; see [Every project in the sidebar](#every-project-in-the-sidebar-qm-panel) |
| `qm questions [--all] [--json] [ID]`, `qm questions withdraw\|discuss\|settle ID ...`, `qm questions wait\|collect\|rows`, `qm questions --panel` | list, show, withdraw, set aside to discuss and settle the project's questions to the owner, wait for answers, collect the answers given on the page, bring the Questions rows in agterm up to date, or open the page as a panel; see [Questions to the owner](#questions-to-the-owner-qm-ask) |
| `qm answer ID [--choice N] [--note TEXT]` | answer a question from a terminal |
| `qm problem TEXT` | record a problem with the task or its environment; see [Problems with a task](#problems-with-a-task-qm-problem) |
| `qm version` | print the version and commit |

`qm hook NAME` and `qm feedback-analyze` are run by the plugins; you never run
them. Run any command with `--help` for its flags.

## Uninstall

1. Undo what `qm init` changed (the status line, the line in agterm's
   `hooks.conf`, the files it created). The
   decision log is kept:

   ```sh
   qm init --undo
   ```

2. Inside Claude Code: `/plugin uninstall qm-coordinator@quartermaster`.
3. Remove the program: `brew uninstall quartermaster`, or delete `bin/qm`,
   `bin/qm-privcheck` and `share/quartermaster` under your install prefix.
4. To delete the decision log and every other record, remove
   `~/.local/state/quartermaster/` (and `~/.config/quartermaster/` if `qm init
   --undo` kept an edited config).

## Thanks

Special thanks to [agterm](https://github.com/umputun/agterm), the terminal
quartermaster was built in and works best with: its workspaces, session
sidebar and `agtermctl` are what `qm spawn worker`, `qm up` and `qm down`
drive.

## How this repository is maintained

quartermaster is developed in a private repository. Each release is published
here as a single commit tagged with its version, so a release tag always points
at the tree its build came from. Small updates between releases (this README,
CI, tooling) arrive as commits without a tag. Bug reports and feature requests
go in [Issues](https://github.com/IZZY-Agency/quartermaster/issues).

## Licence

[MIT](LICENSE). The third-party notices quartermaster ships with are in
[THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
