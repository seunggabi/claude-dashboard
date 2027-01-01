# agent9s

**[k9s](https://k9scli.io/) for coding agents: one terminal dashboard for your Claude Code and Codex CLI sessions in tmux.** See what each one does, open it, start new ones. Codex can also design and review while Claude does the work.

[![License: MIT](https://img.shields.io/badge/License-MIT-green.svg)](https://opensource.org/licenses/MIT)
[![GitHub Stars](https://img.shields.io/github/stars/seunggabi/agent9s?style=social)](https://github.com/seunggabi/agent9s/stargazers)
[![CI](https://github.com/seunggabi/agent9s/actions/workflows/ci.yml/badge.svg)](https://github.com/seunggabi/agent9s/actions/workflows/ci.yml)
[![Go](https://img.shields.io/badge/Go-1.25+-00ADD8?logo=go)](https://go.dev)
[![Latest Release](https://img.shields.io/github/v/release/seunggabi/agent9s?color=blue)](https://github.com/seunggabi/agent9s/releases)
[![tmux](https://img.shields.io/badge/tmux-required-1BB91F)](https://github.com/tmux/tmux)

<p align="center"><img src="demo/demo.gif" alt="The dashboard with Claude and Codex sessions" width="820"></p>

<sub>The GIFs are recorded with [VHS](https://github.com/charmbracelet/vhs) from the tapes in [`demo/`](demo). Stand-ins run in place of `claude` and `codex`.</sub>

## Install

```bash
brew install seunggabi/tap/agent9s
```

You need tmux, and Claude Code or Codex CLI. [Other ways to install](#other-ways-to-install)

Optional: the short commands, set up once. The full commands always work too.

```bash
source <(curl -fsSL https://raw.githubusercontent.com/seunggabi/agent9s/main/alias.sh)
```

| Type | It runs | For |
|------|---------|-----|
| `a9`  | `agent9s` | the dashboard |
| `a9c` | `agent9s new --cli claude` | **C**laude in this directory |
| `a9x` | `agent9s new --cli codex` | Code**x** in this directory |
| `a9p` | `agent9s pair` | the **p**air: Codex designs, Claude builds |
| `a9h` | `agent9s handoff` | the **h**andoff commands, such as approving a design |

```bash
a9                                     # the dashboard
a9c                                    # Claude in this directory
a9c -c                                 # continue the most recent conversation
a9c -r                                 # pick a conversation to resume
a9c my-project --path ~/code/foo       # a name and another directory
a9x                                    # Codex in this directory
a9x k2 --path ~/code/foo --model o3    # the name first, then other options
a9x k2 -- "fix the bug"                # the name, then a first prompt
a9p -- "Add a --json option"           # Codex designs it, Claude builds it
a9h task list                          # open tasks of the two
```

Each line stands alone. When the session is there already, you go back to it, and options such as `-c` or a prompt are not used.

The first time you open the dashboard or start a session with `a9c` or `a9x`, it offers to set up tmux and the Claude Code hooks; `a9p` and `a9h` do not ask. It shows what would change, and **nothing is changed unless you answer `y`** ([what it does](docs/install.md#setup)).

> **This was `claude-dashboard` up to v0.27.1.** What you have keeps working: see [Coming from claude-dashboard](#coming-from-claude-dashboard).

## What you can do with it

### Several projects at once: who waits for me?

```bash
cd ~/api && a9c      # Claude starts; leave it with Ctrl+B d
cd ~/web && a9x      # Codex in another project; Ctrl+B d
a9                   # both in one list
```

You see one row for each session, with its branch, CPU, memory and status: `● active`, `◎ waiting` or `○ idle`. Look for the amber `◎ waiting`: `enter` opens that session, and `Ctrl+B d` brings you back to the list. `/` searches names, projects, paths, branches, statuses and CLIs.

Agents that you started without agent9s are listed too. Those outside tmux can be viewed, but not opened or ended.

<a id="handoff-between-codex-and-claude-off-by-default"></a>

### Codex designs, Claude builds, Codex reviews

One command opens both, linked. It needs `git`, `codex` and `claude`. Run it in your git repository, in a terminal **outside tmux**; inside a session it is refused.

```bash
cd ~/app
a9p -- "Add a --json option to status"   # the task comes after --
```

<p align="center"><img src="demo/pair.gif" alt="One command starts Codex and Claude; the user approves the design" width="820"></p>

```mermaid
flowchart LR
    A["You: a9p with the task"] --> B["Codex writes a design"]
    B --> C["You: a9h design review"]
    C --> D["Claude does the work"]
    D --> E["Codex reviews"]
    E -->|asks for changes| D
    E -->|approves| F["You: look at it and commit"]
    classDef you fill:#fde68a,stroke:#b45309,color:#1f2937
    class A,C,F you
```

The yellow steps are yours:

1. **Start.** `a9p` shows its plan and asks once before it turns the handoff on for this repository. Then Codex opens. Without a task, Codex asks you for one. If one of the two sessions was running already, `a9p` prints an instruction: write it to that session yourself. In a directory that is new to them, both programs first ask whether you trust it: answer in each session.
2. **Approve.** When the design is there, leave Codex with `Ctrl+B d` (`a9p --detach` does not open it at all) and run, outside tmux again:

   ```bash
   a9h design review
   ```

   It shows the whole design and asks; only `y` or `yes` approves. That is all: Codex waits for your approval and sends the task to Claude.
3. **Commit.** This shows at any time what waits for you, what the agents do and what is finished:

   ```bash
   a9h next
   ```

   When the task is `done`, the changes are in your checkout. Look at them and commit them yourself.

Good to know:

- The handoff is **off by default**, and only you can turn it on. Nothing is merged or committed for you.
- The sessions pass their messages through local files. Nothing is typed into a running session.
- To see both at once, open a second terminal window and run the `agent9s attach` command that `a9p` prints.
- If something fails, run `a9p` again: it goes on with what is there. `a9p --dry-run` only shows the plan.
- `a9h disable` turns it off and keeps the records.
- The roles are guard rails against mistakes, not a security boundary.
- Codex must not use its [shared background server](docs/status.md#codex-sessions). `a9p` and `a9x` see to that; a Codex you start yourself needs `codex --no-daemon`.
- One small task was run from design to review with the real Codex 0.180.0 and Claude Code, on macOS. The automated tests use stand-in programs.

The dashboard shows who works on what, the design, the questions and the result:

<p align="center"><img src="demo/handoff.gif" alt="The dashboard with a handoff between a Codex and a Claude session" width="820"></p>

Read more: [all steps with their output](docs/handoff-start.md), [when a task is stuck](docs/handoff-start.md#when-a-task-is-stuck), [separate worktrees](docs/handoff-worktrees.md), [design notes](docs/handoff.md). `a9h --help` lists all commands.

### Close the terminal, come back later

Sessions run in tmux. They keep running when you leave them or close the terminal, and go on after you closed the laptop.

```bash
a9                   # the list is still there; enter opens a session
a9c                  # or go straight back to the Claude of this directory
```

After a restart of the computer the sessions are gone, but you can go on with the conversations:

```bash
a9c -c                     # Claude: continue the most recent conversation here
a9x -- resume --last       # the same for Codex
```

`o` in the dashboard shows the title, your last prompt and the open todos of each Claude session, so you know where you were.

### Claude and Codex in the same directory

```bash
cd ~/app
a9c                  # session cd-app
a9x                  # session cd-app-codex
a9x k2 -- "fix the bug"   # a third one, with a name and a first prompt
```

Each has its own session, and the same command opens it again. They share the files of the directory, so give them different work or use git worktrees. Names, paths and options: [Commands](docs/commands.md#create-a-session).

### See what an agent changed

Select a session in `a9` and press `g`: `git status` and `git diff HEAD` of its directory, so staged changes too, without opening the session. `l` shows its output.

### Be told when an agent needs you

- **Status bar.** After `agent9s setup`, tmux shows how many sessions wait and work.
- **Popup.** `Ctrl+B g`, also from `agent9s setup`, opens the dashboard over any tmux session; `enter` switches to the one you select.
- **Desktop notification.** Set `notify: true` in the [configuration](#configuration). You get one each time Claude, in tmux, asks for permission or asks a question. It needs the [hooks](#exact-status-with-claude-code-hooks).

Details: [Status and notifications](docs/status.md).

### Ask an agent about the others

```bash
claude mcp add --scope user agent9s -- agent9s mcp
```

Then ask Claude "which sessions wait for me?". The MCP server only reads, but the names, paths, titles and todos of your sessions go to the client that asks, and to its model. Codex and desktop clients: [MCP server](docs/mcp.md).

### JetBrains IDEs: Agent Tabs

The [Agent Tabs](https://plugins.jetbrains.com/plugin/37068-agent-tabs) plugin ([source](https://github.com/seunggabi/jetbrains-agent-tabs)) is for many open projects in IntelliJ IDEA, PyCharm or another JetBrains IDE. Settings → Plugins → search **Agent Tabs**.

- Opening a project runs `agent9s new` in a terminal tab of that project.
- Each tab title shows the branch and the session state (⏳ active, ❓ waiting, ✓ idle). It comes from the [hooks](#exact-status-with-claude-code-hooks). A background tab that stops for input or finishes gets ● and a macOS notification.
- Tabs are sorted (release branches last) and switched with Cmd+1…9 / Cmd+[ ]. Cmd+0 opens a panel with model, context, tokens, `/compact` and a handoff prompt per session.

It works best with macOS merged window tabs. It was called Branch Tab Title before.

## Keys

| Key | In the dashboard |
|-----|------------------|
| `enter` | Open the session; `Ctrl+B d` leaves it again |
| `n` | New session |
| `/` | Filter by name, project, path, branch, status or CLI |
| `g` / `l` | Git changes / output |
| `o` / `d` | Overview of all sessions / details of one |
| `K` | End the session (asks first) |
| `?` / `q` | All keys / quit |

`Ctrl+S` in a session saves its whole output to a file, and `F12` turns the mouse off to select text; both come with `agent9s setup`. [All keys](docs/dashboard.md#keys)

## Codex CLI sessions

`a9x` starts one. To make Codex the agent for `agent9s new` and the `n` key, set `cli: codex` in the [configuration](#configuration).

The hooks below are for Claude Code only. The status of a Codex session is read from the screen, and the overview (`o`) shows nothing for it. [All limits](docs/status.md#codex-sessions)

## Exact status with Claude Code hooks

Without hooks the status is a guess from the screen. With them, a session shows `waiting` as soon as Claude asks for permission or asks a question, and `active` while Claude works, even when its output is quiet.

`agent9s setup` adds exactly these hooks to `~/.claude/settings.json`. It keeps your other settings and hooks, and skips any event that already runs `agent9s hook`. To add them by hand, merge this into the `hooks` key of that file:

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

[How the status is decided](docs/status.md)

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

## Other ways to install

### Install script

```bash
curl -fsSL https://raw.githubusercontent.com/seunggabi/agent9s/main/install.sh | bash
```

It asks once whether to star this repo on GitHub; **nothing is starred unless you answer `y`** ([the full text](docs/install.md#the-question-about-a-star)).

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

To upgrade, see [Upgrade](docs/install.md#upgrade).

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

## Coming from claude-dashboard

agent9s is `claude-dashboard` under a new name, since it manages Codex sessions as well.

- The command `claude-dashboard`, your hooks, key bindings, settings and running sessions keep working.
- `cdn` and `cxn` keep working too. Run the alias line under [Install](#install) again to get the new ones.
- With Homebrew, run `brew upgrade seunggabi/tap/agent9s` once, with the full name. Then run `agent9s setup` once.

[What changes and what stays](docs/coming-from-claude-dashboard.md)

## Reference

| Page | What is in it |
|------|---------------|
| [Install, set up and upgrade](docs/install.md) | Install script, what setup changes, aliases, upgrade |
| [Commands](docs/commands.md) | All commands, session names, options for the agent |
| [Dashboard](docs/dashboard.md) | What it shows, all keys |
| [Status and notifications](docs/status.md) | How a status is decided, notifications, limits with Codex |
| [MCP server](docs/mcp.md) | Tools, what they tell, clients |
| [Handoff: start](docs/handoff-start.md) | Codex and Claude in one directory, step by step |
| [Handoff: separate worktrees](docs/handoff-worktrees.md) | Claude in a worktree of its own |
| [Handoff: design notes](docs/handoff.md) | The decisions behind it |
| [Coming from claude-dashboard](docs/coming-from-claude-dashboard.md) | What the rename changes |
| [Development](docs/development.md) | Build, test, project structure |

## Contributing

Contributions are welcome! Please open an issue or submit a pull request. [Development](docs/development.md) says how to build and test.

## Star History

[![Star History Chart](https://api.star-history.com/svg?repos=seunggabi/agent9s&type=Date)](https://star-history.com/#seunggabi/agent9s&Date)

## License

[MIT](LICENSE)
