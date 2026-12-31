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
Error: refused: task xyxdfjj5t7tmirl3 was not started: the design was written on commit f8b52d1840298581c6c0709d2fb242b8413bc4bd, but the checkout is on commit 20cd6a968cf18e0f8f8a91df3e340fab90559309, which has 0 commits more and lacks 1; 0 files differ; if the user agrees to start here, confirm this commit: 20cd6a968cf18e0f8f8a91df3e340fab90559309
```

It is best to bring the worktree to the commit of the design and to let Claude accept the
task again:

```sh
git -C ~/app-impl merge --ff-only main
```

If the difference does not matter, tell Claude to start on its own commit with
`claude-dashboard handoff task accept xyxdfjj5t7tmirl3 --head 20cd6a968cf18e0f8f8a91df3e340fab90559309`.

## 4. Review the result

Codex sees the result with `claude-dashboard handoff task show xyxdfjj5t7tmirl3`. It names
the directory, both commits and the changed files:

```text
Started in /home/u/app-impl, on f8b52d1840298581c6c0709d2fb242b8413bc4bd on impl
Compared with the start (f8b52d1840298581c6c0709d2fb242b8413bc4bd), now on d74e9e708a2a1ae2b5069b48748210283ea6202e on impl
Files changed since the start: 2
  added      extra.txt, OUTSIDE THE DESIGN, committed
  modified   main.go, committed
WARNING: 1 files are outside the paths of the design. Nothing was reverted.
```

This shows the changes themselves, committed or not. It leaves out new files that git does
not have yet:

```sh
git -C ~/app-impl diff f8b52d1840298581c6c0709d2fb242b8413bc4bd
```

## 5. Take over the work

An approval merges nothing, and it does not notice commits that were made after the result
was submitted. So take the commit that stands behind `now on` in the approved result, not
the branch:

```sh
git -C ~/app-impl status --short
git merge --ff-only d74e9e708a2a1ae2b5069b48748210283ea6202e
```

If the first command prints something, or the list says `not committed`, that part is not in
the commit: tell Claude to commit it and to submit again before the approval.

End the Claude session (`K` in the dashboard) before you remove its worktree with
`git worktree remove ../app-impl`. In a session whose directory is gone, handoff commands
are refused and name that directory: go to one that exists with `cd`.
