# Handoff: separate worktrees

Claude can work in a git worktree of its own, so that your files do not change while you or
Codex read them. All worktrees of a repository share one mailbox. Read
[Handoff: start in one directory](handoff-start.md) first; it also says what the roles do
not protect from and how to turn handoff off. Here are only the differences.

The commands of steps 1, 2 and 5 are for you, in a **normal terminal outside tmux**. This guide
was run with stand-in programs, not with the real `codex` and `claude`.

## 1. Start with the same commit

A design is written on a commit, and the work has to start on the same one. Commit what
belongs to it first: a new worktree has only what is committed.

```sh
cd ~/app
git worktree add ../app-impl -b impl
claude-dashboard new --cli codex --name design
claude-dashboard new --cli claude --name impl --path ../app-impl
```

Leave each session with `Ctrl+B d`. Check that both lines are the same:

```sh
git -C ~/app rev-parse HEAD
git -C ~/app-impl rev-parse HEAD
```

## 2. Link the sessions

```sh
claude-dashboard handoff enable
claude-dashboard handoff link create cd-design cd-impl
claude-dashboard handoff sessions
```

```text
NAME       CLI     PROJECT PATH
cd-design  codex   /home/u/app
cd-impl    claude  /home/u/app-impl
```

Give both agents their instructions, and approve the design, as in the first guide. Tell
Claude to commit its work before it submits: only commits can be merged later.

## 3. When the commits differ

If you commit in `~/app` after step 1, the design is written on a commit that the worktree
does not have. Claude cannot start then, and nothing has happened yet:

```text
Error: refused: task gh5a47ewoqejmupg was not started: the design was written on commit 85c9c709bf969763b3257391c84369ca01fb893d, but the checkout is on commit c7ad13ae66a909d22c12986ee574129fa5784651, which has 0 commits more and lacks 1; 0 files differ; bring this checkout to the commit of the design or, if the user agrees to start here, repeat the command with --head c7ad13ae66a909d22c12986ee574129fa5784651
```

It is best to bring the worktree to the commit of the design and to let Claude accept the
task again:

```sh
git -C ~/app-impl merge --ff-only main
```

If the difference does not matter, tell Claude to start on its own commit with
`claude-dashboard handoff task accept gh5a47ewoqejmupg --head c7ad13ae66a909d22c12986ee574129fa5784651`.

## 4. Review the result

Codex sees the result with `claude-dashboard handoff task show gh5a47ewoqejmupg`. It names
the directory, both commits and the changed files:

```text
Started in /home/u/app-impl, on 85c9c709bf969763b3257391c84369ca01fb893d on impl
Compared with the start (85c9c709bf969763b3257391c84369ca01fb893d), now on 506314d994b12669d4054739322937ebf4815689 on impl
Files changed since the start: 2
  added      extra.txt, OUTSIDE THE DESIGN, committed
  modified   main.go, committed
WARNING: 1 files are outside the paths of the design. Nothing was reverted.
```

This shows the changes themselves, committed or not. It leaves out new files that git does
not have yet:

```sh
git -C ~/app-impl diff 85c9c709bf969763b3257391c84369ca01fb893d
```

In the dashboard, `w` in the detail view (`d`) of one of the sessions shows the same result,
and whether the worktree is still as it was submitted. `r` compares again.

## 5. Take over the work

An approval merges nothing. It is refused when the worktree is not as it was submitted, for
example after a later commit:

```text
Error: task gh5a47ewoqejmupg was not finished: refused: the result was given on commit 506314d994b12669d4054739322937ebf4815689, but the checkout is on commit 6c7e048b807db6e728f08d6acc4b150acc83e406, where these files are different: "extra.txt"; if you have reviewed it as it is, repeat the command with --head 6c7e048b807db6e728f08d6acc4b150acc83e406
```

Codex then looks at the difference again. It asks for changes, or confirms that commit with
`claude-dashboard handoff task approve gk5dxmdnorchqpnc --head 6c7e048b807db6e728f08d6acc4b150acc83e406`:

```text
Task gh5a47ewoqejmupg is done with result gk5dxmdnorchqpnc. Nothing was merged or committed.
The designer confirmed commit 6c7e048b807db6e728f08d6acc4b150acc83e406 for it.
```

Commits that are made after the approval are not part of it. So take the approved commit,
not the branch. It is the one that Codex confirmed or, without `--head`, the one behind
`now on` in the result:

```sh
git -C ~/app-impl status --short
git merge --ff-only 6c7e048b807db6e728f08d6acc4b150acc83e406
```

If the first command prints something, or the list says `not committed`, that part is not in
the commit: tell Claude to commit it and to submit again before the approval.

End the Claude session (`K` in the dashboard) before you remove its worktree with
`git worktree remove ../app-impl`. In a session whose directory is gone, handoff commands
are refused and name that directory: go to one that exists with `cd`.
