package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/seunggabi/agent9s/internal/session"
)

const (
	askPrompt  = "codex [\"Run `agent9s handoff guide designer` and follow it. Then ask me what to design.\"]"
	taskPrompt = "codex [\"Run `agent9s handoff guide designer` and follow it. Then write a design for: add --json; it's $(now)\"]"
	waitPrompt = "claude [\"Run `agent9s handoff guide implementer` and follow it. Wait for a task.\"]"
)

// pairSandbox has the names of its sessions known: cd-app-codex and cd-app.
func pairSandbox(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t)
	s.isolate()
	s.work = filepath.Join(s.home, "app")
	if err := os.Mkdir(s.work, 0o755); err != nil {
		t.Fatal(err)
	}
	s.env = append(s.env, "PWD="+s.work)
	return s
}

// says runs the command and wants its exit code and all of these texts.
func (s *sandbox) says(code int, args []string, want ...string) string {
	s.t.Helper()
	cmd := exec.Command(filepath.Join(s.bin, "agent9s"), args...)
	cmd.Env, cmd.Dir = s.env, s.work
	out, _ := cmd.CombinedOutput()
	for _, w := range want {
		if !strings.Contains(string(out), w) {
			s.t.Errorf("%q lacks %q:\n%s", args, w, out)
		}
	}
	if got := cmd.ProcessState.ExitCode(); got != code {
		s.t.Errorf("%q: exit %d, want %d\n%s", args, got, code, out)
	}
	return string(out)
}

func (s *sandbox) wantLinks(n int) {
	s.t.Helper()
	out := s.run("handoff", "link", "status")
	if got := strings.Count(out, "  active  "); got != n {
		s.t.Errorf("want %d active links:\n%s", n, out)
	}
}

func TestParsePairArgs(t *testing.T) {
	for _, tt := range []struct {
		args   []string
		task   string
		dryRun bool
		detach bool
		fails  string
	}{
		{nil, "", false, false, ""},
		{[]string{"--dry-run"}, "", true, false, ""},
		{[]string{"--detach", "--", "--dry-run", "x"}, "--dry-run x", false, true, ""},
		{[]string{"--dry-run", "--", "--detach", "x"}, "--detach x", true, false, ""},
		{[]string{"add it"}, "", false, false, "after --"},
		{[]string{"--nope", "--", "x"}, "", false, false, "--nope"},
	} {
		task, dryRun, detach, err := parsePairArgs(tt.args)
		if (err != nil) != (tt.fails != "") || err != nil && !strings.Contains(err.Error(), tt.fails) || task != tt.task || dryRun != tt.dryRun || detach != tt.detach {
			t.Errorf("%q: %q, %v, %v", tt.args, task, dryRun, err)
		}
	}
}

func TestWrapAtSpaces(t *testing.T) {
	const line = "Codex:    cd-app (designer), new: codex 'write a design for: add --json 한글 옵션'"
	if got := wrapAtSpaces(line, 0, "  "); got != line {
		t.Errorf("without a width: %q", got)
	}
	for width := 20; width < 90; width++ {
		got := wrapAtSpaces(line, width, "  ")
		if strings.ReplaceAll(got, "\n  ", " ") != line {
			t.Errorf("width %d: a word was broken or lost:\n%s", width, got)
		}
		for _, l := range strings.Split(got, "\n") {
			if ansi.StringWidth(l) > width {
				t.Errorf("width %d: %q is longer", width, l)
			}
		}
	}
}

func TestPair_dryRunChangesNothing(t *testing.T) {
	s := pairSandbox(t)
	s.says(0, []string{"pair", "--dry-run", "--", "add it"}, "Handoff:  off", "Codex:    cd-app-codex (designer), new: codex 'Run `agent9s", "add it", "Claude:   cd-app (implementer), new: claude", "Nothing was changed")
	if got := s.sessions(); len(got) != 0 {
		t.Errorf("sessions %v", got)
	}
	if _, err := os.Stat(filepath.Join(s.home, ".agent9s")); err == nil {
		t.Error("the mailbox was made")
	}
	// Without a terminal nobody can say yes.
	s.says(1, []string{"pair"}, "agent9s handoff enable")
	if got := s.sessions(); len(got) != 0 {
		t.Errorf("sessions %v", got)
	}
}

