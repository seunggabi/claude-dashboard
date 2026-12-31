package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func settingsFile(home string) string {
	return filepath.Join(home, ".claude", "settings.json")
}

func settingsBackups(t *testing.T, home string) []string {
	t.Helper()
	matches, err := filepath.Glob(settingsFile(home) + ".agent9s-bak-*")
	if err != nil {
		t.Fatal(err)
	}
	return matches
}

// hookCommands returns every hook command registered for event.
func hookCommands(t *testing.T, data []byte, event string) []string {
	t.Helper()
	var s struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatalf("settings are not valid JSON: %v\n%s", err, data)
	}
	var cmds []string
	for _, g := range s.Hooks[event] {
		for _, h := range g.Hooks {
			cmds = append(cmds, h.Command)
		}
	}
	return cmds
}

// hookMatchers returns the matcher of every group registered for event.
func hookMatchers(t *testing.T, data []byte, event string) []string {
	t.Helper()
	var s struct {
		Hooks map[string][]struct {
			Matcher string `json:"matcher"`
		} `json:"hooks"`
	}
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, g := range s.Hooks[event] {
		out = append(out, g.Matcher)
	}
	return out
}

// TestClaudeHooksMatchREADME keeps setup and the README recipe in step.
func TestClaudeHooksMatchREADME(t *testing.T) {
	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range claudeHooks("agent9s") {
		line := `"` + h.event + `": [{ `
		if h.matcher != "" {
			line += `"matcher": "` + h.matcher + `", `
		}
		line += `"hooks": [{ "type": "command", "command": "` + h.command + `" }] }]`
		if !strings.Contains(string(readme), line) {
			t.Errorf("README recipe lacks %s", line)
		}
	}
}

func TestSetupClaudeHooksCreatesFile(t *testing.T) {
	home := withHome(t)

	backup, err := SetupClaudeHooks()
	if err != nil {
		t.Fatal(err)
	}
	if backup != "" {
		t.Fatalf("no backup expected without an existing file, got %s", backup)
	}
	data, err := os.ReadFile(settingsFile(home))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range claudeHooks("agent9s") {
		cmds := hookCommands(t, data, h.event)
		if len(cmds) != 1 || cmds[0] != h.command {
			t.Errorf("%s: got %v, want [%s]", h.event, cmds, h.command)
		}
		if got := hookMatchers(t, data, h.event); len(got) != 1 || got[0] != h.matcher {
			t.Errorf("%s: matchers %q, want [%q]", h.event, got, h.matcher)
		}
	}
}

func TestSetupClaudeHooksPreservesExistingSettings(t *testing.T) {
	home := withHome(t)
	existing := `{
  "model": "opus",
  "permissions": {"allow": ["Bash(ls:*)"]},
  "hooks": {
    "Stop": [{"hooks": [{"type": "command", "command": "say done && echo <ok>"}]}],
    "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "guard.sh"}]}]
  },
  "cleanupPeriodDays": 30
}`
	if err := os.MkdirAll(filepath.Dir(settingsFile(home)), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsFile(home), []byte(existing), 0600); err != nil {
		t.Fatal(err)
	}

	backup, err := SetupClaudeHooks()
	if err != nil {
		t.Fatal(err)
	}
	if backup == "" {
		t.Fatal("expected a backup of the existing settings")
	}
	if got, _ := os.ReadFile(backup); string(got) != existing {
		t.Fatalf("backup does not match the original:\n%s", got)
	}

	data, err := os.ReadFile(settingsFile(home))
	if err != nil {
		t.Fatal(err)
	}
	if info, _ := os.Stat(settingsFile(home)); info.Mode().Perm() != 0600 {
		t.Errorf("file mode changed to %v", info.Mode().Perm())
	}
	if !strings.Contains(string(data), "say done && echo <ok>") {
		t.Errorf("existing command was escaped or lost:\n%s", data)
	}
	var s map[string]any
	if err := json.Unmarshal(data, &s); err != nil {
		t.Fatal(err)
	}
	if s["model"] != "opus" || s["cleanupPeriodDays"] != float64(30) || s["permissions"] == nil {
		t.Errorf("other keys not preserved: %v", s)
	}
	if got := hookCommands(t, data, "PreToolUse"); len(got) != 1 || got[0] != "guard.sh" {
		t.Errorf("unrelated hook changed: %v", got)
	}
	stop := hookCommands(t, data, "Stop")
	if len(stop) != 2 || stop[0] != "say done && echo <ok>" || stop[1] != "agent9s hook idle" {
		t.Errorf("Stop hooks: got %v", stop)
	}
}

func TestSetupClaudeHooksIsIdempotent(t *testing.T) {
	home := withHome(t)
	if _, err := SetupClaudeHooks(); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(settingsFile(home))

	backup, err := SetupClaudeHooks()
	if err != nil {
		t.Fatal(err)
	}
	if backup != "" {
		t.Fatalf("second run must not make a backup, got %s", backup)
	}
	second, _ := os.ReadFile(settingsFile(home))
	if string(first) != string(second) {
		t.Fatalf("second run changed the file:\n%s\n---\n%s", first, second)
	}
	if n := len(settingsBackups(t, home)); n != 0 {
		t.Fatalf("expected no backups, found %d", n)
	}
}

