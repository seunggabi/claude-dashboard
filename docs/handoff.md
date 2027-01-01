# Handoff: design notes

Handoff lets a Codex session (the **designer**) and a Claude session (the
**implementer**) in the same repository pass designs, questions, results and
reviews to each other through local files. This page fixes the decisions every
part of the code follows. It is off by default; see "Opt-in".

## Rules

1. **Pull only.** A receiver asks for its messages. The dashboard never types
   into a pane, never runs text from a message and never starts an agent. The one
   command that starts agents for the user is `agent9s pair`: only the user can run it,
   outside tmux, and a new agent gets its role as its start prompt.
2. **Nothing changes the working tree.** No commit, merge, checkout or revert.
3. **Off by default.** With handoff not enabled, every existing command, screen
   and key behaves exactly as before.
4. **Roles are guard rails, not a security boundary.** All sessions run as the
   same user, who can edit the files. The checks stop mistakes and hostile
   *content*, not a hostile local user. An agent that wants to can still act as
   another session or as the user: by running a command in a pane of that session,
   by starting a process that hides where it comes from, or by writing to the log.

## Storage

    ~/.agent9s/handoff/                     0700
      <project>/                            0700
        project.json                        0600  v, path, enabled
        lock                                0600  flock: exclusive to write, shared to read
        seq                                 0600  highest sequence at the last prune
        pruning                             0600  files of a prune that has not finished
        tmp/                                0700
        log/<seq, 12 digits>-<id>-<link>-<task>.json
                                            0600  one record, never modified

- **Before the rename** the directory was `~/.claude-dashboard/handoff`. Where that is, it
  stays in use, and nothing is moved: a program of an older version may still run, and
  a second mailbox would split the records.
- `<project>` is the first 16 hex digits of the SHA-256 of the resolved git
  common directory, so all worktrees of a repository share one mailbox and two
  repositories with the same name do not. Outside git it is the resolved
  directory.
- **Which git directory:** the files of a checkout may be hostile, so a `.git`
  file is followed only when the git directory it names points back: a worktree
  is registered in `<common>/worktrees/<name>/gitdir`, a submodule in
  `core.worktree`. Otherwise (broken or foreign `.git` file, `.git` as a symbolic
  link, `--separate-git-dir`, a moved worktree before `git worktree repair`) the
  top directory of the checkout is its own project. A `commondir` file in a plain
  `.git` directory is ignored. Git itself is not run for this.
- **Two mailboxes in one repository:** with `--separate-git-dir`, a symbolic link
  as `.git`, or a bare repository in `.bare` with a `.git` file next to it, the git
  directory does not name its checkout. The top directory then has its own
  mailbox, and the linked worktrees share the one of the git directory. Sessions
  that work together must both be in linked worktrees or both in the top
  directory. `handoff enable` prints the project path to make this visible.
- Link and task in a file name may be empty. They are there so that a file with
  unreadable content still tells which task it belongs to.
- This form of the file names is the same in every version, so that an older
  program always sees which sequences are used. Names that start with a dot are
  ignored. Any other name is reported as damaged. It is mostly a leftover of an
  editor or a sync tool and then changes nothing else.
- **Renamed records:** a name of another form that starts with 12 digits and `-` may
  be a renamed record. What it said is not known, not even to which task or design it
  belonged. So its sequence stays used, and whatever it could have made wrong is
  refused with exit code 7 and the name of the file: a new version of an older design
  (it may be a newer version), sending an older version (it may be a task with that
  version), and accepting a task whose state last changed before it (it may be the
  start, and the work would be done twice). Designs and tasks made after it are not
  affected, nor is any other command.
- A file with a name of the right form but an unknown version or above the size limit
  may come from a later version: it is reported, and the project accepts no writes.
- Only a missing root or project directory means "never enabled". A missing
  `log/` in a project with a `project.json` is an error, also for `enable`: a new
  log would use sequences again. A missing `tmp/` is created by the next writer.
- Modes that let other users in are tightened on the next use; when that fails,
  the mailbox is refused.
- The log is the only source of truth. Links, designs, tasks, questions, read
  marks and reviews are all records; current state is a fold over the log in
  sequence order. Nothing else is cached on disk.
- **Write:** take the lock, check the request key and the state transition,
  write to `tmp/`, fsync, rename into `log/`, fsync the directory. Success is
  reported only after that. Any error removes the temp file and is returned, so
  the same request can be retried after a full disk. When only the last sync fails,
  a record without a request key is taken back for the same reason; one with a key
  stays and is found by the retry. A command whose output cannot be written fails as
  well, with exit code 1: its record is stored then.
- **Read:** take the shared lock. Listing a directory while files are added may
  show a new file and miss an older one, and a cursor would pass that one for
  ever. Under the lock no sequence is assigned but not yet in the log. Waiting
  for the lock ends with an error after 30 seconds.
- **Sequence:** assigned under the lock: max(`seq`, highest file) + 1. It is
  never reused, also after a prune. Page cursors are sequence numbers.
- **Request key:** one name space per project. The same key with the same content
  returns the original record; with other content it is a conflict. Session names
  are not part of the content. A key is forgotten when its record is pruned.
- **Read mark:** a record of kind `read` from the receiver, with the message in
  `reply_to`. Listing never writes one.
- **Prune:** removes finished tasks, and plain messages that were read or had no
  receiver, each task or thread in one step and only when its newest record is old
  enough. Unread records of a finished task go with it. A task that was rejected or cancelled goes
  as a whole, since its version may be sent again anyway. Of a task that is `done`,
  the record that sent it and the one that ended it stay, with their read marks:
  without them the same version could be sent and built twice. `task show`, `task
  history` and `thread` say that records between them were removed. One with more than 10000 records stays, since
  it cannot go in one step. Tasks in progress, unread messages, damaged
  files and other kinds (links, designs) stay. The list of files is stored in
  `pruning` first; from then on readers skip them, and the next writer finishes
  the work if the process died. A large prune is done in steps of whole tasks and
  threads with at most 10000 files; after a crash the later steps are still there.