func TestPair_newAndAgain(t *testing.T) {
	s := pairSandbox(t)
	s.run("handoff", "enable")
	s.says(0, []string{"pair", "--", "add --json; it's $(now)"}, "Handoff:  on", "Started cd-app-codex.", "Started cd-app.", "Linked cd-app-codex and cd-app.", "agent9s attach cd-app-codex")
	s.waitForAgents(taskPrompt, waitPrompt)
	s.wantLinks(1)

	before := s.sessions()
	out := s.says(0, []string{"pair"}, "cd-app-codex was running already", "ask me what to design.", "cd-app was running already", "Wait for a task.")
	if strings.Contains(out, "Started") || len(before) != 2 || s.sessions()["cd-app"] != before["cd-app"] || s.sessions()["cd-app-codex"] != before["cd-app-codex"] {
		t.Errorf("the sessions changed from %v to %v\n%s", before, s.sessions(), out)
	}
	s.wantLinks(1)
	s.waitForAgents(taskPrompt, waitPrompt) // nothing was started or typed

	// After a restart of tmux there are new sessions, and the link is the one from before.
	if _, err := s.tmux("kill-server"); err != nil {
		t.Fatal(err)
	}
	s.says(0, []string{"pair"}, "Started cd-app-codex.", "Started cd-app.", "Linked")
	s.wantLinks(1)
}

func TestPair_reusesOneSession(t *testing.T) {
	s := pairSandbox(t)
	s.run("handoff", "enable")
	s.run("new")
	s.waitForAgents("claude []")
	out := s.says(0, []string{"pair"}, "Started cd-app-codex.", "cd-app was running already")
	if strings.Contains(out, "cd-app-codex was running already") {
		t.Errorf("both are called reused:\n%s", out)
	}
	s.waitForAgents("claude []", askPrompt)
	s.wantLinks(1)

	// Claude ends and is started again: the link of the ended session is pointed out.
	if _, err := s.tmux("kill-session", "-t", "=cd-app"); err != nil {
		t.Fatal(err)
	}
	s.says(0, []string{"pair"}, "cd-app-codex was running already", "Started cd-app.", "Another link is open")
	s.waitForAgents("claude []", askPrompt, waitPrompt)
}

func TestPair_goesOnAfterAFailedStart(t *testing.T) {
	for _, broken := range []string{"codex", "claude"} {
		t.Run(broken, func(t *testing.T) {
			s := pairSandbox(t)
			s.run("handoff", "enable")
			path := filepath.Join(s.bin, broken)
			self, err := os.Readlink(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			running := "Neither session is running."
			if broken == "claude" {
				running = "Running: cd-app-codex (codex)."
			}
			s.says(1, []string{"pair"}, "ended right after its start", "check that "+broken, running, "run the same command again")

			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(self, path); err != nil {
				t.Fatal(err)
			}
			s.says(0, []string{"pair"}, "Linked cd-app-codex and cd-app.")
			s.waitForAgents(askPrompt, waitPrompt)
			s.wantLinks(1)
		})
	}
}

// A session ended, so there are two links with the same names, and then tmux restarts.
// The newest one goes on, also in later runs, and the other one is pointed out.
func TestPair_twoLinksAndARestart(t *testing.T) {
	s := pairSandbox(t)
	s.run("handoff", "enable")
	s.says(0, []string{"pair"}, "Linked")
	if _, err := s.tmux("kill-session", "-t", "=cd-app"); err != nil {
		t.Fatal(err)
	}
	s.says(0, []string{"pair"}, "Linked", "Another link is open")
	if _, err := s.tmux("kill-server"); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		s.says(0, []string{"pair"}, "Linked", "Another link is open")
		s.wantLinks(1)
	}
}

// New sessions after a restart do not know the task of the old ones.
func TestPair_namesTasksOfOldSessions(t *testing.T) {
	s := pairSandbox(t)
	s.run("handoff", "enable")
	s.says(0, []string{"pair"}, "Linked")
	f := &pair{sandbox: s, designer: s.seat("cd-app-codex"), user: func(c command) (reply, error) {
		cmd := exec.Command(filepath.Join(s.bin, "agent9s"), c.Args...)
		cmd.Env, cmd.Dir = s.env, s.work
		return c.run(cmd)
	}}
	var saved struct{ Version struct{ ID string } }
	f.designer.must(t, &saved, pairDesign, "design", "save")
	f.user.must(t, nil, "", "design", "approve", saved.Version.ID)
	var sent struct{ Task struct{ ID string } }
	f.designer.must(t, &sent, "", "design", "send", saved.Version.ID)
	if out := s.says(0, []string{"pair"}, "Linked"); strings.Contains(out, "does not belong") {
		t.Errorf("the task has its sessions:\n%s", out)
	}
	if _, err := s.tmux("kill-server"); err != nil {
		t.Fatal(err)
	}
	s.says(0, []string{"pair"}, "Task "+sent.Task.ID, "does not belong to these sessions yet", "#when-a-task-is-stuck")
}

const pairDesign = "# X\n\n## Goal\n\nIt runs.\n\n## Out of scope\n\nNone\n\n## Files to change\n\n- `main.go`\n\n## Done conditions\n\n- It runs.\n\n## Verification commands\n\n```sh\ntrue\n```\n"

