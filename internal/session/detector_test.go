package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/seunggabi/agent9s/internal/monitor"
)

// ---------------------------------------------------------------------------
// extractProject — pure function, no external dependencies
// ---------------------------------------------------------------------------

func TestExtractProject_unknownDirectoryUsesNameWithoutPrefix(t *testing.T) {
	result := extractProject("cd-myproject", "")
	if result != "myproject" {
		t.Errorf("expected %q, got %q", "myproject", result)
	}
}

// ~/api with a session cd-review belongs to api, not to review.
func TestExtractProject_directoryTakesPriorityOverName(t *testing.T) {
	result := extractProject("cd-review", "/home/user/api")
	if result != "api" {
		t.Errorf("expected %q (from the directory), got %q", "api", result)
	}
}

func TestExtractProject_nocdPrefixUsesLastPathComponent(t *testing.T) {
	result := extractProject("some-session", "/home/user/myrepo")
	if result != "myrepo" {
		t.Errorf("expected %q, got %q", "myrepo", result)
	}
}

func TestExtractProject_trailingSlashInPathIsIgnored(t *testing.T) {
	result := extractProject("other", "/home/user/myrepo/")
	if result != "myrepo" {
		t.Errorf("expected %q, got %q", "myrepo", result)
	}
}

func TestExtractProject_emptyPathFallsBackToName(t *testing.T) {
	result := extractProject("fallback-name", "")
	if result != "fallback-name" {
		t.Errorf("expected %q, got %q", "fallback-name", result)
	}
}

func TestExtractProject_rootPathFallsBackToName(t *testing.T) {
	result := extractProject("root-session", "/")
	if result != "root-session" {
		t.Errorf("expected the name, got %q", result)
	}
}

// The name of the home directory is the account name.
func TestExtractProject_homeDirectoryIsTilde(t *testing.T) {
	t.Setenv("HOME", "/home/someone")
	for path, want := range map[string]string{"/home/someone": "~", "/home/someone/": "~", "/home/someone/api": "api", "": "x"} {
		if got := extractProject("cd-x", path); got != want {
			t.Errorf("extractProject(%q): expected %q, got %q", path, want, got)
		}
	}
}

// HOME may be a symbolic link while tmux reports the resolved directory.
func TestExtractProject_homeBehindASymlinkIsTilde(t *testing.T) {
	for range 2 { // another HOME gives another answer
		real, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(t.TempDir(), "home")
		if err := os.Symlink(real, link); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", link)
		for _, path := range []string{link, real, real + "/"} {
			if got := extractProject("cd-x", path); got != "~" {
				t.Errorf("extractProject(%q) = %q", path, got)
			}
		}
		if err := os.Remove(link); err != nil { // HOME is resolved only once
			t.Fatal(err)
		}
		if got := extractProject("cd-x", real); got != "~" {
			t.Errorf("without the link: %q", got)
		}
	}
}

func TestExtractProject_deepNestedPath(t *testing.T) {
	result := extractProject("deep", "/a/b/c/d/e/project-name")
	if result != "project-name" {
		t.Errorf("expected %q, got %q", "project-name", result)
	}
}

func TestExtractProject_cdPrefixOnlyReturnsEmptyString(t *testing.T) {
	// "cd-" prefix with no suffix after trimming
	result := extractProject("cd-", "")
	if result != "" {
		t.Errorf("expected empty string for 'cd-' with nothing after prefix, got %q", result)
	}
}

// ---------------------------------------------------------------------------
// buildProcChildren — pure function accepting a monitor.ProcessTable-like slice
// ---------------------------------------------------------------------------
// buildProcChildren is tested indirectly; we verify the tmux.BuildProcChildren
// contract used by the session package.

func TestExtractProject_tableTestCases(t *testing.T) {
	cases := []struct {
		name     string
		sesName  string
		path     string
		expected string
	}{
		{"cd prefix simple", "cd-app", "/x/y", "y"},
		{"cd prefix deep path", "cd-dashboard", "/home/user/projects/dashboard", "dashboard"},
		{"no prefix with path", "mysession", "/var/www/html", "html"},
		{"no prefix empty path", "fallback", "", "fallback"},
		{"no prefix path with trailing slash", "sess", "/go/src/pkg/", "pkg"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			got := extractProject(tc.sesName, tc.path)
			if got != tc.expected {
				t.Errorf("extractProject(%q, %q): expected %q, got %q", tc.sesName, tc.path, tc.expected, got)
			}
		})
	}
}

func TestHasAncestorIn(t *testing.T) {
	table := monitor.ProcessTable{
		"10": {PID: "10", PPID: "1"},
		"20": {PID: "20", PPID: "10"},
		"30": {PID: "30", PPID: "20"},
		"40": {PID: "40", PPID: "1"},
		// PPID cycle must not loop forever
		"50": {PID: "50", PPID: "51"},
		"51": {PID: "51", PPID: "50"},
	}
	set := map[string]bool{"10": true}

	for pid, want := range map[string]bool{"10": true, "30": true, "40": false, "50": false, "": false} {
		if got := hasAncestorIn(pid, table, set); got != want {
			t.Errorf("hasAncestorIn(%q) = %v, want %v", pid, got, want)
		}
	}
}

