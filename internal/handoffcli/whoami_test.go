package handoffcli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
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
	if got := whoami(t); got != (callerInfo{External: true}) {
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
		if got.External || got.Name != "k2" || len(got.Instance) != 16 || got.Server == "" || got != first {
			t.Errorf("pane %s: %+v, first %+v", pane, got, first)
		}
	}
	if first.Instance != s.instanceOption("k2") || s.instanceOption("k22") != "" {
		t.Errorf("ID set on the wrong session: %+v", first)
	}

	var out bytes.Buffer
	if code := Run([]string{"whoami"}, nil, &out, &out); code != 0 || !strings.Contains(out.String(), first.Instance) {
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
