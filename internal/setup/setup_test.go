package setup

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// withHome points $HOME at a temp dir so tests never touch the real one.
func withHome(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("PATH", "") // whatever is installed here
	return dir
}

func backups(t *testing.T, home string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(home, ".tmux.conf.agent9s-bak-*"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

func TestBuildTmuxConfigKeepsUserLines(t *testing.T) {
	existing := "set -g prefix C-a\nbind r source-file ~/.tmux.conf\n"
	got := buildTmuxConfig(existing, "agent9s")

	if !strings.HasPrefix(got, "set -g prefix C-a\nbind r source-file ~/.tmux.conf\n") {
		t.Fatalf("user lines were not preserved:\n%s", got)
	}
	if !strings.HasSuffix(got, tmuxConfigBlock("agent9s")) {
		t.Fatalf("agent9s block was not appended:\n%s", got)
	}
}

func TestBuildTmuxConfigIsIdempotent(t *testing.T) {
	once := buildTmuxConfig("set -g prefix C-a\n", "agent9s")
	twice := buildTmuxConfig(once, "agent9s")
	if once != twice {
		t.Fatalf("applying twice changed the result:\nonce:\n%s\ntwice:\n%s", once, twice)
	}
	if n := strings.Count(twice, "# agent9s: F12"); n != 1 {
		t.Fatalf("expected one F12 block, got %d", n)
	}
}

func TestBuildTmuxConfigReplacesOldBlock(t *testing.T) {
	existing := "set -g prefix C-a\n\n" +
		"# agent9s: F12 key binding for mouse mode toggle\n" +
		"bind-key -n F12 run-shell \"~/.local/bin/agent9s-mouse-toggle\"\n"
	got := buildTmuxConfig(existing, "agent9s")

	if strings.Count(got, "agent9s-mouse-toggle") != 1 {
		t.Fatalf("old block was not replaced:\n%s", got)
	}
	if !strings.Contains(got, "set -g prefix C-a") {
		t.Fatalf("user line lost:\n%s", got)
	}
}

func TestSetupTmuxConfigBacksUpExistingFile(t *testing.T) {
	home := withHome(t)
	conf := filepath.Join(home, ".tmux.conf")
	original := "set -g prefix C-a\nset -g status-right 'mine'\n"
	if err := os.WriteFile(conf, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	backup, err := SetupTmuxConfigWithBackup()
	if err != nil {
		t.Fatal(err)
	}
	if backup == "" {
		t.Fatal("expected a backup path")
	}
	saved, err := os.ReadFile(backup)
	if err != nil {
		t.Fatal(err)
	}
	if string(saved) != original {
		t.Fatalf("backup differs from original:\n%s", saved)
	}
	updated, _ := os.ReadFile(conf)
	if !strings.Contains(string(updated), "agent9s") {
		t.Fatalf("tmux.conf was not updated:\n%s", updated)
	}
}

func TestSetupTmuxConfigNoBackupWhenFileMissing(t *testing.T) {
	home := withHome(t)

	backup, err := SetupTmuxConfigWithBackup()
	if err != nil {
		t.Fatal(err)
	}
	if backup != "" || len(backups(t, home)) != 0 {
		t.Fatalf("no backup expected, got %q", backup)
	}
	if _, err := os.Stat(filepath.Join(home, ".tmux.conf")); err != nil {
		t.Fatalf("tmux.conf should have been created: %v", err)
	}
}

func TestSetupTmuxConfigSkipsWhenUpToDate(t *testing.T) {
	home := withHome(t)
	if _, err := SetupTmuxConfigWithBackup(); err != nil {
		t.Fatal(err)
	}

	backup, err := SetupTmuxConfigWithBackup()
	if err != nil {
		t.Fatal(err)
	}
	if backup != "" || len(backups(t, home)) != 0 {
		t.Fatalf("second run must not create a backup, got %q", backup)
	}
}

func TestDeclinedMarkerRoundTrip(t *testing.T) {
	withHome(t)

	if IsDeclined() {
		t.Fatal("fresh home must not be declined")
	}
	if err := MarkDeclined(); err != nil {
		t.Fatal(err)
	}
	if !IsDeclined() {
		t.Fatal("expected declined after MarkDeclined")
	}
	if err := ClearDeclined(); err != nil {
		t.Fatal(err)
	}
	if IsDeclined() {
		t.Fatal("expected not declined after ClearDeclined")
	}
	if err := ClearDeclined(); err != nil {
		t.Fatalf("clearing twice must not fail: %v", err)
	}
}

// A line written directly under an old agent9s marker comment, with
// no blank line between them, is treated as part of that block and replaced.
// This pins the behaviour: it is why setup always backs up ~/.tmux.conf first.
func TestBuildTmuxConfigDropsLinesGluedToOldMarker(t *testing.T) {
	existing := "# agent9s: Enable mouse mode by default\n" +
		"set -g mouse on\n" +
		"set -g default-terminal \"screen-256color\"\n" +
		"\n" +
		"set -g prefix C-a\n"
	got := buildTmuxConfig(existing, "agent9s")

	if strings.Contains(got, "screen-256color") {
		t.Fatalf("expected the glued line to be replaced (backup covers it); behaviour changed:\n%s", got)
	}
	if !strings.Contains(got, "set -g prefix C-a") {
		t.Fatalf("a line after the blank separator must be kept:\n%s", got)
	}
}

// Users who already ran the old setup have the helper scripts installed.
// CheckSetup must report them as done no matter what their tmux.conf holds,
// otherwise they would see the new first-run prompt on every launch.
func TestCheckSetupReflectsInstalledScripts(t *testing.T) {
	home := withHome(t)

	if CheckSetup() {
		t.Fatal("a fresh home must need setup")
	}
	if err := InstallScripts(); err != nil {
		t.Fatal(err)
	}
	if !CheckSetup() {
		t.Fatal("scripts installed: setup must count as done")
	}

	custom := "set -g prefix C-a\nset -g status-right 'mine'\n"
	if err := os.WriteFile(filepath.Join(home, ".tmux.conf"), []byte(custom), 0644); err != nil {
		t.Fatal(err)
	}
	if !CheckSetup() {
		t.Fatal("a customised tmux.conf must not make an existing user look un-set-up")
	}
}

func TestPlanListsEveryChange(t *testing.T) {
	plan := Plan()
	for _, s := range helperScripts {
		if !strings.Contains(plan, s.name) {
			t.Errorf("plan does not mention script %s", s.name)
		}
	}
	for _, want := range []string{"~/.tmux.conf", "Back up", "status-right", "mouse on", "~/.claude/settings.json"} {
		if !strings.Contains(plan, want) {
			t.Errorf("plan does not mention %q", want)
		}
	}
}

// v0271Block is what v0.27.1 appended to ~/.tmux.conf.
const v0271Block = `
# claude-dashboard: Increase scrollback buffer for full history capture
set -g history-limit 50000

# claude-dashboard: F12 key binding for mouse mode toggle
bind-key -n F12 run-shell "~/.local/bin/claude-dashboard-mouse-toggle"

# claude-dashboard: Ctrl+S key binding for saving pane history
bind-key -n C-s run-shell "~/.local/bin/claude-dashboard-save-history"

# claude-dashboard: Ctrl+B g opens the dashboard in a popup (tmux 3.2+)
bind-key g display-popup -E -w 90% -h 80% claude-dashboard

# claude-dashboard: Status bar with session counts, version check and mouse status
set -g status-right-length 120
set -g status-right "#(claude-dashboard status)#(~/.local/bin/claude-dashboard-status-bar) | [F12] #[fg=#{?mouse,green,red}]Mouse:#{?mouse,ON,OFF}#[default] | %H:%M"
set -g status-interval 30

# claude-dashboard: Enable mouse mode by default
set -g mouse on

# claude-dashboard: Terminal overrides for better mouse support
set -g terminal-overrides 'xterm*:smcup@:rmcup@'
`

// Setup after the rename replaces the old block and keeps what the user wrote, also a
// binding of their own that calls the old command.
func TestBuildTmuxConfigReplacesTheBlockOfTheOldName(t *testing.T) {
	mine := "set -g prefix C-a\nbind j display-popup -E claude-dashboard"
	want := buildTmuxConfig(mine+"\n", "agent9s")
	if got := buildTmuxConfig(mine+"\n"+v0271Block, "agent9s"); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if !strings.HasPrefix(want, mine+"\n") || strings.Count(want, "claude-dashboard") != 1 {
		t.Errorf("the new configuration is\n%s", want)
	}
	// Setup of the old version, which does not know the new block, and then of this one.
	if got := buildTmuxConfig(want+v0271Block, "agent9s"); got != want {
		t.Errorf("after both blocks:\n%s", got)
	}
}

// Where only the old command is installed, tmux must not be told to run the new one.
func TestSetupNamesACommandThatExists(t *testing.T) {
	home := withHome(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	install := func(command string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(bin, command), []byte("#!/bin/sh\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, command := range []string{"claude-dashboard", "agent9s"} { // the second one next to the first
		install(command)
		if _, err := SetupTmuxConfigWithBackup(); err != nil {
			t.Fatal(err)
		}
		if _, err := SetupClaudeHooks(); err != nil {
			t.Fatal(err)
		}
		conf, _ := os.ReadFile(filepath.Join(home, ".tmux.conf"))
		if !strings.Contains(string(conf), "80% "+command+"\n") || strings.Count(string(conf), "#("+command+" status)") != 1 || strings.Count(string(conf), " status)") != 1 {
			t.Errorf("with %s:\n%s", command, conf)
		}
		data, _ := os.ReadFile(settingsFile(home))
		if got := hookCommands(t, data, "Stop"); len(got) != 1 || got[0] != command+" hook idle" {
			t.Errorf("with %s: Stop hooks %v", command, got)
		}
		if plan := Plan(); !strings.Contains(plan, command+" hook idle") || !strings.Contains(plan, "#("+command+" status)") {
			t.Errorf("with %s: the plan differs from what setup does:\n%s", command, plan)
		}
	}
}

// A user who upgrades has the scripts of the old name and must not be asked again.
func TestCheckSetupKnowsTheOldScripts(t *testing.T) {
	home := withHome(t)
	bin := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(bin, 0755); err != nil {
		t.Fatal(err)
	}
	for i, script := range []string{"mouse-toggle", "status-bar", "save-history"} {
		if CheckSetup() {
			t.Errorf("done with %d scripts", i)
		}
		if err := os.WriteFile(filepath.Join(bin, "claude-dashboard-"+script), nil, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if !CheckSetup() {
		t.Error("the setup of the old version does not count")
	}
}

// statusBar runs the installed script with a cache in home. curl and agent9s are stubs;
// version is what "agent9s --version" prints, and the commands in broken fail.
func statusBar(t *testing.T, home, version string, broken ...string) string {
	t.Helper()
	bin := t.TempDir()
	for name, body := range map[string]string{
		"agent9s": "echo '" + version + "'",
		"curl":    `echo '"tag_name": "v2.0.0"'`,
		"script":  string(statusBarScript),
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/usr/bin/env bash\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range broken {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/usr/bin/env bash\nexit 1\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(filepath.Join(bin, "script"))
	cmd.Env = []string{"HOME=" + home, "PATH=" + bin + ":/usr/bin:/bin"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	return strings.TrimSpace(string(out))
}

func writeCache(t *testing.T, home, name, value string) string {
	t.Helper()
	file := filepath.Join(home, ".cache", "claude-dashboard", name)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(value), 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

func read(t *testing.T, file string) string {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(data))
}

// Without an installed version there is nothing to say.
func TestStatusBarShowsNothingWithoutAVersion(t *testing.T) {
	home := t.TempDir()
	writeCache(t, home, "current-version", "")
	writeCache(t, home, "version", "v2.0.0")
	writeCache(t, home, "last-check", "9999999999")
	if got := statusBar(t, home, ""); got != "" {
		t.Errorf("shows %q", got)
	}
}

func TestStatusBarKeepsTheVersionThatItCannotRead(t *testing.T) {
	home := t.TempDir()
	file := writeCache(t, home, "current-version", "v1.0.0")
	if got := statusBar(t, home, "agent9s dev"); got != "📦 v1.0.0 → v2.0.0" {
		t.Errorf("shows %q", got)
	}
	if got := read(t, file); got != "v1.0.0" {
		t.Errorf("the cache has %q", got)
	}
}

// Another run reads the cache while this one writes it, so a file is replaced and never
// emptied: a link to the old one keeps what it had.
func TestStatusBarReplacesTheCacheFiles(t *testing.T) {
	home := t.TempDir()
	old := map[string]string{"current-version": "v1.0.0", "version": "v1.0.0", "last-check": "0"}
	for name, value := range old {
		file := writeCache(t, home, name, value)
		if err := os.Link(file, file+".old"); err != nil {
			t.Fatal(err)
		}
	}
	statusBar(t, home, "agent9s 1.5.0")
	for name, value := range old {
		if got := read(t, filepath.Join(home, ".cache", "claude-dashboard", name+".old")); got != value {
			t.Errorf("%s was written in place: %q", name, got)
		}
	}
}

// The program writes the installed version at every start, also of "agent9s status",
// which tmux runs beside the script.
func TestUpdateVersionCacheReplacesTheFile(t *testing.T) {
	home := withHome(t)
	file := writeCache(t, home, "current-version", "v1.0.0")
	if err := os.Link(file, file+".old"); err != nil {
		t.Fatal(err)
	}
	if err := UpdateVersionCache("1.5.0"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, file+".old"); got != "v1.0.0" {
		t.Errorf("written in place: %q", got)
	}
	if got := read(t, file); got != "v1.5.0" {
		t.Errorf("the cache has %q", got)
	}
}

// A write that fails leaves no temporary file behind.
func TestUpdateVersionCacheRemovesTheTemporaryFile(t *testing.T) {
	home := withHome(t)
	dir := filepath.Join(home, ".cache", "claude-dashboard")
	// A directory in place of the file makes the rename fail.
	if err := os.MkdirAll(filepath.Join(dir, "current-version", "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := UpdateVersionCache("1.5.0"); err == nil {
		t.Fatal("no error")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "current-version.*")); len(left) > 0 {
		t.Errorf("left %v", left)
	}
}

func TestStatusBarRemovesTheTemporaryFiles(t *testing.T) {
	home := t.TempDir()
	writeCache(t, home, "current-version", "v1.0.0")
	statusBar(t, home, "agent9s 1.5.0", "mv")
	if left, _ := filepath.Glob(filepath.Join(home, ".cache", "claude-dashboard", "*.*")); len(left) > 0 {
		t.Errorf("left %v", left)
	}
}

// The mouse state has its own colors: green text is lost on the green status bar that
// tmux has by default.
func TestMouseStateHasItsOwnBackground(t *testing.T) {
	block := tmuxConfigBlock("agent9s")
	want := "#[fg=colour231,bg=#{?mouse,colour22,colour124}]Mouse:#{?mouse,ON,OFF}#[default]"
	if !strings.Contains(block, want) {
		t.Errorf("no %q in\n%s", want, block)
	}
}
