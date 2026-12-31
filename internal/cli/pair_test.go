package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/session"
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
	if got := strings.Count(out, "  active  "); got != n || strings.Count(out, "cd-app-codex  cd-app ") != n {
		s.t.Errorf("want %d active links of cd-app-codex and cd-app:\n%s", n, out)
	}
}

func TestParsePairArgs(t *testing.T) {
	for _, tt := range []struct {
		args   []string
		task   string
		dryRun bool
		fails  string
	}{
		{nil, "", false, ""},
		{[]string{"--dry-run"}, "", true, ""},
		{[]string{"--dry-run", "--", "--dry-run", "x"}, "--dry-run x", true, ""},
		{[]string{"add it"}, "", false, "after --"},
		{[]string{"--nope", "--", "x"}, "", false, "--nope"},
	} {
		task, dryRun, err := parsePairArgs(tt.args)
		if (err != nil) != (tt.fails != "") || err != nil && !strings.Contains(err.Error(), tt.fails) || task != tt.task || dryRun != tt.dryRun {
			t.Errorf("%q: %q, %v, %v", tt.args, task, dryRun, err)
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
	s.says(0, []string{"pair"}, "cd-app-codex was running already", "Started cd-app.", "has ended is still open")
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
	until("codex is not opened", func() bool {
		out, _ := s.tmux("list-clients", "-F", "#{session_name}")
		return out == "cd-app-codex"
	})
	s.waitForAgents(askPrompt, waitPrompt)
	s.wantLinks(1)
}