- **IDs** are random and match `^[a-z0-9]{16}$`. An ID is checked before it is
  used in a path. Every directory and file below the root must be a real
  directory or a regular file: a symbolic link is refused for reads and writes.
- **Size:** a body is at most 256 KiB, counted in bytes, and valid UTF-8. A
  larger body is refused, never cut. `data` has the same limit.
- **Damaged record:** reported by ID and skipped; other records are still read.
  A task with a damaged record is shown as damaged and accepts no records.
- **Version:** records carry `v: 1`. A record with an unknown version is refused
  and reported, and the project accepts no writes from this older program.

Record fields: `v, id, seq, key, kind, time, link, task, state, from, to,
reply_to, body, data`. `from` and `to` hold a session instance ID, its name and
its role (`designer`, `implementer` or `user`). `state` is the state that the
task enters with this record, so a question or a result and its state change are
one write. The ID of a link or task is the ID of the record that started it.

## Sessions and links

- **Instance ID:** a random ID in the tmux session option `@cd_instance`, set
  with `set-option -o` and read back. A session made again under the same name
  has no option and so gets a new ID. Only a command that needs the ID, such as
  linking, creates it; `sessions` and `whoami` show it when it exists.
- **tmux session ID** (`$3`): a link stores it for both ends when it is made and when
  it is confirmed. It stays through a rename, is not given again while the server
  runs, and cannot be changed, unlike the option. On another server it says nothing.
  A session that carries an instance ID recorded for another `$N` has a bad ID: it
  cannot act, cannot be linked and is not taken for that session. Without a recorded
  `$N`, an ID that two sessions carry identifies neither.
- **Server ID:** the tmux server's pid and start time. A link stores the server
  it was made on. On another server it is *suspended* until the user confirms.
- **Caller:** the session that owns `$TMUX_PANE` on the server named in
  `$TMUX`, and only for a process that runs below that pane: the shared background server
  of Codex runs the commands of every session with the pane of the first one. Any other
  process is refused, also one that was detached from the pane (`nohup ... &` and an ended
  shell). Without `ps`, as in the sandbox of Codex on macOS, it is an error. Where `ps`
  works but does not show the tmux server, as in a container, the parents cannot be read,
  and `$TMUX_PANE` alone counts. Outside tmux the caller is "external": it may read, and act only
  where a command allows the user to. A `$TMUX` from an earlier server, or a
  pane that cannot be resolved, is an error, not "external".
- **Codex is started with `--no-daemon`** by `pair`, `new` and the dashboard, when
  `codex --help` lists it.
- **No answer is not "none".** tmux says that no server runs also when a busy one
  refuses a connection. In a session, and where a session has to be found, that is an
  error to try again. For the user outside tmux it may be true, so the reading
  commands go on, say that no server answered, and take no session for ended, unless
  the server it was on runs no more (see **Gone** below). A tmux that hangs is an
  error for them too, after 5 seconds. No message advises a
  change after a call that failed.
- **CLIs:** a session is listed once, with every agent CLI running in any of its
  panes. Grouped sessions count as the oldest of them.
- A link joins one codex designer and one claude implementer of the same
  project. Making the same link again returns the existing open one, also when it
  is paused. A session with both CLIs can take either role, but not both in one
  link. The project of a session is that of its tmux start directory, and it must
  be the project the command is run in. Without an absolute start directory
  it is refused.
- **Target:** when none is given, a session must have exactly one open link in
  its role. Otherwise the candidates are listed and nothing is sent. Paused,
  suspended and gone ones count too, so that a message for a paused session never
  goes to another one. Close a link to drop it from the choice.
- States: `active`, `paused`, `suspended`, `closed`; when several apply, the last
  of them is shown. Only `active` delivers: every record that one session sends to
  the other needs an active link, checked under the lock. The user's own changes
  to a task (cancel, interrupt, assign), read marks and the approval of a result do
  not. History stays readable in every state.
- **Lost ID:** a session that is there without the instance ID it was linked with
  cannot act and gets nothing. `link status` and its own commands say so, with the
  command that gives the ID back.
- **Gone:** a session whose instance ID is not on the running tmux server has
  ended. Its link stays as it is, but nothing can be sent to that session.
  For the recovery of a task that is stricter: a session has ended only when tmux
  answered and does not have its ID, on the server on which the session was linked,
  or when that server no longer runs: no process has its PID. So a task can be closed
  from a plain terminal after `tmux kill-server`, when no server runs at all. When no
  server answers and that PID is in use, when the caller is on another server, or when
  a session has an unusable ID, it is *unknown*, and nothing that needs a session to
  be gone is done.
- **One machine only:** use the handoff log of a project from one machine only, and
  not from two machines or containers that share a home directory. A PID says nothing
  on another machine: a session that is alive looks ended there, and its task can be
  closed or given away. This is not detected, since the ID of a tmux server is its PID
  and start time and does not name the machine.

### Links in the log

Kinds `link`, `link.confirm`, `link.pause`, `link.resume` and `link.close`. They
have no receiver, so they are in nobody's list of messages. The first and the second
hold `server`, `designer` and `implementer` in `data`, and so does `link.pause`, for
the case that the first record or a confirmation gets damaged. A change that is
already made writes no record. A record that breaks the rules below has no effect.

A damaged record that names a link and no task may have been a pause or the end of
that link, but also a plain message: its kind cannot be read. The link is then
suspended until the user confirms it, and an earlier pause that cannot be read is
lost with that. A pause that can be read stays. `link confirm` warns when it
confirms a link with such damage (`warning` in JSON): `link status` shows who has
paused the link, and a pause that is missing has to be made again. If the damaged
record was a confirmation and no pause came after it, the log does not tell the new
instance IDs, so a session that was renamed since is not recognised: it can make a
new, active link, also when the link was paused before that confirmation. When the
first record is damaged, the link cannot be used and a new one has to be made. If
the link was paused by someone other than the session that asks, as far as its other
records tell, that session cannot make it, by the same rule as for a held link
below: the user can, and so can a session whose pause is the only one. Once one of
them has done so, or when the pause record is damaged too, that pause no longer
counts. Links between other sessions are not affected, unless both have the names of
the two: they are taken for the same sessions.

