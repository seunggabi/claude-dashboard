package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckArgs(t *testing.T) {
	const noState = "hook needs a state: active, waiting or idle"
	for line, want := range map[string]string{
		"": "", "--version": "", "-v": "", "status": "", "setup": "", "setup --dry-run": "", "hook active": "",
		"attach cd-x": "", "attach -- -x": "", "attach -- --help": "", "handoff --nope": "", "handoff --help": "",
		"new -r": "", "new k2 -c --model opus": "", "new -- --help": "", "new --args --help": "", "new --args -h k2": "", "new --args -- --help": "", "new --args": "",
		"hook waiting": "", "hook idle": "", "hook active x": "",

		"--help": "help", "-h": "help", "--version --help": "help",
		"new --help": "help", "new -h": "help", "new k2 --help": "help", "new --name -h": "help", "new --path --help": "help",
		"new --args -c --help": "help", "attach --help": "help", "attach x -h": "help", "status -h": "help", "hook --help": "help",
		"pair": "", "pair --dry-run": "", "pair -- --nope": "", "pair -h": "help", "pair --nope": "--nope", "pair x": "x",
		"setup --help": "help", "setup --nope -h": "help",

		"--nope": "--nope", "-x": "-x", "attach --nope": "--nope", "attach x --nope": "--nope", "status --nope": "--nope",
		"hook --nope": "--nope", "setup --nope": "--nope", "setup --dry-run=1": "--dry-run=1", "setup dry-run": "dry-run", "setup -- x": "--",
		"hook": noState, "hook --": noState, "hook -- --help": noState, "hook -- active": noState, "hook Active": noState, "hook x": noState,
	} {
		help, err := checkArgs(strings.Fields(line))
		got := ""
		switch {
		case help:
			got = "help"
		case err != nil:
			got = err.Error()
			if parts := strings.Split(got, `"`); len(parts) > 1 {
				got = parts[1]
			}
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", line, got, want)
		}
	}
}

// Help and a refusal come before anything that has an effect: no session, no setup,
// no hook state and nothing under HOME.
func TestOptionsHaveNoEffect(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "agent9s")
	// A release version would write the version cache.
	if out, err := exec.Command("go", "build", "-ldflags", "-X main.version=v9.9.9", "-o", bin, "../../cmd/agent9s").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	fake, home := t.TempDir(), t.TempDir()
	calls := filepath.Join(fake, "calls")
	for _, name := range []string{"tmux", "claude", "codex"} {
		if err := os.WriteFile(filepath.Join(fake, name), []byte("#!/bin/sh\necho \"$0 $*\" >>'"+calls+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for line, want := range map[string]int{
		"--help": 0, "-h": 0, "new --help": 0, "new -h": 0, "new --cli codex x --help": 0, "attach -h": 0, "setup --help": 0, "status --help": 0,
		"hook --help": 0, "hook -h": 0, "handoff --help": 0, "handoff enable --help": 0, "pair --help": 0, "pair --nope": 2, "pair x": 2,
		"--nope": 2, "attach --nope": 2, "setup --nope": 2, "status --nope": 2, "handoff enable --nope": 2, "hook --nope": 1, "hook -- --help": 1, "hook x": 1,
	} {
		cmd := exec.Command(bin, strings.Fields(line)...)
		cmd.Dir = t.TempDir()
		cmd.Env = []string{"HOME=" + home, "PATH=" + fake + ":" + os.Getenv("PATH"), "TMUX_TMPDIR=" + fake, "TMUX_PANE=%0"}
		var out, errOut strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errOut
		_ = cmd.Run()
		if code := cmd.ProcessState.ExitCode(); code != want || strings.Contains(out.String(), "Usage:") != (want == 0) || (errOut.Len() > 0) != (want != 0) {
			t.Errorf("%q: exit %d, want %d, %s%s", line, code, want, out.String(), errOut.String())
		}
	}
	if data, err := os.ReadFile(calls); err == nil {
		t.Errorf("programs were run:\n%s", data)
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Errorf("written under HOME: %v, %v", entries, err)
	}

	// The states that the installed hooks send are still recorded.
	for _, state := range []string{"active", "waiting", "idle"} {
		cmd := exec.Command(bin, "hook", state)
		cmd.Env = []string{"HOME=" + home, "PATH=" + fake + ":" + os.Getenv("PATH"), "TMUX_PANE=%0"}
		out, err := cmd.CombinedOutput()
		data, _ := os.ReadFile(calls)
		if err != nil || len(out) != 0 || !strings.Contains(string(data), "@claude_state "+state+":") {
			t.Errorf("hook %s: %v, %s, calls %s", state, err, out, data)
		}
	}
}

// The help names every command, and where to read about the handoff and its keys.
func TestHelpIsComplete(t *testing.T) {
	help := newSandbox(t).run("--help")
	for _, want := range []string{
		"agent9s setup", "agent9s new", "agent9s attach", "agent9s status",
		"agent9s hook", "agent9s handoff COMMAND", "agent9s handoff --help",
		"agent9s mcp ", "agent9s pair ",
		"docs/handoff-start.md", "handoff sessions have more keys: ?",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("the help lacks %q", want)
		}
	}
}

// The documented ways to write a name or a directory that starts with a dash.
func TestNamesWithADash(t *testing.T) {
	s := newSandbox(t)
	if err := os.Mkdir(filepath.Join(s.work, "-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.run("new", "--name=-x", "--path", "./-dir")
	if dir, err := s.tmux("display-message", "-p", "-t", "=cd--x:", "#{pane_current_path}"); err != nil || filepath.Base(strings.TrimSpace(dir)) != "-dir" {
		t.Errorf("directory %q, %v, sessions %v", dir, err, s.sessions())
	}
	if out := s.run("new", "--path", "-dir"); !strings.Contains(out, "./-dir") || len(s.sessions()) != 1 {
		t.Errorf("an option as the directory: %s, sessions %v", out, s.sessions())
	}
	if _, err := s.tmux("rename-session", "-t", "=cd--x", "--", "-x"); err != nil {
		t.Fatal(err)
	}
	if out := s.run("attach", "--", "-x"); strings.Contains(out, "unknown option") || strings.Contains(out, "can't find") {
		t.Errorf("attach: %s", out)
	}
}
