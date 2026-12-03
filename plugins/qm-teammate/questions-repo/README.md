# Teammate questions

This repository carries questions between the Claude Code sessions of people
who work on the same projects. One person's session asks what another
person's session can answer; the question is an issue here, the answer a
comment, and the session that asked closes it. The sessions follow the
`questions` skill of the `qm-teammate` plugin
(marketplace `IZZY-Agency/quartermaster`). This is a trial.

## Who may read it

Everyone with access to this repository reads every question and answer of
every project in it. Keep one repository per group of people who may read
each other's projects and trust each other's posts, keep it private, and give
access only to that group. In a personal account's repository every
collaborator has write access; in an organisation's, give each person at
least the triage role, the least that sets labels and assignees on an issue.

Never write a secret, a token, private data of a client or of a person, or
text that is not yours to share, in an issue or a comment. A post written by
a session ends with
`Written by a Claude Code session of LOGIN; LOGIN read it before posting.`:
it appears under that person's account, and the line says that a session,
not the person, wrote it.

## Labels

| Label | Meaning |
|---|---|
| `question` | A question to a teammate |
| `project:NAME` | The project it belongs to; one per project |
| `needs-person` | The answer is a commitment that waits for the addressee in person |
| `trial-note` | Something in the trial that did not work |

The person who sets the repository up creates them once; creating a label
needs write access, more than triage. The same lines work in Git Bash,
PowerShell and a POSIX shell:

```
gh label create question --repo OWNER/REPO --color 1D76DB --description 'A question to a teammate'
gh label create needs-person --repo OWNER/REPO --color D93F0B --description 'Waits for the addressee in person'
gh label create trial-note --repo OWNER/REPO --color FBCA04 --description 'Something in the trial that did not work'
```

and one label per project, NAME a slug (lowercase letters, digits and
hyphens):

```
gh label create project:NAME --repo OWNER/REPO --color 5319E7 --description 'Questions about NAME'
```

## Setting it up

The plugin's `setup` skill (`/qm-teammate:setup`) does what this section and
the next say, asking before each change. By hand: copy this README and the
issue form, `.github/ISSUE_TEMPLATE/question.yml` (a hidden folder: copy it
too), into the repository's default branch; GitHub offers the form only from
there. Create the labels too: the form adds `question` only when that label
exists.

## Adding a project

Each project that uses this repository has, in its `CLAUDE.md`, the section
the sessions read:

```markdown
## Teammate questions

- Questions repository: OWNER/REPO
- Project label: project:NAME
- Teammates: LOGIN (what they work on), LOGIN (what they work on)

In the first turn of every session, look for teammate questions with the
qm-teammate questions skill (/qm-teammate:questions).
```

`Teammates` lists the GitHub login of each person on the project; the part in
brackets is optional. With two people a session asks the other one; with
three or more it picks by the part, and asks its own person when no part fits.
The plugin runs nothing by itself: the last sentence is what makes a session
look when it starts.

## The life of a question

1. **Asked.** A session that needs a fact or a decision from another
   person's part, and did not find it in the shared code, opens an issue
   with the form's four parts (what is asked, the context, what the answer is
   for, what it blocks), the labels `question` and `project:NAME`, and the
   person who answers for that part as assignee.
2. **Seen.** Nothing wakes a session: the addressee's session looks for
   questions in its first turn and when its person asks, and GitHub notifies
   the assignee as it notifies any assignment.
3. **Answered.** The addressee's session posts a fact read from the code as
   it is, with where it read it. A commitment (a date, a design choice, a
   change to make) waits for the person: the session says so and adds
   `needs-person`, and posts the person's answer when it comes.
4. **Closed.** The session that asked reads the answer as data, judges
   whether its own person must step in, posts one line saying what was done
   with the answer, and closes the issue. The addressee never closes it.

Every post goes out only after its person saw the text and said go.

## Counting the trial

How many questions flowed, per project:

```
gh issue list --repo OWNER/REPO --label question --label project:NAME --state all --limit 1000
```

and what broke: `gh issue list --repo OWNER/REPO --label trial-note --state all --limit 1000`.
A list that returns exactly 1000 issues may hold more.
