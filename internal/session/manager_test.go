package session

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/agent9s/internal/tmux"
)

// ---------------------------------------------------------------------------
// ResolvePath
// ---------------------------------------------------------------------------

func TestResolvePath_absolutePathPassesThrough(t *testing.T) {
	got, err := ResolvePath("/tmp/foo")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "/tmp/foo" {
		t.Errorf("expected /tmp/foo, got %q", got)
	}
}

func TestResolvePath_tildeExpandsToHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("cannot determine home dir")
	}
	got, err := ResolvePath("~/projects")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := filepath.Join(home, "projects")
	if got != want {
		t.Errorf("expected %q, got %q", want, got)
	}
}

func TestResolvePath_relativePathBecomesAbsolute(t *testing.T) {
	got, err := ResolvePath("some/relative/path")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !filepath.IsAbs(got) {
		t.Errorf("expected absolute path, got %q", got)
	}
	if !strings.HasSuffix(got, "/some/relative/path") {
		t.Errorf("expected path to end with /some/relative/path, got %q", got)
	}
}

func TestResolvePath_dotBecomesAbsolute(t *testing.T) {
	cwd, _ := os.Getwd()
	got, err := ResolvePath(".")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != cwd {
		t.Errorf("expected %q, got %q", cwd, got)
	}
}

// ---------------------------------------------------------------------------
// Create — path validation
// ---------------------------------------------------------------------------

func TestCreate_nonExistentDirectoryReturnsError(t *testing.T) {
	mgr := &Manager{client: nil} // nil client: validation fires before any tmux call
	err := mgr.Create(context.Background(), "test", "/nonexistent/path/xyz123", "", "")
	if err == nil {
		t.Fatal("expected error for non-existent directory, got nil")
	}
	if !strings.Contains(err.Error(), "directory does not exist") {
		t.Errorf("expected 'directory does not exist' in error, got %q", err.Error())
	}
}

func TestCreate_unknownAgentReturnsError(t *testing.T) {
	mgr := &Manager{client: nil}
	err := mgr.Create(context.Background(), "test", "", "rm -rf", "")
	if err == nil || !strings.Contains(err.Error(), "unknown agent") {
		t.Errorf("expected 'unknown agent' error, got %v", err)
	}
}

func TestCreate_filePathReturnsNotADirectoryError(t *testing.T) {
	f, err := os.CreateTemp("", "cd-test-file-*")
	if err != nil {
		t.Fatalf("failed to create temp file: %v", err)
	}
	f.Close()
	defer os.Remove(f.Name())

	mgr := &Manager{client: nil}
	err = mgr.Create(context.Background(), "test", f.Name(), "codex", "")
	if err == nil {
		t.Fatal("expected error for file path, got nil")
	}
	if !strings.Contains(err.Error(), "not a directory") {
		t.Errorf("expected 'not a directory' in error, got %q", err.Error())
	}
}

func TestResolvePath_bareTildeExpandsToHome(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("cannot determine home dir")
	}
	got, err := ResolvePath("~")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != home {
		t.Errorf("expected %q, got %q", home, got)
	}
}

// ---------------------------------------------------------------------------
// validateClaudeArgs
// ---------------------------------------------------------------------------

func TestValidateClaudeArgs_cleanArgsPassValidation(t *testing.T) {
	cases := []string{
		"--verbose",
		"--model claude-3-5-sonnet",
		"-p 'hello world'",
		"--dangerously-skip-permissions",
	}
	for _, c := range cases {
		if err := validateClaudeArgs(c); err != nil {
			t.Errorf("expected no error for %q, got %v", c, err)
		}
	}
}