### Who may change a link

| Command | User | Its two sessions | Other sessions |
|---|---|---|---|
| `enable`, `disable` | yes | no | no |
| `link create` | yes | yes, for itself, unless a held link joins the same two | no |
| `link pause` | yes | yes | no |
| `link resume` | yes, ends every pause | only its own pause | no |
| `link close` | yes | yes, unless the link is held | no |
| `link confirm` | yes | no | no |
| `link status` | yes | yes | yes |

- **Held** means, for a session: suspended, or paused by anyone but itself. A
  session could otherwise end such a hold by closing the link and making it again.
  A close record of a session on a link that someone else paused has no effect. On
  a link with a damaged record it counts: only the command refuses to write one
  there, so damage that is found later never opens a closed link. It counts whatever
  the ID of the session, because the damaged record may have been a confirmation,
  which changes the IDs. The same goes for
  a link of an earlier server, since the log does not tell which one was running. A
  `link` record is accepted without a look at other links, because no command can
  write one that breaks this. For `link create`, a held link joins the
  same two when each end has the instance ID or the name of one of its ends, in
  either role. This also refuses a session that was ended and started again, until
  the user acts. The held link itself is returned as it is. A session with
  another name is another session.
- **The user** is a caller with neither `$TMUX` nor `$TMUX_PANE`, with no agent
  CLI and no tmux server among the processes that started it. A caller below any tmux
  pane is that session, also in a pane with only a shell. Everything else is
  nobody and is refused: an agent outside tmux, `tmux run-shell`, a tmux hook, and
  a pane that cleared the variables.
- **What this cannot prove:** that a person typed the command. A process that
  cleared the variables and was detached from its parents (`nohup ... &` and an
  ended shell, `launchd`, `cron`) looks like the user, and so does a program that
  is not a known agent CLI. Agents and tmux are known by the name of the program.
  The other way round, a terminal that was opened from a tmux pane may be taken
  for tmux. See rule 4: this stops an agent that follows a wrong idea, not one
  that wants to get around it.

### Pause, close and restart

- **Pause:** what is sent during a pause is refused and not stored, so there is
  nothing that a resume could send. The sender has to send again. What was
  delivered before the pause can still be read.
- **Close:** final. The same sessions can be linked again and get a new link ID.
  Open tasks of a closed link stay open; the user can cancel them, or assign them
  to another link.
- **Restart:** no record is written; a link is suspended because its server is not
  the running one. All its sessions have ended with the old server.
- **Confirm:** after a restart, looks up the sessions that now have the two stored
  names. On the same server (after a damaged record) it goes by the instance IDs
  instead, since another session may have taken a name; if one has ended, it is
  refused. The CLIs and the project are checked as for a new link. Then the
  instance IDs and the server are bound to the same link ID. The time of the link and a pause
  stay. If a name is missing, or another open link joins the two sessions already,
  it is refused: make a new link. Confirming a link that is not suspended changes
  nothing.
- **After a confirmation** nothing moves by itself. A task still belongs to the old
  sessions until the user assigns it, under the rules in "Designs and tasks".
  `link status` names the open tasks that need that. Messages to an old session
  stay in the history and are not messages to the new one.

## Designs and tasks

A design has immutable versions. Approval names one version; an edited draft is
a new, unapproved version. Sending an approved version over a link creates a
task, whose ID both sides use.

- **Text:** Markdown with five `##` sections: "Goal", "Out of scope", "Files to
  change", "Done conditions", "Verification commands". All are needed and none may
  be empty ("None" is an answer). Other headings are allowed. Headings in code
  blocks and comments do not count, nor do comments count as content. Everything
  that is missing or wrong is reported at once, by line and section, without
  quoting the text. The text is stored byte for byte; it must be UTF-8. What it
  says is read from it again when needed, and a digest of the conditions and paths
  is stored: if a later program reads others from the same text, the version
  cannot be used. It is listed with its design, keeps its number, and while it is
  the newest one nothing can follow it and no older version can be approved. The
  commands are shown, never run. Comments are left out wherever they stand, except
  in code; one that is not closed is reported, like a code block. Both end with the
  list item they are in, so the items after it are still read.
- **Version:** a record of kind `design`, with the version before it in `reply_to`.
  The ID of a design is that of its first version; where one version is meant, an
  ID means exactly that version. A new version must follow the newest one,
  otherwise it is a conflict. Its number and condition IDs are never given twice:
  after a damaged record that may be a newer version (its name starts with a higher
  sequence than the last readable version has, and it has no link and no task) a
  new version is refused, with the ID or file name of that record. The text can be saved as a new design.
- **Done conditions** are the top-level list items, at most 200, each one only
  once. A heading or a rule such as `* * *` ends an item. They get the IDs `c1`, `c2`, ... in the data of the version, not in the
  text. A condition with the same text as in any earlier version, white space
  aside, keeps that ID. A reworded one gets a new ID, because the proof of the old
  one may not hold for it.
- **Paths** are list items, one path each, in backticks if a note follows, at most
  500. They are relative to the top of the checkout. Refused are absolute paths,
  `~`, `..`, backslashes, control characters, `.git`, and symbolic links that lead
  out of the checkout, into `.git` or nowhere. A path allows itself and everything
  below it; `*` and `?` match within one name, `**` as a whole name matches any
  number of directories, and `.` is everything. Brackets and braces are ordinary
  characters. In a pattern, links are tested up to the first wildcard.
- **Git base:** the commit and branch of the author's checkout, not of the main
  worktree. The branch is empty on a detached HEAD, the commit before the first
  one. Outside git there is no base. A repeated request keeps its first base.
