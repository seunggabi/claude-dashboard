package tmux

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// newServer points tmux at a private server that is killed after the test and
// returns a function that runs tmux on it.
func newServer(t *testing.T) func(args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("tmux is required in CI")
		}
		t.Skip("tmux not installed")
	}
	// Short paths: a socket path has a small limit.
	dir, err := os.MkdirTemp("/tmp", "cd-tm-")
	if err != nil {
		t.Fatal(err)
	}
	// Registered first, so it runs after the server is killed.
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("HOME", dir)
	t.Setenv("TMUX_TMPDIR", dir)
	t.Setenv("SHELL", "/bin/sh")
	// TMUX wins over TMUX_TMPDIR: left set, these tests would use a live server.
	for _, name := range []string{"TMUX", "TMUX_PANE"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	t.Cleanup(func() { _ = exec.Command("tmux", "kill-server").Run() })
	return func(args ...string) string {
		t.Helper()
		out, err := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("tmux %v: %v: %s", args, err, out)
		}
		return strings.TrimSuffix(string(out), "\n")
	}
}

func names(run func(...string) string) []string {
	got := strings.Split(run("list-sessions", "-F", "#{session_name}"), "\n")
	slices.Sort(got)
	return got
}

func testClient(t *testing.T) *Client {
	t.Helper()
	c, err := NewClient()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// kill ends the session that has this name now.
func kill(t *testing.T, c *Client, name string) {
	t.Helper()
	raw := find(t, c, name)
	if err := c.KillSession(context.Background(), raw.ID, raw.Created, raw.Server); err != nil {
		t.Fatal(err)
	}
}

func find(t *testing.T, c *Client, name string) RawSession {
	t.Helper()
	raws, err := c.RawSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(raws, func(raw RawSession) bool { return raw.Name == name })
	if i < 0 {
		t.Fatalf("no session %s in %+v", name, raws)
	}
	return raws[i]
}

// cd-k2 is a prefix of cd-k22: nothing aimed at the first may reach the second.
func TestShorterNameDoesNotReachLongerSession(t *testing.T) {
	run := newServer(t)
	c := testClient(t)
	ctx := context.Background()
	run("new-session", "-d", "-s", "cd-k22", "printf K22; sleep 600")
	pid := run("list-panes", "-t", "=cd-k22:", "-F", "#{pane_pid}")

	if out, err := c.CapturePaneContent(ctx, "cd-k2", 0); err == nil {
		t.Errorf("capture of a missing session returned %q", out)
	}
	target := func(name string) string {
		got, err := c.Target(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got, err := c.PanePIDs(ctx, target("cd-k2")); err == nil || len(got) != 0 {
		t.Errorf("pane PIDs of a missing session = %v", got)
	}
	if got := names(run); !slices.Equal(got, []string{"cd-k22"}) {
		t.Fatalf("sessions = %q", got)
	}

	run("new-session", "-d", "-s", "cd-k2", "printf K2; sleep 600")
	run("new-session", "-d", "-s", "cd-view", "-t", "=cd-k2")
	if got, err := c.PanePIDs(ctx, target("cd-k2")); err != nil || len(got) != 1 || got[0] == pid {
		t.Errorf("pane PIDs of cd-k2 = %v", got)
	}
	// Killing one of two grouped sessions leaves the other.
	kill(t, c, "cd-k2")
	if got := names(run); !slices.Equal(got, []string{"cd-k22", "cd-view"}) {
		t.Fatalf("sessions = %q", got)
	}
}

// Sessions the user made may have names that tmux would read as a pattern, an
// ID or a session:window pair.
func TestNamesTheUserMade(t *testing.T) {
	run := newServer(t)
	c := testClient(t)
	ctx := context.Background()
	run("new-session", "-d", "-s", "other", "sleep 600")
	for _, name := range []string{"a b", "x.y", "p:q", "$0", "@1", "%0", "=eq", "-dash", "st*r", "q?[1]", "a|b", "한글"} {
		run("new-session", "-d", "-s", name, "sleep 600")
		ids := run("list-sessions", "-F", "#{session_id} #{session_name}")
		// What tmux made of the name, as a list would show it.
		lines := strings.Split(ids, "\n")
		slices.SortFunc(lines, func(a, b string) int {
			x, _, _ := strings.Cut(a, " ")
			y, _, _ := strings.Cut(b, " ")
			return sessionNumber(x) - sessionNumber(y)
		})
		id, real, _ := strings.Cut(lines[len(lines)-1], " ")

		target, err := c.Target(ctx, real)
		if err != nil {
			t.Errorf("%q: %v", real, err)
			continue
		}
		for _, args := range [][]string{
			{"display-message", "-p", "-t", target, "#{session_id}"},
			{"list-panes", "-t", target, "-F", "#{session_id}"},
			{"list-panes", "-s", "-t", target, "-F", "#{session_id}"},
		} {
			if got := run(args...); got != id {
				t.Errorf("%q: %v reached %q, want %s", real, args, got, id)
			}
		}
		if got, err := c.PanePIDs(ctx, target); err != nil || len(got) != 1 {
			t.Errorf("%q: pane PIDs = %v", real, got)
		}
		if _, err := c.CapturePaneContent(ctx, real, 0); err != nil {
			t.Errorf("%q: %v", real, err)
		}
		run("kill-session", "-t", target)
		if got := names(run); !slices.Equal(got, []string{"other"}) {
			t.Fatalf("%q: after kill, sessions = %q", real, got)
		}
	}
	if got, err := c.Target(ctx, "no such"); err == nil {
		t.Errorf("missing session got target %q", got)
	}
}

// tmux can warn on stderr and succeed: that is not part of the list.
func TestWarningsDoNotHideSessions(t *testing.T) {
	run := newServer(t)
	run("new-session", "-d", "-s", "a", "sleep 600")
	real, err := exec.LookPath("tmux")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	script := "#!/bin/sh\necho 'a warning' >&2\nexec '" + real + "' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	raws, err := testClient(t).RawSessions(context.Background())
	if err != nil || len(raws) != 1 || raws[0].Name != "a" {
		t.Errorf("sessions = %+v, %v", raws, err)
	}
}

// For the dashboard no server has no sessions. AnsweredSessions and Groups tell it
// from a server that has none.
func TestNoServerIsNotAnEmptyOne(t *testing.T) {
	run := newServer(t)
	c, ctx := testClient(t), context.Background()
	check := func(what string, want error) {
		t.Helper()
		if refs, err := c.Sessions(ctx); len(refs) != 0 || err != nil {
			t.Errorf("%s: Sessions = %v, %v", what, refs, err)
		}
		if raws, err := c.RawSessions(ctx); len(raws) != 0 || err != nil {
			t.Errorf("%s: RawSessions = %v, %v", what, raws, err)
		}
		if refs, err := c.AnsweredSessions(ctx); len(refs) != 0 || !errors.Is(err, want) {
			t.Errorf("%s: AnsweredSessions = %v, %v", what, refs, err)
		}
		if groups, err := c.Groups(ctx); len(groups) != 0 || !errors.Is(err, want) {
			t.Errorf("%s: Groups = %v, %v", what, groups, err)
		}
	}
	check("no server", ErrNoServer)
	run("new-session", "-d", "-s", "a", "sleep 600")
	run("set-option", "-g", "exit-empty", "off")
	run("kill-session", "-t", "=a")
	check("empty server", nil)
}

// Neither a new session with the same name nor, after a restart of the server, one with
// the same ID is taken for the session that was chosen.
func TestKillReachesOnlyTheChosenSession(t *testing.T) {
	run := newServer(t)
	c, ctx := testClient(t), context.Background()
	run("new-session", "-d", "-s", "keep", "sleep 600")
	run("new-session", "-d", "-s", "a", "sleep 600")
	old := find(t, c, "a")
	refused := func(what string, id string, created time.Time, want error) {
		t.Helper()
		before := names(run)
		if err := c.KillSession(ctx, id, created, old.Server); err == nil || want != nil && !errors.Is(err, want) {
			t.Errorf("%s: %v", what, err)
		}
		if got := names(run); !slices.Equal(got, before) {
			t.Errorf("%s: sessions = %q, before %q", what, got, before)
		}
	}
	refused("another time", old.ID, old.Created.Add(-time.Second), ErrSessionEnded)
	refused("no ID", "", old.Created, nil)
	refused("no time", old.ID, time.Time{}, ErrSessionEnded)

	run("rename-session", "-t", "=a", "b")
	run("new-session", "-d", "-s", "a", "sleep 600")
	if err := c.KillSession(ctx, old.ID, old.Created, old.Server); err != nil {
		t.Errorf("a session with a new name is still the same: %v", err)
	}
	if got := names(run); !slices.Equal(got, []string{"a", "keep"}) {
		t.Fatalf("sessions = %q", got)
	}
	refused("a new session with the name", old.ID, old.Created, ErrSessionEnded)

	run("kill-server")
	if err := c.KillSession(ctx, old.ID, old.Created, old.Server); !errors.Is(err, ErrNoServer) {
		t.Errorf("without a server: %v", err)
	}
	run("new-session", "-d", "-s", "keep", "sleep 600")
	run("new-session", "-d", "-s", "a", "sleep 600")
	if id := find(t, c, "a").ID; id != old.ID {
		t.Fatalf("test setup: ID %s after the restart, %s before", id, old.ID)
	}
	refused("the same name and ID after a restart", old.ID, old.Created, ErrSessionEnded)
	// tmux knows the time in seconds only, so a quick restart may give the same one.
	again := find(t, c, "a")
	refused("the same time too", again.ID, again.Created, ErrSessionEnded)
}

// A command that comes while the server ends with its last session is run again.
func TestServerThatIsEnding(t *testing.T) {
	for what, call := range map[string]func(c *Client) error{
		"list": func(c *Client) error {
			raws, err := c.RawSessions(context.Background())
			if len(raws) != 0 {
				t.Errorf("sessions = %+v", raws)
			}
			return err
		},
		"new": func(c *Client) error {
			if err := c.NewSession(context.Background(), "b", "", "sleep 600"); err != nil {
				return err
			}
			find(t, c, "b")
			return nil
		},
	} {
		t.Run(what, func(t *testing.T) {
			run := newServer(t)
			// The server writes the history when it ends, and here it waits for a reader.
			fifo := filepath.Join(os.Getenv("HOME"), "history")
			if err := syscall.Mkfifo(fifo, 0o600); err != nil {
				t.Fatal(err)
			}
			run("new-session", "-d", "-s", "last", "sleep 600")
			run("set-option", "-g", "history-file", fifo)
			run("kill-session", "-t", "=last")
			time.AfterFunc(500*time.Millisecond, func() { _, _ = os.ReadFile(fifo) })
			if err := call(testClient(t)); err != nil {
				t.Error(err)
			}
		})
	}
}

// A server that goes on like that is a failure, and not one without sessions.
func TestServerThatDoesNotEnd(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "tmux")
	script := "#!/bin/sh\necho >> '" + dir + "/calls'\necho 'server exited unexpectedly' >&2\nexit 1\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	c, ctx := &Client{tmuxPath: fake}, context.Background()
	_, listErr := c.RawSessions(ctx)
	for what, err := range map[string]error{"list": listErr, "new": c.NewSession(ctx, "a", "", "")} {
		if err == nil || errors.Is(err, ErrNoServer) || !strings.Contains(err.Error(), "server exited unexpectedly") {
			t.Errorf("%s: %v", what, err)
		}
	}
	if calls, _ := os.ReadFile(filepath.Join(dir, "calls")); len(calls) != 2*endingTries {
		t.Errorf("%d calls, want %d", len(calls), 2*endingTries)
	}
}

// The server of tmux 3.2 and 3.2a crashes on a format about the time of a session that
// is not there. This one crashes on everything but a call that looks for it first.
func TestKillDoesNotCrashAnOldServer(t *testing.T) {
	fake := filepath.Join(t.TempDir(), "tmux")
	script := `#!/bin/sh
case "$*" in
"-u has-session -t \$1 ; "*) echo "can't find session: \$1" >&2 ;;
*) echo "server exited unexpectedly" >&2 ;;
esac
exit 1
`
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := (&Client{tmuxPath: fake}).KillSession(context.Background(), "$1", time.Unix(1700000000, 0), 0); !errors.Is(err, ErrSessionEnded) {
		t.Errorf("got %v", err)
	}
}

// One call for all sessions says what a call for each of them says.
func TestPanesOfAllSessions(t *testing.T) {
	run := newServer(t)
	c := testClient(t)
	ctx := context.Background()
	run("new-session", "-d", "-s", "two", "exec sleep 600")
	run("split-window", "-d", "-t", "=two:", "exec sleep 601")
	run("new-window", "-t", "=two:", "exec sleep 602") // the active one, listed last
	run("split-window", "-t", "=two:", "exec sleep 603")
	run("new-session", "-d", "-s", "grouped", "-t", "=two")
	run("select-window", "-t", "=grouped:0")
	run("new-session", "-d", "-s", "a b|c", "exec sleep 604")

	// A new pane runs tmux and a shell for a moment.
	for range 100 {
		if strings.Count(run("list-panes", "-a", "-F", "#{pane_current_command}"), "sleep") == 9 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	all, err := c.Panes(ctx, "")
	if err != nil || len(all) != 3 {
		t.Fatalf("panes = %v, %v", all, err)
	}
	for id, panes := range all {
		if one, err := c.Panes(ctx, id); err != nil || len(one) != 1 || !slices.Equal(one[id], panes) {
			t.Errorf("%s: asked for alone %v, want %v, %v", id, one, panes, err)
		}
		var pids, active []string
		for _, p := range panes {
			pids = append(pids, p.PID)
			if p.Active {
				active = append(active, p.PID+" "+p.Command)
			}
		}
		if want, err := c.PanePIDs(ctx, id); err != nil || !slices.Equal(pids, want) {
			t.Errorf("%s: PIDs %v, want %v, %v", id, pids, want, err)
		}
		if want := run("list-panes", "-t", id, "-F", "#{pane_pid} #{pane_current_command}"); strings.Join(active, "\n") != want {
			t.Errorf("%s: active window %q, want %q", id, active, want)
		}
	}
	if slices.Equal(all["$0"], all["$1"]) {
		t.Error("the grouped session has the active window of the other")
	}
}

func TestHasClaudeProcess(t *testing.T) {
	children := map[string][]ProcEntry{"1": {{PID: "9", Args: "claude"}}}
	for _, tc := range []struct {
		panes []Pane
		want  bool
	}{
		{nil, false},
		{[]Pane{{"1", "zsh", true}}, true},
		{[]Pane{{"1", "zsh", false}}, false},
		{[]Pane{{"2", "zsh", true}, {"1", "zsh", true}}, false}, // only the tree of the first
		{[]Pane{{"2", "zsh", true}, {"3", "My Claude", true}}, true},
		{[]Pane{{"2", "zsh", true}, {"3", "claude", false}}, false},
	} {
		if got := HasClaudeProcess(tc.panes, children); got != tc.want {
			t.Errorf("%v: %v", tc.panes, got)
		}
	}
}
