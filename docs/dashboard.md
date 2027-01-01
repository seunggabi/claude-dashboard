# Dashboard: what it shows and all keys

## What it shows

- **Session Dashboard** - All Claude and Codex sessions in one table with real-time status, CPU/memory, and uptime (refreshes every 2s by default).
- **Session Detection** - Lists tmux sessions created by agent9s, any other tmux session with `claude` or `codex` in its process tree, and Claude or Codex processes running in plain terminal tabs.
- **Project** - The PROJECT column is the name of the directory that the session started in, also when its name says something else; the home directory is `~`. Only when the directory is not known is it the session name.
- **Git Branch** - The BRANCH column shows the branch checked out in each session's directory, so clones of the same repository are easy to tell apart. The filter matches it too.
- **CLI Column** - Shows whether a session runs `claude` or `codex`. The filter matches it too. Hidden when the terminal is narrower than 124 columns.
- **Session Colors** - Each session gets a color derived from its name, shown as a marker at the start of its row. When you attach from agent9s, the session name in the tmux status bar (`status-left`) uses the same color. The option is set on that session only.
- **Attach / Detach** (`enter` / `Ctrl+B d`) - Attach to tmux sessions and return to the dashboard on detach. Terminal sessions are read-only: they can be viewed but not attached or killed.
- **Log Viewer** (`l`) - For tmux sessions, the pane scrollback. For Claude in a terminal tab, the conversation history from the `.jsonl` files in `~/.claude/projects/`.
- **Overview** - Press `o` to see every session at once: its title, the last prompt you typed, and its unfinished todos. Read from the Claude Code conversation log, so nothing has to be configured; `codex` sessions show none of this.
- **Git Changes** (`g`) - `git status` and `git diff HEAD` of the session's directory, so you can see what an agent changed without attaching. New (untracked) files are listed by name only, and output over 2 MB is cut. No program that git config names is run for this (fsmonitor, external diff, textconv, filters such as git-lfs), so a file a filter converts can show as changed. If the git configuration has a filter, this needs git 2.31 or newer.

Sessions run inside tmux: close your terminal and they keep running.

## Keys

### List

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

With the [handoff](handoff-start.md) turned on for a project and two sessions linked, the list also shows the role, the partner, the state of the task and the number of unread messages of a session. These keys are added then; `?` lists the ones that work for the selected session. A task that is over is not named there, except `damaged` when one of its records is damaged. The dashboard only reads: it answers, approves and starts nothing.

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

### Detail view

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

### Log viewer

Also shows the git changes (`g`).

| Key             | Action            |
|-----------------|-------------------|
| `↑` / `k`       | Scroll up         |
| `↓` / `j`       | Scroll down       |
| `PgUp` / `PgDn` | Page up / down (macOS: `Fn+↑` / `Fn+↓`) |
| `esc`           | Back to dashboard |
| `q`             | Quit              |

### Inside an attached session

These are tmux bindings added by `agent9s setup`, plus the tmux defaults they build on.

| Key        | Action                                                    |
|------------|-----------------------------------------------------------|
| `Ctrl+B d` | Detach; the session keeps running. Attached from the dashboard, you return to it |
| `Ctrl+B g` | Open the dashboard in a popup; `enter` switches to the selected session, `q` closes it (tmux 3.2+) |
| `Ctrl+S`   | Save the entire pane history to a file in `~/Desktop/`, or in `~` without that directory |
| `F12`      | Toggle mouse mode (ON: scroll with mouse, OFF: easy text select) |
| `Ctrl+B [` | Scroll history in copy mode, `q` to exit                  |

To copy text while mouse mode is on, hold `Option (⌥)` (macOS) or `Shift` (Linux) while dragging.