- **Approval:** a record of kind `approval` for exactly one version, which must be
  the newest one at that time. The user approves from outside
  tmux, by the same rule as for links ("Who may change a link"), or the designer
  session does when the user told it to, which is recorded. The
  implementer never does. An approval stays valid for its version when a newer
  draft exists, and never covers that draft.
- **Attachments** are UTF-8 text files of the checkout, stored with the version;
  together they have room for 240 KiB as JSON. One that does not fit is reported
  by name with the other problems. Files that match a rule below are
  not attached; only their paths are stored and shown. The rules are a safety net
  and no guarantee: a password in a file with a harmless name is not found, so the
  preview has to be read: like `design show`, it prints the content of each attached
  file. Each line of a file starts with `| `, and the lines around it carry the
  version ID, which did not exist when the text was written. Names count in any letter case, without a backup ending
  (`~ .bak .old .orig .save .swp`), also with a dot in front (`.id_rsa`), and also
  for the target of a symbolic link.
  - Environment: `.env*`, `*.env`, `*.env.*` (also examples), `env`, `env.local`,
    `env.*.local`, `env.dev*`, `env.prod*`, `env.stag*`, `env.test`.
  - Keys: `id_rsa*`, `id_dsa*`, `id_ecdsa*`, `id_ed25519*` (not `id_*.pub`),
    `*.pem`, `*.key`, `*.p8`, `*.p12`, `*.pfx`, `*.ppk`, `*.jks`, `*.keystore`,
    `*.kdbx`.
  - Logins: `.netrc`, `_netrc`, `.npmrc`, `.yarnrc.yml`, `.pypirc`,
    `.git-credentials`, `.pgpass`, `pgpass.conf`, `.my.cnf`, `.mylogin.cnf`,
    `.htpasswd`, `.vault-token`, `.dockercfg`, `.dockerconfigjson`, `.s3cfg`,
    `.boto`, `*.token`, `kubeconfig*`, `*.kubeconfig`, `.docker/config.json`,
    `.config/gh/hosts.yml`.
  - Terraform: `*.tfvars`, `*.tfvars.json`, `*.tfstate`, `*.tfstate.*`,
    `.terraformrc`, `terraform.rc`.
  - Everything below `.ssh`, `.gnupg`, `.aws`, `.kube` and `.azure`.
  - A name with "credential" or "secret" in it and no ending or one of `.json .yml
    .yaml .toml .ini .cfg .conf .properties .xml .csv .txt`.
  - Content: the first line of a private key (PEM, OpenSSH, PGP, SSH2, PuTTY), or
    `"type": "service_account"`. Files above 1 MiB are refused unread.

- **Sending:** the designer session sends one approved version over one active
  link. That is a record of kind `task` with the version ID in `data`, and its ID
  is the task ID for both sides. The approval, the link and earlier tasks are
  checked under the lock. A version has one task at a time: sending it again over
  the same link to the same session returns that task, anything else is a conflict,
  and after a rejection or a cancellation it can be sent again. So when the link of
  a task that was not accepted is closed and a new one made, the user cancels the
  task first. If a record of
  the task is damaged, the task can neither go on nor be cancelled, and a new version
  has to be saved and sent. If a damaged record may be that task, a new version has to be saved,
  or a new design when the record was renamed. The user approves and previews, but does not
  send: a task belongs to a designer session.
- **Taking back:** while a task is `sent`, the designer (over an active link) or the
  user cancels it with a record of kind `task.cancel`, which has no receiver.
  What sent a task that is over is not among the unread records, so nothing is left
  in the inbox.
- **Waiting:** an implementer session asks for the tasks that it can accept: those
  that are `sent` to it, and interrupted ones that the user assigned to it since.
  The wait looks at the state again and again, not at arrivals, so nothing is
  missed between two looks. It writes nothing: a task is returned until it is
  accepted or rejected. It uses the checks of accepting, so a task that would be
  refused is not returned again and again:
  - While the link of a task delivers nothing or its designer has ended, the wait
    goes on, since the user may change that.
  - A task that is stuck, because of a renamed record or a design that cannot be
    read, needs the user. When there is no other task, the wait ends at once with exit
    code 7 and names the task, the file and what the user can do.

  A start on another commit is not checked here. The wait ends with exit code 3 when
  the time is over (then it names what waits, links that deliver nothing and damaged
  tasks), at most a second late even if the mailbox is locked; with 130 on Ctrl-C;
  and with 4 when handoff is turned off or the last open link of the session is
  closed.
- **Waiting for an approval:** a designer session waits with `design wait` until one version
  is approved. Like the other waits it only reads, and has their time limit and exit codes:
  approving and sending stay commands of their own. It ends with exit code 6 when the
  version is not approved and a newer one exists, and with 4 when handoff is turned off or
  the last open link of the session is closed.
- **Accepting:** the implementer starts a task with a record of kind `task.accept`,
  over an active link, while the task is `sent` or `interrupted`. That is decided
  under the lock: of several processes, also of one session, one starts and the
  others get a conflict. A task that is accepted already is never reported as a
  success. The approved version must still be readable. A renamed record after the
  last change of the state may have been the start, so the task is then not started.
  The record that sent the task is no longer unread for the session that accepted
  it. No read mark is written; it stays in the history.
- **Commit of the start:** the commit of the checkout in which the command is run
  must be the Git base of the version that was sent. The branch does not matter.
  Otherwise the start is refused and nothing is stored; the message shows both
  commits, how many commits lie between them and which files of the design differ.
  There are two ways on: bring the checkout to the commit of the design, or ask the
  user and then name the commit that was shown with `--head`. If the checkout has moved on since, that is a conflict. The record says
  that the start on another commit was confirmed; like `--told-by-user` this does not
  prove who did it. A version without a Git base is not compared. Starting
  again after an interruption is compared in the same way.
