# Handoff: design notes

Handoff lets a Codex session (the **designer**) and a Claude session (the
**implementer**) in the same repository pass designs, questions, results and
reviews to each other through local files. This page fixes the decisions every
part of the code follows. It is off by default; see "Opt-in".

## Rules

1. **Pull only.** A receiver asks for its messages. The dashboard never types
   into a pane, never runs text from a message and never starts an agent.
2. **Nothing changes the working tree.** No commit, merge, checkout or revert.
3. **Off by default.** With handoff not enabled, every existing command, screen
   and key behaves exactly as before.
4. **Roles are guard rails, not a security boundary.** All sessions run as the
   same user, who can edit the files. The checks stop mistakes and hostile
   *content*, not a hostile local user.

## Storage

    ~/.claude-dashboard/handoff/            0700
      <project>/                            0700
        project.json                        0600  path, enabled
        lock                                0600  flock, held while writing
        seq                                 0600  highest sequence ever used
        tmp/                                0700
        log/<seq, 12 digits>-<id>.json      0600  one record, never modified

- `<project>` is the first 16 hex digits of the SHA-256 of the resolved git
  common directory, so all worktrees of a repository share one mailbox and two
  repositories with the same name do not. Outside git it is the resolved
  directory.
- The log is the only source of truth. Links, designs, tasks, questions, read
  marks and reviews are all records; current state is a fold over the log in
  sequence order. Nothing else is cached on disk.
- **Write:** take the lock, check the request key and the state transition,
  write to `tmp/`, fsync, rename into `log/`, fsync the directory. Success is
  reported only after that. Any error removes the temp file and is returned, so
  the same request can be retried after a full disk.
- **Sequence:** assigned under the lock: max(`seq`, highest file) + 1. It is
  never reused, also after a prune. Page cursors are sequence numbers.
- **Request key:** the same key with the same content returns the original
  record; with other content it is a conflict.
- **IDs** are random and match `^[a-z0-9]{16}$`. An ID is checked before it is
  used in a path. Every directory and file below the root must be a real
  directory or a regular file: a symbolic link is refused for reads and writes.
- **Size:** a body is at most 256 KiB, counted in bytes, and valid UTF-8. A
  larger body is refused, never cut.
- **Damaged record:** reported by ID and skipped; other records are still read.
  A task with a damaged record is shown as damaged and accepts no transition.
- **Version:** records carry `v: 1`. A record with an unknown version is refused
  and reported, and the project accepts no writes from this older program.

Record fields: `v, id, seq, key, kind, time, link, task, from, to, reply_to,
body, data`. `from` and `to` hold a session instance ID, its name and its role.

## Sessions and links

- **Instance ID:** a random ID in the tmux session option `@cd_instance`, set
  with `set-option -o` and read back. A session made again under the same name
  has no option and so gets a new ID. Only a command that needs the ID, such as
  linking, creates it; `sessions` and `whoami` show it when it exists.
- **Server ID:** the tmux server's pid and start time. A link stores the server
  it was made on. On another server it is *suspended* until the user confirms.
- **Caller:** the session that owns `$TMUX_PANE` on the server named in
  `$TMUX`. Outside tmux the caller is "external": it may read, and act only
  where a command allows the user to. A `$TMUX` from an earlier server, or a
  pane that cannot be resolved, is an error, not "external".
- **CLIs:** a session is listed once, with every agent CLI running in any of its
  panes. Grouped sessions count as the oldest of them.
- A link joins one codex designer and one claude implementer of the same
  project. Making the same link again returns the existing one. When a target is
  not given and more than one is possible, the candidates are listed and nothing
  is sent.
- States: `active`, `paused`, `suspended`, `closed`. Only `active` delivers new
  work. History stays readable in every state.

## Designs and tasks

A design has immutable versions. Approval names one version; an edited draft is
a new, unapproved version. Sending an approved version over a link creates a
task, whose ID both sides use.

| State | Next |
|---|---|
| `sent` | `accepted`, `rejected`, `cancelled` |
| `accepted` | `waiting_answer`, `blocked`, `submitted`, `interrupted`, `cancel_requested` |
| `waiting_answer` | `accepted` (all questions answered), `interrupted`, `cancel_requested` |
| `blocked` | `accepted`, `interrupted`, `cancel_requested` |
| `submitted` | `changes_requested`, `done`, `cancel_requested` |
| `changes_requested` | `accepted`, `submitted`, `interrupted`, `cancel_requested` |
| `interrupted` | `accepted` (same or new implementer), `cancelled` |
| `cancel_requested` | `cancelled` (implementer confirms, with what is left) |
| `rejected`, `cancelled`, `done` | none |

One table in code holds these transitions, checked under the lock. A task
stores its assignee's instance ID; records from anyone else are refused, which
also covers a late result after a reassignment.

## Commands

`claude-dashboard handoff <noun> [verb] [args]`. Dispatched before the first-run
setup and before stdin is drained, because designs may arrive on stdin.

- `--json` prints one object: `{"version":1,"ok":true,"data":...}` or
  `{"version":1,"ok":false,"error":{"code":"...","message":"..."}}`.
- Exit codes: 0 success, 1 other failure, 2 invalid input, 3 wait timed out,
  4 refused (role, approval, not enabled, link not active), 5 not found,
  6 conflict (state or request key), 7 storage failure, 130 interrupted.
- Control characters in stored text are made visible before they are printed to
  a terminal. JSON output keeps the exact text, escaped.
- An error message names the task ID and the failed step, never body text.

## Opt-in

`handoff enable` in a project turns it on, `handoff disable` turns it off and
keeps the records. `handoff sessions` and `handoff whoami` work without it and
never write anything. All other handoff commands fail with exit code 4 until
then.

## Packages

- `internal/handoff`: storage, records, state, git snapshots. No tmux, no UI.
- `internal/session`, `internal/tmux`: instance, server and caller lookup.
- `internal/handoffcli`: command parsing, output, exit codes.
- `internal/ui`, `internal/app`: display only.
