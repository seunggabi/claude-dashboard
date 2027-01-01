# Commands

`agent9s --help` prints a short form of this page. For the aliases `a9`, `a9c`, `a9x`, `a9p` and `a9h` see [Aliases](install.md#aliases).

```bash
agent9s                       # Launch TUI dashboard
agent9s new [name]            # Create session (auto-name if omitted)
agent9s pair [-- <task>]      # Open Codex and Claude for this directory, linked for a handoff
agent9s pair --detach [-- <task>]   # The same, but stay in this terminal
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

## Create a session

In the dashboard, press `n` and enter a name and a directory. On the command line:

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

### The name

The name goes first, or right after `--path` and `--cli`. Put it before any option meant for the agent: in `new -r abc`, `abc` belongs to `-r`. Any word without spaces in that position is taken as the name; up to v0.24.0 a word after `--cli` or `--path` went to the agent. To start the agent with a one-word prompt or a subcommand and no name, put it after `--`: `new --cli codex -- resume --last`. A quoted prompt with spaces after `--cli` or `--path` is still passed on as a prompt.

`--name NAME` (or `--name=NAME`) sets the name from any position before `--`. With it, a word in the name position that differs, as in `new --name k2 --cli codex review`, is an error rather than a prompt; write `new --name k2 --cli codex -- review`. To pass a `--name` option to the agent itself, put it after `--`.

Session names may contain letters, digits, `_` and `-`. A name derived from a directory has every other character replaced with `-`, so `~/code/my.app` becomes `code-my-app`. Every way to write a `--path` (`~/code/my.app/`, `../my.app`) gives the same name; a symlink keeps its own.

An unnamed `codex` session gets `-codex` at the end (`code-my-app-codex`), whether codex comes from `--cli` or from `cli:` in the configuration, so `claude` and `codex` can each have an unnamed session in one directory. Run the same command again to come back to it. An unnamed `codex` session that a version up to v0.24.0 created without the ending is reused while it runs.

If a session with the same name already exists, `new` attaches to it instead. Without a name it does so only when that session belongs to the same directory: `codex` in `~/app` and `claude` in `~/app-codex` both lead to `app-codex`, and the second one stops with a free name to use.

`--dry-run` prints the session name, path, CLI, command and whether `new` would create the session, attach to an existing one, or stop because the name is taken. Whenever `new` would fail, `--dry-run` prints the same error and exits with status 1.

### Options for the agent

To make `codex` the agent for `new` and for the `n` form, set `cli: codex` in the [configuration](../README.md#configuration).

Flags other than `--name`, `--path`, `--cli` (each also as `--name=NAME`, `--path=DIR`, `--cli=CLI`), `--args` and `--dry-run` are forwarded to the agent. Everything after `--` is forwarded untouched, even a word that looks like a name or one of these flags, and each word stays one argument: `new k2 --cli codex -- "fix the bug; then test"`. The `--` itself is not passed on.

`-h` and `--help` before `--` print the help of agent9s and start nothing; for the help of the agent write `new -- --help`.

The other commands refuse an option they do not know with exit status 2 (`hook` with 1, because Claude Code takes 2 from a hook as an order to stop).

A name or directory that starts with a dash is written as `new --name=-x`, `attach -- -x` and `new --path ./-dir`.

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