- **Files changed before the start:** the record of the start lists the tracked files
  that differ from the commit and the untracked ones, so that the work can be told
  from what was there. Ignored files are not listed, nor are changes to files marked
  `assume-unchanged` or `skip-worktree`, which git does not report.
  - An entry has the name, `modified`, `added`, `deleted`, `conflict` or
    `untracked`, whether it is staged, and a SHA-256 of what is there now, never the
    content. A link is not followed; its target is hashed. A renamed file is a
    deleted and an added one. A name that is not UTF-8 is also stored byte for byte
    (`raw`).
  - A file with a name that is excluded from attachments is listed without a hash
    and not opened.
  - A submodule is listed when its commit differs, with that commit. Changes inside
    it are not looked for, since git would run its filters there. An untracked
    repository is one entry.
  - Git only reads: it does not refresh the index, and no filter, hook or monitor
    runs. A file that a filter converts can thus be listed without a change;
    `filters` is set when a listed file has a filter that is configured. With any
    filter in the git configuration, also the user's own, git 2.31 is needed.
  - When there are more files than a record has room for (about a thousand), the
    number of the others is stored (`not_listed`) and shown. Files beyond 512 MiB in
    all have no hash. If git fails or needs more than a minute, the task is not
    started.
- **Declining:** while a task is `sent`, the implementer can reject it with a record
  of kind `task.reject`. The reason is needed; it is the body and goes to the
  designer. The task is then over and not among the open tasks of its link.
- **Progress:** while a task is `accepted`, the implementer can say where it stands,
  with a record of kind `task.progress` that changes no state. The first line of the
  body is the current step, the rest is what is left; both are needed. After a change
  request the first report makes the task `accepted` again in the same record.
- **Questions:** a record of kind `task.question` from the implementer pauses an
  `accepted` task: only that task becomes `waiting_answer`. While it waits, more
  questions can follow, which change no state. The ID of the record names the
  question. The designer answers one question with a record of kind `task.answer`,
  once, with the question in `reply_to`. The answer to the last open question makes
  the task `accepted` again in the same record; no other record does while one is
  open. This is decided under the lock, also when several answers come at once. A
  question stays open over an interruption and can still be answered then.
- **Blockers:** a record of kind `task.block` from the implementer makes an `accepted`
  task `blocked`. The first line of the body is the step that failed, the rest is
  what has to be done; both are needed. Either session can say with `task.resolve`
  that it was done, and how; the task is then `accepted` again. Until then the
  blocker is shown as not resolved, also after an interruption.
- **Result:** the implementer gives the result of an `accepted` task to the designer
  with a record of kind `task.submit`, over an active link. The task is then
  `submitted`. The body is a filled in form with four `##` sections, at most 64 KiB; it
  is read like a design, and everything that is missing or wrong is reported at once.
  What it says is stored in `data` next to the text.
  - "Task" names the task and the design version. Another one is refused.
  - "Summary" says what was changed.
  - "Tests" has one list item for each command, the command in backticks and then
    `: exit 0, 2026-01-31T10:00:00Z` or `: not run`, with an optional note after a
    comma, or "None". A time in the future is refused. A command of the design that is
    not there is shown as not reported. The commands of a design are the lines of the
    code blocks in its section, and the list items that are only a text in backticks.
  - "Evidence" has a list item for each done condition, such as `c1: ...`. A condition
    without one, or with "None", is accepted and shown as without evidence. Where the
    text names a reported command in backticks, its exit code is shown with it.
  - A test that ended before the newest modification time of a file that changed since
    the start is marked as older. This is a hint: a checkout sets these times too,
    and a deleted file has none.
  - The template can always be submitted when it is filled in briefly. In a very large
    design it shortens the texts of the conditions and says how many commands had no room.
  - This program runs no command and never says that a test passed: exit codes, times
    and evidence are shown as reported by the implementer (`reported_tests` and
    `reported_evidence` in JSON).
- **Files of a result:** the checkout is compared with the start. The command has to
  run in the checkout in which the task was started. After an interruption the first
  start in that checkout counts, since what was done before belongs to the task.
  When the work moved to another checkout, as with a new implementer, the commit is
  still that of the first start of the task. If the checkout does not have that
  commit, the result says that the changed files are not known.
  - Both commits since the start and what is not committed count, also when the
    commit was amended or another branch is checked out. What others committed and
    was merged meanwhile is listed too.
  - A file is `added`, `modified`, `deleted` or `conflict` compared with the start, or
    `dropped`: added since, gone from the checkout, but still in its commit or index. It
    is marked as committed, not committed, or both. A file that a commit changed is
    listed even if the checkout has the old content again. One that was only removed
    from the index is still there, so it is `modified`.
  - Files that were changed before the start and have the same hash now are listed
    apart, with their state at the start. Where there is no hash, as for a secret name,
    the list says that it cannot be told whether the file changed since. The file mode
    is not compared for them. One that a commit changed and that differs from the
    commit again counts as changed since.
  - Changes to files marked `assume-unchanged` or `skip-worktree` are not found. The
    number of these files is shown, without those that are missing because the
    patterns of a sparse checkout leave them out. Git before 2.41 cannot tell this, so
    they count too.
  - A file that git has as deleted, in a commit or only in the index, but that is
    still in the checkout, where git ignores it, is listed as deleted with that note.
  - The list helps the designer. It is no proof against an implementer who wants to
    hide something. Not found are: files ignored through a new entry in
    `.git/info/exclude`, a global exclude file or a `.gitignore` (the change of a
    `.gitignore` is listed), a sparse checkout switched on to leave a file out, file
    modes and links while `core.fileMode` or `core.symlinks` is off, line ends that git
    converts, and what is not committed inside a submodule. `core.checkStat`,
    `core.trustctime`, `core.ignoreCase`, the ignore settings of submodules, replaced
    objects, grafts and `GIT_INDEX_FILE` have no influence.
  - A file that the paths of the design do not allow is marked and counted. Nothing is
    ever reverted.
  - Names, hashes, submodules, filters and the limits are those of "Files changed
    before the start". Files outside the design come first, so they are the last to be
    left out when there is no room.
  - Outside git, or when the repository does not have the commit of the start any more,
    the result says that the changed files are not known.
