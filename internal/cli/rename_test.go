package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// What a user has from before the rename goes on: the command, the settings, the
// mailbox and the environment variable. Nothing is there twice.
func TestOldNameKeepsWorking(t *testing.T) {
	s := newSandbox(t)
	s.isolate()
	s.env = append(s.env, "AGENT9S_NO_SETUP=", "CLAUDE_DASHBOARD_NO_SETUP=1")
	old := filepath.Join(s.home, ".claude-dashboard")
	if err := os.Mkdir(old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "config.yaml"), []byte("session_prefix: \"mine-\"\ncli: codex\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	as := func(command string, args ...string) string {
		t.Helper()
		cmd := exec.Command(filepath.Join(s.bin, command), args...)
		cmd.Env, cmd.Dir = s.env, s.work
		out, _ := cmd.CombinedOutput()
		return string(out)
	}

	as("claude-dashboard", "new", "k2")
	s.waitForAgents("codex []")
	if out := as("agent9s", "new", "k2", "--dry-run"); !strings.Contains(out, "mine-k2") || !strings.Contains(out, "attach to the existing session") {
		t.Errorf("the new command does not see the session or the settings:\n%s", out)
	}
	if out := as("claude-dashboard", "handoff", "enable"); !strings.Contains(out, "Handoff is on") {
		t.Errorf("enable: %s", out)
	}
	if out := as("agent9s", "handoff", "link", "status"); !strings.Contains(out, "No open links.") {
		t.Errorf("the new command does not see the mailbox:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(old, "handoff")); err != nil {
		t.Errorf("the mailbox is not with the settings: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(s.home, ".agent9s")); err == nil {
		t.Error("there is a second directory")
	}

	// A hook in ~/.claude/settings.json that setup of an old version wrote.
	pane, err := s.tmux("display-message", "-p", "-t", "=mine-k2:", "#{pane_id}")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(filepath.Join(s.bin, "claude-dashboard"), "hook", "waiting")
	cmd.Env = append(slices.Clone(s.env), "TMUX_PANE="+pane)
	if out, err := cmd.CombinedOutput(); err != nil || len(out) > 0 {
		t.Errorf("hook: %v, %s", err, out)
	}
	if state, _ := s.tmux("show-options", "-v", "-t", "=mine-k2:", "@claude_state"); !strings.HasPrefix(state, "waiting:") {
		t.Errorf("the state is %q", state)
	}
}

// With "go install" of the old path only the old command is there. The texts name the
// new one, so a note says what to do. What a program reads stays clean.
func TestNoteWithoutTheNewCommand(t *testing.T) {
	s := newSandbox(t)
	s.isolate()
	run := func(command string, args ...string) (string, string) {
		cmd := exec.Command(filepath.Join(s.bin, command), args...)
		cmd.Env, cmd.Dir = s.env, s.work
		var out, errOut strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errOut
		_ = cmd.Run()
		return out.String(), errOut.String()
	}
	if _, errOut := run("claude-dashboard", "handoff", "--help"); errOut != "" {
		t.Errorf("with both commands: %s", errOut)
	}
	if err := os.Remove(filepath.Join(s.bin, "agent9s")); err != nil {
		t.Fatal(err)
	}
	if out, errOut := run("claude-dashboard", "handoff", "--help"); !strings.HasPrefix(errOut, "Note: ") || strings.Contains(out, "Note: ") {
		t.Errorf("no note: %s", errOut)
	}
	for _, args := range [][]string{{"status"}, {"mcp"}, {"hook", "idle"}} {
		if _, errOut := run("claude-dashboard", args...); errOut != "" {
			t.Errorf("%q: %s", args, errOut)
		}
	}
}

// install.sh from the main branch meets archives of every release: up to v0.27.1 with
// one binary under the old name, and later ones with both.
func TestInstallScriptInstallsBothNames(t *testing.T) {
	for _, tt := range []struct {
		archive []string
		name    string
		want    string // command=what it prints, for each file
	}{
		{[]string{"claude-dashboard"}, "agent9s", "agent9s=claude-dashboard claude-dashboard=claude-dashboard"},
		{[]string{"agent9s", "claude-dashboard"}, "agent9s", "agent9s=agent9s claude-dashboard=agent9s"},
		{[]string{"agent9s", "claude-dashboard"}, "mine", "claude-dashboard=before mine=agent9s"},
	} {
		home, files, temp := t.TempDir(), t.TempDir(), t.TempDir()
		bin := filepath.Join(home, ".local", "bin")
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		program := func(path, prints string) {
			t.Helper()
			if err := os.WriteFile(path, []byte("#!/bin/sh\necho "+prints+"\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		program(filepath.Join(bin, "claude-dashboard"), "before")
		for _, name := range tt.archive {
			program(filepath.Join(files, name), name)
		}
		archive := filepath.Join(temp, "archive.tar.gz")
		if out, err := exec.Command("tar", append([]string{"-czf", archive, "-C", files}, tt.archive...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		// Twice: the second time it finds what the first one made.
		for range 2 {
			work := t.TempDir()
			cmd := exec.Command("bash", "-c", `. ../../install.sh && extract_and_install "$1" "$2" "$3"`, "bash", archive, tt.name, work)
			cmd.Env = []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "CLAUDE_DASHBOARD_INSTALL_SOURCED=1"}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v: %v\n%s", tt.archive, err, out)
			}
			entries, err := os.ReadDir(bin)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, e := range entries {
				out, err := exec.Command(filepath.Join(bin, e.Name())).Output()
				if err != nil {
					t.Errorf("%s: %v", e.Name(), err)
				}
				got = append(got, e.Name()+"="+strings.TrimSpace(string(out)))
			}
			if strings.Join(got, " ") != tt.want {
				t.Errorf("archive with %v as %s: %v, want %s", tt.archive, tt.name, got, tt.want)
			}
		}
	}
}

// A file that cannot be written, as some tools for dotfiles make it, does not stop the installation.
func TestInstallScriptGoesOnWithoutTheShellFile(t *testing.T) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".zshrc"), 0o755); err != nil { // root could write a read-only file
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-c", ". ../../install.sh && setup_shell_and_path && echo goes on")
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "SHELL=/bin/zsh", "CLAUDE_DASHBOARD_INSTALL_SOURCED=1"}
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "goes on") || !strings.Contains(string(out), "is not in PATH") {
		t.Errorf("%v\n%s", err, out)
	}
}

// Each upgrade runs install.sh again: the line that is there is not added a second time.
func TestInstallScriptAddsThePathOnce(t *testing.T) {
	const line = `export PATH="$HOME/.local/bin:$PATH"` + "\n"
	for _, tt := range []struct {
		name, shell, file, before string
		inPath                    bool
		want                      int // how often the directory is in the file after two runs
	}{
		{"zsh", "/bin/zsh", ".zshrc", "", false, 1},
		{"bash", "/bin/bash", ".bashrc", "# mine\n", false, 1},
		{"bash with a profile only", "/bin/bash", ".bash_profile", "# mine\n", false, 1},
		{"its own line", "/bin/zsh", ".zshrc", line, false, 1},
		{"the whole path", "/bin/zsh", ".zshrc", "export PATH=HOME/.local/bin:$PATH\n", false, 1},
		{"a comment only", "/bin/zsh", ".zshrc", "# " + line, false, 2},
		{"in PATH already", "/bin/zsh", ".zshrc", "# mine\n", true, 0},
		{"a shell it does not know", "/usr/bin/fish", ".zshrc", "# mine\n", false, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			bin, file := filepath.Join(home, ".local", "bin"), filepath.Join(home, tt.file)
			if tt.before != "" {
				before := strings.ReplaceAll(tt.before, "=HOME/", "="+home+"/")
				if err := os.WriteFile(file, []byte(before), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			path := "/usr/bin:/bin"
			if tt.inPath {
				path = bin + ":" + path
			}
			for range 2 {
				cmd := exec.Command("bash", "-c", ". ../../install.sh && setup_shell_and_path")
				cmd.Env = []string{"HOME=" + home, "PATH=" + path, "SHELL=" + tt.shell, "CLAUDE_DASHBOARD_INSTALL_SOURCED=1"}
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
			}
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Count(string(data), ".local/bin"); got != tt.want {
				t.Errorf("%d times in %s, want %d:\n%s", got, tt.file, tt.want, data)
			}
		})
	}
}
