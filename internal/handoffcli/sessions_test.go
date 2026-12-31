package handoffcli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func runJSON(t *testing.T, args ...string) (int, reply) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(append(args, "--json"), strings.NewReader(""), &out, &errOut)
	return code, parseReply(t, out.String())
}

func listSessions(t *testing.T) []sessionInfo {
	t.Helper()
	code, r := runJSON(t, "sessions")
	if code != 0 || !r.OK {
		t.Fatalf("sessions: exit %d, %+v", code, r.Error)
	}
	var data struct {
		Sessions []sessionInfo `json:"sessions"`
	}
	if err := json.Unmarshal(r.Data, &data); err != nil {
		t.Fatal(err)
	}
	if data.Sessions == nil {
		t.Fatalf("sessions is not a list: %s", r.Data)
	}
	return data.Sessions
}

func TestSessionsWithoutServer(t *testing.T) {
	if alone(t) {
		return
	}
	newServer(t)
	if got := listSessions(t); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestSessions(t *testing.T) {
	if alone(t) {
		return
	}
	s := newServer(t)
	// Paths must survive a locale that is not UTF-8.
	t.Setenv("LANG", "C")
	t.Setenv("LC_ALL", "C")
	project, err := filepath.EvalSymlinks(os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	project = filepath.Join(project, "프로젝트|a")
	if err := os.Mkdir(project, 0o700); err != nil {
		t.Fatal(err)
	}

	s.tmux("new-session", "-d", "-s", "impl", "-c", project, s.agent("claude"))
	// The agent is in a window that is not the active one.
	s.tmux("new-session", "-d", "-s", "design", "-c", project, s.agent("codex"))
	s.tmux("new-window", "-t", "=design:", "sleep 600")
	// A grouped view of a session is not a second one.
	s.tmux("new-session", "-d", "-s", "view", "-t", "=impl")
	// Neither a plain shell nor a session whose agent has ended can be linked,
	// whatever their names.
	s.tmux("new-session", "-d", "-s", "cd-shell", "sleep 600")
	s.tmux("set-option", "-g", "remain-on-exit", "on")
	s.tmux("new-session", "-d", "-s", "cd-claude-ended", "true")

	got := listSessions(t)
	want := []sessionInfo{
		{Name: "impl", CLIs: []string{"claude"}, Path: project},
		{Name: "design", CLIs: []string{"codex"}, Path: project},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for _, name := range []string{"impl", "design"} {
		if id := s.instanceOption(name); id != "" {
			t.Errorf("listing gave %s the ID %q", name, id)
		}
	}

	var out bytes.Buffer
	if code := Run([]string{"sessions"}, nil, &out, &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	for _, part := range []string{"NAME", "impl", "codex", project} {
		if !strings.Contains(out.String(), part) {
			t.Errorf("text output lacks %q:\n%s", part, out.String())
		}
	}

	// An ID that exists is shown; an ended session drops out.
	s.tmux("set-option", "-t", "=impl:", "@cd_instance", "abcdefgh12345678")
	s.tmux("kill-session", "-t", "=design")
	got = listSessions(t)
	if len(got) != 1 || got[0].Instance != "abcdefgh12345678" {
		t.Fatalf("got %+v", got)
	}

	s.tmux("set-option", "-t", "=impl:", "@cd_instance", "bad")
	if code, r := runJSON(t, "sessions"); code != 1 || r.Error == nil || !strings.Contains(r.Error.Message, "session impl:") {
		t.Errorf("invalid stored ID: exit %d, %+v", code, r.Error)
	}

	if code, r := runJSON(t, "sessions", "extra"); code != 2 || r.Error == nil || r.Error.Code != "invalid_input" {
		t.Errorf("extra argument: exit %d", code)
	}
}