- **Submitted once:** decided under the lock. While a result waits for the review,
  another one is a conflict, also from the same session. The list of reviews comes from
  the state of the tasks, so a task is in it once, with its latest result, until the
  designer has answered or the task is over.
- **Outdated design:** a result is for the version that the task was sent with. When a
  newer version of that design was approved since, the result cannot be approved
  (exit code 4). The message names both versions and what kind of change there is, and
  `task show` shows the difference. The newer version is a task of its own: the
  way on is `task cancel <task>` and then sending that version. When a record that cannot be read may be such an
  approval, the task is not finished either (exit code 7).
- **Change request:** the designer answers the latest result with a record of kind
  `task.changes`, with the result in `reply_to`. The body has a list item for each
  file, its path in backticks and the reason, at most 64 KiB; `.` stands for the whole
  checkout, and text around the list is allowed. The task is then `changes_requested`.
  It goes to the current implementer over an active link. When that session has ended
  it is refused: the user assigns a new one first. When it is only unknown whether
  that session is there, the request is stored and waits for it.
- **Comparing results:** a result is compared with the one before it. Only files whose
  content differs and commands whose reported outcome (not run, or the exit code)
  differs are shown, and how many files git did not look at for each of the two. A
  record between them that cannot be read may be a result, so the comparison is then
  refused as damaged (exit code 7). Where there is no hash, a file is listed as one of which it cannot
  be told.
- **Unchanged result:** the same commit and files can be submitted again after a
  change request, since the answer may be an explanation. Both sides are told that
  nothing has changed, as far as the hashes tell.
- **Approving a result:** a record of kind `task.approve` from the current designer,
  with the result in `reply_to`, makes the task `done`. The implementer may have ended
  and the link may deliver nothing, since nothing is left to do there. Nothing is
  merged, committed or changed in the checkout. Approving the same result again
  changes nothing.
  The data of the record names the result, the version and the commit, so it can be read
  when the other records of the task were pruned.
- **Only what was submitted:** before an approval the checkout of the task is compared
  with the result, without the lock. A difference is refused (exit code 4) and named.
  - When the checkout is on another commit, the designer can confirm the commit that
    is shown with `--head`, after a look at it. If the checkout has moved on again,
    that is a conflict.
  - A file that differs and is not in that commit cannot be confirmed: the
    designer asks for changes, and it is submitted. A new file that is not part of the
    work, such as the output of a build, counts too; it can be moved away or ignored.
  - When the files cannot be compared, the same confirmation is needed, also on the
    same commit: when the checkout is gone or was never in git, when the commit of the
    start is gone, or when the hidden files (`assume-unchanged`,
    `skip-worktree`) are other ones, have other content or have no hash. `--head none`
    stands for a checkout without a commit. When the checkout is gone, the commit of
    the result is shown.
  - When git fails, the approval fails.
  - The record names the commit that was compared and the one of the result, whether the
    designer confirmed another commit or files that could not be compared, and why
    these are not known. A listed file without a hash needs no confirmation, but the
    record and the output say so.
  - The checkout is not locked. What changes after the comparison is not part of the
    approval; the record says which commit was compared.
- **The latest result only:** a change request and an approval name the result they
  answer. If that is not the latest one of the task, it is a conflict, decided under
  the lock.
- **Review in the dashboard:** the detail view of a session shows the last result of a
  task (`w`), with everything that is wrong, unknown or not reported at the top. It
  only shows, and names the commands for the answer. While the result waits for the
  review, the checkout is compared with it by the same code as in an approval, without
  storing anything: the view names the files that changed since and says whether the
  approval would be refused or needs `--head`. That happens when the view opens, with
  `r`, and when the task or a design has a new record. The time is shown.
- **Answered is read:** a record that was answered is no longer unread, without a read
  mark: a question by its answer, a blocker by `task resolve`, a result by a change
  request or the end of the task. It stays in the history.
- **Waiting for an answer:** the implementer can wait for one task. The wait ends
  when the task is neither `waiting_answer`, `blocked` nor `submitted` any more, also when it is
  over, and is refused (exit code 4) when the link of the task is closed, because
  no answer can come then. A result can still be approved then, so that wait goes on.
  It prints what the designer sent (`replies` in JSON), and `task ask` prints the ID of
  the question.

| State | Next, and who may do it |
|---|---|
| `sent` | `accepted` I, `rejected` I, `cancelled` D U |
| `accepted` | `waiting_answer` I, `blocked` I, `submitted` I, `interrupted` D I U, `cancel_requested` D U |
| `waiting_answer` | `accepted` D (all questions answered), `interrupted` D I U, `cancel_requested` D U |
| `blocked` | `accepted` D I, `interrupted` D I U, `cancel_requested` D U |
| `submitted` | `changes_requested` D, `done` D, `cancel_requested` D U |
| `changes_requested` | `accepted` I, `submitted` I, `interrupted` D I U, `cancel_requested` D U |
| `interrupted` | `accepted` I, `cancelled` D U |
| `cancel_requested` | `cancelled` I (confirms, with what is left) U (the implementer is gone) |
| `rejected`, `cancelled`, `done` | none |

D is the task's designer, I its current assignee, U the user acting from outside
a session, so without an instance ID. One table in code holds this, checked under the lock.

- A task is started by a designer session for an implementer session, over a link.
- Every record of a task, with or without a state, must come over the task's
  current link from its designer or assignee. The user only makes the changes
  marked U and writes assignments. Anything else is refused. The link has to be
  active, except for the approval of a result.
