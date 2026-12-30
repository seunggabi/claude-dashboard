package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/app"
)

// The test binary also plays the programs the integration tests run, under
// symlinks with their names: an agent is recognised by its process name.
func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "claude-dashboard":
		main()
	case "claude", "codex":
		fakeAgent()
	default:
		os.Exit(m.Run())
	}
}

// fakeAgent records its arguments in $HOME and stays alive like an agent. With
// the argument "exit" it ends at once.
func fakeAgent() {
	line := fmt.Sprintf("%s %q\n", filepath.Base(os.Args[0]), os.Args[1:])
	f, err := os.OpenFile(filepath.Join(os.Getenv("HOME"), "agents.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, _ = f.WriteString(line)
		_ = f.Close()
	}
	if len(os.Args) > 1 && os.Args[1] == "exit" {
		return
	}
	time.Sleep(2 * time.Minute) // a limit, in case the cleanup never runs
}

// requireTool skips a test that needs a missing program, except in CI, where
// a skip would hide that the test never runs.
func requireTool(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("%s is required in CI: %v", name, err)
		}
		t.Skipf("%s not found", name)
	}
	return path
}

// The aliases alias.sh writes must hand the words to "new" in an order that
// parses as the README examples promise.
func TestAliasesInZsh(t *testing.T) {
	zsh := requireTool(t, "zsh")
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// Prints its arguments, one per line.
	stub := "#!/bin/sh\nprintf '%s\\n' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "claude-dashboard"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "ZDOTDIR=" + home, "SHELL=" + zsh, "PATH=" + bin + ":" + os.Getenv("PATH")}

	setup := exec.Command("bash", "../../alias.sh")
	setup.Env = env
	if out, err := setup.CombinedOutput(); err != nil {
		t.Fatalf("alias.sh: %v\n%s", err, out)
	}

	tests := []struct {
		line, words string // words are joined with "|"
		want        app.NewOptions
	}{
		{"cdn k2", "new|k2", app.NewOptions{Name: "k2"}},
		{"cxn", "new|--cli|codex", app.NewOptions{Agent: "codex"}},
		{"cxn k2", "new|--cli|codex|k2", app.NewOptions{Agent: "codex", Name: "k2"}},
		{"cxn k2 --path /tmp/x --model o3", "new|--cli|codex|k2|--path|/tmp/x|--model|o3",
			app.NewOptions{Agent: "codex", Name: "k2", Path: "/tmp/x", Args: "--model o3"}},
		{"cxn --name k2 -- 'fix the bug'", "new|--cli|codex|--name|k2|--|fix the bug",
			app.NewOptions{Agent: "codex", Name: "k2", Rest: []string{"fix the bug"}}},
	}
	for _, tt := range tests {
		// eval: zsh expands aliases while it reads a line, so the line must be
		// read after .zshrc has run.
		cmd := exec.Command(zsh, "-c", `. "$HOME/.zshrc"; eval "$1"`, "zsh", tt.line)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		words := strings.Split(strings.TrimSpace(string(out)), "\n")
		if err != nil || strings.Join(words, "|") != tt.words {
			t.Errorf("%s: got %q, %v; want %q", tt.line, words, err, tt.words)
			continue
		}
		got, err := parseNewArgs(words[1:])
		if err != nil || got.Agent != tt.want.Agent || got.Name != tt.want.Name || got.Path != tt.want.Path ||
			got.Args != tt.want.Args || strings.Join(got.Rest, "|") != strings.Join(tt.want.Rest, "|") {
			t.Errorf("%s: parsed as %+v, %v; want %+v", tt.line, got, err, tt.want)
		}
	}
}

// sandbox is a tmux server of its own, with fake agents. Nothing in it can
// reach the tmux server of the person who runs the tests.
type sandbox struct {
	t         *testing.T
	env       []string
	bin, work string
	home      string
	socket    string
}

