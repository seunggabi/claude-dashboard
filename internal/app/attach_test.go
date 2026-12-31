package app

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const attachHelperEnv = "CD_TEST_ATTACH"

// TestAttachHelper is not a test: TestExactAttach runs it inside a terminal.
func TestAttachHelper(t *testing.T) {
	name := os.Getenv(attachHelperEnv)
	if name == "" {
		return
	}
	err := ExecAttach(name)
	_ = os.WriteFile(os.Getenv("HOME")+"/result", []byte(fmt.Sprint(err)), 0o600)
}

func TestExactAttach(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("tmux is required in CI")
		}
		t.Skip("tmux not installed")
	}
	// Short paths: a socket path has a small limit.
	dir, err := os.MkdirTemp("/tmp", "cd-at-")
	if err != nil {
		t.Fatal(err)
	}
	// Registered first, so it runs after the server is killed.
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("HOME", dir)
	t.Setenv("TMUX_TMPDIR", dir)
	t.Setenv("SHELL", "/bin/sh")
	for _, name := range []string{"TMUX", "TMUX_PANE"} {
		t.Setenv(name, "")
		os.Unsetenv(name)
	}
	run := func(args ...string) string {
		out, _ := exec.Command("tmux", append([]string{"-f", "/dev/null"}, args...)...).CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	// "-L term" is a second server that only provides a terminal to attach from.
	t.Cleanup(func() { run("-L", "term", "kill-server"); run("kill-server") })
	wait := func(what string, ok func() bool) {
		t.Helper()
		for i := 0; i < 200; i++ {
			if ok() {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	clients := func() string { return run("list-clients", "-F", "#{session_name}") }
	// attachFrom runs ExecAttach(name) in a terminal outside the server under test.
	attachFrom := func(window, name string) {
		t.Helper()
		if out := run("-L", "term", "new-session", "-d", "-s", window, "-e", attachHelperEnv+"="+name,
			"env -u TMUX -u TMUX_PANE '"+os.Args[0]+"' -test.run='^TestAttachHelper$'"); out != "" {
			t.Fatalf("no terminal for %s: %s", window, out)
		}
	}
	// A server ends with its last session, and a command that comes in that moment
	// fails with "server exited unexpectedly". This session keeps the terminals there.
	run("-L", "term", "new-session", "-d", "-s", "keep", "sleep 600")
	result := func() string {
		b, _ := os.ReadFile(dir + "/result")
		return string(b)
	}

	run("new-session", "-d", "-s", "cd-k22", "sleep 600")
	attachFrom("missing", "cd-k2")
	wait("attach to a missing session to fail", func() bool { return result() != "" })
	if result() == "<nil>" || clients() != "" {
		t.Fatalf("attach cd-k2 with only cd-k22: %s, clients %q", result(), clients())
	}
	if got := run("show-options", "-qv", "-t", "=cd-k22:", "status-left"); got != "" {
		t.Errorf("cd-k22 status-left was changed to %q", got)
	}

	run("new-session", "-d", "-s", "cd-k2", "sleep 600")
	run("new-session", "-d", "-s", "a b", "sleep 600")
	attachFrom("first", "cd-k2")
	wait("a client on cd-k2", func() bool { return clients() == "cd-k2" })
	if run("show-options", "-qv", "-t", "=cd-k2:", "status-left") == "" ||
		run("show-options", "-qv", "-t", "=cd-k22:", "status-left") != "" {
		t.Error("status-left set on the wrong session")
	}

	// From inside tmux the attached client is moved, also to a session that is
	// already attached elsewhere or has a name the user made.
	t.Setenv("TMUX", run("display-message", "-p", "-t", "=cd-k2:", "#{socket_path},#{pid},0"))
	for _, name := range []string{"cd-k22", "cd-k2"} {
		if err := attach(name); err != nil || clients() != name {
			t.Errorf("switch to %s: %v, clients %q", name, err, clients())
		}
	}
	run("kill-session", "-t", "=cd-k2:")
	wait("the client to leave", func() bool { return clients() == "" })
	wait("its terminal to close, and no other", func() bool { return run("-L", "term", "list-sessions", "-F", "#{session_name}") == "keep" })
	attachFrom("colon", "cd-k22")
	wait("a client on cd-k22", func() bool { return clients() == "cd-k22" })
	// A missing session is named, whether tmux can be asked for it directly or
	// its name has to be looked up.
	for _, name := range []string{"cd-k2", "no such"} {
		if err := attach(name); err == nil || err.Error() != "no session named "+name || clients() != "cd-k22" {
			t.Errorf("switch to a missing %q: %v, clients %q", name, err, clients())
		}
	}
	// Any other failure is shown as tmux put it.
	inside := os.Getenv("TMUX")
	t.Setenv("TMUX", dir+"/gone,1,0")
	if err := attach("cd-k2"); err == nil || !strings.Contains(err.Error(), "error connecting to") {
		t.Errorf("attach without a server: %v", err)
	}
	t.Setenv("TMUX", inside)
	if err := attach("a b"); err != nil || clients() != "a b" {
		t.Errorf("switch to a b: %v, clients %q", err, clients())
	}
}