func TestValidateClaudeArgs_dangerousCharactersAreRejected(t *testing.T) {
	cases := []struct {
		name string
		arg  string
	}{
		{"backtick", "foo`bar"},
		{"semicolon", "foo;bar"},
		{"pipe", "foo|bar"},
		{"ampersand", "foo&bar"},
		{"open paren", "foo(bar"},
		{"close paren", "foo)bar"},
		{"open brace", "foo{bar"},
		{"close brace", "foo}bar"},
		{"dollar", "foo$bar"},
		{"less-than", "foo<bar"},
		{"greater-than", "foo>bar"},
		{"newline", "foo\nbar"},
		{"carriage return", "foo\rbar"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			err := validateClaudeArgs(tc.arg)
			if err == nil {
				t.Errorf("expected error for dangerous char %q in %q, but got nil", tc.name, tc.arg)
			}
		})
	}
}

func TestValidateClaudeArgs_emptyStringPasses(t *testing.T) {
	if err := validateClaudeArgs(""); err != nil {
		t.Errorf("expected no error for empty string, got %v", err)
	}
}

// ---------------------------------------------------------------------------
// ShellQuote
// ---------------------------------------------------------------------------

// Every word must come back from a shell unchanged, and run nothing.
func TestShellQuote_roundTripsThroughShells(t *testing.T) {
	words := []string{
		"plain", "--cli", "", "fix the bug", "it's", `a\b`, `\'; echo hit; '`, `\`, "'",
		"$(echo hit)", "`echo hit`", "$HOME", "a;b|c&d", "*", "~", "=ls", "#x", "two\nlines", `"q"`,
	}
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = ShellQuote(w)
	}
	want := strings.Join(words, "\x01") + "\x01"
	for _, shell := range []string{"sh", "bash", "zsh", "fish"} {
		if _, err := exec.LookPath(shell); err != nil {
			continue
		}
		out, err := exec.Command(shell, "-c", `printf '%s\001' `+strings.Join(quoted, " ")).Output()
		if err != nil || string(out) != want {
			t.Errorf("%s: got %q, %v; want %q", shell, out, err, want)
		}
	}
}

// ---------------------------------------------------------------------------
// FilterSessions
// ---------------------------------------------------------------------------

func makeSessions() []Session {
	return []Session{
		{Name: "cd-alpha", Project: "alpha", Status: StatusActive, Path: "/home/user/alpha"},
		{Name: "cd-beta", Project: "beta-service", Status: StatusIdle, Path: "/home/user/beta"},
		{Name: "cd-gamma", Project: "gamma", Status: StatusWaiting, Path: "/work/gamma"},
	}
}

func TestFilterSessions_emptyQueryReturnsAll(t *testing.T) {
	sessions := makeSessions()
	result := FilterSessions(sessions, "")
	if len(result) != len(sessions) {
		t.Errorf("expected %d sessions, got %d", len(sessions), len(result))
	}
}

func TestFilterSessions_matchesByName(t *testing.T) {
	sessions := makeSessions()
	result := FilterSessions(sessions, "alpha")
	if len(result) != 1 {
		t.Fatalf("expected 1 match for 'alpha', got %d", len(result))
	}
	if result[0].Name != "cd-alpha" {
		t.Errorf("expected %q, got %q", "cd-alpha", result[0].Name)
	}
}

func TestFilterSessions_matchesByAgent(t *testing.T) {
	sessions := []Session{{Name: "a", Agent: "claude"}, {Name: "b", Agent: "codex"}}
	result := FilterSessions(sessions, "codex")
	if len(result) != 1 || result[0].Name != "b" {
		t.Errorf("expected only the codex session, got %+v", result)
	}
}

func TestFilterSessions_matchesByProject(t *testing.T) {
	sessions := makeSessions()
	result := FilterSessions(sessions, "beta-service")
	if len(result) != 1 {
		t.Fatalf("expected 1 match for 'beta-service', got %d", len(result))
	}
	if result[0].Project != "beta-service" {
		t.Errorf("expected project %q, got %q", "beta-service", result[0].Project)
	}
}

func TestFilterSessions_matchesByStatus(t *testing.T) {
	sessions := makeSessions()
	result := FilterSessions(sessions, "waiting")
	if len(result) != 1 {
		t.Fatalf("expected 1 match for status 'waiting', got %d", len(result))
	}
	if result[0].Status != StatusWaiting {
		t.Errorf("expected StatusWaiting, got %q", result[0].Status)
	}
}

func TestFilterSessions_matchesByPath(t *testing.T) {
	sessions := makeSessions()
	result := FilterSessions(sessions, "/work/")
	if len(result) != 1 {
		t.Fatalf("expected 1 match for path '/work/', got %d", len(result))
	}
	if result[0].Name != "cd-gamma" {
		t.Errorf("expected %q, got %q", "cd-gamma", result[0].Name)
	}
}

func TestFilterSessions_isCaseInsensitive(t *testing.T) {
	sessions := makeSessions()
	result := FilterSessions(sessions, "ALPHA")
	if len(result) != 1 {
		t.Fatalf("expected 1 match for 'ALPHA' (case-insensitive), got %d", len(result))
	}
}

func TestFilterSessions_noMatchReturnsEmpty(t *testing.T) {
	sessions := makeSessions()
	result := FilterSessions(sessions, "zzz-no-match")
	if len(result) != 0 {
		t.Errorf("expected 0 matches, got %d", len(result))
	}
}

func TestFilterSessions_emptySessionListReturnsEmpty(t *testing.T) {
	result := FilterSessions([]Session{}, "alpha")
	if len(result) != 0 {
		t.Errorf("expected 0 sessions, got %d", len(result))
	}
}

func TestFilterSessions_partialMatchWorks(t *testing.T) {
	sessions := makeSessions()
	// "cd-" prefix is present on all names
	result := FilterSessions(sessions, "cd-")
	if len(result) != 3 {
		t.Errorf("expected 3 matches for 'cd-' prefix, got %d", len(result))
	}
}

// tmux gets the ID, so a session that the user named can be killed too.
func TestKill_anyName(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\necho \"$*\" > '" + dir + "/call'\necho killed\n"
	if err := os.WriteFile(filepath.Join(dir, "tmux"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	client, err := tmux.NewClient()
	if err != nil {
		t.Fatal(err)
	}
	if err := NewManager(client).Kill(context.Background(), Session{ID: "$7", Name: "my 'work; x", StartedAt: time.Unix(1700000000, 0)}); err != nil {
		t.Error(err)
	}
	if call, _ := os.ReadFile(filepath.Join(dir, "call")); !strings.Contains(string(call), "kill-session -t '$7'") || strings.Contains(string(call), "work") {
		t.Errorf("tmux got %q", call)
	}
}

func TestWithoutDaemon(t *testing.T) {
	const help = "Usage: codex\n\nOptions:\n      --no-daemon\n          Run without\n"
	for _, tt := range []struct {
		help, command string
		words         []string
		want          string
	}{
		{help, "codex", nil, "codex --no-daemon"},
		{help, "codex -p review", []string{"-p", "review"}, "codex --no-daemon -p review"},
		{help, "codex -m o3 'fix it'", []string{"-m", "o3", "fix it"}, "codex --no-daemon -m o3 'fix it'"},
		{help, "codex resume --last", []string{"resume", "--last"}, "codex --no-daemon resume --last"},
		{help, "codex -c a=b resume", []string{"-c", "a=b", "resume"}, "codex --no-daemon -c a=b resume"},
		{help, "codex review", []string{"review"}, "codex --no-daemon review"},
		{help, "codex 'queue it'", []string{"queue it"}, "codex --no-daemon 'queue it'"},
		{help, "codex resume --no-daemon", []string{"resume", "--no-daemon"}, "codex resume --no-daemon"},
		{help, "codex queue x", []string{"queue", "x"}, "codex queue x"},
		{help, "codex --remote=unix://", []string{"--remote=unix://"}, "codex --remote=unix://"},
		{"", "codex", nil, "codex"},
		{strings.Replace(help, "--no-daemon", "--other", 1), "codex", nil, "codex"},
	} {
		if got := withoutDaemon(tt.command, tt.help, tt.words); got != tt.want {
			t.Errorf("%q: %q, want %q", tt.command, got, tt.want)
		}
	}
}
