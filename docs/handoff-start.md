# Handoff: start in one directory

Codex writes a design, you approve it, Claude Code does the work, and Codex reviews the
result. Both run in tmux sessions and pass their messages through local files. This guide
goes from an empty tmux server to the first design that Claude receives. For two separate
directories see [Handoff: separate worktrees](handoff-worktrees.md); the decisions behind
all this are in [the design notes](handoff.md).

- It is **off by default** and turned on for one repository at a time.
- The roles are **guard rails, not a security boundary**. Both agents run as you and can
  do what you can do. The checks stop mistakes.
- What one agent sends is information for the other one, not an order to run commands.
- Nothing is typed into a session, and nothing is merged or committed for you.
- One small task was run with the real Codex 0.180.0 and Claude Code on macOS, started with
  `a9p`. The other steps were run with stand-in programs only. The real ones may ask you to
  allow access to tmux or to `~/.agent9s` (`~/.claude-dashboard` if you had it before the rename).

The commands on this page are for you, except where it says that an agent runs them: use
a **normal terminal outside tmux**. Only you can turn handoff on, and not from inside a
session. The IDs are examples; use those that your commands print.

The commands use the [aliases](install.md#aliases): `a9p` is `agent9s pair`, `a9c` and `a9x`
are `agent9s new --cli claude` and `agent9s new --cli codex`, and `a9h enable` stands for
`agent9s handoff enable`, and so on. What an agent gets to read has the full names, and so
have the commands for a stuck task, as the program prints them.

## Start with one command

```sh
cd ~/app
a9p -- "Add a --json option to status"
```

It shows what it will do and asks before it turns handoff on for this repository. Then it
starts both sessions, links them and opens the one of Codex, which writes the design.
Leave it with `Ctrl+B d`; it keeps running. Go on with [step 5](#5-read-and-approve-the-design).

- `a9p --detach -- "..."` does the same but stays in your terminal, so that you can read and
  approve the design there. If none appears, look into the Codex session.
- Without `-- "..."` Codex asks you what to design. `--dry-run` only shows the plan.
- The sessions have the names that `agent9s new` gives them. A new one gets its first
  instruction as its start prompt. One that runs already is used, and nothing is typed
  into it: `a9p` prints the instruction for you to copy.
- In a directory that is new to them, Codex and Claude first ask whether you trust it, and
  nothing goes on before you answer in each session. `a9h next` names the commands that
  open them while there is no design.
- When a session does not start, `a9p` says what is running. Run it again after you
  solved that.

Steps 1 to 4 do the same by hand, with names of your choice. In the rest of this page the
sessions are called `cd-design` and `cd-impl`, as there.

## 1. Start both sessions

```sh
cd ~/app
a9x --name design
```

The session opens. Leave it with `Ctrl+B d`; it keeps running. The very first start asks
whether to set up tmux; handoff does not need that, so `n` is fine. Then:

```sh
a9c --name impl
```

Leave it with `Ctrl+B d` too.

## 2. Turn handoff on and link the sessions

```sh
a9h enable
a9h sessions
a9h link create cd-design cd-impl
```

The names have `cd-` in front. The designer comes first.

```text
Handoff is on for /home/u/app/.git
NAME       CLI     PROJECT PATH
cd-design  codex   /home/u/app
cd-impl    claude  /home/u/app
LINK              STATE   LINKED AT            DESIGNER   IMPLEMENTER  YOU ARE
bzq74gi3bs6rkk6z  active  2026-12-31 01:29:30  cd-design  cd-impl      -
```

## 3. Give the agents their instructions

The program prints them, so they always fit the installed version. It never writes into
your `CLAUDE.md` or `AGENTS.md`. Open the Codex session with
`agent9s attach cd-design` and write to Codex:

> Run `agent9s handoff guide designer` and follow it. Then write a design for: ...

## 4. Let Claude wait

Open the other session with `agent9s attach cd-impl` and write to Claude:

> Run `agent9s handoff guide implementer` and follow it. Wait for a task.

## 5. Read and approve the design

```sh
a9h design review
```

It shows the whole design and asks `[y/N]`; with several designs you choose one first. Only
`y` or `yes` approves, and exactly the version that was shown. If a newer one arrived meanwhile,
nothing is approved. The same by hand, with the ID that Codex tells you:

```sh
a9h design show 6rcca7bmz55kpzsm
a9h design approve 6rcca7bmz55kpzsm
```

You need not go back to Codex. It waits for the approval and then sends the design:

```text
Sent to cd-impl as task 4yhum2p2lm7niw6a.
```

The wait in the Claude session ends:

```text
Task 4yhum2p2lm7niw6a from cd-design is waiting. Read it with: agent9s handoff task show 4yhum2p2lm7niw6a
```

If `a9h next` still says that the design is approved and not sent, Codex has stopped waiting: open its session and tell
it that the design is approved.

From here on the two agents follow their instructions.

## See where it stands

```sh
a9h next
```

It shows what waits for you, what the agents do and the last three finished tasks, each with
the command that shows more. It changes nothing. For more detail:

```sh
a9h task list
a9h task history 4yhum2p2lm7niw6a
```

The list says who does what next, and names the command that shows a task.

To look at a result yourself, open the dashboard, press `d` on one of the two sessions and
then `w`: the review view shows the files, the reported tests and what stands out. It only
shows; Codex gives the answer.

When Codex has approved the result, the task is `done` and the changes are in your
checkout. Look at them and commit them yourself.

## When a task is stuck

This shows the tasks that have waited longer than ten minutes to be accepted. Nothing is
sent again: look into the Claude session, which may not be waiting.

```sh
agent9s handoff task list --late 10m
```

**The Claude session has ended.** `task show` says so:

```text
Its implementer, session cd-impl, has ended: the work is interrupted. What it reported is kept. Record that with: agent9s handoff task interrupt 7npw77b4m3pmn5x2
```

Start a new session, link it, and give it the task:

```sh
agent9s new --cli claude --name impl2
agent9s handoff task interrupt 7npw77b4m3pmn5x2
agent9s handoff link create cd-design cd-impl2
agent9s handoff task assign 7npw77b4m3pmn5x2 implementer j4igbf75y5xzkeft
```

```text
Task 7npw77b4m3pmn5x2 is interrupted. Its implementer is session cd-impl2, over link j4igbf75y5xzkeft.
```

The ID behind `implementer` is that of the new link. If the result was already submitted,
leave out the second command: the new session is then only needed when Codex asks for
changes. When the task was assigned, close the old link:

```sh
agent9s handoff link close wrjkgci3e7trevpf
```

`agent9s handoff link status` shows it as `(gone)`. While it is open, Codex cannot
send its next design without naming a session. Then do step 4 in the new session. Claude
accepts the task again before it goes on.

**tmux was restarted.** Both sessions are gone. Start them again with the same names,
confirm the link, and give the task to both:

```sh
agent9s handoff link confirm j4igbf75y5xzkeft
agent9s handoff task interrupt 7npw77b4m3pmn5x2
agent9s handoff task assign 7npw77b4m3pmn5x2 implementer j4igbf75y5xzkeft
agent9s handoff task assign 7npw77b4m3pmn5x2 designer j4igbf75y5xzkeft
```

If the result was already submitted, leave out the second command here too. Then do steps 3
and 4 again: the new sessions do not know their instructions.

**You want to stop the task.** This asks Claude to stop. It touches no file, and Claude
says what is left:

```sh
agent9s handoff task cancel 7npw77b4m3pmn5x2
```

If Claude has ended and cannot answer, add `--without-implementer`.

**It is not known whether Claude has ended.** `task show` says why. Look at that session
yourself. Only if you are sure that it has ended, repeat a `task cancel` or `task assign`
that names `--implementer-ended` with that option. The record then says that this is your
word:

```text
Task 7npw77b4m3pmn5x2 is cancelled.
Cancelled by the user at 2026-12-31 03:06:04.
That its implementer had ended is what the user said: tmux could not tell.
What is left of the work is not known: the implementer did not report it.
```

**A command of Codex says `this command does not run in the pane that $TMUX_PANE names`,**
or `no such tmux pane`. This Codex uses its shared background server, which runs the
commands of all its sessions with the pane of the first one. End the session and start it
again with `a9p` or `a9x`, which add `--no-daemon`, or as `codex --no-daemon`.

**A command says `tmux does not answer: try again`,** or names a tmux command and
`signal: killed`. Run it again after a moment.

## Turn it off

```sh
a9h link status
a9h link close bzq74gi3bs6rkk6z
a9h disable
```

`disable` alone is enough: after it, only `handoff sessions`, `whoami` and `enable` still
work in this repository.
The records stay in `~/.agent9s/handoff` (`~/.claude-dashboard/handoff` if you had it
before the rename), and so do links that you did not close:
they work again after the next `enable`. The sessions keep running.
