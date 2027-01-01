package handoffcli

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func whoami(t *testing.T) callerInfo {
	t.Helper()
	code, r := runJSON(t, "whoami")
	if code != 0 || !r.OK {
		t.Fatalf("whoami: exit %d, %+v", code, r.Error)
	}
	var info callerInfo
	if err := json.Unmarshal(r.Data, &info); err != nil {
		t.Fatal(err)
	}
	return info
}

func TestWhoami(t *testing.T) {
	if alone(t) {
		return
	}
	s := newServer(t)
	s.tmux("new-session", "-d", "-s", "k2", s.agent("codex"))
	s.tmux("new-window", "-d", "-t", "=k2:", "sleep 600")
	s.tmux("split-window", "-d", "-t", "=k2:", "sleep 600")
	// Newer sessions are what tmux would pick by itself.
	s.tmux("new-session", "-d", "-s", "k22", s.agent("claude"))
	s.tmux("new-session", "-d", "-s", "view", "-t", "=k2")
	panes := strings.Split(s.tmux("list-panes", "-s", "-t", "=k2:", "-F", "#{pane_id}"), "\n")
	if len(panes) != 3 {
		t.Fatalf("panes = %q", panes)
	}

	// Outside tmux, even with a stray TMUX_PANE left in the environment.
	if got := whoami(t); !reflect.DeepEqual(got, callerInfo{External: true}) {
		t.Fatalf("outside tmux: %+v", got)
	}
	t.Setenv("TMUX_PANE", panes[0])
	if got := whoami(t); !got.External {
		t.Fatalf("TMUX_PANE without TMUX: %+v", got)
	}

	t.Setenv("TMUX", s.tmux("display-message", "-p", "#{socket_path},#{pid},0"))
	var first callerInfo
	for i, pane := range panes {
		t.Setenv("TMUX_PANE", pane)
		got := whoami(t)
		if i == 0 {
			first = got
		}
		if got.External || got.Name != "k2" || got.Instance != "" || got.Server == "" ||
			!reflect.DeepEqual(got.CLIs, []string{"codex"}) || !reflect.DeepEqual(got, first) {
			t.Errorf("pane %s: %+v, first %+v", pane, got, first)
		}
	}
	if id := s.instanceOption("k2") + s.instanceOption("k22"); id != "" {
		t.Errorf("whoami wrote the ID %q", id)
	}
	s.tmux("set-option", "-t", "=k2:", "@cd_instance", "abcdefgh12345678")
	if got := whoami(t); got.Instance != "abcdefgh12345678" {
		t.Errorf("existing ID not shown: %+v", got)
	}

	var out bytes.Buffer
	if code := Run([]string{"whoami"}, nil, &out, &out); code != 0 || !strings.Contains(out.String(), "abcdefgh12345678") {
		t.Errorf("text: exit %d, %q", code, out.String())
	}

	// A pane that is gone is an error, never "external".
	for _, pane := range []string{"%999", "=k2:"} {
		t.Setenv("TMUX_PANE", pane)
		if code, r := runJSON(t, "whoami"); code != 5 || r.OK || r.Error.Code != "not_found" {
			t.Errorf("pane %q: exit %d, %+v", pane, code, r)
		}
	}
}

// A pane ID and $TMUX outlive their server, and a new server numbers its panes
// from the start again.
func TestWhoamiStaleServer(t *testing.T) {
	if alone(t) {
		return
	}
	s := newServer(t)
	s.tmux("new-session", "-d", "-s", "old", s.agent("claude"))
	env := s.tmux("display-message", "-p", "#{socket_path},#{pid},0")
	t.Setenv("TMUX_PANE", s.tmux("list-panes", "-t", "=old:", "-F", "#{pane_id}"))
	s.tmux("kill-server")
	s.tmux("new-session", "-d", "-s", "new", s.agent("claude"))

	socket := s.tmux("display-message", "-p", "#{socket_path}")
	for name, value := range map[string]string{
		"earlier server": env,
		"no commas":      socket,
		"bad pid":        socket + ",x,0",
		"no such socket": socket + ".gone,1,0",
	} {
		t.Setenv("TMUX", value)
		if code, r := runJSON(t, "whoami"); code == 0 || r.OK {
			t.Errorf("%s: exit %d, %s", name, code, r.Data)
		}
	}
	// The test's own tmux calls must go back to the private default server.
	os.Unsetenv("TMUX")
	if id := s.instanceOption("new"); id != "" {
		t.Errorf("new session was given the ID %q", id)
	}
}

