package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/seunggabi/claude-dashboard/internal/config"
	"github.com/seunggabi/claude-dashboard/internal/session"
)

func key(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func managed(names ...string) []session.Session {
	sessions := make([]session.Session, len(names))
	for i, name := range names {
		sessions[i] = session.Session{Name: name, Managed: true, Status: session.StatusIdle}
	}
	return sessions
}

// The session named in the kill prompt must stay the target even if the list
// is refreshed, and the cursor now points at a different row, before the answer.
func TestKillTargetSurvivesRefresh(t *testing.T) {
	var m tea.Model = Model{sessions: managed("cd-a", "cd-b")}

	m, _ = m.Update(key("K"))
	m, _ = m.Update(SessionsMsg{Sessions: managed("cd-new", "cd-a", "cd-b")})

	got := m.(Model)
	if len(got.killTargets) != 1 || got.killTargets[0].Name != "cd-a" {
		t.Fatalf("kill targets = %v, want [cd-a]", got.killTargets)
	}
	if s, _ := got.selected(); s.Name != "cd-new" {
		t.Fatalf("test setup: cursor should now be on cd-new, got %q", s.Name)
	}
}

func TestKillIsRefusedForTerminalSessions(t *testing.T) {
	var m tea.Model = Model{sessions: []session.Session{{Name: "terminal/pts/1"}}}

	m, _ = m.Update(key("K"))

	got := m.(Model)
	if got.killTargets != nil || got.err == nil {
		t.Fatalf("expected an error and no kill prompt, got targets=%v err=%v", got.killTargets, got.err)
	}
}

func TestCursorIsClampedToFilteredList(t *testing.T) {
	m := Model{sessions: managed("cd-api", "cd-web", "cd-infra"), cursor: 2, scrollOffset: 2}

	m.filterQuery = "api"
	m.clampCursor()

	if m.cursor != 0 || m.scrollOffset != 0 {
		t.Fatalf("cursor=%d scrollOffset=%d, want 0 and 0", m.cursor, m.scrollOffset)
	}
	if s, ok := m.selected(); !ok || s.Name != "cd-api" {
		t.Fatalf("selected = %q (ok=%v), want cd-api", s.Name, ok)
	}

	m.filterQuery = "no-match"
	m.clampCursor()
	if _, ok := m.selected(); ok || m.cursor != 0 {
		t.Fatalf("empty list should select nothing with cursor 0, got cursor=%d", m.cursor)
	}
}

func TestFormatStatusSummary(t *testing.T) {
	s := func(st session.Status) session.Session { return session.Session{Status: st} }

	if got := formatStatusSummary([]session.Session{s(session.StatusIdle), s(session.StatusTerminal)}); got != "" {
		t.Errorf("nothing to report: got %q, want empty", got)
	}

	got := formatStatusSummary([]session.Session{
		s(session.StatusWaiting), s(session.StatusActive), s(session.StatusActive), s(session.StatusIdle),
	})
	want := "#[fg=black,bg=yellow,bold] ◎ 1 waiting #[default] ● 2 active | "
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestStatusIntervalGrowsWithSessions(t *testing.T) {
	for n, want := range map[int]int{0: 5, 1: 7, 17: 39, 27: 59, 100: 60} {
		if got := statusInterval(n); got != want {
			t.Errorf("statusInterval(%d) = %d, want %d", n, got, want)
		}
	}
}

func TestCachedStatusReusesFreshValue(t *testing.T) {
	file := filepath.Join(t.TempDir(), "status")
	calls := 0
	compute := func() string { calls++; return fmt.Sprintf("v%d", calls) }

	if got := cachedStatus(file, time.Minute, compute); got != "v1" {
		t.Fatalf("first run = %q, want v1", got)
	}
	if got := cachedStatus(file, time.Minute, compute); got != "v1" || calls != 1 {
		t.Fatalf("fresh cache = %q after %d computes, want v1 after 1", got, calls)
	}

	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(file, old, old); err != nil {
		t.Fatal(err)
	}
	if got := cachedStatus(file, time.Minute, compute); got != "v2" {
		t.Fatalf("stale cache = %q, want v2", got)
	}
}

// fakeSessions is a sessionSource with fixed answers.
type fakeSessions struct {
	paths, agents     map[string]string
	listErr, agentErr error
}

func (f fakeSessions) SessionPaths(context.Context) (map[string]string, error) {
	return f.paths, f.listErr
}

func (f fakeSessions) SessionAgent(_ context.Context, name string) (string, error) {
	return f.agents[name], f.agentErr
}

// running is a source with sessions given as name, agent pairs, all in the
// current directory.
func running(pairs ...string) fakeSessions {
	f := fakeSessions{paths: map[string]string{}, agents: map[string]string{}}
	for i := 0; i < len(pairs); i += 2 {
		f.paths[pairs[i]], f.agents[pairs[i]] = ".", pairs[i+1]
	}
	return f
}

func TestPlanSession_listFailureIsAnError(t *testing.T) {
	broken := errors.New("tmux broke")
	plan, err := planSession(NewOptions{Name: "k2", Agent: "codex"}, "claude", fakeSessions{listErr: broken})
	if !errors.Is(err, broken) || plan.Exists {
		t.Errorf("got %+v, %v; want an error that carries the cause", plan, err)
	}
}

func TestPlanSession_namedSession(t *testing.T) {
	list := running("cd-k2", "claude", "cd-x", "codex")
	tests := []struct {
		name, flag string
		want       SessionPlan
		conflict   bool
	}{
		{"new", "codex", SessionPlan{Name: "new", Agent: "codex"}, false},
		{"k", "", SessionPlan{Name: "k", Agent: "claude"}, false},
		{"x", "codex", SessionPlan{Name: "x", Agent: "codex", Exists: true}, false},
		// Without --cli the name alone picks the session.
		{"x", "", SessionPlan{Name: "x", Agent: "codex", Exists: true}, false},
		{"k2", "codex", SessionPlan{}, true},
	}
	for _, tt := range tests {
		got, err := planSession(NewOptions{Name: tt.name, Agent: tt.flag}, "claude", list)
		if tt.conflict {
			if err == nil || !strings.Contains(err.Error(), "cd-k2 runs claude in ") {
				t.Errorf("%s --cli %q: got %+v, %v; want a conflict", tt.name, tt.flag, got, err)
			}
			continue
		}
		got.Dir, got.Command = "", ""
		if err != nil || got != tt.want {
			t.Errorf("%s --cli %q: got %+v, %v; want %+v", tt.name, tt.flag, got, err, tt.want)
		}
	}
}

func TestPlanSession_unnamed(t *testing.T) {
	tests := []struct {
		desc, flag, configured string
		list                   []string
		want                   SessionPlan
		conflict               bool
	}{
		{"claude keeps the plain name", "claude", "claude", nil, SessionPlan{Name: "app", Agent: "claude"}, false},
		{"codex gets its own name", "codex", "claude", []string{"cd-app", "claude"}, SessionPlan{Name: "app-codex", Agent: "codex"}, false},
		{"codex from the config", "", "codex", []string{"cd-app", "claude"}, SessionPlan{Name: "app-codex", Agent: "codex"}, false},
		{"the flag beats the config", "claude", "codex", nil, SessionPlan{Name: "app", Agent: "claude"}, false},
		{"codex comes back to its session", "codex", "claude", []string{"cd-app", "claude", "cd-app-codex", "codex"}, SessionPlan{Name: "app-codex", Agent: "codex", Exists: true}, false},
		{"the suffixed name belongs to a claude session", "", "codex", []string{"cd-app-codex", "claude"}, SessionPlan{}, true},
		{"codex reuses its session from an older version", "codex", "claude", []string{"cd-app", "codex"}, SessionPlan{Name: "app", Agent: "codex", Exists: true}, false},
		{"its own name comes first", "codex", "claude", []string{"cd-app", "codex", "cd-app-codex", "codex"}, SessionPlan{Name: "app-codex", Agent: "codex", Exists: true}, false},
		{"no --cli attaches to the plain name as before", "", "claude", []string{"cd-app", "codex"}, SessionPlan{Name: "app", Agent: "codex", Exists: true}, false},
	}
	for _, tt := range tests {
		got, err := planSession(NewOptions{DefaultName: "app", Agent: tt.flag}, tt.configured, running(tt.list...))
		got.Dir, got.Command = "", ""
		if (err != nil) != tt.conflict || !tt.conflict && got != tt.want {
			t.Errorf("%s: got %+v, %v; want %+v, conflict %v", tt.desc, got, err, tt.want, tt.conflict)
		}
	}
}

func TestPlanSession_conflictPrintsACommandWithAFreeName(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("it's here", 0o755); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		opts NewOptions
		list []string
		want string
	}{
		{NewOptions{Name: "k2", Agent: "codex"}, []string{"cd-k2", "claude"},
			"claude-dashboard new --name=k2-codex --cli codex"},
		{NewOptions{Name: "k2", Agent: "codex", Path: "it's here"}, []string{"cd-k2", "claude", "cd-k2-codex", "codex", "cd-k2-codex-2", "claude"},
			`claude-dashboard new --name=k2-codex-3 --cli codex --path 'it'\''s here'`},
		{NewOptions{DefaultName: "-tmp-x", Agent: "codex"}, []string{"cd--tmp-x-codex", "claude"},
			"claude-dashboard new --name=-tmp-x-codex-2 --cli codex"},
		{NewOptions{Name: "k2", Agent: "claude", Path: "."}, []string{"cd-k2", "codex"},
			"claude-dashboard new --name=k2-claude --cli claude --path ."},
	}
	for _, tt := range tests {
		_, err := planSession(tt.opts, "claude", running(tt.list...))
		if err == nil || !strings.HasSuffix(err.Error(), "\n  "+tt.want) {
			t.Errorf("%+v: got %v, want the command %s", tt.opts, err, tt.want)
		}
	}
}

func TestSessionPlan_String(t *testing.T) {
	list := running("cd-k2", "claude")
	dir := t.TempDir()
	got, err := planSession(NewOptions{Name: "k3", Agent: "codex", Path: dir, Args: "-c", Rest: []string{"fix it; now"}}, "claude", list)
	want := "Name:    cd-k3\nPath:    " + dir + "\nCLI:     codex\nCommand: codex -c 'fix it; now'\nAction:  create a new session\n"
	if err != nil || got.String() != want {
		t.Errorf("got %v, %v; want\n%s", got, err, want)
	}
	got, err = planSession(NewOptions{Name: "k2"}, "claude", list)
	if err != nil || !strings.HasSuffix(got.String(), "CLI:     claude\nCommand: (already running)\nAction:  attach to the existing session\n") {
		t.Errorf("got %v, %v; want an attach", got, err)
	}
	got, err = planSession(NewOptions{Name: "k2", Agent: "codex"}, "claude", list)
	if err == nil || !strings.HasSuffix(got.String(), "CLI:     codex\nCommand: codex\nAction:  conflict, the name is taken\n") {
		t.Errorf("got %v, %v; want a conflict", got, err)
	}
	for _, opts := range []NewOptions{{Name: "a b"}, {Name: "k3", Agent: "sh"}, {Name: "k3", Args: "a;b"}, {Name: "k3", Path: dir + "/none"}} {
		if got, err := planSession(opts, "claude", list); err == nil {
			t.Errorf("%+v: got %v, want the error a real run gives", opts, got)
		}
	}
}

// app-codex is the default name of codex in app and of claude in app-codex.
// Without a name from the user, neither may end up in the other's session.
func TestPlanSession_unnamedStaysInItsDirectory(t *testing.T) {
	root := t.TempDir()
	app, appCodex, link := filepath.Join(root, "app"), filepath.Join(root, "app-codex"), filepath.Join(root, "link")
	for _, dir := range []string{app, appCodex} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(app, link); err != nil {
		t.Fatal(err)
	}
	one := func(name, dir, agent string) fakeSessions {
		return fakeSessions{paths: map[string]string{name: dir}, agents: map[string]string{name: agent}}
	}
	tests := []struct {
		desc, dir, base, flag string
		src                   fakeSessions
		name                  string
		exists, taken         bool
	}{
		{"claude in app-codex, codex of app", appCodex, "app-codex", "", one("cd-app-codex", app, "codex"), "app-codex", false, true},
		{"codex in app, claude of app-codex", app, "app", "codex", one("cd-app-codex", appCodex, "claude"), "app-codex", false, true},
		{"codex in app, codex of app-codex", app, "app", "codex", one("cd-app-codex", appCodex, "codex"), "app-codex", false, true},
		{"codex in app-codex, codex of app", appCodex, "app-codex", "codex", one("cd-app-codex", app, "codex"), "app-codex-codex", false, false},
		{"same agent, other directory", app, "app", "", one("cd-app", appCodex, "claude"), "app", false, true},
		{"same directory", app, "app", "codex", one("cd-app-codex", app, "codex"), "app-codex", true, false},
		{"same directory by a symlink", link, "app", "codex", one("cd-app-codex", app, "codex"), "app-codex", true, false},
		{"session opened by a symlink", app, "app", "codex", one("cd-app", link, "codex"), "app", true, false},
	}
	for _, tt := range tests {
		for _, byPath := range []bool{true, false} {
			opts := NewOptions{DefaultName: tt.base, Agent: tt.flag}
			if byPath {
				opts.Path = tt.dir
			} else {
				t.Chdir(tt.dir)
			}
			got, err := planSession(opts, "claude", tt.src)
			if got.Name != tt.name || got.Exists != tt.exists || got.Taken != tt.taken || (err != nil) != tt.taken {
				t.Errorf("%s (--path %v): got %+v, %v", tt.desc, byPath, got, err)
			}
		}
	}
	// A name from the user picks the session wherever it is.
	got, err := planSession(NewOptions{Name: "app", Path: appCodex}, "claude", one("cd-app", app, "claude"))
	if err != nil || !got.Exists || got.Dir != app {
		t.Errorf("named: got %+v, %v; want the session of app", got, err)
	}
}

func TestPlanSession_unknownAgentStopsOnlyWhenItMatters(t *testing.T) {
	src := running("cd-app", "", "cd-k2", "")
	src.agentErr = errors.New("ps broke")
	tests := []struct {
		opts   NewOptions
		wantOK bool
	}{
		{NewOptions{Name: "new", Agent: "codex"}, true},
		{NewOptions{Name: "k2"}, true},
		{NewOptions{DefaultName: "app"}, true},
		{NewOptions{DefaultName: "other", Agent: "codex"}, true},
		{NewOptions{Name: "k2", Agent: "codex"}, false},
		{NewOptions{DefaultName: "app", Agent: "codex"}, false}, // may be a codex session to reuse
	}
	for _, tt := range tests {
		if got, err := planSession(tt.opts, "claude", src); (err == nil) != tt.wantOK || !tt.wantOK && !errors.Is(err, src.agentErr) {
			t.Errorf("%+v: got %+v, %v; want ok %v", tt.opts, got, err, tt.wantOK)
		}
	}
}

// Keys that Bubble Tea reads at once, as after a stall, count one after the other. The
// answer to a question never comes with the key that asks, and pasted text is no key.
func TestKeysReadTogether(t *testing.T) {
	const quit = "\x03"
	for _, tt := range []struct {
		input  string
		cursor int
		view   View
		kill   string // the session that the question is about
		filter string
		name   string // in the form
	}{
		{input: "jjj", cursor: 3},
		{input: "jjjkk", cursor: 1},
		{input: "jjd", cursor: 2, view: ViewDetail},
		{input: "jj?q", cursor: 2},
		{input: "jj?jq", cursor: 2}, // this j scrolls the help
		{input: "jjK", cursor: 2, kill: "cd-c"},
		{input: "Ky", kill: "cd-a"},
		{input: "KY", kill: "cd-a"},
		{input: "jdKyy", cursor: 1, view: ViewDetail, kill: "cd-b"},
		{input: "Knjy", kill: "cd-a"},
		{input: "j/cd-Ky", filter: "cd-Ky"},
		{input: "jnjKy", cursor: 1, view: ViewCreate, name: "jKy"},
		{input: "\x1b[200~jjj\x1b[201~"},
		{input: "\x1b[200~jjd\x1b[201~"},
		{input: "\x1b[200~K\x1b[201~"},
		{input: "\x1b[200~Ky\x1b[201~"},
		{input: "K\x1b[200~y\x1b[201~", kill: "cd-a"},
	} {
		start := Model{sessions: managed("cd-a", "cd-b", "cd-c", "cd-d", "cd-e"), cfg: config.DefaultConfig(), filterText: newFilterInput(),
			width: 80, height: 24, stopRefresh: func() {}} // no query for the sessions
		result, err := tea.NewProgram(start, tea.WithInput(strings.NewReader(tt.input+quit)), tea.WithOutput(io.Discard), tea.WithoutSignalHandler()).Run()
		if err != nil {
			t.Fatal(err)
		}
		m, kill, name := result.(Model), "", ""
		if len(m.killTargets) > 0 {
			kill = m.killTargets[0].Name
		}
		if m.view == ViewCreate {
			name = m.createForm.NameInput.Value()
		}
		if m.cursor != tt.cursor || m.view != tt.view || kill != tt.kill || m.filterQuery != tt.filter || m.filtering != (tt.filter != "") || name != tt.name {
			t.Errorf("%q: cursor %d, view %v, to kill %q, filter %q, name %q; want %+v", tt.input, m.cursor, m.view, kill, m.filterQuery, name, tt)
		}
	}
	// In a text field they are text.
	var m tea.Model = Model{sessions: managed("cd-a", "cd-jjj"), cfg: config.DefaultConfig(), filterText: newFilterInput()}
	m, _ = m.Update(key("/"))
	m, _ = m.Update(key("jjj"))
	if got := m.(Model).filterQuery; got != "jjj" {
		t.Errorf("filter %q", got)
	}
	m, _ = Model{cfg: config.DefaultConfig()}.Update(key("n"))
	m, _ = m.Update(key("jjj"))
	if got := m.(Model); got.createForm.NameInput.Value() != "jjj" {
		t.Errorf("name %q", got.createForm.NameInput.Value())
	}
}