func TestPair_pausedLinkAndTakenName(t *testing.T) {
	s := pairSandbox(t)
	s.run("handoff", "enable")
	s.says(0, []string{"pair"}, "Linked")
	id := strings.Fields(strings.Split(s.run("handoff", "link", "status"), "\n")[1])[0]
	s.run("handoff", "link", "pause", id)
	s.says(1, []string{"pair"}, "paused by the user", "agent9s handoff link resume "+id)
	s.run("handoff", "link", "resume", id)
	s.says(0, []string{"pair"}, "Linked")

	// Up to v0.24.0 codex had the name that claude has now.
	if _, err := s.tmux("kill-server"); err != nil {
		t.Fatal(err)
	}
	s.run("new", "--cli", "codex", "app")
	s.waitForAgents(askPrompt, waitPrompt, "codex []")
	if out := s.says(1, []string{"pair"}, "pair needs that name for claude"); strings.Contains(out, "agent9s new --name") {
		t.Errorf("advice that does not help:\n%s", out)
	}
}

// Only the user opens a pair, not a session.
func TestPair_isRefusedInsideTmux(t *testing.T) {
	s := pairSandbox(t)
	s.run("handoff", "enable")
	s.run("new", "other")
	s.waitForAgents("claude []")
	r, err := s.seat("cd-other")(command{Args: []string{"pair"}})
	if err != nil || r.Code != 1 || !strings.Contains(r.Stderr, "only the user can open a pair") || len(s.sessions()) != 1 {
		t.Errorf("%v, %+v, sessions %v", err, r, s.sessions())
	}
}

// On a terminal it asks once. No changes nothing, and yes ends in the Codex session.
func TestPair_asksOnATerminal(t *testing.T) {
	s := pairSandbox(t)
	socket := s.socket + "-terminal"
	terminal := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null", "-S", socket}, args...)...)
		cmd.Env = s.env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%q: %v: %s", args, err, out)
		}
		return string(out)
	}
	t.Cleanup(func() {
		cmd := exec.Command("tmux", "-S", socket, "kill-server")
		cmd.Env = s.env
		_ = cmd.Run()
		_ = os.Remove(socket)
	})
	until := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("%s; the terminal shows\n%s", what, terminal("capture-pane", "-p"))
			}
		}
	}
	shows := func(text string) {
		t.Helper()
		until("no "+text, func() bool { return strings.Contains(terminal("capture-pane", "-p"), text) })
	}
	run := "unset TMUX TMUX_PANE; " + session.ShellQuote(filepath.Join(s.bin, "agent9s")) + " pair; echo exit $?; "
	terminal("new-session", "-d", "-x", "150", "-y", "40", "-c", s.work, run+"read next; "+run+"read end")
	terminal("run-shell", "-b", "-d", "120", "-C", "kill-server")

	shows("Turn it on for this project? [y/N]")
	terminal("send-keys", "n", "Enter")
	shows("nothing was changed")
	shows("exit 1")
	if _, err := os.Stat(filepath.Join(s.home, ".agent9s")); err == nil || len(s.sessions()) != 0 {
		t.Errorf("after no: sessions %v, mailbox %v", s.sessions(), err)
	}

	terminal("send-keys", "Enter")
	until("not asked again", func() bool {
		screen := terminal("capture-pane", "-p")
		return strings.Count(screen, "[y/N]") == 2
	})
	terminal("send-keys", "y", "Enter")
	opened := func() {
		t.Helper()
		until("codex is not opened", func() bool {
			out, _ := s.tmux("list-clients", "-F", "#{session_name}")
			return out == "cd-app-codex"
		})
	}
	opened()
	s.waitForAgents(askPrompt, waitPrompt)
	s.wantLinks(1)

	// With --detach the terminal stays where it is.
	terminal("respawn-pane", "-k", "-c", s.work, strings.Replace(run, " pair;", " pair --detach;", 1)+"read end")
	shows("Open Codex with: agent9s attach cd-app-codex")
	shows("exit 0")
	if out, _ := s.tmux("list-clients", "-F", "#{session_name}"); out != "" {
		t.Errorf("--detach opened %q", out)
	}

	// The user reads and approves a design without its ID.
	s.seat("cd-app-codex").must(t, nil, pairDesign, "design", "save")
	terminal("respawn-pane", "-k", "-c", s.work, strings.Replace(run, " pair;", " handoff design review;", 1)+"read end")
	shows("? [y/N]")
	terminal("send-keys", "y", "Enter")
	shows("Approved: ")
	shows("exit 0")

	// A notice is not covered by the session, also when both sessions are new.
	if _, err := s.tmux("kill-session", "-t", "=cd-app"); err != nil {
		t.Fatal(err)
	}
	s.run("pair") // a second link
	if _, err := s.tmux("kill-server"); err != nil {
		t.Fatal(err)
	}
	terminal("respawn-pane", "-k", "-c", s.work, run+"read end")
	shows("Another link is open")
	shows("Press Enter to open cd-app-codex.")
	// Nothing may still be starting when the cleanup removes HOME.
	terminal("send-keys", "Enter")
	opened()
	s.waitForAgents(askPrompt, waitPrompt, waitPrompt, askPrompt, waitPrompt)
}