// The pane is looked up on the server of $TMUX, not on the default one. tmux by
// itself cuts the socket path in $TMUX at the first ",".
func TestWhoamiAsksTheServerInTMUX(t *testing.T) {
	if alone(t) {
		return
	}
	s := newServer(t)
	s.tmux("new-session", "-d", "-s", "default", s.agent("claude"))
	other := filepath.Join(os.Getenv("HOME"), "a,b")
	s.tmux("-S", other, "new-session", "-d", "-s", "theirs", s.agent("codex"))
	t.Cleanup(func() { _ = exec.Command("tmux", "-S", other, "kill-server").Run() })
	t.Setenv("TMUX", s.tmux("-S", other, "display-message", "-p", "#{socket_path},#{pid},0"))
	t.Setenv("TMUX_PANE", s.tmux("-S", other, "list-panes", "-t", "=theirs:", "-F", "#{pane_id}"))
	got := whoami(t)
	if got.Name != "theirs" || !reflect.DeepEqual(got.CLIs, []string{"codex"}) {
		t.Errorf("got %+v", got)
	}
}

// What is known about the parents decides, and never makes a session external.
func TestWhoamiWithoutTheParents(t *testing.T) {
	if alone(t) {
		return
	}
	s := newServer(t)
	s.tmux("new-session", "-d", "-s", "k2", s.agent("codex"))
	pid := s.tmux("display-message", "-p", "#{pid}")
	env := s.tmux("display-message", "-p", "#{socket_path},#{pid},0")
	pane := s.tmux("list-panes", "-t", "=k2:", "-F", "#{pane_id}")
	t.Setenv("TMUX", env)
	t.Setenv("TMUX_PANE", pane)
	ownPID = os.Getpid // not in the pane

	const table = "echo PID PPID TTY CPU MEM ARGS; echo 1 0 x 0 0 init; "
	shadow(t, "ps", table+"echo "+pid+" 1 x 0 0 tmux")
	if code, r := runJSON(t, "whoami"); code != 4 || r.OK || !strings.Contains(r.Error.Message, "does not run in the pane") {
		t.Errorf("readable: exit %d, %+v", code, r)
	}
	for _, other := range []string{"", "echo " + pid + " 1 x 0 0 nginx"} {
		shadow(t, "ps", table+other)
		if got := whoami(t); got.External || got.Name != "k2" {
			t.Errorf("in a container with %q: %+v", other, got)
		}
	}
	shadow(t, "ps", "exit 1")
	if code, r := runJSON(t, "whoami"); code == 0 || r.OK {
		t.Errorf("without ps: exit %d, %+v", code, r)
	}
}

// Nothing runs in a dead pane, whatever pid tmux shows for it.
func TestWhoamiInADeadPane(t *testing.T) {
	if alone(t) {
		return
	}
	s := newServer(t)
	s.tmux("new-session", "-d", "-s", "k2", "sleep 600")
	s.tmux("set-option", "-g", "remain-on-exit", "on")
	s.tmux("new-window", "-d", "-t", "=k2:9", "true")
	for deadline := time.Now().Add(10 * time.Second); s.tmux("display-message", "-p", "-t", "=k2:9", "#{pane_dead}") != "1"; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the pane is not dead")
		}
	}
	t.Setenv("TMUX", s.tmux("display-message", "-p", "#{socket_path},#{pid},0"))
	t.Setenv("TMUX_PANE", s.tmux("display-message", "-p", "-t", "=k2:9", "#{pane_id}"))
	if code, r := runJSON(t, "whoami"); code != 5 || r.OK || !strings.Contains(r.Error.Message, "has ended") {
		t.Errorf("exit %d, %+v", code, r)
	}
}
