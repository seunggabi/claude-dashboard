package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// viewer is a terminal of its own size with the dashboard in it. It is a second
// tmux server, so that the dashboard is not in its own list.
type viewer struct {
	*sandbox
	socket string
	width  int
}

func (s *sandbox) view(width, height int) *viewer {
	s.t.Helper()
	// A new socket each time: a server that is about to end may still hold the old one.
	v := &viewer{sandbox: s, socket: filepath.Join(filepath.Dir(s.socket), "view-"+handoff.NewID()), width: width}
	v.do("new-session", "-d", "-x", strconv.Itoa(width), "-y", strconv.Itoa(height), "-s", "view",
		// tmux wakes up a program of its own that is stopped, but not one of a shell.
		"env -u TMUX -u TMUX_PANE "+filepath.Join(s.bin, "claude-dashboard")+"; exit")
	s.t.Cleanup(func() {
		v.signal(syscall.SIGCONT)
		cmd := exec.Command("tmux", "-S", v.socket, "kill-server")
		cmd.Env = s.env
		_ = cmd.Run()
		_ = os.Remove(v.socket)
	})
	// Nothing cleans up after a test that was killed. The agents end by themselves.
	v.do("run-shell", "-b", "-d", "300", "-C", "kill-server")
	return v
}

func (v *viewer) do(args ...string) string {
	v.t.Helper()
	cmd := exec.Command("tmux", append([]string{"-u", "-f", "/dev/null", "-S", v.socket}, args...)...)
	cmd.Env = v.env
	out, err := cmd.CombinedOutput()
	if err != nil {
		v.t.Fatalf("tmux %v: %v: %s", args, err, out)
	}
	return string(out)
}

// pid is the process ID of the dashboard, or 0 when it does not run.
func (v *viewer) pid() int {
	cmd := exec.Command("tmux", "-f", "/dev/null", "-S", v.socket, "display-message", "-p", "-t", "view", "#{pane_pid}")
	cmd.Env = v.env
	shell, err := cmd.Output()
	if err != nil {
		return 0
	}
	out, _ := exec.Command("pgrep", "-P", strings.TrimSpace(string(shell))).Output()
	pid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return pid
}

// signal sends a signal to the dashboard, if it runs.
func (v *viewer) signal(sig syscall.Signal) bool {
	pid := v.pid()
	return pid > 0 && syscall.Kill(pid, sig) == nil
}

// busy does something while the dashboard does not answer, as on a slow computer. It
// answers again a while later. So a test that does not wait for the new screen reads
// the old one each time, and not once in a hundred runs.
func (v *viewer) busy(do func()) {
	v.t.Helper()
	// The terminal wakes it up when the test is killed meanwhile: stopped, it would
	// outlive the terminal.
	v.do("run-shell", "-b", "-d", "10", fmt.Sprintf("kill -CONT %d", v.pid()))
	if !v.signal(syscall.SIGSTOP) {
		v.t.Fatal("the dashboard could not be stopped")
	}
	do()
	time.AfterFunc(time.Second, func() { v.signal(syscall.SIGCONT) })
}

// wait returns the screen once it shows every text.
func (v *viewer) wait(name string, want ...string) string {
	v.t.Helper()
	return v.until(name, fmt.Sprintf("%q", want), func(screen string) bool {
		for _, w := range want {
			if !strings.Contains(screen, w) {
				return false
			}
		}
		return true
	})
}

// until returns the screen once it is as wanted. With UI_SHOTS set to a directory the
// screen is also saved there under the name.
func (v *viewer) until(name, want string, ok func(screen string) bool) string {
	v.t.Helper()
	var got string
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		got = v.do("capture-pane", "-p", "-t", "view")
		if !ok(got) {
			continue
		}
		if dir := os.Getenv("UI_SHOTS"); dir != "" {
			if err := os.WriteFile(filepath.Join(dir, name+"-"+strconv.Itoa(v.width)+".txt"), []byte(got), 0o644); err != nil {
				v.t.Error(err)
			}
		}
		return got
	}
	v.t.Fatalf("%s: want %s, the screen is\n%s", name, want, got)
	return ""
}

// keys presses keys one after the other. Letters that the dashboard reads together
// count as pasted text, except for j and k alone, however long the pause between them
// was. So wait for what a letter does before the next one, or use a key such as Down,
// which stays a key.
func (v *viewer) keys(keys ...string) {
	for _, k := range keys {
		v.do("send-keys", "-t", "view", k)
	}
}

