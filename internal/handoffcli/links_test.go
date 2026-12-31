package handoffcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	// Commands such as commit start "git maintenance run --auto --detach", which
	// still removes its lock from .git/objects when the command has returned. A test
	// that compares .git before and after would blame that on this program.
	cmd := exec.Command("git", append([]string{"-c", "maintenance.auto=false", "-c", "gc.auto=0", "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestGitRunLeavesNothingRunning(t *testing.T) {
	trace, dir := filepath.Join(t.TempDir(), "trace"), t.TempDir()
	t.Setenv("GIT_TRACE", trace)
	gitRun(t, dir, "init", "-q")
	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
	out, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	if text := string(out); !strings.Contains(text, "commit") || strings.Contains(text, "git maintenance") || strings.Contains(text, "git gc") {
		t.Errorf("git started:\n%s", text)
	}
}

// newRepo makes a repository below the private HOME.
func newRepo(t *testing.T, name string) string {
	t.Helper()
	home, err := filepath.EvalSymlinks(os.Getenv("HOME"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	gitRun(t, dir, "init", "-q")
	gitRun(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
	return dir
}

func (s *testServer) session(name, cli, dir string) {
	s.t.Helper()
	s.tmux("new-session", "-d", "-s", name, "-c", dir, s.agent(cli))
}

// newProject starts a server with a designer and an implementer in one enabled
// repository, which becomes the current directory.
func newProject(t *testing.T) (*testServer, string) {
	t.Helper()
	s := newServer(t)
	repo := newRepo(t, "repo")
	t.Chdir(repo)
	s.session("design", "codex", repo)
	s.session("impl", "claude", repo)
	if code, r := runJSON(t, "enable"); code != 0 {
		t.Fatalf("enable: exit %d, %+v", code, r.Error)
	}
	return s, repo
}

// as runs f as a command in the first pane of the session; "" is outside tmux.
func (s *testServer) as(session string, f func()) {
	s.t.Helper()
	if session != "" {
		os.Setenv("TMUX", s.tmux("display-message", "-p", "#{socket_path},#{pid},0"))
		pane, _, _ := strings.Cut(s.tmux("list-panes", "-s", "-t", "="+session+":", "-F", "#{pane_id}"), "\n")
		os.Setenv("TMUX_PANE", pane)
		defer os.Unsetenv("TMUX")
		defer os.Unsetenv("TMUX_PANE")
	}
	f()
}

// must runs a command that succeeds and decodes its data.
func must[T any](t *testing.T, args ...string) T {
	t.Helper()
	var data T
	code, r := runJSON(t, args...)
	if code != 0 || !r.OK {
		t.Fatalf("%v: exit %d, %+v", args, code, r.Error)
	}
	if err := json.Unmarshal(r.Data, &data); err != nil {
		t.Fatal(err)
	}
	return data
}

type linkReply struct {
	Link    linkInfo `json:"link"`
	Created bool     `json:"created"`
}

type statusReply struct {
	Links  []linkInfo `json:"links"`
	Closed int        `json:"closed_not_shown"`
}

func refuse(t *testing.T, exit int, text string, args ...string) {
	t.Helper()
	code, r := runJSON(t, args...)
	if code != exit || r.Error == nil || !strings.Contains(r.Error.Message, text) {
		t.Errorf("%v: exit %d, %+v; want exit %d with %q", args, code, r.Error, exit, text)
	}
}

func projectStore(t *testing.T) *handoff.Store {
	t.Helper()
	s, err := openHere()
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func logSize(t *testing.T) int {
	t.Helper()
	st, err := projectStore(t).State()
	if err != nil {
		t.Fatal(err)
	}
	return len(st.Records)
}

// deliver sends a plain message as the commands to come do: pick the link, then
// append with its check.
func deliver(t *testing.T, self string, role handoff.Role, target string) error {
	t.Helper()
	store := projectStore(t)
	st, err := store.State()
	if err != nil {
		t.Fatal(err)
	}
	now, err := look(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	l, err := pickLink(st.Links(), now, self, role, target)
	if err != nil {
		return err
	}
	from, to, _ := l.Sides(self)
	_, err = store.Append(handoff.Draft{Kind: handoff.KindMessage, Link: l.ID, From: from, To: to, Body: "x"},
		handoff.CheckLink(l.ID, now.server, from, to))
	return err
}

// tree lists everything below dir with its mode and content.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[path] = info.Mode().String()
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			out[path] += string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNothingWorksBeforeEnable(t *testing.T) {
	if alone(t) {
		return
	}
	s := newServer(t)
	repo := newRepo(t, "repo")
	t.Chdir(repo)
	s.session("design", "codex", repo)
	s.session("impl", "claude", repo)
	home := os.Getenv("HOME")

	free := map[string]bool{"enable": true, "disable": true, "sessions": true, "whoami": true}
	check := func(state string) {
		t.Helper()
		before := tree(t, home)
		for name, cmd := range commands {
			if cmd.withoutEnable != free[name] {
				t.Errorf("%s: withoutEnable = %v", name, cmd.withoutEnable)
			}
			args := strings.Fields(name)
			if name == "link create" {
				args = append(args, "design", "impl")
			}
			if !free[name] {
				refuse(t, 4, "not enabled", args...)
			} else if name != "enable" {
				if code, r := runJSON(t, args...); code != 0 {
					t.Errorf("%s: %s: exit %d, %+v", state, name, code, r.Error)
				}
			}
		}
		if after := tree(t, home); !reflect.DeepEqual(before, after) {
			t.Errorf("%s: files changed: %v, was %v", state, after, before)
		}
		if id := s.instanceOption("design") + s.instanceOption("impl"); id != "" {
			t.Errorf("%s: sessions were given the ID %q", state, id)
		}
	}
	check("never enabled")
	must[any](t, "enable")
	must[any](t, "disable")
	check("disabled")

	// Another repository stays off.
	must[any](t, "enable")
	must[any](t, "enable")
	must[statusReply](t, "link", "status")
	t.Chdir(newRepo(t, "other"))
	refuse(t, 4, "not enabled", "link", "status")
}

func TestDisableKeepsLinks(t *testing.T) {
	if alone(t) {
		return
	}
	newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	must[any](t, "disable")
	refuse(t, 4, "not enabled", "link", "status")
	must[any](t, "enable")
	if got := must[statusReply](t, "link", "status").Links; len(got) != 1 || got[0].ID != l.ID {
		t.Errorf("links = %+v", got)
	}
}

func TestLinkCreateTwice(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	first := must[linkReply](t, "link", "create", "design", "impl")
	if !first.Created || first.Link.State != handoff.LinkActive || first.Link.Designer.Gone || first.Link.Implementer.Gone {
		t.Fatalf("first = %+v", first)
	}
	// By name, by either end, and by instance ID after a rename.
	for _, session := range []string{"", "design", "impl"} {
		s.as(session, func() {
			if again := must[linkReply](t, "link", "create", "design", "impl"); again.Created || again.Link.ID != first.Link.ID {
				t.Errorf("as %q: %+v", session, again)
			}
		})
	}
	s.tmux("rename-session", "-t", "=design", "renamed")
	again := must[linkReply](t, "link", "create", first.Link.Designer.Instance, "impl")
	if again.Created || again.Link.ID != first.Link.ID || again.Link.Designer.Name != "renamed" {
		t.Errorf("by instance ID: %+v", again)
	}
	if n := logSize(t); n != 1 {
		t.Errorf("%d records", n)
	}
}

func TestLinkRoles(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	s.session("both", "codex", repo)
	s.tmux("new-window", "-d", "-t", "=both:", s.agent("claude"))
	s.tmux("new-session", "-d", "-s", "shell", "-c", repo, "sleep 600")
	for _, c := range []struct {
		designer, implementer string
		exit                  int
		why                   string
	}{
		{"design", "design", 4, "cannot be linked to itself"},
		{"both", "both", 4, "cannot be linked to itself"},
		{"impl", "design", 4, "roles are swapped"},
		{"impl", "both", 4, "designer must run codex, but impl runs claude"},
		{"both", "design", 4, "implementer must run claude, but design runs codex"},
		{"design", "shell", 4, "runs no agent"},
		{"design", "nope", 5, `no session "nope"`},
		{"design", "imp", 5, `no session "imp"`},
	} {
		refuse(t, c.exit, c.why, "link", "create", c.designer, c.implementer)
	}
	refuse(t, 2, "name two sessions", "link", "create", "design")
	refuse(t, 2, "unknown option", "link", "create", "design", "impl", "--force")
	for _, name := range []string{"design", "impl", "both", "shell"} {
		if id := s.instanceOption(name); id != "" {
			t.Errorf("a refused link gave %s the ID %q", name, id)
		}
	}
	if n := logSize(t); n != 0 {
		t.Errorf("%d records", n)
	}
	// A session with both CLIs can take either part.
	must[linkReply](t, "link", "create", "both", "impl")
	must[linkReply](t, "link", "create", "design", "both")
}

func TestLinkNeedsOneRepository(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	worktree := filepath.Join(filepath.Dir(repo), "worktree")
	gitRun(t, repo, "worktree", "add", "-q", worktree)
	other := newRepo(t, "other")
	s.session("wt", "claude", worktree)
	s.session("foreign", "claude", other)
	s.session("foreign-design", "codex", other)

	must[linkReply](t, "link", "create", "design", "wt")
	refuse(t, 4, "foreign belongs to another repository", "link", "create", "design", "foreign")
	// Both in one repository, but not in this one.
	refuse(t, 4, "belongs to another repository", "link", "create", "foreign-design", "foreign")
	if id := s.instanceOption("foreign"); id != "" {
		t.Errorf("a refused link gave foreign the ID %q", id)
	}
	// The worktree has the same mailbox.
	t.Chdir(worktree)
	if got := must[statusReply](t, "link", "status").Links; len(got) != 1 {
		t.Errorf("links from the worktree = %+v", got)
	}
}

func TestStatusIsTheSameFromBothSides(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	made := must[linkReply](t, "link", "create", "design", "impl").Link
	seen := map[string]linkInfo{}
	for _, session := range []string{"", "design", "impl"} {
		s.as(session, func() {
			got := must[statusReply](t, "link", "status").Links
			if len(got) != 1 {
				t.Fatalf("as %q: %+v", session, got)
			}
			seen[session] = got[0]
		})
	}
	d, i := seen["design"], seen["impl"]
	if d.Role != handoff.RoleDesigner || d.Peer == nil || d.Peer.Name != "impl" || d.Peer.Role != handoff.RoleImplementer {
		t.Errorf("designer sees %+v", d)
	}
	if i.Role != handoff.RoleImplementer || i.Peer == nil || i.Peer.Name != "design" || i.Peer.Role != handoff.RoleDesigner {
		t.Errorf("implementer sees %+v", i)
	}
	if d.LinkedAt.IsZero() || seen[""].Peer != nil {
		t.Errorf("status = %+v", seen)
	}
	d.Role, d.Peer, i.Role, i.Peer = "", nil, "", nil
	if !reflect.DeepEqual(d, i) || !reflect.DeepEqual(d, seen[""]) || d.ID != made.ID {
		t.Errorf("the sides differ: %+v, %+v, %+v", d, i, seen[""])
	}

	s.tmux("kill-session", "-t", "=impl")
	got := must[linkReply](t, "link", "status", made.ID).Link
	if !got.Implementer.Gone || got.Designer.Gone || got.State != handoff.LinkActive {
		t.Errorf("after impl ended: %+v", got)
	}
	var out bytes.Buffer
	if code := Run([]string{"link", "status"}, nil, &out, &out); code != 0 || !strings.Contains(out.String(), "impl (gone)") {
		t.Errorf("exit %d: %s", code, out.String())
	}
	refuse(t, 5, "not found", "link", "status", "aaaaaaaaaaaaaaaa")
	refuse(t, 2, "not an ID", "link", "status", "../x")
}

func TestClosedLinkRefusesDeliveries(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	me := l.Designer.Instance
	if err := deliver(t, me, handoff.RoleDesigner, ""); err != nil {
		t.Fatal(err)
	}
	s.as("impl", func() {
		if got := must[linkReply](t, "link", "close", l.ID).Link; got.State != handoff.LinkClosed {
			t.Errorf("closed = %+v", got)
		}
	})
	must[linkReply](t, "link", "close", l.ID)
	for _, target := range []string{"", "impl", l.ID} {
		if err := deliver(t, me, handoff.RoleDesigner, target); asError(err).Exit != 4 {
			t.Errorf("to %q over a closed link: %v", target, err)
		}
	}
	page, err := projectStore(t).List(handoff.Query{Link: l.ID, Kind: handoff.KindMessage})
	if err != nil || len(page.Records) != 1 || page.Records[0].Body != "x" {
		t.Errorf("history = %+v, %v", page, err)
	}
	if got := must[statusReply](t, "link", "status"); len(got.Links) != 0 || got.Closed != 1 {
		t.Errorf("status = %+v", got)
	}
	if got := must[statusReply](t, "link", "status", "--all"); len(got.Links) != 1 {
		t.Errorf("status --all = %+v", got)
	}
}

func TestPauseAndResume(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	s.session("impl2", "claude", repo)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	me := l.Designer.Instance
	must[linkReply](t, "link", "pause", l.ID)
	for i := range 2 {
		if err := deliver(t, me, handoff.RoleDesigner, ""); asError(err).Exit != 4 || !strings.Contains(err.Error(), "paused by the user") {
			t.Errorf("send %d while paused: %v", i, err)
		}
	}
	s.as("design", func() { refuse(t, 4, "only who paused it", "link", "resume", l.ID) })
	s.as("impl2", func() {
		for _, verb := range []string{"pause", "resume", "close"} {
			refuse(t, 4, "not part of link", "link", verb, l.ID)
		}
	})
	before := logSize(t)
	if got := must[linkReply](t, "link", "resume", l.ID).Link; got.State != handoff.LinkActive {
		t.Errorf("resumed = %+v", got)
	}
	// Only the resume itself is new: what was refused is not sent now.
	if n := logSize(t); n != before+1 {
		t.Errorf("%d new records", n-before)
	}
	if err := deliver(t, me, handoff.RoleDesigner, ""); err != nil {
		t.Error(err)
	}
}

// Closing and linking again must not end the user's pause.
func TestSessionCannotCloseAPausedLink(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	must[linkReply](t, "link", "pause", l.ID)
	must[any](t, "disable")
	must[any](t, "enable")
	for _, session := range []string{"design", "impl"} {
		s.as(session, func() {
			refuse(t, 4, "only the user can close it now", "link", "close", l.ID)
			got := must[linkReply](t, "link", "create", "design", "impl")
			if got.Created || got.Link.ID != l.ID || got.Link.State != handoff.LinkPaused {
				t.Errorf("as %s: %+v", session, got)
			}
		})
	}
	// Nor must ending a session and starting it again, which gets no ID.
	s.tmux("kill-session", "-t", "=impl")
	s.session("impl", "claude", repo)
	s.as("impl", func() { refuse(t, 4, "paused by the user", "link", "create", "design", "impl") })
	if id := s.instanceOption("impl"); id != "" {
		t.Errorf("a refused link gave the ID %q", id)
	}
	if got := must[linkReply](t, "link", "close", l.ID).Link; got.State != handoff.LinkClosed {
		t.Errorf("closed by the user = %+v", got)
	}
}

func TestSeveralImplementers(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	s.session("impl2", "claude", repo)
	one := must[linkReply](t, "link", "create", "design", "impl").Link
	me := one.Designer.Instance
	two := must[linkReply](t, "link", "create", "design", "impl2").Link

	ambiguous := func(state string) {
		t.Helper()
		before := logSize(t)
		err := deliver(t, me, handoff.RoleDesigner, "")
		var e *Error
		if !errors.As(err, &e) || e.Exit != 2 || e.Code != "ambiguous_target" {
			t.Fatalf("%s: %v", state, err)
		}
		for _, part := range []string{"impl (link " + one.ID, "impl2 (link " + two.ID} {
			if !strings.Contains(e.Message, part) {
				t.Errorf("%s: %q lacks %q", state, e.Message, part)
			}
		}
		if n := logSize(t); n != before {
			t.Errorf("%s: something was sent", state)
		}
	}
	ambiguous("both active")
	for _, target := range []string{"impl2", two.ID, two.Implementer.Instance} {
		if err := deliver(t, me, handoff.RoleDesigner, target); err != nil {
			t.Errorf("to %q: %v", target, err)
		}
	}
	page, err := projectStore(t).List(handoff.Query{Kind: handoff.KindMessage, To: two.Implementer.Instance})
	if err != nil || len(page.Records) != 3 {
		t.Errorf("impl2 got %d messages, %v", len(page.Records), err)
	}
	// The other one must not get what was meant for a paused or ended session.
	must[linkReply](t, "link", "pause", one.ID)
	ambiguous("one paused")
	s.tmux("kill-session", "-t", "=impl")
	ambiguous("one gone")
	must[linkReply](t, "link", "close", one.ID)
	if err := deliver(t, me, handoff.RoleDesigner, ""); err != nil {
		t.Errorf("one left: %v", err)
	}
	// Seen from the implementer there is only the designer.
	if err := deliver(t, two.Implementer.Instance, handoff.RoleImplementer, ""); err != nil {
		t.Errorf("implementer: %v", err)
	}
	s.tmux("kill-session", "-t", "=impl2")
	if err := deliver(t, me, handoff.RoleDesigner, ""); err == nil || !strings.Contains(err.Error(), "impl2 has ended") {
		t.Errorf("to an ended session: %v", err)
	}
	if err := deliver(t, me, handoff.RoleDesigner, "nobody"); asError(err).Exit != 5 {
		t.Errorf("unknown target: %v", err)
	}
}

// damageRecord makes the record with this sequence unreadable.
func damageRecord(t *testing.T, seq int) {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(os.Getenv("HOME"), ".claude-dashboard", "handoff", projectStore(t).ProjectID(), "log", fmt.Sprintf("%012d-*", seq)))
	if err != nil || len(names) != 1 {
		t.Fatalf("record %d: %v, %v", seq, names, err)
	}
	if err := os.WriteFile(names[0], []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDamageDoesNotEndAPause(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	must[linkReply](t, "link", "pause", l.ID)
	damageRecord(t, 2)
	must[linkReply](t, "link", "confirm", l.ID)
	must[linkReply](t, "link", "pause", l.ID)
	for _, session := range []string{"design", "impl"} {
		s.as(session, func() {
			refuse(t, 4, "only the user can close it now", "link", "close", l.ID)
			if got := must[linkReply](t, "link", "create", "design", "impl"); got.Created || got.Link.State != handoff.LinkPaused {
				t.Errorf("as %s: %+v", session, got)
			}
		})
	}

	damageRecord(t, 1)
	for _, session := range []string{"design", "impl"} {
		s.as(session, func() { refuse(t, 4, "only the user can link", "link", "create", "design", "impl") })
	}
	if got := must[linkReply](t, "link", "create", "design", "impl"); !got.Created || got.Link.State != handoff.LinkActive {
		t.Errorf("linked by the user: %+v", got)
	}
}

type confirmReply struct {
	linkReply
	Warning *string `json:"warning"`
}

func TestConfirmWarnsOfALostPause(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	confirm := func(when string, warned bool, state handoff.LinkState) {
		t.Helper()
		got := must[confirmReply](t, "link", "confirm", l.ID)
		if (got.Warning != nil) != warned || got.Link.State != state {
			t.Errorf("%s: %+v", when, got)
		}
		if warned && !strings.Contains(*got.Warning, "a pause may have been lost") {
			t.Errorf("%s: %q", when, *got.Warning)
		}
	}
	text := func(args ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		if code := Run(args, strings.NewReader(""), &out, &errOut); code != 0 {
			t.Fatalf("%v: exit %d, %s", args, code, errOut.String())
		}
		return out.String()
	}
	confirm("nothing to confirm", false, handoff.LinkActive)
	s.tmux("kill-server")
	s.session("design", "codex", repo)
	s.session("impl", "claude", repo)
	confirm("after a restart", false, handoff.LinkActive) // record 2
	must[linkReply](t, "link", "pause", l.ID)             // record 3
	damageRecord(t, 3)
	confirm("a lost pause", true, handoff.LinkActive)
	confirm("again", false, handoff.LinkActive)

	// What the warning says to do: the missing pause can be made again, also
	// beside one that is still there.
	s.as("design", func() { must[linkReply](t, "link", "pause", l.ID) }) // record 5
	must[linkReply](t, "link", "pause", l.ID)                            // record 6
	damageRecord(t, 6)
	if got := text("link", "confirm", l.ID); !strings.Contains(got, "Warning: a record of this link is damaged") || !strings.Contains(got, "paused by the designer.") {
		t.Errorf("got %s", got)
	}
	must[linkReply](t, "link", "pause", l.ID)
	if got := text("link", "status"); !strings.Contains(got, "paused by the designer and the user") {
		t.Errorf("got %s", got)
	}
	if got := text("link", "confirm", l.ID); strings.Contains(got, "Warning") {
		t.Errorf("got %s", got)
	}
}

func TestDamagedConfirmationKeepsAPause(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	s.tmux("kill-server")
	s.session("design", "codex", repo)
	s.session("impl", "claude", repo)
	must[linkReply](t, "link", "confirm", l.ID)
	s.as("design", func() { must[linkReply](t, "link", "pause", l.ID) })
	damageRecord(t, 2)
	s.tmux("rename-session", "-t", "=impl", "moved")
	s.as("moved", func() {
		if got := must[linkReply](t, "link", "create", "design", "moved"); got.Created || got.Link.ID != l.ID || got.Link.State != handoff.LinkSuspended {
			t.Errorf("a renamed session got %+v", got)
		}
	})
	if got := must[linkReply](t, "link", "confirm", l.ID).Link; got.State != handoff.LinkPaused {
		t.Errorf("confirmed = %+v", got)
	}
}

func TestRestartSuspendsUntilTheUserConfirms(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	old := must[linkReply](t, "link", "create", "design", "impl").Link
	store := projectStore(t)
	from := handoff.Party{ID: old.Designer.Instance, Role: handoff.RoleDesigner}
	to := handoff.Party{ID: old.Implementer.Instance, Role: handoff.RoleImplementer}
	task, err := store.Append(handoff.Draft{Kind: "task", Link: old.ID, Task: handoff.Self, State: handoff.StateSent, From: from, To: to}, nil)
	if err != nil {
		t.Fatal(err)
	}

	s.tmux("kill-server")
	stopped := must[linkReply](t, "link", "status", old.ID).Link
	if stopped.State != handoff.LinkSuspended || stopped.Designer.Gone || !stopped.Designer.Unknown || !stopped.Implementer.Unknown {
		t.Errorf("without a server: %+v", stopped)
	}
	refuse(t, 1, "tmux does not answer", "link", "confirm", old.ID) // no server at all

	s.session("design", "codex", repo)
	refuse(t, 5, `no session "impl"`, "link", "confirm", old.ID)
	// The same name with another CLI is not the same party.
	s.session("impl", "codex", repo)
	refuse(t, 4, "implementer must run claude", "link", "confirm", old.ID)
	s.tmux("kill-session", "-t", "=impl")
	other := newRepo(t, "other")
	s.session("impl", "claude", other)
	refuse(t, 4, "another repository", "link", "confirm", old.ID)
	s.tmux("kill-session", "-t", "=impl")
	s.session("impl", "claude", repo)

	before := logSize(t)
	if got := must[linkReply](t, "link", "status", old.ID).Link; got.State != handoff.LinkSuspended {
		t.Errorf("after the restart: %+v", got)
	}
	if err := deliver(t, from.ID, handoff.RoleDesigner, ""); asError(err).Exit != 4 {
		t.Errorf("delivered over a suspended link: %v", err)
	}
	for _, session := range []string{"design", "impl"} {
		s.as(session, func() {
			refuse(t, 4, "only the user", "link", "confirm", old.ID)
			// A new link must not be a way around the confirmation.
			refuse(t, 4, "waits for the user", "link", "create", "design", "impl")
		})
	}
	startedBy = func() (string, error) { return "claude", nil }
	refuse(t, 4, "started by claude", "link", "confirm", old.ID)
	startedBy = func() (string, error) { return "", nil }
	if id := s.instanceOption("design") + s.instanceOption("impl"); id != "" || logSize(t) != before {
		t.Errorf("a refused confirmation wrote something: ID %q", id)
	}

	got := must[linkReply](t, "link", "confirm", old.ID).Link
	if got.ID != old.ID || got.State != handoff.LinkActive || !got.LinkedAt.Equal(old.LinkedAt) || got.Designer.Gone || got.Implementer.Gone ||
		got.Designer.Instance == old.Designer.Instance || got.Implementer.Instance == old.Implementer.Instance {
		t.Errorf("confirmed = %+v", got)
	}
	want := []taskInfo{{ID: task.ID, State: handoff.StateSent, Unassigned: []handoff.Role{handoff.RoleDesigner, handoff.RoleImplementer}}}
	if !reflect.DeepEqual(got.OpenTasks, want) {
		t.Errorf("open tasks = %+v", got.OpenTasks)
	}
	must[linkReply](t, "link", "confirm", old.ID)
	if n := logSize(t); n != before+1 {
		t.Errorf("%d new records, want the confirmation only", n-before)
	}
	if err := deliver(t, got.Designer.Instance, handoff.RoleDesigner, ""); err != nil {
		t.Error(err)
	}
}

func TestSessionsCannotEnable(t *testing.T) {
	if alone(t) {
		return
	}
	s := newServer(t)
	repo := newRepo(t, "repo")
	t.Chdir(repo)
	s.session("impl", "claude", repo)
	s.as("impl", func() {
		refuse(t, 4, "only the user", "enable")
		refuse(t, 4, "only the user", "disable")
	})
	if _, err := os.Stat(filepath.Join(os.Getenv("HOME"), ".claude-dashboard")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a refused enable wrote something: %v", err)
	}
}

// With real processes: who can turn handoff off, and who cannot.
func TestOnlyTheUserIsTheUser(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const clear = "env -u TMUX -u TMUX_PANE "
	cmd := func(prefix, name string) string {
		out := filepath.Join(repo, name)
		return fmt.Sprintf("cd '%s'; %s=1 %s '%s' disable > %s.tmp 2>&1; mv %s.tmp %s", repo, runEnv, prefix, self, out, out, out)
	}
	pane := func(line string) { s.tmux("new-session", "-d", line) }
	runShell := func(line string) { s.tmux("run-shell", "-t", "=impl:", line) }
	// Neither whoever runs this test nor a tmux server is a parent of it.
	detached := func(line string) {
		c := exec.Command("sh", "-c", `(sleep 1; exec sh -c "$0") >/dev/null 2>&1 &`, line)
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	for _, tc := range []struct {
		name, prefix, want string
		start              func(string)
	}{
		{"agent", clear + s.agent("claude"), "started by claude", detached},
		{"agent-in-pane", clear + s.agent("claude"), "started by claude", pane},
		{"pane", "", "only the user", pane},
		{"cleared-pane", clear, "started by tmux", pane},
		{"run-shell", "", "only one of", runShell},
		{"cleared-run-shell", clear, "started by tmux", runShell},
		{"user", clear, "Handoff is off", detached}, // last: it succeeds
	} {
		tc.start(cmd(tc.prefix, tc.name))
		var got string
		for deadline := time.Now().Add(20 * time.Second); got == "" && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
			text, _ := os.ReadFile(filepath.Join(repo, tc.name))
			got = string(text)
		}
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
		if on, err := projectStore(t).Enabled(); err != nil || on != (tc.name != "user") {
			t.Errorf("%s: enabled = %v, %v", tc.name, on, err)
		}
	}
}

func TestHalfATmuxEnvironmentIsNobody(t *testing.T) {
	if alone(t) {
		return
	}
	s, _ := newProject(t)
	env := s.tmux("display-message", "-p", "#{socket_path},#{pid},0")
	for name, value := range map[string]string{"TMUX": env, "TMUX_PANE": "%0"} {
		os.Setenv(name, value)
		refuse(t, 4, "only one of", "disable")
		os.Unsetenv(name)
	}
}

// On the same server a confirmation goes by the ID of a session, not by a name
// that another session has taken since.
func TestConfirmOnTheSameServer(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	log := filepath.Join(os.Getenv("HOME"), ".claude-dashboard", "handoff", projectStore(t).ProjectID(), "log")
	damage := func(seq int, id string) {
		name := fmt.Sprintf("%012d-%s-%s-.json", seq, id, l.ID)
		if err := os.WriteFile(filepath.Join(log, name), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	damage(2, "aaaaaaaaaaaaaaaa")
	s.tmux("rename-session", "-t", "=impl", "moved")
	s.session("impl", "claude", repo)
	got := must[linkReply](t, "link", "confirm", l.ID).Link
	if got.State != handoff.LinkActive || got.Implementer.Name != "moved" || got.Implementer.Instance != l.Implementer.Instance {
		t.Errorf("confirmed = %+v", got)
	}
	if id := s.instanceOption("impl"); id != "" {
		t.Errorf("the session with the old name got the ID %q", id)
	}

	damage(4, "bbbbbbbbbbbbbbbb")
	s.tmux("kill-session", "-t", "=moved")
	refuse(t, 4, "has ended", "link", "confirm", l.ID)
	if id := s.instanceOption("impl"); id != "" {
		t.Errorf("a refused confirmation gave the ID %q", id)
	}
}

func TestSessionWithoutADirectoryIsNotLinked(t *testing.T) {
	if alone(t) {
		return
	}
	newProject(t)
	store := projectStore(t)
	now, err := look(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	design, _ := now.find("design")
	impl, _ := now.find("impl")
	for _, dir := range []string{"", ".", "repo"} {
		impl.Path = dir
		if err := now.checkEnds(t.Context(), store, design, impl); err == nil || asError(err).Exit != 4 || !strings.Contains(err.Error(), "session impl belongs to") {
			t.Errorf("%q: %v", dir, err)
		}
		if _, err := openStore(dir); asError(err).Exit != 2 {
			t.Errorf("openStore(%q): %v", dir, err)
		}
	}
}

func TestOneBadInstanceIDStopsNobodyElse(t *testing.T) {
	if alone(t) {
		return
	}
	s, repo := newProject(t)
	l := must[linkReply](t, "link", "create", "design", "impl").Link
	s.session("bad", "claude", repo)
	s.tmux("set-option", "-t", "=bad:", "@cd_instance", "../../etc")
	must[statusReply](t, "link", "status")
	must[linkReply](t, "link", "pause", l.ID)
	must[linkReply](t, "link", "resume", l.ID)
	refuse(t, 4, "session bad: ", "link", "create", "design", "bad")
	must[linkReply](t, "link", "close", l.ID)
}

// A mailbox that cannot be used is a storage failure that names the file.
func TestUnusableMailbox(t *testing.T) {
	if alone(t) {
		return
	}
	newProject(t)
	store := projectStore(t)
	log := filepath.Join(os.Getenv("HOME"), ".claude-dashboard", "handoff", store.ProjectID(), "log")
	name := "000000000001-aaaaaaaaaaaaaaaa--.json"
	if err := os.WriteFile(filepath.Join(log, name), []byte(`{"v":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	refuse(t, 7, name, "link", "create", "design", "impl")
	if err := os.Rename(log, log+".away"); err != nil {
		t.Fatal(err)
	}
	refuse(t, 7, log, "link", "status")
	refuse(t, 7, log, "enable")
}

func TestEnableNamesTheProject(t *testing.T) {
	if alone(t) {
		return
	}
	newServer(t)
	repo := newRepo(t, "repo")
	t.Chdir(repo)
	var out bytes.Buffer
	want := filepath.Join(repo, ".git")
	if code := Run([]string{"enable"}, nil, &out, &out); code != 0 || !strings.Contains(out.String(), want) {
		t.Errorf("exit %d, %q; want the path %s", code, out.String(), want)
	}
}

func TestStoreErrorsHaveTheirExitCodes(t *testing.T) {
	for err, exit := range map[error]int{
		handoff.ErrNotEnabled:  4,
		handoff.ErrRefused:     4,
		handoff.ErrInvalid:     2,
		handoff.ErrTooLarge:    2,
		handoff.ErrNotFound:    5,
		handoff.ErrConflict:    6,
		handoff.ErrDamaged:     7,
		handoff.ErrUnsafePath:  7,
		handoff.ErrUnsupported: 7,
		handoff.ErrBusy:        7,
		&fs.PathError{Op: "write", Path: "x", Err: errors.New("disk full")}: 7,
		&fs.PathError{Op: "fork/exec", Path: "tmux", Err: errors.New("no")}: 1,
	} {
		if got := asError(fmt.Errorf("step: %w", err)).Exit; got != exit {
			t.Errorf("%v: exit %d, want %d", err, got, exit)
		}
	}
}