func newSandbox(t *testing.T) *sandbox {
	t.Helper()
	requireTool(t, "tmux")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := &sandbox{t: t, home: t.TempDir(), work: filepath.Join(t.TempDir(), "app")}
	s.bin = filepath.Join(s.home, "bin")
	for _, dir := range []string{s.bin, s.work} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"claude-dashboard", "claude", "codex"} {
		if err := os.Symlink(self, filepath.Join(s.bin, name)); err != nil {
			t.Fatal(err)
		}
	}
	// Not t.TempDir: a socket path has a length limit of about 100 bytes.
	tmuxDir, err := os.MkdirTemp("/tmp", "cdt")
	if err != nil {
		t.Fatal(err)
	}
	socketDir := filepath.Join(tmuxDir, fmt.Sprintf("tmux-%d", os.Getuid()))
	s.socket = filepath.Join(socketDir, "default")
	// Written out in full, so that TMUX is not passed on.
	s.env = []string{
		"HOME=" + s.home, "TMUX_TMPDIR=" + tmuxDir, "SHELL=/bin/sh", "TERM=xterm",
		"PATH=" + s.bin + ":" + os.Getenv("PATH"), "CLAUDE_DASHBOARD_NO_SETUP=1",
	}
	t.Cleanup(func() {
		_, _ = s.tmux("kill-server")
		for _, path := range []string{s.socket, socketDir, tmuxDir} {
			_ = os.Remove(path)
		}
	})
	return s
}

// tmux runs a tmux command on the sandbox's socket, named in full.
func (s *sandbox) tmux(args ...string) (string, error) {
	cmd := exec.Command("tmux", append([]string{"-S", s.socket}, args...)...)
	cmd.Env = s.env
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// run runs claude-dashboard in the work directory. Without a terminal a
// successful "new" still ends with an error, from the attach.
func (s *sandbox) run(args ...string) string {
	cmd := exec.Command(filepath.Join(s.bin, "claude-dashboard"), args...)
	cmd.Env, cmd.Dir = s.env, s.work
	out, _ := cmd.CombinedOutput()
	return string(out)
}

// sessions returns the pane PID of every session, by session name.
func (s *sandbox) sessions() map[string]string {
	sessions := map[string]string{}
	out, err := s.tmux("list-panes", "-a", "-F", "#{session_name} #{pane_pid}")
	if err != nil { // no server yet
		return sessions
	}
	for _, line := range strings.Split(out, "\n") {
		if name, pid, ok := strings.Cut(line, " "); ok {
			sessions[name] = pid
		}
	}
	return sessions
}

// waitForAgents waits until the fake agents have logged exactly these lines:
// a session counts as claude until its agent process is up.
func (s *sandbox) waitForAgents(want ...string) {
	s.t.Helper()
	var got string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		log, _ := os.ReadFile(filepath.Join(s.home, "agents.log"))
		if got = strings.TrimSpace(string(log)); got == strings.Join(want, "\n") {
			return
		}
	}
	s.t.Fatalf("agents started:\n%s\nwant:\n%s", got, strings.Join(want, "\n"))
}

func TestNew_claudeAndCodexSideBySide(t *testing.T) {
	s := newSandbox(t)

	out := s.run("new")
	s.waitForAgents("claude []")
	unnamed := ""
	for name := range s.sessions() {
		unnamed = name
	}
	if !strings.HasSuffix(unnamed, "-app") {
		t.Fatalf("after claude: session %q\n%s", unnamed, out)
	}
	// k22 first, so that k2 is a prefix of a running session.
	s.run("new", "--cli", "codex", "k22")
	s.waitForAgents("claude []", "codex []")
	s.run("new", "--cli", "codex", "k2", "--", "fix it; $(now)")
	log := []string{"claude []", "codex []", `codex ["fix it; $(now)"]`}
	s.waitForAgents(log...)

	before := s.sessions()
	if len(before) != 3 || before[unnamed] == "" || before["cd-k2"] == "" || before["cd-k22"] == "" {
		t.Fatalf("sessions = %v, want %s, cd-k2 and cd-k22", before, unnamed)
	}

	// The same commands again come back, the other CLI is refused, a dry run
	// only tells. None of them touches a session.
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"new", "--cli", "codex", "k2"}, "Attaching to existing session 'cd-k2'"},
		{[]string{"new", "--cli", "codex", "k22"}, "Attaching to existing session 'cd-k22'"},
		{[]string{"new", "--cli", "claude", "k2"}, "claude-dashboard new --name=k2-claude --cli claude"},
		{[]string{"new", "--cli", "codex", "k", "--dry-run"}, "Action:  create a new session"},
		{[]string{"new", "--cli", "codex", "k2", "--dry-run"}, "Action:  attach to the existing session"},
		{[]string{"new", "--cli", "claude", "k2", "--dry-run"}, "Action:  conflict"},
	} {
		if out := s.run(tt.args...); !strings.Contains(out, tt.want) {
			t.Errorf("%q printed\n%s\nwant %q", tt.args, out, tt.want)
		}
	}
	if after := s.sessions(); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("sessions changed from %v to %v", before, after)
	}
	s.waitForAgents(log...)
}