- **Assignment:** a record of kind `assign`, written by the user only, with the new
  party in `to` and the new link in `link`. It does not change the state. The task
  moves to that link; the old link and the replaced party are refused from then
  on, which also covers a late result.
  - A new implementer can be assigned while the task is `interrupted`, and then
    accepts it. When the old one is gone, one can also be assigned while the task is
    `submitted`, which it stays: a request for changes then has somebody to go to.
    Until then there is nothing to accept, and `task accept` says so. After the
    request `task wait` returns the task to the new implementer, who first runs
    `task accept`, with the same check of the commit as for a first start. Before that
    every other record that goes on with the work is refused (exit code 4).
    An implementer cannot take over a task by itself.
  - A designer that reconnects as a new session can be assigned until the task is
    over. The state and the open questions stay as they are.
  - `task assign <task> <role> <link>` names the link; the session is its end with
    that role. The link must be open and made on, or confirmed for, the running
    server. Its other end must be the other session of the task, unless that one has
    ended: then it is assigned next, with a second command. After a restart the user
    confirms the link and then assigns both. The new session gets the assignment in
    its inbox, but not the unread records of the old one: `task show` has them.
  - Given to its own implementer, an interrupted task waits for that one again. This
    is also the way out for a task on a closed link: interrupt it, make a new link,
    assign it. A designer is moved to the new link without an interruption.
- **An implementer that is gone:** `task show` says so and calls the work interrupted.
  Reading writes nothing, so the state changes only with a record of kind
  `task.interrupt`, from the user or the designer. Everything that was reported stays.
  The record needs no reason, and the implementer can also stop like this.
- **Late tasks:** `task list --late <time>` shows the tasks that have waited longer
  than that to be accepted, since they were sent or last assigned. They are only
  shown: nothing is sent again, and nothing is written.
- **Cancel after the start:** the designer (over an active link) or the user asks with
  a record of kind `task.cancel.request`. It goes to the implementer, who sees it in
  the inbox. The session is not ended and no file is touched. The implementer
  confirms with `task stop`, a record of kind `task.cancel` with a text that says what
  is left. The commit and the files that differ from it are added, as for a start; if
  git cannot tell them, that is recorded instead. A task that is
  interrupted is cancelled at once, since nobody works on it.
- **Cancel without the implementer:** when the implementer is gone, the user may
  close a requested cancel. The record then comes from the user, which says that
  there is no report from the implementer: what is left is shown as not known.
  There is no way back to `accepted`. The command looks for the session first and is
  refused when it is there or unknown.
- **Whether a session has ended:** it has when a tmux server answers and that is the
  server it was linked on, without its `$N`, or when no process has the ID of that
  server any more. It is unknown when its `$N` is there with another instance ID or
  none, when the log does not say its server or its `$N`, and while there is a session
  group in which no session was linked, since a view keeps the panes of an original
  that ended. Other sessions do not matter. `task show` says why it is unknown and
  which sessions it could be.
- **The user knows more:** for an implementer that is unknown, the user can state that
  it has ended with `--implementer-ended`, to close a requested cancel or to assign
  the task to a link with another implementer. It is refused when tmux can tell, and
  when a server may be there that does not answer. A server that ended leaves its
  socket, which looks the same as a busy one: then ask again, and start tmux if it is
  not running. Without a socket, as after a reboot, no server is busy, and the word
  of the user is taken. An assignment always needs a server, for the new session.
  The record has `user_says_implementer_ended` in its data, and the task and its
  history show it as the word of the user. What is left of the work is not known.
  Late records of the old session are refused as after any assignment or end. An
  interruption by the user needs no such word.
- A reply must stay on the link of the record it answers. A reply to a record of a
  task must name the same task, so the rules above apply to it. Only read marks
  name no task.

## Commands

`agent9s handoff <noun> [verb] [args]`. Dispatched before the first-run
setup and before stdin is drained, because designs may arrive on stdin.

- `--json` prints one object: `{"version":1,"ok":true,"data":...}` or
  `{"version":1,"ok":false,"error":{"code":"...","message":"..."}}`.
- A session is named by its name, its instance ID or its tmux ID (`$3`), never by a
  part of the name. A session gets its instance ID when it is linked, so the first
  link is made by name. A refused `link create` or `link confirm` gives no IDs.
- After `--` nothing is an option. An empty argument of a command other than
  `link` is invalid input, never one that was left out.
- Exit codes: 0 success, 1 other failure (also a tmux that does not answer), 2 invalid input, 3 wait timed out,
  4 refused (role, approval, not enabled, link not active), 5 not found,
  6 conflict (state or request key), 7 storage failure, 130 interrupted.
- **Designs:** a version is always named by its ID.

  | Command | User | Designer of an open link | Others |
  |---|---|---|---|
  | `design template`, `show [<version>]`, `diff <old> <new>` | yes | yes | yes |
  | `design save [<previous>] [--attach <file>]... [--key <key>]`, text on stdin | yes | yes | no |
  | `design approve <version>` | yes | with `--told-by-user` | no |
  | `design review` | yes, on a terminal | no | no |
  | `design wait <version> [--timeout <time>]` | no | yes | no |
  | `design preview <version> [<target>]` | yes | yes | no |
  | `design send <version> [<target>]` | no | yes | no |

  A preview stores nothing and works before the approval; to give up, do not send.
  For the user the target is any open link of the project. `save`, `show`,
  `approve` and `preview` print the number of done conditions
  (`condition_count`): compare it with the text, because a code block outside a list
  that is not closed can hide some.
- **Next step:** the text of `design show`, `design approve`, `design review`, `design wait` and `task list`
  ends with the command that follows. A command that only the other role can run is not
  shown to the user. It is made of fixed words and IDs, comes after a line with the
  version ID that ends the design, and is not in the JSON output.
  A session that cannot act gets none. The designer is given the preview only over links that
  deliver, with the ID of each when several are open, and otherwise the reason.
- **Review:** `design review` lists the designs whose newest version is not approved, shows
  the whole text of one and asks. It needs a terminal and has no `--json`. Only a typed `y` or
  `yes` approves, and exactly the version that was shown: whether it is still the newest one
  is decided under the lock, as for `design approve`. Enter, the end of the input and
  everything else approve nothing.
