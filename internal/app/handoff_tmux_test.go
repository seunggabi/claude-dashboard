package app

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/seunggabi/claude-dashboard/internal/config"
	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/tmux"
	"github.com/seunggabi/claude-dashboard/internal/ui"
)

// One call that tmux does not answer, as a busy server does, ends no session.
func TestOneFailedTmuxCallEndsNoSession(t *testing.T) {
	for _, call := range []string{"display-message", "@cd_instance", "window_activity", "list-panes", "capture-pane"} {
		t.Run(call, func(t *testing.T) {
			o := newOffice(t)
			designer, implementer := o.hire("cd-design", handoff.RoleDesigner), o.hire("cd-impl", handoff.RoleImplementer)
			o.ask(o.task(o.link(designer, implementer), designText), "?")

			bin := t.TempDir()
			t.Setenv("PATH", bin+":/usr/bin:/bin")
			t.Setenv("BIN", bin)
			raw := ""
			for n, p := range []handoff.Party{designer, implementer} {
				raw += fmt.Sprintf("N|$%d|%s\n", n, p.Name)
			}
			for n := range 2 {
				raw += fmt.Sprintf("S|$%d|1700000000|0|1|1700000000||%s\n", n, o.dir)
			}
			for name, text := range map[string]string{
				"raw": raw,
				"ids": designer.ID + "|cd-design\n" + implementer.ID + "|cd-impl\n",
				"ps":  "#!/bin/sh\necho 'PID PPID TTY %CPU %MEM ARGS'\n",
				"tmux": `#!/bin/sh
echo "$*" >> "$BIN/calls"
if [ -e "$BIN/down" ]; then echo "no server running on /tmp/x" >&2; exit 1; fi
if [ -e "$BIN/fail" ]; then case "$*" in *` + call + `*) mv "$BIN/fail" "$BIN/failed"; echo "no server running on /tmp/x" >&2; exit 1 ;; esac; fi
case "$*" in
*@cd_instance*) cat "$BIN/ids" ;;
*list-sessions*) cat "$BIN/raw" ;;
*display-message*) echo ` + testServer + ` ;;
*list-panes*) echo '1 999999' ;;
esac
`,
			} {
				check(t, os.WriteFile(filepath.Join(bin, name), []byte(text), 0o755))
			}
			client, err := tmux.NewClient()
			check(t, err)
			loader := newHandoffLoader(client)
			loader.root = o.root
			var news []ui.HandoffNews
			loader.tell = func(h ui.Handoff) { news = h.News }
			start := o.model(120, 30).(Model)
			start.manager, start.loader = session.NewManager(client), loader
			var m tea.Model = start
			refresh := func() {
				got := m.(Model)
				query := got.startRefresh(false)
				var look tea.Cmd
				m, look = tea.Model(got).Update(query())
				if look != nil {
					m, _ = m.Update(look())
				}
			}
			refresh()
			m = press(m, "d")
			good := screen(m)
			contains(t, good, "cd-impl", "question")
			before := fmt.Sprint(news)

			check(t, os.Remove(filepath.Join(bin, "calls")))
			refresh()
			calls, err := os.ReadFile(filepath.Join(bin, "calls"))
			check(t, err)
			if n := strings.Count(string(calls), "\n"); n != 7 { // the sessions, the server, the IDs, and two for each session
				t.Errorf("%d calls for a refresh:\n%s", n, calls)
			}

			check(t, os.WriteFile(filepath.Join(bin, "fail"), nil, 0o600))
			refresh()
			if _, err := os.Stat(filepath.Join(bin, "failed")); err != nil {
				t.Fatal("no call failed")
			}
			if got := screen(m); got != good {
				t.Errorf("after one failure:\n%s\nbefore it:\n%s", got, good)
			}
			if got := fmt.Sprint(news); got != before {
				t.Errorf("news %s, before %s", got, before)
			}
			refresh()
			if got := screen(m); got != good {
				t.Errorf("after the next good one:\n%s", got)
			}

			// A server that has really ended leaves nothing behind in the list.
			m = press(m, "esc")
			check(t, os.WriteFile(filepath.Join(bin, "down"), nil, 0o600))
			refresh()
			if got := m.(Model); len(got.sessions) != 0 || got.err != nil {
				t.Errorf("without a server: %+v, %v", got.sessions, got.err)
			}
		})
	}
}