func TestNew_unnamedAgentsShareADirectory(t *testing.T) {
	s := newSandbox(t)

	out := s.run("new", "--dry-run")
	if got := s.sessions(); len(got) != 0 || !strings.Contains(out, "Action:  create") {
		t.Fatalf("dry run: sessions %v, output\n%s", got, out)
	}
	s.run("new")
	s.waitForAgents("claude []")
	s.run("new", "--cli", "codex")
	s.waitForAgents("claude []", "codex []")
	s.run("new")
	s.run("new", "--cli", "codex")

	got := s.sessions()
	plain, suffixed := 0, 0
	for name := range got {
		if strings.HasSuffix(name, "-app") {
			plain++
		} else if strings.HasSuffix(name, "-app-codex") {
			suffixed++
		}
	}
	if len(got) != 2 || plain != 1 || suffixed != 1 {
		t.Errorf("sessions = %v, want one -app and one -app-codex", got)
	}
	s.waitForAgents("claude []", "codex []")
}

// tmux also finds a session by the start of its name. When a new session ends
// at once, attaching must fail and not land in one with a longer name.
func TestNew_endedSessionIsNotMistakenForAnother(t *testing.T) {
	s := newSandbox(t)
	s.run("new", "--cli", "codex", "k22")
	s.waitForAgents("codex []")
	before, _ := s.tmux("show-options", "-t", "=cd-k22:")

	s.run("new", "--cli", "codex", "k2", "--", "exit")
	s.waitForAgents("codex []", `codex ["exit"]`)
	for deadline := time.Now().Add(10 * time.Second); s.sessions()["cd-k2"] != "" && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}
	out := s.run("attach", "cd-k2")
	if !strings.Contains(out, "can't find session") {
		t.Errorf("attach to the ended cd-k2 printed\n%s", out)
	}
	if after, _ := s.tmux("show-options", "-t", "=cd-k22:"); after != before || before == "" {
		t.Errorf("cd-k22 options changed from %q to %q", before, after)
	}
}

// tmux expands formats in the directory given to "new-session -c", and #(...)
// in a format runs a shell command. A cloned repository can carry such a name.
func TestNew_directoryNameIsTakenLiterally(t *testing.T) {
	s := newSandbox(t)
	marker := filepath.Join(s.home, "marker")
	s.env = append(s.env, "CDT_MARKER="+marker) // a directory name cannot hold a "/"

	for i, base := range []string{"x#(touch $CDT_MARKER)", "w#S", "y#{session_name}"} {
		dir := filepath.Join(s.work, base)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		dir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		name := fmt.Sprintf("d%d", i)
		out := s.run("new", name, "--path", dir)
		for _, format := range []string{"#{session_path}", "#{pane_current_path}"} {
			var got string
			for deadline := time.Now().Add(5 * time.Second); got != dir && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				got, _ = s.tmux("display-message", "-p", "-t", "=cd-"+name+":", format)
			}
			if got != dir {
				t.Errorf("%s = %q, want %q\n%s", format, got, dir, out)
			}
		}
	}
	// The command of a format runs in the background.
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Error("the command in the directory name ran")
	}
}
