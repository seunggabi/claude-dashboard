package cli

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/agent9s/internal/session"
)

// oldConfig sets everything that v0.25.1 knows.
const oldConfig = `refresh_interval: 2s
session_prefix: "cd-"
default_dir: ""
log_history: 500
cli: claude
notify: false
`

const soloGolden = "testdata/solo-v0.25.1.golden"

// Without handoff, one claude and one codex session are created, attached to and
// ended as in v0.25.1: the same output, tmux commands, agents and files. Only the commands
// that kill and that list the panes of all sessions are new ones.
//
// The golden file is what v0.25.1 itself did here. To record it again:
//
//	git worktree add /tmp/v0.25.1 v0.25.1
//	(cd /tmp/v0.25.1 && go build -ldflags "-X main.version=v9.9.9" -o /tmp/cd-v0.25.1 ./cmd/claude-dashboard)
//	CDT_BASELINE=/tmp/cd-v0.25.1 go test ./internal/cli -run TestSoloSessions
func TestSoloSessionsAreAsBefore(t *testing.T) {
	if old := os.Getenv("CDT_BASELINE"); old != "" {
		if err := os.WriteFile(soloGolden, []byte(soloSessions(t, old, false)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	golden, err := os.ReadFile(soloGolden)
	if err != nil {
		t.Fatal(err)
	}
	// Two lines name the program: its version, and a command to run instead.
	golden = bytes.ReplaceAll(golden, []byte("claude-dashboard v9.9.9"), []byte("agent9s v9.9.9"))
	golden = bytes.ReplaceAll(golden, []byte("  claude-dashboard new "), []byte("  agent9s new "))
	golden = regexp.MustCompile(`(?m)(^tmux \[-u\] \[list-panes\] \[-s\] \[-t\] \[\$\d\] .*\n)+`).ReplaceAllLiteral(golden,
		[]byte("tmux [-u] [list-panes] [-a] [-F] [#{session_id} #{window_active} #{pane_pid} #{pane_current_command}]\n"))
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for name, disabled := range map[string]bool{"never enabled": false, "enabled and disabled": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			want, got := strings.Split(string(golden), "\n"), strings.Split(soloSessions(t, self, disabled), "\n")
			for i := range max(len(want), len(got)) {
				if i >= len(want) || i >= len(got) || want[i] != got[i] {
					t.Fatalf("differs from v0.25.1 at line %d\n got: %q\nwant: %q\n\nall of it:\n%s",
						i+1, got[min(i, len(got)):min(i+3, len(got))], want[min(i, len(want)):min(i+3, len(want))], strings.Join(got, "\n"))
				}
			}
		})
	}
}

// soloSessions uses the dashboard in a sandbox and returns what it did.
func soloSessions(t *testing.T, dashboard string, disabled bool) string {
	s := newSandbox(t)
	s.isolate()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s.env = append(s.env, "CDT_VERSION=v9.9.9") // so that it acts as a release
	s.work = filepath.Join(s.home, "app")       // names come from the path below HOME
	must(os.Mkdir(s.work, 0o755))
	s.env = append(s.env, "PWD="+s.work) // as a shell sets it
	if disabled {
		s.run("handoff", "enable")
		if out := s.run("handoff", "disable"); !strings.Contains(out, "off") {
			t.Fatalf("disable: %s", out)
		}
	}
	for _, command := range []string{"agent9s", "claude-dashboard"} {
		must(os.Remove(filepath.Join(s.bin, command)))
		must(os.Symlink(dashboard, filepath.Join(s.bin, command)))
	}
	must(os.MkdirAll(filepath.Join(s.home, ".claude-dashboard"), 0o700))
	must(os.WriteFile(filepath.Join(s.home, ".claude-dashboard", "config.yaml"), []byte(oldConfig), 0o600))

	var did strings.Builder
	log := filepath.Join(s.home, "tmux.log")
	last := "" // the target of the last client
	commands := func() []string {
		data, err := os.ReadFile(log)
		if err != nil {
			return nil
		}
		must(os.Remove(log))
		// v0.25.1 did not ask for the PID of the server.
		data = bytes.ReplaceAll(data, []byte("#{session_created}:#{pid}|"), []byte("#{session_created}|"))
		// After a client attached, its pane is read again and again for a while, by
		// the clock, and maybe once after the command has ended. Nothing else is left
		// out.
		polled := map[string]bool{last: true}
		return slices.DeleteFunc(strings.Split(strings.TrimSuffix(string(data), "\n"), "\n"), func(l string) bool {
			if to, ok := strings.CutPrefix(l, "tmux [attach-session]"); ok {
				last, polled[to] = to, true
			}
			target, ok := strings.CutPrefix(strings.TrimSuffix(l, " [-p]"), "tmux [capture-pane]")
			return ok && strings.HasSuffix(l, " [-p]") && polled[target]
		})
	}
	commands()
	run := func(args ...string) {
		out := s.run(args...)
		fmt.Fprintf(&did, "== %q\n%s\n%s\n", args, out, strings.Join(commands(), "\n"))
	}

	run("--version")
	run("new", "--dry-run")
	run("new")
	s.waitForAgents("claude []")
	run("new", "--cli", "codex", "solo", "--model", "o3", "--", "fix it")
	s.waitForAgents("claude []", `codex ["--model" "o3" "fix it"]`)
	run("new")
	run("new", "--cli", "codex", "solo")
	run("new", "--cli", "claude", "solo")
	run("attach", "cd-solo")
	run("attach", "cd-none")
	if _, err := s.seat("cd-app")(command{Args: []string{"hook", "waiting"}}); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&did, "== hook waiting, in cd-app\n%s\n", strings.Join(commands(), "\n"))
	// A state that no output makes old: the status does not depend on the clock.
	waiting := func(name string) {
		t.Helper()
		_, err := s.tmux("set-option", "-t", "="+name+":", "@claude_state", "waiting:9999999999")
		must(err)
	}
	waiting("cd-app")
	waiting("cd-solo")
	run("status")

	// The dashboard, in a terminal that is a tmux server of its own.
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
	clients := func() string { out, _ := s.tmux("list-clients", "-F", "#{session_name}"); return out }

	terminal("new-session", "-d", "-x", "120", "-y", "30", "-c", s.work,
		"unset TMUX TMUX_PANE; "+session.ShellQuote(filepath.Join(s.bin, "agent9s"))+"; echo exit $?; read end")
	// Nothing cleans up after a test that was killed. The agents end by themselves.
	terminal("run-shell", "-b", "-d", "120", "-C", "kill-server")
	shows("◎ waiting")

	terminal("send-keys", "n")
	shows("enter:create")
	terminal("send-keys", "-l", "third")
	terminal("send-keys", "Enter")
	s.waitForAgents("claude []", `codex ["--model" "o3" "fix it"]`, "claude []")
	shows("cd-third")
	// Without a state from a hook the pane is read, once it has been quiet for a while.
	until("cd-third is not looked at", func() bool {
		data, _ := os.ReadFile(log)
		return strings.Contains(string(data), "[capture-pane] [-t] [$2]")
	})
	waiting("cd-third")

	for _, name := range []string{"cd-app", "cd-solo", "cd-third"} { // the first in the list each time
		terminal("send-keys", "Enter")
		until("not attached to "+name, func() bool { return clients() == name })
		_, err := s.tmux("detach-client", "-s", "="+name)
		must(err)
		shows("◎ waiting") // the list, and not what tmux says about the end of the client
		terminal("send-keys", "K")
		shows("Kill session '" + name + "'? (y/n)")
		terminal("send-keys", "y")
		until(name+" still runs", func() bool { return s.sessions()[name] == "" })
		until(name+" is still shown", func() bool { return !strings.Contains(terminal("capture-pane", "-p"), name) })
	}
	terminal("send-keys", "q")
	shows("exit 0")
	// How often the list is read depends on the clock.
	used := commands()
	for i, name := range []string{"cd-app", "cd-solo", "cd-third"} {
		// v0.25.1 killed by name. Now the ID and the time are looked at in the same step.
		kill := regexp.MustCompile(fmt.Sprintf(`^tmux \[-u\] \[has-session\] \[-t\] \[\$%d\] \[;\] \[if-shell\] \[-F\] \[-t\] \[\$%d\] \[#\{==:#\{session_id\} #\{session_created\} #\{pid\},\$%d \d+ \d+\}\] \[display-message -p -t '\$%d' killed ; kill-session -t '\$%d'\]$`, i, i, i, i, i))
		for j := range used {
			used[j] = kill.ReplaceAllLiteralString(used[j], "tmux [kill-session] [-t] [="+name+":]")
		}
	}
	slices.Sort(used)
	fmt.Fprintf(&did, "== the dashboard: create one with n, attach to and kill all\n%s\n", strings.Join(slices.Compact(used), "\n"))

	agents, err := os.ReadFile(filepath.Join(s.home, "agents.log"))
	must(err)
	fmt.Fprintf(&did, "== agents started\n%s== files\n", agents)
	var files []string
	must(filepath.WalkDir(s.home, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, _ := filepath.Rel(s.home, path)
		switch name {
		case ".", "Library", "agents.log", "tmux.log":
			return nil
		case "bin", ".agent9s", ".claude-dashboard/handoff": // the mailbox stays when handoff is turned off
			return fs.SkipDir
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		text := ""
		if !d.IsDir() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			text = fmt.Sprintf(" %q", data)
		}
		// The cache of a user is somewhere else on macOS.
		name = strings.Replace(name, "Library/Caches", ".cache", 1)
		if name != ".cache" && name != ".cache/claude-dashboard" { // two directories on macOS
			files = append(files, fmt.Sprintf("%s %s%s", info.Mode(), name, text))
		}
		return nil
	}))
	slices.Sort(files)
	did.WriteString(strings.Join(slices.Compact(files), "\n") + "\n")

	home, err := filepath.EvalSymlinks(s.home)
	must(err)
	text := strings.NewReplacer(home, "$HOME", s.home, "$HOME").Replace(did.String())
	return regexp.MustCompile(`:1\d{9}\b`).ReplaceAllString(text, ":TIME")
}