func TestTerminalSessions_skipsTmuxPanesAndDetachedProcesses(t *testing.T) {
	table := monitor.ProcessTable{
		"10": {PID: "10", PPID: "1", TTY: "pts/1", Args: "-zsh"},                     // tmux pane shell
		"11": {PID: "11", PPID: "10", TTY: "pts/1", Args: "claude --model opus"},     // claude under the pane
		"20": {PID: "20", PPID: "1", TTY: "pts/3", Args: "/usr/local/bin/claude -c"}, // claude in a terminal
		"21": {PID: "21", PPID: "1", TTY: "pts/2", Args: "claude"},                   // another terminal
		"30": {PID: "30", PPID: "1", TTY: "?", Args: "claude"},                       // no TTY
		"40": {PID: "40", PPID: "1", TTY: "pts/4", Args: "vim claude"},               // not claude
	}

	got := terminalSessions(context.Background(), table, map[string]bool{"10": true}, false)

	if len(got) != 2 {
		t.Fatalf("expected 2 terminal sessions, got %d: %+v", len(got), got)
	}
	if got[0].Name != "terminal/pts/2" || got[0].PID != "21" || got[1].Name != "terminal/pts/3" || got[1].PID != "20" {
		t.Errorf("unexpected sessions or order: %+v", got)
	}
	if got[0].Managed || got[0].Status != StatusTerminal {
		t.Errorf("terminal session should be unmanaged with terminal status: %+v", got[0])
	}
}

func TestAgentOf(t *testing.T) {
	cases := map[string]string{
		"claude --model opus":                "claude",
		"/usr/local/bin/claude -c":           "claude",
		"/opt/homebrew/bin/codex":            "codex",
		"node /usr/lib/codex/bin/codex.js":   "codex",
		"node --no-warnings /x/bin/codex.js": "codex",
		"node /x/mcp-server.cjs codex":       "",
		"vim claude":                         "",
		"-zsh":                               "",
		"codex-helper":                       "",
		"":                                   "",
	}
	for args, want := range cases {
		if got := agentOf(args); got != want {
			t.Errorf("agentOf(%q) = %q, want %q", args, got, want)
		}
	}
}

func TestPaneAgent_nearestAgentWins(t *testing.T) {
	table := monitor.ProcessTable{
		"10": {PID: "10", PPID: "1", Args: "-zsh"},
		"11": {PID: "11", PPID: "10", Args: "codex"},
		"12": {PID: "12", PPID: "11", Args: "claude -p review"}, // codex calling claude
		"20": {PID: "20", PPID: "1", Args: "-zsh"},
	}
	children := buildProcChildren(table)
	if got := paneAgent("10", table, children); got != "codex" {
		t.Errorf("paneAgent = %q, want codex", got)
	}
	if got := paneAgent("20", table, children); got != "" {
		t.Errorf("paneAgent with no agent = %q, want none", got)
	}
}

func TestTerminalSessions_listsCodexWithItsAgent(t *testing.T) {
	table := monitor.ProcessTable{
		"21": {PID: "21", PPID: "1", TTY: "pts/2", Args: "node /usr/lib/codex/bin/codex.js"},
		"22": {PID: "22", PPID: "21", TTY: "pts/2", Args: "/usr/lib/codex/vendor/bin/codex"}, // started by the launcher
		"23": {PID: "23", PPID: "22", TTY: "pts/2", Args: "zsh -c claude -p review"},
		"24": {PID: "24", PPID: "23", TTY: "pts/2", Args: "claude -p review"}, // claude under codex, through a shell
	}
	got := terminalSessions(context.Background(), table, nil, false)
	if len(got) != 1 || got[0].Agent != "codex" {
		t.Errorf("expected one codex terminal session, got %+v", got)
	}
}

func TestStatusFromHook(t *testing.T) {
	now := time.Now()
	at := func(state string, d time.Duration) string {
		return fmt.Sprintf("%s:%d", state, now.Add(d).Unix())
	}
	cases := []struct {
		value    string
		activity time.Time
		want     Status
		ok       bool
	}{
		{at("active", 0), now, StatusActive, true},
		{at("active", -time.Hour), now.Add(-time.Minute), "", false},
		{at("waiting", -time.Hour), now.Add(-time.Hour), StatusWaiting, true},
		{at("waiting", -time.Minute), now, "", false},
		{at("idle", 0), now, "", false},
		{"waiting", now, "", false},
		{"", now, "", false},
	}
	for _, c := range cases {
		got, ok := statusFromHook(c.value, c.activity)
		if got != c.want || ok != c.ok {
			t.Errorf("statusFromHook(%q) = %q, %v; want %q, %v", c.value, got, ok, c.want, c.ok)
		}
	}
}