func TestBuildClaudeSettingsSkipsEventsAlreadyHooked(t *testing.T) {
	// A hand-written README-style entry with a matcher counts as present.
	existing := []byte(`{"hooks":{"Notification":[{"matcher":"elicitation_dialog","hooks":[{"type":"command","command":"/opt/bin/claude-dashboard hook waiting"}]}]}}`)
	out, changed, err := buildClaudeSettings(existing, "agent9s")
	if err != nil {
		t.Fatal(err)
	}
	if !changed {
		t.Fatal("other events still needed hooks")
	}
	if got := hookCommands(t, out, "Notification"); len(got) != 1 {
		t.Errorf("Notification was hooked again: %v", got)
	}
	if got := hookCommands(t, out, "Stop"); len(got) != 1 {
		t.Errorf("Stop hook missing: %v", got)
	}
}

func TestSetupClaudeHooksLeavesInvalidJSONUntouched(t *testing.T) {
	home := withHome(t)
	bad := `{"hooks": [`
	if err := os.MkdirAll(filepath.Dir(settingsFile(home)), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsFile(home), []byte(bad), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := SetupClaudeHooks(); err == nil {
		t.Fatal("expected an error for invalid JSON")
	}
	if got, _ := os.ReadFile(settingsFile(home)); string(got) != bad {
		t.Fatalf("invalid file was modified:\n%s", got)
	}
	if n := len(settingsBackups(t, home)); n != 0 {
		t.Fatalf("expected no backups, found %d", n)
	}
}

func TestBuildClaudeSettingsRejectsWrongShapes(t *testing.T) {
	for _, in := range []string{`[]`, `{"hooks": []}`, `{"hooks": {"Stop": {}}}`} {
		if _, _, err := buildClaudeSettings([]byte(in), "agent9s"); err == nil {
			t.Errorf("expected an error for %s", in)
		}
	}
}

func TestPlanWritesNothing(t *testing.T) {
	home := withHome(t)
	plan := Plan()
	for _, h := range claudeHooks("agent9s") {
		if !strings.Contains(plan, h.event) || !strings.Contains(plan, h.matcher) {
			t.Errorf("plan does not list hook %s (matcher %q)", h.event, h.matcher)
		}
		if !strings.Contains(plan, h.command) {
			t.Errorf("plan does not list hook %s: %s", h.event, h.command)
		}
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("Plan wrote files: %v", entries)
	}
}

// Setup after the rename changes the commands that setup wrote before, in place. A
// second set would run both, and notify twice.
func TestBuildClaudeSettingsRenamesOldHooks(t *testing.T) {
	fresh, _, err := buildClaudeSettings(nil, "agent9s")
	if err != nil {
		t.Fatal(err)
	}
	old, _, err := buildClaudeSettings(nil, "claude-dashboard")
	if err != nil {
		t.Fatal(err)
	}
	got, changed, err := buildClaudeSettings(old, "agent9s")
	if err != nil || !changed || string(got) != string(fresh) {
		t.Errorf("changed %v, %v, got\n%s", changed, err, got)
	}
	if again, changed, err := buildClaudeSettings(got, "agent9s"); err != nil || changed || string(again) != string(got) {
		t.Errorf("a second run: changed %v, %v", changed, err)
	}

	// Setup of an older version adds its own set next to the new one.
	var both struct {
		Hooks map[string][]json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(fresh, &both); err != nil {
		t.Fatal(err)
	}
	var before struct {
		Hooks map[string][]json.RawMessage `json:"hooks"`
	}
	if err := json.Unmarshal(old, &before); err != nil {
		t.Fatal(err)
	}
	for event, groups := range before.Hooks {
		both.Hooks[event] = append(both.Hooks[event], groups...)
	}
	data, err := json.Marshal(both)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, err := buildClaudeSettings(data, "agent9s"); err != nil || string(got) != string(fresh) {
		t.Errorf("after both sets: %v, got\n%s", err, got)
	}
}

// Only the bare command is renamed: not the rest of its group, and not a command that
// the user wrote.
func TestBuildClaudeSettingsKeepsWhatIsNotItsOwn(t *testing.T) {
	existing := []byte(`{"hooks":{
		"Stop":[{"hooks":[{"type":"command","command":"say <done> && true","timeout":5},{"type":"command","command":"claude-dashboard hook idle","timeout":9}]}],
		"SessionEnd":[{"hooks":[{"type":"command","command":"/opt/bin/claude-dashboard hook idle; true"}]}]}}`)
	out, _, err := buildClaudeSettings(existing, "agent9s")
	if err != nil {
		t.Fatal(err)
	}
	if got := hookCommands(t, out, "Stop"); len(got) != 2 || got[0] != "say <done> && true" || got[1] != "agent9s hook idle" {
		t.Errorf("Stop: %q", got)
	}
	if !strings.Contains(string(out), `"timeout": 5`) || !strings.Contains(string(out), `"timeout": 9`) {
		t.Errorf("options of the hooks are lost:\n%s", out)
	}
	if got := hookCommands(t, out, "SessionEnd"); len(got) != 1 || got[0] != "/opt/bin/claude-dashboard hook idle; true" {
		t.Errorf("SessionEnd: %q", got)
	}
}