// A failed call moves the selection to no other session, and a session that is to be
// killed is the one that was selected when the key was pressed.
func TestTheSelectedSessionStaysTheOneToKill(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("BIN", bin)
	for name, text := range map[string]string{
		"ps": "echo 'PID PPID TTY %CPU %MEM ARGS\n100 1 ttys001 1 1 codex'\n",
		"tmux": `case "$*" in
*list-sessions*)
	[ -e "$BIN/ended" ] || printf 'N|$0|work\n'
	printf 'N|$1|cd-b\nN|$2|cd-c\n'
	for n in 0 1 2; do printf 'S|$%s|1700000000|0|1|1700000000||/\n' $n; done ;;
*list-panes*'$0'*) [ ! -e "$BIN/fail" ] || exit 1; echo '1 100' ;;
*list-panes*) echo '1 999' ;;
*kill-session*) echo "$*" >> "$BIN/killed"; echo killed ;;
esac
`,
	} {
		check(t, os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+text), 0o755))
	}
	client, err := tmux.NewClient()
	check(t, err)
	var m tea.Model = Model{manager: session.NewManager(client), cfg: config.DefaultConfig(), filterText: newFilterInput(), width: 120, height: 24}
	refresh := func() {
		got := m.(Model)
		query := got.startRefresh(false)
		m, _ = tea.Model(got).Update(query())
	}
	refresh()
	if got := selectedName(m); got != "work" {
		t.Fatalf("%q is selected", got)
	}
	check(t, os.WriteFile(filepath.Join(bin, "fail"), nil, 0o600))
	refresh()
	if s, _ := m.(Model).selected(); s.Name != "work" || s.Agent != "codex" || len(m.(Model).sessions) != 3 {
		t.Errorf("after the failure %+v is selected in\n%s", s, screen(m))
	}

	m, _ = m.Update(key("K"))
	contains(t, screen(m), "Kill session 'work'?")
	check(t, os.WriteFile(filepath.Join(bin, "ended"), nil, 0o600))
	refresh() // now another session is in its row
	if got := selectedName(m); got != "cd-b" {
		t.Errorf("%q is selected after the end of the other one", got)
	}
	contains(t, screen(m), "Kill session 'work'?")
	_, kill := m.Update(key("y"))
	if msg := kill().(KillMsg); msg.Err != nil {
		t.Error(msg.Err)
	}
	killed, _ := os.ReadFile(filepath.Join(bin, "killed"))
	if text := string(killed); !strings.Contains(text, "kill-session -t '$0'") || strings.Count(text, "kill-session") != 1 {
		t.Errorf("killed: %q", text)
	}
}

// A session that ends while the question is open, and a new one with its name.
func TestANewSessionWithTheNameIsNotKilled(t *testing.T) {
	for _, press := range []tea.KeyMsg{key("K"), {Type: tea.KeyCtrlK}} {
		t.Run(press.String(), func(t *testing.T) {
			if _, err := exec.LookPath("tmux"); err != nil {
				if os.Getenv("CI") != "" {
					t.Fatal("tmux is required in CI")
				}
				t.Skip("tmux not installed")
			}
			// Short paths: a socket path has a small limit.
			dir, err := os.MkdirTemp("/tmp", "cd-ks-")
			check(t, err)
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			for name, value := range map[string]string{"HOME": dir, "TMUX_TMPDIR": dir, "SHELL": "/bin/sh", "TMUX": "", "TMUX_PANE": ""} {
				t.Setenv(name, value)
			}
			os.Unsetenv("TMUX")
			os.Unsetenv("TMUX_PANE")
			run := func(args ...string) string {
				t.Helper()
				out, err := exec.Command("tmux", append([]string{"-f", "/dev/null"}, args...)...).CombinedOutput()
				if err != nil {
					t.Fatalf("tmux %v: %v: %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			t.Cleanup(func() { _ = exec.Command("tmux", "kill-server").Run() })
			run("new-session", "-d", "-s", "cd-a", "sleep 600")
			run("new-session", "-d", "-s", "other", "sleep 600")
			client, err := tmux.NewClient()
			check(t, err)
			manager := session.NewManager(client)
			sessions, err := manager.List(context.Background())
			check(t, err)
			sessions = slices.DeleteFunc(sessions, func(s session.Session) bool { return s.Name != "cd-a" })
			for i := range sessions {
				sessions[i].Status = session.StatusIdle
			}
			var m tea.Model = Model{manager: manager, cfg: config.DefaultConfig(), sessions: sessions, width: 80, height: 24}

			m, _ = m.Update(press)
			run("kill-session", "-t", "=cd-a")
			run("new-session", "-d", "-s", "cd-a", "sleep 600")
			m, kill := m.Update(key("y"))
			m, _ = m.Update(kill())
			contains(t, screen(m), "failed to kill session cd-a: that one has ended, any new one still runs")
			if got := run("list-sessions", "-F", "#{session_name}"); got != "cd-a\nother" {
				t.Errorf("sessions: %q", got)
			}
		})
	}
}
