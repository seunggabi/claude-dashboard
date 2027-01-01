# Install, set up and upgrade

The ways to install are in the [README](../README.md#install). This page has the details.

## Install script

The script installs the binary to `~/.local/bin`. To install it under a different name:

```bash
curl -fsSL https://raw.githubusercontent.com/seunggabi/agent9s/main/install.sh | bash -s -- --name <your-binary-name>
```

### The question about a star

When the install finishes in a terminal, the script offers once to star this repo on GitHub with your `gh` login (`[y/N]`, default no). **Nothing is starred unless you answer `y`.** If you have already starred it, you are not asked; if `gh` is missing or not signed in, you only see the link. It is offered a single time, so re-running the installer to upgrade never asks again. To turn it off, set `AGENT9S_NO_STAR=1` (for example `curl -fsSL ... | AGENT9S_NO_STAR=1 bash`). It is asked only when both input and output are a terminal (so never in CI, in scripts or with output redirected to a file) and never as root or when the `CI` environment variable is set. If you do not answer within 30 seconds, it counts as no.

## Setup

The first time you run the dashboard, `agent9s new` or `agent9s attach` in a terminal, agent9s offers to set up its tmux integration. It shows exactly what would change and asks `[y/N]`. **Nothing is modified unless you answer `y`.** The other commands, such as `pair`, `handoff` and `mcp`, do not ask. If you decline, you are not asked again; run `agent9s setup` whenever you want it.

Setup:

- installs three helper scripts to `~/.local/bin/`
- backs up your existing `~/.tmux.conf` to `~/.tmux.conf.agent9s-bak-<timestamp>`, then appends an `agent9s` block: `F12` mouse toggle, `Ctrl+S` history save, `Ctrl+B g` dashboard popup, a status bar with waiting/active session counts and version info, mouse mode on, and a 50,000-line scrollback. It replaces your own `status-right`, `terminal-overrides` and bindings of these keys, and your values of `history-limit`, `mouse`, `status-interval` and `status-right-length`
- backs up your existing `~/.claude/settings.json` to `~/.claude/settings.json.agent9s-bak-<timestamp>`, then adds the Claude Code hooks shown in [Exact status with Claude Code hooks](../README.md#exact-status-with-claude-code-hooks), which report each session's exact state. Your other settings and hooks are kept, and an event that already runs `agent9s hook` is left alone; hooks of `claude-dashboard`, the old name, are renamed

To preview the changes without applying them, run `agent9s setup --dry-run`. To never be offered setup (for example on a shared machine), set `AGENT9S_NO_SETUP=1`. When there is no terminal (pipes, scripts, Claude Code hooks), setup is never offered.

## Aliases

```bash
source <(curl -fsSL https://raw.githubusercontent.com/seunggabi/agent9s/main/alias.sh)
```

The bash 3.2 that comes with macOS reads nothing from `source <(...)` and gives no error. There, use `eval "$(curl -fsSL https://raw.githubusercontent.com/seunggabi/agent9s/main/alias.sh)"`.

This adds the aliases to the rc file of your shell, such as `~/.zshrc`. An alias of your own with one of these names is left alone.

| Alias | Runs |
|-------|------|
| `a9`  | `agent9s` |
| `a9c` | `agent9s new --cli claude` |
| `a9x` | `agent9s new --cli codex` |
| `a9p` | `agent9s pair` |
| `a9h` | `agent9s handoff` |

Everything that [`agent9s new`](commands.md#create-a-session) takes can follow `a9c` and `a9x`:

```bash
a9c my-project --path ~/code/foo       # name and directory
a9c -r                                 # resume, with the picker of claude
a9c -c                                 # continue the most recent conversation
a9c my-project -r                      # resume in a session with this name
a9x                                    # codex in this directory
a9x k2                                 # codex session named k2
a9x k2 --path ~/code/foo --model o3    # name first, then other options
a9x k2 -- "fix the bug"                # name, then a prompt for codex
```

### The older cdn and cxn

`cdn` (`agent9s new`) and `cxn` (`agent9s new --cli codex`) are not added any more. The lines that you have keep working. Set up before the rename? Once `agent9s` is installed, run the line above again: it changes the `cdn` and `cxn` lines it wrote for `claude-dashboard` to `agent9s`, and leaves aliases of your own alone.

`cdn` runs the agent that `cli:` names in the [configuration](../README.md#configuration); `a9c` always runs Claude.

## Upgrade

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