- **Overview:** `next` is for every caller. It shows what needs the user (designs that are not
  approved, tasks that are blocked, stopped or damaged, links that deliver nothing and
  sessions that have ended), what the agents do, and the last three finished tasks. It writes
  nothing and marks nothing as read. When tmux does not answer, no session is taken for
  ended.
- **Tasks:**

  | Command | User | Implementer | Others |
  |---|---|---|---|
  | `task wait [<task>] [--timeout <time>]` | no | of an open link, or of the task | no |
  | `task list [--late <time>]` | yes | yes | yes |
  | `task show <task>` | yes | yes | yes |
  | `task accept <task> [--head <commit>]` | no | of the task | no |
  | `task reject <task>`, reason on stdin | no | of the task | no |
  | `task progress <task>`, step and what is left on stdin | no | of the task | no |
  | `task ask <task>`, question on stdin | no | of the task | no |
  | `task answer <question>`, answer on stdin | no | no | designer of the task |
  | `task block <task>`, failed step and what is needed on stdin | no | of the task | no |
  | `task resolve <task>`, what was done on stdin | no | of the task | designer of the task |
  | `task template <task>` | yes | yes | yes |
  | `task submit <task>`, filled in form on stdin | no | of the task | no |
  | `task compare <result>` | yes | yes | yes |
  | `task revise <result>`, paths and reasons on stdin | no | no | designer of the task |
  | `task approve <result> [--head <commit>]` | no | no | designer of the task |
  | `task reviews` | those of all sessions | an empty list | those it is the designer of |
  | `task interrupt <task>` | yes | of the task | designer of the task |
  | `task cancel <task>` | yes | no | designer of the task |
  | `task cancel <task> --without-implementer` | yes | no | no |
  | `task cancel <task> --implementer-ended` | yes | no | no |
  | `task stop <task>`, what is left on stdin | no | of the task | no |
  | `task assign <task> <role> <link> [--implementer-ended]` | yes | no | no |

  The time is written as `90s` or `10m`, at most `24h`; 0 looks once. Without it the wait lasts 90
  seconds, which ends before the shell tool of an agent usually gives up.
  `task show` prints the version that the task was sent with, its done conditions
  and attachments, how it was started, how far it is, all questions with their
  answers, all blockers, the last result, all change requests, and the reason of a
  rejection. A newer version is only named: it is not part of the task.
- **Messages and history:**

  | Command | User | Session | Others |
  |---|---|---|---|
  | `inbox list [--after <cursor>] [--limit <n>]` | those of all sessions | those sent to it | no |
  | `inbox show <record>` | yes | the receiver | no |
  | `inbox ack <record>` | no | the receiver | no |
  | `inbox wait [--after <cursor>] [--timeout <time>]` | no | of an open link | no |
  | `thread <record>` | yes | sender, receiver, and the sessions of its task | no |
  | `task history <task>` | yes | yes | yes |
  | `prune preview [--older <time>]` | yes | no | no |
  | `prune run <plan>` | yes | no | no |

  - "Others" are callers that are neither the user nor a session.
  - `inbox list` shows unread records, oldest first and without their text, 50 on a
    page. `next` is the cursor for `--after`. What arrives meanwhile is on a later
    page, and reading or marking a record moves no other one. No command that reads
    marks a record. `inbox ack` does, also over a link that is paused, suspended or
    closed. The record that sent a task also counts as read, without a mark, once the
    session has accepted the task or the task is over.
  - `inbox wait` returns what `inbox list` would, as soon as there is a record. One
    that is not marked is returned again: mark it, or go on behind it with `--after`.
    The time and the exit codes are those of `task wait`. Without an open link it
    still returns what is unread, and is refused only when there is nothing. Damaged
    records do not end the wait, since they cannot be marked.
  - `thread` shows the record and every reply below it in order: for a question its
    answer, for a task all its records.
  - `task history` shows the time, the role and the change of state of each record of
    the task. It comes from the log alone, so it is the same after a restart, and it
    is shown up to the last valid state when a record is damaged, also the first one.
  - Damaged records are named by ID, or by file name when that has none, with the
    reason, such as a newer format version. `inbox list` names all of them to every
    caller, because the receiver is not known.
  - `prune preview` prints a plan: the time limit and a digest of the IDs it shows.
    `prune run` removes exactly these. If anything else would be removed by now, or
    less, it is a conflict and nothing is removed. The time is written as `30d` or
    `12h`; without it, it is 30 days. The preview also counts the records that were
    never marked as read.
- Characters in stored text that a terminal acts on or does not show are made
  visible before they are printed to it: control characters, format characters (Cf:
  zero width, bidirectional, tags), the separators U+2028 and U+2029, the Hangul
  fillers, the braille blank and the variation selectors from U+E0100 on, as `\x1b`,
  `\u200b` or `\U000e0041`. This list cannot be complete: a font may show nothing for
  other characters too. U+FE0F stays, since ordinary emoji have it. The joiner in an emoji sequence is no exception: the
  sequence is shown as its parts with `\u200d` between them. JSON output keeps the
  exact text, with the same characters escaped.
- An error message names the task ID and the failed step, never body text. There is
  no log beside it.

## Opt-in

`handoff enable` in a project turns it on, `handoff disable` turns it off and
keeps the records. `handoff sessions` and `handoff whoami` work without it and
never write anything. All other handoff commands fail with exit code 4 until
then, before they start: no record, no file and no `@cd_instance` is written. The
command table marks the few that work without it, so a new command is refused by
default. Only the user can turn handoff on or off.

## Packages

- `internal/handoff`: storage, records, state, git snapshots. No tmux, no UI.
- `internal/gitfilter`: keeps git from running the filters of a repository.
- `internal/session`, `internal/tmux`: instance, server and caller lookup.
- `internal/handoffcli`: command parsing, output, exit codes.
- `internal/ui`, `internal/app`: display only.
