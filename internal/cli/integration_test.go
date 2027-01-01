package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/seunggabi/agent9s/internal/app"
	"github.com/seunggabi/agent9s/internal/session"
)

// The test binary also plays the programs the integration tests run, under
// symlinks with their names: an agent is recognised by its process name.
func TestMain(m *testing.M) {
	switch filepath.Base(os.Args[0]) {
	case "agent9s", "claude-dashboard":
		Main(cmp.Or(os.Getenv("CDT_VERSION"), "dev"))
	case "claude", "codex":
		fakeAgent()
	case "ps":
		fakePS()
	default:
		os.Exit(m.Run())
	}
}

// fakeAgent records its arguments in $HOME and stays alive like an agent. It runs
// the commands that a test sends it, see seat. With the argument "exit" it ends
// at once. Its --help is the file codex-help in $HOME.
func fakeAgent() {
	if len(os.Args) > 1 && os.Args[1] == "--help" {
		help, _ := os.ReadFile(filepath.Join(os.Getenv("HOME"), "codex-help"))
		fmt.Print(string(help))
		return
	}
	line := fmt.Sprintf("%s %q\n", filepath.Base(os.Args[0]), os.Args[1:])
	f, err := os.OpenFile(filepath.Join(os.Getenv("HOME"), "agents.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, _ = f.WriteString(line)
		_ = f.Close()
	}
	if len(os.Args) > 1 && os.Args[1] == "exit" {
		return
	}
	go serveCommands(seatSocket(os.Getenv("TMUX_TMPDIR"), os.Getenv("TMUX_PANE")))
	// The cleanup of a test ends the tmux server. When the test process was killed,
	// there is none: then the agents end by themselves, and the server ends with its
	// last session. The folders of that run stay, which only a cleanup can remove.
	// The limit is for a process ID that is in use again.
	test, _ := strconv.Atoi(os.Getenv("CDT_PID"))
	for start := time.Now(); time.Since(start) < time.Hour && !errors.Is(syscall.Kill(test, 0), syscall.ESRCH); {
		time.Sleep(200 * time.Millisecond)
	}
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
	if err := os.WriteFile(filepath.Join(bin, "agent9s"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "ZDOTDIR=" + home, "SHELL=" + zsh, "PATH=" + bin + ":" + os.Getenv("PATH")}

	// The lines of an earlier setup, which must still work after the update.
	old := "alias cdn='claude-dashboard new'\nalias cxn='claude-dashboard new --cli codex'\n"
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}

	setup := exec.Command("bash", "../../alias.sh")
	setup.Env = env
	if out, err := setup.CombinedOutput(); err != nil {
		t.Fatalf("alias.sh: %v\n%s", err, out)
	}

	tests := []struct {
		line, words string // words are joined with "|"
		want        app.NewOptions
	}{
		{"a9 status", "status", app.NewOptions{}},
		{"cdn k2", "new|k2", app.NewOptions{Name: "k2"}},
		{"cxn k2", "new|--cli|codex|k2", app.NewOptions{Agent: "codex", Name: "k2"}},
		{"a9c", "new|--cli|claude", app.NewOptions{Agent: "claude"}},
		{"a9c k2", "new|--cli|claude|k2", app.NewOptions{Agent: "claude", Name: "k2"}},
		{"a9x", "new|--cli|codex", app.NewOptions{Agent: "codex"}},
		{"a9x k2", "new|--cli|codex|k2", app.NewOptions{Agent: "codex", Name: "k2"}},
		{"a9x k2 --path /tmp/x --model o3", "new|--cli|codex|k2|--path|/tmp/x|--model|o3",
			app.NewOptions{Agent: "codex", Name: "k2", Path: "/tmp/x", Args: "--model o3"}},
		{"a9x --name k2 -- 'fix the bug'", "new|--cli|codex|--name|k2|--|fix the bug",
			app.NewOptions{Agent: "codex", Name: "k2", Rest: []string{"fix the bug"}}},
		{"a9c my-project --path /tmp/x", "new|--cli|claude|my-project|--path|/tmp/x",
			app.NewOptions{Agent: "claude", Name: "my-project", Path: "/tmp/x"}},
		{"a9c -r", "new|--cli|claude|-r", app.NewOptions{Agent: "claude", Args: "-r"}},
		{"a9c -c", "new|--cli|claude|-c", app.NewOptions{Agent: "claude", Args: "-c"}},
		{"a9c my-project -r", "new|--cli|claude|my-project|-r", app.NewOptions{Agent: "claude", Name: "my-project", Args: "-r"}},
		{"a9c --name impl", "new|--cli|claude|--name|impl", app.NewOptions{Agent: "claude", Name: "impl"}},
		{"a9x --name design", "new|--cli|codex|--name|design", app.NewOptions{Agent: "codex", Name: "design"}},
		{"a9x -- resume --last", "new|--cli|codex|--|resume|--last",
			app.NewOptions{Agent: "codex", Rest: []string{"resume", "--last"}}},
		{"a9p -- 'add a flag'", "pair|--|add a flag", app.NewOptions{Rest: []string{"add a flag"}}},
		{"a9p --dry-run", "pair|--dry-run", app.NewOptions{DryRun: true}},
		{"a9h enable", "handoff|enable", app.NewOptions{}},
		{"a9h link create cd-design cd-impl", "handoff|link|create|cd-design|cd-impl", app.NewOptions{}},
		{"a9h design approve D1", "handoff|design|approve|D1", app.NewOptions{}},
		{"a9h --help", "handoff|--help", app.NewOptions{}},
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
		switch words[0] {
		case "pair":
			task, dryRun, _, err := parsePairArgs(words[1:])
			if err != nil || task != strings.Join(tt.want.Rest, " ") || dryRun != tt.want.DryRun {
				t.Errorf("%s: task %q, dry run %v, %v", tt.line, task, dryRun, err)
			}
			continue
		case "new":
		default:
			continue
		}
		got, err := parseNewArgs(words[1:])
		if err != nil || got.Agent != tt.want.Agent || got.Name != tt.want.Name || got.Path != tt.want.Path ||
			got.Args != tt.want.Args || strings.Join(got.Rest, "|") != strings.Join(tt.want.Rest, "|") {
			t.Errorf("%s: parsed as %+v, %v; want %+v", tt.line, got, err, tt.want)
		}
	}
}

// alias.sh adds the a9 aliases and updates the lines it wrote before the rename,
// and only those. The rc file is a symlink here, as in many dotfiles setups, and
// must stay one.
func TestAliasUpdate(t *testing.T) {
	const (
		oldCdn = "alias cdn='claude-dashboard new'\n"
		oldCxn = "alias cxn='claude-dashboard new --cli codex'\n"
		newCdn = "alias cdn='agent9s new'\n"
		newCxn = "alias cxn='agent9s new --cli codex'\n"
		oldA9  = "alias a9='claude-dashboard'\n"
		newA9  = "alias a9='agent9s'\n"
		newA9c = "alias a9c='agent9s new --cli claude'\n"
		newA9x = "alias a9x='agent9s new --cli codex'\n"
		newA9p = "alias a9p='agent9s pair'\n"
		newA9h = "alias a9h='agent9s handoff'\n"
		other  = "alias a9z='ls'\n" // must not pass for a9
		custom = "alias cdn='claude-dashboard new --model opus'\nalias cxn='claude-dashboard new --cli codex' # mine\n" +
			"alias a9='ls'\nalias a9c='ls'\nalias  a9x='ls'\nalias\ta9p='ls'\nalias a9h='ls'\n"
		fishA9s = "\nalias a9 'agent9s'\n\nalias a9c 'agent9s new --cli claude'\n\nalias a9x 'agent9s new --cli codex'\n" +
			"\nalias a9p 'agent9s pair'\n\nalias a9h 'agent9s handoff'\n"
		all = " a9 a9c a9x a9p a9h"
	)
	// What alias.sh appends: each line after an empty one.
	added := func(lines ...string) string { return "\n" + strings.Join(lines, "\n") }
	five := added(newA9, newA9c, newA9x, newA9p, newA9h)
	fallback := strings.ReplaceAll(added(newA9, newA9c, newA9x, newA9h), "agent9s", "claude-dashboard")
	tests := []struct {
		name, shell, rc, command, before, after, ready string
	}{
		{"new user zsh", "zsh", ".zshrc", "agent9s", "", five, all},
		{"new user bash", "bash", ".bashrc", "agent9s", "", five, all},
		{"new user fish", "fish", ".config/fish/config.fish", "agent9s", "", fishA9s, all},
		{"old lines", "zsh", ".zshrc", "agent9s", "a=1\n" + oldCdn + oldCxn + oldA9 + "b=2\n",
			"a=1\n" + newCdn + newCxn + newA9 + "b=2\n" + added(newA9c, newA9x, newA9p, newA9h), " cdn cxn" + all},
		{"only cdn", "zsh", ".zshrc", "agent9s", oldCdn + other, newCdn + other + five, " cdn" + all},
		{"agent9s not installed", "zsh", ".zshrc", "claude-dashboard", oldCdn + oldCxn,
			oldCdn + oldCxn + fallback, " cdn cxn a9 a9c a9x a9h"},
		{"agent9s installed later", "zsh", ".zshrc", "agent9s", oldCdn + fallback,
			newCdn + added(newA9, newA9c, newA9x, newA9h, newA9p), " cdn a9 a9c a9x a9p a9h"},
		{"neither installed", "zsh", ".zshrc", "other", oldCdn + oldCxn, oldCdn + oldCxn + five, all},
		{"own aliases", "zsh", ".zshrc", "agent9s", custom, custom, ""},
		{"fish", "fish", ".config/fish/config.fish", "agent9s",
			"alias cdn 'claude-dashboard new'\nalias cxn 'claude-dashboard new --cli codex'\n",
			"alias cdn 'agent9s new'\nalias cxn 'agent9s new --cli codex'\n" + fishA9s, " cdn cxn" + all},
	}
	// README has people source it, in zsh as well as in bash, where their own
	// aliases and options apply to it.
	const sourced = "alias cat='cat -n'\nset -o noclobber\nsource ../../alias.sh\necho alive"
	runners := map[string][]string{
		"bash":       {"bash", "../../alias.sh"},
		"zsh source": {requireTool(t, "zsh"), "-f", "-c", sourced},
		// From a file: bash 3.2 of macOS cannot source <(...), but this it can.
		"bash source": {"bash", "-O", "expand_aliases", "-c", sourced},
	}
	for _, tt := range tests {
		for how, args := range runners {
			t.Run(tt.name+"/"+how, func(t *testing.T) {
				home := t.TempDir()
				bin := filepath.Join(home, "bin")
				rc, target := filepath.Join(home, tt.rc), filepath.Join(home, "dotfiles-rc")
				for _, dir := range []string{bin, filepath.Dir(rc)} {
					if err := os.MkdirAll(dir, 0o755); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(filepath.Join(bin, tt.command), []byte("#!/bin/sh\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(target, []byte(tt.before), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, rc); err != nil {
					t.Fatal(err)
				}
				// The second run must change nothing.
				for run := 1; run <= 2; run++ {
					cmd := exec.Command(args[0], args[1:]...)
					// Not the PATH of the tests, which may have a real agent9s.
					cmd.Env = []string{"HOME=" + home, "SHELL=/bin/" + tt.shell, "PATH=" + bin + ":/usr/bin:/bin"}
					out, err := cmd.CombinedOutput()
					if err != nil || strings.HasSuffix(how, "source") && !strings.Contains(string(out), "alive") {
						t.Fatalf("run %d: %v\n%s", run, err, out)
					}
					if updates := run == 1 && strings.Contains(tt.before, "new'\n") && tt.command == "agent9s"; strings.Contains(string(out), "Updated") != updates {
						t.Errorf("run %d: says updated: %v, want %v\n%s", run, !updates, updates, out)
					}
					_, ready, _ := strings.Cut(string(out), "Ready to use:")
					if ready, _, _ = strings.Cut(ready, "\n"); ready != tt.ready {
						t.Errorf("run %d: ready %q, want %q\n%s", run, ready, tt.ready, out)
					}
					got, err := os.ReadFile(target)
					if err != nil || string(got) != tt.after {
						t.Fatalf("run %d: got %q, %v; want %q", run, got, err, tt.after)
					}
				}
				if info, err := os.Lstat(rc); err != nil || info.Mode()&os.ModeSymlink == 0 {
					t.Errorf("the rc file is no longer a symlink: %v, %v", info, err)
				}
				if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o600 {
					t.Errorf("the mode of the rc file changed: %v, %v", info, err)
				}
			})
		}
	}
}

// When the rc file cannot be written back, alias.sh names a full copy of it and
// stops there, without closing the shell it is sourced in.
func TestAliasUpdateWriteFails(t *testing.T) {
	home := t.TempDir()
	rc := filepath.Join(home, ".zshrc")
	before := "a=1\nalias cdn='claude-dashboard new'\nalias cxn='claude-dashboard new --cli codex'\n"
	if err := os.WriteFile(rc, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agent9s", "cat"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(requireTool(t, "zsh"), "-f", "-c", "source ../../alias.sh; echo alive")
	cmd.Env = []string{"HOME=" + home, "SHELL=/bin/zsh", "PATH=" + home + ":/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	_, rest, found := strings.Cut(string(out), "Its full content is in ")
	path, rest, _ := strings.Cut(rest, "\n")
	if err != nil || !found || rest != "alive\n" {
		t.Fatalf("%v\n%s", err, out)
	}
	defer func() { _ = os.Remove(path) }()
	want := strings.Replace(before, "cdn='claude-dashboard", "cdn='agent9s", 1)
	if got, err := os.ReadFile(path); err != nil || string(got) != want {
		t.Errorf("copy: got %q, %v; want %q", got, err, want)
	}
	if got, err := os.ReadFile(rc); err != nil || len(got) != 0 {
		t.Errorf("written to after the failure: %q, %v", got, err)
	}
}

// Sourcing alias.sh must leave the shell of the user as it was: open when the rc
// file is read-only, without set -e, and with an a9 of their own.
func TestAliasSourced(t *testing.T) {
	const own = "alias cdn='x'\nalias cxn='x'\n"
	tests := []struct {
		name, rc string
		mode     os.FileMode
		want     string
	}{
		{"read-only", own, 0o400, "Could not write"},
		{"read-only, old line", "alias cdn='claude-dashboard new'\n", 0o400, "Could not write"},
		{"own a9", own + "alias a9='my own'\n", 0o600, "a9='my own'"},
		{"unalias is no alias", own + "unalias a9 2>/dev/null\n", 0o600, "Added a9"},
	}
	shells := map[string][]string{
		"zsh":  {requireTool(t, "zsh"), "-f", "-c"},
		"bash": {"bash", "-O", "expand_aliases", "-c"},
	}
	for _, tt := range tests {
		for shell, args := range shells {
			t.Run(tt.name+"/"+shell, func(t *testing.T) {
				home := t.TempDir()
				rc := filepath.Join(home, ".zshrc")
				if err := os.WriteFile(rc, []byte(tt.rc), tt.mode); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(home, "agent9s"), []byte("#!/bin/sh\n"), 0o755); err != nil {
					t.Fatal(err)
				}
				line := `. "$HOME/.zshrc"; source ../../alias.sh; false; alias a9; echo alive`
				cmd := exec.Command(args[0], append(args[1:], line)...)
				cmd.Env = []string{"HOME=" + home, "SHELL=/bin/zsh", "PATH=" + home + ":/usr/bin:/bin"}
				out, err := cmd.CombinedOutput()
				if err != nil || !strings.HasSuffix(string(out), "alive\n") || !strings.Contains(string(out), tt.want) {
					t.Errorf("%v\n%s\nwant %q and a shell that goes on", err, out, tt.want)
				}
				if got, err := os.ReadFile(rc); tt.mode == 0o400 && (err != nil || string(got) != tt.rc) {
					t.Errorf("read-only file changed: %q, %v", got, err)
				}
			})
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
	for _, name := range []string{"agent9s", "claude-dashboard", "claude", "codex"} {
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
	// tmux -S does not create it, unlike a tmux without -S.
	if err := os.Mkdir(socketDir, 0o700); err != nil {
		t.Fatal(err)
	}
	// Written out in full, so that TMUX is not passed on.
	s.env = []string{
		"HOME=" + s.home, "TMUX_TMPDIR=" + tmuxDir, "SHELL=/bin/sh", "TERM=xterm",
		"PATH=" + s.bin + ":" + os.Getenv("PATH"), "AGENT9S_NO_SETUP=1",
		"CDT_PID=" + strconv.Itoa(os.Getpid()),
	}
	t.Cleanup(func() {
		_, _ = s.tmux("kill-server")
		seats, _ := filepath.Glob(seatSocket(tmuxDir, "*"))
		for _, path := range append(seats, s.socket, socketDir, tmuxDir) {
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

// run runs agent9s in the work directory. Without a terminal a
// successful "new" still ends with an error, from the attach.
func (s *sandbox) run(args ...string) string {
	cmd := exec.Command(filepath.Join(s.bin, "agent9s"), args...)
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
		{[]string{"new", "--cli", "claude", "k2"}, "agent9s new --name=k2-claude --cli claude"},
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
	if !strings.Contains(out, "no session named cd-k2") {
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

func TestNew_doesNotEnterAnotherDirectory(t *testing.T) {
	s := newSandbox(t)
	s.run("new", "--cli", "codex")
	s.waitForAgents("codex []")
	before := s.sessions()

	s.work += "-codex" // its default name is the one codex got in "app"
	if err := os.Mkdir(s.work, 0o755); err != nil {
		t.Fatal(err)
	}
	if out := s.run("new"); !strings.Contains(out, "session already exists") {
		t.Errorf("new in app-codex printed\n%s", out)
	}
	if after := s.sessions(); len(before) != 1 || fmt.Sprint(after) != fmt.Sprint(before) {
		t.Errorf("sessions changed from %v to %v", before, after)
	}
}

// The command a conflict prints must ask for the same thing again.
func TestNew_conflictCommandKeepsEveryOption(t *testing.T) {
	s := newSandbox(t)
	s.run("new", "k2")
	s.waitForAgents("claude []")
	dir := filepath.Join(s.work, "it's here")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	args := []string{"--cli", "codex", "k2", "--path", dir, "-c", "--args", "--model 'o 3'", "--", "fix it; $(now)", "", "--cli", "--"}
	want, err := parseNewArgs(args)
	if err != nil {
		t.Fatal(err)
	}
	_, command, ok := strings.Cut(s.run(append([]string{"new"}, args...)...), "agent9s new ")
	if !ok {
		t.Fatal("no command printed")
	}
	out, err := exec.Command("sh", "-c", `printf '%s\001' `+command).Output()
	if err != nil {
		t.Fatalf("%s: %v", command, err)
	}
	got, err := parseNewArgs(strings.Split(strings.TrimSuffix(string(out), "\x01"), "\x01"))
	want.Name = "k2-codex"
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%s\nparsed as %+v, %v\nwant      %+v", command, got, err, want)
	}
}

func TestNew_worksWithoutPsWhenNoSessionIsInTheWay(t *testing.T) {
	s := newSandbox(t)
	if err := os.WriteFile(filepath.Join(s.bin, "ps"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s.run("new", "k2")
	s.waitForAgents("claude []")
	if out := s.run("new", "--cli", "codex", "k2"); !strings.Contains(out, "ps failed") {
		t.Errorf("codex k2 without ps printed\n%s", out)
	}
	s.run("new", "--cli", "codex", "k3")
	s.waitForAgents("claude []", "codex []")
}

// A release build caches its version at every start and offers the tmux setup
// on a terminal. A dry run does neither.
func TestNew_dryRunSkipsTheStartupChores(t *testing.T) {
	s := newSandbox(t)
	s.env = append(s.env, "CDT_VERSION=v9.9.9", "AGENT9S_NO_SETUP=")
	cache := filepath.Join(s.home, ".cache")

	// A tmux pane is the terminal the setup prompt needs.
	if out, err := s.tmux("new-session", "-d", "-s", "terminal", "-c", s.work, "agent9s new --dry-run; sleep 60"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var screen string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		screen, _ = s.tmux("capture-pane", "-p", "-t", "=terminal:")
		if strings.Contains(screen, "Action:") || strings.Contains(screen, "[y/N]") {
			break
		}
	}
	if !strings.Contains(screen, "Action:") || strings.Contains(screen, "First run") {
		t.Errorf("dry run on a terminal shows\n%s", screen)
	}
	if _, err := os.Stat(cache); err == nil {
		t.Error("dry run wrote the version cache")
	}
	// After "--" it is a word for the agent, and the run a real one.
	s.run("new", "k2", "--", "--dry-run")
	s.waitForAgents(`claude ["--dry-run"]`)
	if _, err := os.Stat(cache); err != nil {
		t.Errorf("a real run wrote no version cache: %v", err)
	}
}

// The history script shows the file path, which holds the session name, with
// display-message, and tmux expands formats in that text.
func TestSaveHistory_messageShowsTheNameLiterally(t *testing.T) {
	s := newSandbox(t)
	realTmux := requireTool(t, "tmux")
	// Without a client a message goes nowhere: "-p" prints the expanded text.
	shim := "#!/bin/sh\nif [ \"$1\" = display-message ] && [ \"$2\" != -p ]; then shift; set -- display-message -p \"$@\"; fi\nexec " +
		session.ShellQuote(realTmux) + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(s.bin, "tmux"), []byte(shim), 0o755); err != nil {
		t.Fatal(err)
	}
	const name = "h#S#(touch marker)#{pane_id}"
	// new-session expands the name as well, so "##" stands for "#".
	out, err := s.tmux("new-session", "-d", "-P", "-F", "#{pane_id}", "-s", strings.ReplaceAll(name, "#", "##"), "echo hello; sleep 60")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}

	cmd := exec.Command("bash", "../../internal/setup/scripts/tmux-save-history.sh")
	// The sandbox's own server and pane, as run-shell would set them.
	cmd.Env = append(s.env, "TMUX="+s.socket+",0,0", "TMUX_PANE="+out)
	message, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(message), "tmux-history_"+name+"_") {
		t.Errorf("message = %q, %v; want the literal name %s", message, err, name)
	}
}

// Without a UTF-8 locale tmux prints other characters as "_", and a session's
// directory would no longer look like the one "new" runs in.
func TestNew_nonASCIIDirectoryInAnyLocale(t *testing.T) {
	utf8 := "LC_ALL=C.UTF-8"
	if runtime.GOOS == "darwin" {
		utf8 = "LC_ALL=en_US.UTF-8"
	}
	// CDT_LOCALE stands for no locale variable at all.
	locales := []string{"CDT_LOCALE=none", "LC_ALL=C", utf8}
	for _, server := range locales {
		t.Run("server "+server, func(t *testing.T) {
			s := newSandbox(t)
			s.work = filepath.Join(s.work, "한글")
			if err := os.Mkdir(s.work, 0o755); err != nil {
				t.Fatal(err)
			}
			base := s.env
			s.env = append(base[:len(base):len(base)], server)
			s.run("new") // starts the server
			s.waitForAgents("claude []")
			for _, client := range locales {
				s.env = append(base[:len(base):len(base)], client)
				if out := s.run("new"); !strings.Contains(out, "Attaching to existing session") {
					t.Errorf("client %s: new printed\n%s", client, out)
				}
				if out := s.run("new", "--dry-run"); !strings.Contains(out, "/한글\n") {
					t.Errorf("client %s: dry run printed\n%s", client, out)
				}
			}
			if got := s.sessions(); len(got) != 1 {
				t.Errorf("sessions = %v, want one", got)
			}
		})
	}
}

func TestNew_everySpellingOfAPathGivesOneName(t *testing.T) {
	s := newSandbox(t)
	parent := filepath.Join(s.home, "code")
	s.work = filepath.Join(parent, "app")
	if err := os.MkdirAll(s.work, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("app", filepath.Join(parent, "link")); err != nil {
		t.Fatal(err)
	}
	// As a shell sets it: links above the directory stay.
	s.env = append(s.env, "PWD="+s.work)
	for path, want := range map[string]string{
		s.work:                      "cd-code-app",
		s.work + "/":                "cd-code-app",
		parent + "/other/../app/./": "cd-code-app",
		"~/code/app":                "cd-code-app",
		"../../code/app":            "cd-code-app",
		".":                         "cd-code-app",
		parent + "/link":            "cd-code-link", // sessions keep the name of the link
	} {
		if out := s.run("new", "--dry-run", "--path", path); !strings.HasPrefix(out, "Name:    "+want+"\n") {
			t.Errorf("--path %s: want %s, got\n%s", path, want, out)
		}
	}
}

// The server that ends with its last session drops the commands that come then.
func TestNew_whileTheServerIsEnding(t *testing.T) {
	s := newSandbox(t)
	// The server writes the history when it ends, and here it waits for a reader.
	fifo := filepath.Join(s.home, "history")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"new-session", "-d", "-s", "last", "sleep 600"},
		{"set-option", "-g", "history-file", fifo},
		{"kill-session", "-t", "=last"},
	} {
		if out, err := s.tmux(args...); err != nil {
			t.Fatalf("tmux %v: %v: %s", args, err, out)
		}
	}
	time.AfterFunc(time.Second, func() { _, _ = os.ReadFile(fifo) })
	if out := s.run("new", "k2"); !strings.Contains(out, "Session 'cd-k2' created") || s.sessions()["cd-k2"] == "" {
		t.Errorf("new: %s\nsessions: %v", out, s.sessions())
	}
}
