# agent9s

**k9s for coding agents: one terminal dashboard for your Claude Code and Codex CLI sessions in tmux. See what each one does, attach, create and kill. An optional handoff lets Codex design and review while Claude does the work.**

[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](https://opensource.org/licenses/MIT)
[![GitHub Stars](https://img.shields.io/github/stars/seunggabi/agent9s?style=social)](https://github.com/seunggabi/agent9s/stargazers)
[![CI](https://github.com/seunggabi/agent9s/actions/workflows/ci.yml/badge.svg)](https://github.com/seunggabi/agent9s/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.25+-00ADD8?logo=go)](https://go.dev)
[![Latest Release](https://img.shields.io/github/v/release/seunggabi/agent9s?color=blue)](https://github.com/seunggabi/agent9s/releases)
[![tmux](https://img.shields.io/badge/tmux-required-1BB91F)](https://github.com/tmux/tmux)

---

> **This was `claude-dashboard` up to v0.27.1.** Nothing you have stops working: see [Coming from claude-dashboard](#coming-from-claude-dashboard).

## Demo

<p align="center"><img src="demo/demo.gif" alt="agent9s demo" width="820"></p>

<sub>Recorded with [VHS](https://github.com/charmbracelet/vhs) from [`demo/demo.tape`](demo/demo.tape). Stand-ins run in place of `claude` and `codex`.</sub>

> **Using IntelliJ IDEA, PyCharm or another JetBrains IDE?** The [Agent Tabs](https://plugins.jetbrains.com/plugin/37068-agent-tabs) plugin starts an agent9s session for each project you open and shows its state (⏳ working, ❓ waiting for you, ✓ done) on the project tab. See [JetBrains IDEs: Agent Tabs](#jetbrains-ides-agent-tabs).

> **Using ChatGPT's Codex CLI?** `codex` sessions are listed, created and attached too, with a few limits. See [Codex CLI sessions](#codex-cli-sessions).

> **Using both?** With the handoff, Codex writes a design, you approve it, Claude does the work and Codex reviews the result. It is off by default and tested with stand-ins only. See [Handoff between Codex and Claude](#handoff-between-codex-and-claude-off-by-default).

## Quick Start

### Homebrew

```bash
brew install seunggabi/tap/agent9s
```

### Install script

```bash
curl -fsSL https://raw.githubusercontent.com/seunggabi/agent9s/main/install.sh | bash
```

This installs the binary to `~/.local/bin`. To install it under a different name:

```bash
curl -fsSL https://raw.githubusercontent.com/seunggabi/agent9s/main/install.sh | bash -s -- --name <your-binary-name>
```

When the install finishes in a terminal, the script offers once to star this repo on GitHub with your `gh` login (`[y/N]`, default no). **Nothing is starred unless you answer `y`.** If you have already starred it, you are not asked; if `gh` is missing or not signed in, you only see the link. It is offered a single time, so re-running the installer to upgrade never asks again. To turn it off, set `AGENT9S_NO_STAR=1` (for example `curl -fsSL ... | AGENT9S_NO_STAR=1 bash`). It is asked only when both input and output are a terminal (so never in CI, in scripts or with output redirected to a file) and never as root or when the `CI` environment variable is set. If you do not answer within 30 seconds, it counts as no.

### Go

```bash
go install -gcflags=all=-d=mergelocals=0 github.com/seunggabi/agent9s/cmd/{agent9s,claude-dashboard}@latest
```

The second command is the old name, for hooks and key bindings that call it. The flag avoids a [bug of the Go compiler](https://github.com/golang/go/issues/84367); the releases are built with it too.

### From source

```bash
git clone https://github.com/seunggabi/agent9s.git
cd agent9s
make install
```

### First run

```bash
agent9s   # Launch the TUI dashboard
```

On the first run in a terminal, agent9s offers to set up its tmux integration. It shows exactly what would change and asks `[y/N]`. **Nothing is modified unless you answer `y`.** If you decline, you are not asked again; run `agent9s setup` whenever you want it.

Setup:

- installs three helper scripts to `~/.local/bin/`
- backs up your existing `~/.tmux.conf` to `~/.tmux.conf.agent9s-bak-<timestamp>`, then appends an `agent9s` block: `F12` mouse toggle, `Ctrl+S` history save, `Ctrl+B g` dashboard popup, a status bar with waiting/active session counts and version info, mouse mode on, and a 50,000-line scrollback. It replaces your own `status-right`, `terminal-overrides` and bindings of these keys, and your values of `history-limit`, `mouse`, `status-interval` and `status-right-length`
- backs up your existing `~/.claude/settings.json` to `~/.claude/settings.json.agent9s-bak-<timestamp>`, then adds the Claude Code hooks shown in [Exact status with Claude Code hooks](#exact-status-with-claude-code-hooks), which report each session's exact state. Your other settings and hooks are kept, and an event that already runs `agent9s hook` is left alone; hooks of `claude-dashboard`, the old name, are renamed

To preview the changes without applying them, run `agent9s setup --dry-run`. To never be offered setup (for example on a shared machine), set `AGENT9S_NO_SETUP=1`. When there is no terminal (pipes, scripts, Claude Code hooks), setup is never offered.

### 💡 Pro Tip: Super Fast Session Creation

Type just **`cdn`** instead of `agent9s new`:

```bash
# One-line setup (adds cdn, cxn for codex and a9 for the dashboard to your shell rc file)
source <(curl -fsSL https://raw.githubusercontent.com/seunggabi/agent9s/main/alias.sh)
```

Set up before the rename? Once `agent9s` is installed, run the same line again: it changes the `cdn` and `cxn` lines it wrote for `claude-dashboard` to `agent9s`, and leaves aliases of your own alone.

```bash
# Before: agent9s new my-project --path ~/code/foo
# After:  cdn my-project --path ~/code/foo  ⚡️

cdn -r                                 # Resume (interactive picker)
cdn -c                                 # Continue most recent conversation
cdn my-project -r                      # Resume with session name
cxn                                    # Same as cdn, but runs codex
cxn k2                                 # codex session named k2
cxn k2 --path ~/code/foo --model o3    # Name first, then other options
cxn k2 -- "fix the bug"                # Name, then a prompt for codex
a9                                     # The dashboard, same as agent9s
```

### 🔄 Upgrade

```bash
# Homebrew
brew update
brew upgrade seunggabi/tap/agent9s   # the full name also moves an installed claude-dashboard over

# Install script
curl -fsSL https://raw.githubusercontent.com/seunggabi/agent9s/main/install.sh | bash

# Go
go install -gcflags=all=-d=mergelocals=0 github.com/seunggabi/agent9s/cmd/{agent9s,claude-dashboard}@latest
```

After upgrading, run setup again to apply new tmux configuration:

```bash
agent9s setup
```

### Coming from claude-dashboard

agent9s is `claude-dashboard` under a new name, since it manages Codex sessions as well. After an upgrade everything goes on as before, also without a new setup:

- **The command `claude-dashboard`** is installed next to `agent9s` and does the same. Hooks, key bindings, the status bar, aliases and registered MCP servers that call it keep working.
- **Your files stay where they are.** Settings and handoff records in `~/.claude-dashboard` are used there; nothing is moved or copied. Users without that directory get `~/.agent9s`. To move it yourself, close all dashboards and agents first, then rename the whole directory.
- **Environment variables** work under both names: `AGENT9S_NO_SETUP` and `CLAUDE_DASHBOARD_NO_SETUP`, `AGENT9S_NO_STAR` and `CLAUDE_DASHBOARD_NO_STAR`.
- **`agent9s setup`** replaces the old block in `~/.tmux.conf` and renames the old hooks in `~/.claude/settings.json`; it adds no second set. Lines that call a helper script are replaced too; other lines, and hooks that call the command in another way, such as with a path, are left alone. The old helper scripts stay in `~/.local/bin/`. Delete those that start with `claude-dashboard-` only when no other file calls them.
- **The `cdn` and `cxn` aliases** keep calling `claude-dashboard` until you run the [alias setup](#-pro-tip-super-fast-session-creation) again.
- **Running sessions** are not touched. Their names still start with `cd-`.

The repository is `seunggabi/agent9s` now; GitHub redirects the old address. The status bar script of v0.27.1 and older does not follow that and no longer announces new versions: after an upgrade, run `agent9s setup` once. The Homebrew formula is `agent9s` now. Run `brew upgrade seunggabi/tap/agent9s` once, with the full name: a plain `brew upgrade` can skip it without a message, since Homebrew trusts a formula of a tap by its name. With Go, install from the new path; the old one works up to v0.28.0.

## Why agent9s

### The Problem

Running multiple Claude Code or Codex sessions across different projects quickly becomes unmanageable:

- **Lost sessions** - Terminal closed? Session gone. What was the agent doing?
- **No overview** - Which session is active? How long has it been running? What are resource usage patterns?
- **Context switching** - Constantly hunting through terminal tabs, tmux windows, and scattered `.jsonl` logs.
- **Session discovery** - Sessions hidden in tmux, terminal tabs, or started by other tools.

### The Solution

agent9s gives you a **single pane of glass** for all your Claude Code and Codex sessions:

- **Unified session detection** - Finds Claude and Codex sessions in tmux, in terminal tabs, and anywhere in the process tree
- **Conversation history** - View Claude's past interactions directly from the dashboard
- **Handoff** - Pass designs, questions and reviews between a Codex and a Claude session (optional)
- **Real-time monitoring** - CPU, memory, status, and uptime at a glance
- **Session persistence** - Sessions keep running in tmux; detach anytime and come back
- **Single binary** - One `brew install` and you're done

Sessions run inside tmux - close your terminal, shut your laptop, and come back anytime. [k9s](https://k9scli.io/)-style vim navigation with real-time CPU/memory monitoring.

## Keybindings

### Dashboard

| Key       | Action                                     |
|-----------|--------------------------------------------|
| `↑` / `k` | Move cursor up                             |
| `↓` / `j` | Move cursor down                           |
| `enter`   | Attach to session                          |
| `n`       | Create new session                         |
| `K`       | Kill session (with confirmation)           |
| `Ctrl+K`  | Kill all idle sessions (with confirmation) |
| `l`       | View session logs                          |
| `g`       | View uncommitted git changes               |
| `d`       | Session detail view                        |
| `o`       | Overview: title, last prompt and todos     |
| `/`       | Filter / search sessions                   |
| `r`       | Manual refresh                             |
| `?`       | Help overlay                               |
| `esc`     | Go back / cancel                           |
| `q`       | Quit                                       |

With the [handoff](#handoff-between-codex-and-claude-off-by-default) turned on for a project and two sessions linked, the list also shows the role, the partner, the state of the task and the number of unread messages of a session. These keys are added then; `?` lists the ones that work for the selected session. The dashboard only reads: it answers, approves and starts nothing.

| Key       | View         | Action                                                                                 |
|-----------|--------------|----------------------------------------------------------------------------------------|
| `f`       | List         | Only sessions waiting for an answer, then only those waiting for a review, then all    |
| `p`       | List, detail | Go to the partner                                                                      |
| `b`       | List, detail | Return to where you came from                                                          |
| `↑` / `↓` | Detail       | Choose a task or link                                                                  |
| `v`       | Detail       | Read the design of the task                                                            |
| `w`       | Detail       | Review the last result: files, tests, evidence, later commits                          |
| `r`       | Result       | Compare the checkout with the result again                                             |
| `a`       | Detail       | Read the questions and answers of the task, open ones first                            |

### Detail View

| Key   | Action                           |
|-------|----------------------------------|
| `l`   | View session logs                |
| `K`   | Kill session (with confirmation) |
| `esc` | Back to dashboard                |
| `q`   | Quit                             |

For a session with a handoff link, `↑` / `↓`, `p`, `b`, `v`, `w` and `a` work here too, see the table above. In the texts that `v`, `w` and `a` open, `esc` goes back to the detail view.

### Overview

| Key                     | Action                          |
|-------------------------|---------------------------------|
| `↑` / `k`, `↓` / `j`    | Move cursor                     |
| `enter`                 | Attach to session               |
| `r`                     | Refresh                         |
| `esc` / `o`             | Back to dashboard               |
| `q`                     | Quit                            |

### Logs Viewer

Also shows the git changes (`g`).

| Key             | Action            |
|-----------------|-------------------|
| `↑` / `k`       | Scroll up         |
| `↓` / `j`       | Scroll down       |
| `PgUp` / `PgDn` | Page up / down (macOS: `Fn+↑` / `Fn+↓`) |
| `esc`           | Back to dashboard |
| `q`             | Quit              |

### Inside an Attached Session

These are tmux bindings added by `agent9s setup`, plus the tmux defaults they build on.

| Key        | Action                                                    |
|------------|-----------------------------------------------------------|
| `Ctrl+B d` | Detach and return to the dashboard                        |
| `Ctrl+B g` | Open the dashboard in a popup; `enter` switches to the selected session, `q` closes it (tmux 3.2+) |
| `Ctrl+S`   | Save the entire pane history to a file in `~/Desktop/`, or in `~` without that directory |
| `F12`      | Toggle mouse mode (ON: scroll with mouse, OFF: easy text select) |
| `Ctrl+B [` | Scroll history in copy mode, `q` to exit                  |

To copy text while mouse mode is on, hold `Option (⌥)` (macOS) or `Shift` (Linux) while dragging.

## Features

- **Session Dashboard** - All Claude and Codex sessions in one table with real-time status, CPU/memory, and uptime (refreshes every 2s by default).
- **Session Detection** - Lists tmux sessions created by agent9s, any other tmux session with `claude` or `codex` in its process tree, and Claude or Codex processes running in plain terminal tabs.
- **Log Viewer** (`l`) - For tmux sessions, the pane scrollback. For Claude in a terminal tab, the conversation history from the `.jsonl` files in `~/.claude/projects/`.
- **Attach / Detach** (`enter` / `Ctrl+B d`) - Attach to tmux sessions and return to the dashboard on detach. Terminal sessions are read-only: they can be viewed but not attached or killed.
- **Overview** - Press `o` to see every session at once: its title, the last prompt you typed, and its unfinished todos. Read from the Claude Code conversation log, so nothing has to be configured; `codex` sessions show none of this.
- **Session Colors** - Each session gets a color derived from its name, shown as a marker at the start of its row. When you attach from agent9s, the session name in the tmux status bar (`status-left`) uses the same color. The option is set on that session only.
- **Git Changes** (`g`) - `git status` and `git diff HEAD` of the session's directory, so you can see what an agent changed without attaching. New (untracked) files are listed by name only, and output over 2 MB is cut. No program that git config names is run for this (fsmonitor, external diff, textconv, filters such as git-lfs), so a file a filter converts can show as changed. If the git configuration has a filter, this needs git 2.31 or newer.
- **CLI Column** - Shows whether a session runs `claude` or `codex`. The filter matches it too. Hidden when the terminal is narrower than 124 columns.
- **Desktop Notification** - With `notify: true` in the [configuration](#configuration), a desktop notification names the tmux session each time Claude asks for permission or asks a question. It is sent by `agent9s hook waiting`, so it needs the [hooks](#exact-status-with-claude-code-hooks) and covers every tmux session that runs Claude with them, attached or not; a Claude outside tmux sends none. macOS uses `osascript`, Linux `notify-send`. With `notify: true` and linked [handoff](docs/handoff.md) sessions there is also one for each new question and each review request between them. It names the two sessions and never holds any text of a message. The dashboard sends it while it is open, and otherwise `agent9s status`, so it needs one of the two; `notify_questions: false` and `notify_reviews: false` turn them off separately.
- **Git Branch** - The BRANCH column shows the branch checked out in each session's directory, so clones of the same repository are easy to tell apart. The filter matches it too.

### Handoff between Codex and Claude (off by default)

Codex writes a design, you approve it, Claude does the work, and Codex reviews the result. The two sessions pass their messages through local files. Nothing is typed into a session, and nothing is merged or committed for you.

<p align="center"><img src="demo/handoff.gif" alt="Handoff between a codex and a claude session" width="820"></p>

<sub>Recorded from [`demo/handoff.tape`](demo/handoff.tape). Stand-ins run in place of `codex` and `claude`.</sub>

It has been tested with stand-in programs named `codex` and `claude`, not yet with the real ones.

To try it, run this in your repository, in a terminal **outside tmux**. Only you can turn handoff on, and not from inside a session.

```bash
cd ~/app                                        # your repository
agent9s pair -- "Add a --json option to status" # what Codex should design; without it, Codex asks you
```

It starts a Codex and a Claude session, or takes the ones that `agent9s new` started here, asks once before it turns handoff on for this repository, links the two and opens the Codex session. A new session gets its first instruction as its start prompt. Nothing is typed into a running one: the command prints what to write to it. If something fails, run it again; it goes on with what is there. `agent9s pair --dry-run` only shows the plan.

Claude waits in the other session. To see both at once, open a second terminal window and run the `agent9s attach` command that `pair` prints.

Codex tells you the ID of its design. Read and approve it, again outside tmux:

```bash
agent9s handoff design show <design>
agent9s handoff design approve <design>
```

Tell Codex that it is approved. It sends the design as a task, Claude does the work and submits a result, and Codex asks for changes or approves it. Follow the task here:

```bash
agent9s handoff task list                     # open tasks with their IDs
agent9s handoff task show <task>              # design, questions and result of one task
```

Once Codex has approved the result, `task show` calls the task `done`. The changes are in your checkout: look at them and commit them yourself.

`agent9s handoff disable` turns it off again and keeps the records. The roles are guard rails against mistakes, not a security boundary.

Read more: [start in one directory](docs/handoff-start.md) (the same steps with their output), [when a task is stuck](docs/handoff-start.md#when-a-task-is-stuck), [separate worktrees](docs/handoff-worktrees.md), [design notes](docs/handoff.md). `agent9s handoff --help` lists all commands.

### Create Session

**TUI**: Press `n` and enter a name and a directory. **CLI**:

```bash
agent9s new                   # Auto-name from current directory
agent9s new my-project        # Explicit name
agent9s new --path ~/project  # Specify directory
agent9s new --args "--model opus"
agent9s new --cli codex       # Run OpenAI Codex CLI instead of claude
agent9s new --cli codex k2    # Same, named k2 (also: new k2 --cli codex)
agent9s new -c --name k2      # --name works in any position
agent9s new --dry-run         # Show what would happen, change nothing
```

The name goes first, or right after `--path` and `--cli`. Put it before any option meant for the agent: in `new -r abc`, `abc` belongs to `-r`. Any word without spaces in that position is taken as the name; up to v0.24.0 a word after `--cli` or `--path` went to the agent. To start the agent with a one-word prompt or a subcommand and no name, put it after `--`: `new --cli codex -- resume --last`. A quoted prompt with spaces after `--cli` or `--path` is still passed on as a prompt.

`--name NAME` (or `--name=NAME`) sets the name from any position before `--`. With it, a word in the name position that differs, as in `new --name k2 --cli codex review`, is an error rather than a prompt; write `new --name k2 --cli codex -- review`. To pass a `--name` option to the agent itself, put it after `--`.

Session names may contain letters, digits, `_` and `-`. A name derived from a directory has every other character replaced with `-`, so `~/code/my.app` becomes `code-my-app`. Every way to write a `--path` (`~/code/my.app/`, `../my.app`) gives the same name; a symlink keeps its own.

An unnamed `codex` session gets `-codex` at the end (`code-my-app-codex`), whether codex comes from `--cli` or from `cli:` in the configuration, so `claude` and `codex` can each have an unnamed session in one directory. Run the same command again to come back to it. An unnamed `codex` session that a version up to v0.24.0 created without the ending is reused while it runs.

If a session with the same name already exists, `new` attaches to it instead. Without a name it does so only when that session belongs to the same directory: `codex` in `~/app` and `claude` in `~/app-codex` both lead to `app-codex`, and the second one stops with a free name to use.

`--dry-run` prints the session name, path, CLI, command and whether `new` would create the session, attach to an existing one, or stop because the name is taken. Whenever `new` would fail, `--dry-run` prints the same error and exits with status 1.

#### Options for the Agent

Flags other than `--name`, `--path`, `--cli` (each also as `--name=NAME`, `--path=DIR`, `--cli=CLI`), `--args` and `--dry-run` are forwarded to the agent. Everything after `--` is forwarded untouched, even a word that looks like a name or one of these flags, and each word stays one argument: `new k2 --cli codex -- "fix the bug; then test"`. The `--` itself is not passed on.

`-h` and `--help` before `--` print the help of agent9s and start nothing; for the help of the agent write `new -- --help`. The other commands refuse an option they do not know with exit status 2 (`hook` with 1, because Claude Code takes 2 from a hook as an order to stop). A name or directory that starts with a dash is written as `new --name=-x`, `attach -- -x` and `new --path ./-dir`.

`--args` is put into the shell command as it is, so `--args "--model opus"` becomes two arguments; the characters `` ` ; | & ( ) { } $ < > `` are refused there.

For `claude`:

| Flag | Description |
|------|-------------|
| `-r`, `--resume` | Resume a conversation by session ID, or open interactive picker |
| `-c`, `--continue` | Continue the most recent conversation in the current directory |
| `--model <model>` | Specify model (e.g., `opus`, `sonnet`) |

```bash
agent9s new my-project -c
agent9s new my-project --path ~/code/foo -r
```

## Status Detection

| Status | Indicator | Detected when |
|--------|-----------|---------------|
| `● active` | Green | The tmux session produced output in the last 2 seconds |
| `◎ waiting` | Amber | One of the last 20 pane lines ends with `?` or contains a `y/n` prompt |
| `○ idle` | Gray | Neither of the above |
| `⊘ terminal` | Blue | Claude or Codex is running in a terminal tab outside tmux (read-only) |

### Codex CLI sessions

```bash
agent9s new --cli codex
```

To make `codex` the agent for `new` and for the `n` form, set `cli: codex` in the [configuration](#configuration).

The [alias setup](#-pro-tip-super-fast-session-creation) adds `cxn` for this next to `cdn`:

```bash
alias cxn='agent9s new --cli codex'
```

- The CLI column and the session detail view (`d`) show which agent a session runs.
- Status comes from the screen check above; the hooks below are Claude Code only.
- The overview (`o`) and the conversation history of terminal sessions read Claude Code logs, so they are empty for `codex` sessions.
- A tmux session counts as `codex` when a process named `codex` (or `node …/codex.js`) runs in any of its panes. A `codex` binary under another name is not recognised.
- `new --cli codex` does not attach to an existing session that runs `claude` (or the other way round); it stops and prints a command with a free name to copy, such as `agent9s new --name=k2-codex --cli codex`.

### Exact status with Claude Code hooks

The checks above are a guess from the screen. Claude Code hooks can report the state instead: a session shows `waiting` as soon as Claude asks for permission or asks a question, and `active` while Claude works, even when its output is quiet. `agent9s setup` adds exactly these hooks to `~/.claude/settings.json` for you, keeping your other settings and hooks and skipping any event that already runs `agent9s hook`. To add them by hand instead, merge this into the `hooks` key of `~/.claude/settings.json`:

```json
{
  "hooks": {
    "UserPromptSubmit": [{ "hooks": [{ "type": "command", "command": "agent9s hook active" }] }],
    "PostToolUse": [{ "matcher": "*", "hooks": [{ "type": "command", "command": "agent9s hook active" }] }],
    "PermissionRequest": [{ "matcher": "*", "hooks": [{ "type": "command", "command": "agent9s hook waiting" }] }],
    "Notification": [{ "matcher": "elicitation_dialog", "hooks": [{ "type": "command", "command": "agent9s hook waiting" }] }],
    "Stop": [{ "hooks": [{ "type": "command", "command": "agent9s hook idle" }] }],
    "SessionEnd": [{ "hooks": [{ "type": "command", "command": "agent9s hook idle" }] }]
  }
}
```

`agent9s hook` stores the state in the `@claude_state` option of the tmux session that runs Claude, and does nothing outside tmux. After `idle` (Claude finished its turn) the screen check above decides between `waiting` and `idle`. Claude Code fires no hook when you interrupt it or cancel a prompt, so the screen check also takes over when an `active` report sees no output for 30 seconds, or when the pane keeps changing more than 5 seconds after a `waiting` report. The state belongs to the tmux session, so two Claude panes in one session share it.

## MCP Server

`agent9s mcp` is an [MCP](https://modelcontextprotocol.io) server over stdio. With it, Claude Code, Codex or a desktop client can answer "which sessions wait for me?" or "what is cd-api working on?".

```bash
# Claude Code (--scope user: in every project)
claude mcp add --scope user agent9s -- agent9s mcp
```

```toml
# Codex: ~/.codex/config.toml
[mcp_servers.agent9s]
command = "agent9s"
args = ["mcp"]
```

| Tool | Answer |
|------|--------|
| `list_sessions` | Name, project, CLI, status, branch, path, uptime and attached of each session; filters: `status`, `cli`, `text` |
| `get_session` | The same for one session, with its title and unfinished todos (Claude Code only) |
| `session_counts` | How many sessions wait, work and are idle |

- **It only reads.** No tool starts, ends, attaches to or types into a session, or runs a handoff action. The output of a session and its last prompt are never shown, because they can hold secrets. The titles, todos, names and paths of your sessions do go to the client that asks, and to its model.
- **Text of other sessions.** Title and todos were written by another session. They are named so, shortened, and freed of control characters, but a model can still take them for instructions.
- **Unknown stays unknown.** A status that cannot be read is `unknown`, so is the CLI of a session in which no agent was found (it may have ended), a tmux that does not answer is an error, and `complete` is `false` when sessions may be missing. That includes the answer without a tmux server, since a very busy tmux can look like none; a note says so. It looks a second time, 1.5 seconds later, when a session stopped its output less than 30 seconds ago or tmux shows no session. An answer takes at most about 20 seconds.
- **Which tmux.** It reads the tmux server that the variable `TMUX` names, when the client was started inside tmux and passes it on, and otherwise the default one. A desktop client is outside tmux, and Codex does not pass `TMUX` on: both get the default one.
- **`tmux was not found in PATH`.** Desktop clients often start programs with a short `PATH`. Name the full path of agent9s and set `PATH` in the configuration of the client:

```json
{
  "mcpServers": {
    "agent9s": {
      "command": "/opt/homebrew/bin/agent9s",
      "args": ["mcp"],
      "env": { "PATH": "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin" }
    }
  }
}
```

## JetBrains IDEs: Agent Tabs

If you keep many projects open in IntelliJ IDEA or another JetBrains IDE (best with macOS merged window tabs), the [Agent Tabs](https://github.com/seunggabi/jetbrains-agent-tabs) plugin (formerly Branch Tab Title; [JetBrains Marketplace](https://plugins.jetbrains.com/plugin/37068-agent-tabs) — Settings → Plugins → search **Agent Tabs**) works with agent9s:

- Opening a project runs `agent9s new` in a terminal tab of that project.
- Each tab title shows the branch and this dashboard's session state (`@claude_state`, written by the hooks `agent9s setup` registers): ⏳ active, ❓ waiting, ✓ idle. A background tab that stops for input or finishes gets ● and a macOS notification.
- Tabs are sorted (release branches last) and switched with Cmd+1…9 / Cmd+[ ]; Cmd+0 opens a panel with model, context, tokens, `/compact` and a handoff prompt per session.

## Configuration

`~/.agent9s/config.yaml`, or `~/.claude-dashboard/config.yaml` if you have it from [before the rename](#coming-from-claude-dashboard) (optional; these are the defaults):

```yaml
refresh_interval: 2s       # Auto-refresh interval
session_prefix: "cd-"      # Prefix for sessions created by agent9s
default_dir: ""            # Directory pre-filled in the new session form (default: current directory)
log_history: 1000          # Number of pane lines shown in the log viewer
cli: claude                # Agent CLI that new sessions run: claude or codex
notify: false              # Desktop notification when Claude starts waiting for you (needs the hooks)
notify_questions: true     # With notify: also for questions between linked sessions
notify_reviews: true       # With notify: also for review requests between linked sessions
```

## Usage

```bash
agent9s                       # Launch TUI dashboard
agent9s new [name]            # Create session (auto-name if omitted)
agent9s pair [-- <task>]      # Open Codex and Claude for this directory, linked for a handoff
agent9s attach <session>      # Attach directly (skip TUI); full session name, e.g. cd-my-project
agent9s status                # Waiting/active counts, used by the tmux status bar
agent9s setup                 # Install helper scripts, configure tmux & Claude Code hooks (backs up both files)
agent9s setup --dry-run       # Show what setup would change, change nothing
agent9s hook <state>          # Record active, waiting or idle; for the Claude Code hooks
agent9s handoff <command>     # Handoff between Codex and Claude; handoff --help lists the commands
agent9s mcp                   # MCP server: tells an MCP client what the sessions do, read-only
agent9s --version             # Show version
agent9s --help                # Show help
```

## Requirements

- **tmux** (session backend)
- **macOS or Linux** (the released binaries need macOS 13 or later)
- **Claude Code** (`claude`) or **Codex CLI** (`codex`), whichever you want to run; the handoff needs both
- **git** (only for the git changes view and the handoff)
- **Go 1.25+** (only for building from source)

```bash
# macOS
brew install tmux

# Ubuntu/Debian
sudo apt install tmux
```

## Development

```bash
make build    # Build to bin/agent9s
make run      # Build and start it
make install  # Install to the bin directory of Go
make test     # Run tests (requires tmux)
make vet      # Run go vet
make fmt      # Format the code
make lint     # Run golangci-lint (must be installed)
make tidy     # Tidy go.mod
make clean    # Remove bin/
make demo     # Re-record demo/demo.gif and demo/handoff.gif (requires vhs, tmux and jq; outside tmux)
```

The Makefile sets the compiler flag `-gcflags=all=-d=mergelocals=0` against the [compiler bug](https://github.com/golang/go/issues/84367) named above. If you run `go build` or `go test` without make, pass it yourself.

### Project Structure

```
agent9s/
├── cmd/           # The commands agent9s and claude-dashboard (old name), both start internal/cli
├── internal/
│   ├── cli/                # Argument parsing, tests of the whole program
│   ├── brand/              # The old and the new name, and where the data is
│   ├── app/                # Bubble Tea model: keys, refresh, attach, notifications
│   ├── ui/                 # Views: list, detail, overview, logs, form, help, handoff
│   ├── styles/             # Lipgloss styles and session colors
│   ├── session/            # Find, create, kill and filter sessions; git branch and changes
│   ├── tmux/               # tmux commands and their output
│   ├── monitor/            # Process table via ps, CPU and memory
│   ├── conversation/       # Reads the .jsonl files in ~/.claude/projects/
│   ├── config/             # YAML configuration
│   ├── setup/              # `setup` command and the helper scripts in the binary
│   ├── handoff/            # Handoff: storage, records and states of links, designs and tasks
│   ├── handoffcli/         # `handoff` commands and the guides for the agents
│   ├── mcpserver/          # `mcp` command: the read-only MCP server
│   └── gitfilter/          # Keeps git from running the filters of a repository
├── docs/                   # Handoff guides and design notes
├── demo/                   # VHS tapes and stand-ins for recording the demos
├── .github/                # CI, release, and the check for the compiler bug
├── install.sh              # Install script
├── alias.sh                # Adds the cdn, cxn and a9 aliases
├── Makefile                # Build, test and the compiler flag
└── .goreleaser.yml         # Release automation
```

### Tech Stack

- [Bubble Tea](https://github.com/charmbracelet/bubbletea) - Elm architecture TUI framework
- [Bubbles](https://github.com/charmbracelet/bubbles) - TUI components (viewport, textinput)
- [Lipgloss](https://github.com/charmbracelet/lipgloss) - Style definitions
- [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) - Protocol of the MCP server
- [tmux](https://github.com/tmux/tmux) - Terminal multiplexer for session persistence

## Contributing

Contributions are welcome! Please open an issue or submit a pull request.

## Star History

[![Star History Chart](https://api.star-history.com/svg?repos=seunggabi/agent9s&type=Date)](https://star-history.com/#seunggabi/agent9s&Date)

## License

[MIT](LICENSE)