// The dashboard in a real terminal, with a mailbox that the handoff package wrote.
func TestDashboardShowsLinkedSessions(t *testing.T) {
	s := newSandbox(t)
	for _, session := range [][2]string{{"cd-alone", "claude"}, {"cd-설계", "codex"}, {"cd-구현-with-a-very-long-name-for-a-list", "claude"}} {
		cmd := exec.Command("tmux", "-u", "-f", "/dev/null", "-S", s.socket, "new-session", "-d", "-s", session[0], "-c", s.work, filepath.Join(s.bin, session[1]))
		cmd.Env = s.env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ask := func(args ...string) string {
		t.Helper()
		out, err := s.tmux(args...)
		must(err)
		return out
	}
	alone := s.view(80, 24)
	if got := alone.wait("0-without-link", "cd-alone", "cd-설계"); strings.Contains(got, "ROLE") {
		t.Errorf("a role without a link:\n%s", got)
	}

	// Handoff is turned on and the sessions are linked, as the commands do it.
	designer := handoff.Party{ID: handoff.NewID(), Name: "cd-설계", Role: handoff.RoleDesigner}
	implementer := handoff.Party{ID: handoff.NewID(), Name: "cd-구현-with-a-very-long-name-for-a-list", Role: handoff.RoleImplementer}
	for _, p := range []handoff.Party{designer, implementer} {
		ask("set-option", "-t", "="+p.Name+":", "@cd_instance", p.ID)
	}
	server := ask("display-message", "-p", "#{pid}-#{start_time}")
	user := handoff.Party{Role: handoff.RoleUser}
	store, err := handoff.Open(filepath.Join(s.home, ".claude-dashboard", "handoff"), s.work)
	must(err)
	must(store.Enable())
	link, _, err := store.CreateLink(user, handoff.LinkEnds{Server: server, Designer: designer, Implementer: implementer})
	must(err)
	text := "# 결제 화면 🙂\n## Goal\n" + strings.Repeat("긴 한글 문장이 화면 너비에 맞게 여러 줄로 이어집니다. ", 12) +
		"\n\n```go\nfunc main() {\n    fmt.Println(\"안녕\")\n}\n```\n" + strings.Repeat("- 목록의 한 줄\n", 30) +
		"\x1b]52;c;ZXZpbA==\x07\x1b[2J\n## Out of scope\nNone\n## Files to change\n- `a.go`\n## Done conditions\n- A\n## Verification commands\ngo test\n"
	version, err := store.SaveDesign(handoff.DesignInput{From: designer, Dir: s.work, Body: text})
	must(err)
	_, err = store.ApproveDesign(version.ID, user, false)
	must(err)
	task, _, err := store.SendDesign(version.ID, link.ID, server, designer, implementer)
	must(err)
	_, err = store.AcceptTask(context.Background(), handoff.AcceptInput{Task: task.ID, Server: server, By: implementer, Dir: s.work})
	must(err)
	first, _, err := store.AskQuestion(task.ID, server, implementer, "금액은 어떤 통화인가요?")
	must(err)
	_, _, err = store.AskQuestion(task.ID, server, implementer, "오류는 어디에 보여 주나요?")
	must(err)
	_, err = store.AnswerQuestion(first, server, designer, "원화입니다.")
	must(err)

	alone.wait("1-list", "ROLE", "design", "impl", "question", "...")
	alone.do("kill-server")
	for _, width := range []int{80, 120} {
		v := s.view(width, 24)
		v.wait("1-list", "ROLE", "TASK", "design", "impl", "question", "f:tasks")
		// Agents in other terminals of this computer are in the list as well.
		v.keys("/")
		v.wait("2-filter", "/ >")
		v.keys("cd-", "Enter")
		v.until("2-filter", "the filter cd- in use", func(screen string) bool {
			return strings.Contains(screen, "cd-alone") && !strings.Contains(screen, "/ >")
		})
		v.keys("f")
		if got := v.wait("2-filter", "waiting for an answer", "cd-설계"); strings.Contains(got, "cd-alone") {
			t.Errorf("not filtered:\n%s", got)
		}
		v.keys("f")
		v.until("2-filter", "the next filter", func(screen string) bool { return !strings.Contains(screen, "waiting for an answer") })
		v.keys("f")
		v.wait("1-list", "cd-alone")
		// The order of the list is that of tmux; go to the designer.
		v.keys("Up", "Up", "Up")
		for i, line := range strings.Split(v.wait("1-list", "cd-alone"), "\n")[2:5] {
			if strings.Contains(line, "design ") {
				for range i {
					v.keys("Down")
				}
			}
		}
		v.keys("?")
		v.wait("3-help", "Help - Keybindings", "Navigation")
		v.keys("End")
		v.wait("3-help", "Handoff: the selected session is a designer", "Read the design of the task")
		v.keys("Escape")
		v.wait("1-list", "f:tasks")
		v.keys("d")
		v.wait("4-detail", "Session Detail: cd-설계", "결제 화면", "v:design")
		v.keys("p")
		v.wait("5-partner", "Session Detail: cd-구현", "b:return")
		v.keys("b")
		v.wait("4-detail", "Session Detail: cd-설계")
		v.keys("a")
		v.wait("6-questions", "1 open, 1 answered", "오류는 어디에", "원화입니다.")
		v.keys("Escape")
		v.wait("4-detail", "Session Detail: cd-설계")
		v.keys("v")
		// The rule under the title is as wide as the screen the dashboard has drawn.
		line := func(screen string, n int) string { return strings.TrimSpace(strings.Split(screen, "\n")[n]) }
		drawn := func(screen string, width int) bool {
			return strings.Contains(line(screen, 1), "Design: 결제 화면") && line(screen, 2) == strings.Repeat("─", width) && strings.Contains(screen, "View: design")
		}
		start := v.until("7-design", "the design", func(screen string) bool { return drawn(screen, width) && strings.Contains(screen, "긴 한글") })
		const row = 3 // where the text starts
		top := line(start, row+8)
		if top == "" || strings.Count(start, top) != 1 {
			t.Fatalf("no place to go to: %q in\n%s", top, start)
		}
		there := func(screen string) bool { return drawn(screen, width) && line(screen, row) == top }
		v.busy(func() { v.keys("Down", "Down", "Down", "Down", "Down", "Down", "Down", "Down") })
		v.until("8-design-scrolled", "at the top "+top, there)
		v.busy(func() { v.do("resize-window", "-t", "view", "-x", strconv.Itoa(200-width), "-y", "30") })
		v.until("9-design-resized", "a new width", func(screen string) bool { return drawn(screen, 200-width) })
		v.busy(func() { v.do("resize-window", "-t", "view", "-x", strconv.Itoa(width), "-y", "24") })
		v.until("8-design-scrolled", "again at the top "+top, there)
		v.keys("End")
		v.wait("10-design-end", "Verification commands", `\x1b]52;c;`)
		v.do("kill-server")
	}

	// It read all this without a trace.
	st, err := store.State()
	must(err)
	if n := len(st.Records); n != 8 {
		t.Errorf("%d records in the log, want 8", n)
	}
}

// "status", which the tmux status bar runs, tells about a new question once.
func TestStatusNotifiesAboutANewQuestion(t *testing.T) {
	s := newSandbox(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	log := filepath.Join(s.home, "notified")
	for _, name := range []string{"osascript", "notify-send"} {
		must(os.WriteFile(filepath.Join(s.bin, name), []byte("#!/bin/sh\necho \"$*\" >> \"$HOME/notified\"\n"), 0o755))
	}
	must(os.MkdirAll(filepath.Join(s.home, ".claude-dashboard"), 0o700))
	must(os.WriteFile(filepath.Join(s.home, ".claude-dashboard", "config.yaml"), []byte("notify: true\n"), 0o600))

	ends := handoff.LinkEnds{Designer: handoff.Party{ID: handoff.NewID(), Name: "cd-d", Role: handoff.RoleDesigner},
		Implementer: handoff.Party{ID: handoff.NewID(), Name: "cd-i", Role: handoff.RoleImplementer}}
	for _, p := range []handoff.Party{ends.Designer, ends.Implementer} {
		for _, args := range [][]string{{"new-session", "-d", "-s", p.Name, "-c", s.work, filepath.Join(s.bin, "claude")}, {"set-option", "-t", "=" + p.Name + ":", "@cd_instance", p.ID}} {
			_, err := s.tmux(args...)
			must(err)
		}
	}
	var err error
	ends.Server, err = s.tmux("display-message", "-p", "#{pid}-#{start_time}")
	must(err)
	store, err := handoff.Open(filepath.Join(s.home, ".claude-dashboard", "handoff"), s.work)
	must(err)
	must(store.Enable())
	user := handoff.Party{Role: handoff.RoleUser}
	link, _, err := store.CreateLink(user, ends)
	must(err)
	version, err := store.SaveDesign(handoff.DesignInput{From: ends.Designer, Dir: s.work,
		Body: "# T\n## Goal\nx\n## Out of scope\nNone\n## Files to change\n- `a.go`\n## Done conditions\n- A\n## Verification commands\nNone\n"})
	must(err)
	_, err = store.ApproveDesign(version.ID, user, false)
	must(err)
	task, _, err := store.SendDesign(version.ID, link.ID, ends.Server, ends.Designer, ends.Implementer)
	must(err)
	_, err = store.AcceptTask(context.Background(), handoff.AcceptInput{Task: task.ID, Server: ends.Server, By: ends.Implementer, Dir: s.work})
	must(err)

	status := func() {
		// The result of a run serves the next ones for a while.
		old := time.Now().Add(-time.Minute)
		for _, dir := range []string{"Library/Caches", ".cache"} {
			_ = os.Chtimes(filepath.Join(s.home, dir, "claude-dashboard", "status"), old, old)
		}
		s.run("status")
	}
	status()
	_, _, err = store.AskQuestion(task.ID, ends.Server, ends.Implementer, "the secret text")
	must(err)
	status()
	status()
	var got string
	for deadline := time.Now().Add(10 * time.Second); got == "" && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		data, _ := os.ReadFile(log)
		got = string(data)
	}
	if strings.Count(got, "cd-i has a question for cd-d") != 1 || strings.Count(got, "\n") != 1 || strings.Contains(got, "secret") {
		t.Errorf("notified: %q", got)
	}
}
