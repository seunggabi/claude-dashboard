package main

import "testing"

func TestParseNewArgs(t *testing.T) {
	tests := []struct {
		desc                  string
		args                  []string
		name, path, agent, ca string
	}{
		{"no args", nil, "", "", "", ""},
		{"name only", []string{"proj"}, "proj", "", "", ""},
		{"name and path", []string{"proj", "--path", "/tmp/x"}, "proj", "/tmp/x", "", ""},
		{"flags without name are forwarded", []string{"-r"}, "", "", "", "-r"},
		{"args value and unknown flags are joined in order", []string{"proj", "-c", "--args", "--model opus"}, "proj", "", "", "-c --model opus"},
		{"path without value is ignored", []string{"proj", "--path"}, "proj", "", "", ""},
		{"cli is consumed, not forwarded", []string{"proj", "--cli", "codex", "-c"}, "proj", "", "codex", "-c"},
		{"cli with =", []string{"proj", "--cli=codex", "-c"}, "proj", "", "codex", "-c"},
		{"name before cli", []string{"k2", "--cli", "codex"}, "k2", "", "codex", ""},
		{"name after cli", []string{"--cli", "codex", "k2"}, "k2", "", "codex", ""},
		{"name after cli with =", []string{"--cli=codex", "k2"}, "k2", "", "codex", ""},
		{"name after path and cli", []string{"--path", "/tmp/x", "--cli", "codex", "k2", "-c"}, "k2", "/tmp/x", "codex", "-c"},
		{"name between flags", []string{"--cli", "codex", "k2", "--path", "/tmp/x"}, "k2", "/tmp/x", "codex", ""},
		{"only the first word is the name", []string{"--cli", "codex", "k2", "resume"}, "k2", "", "codex", "resume"},
		{"prompt with spaces after cli is forwarded", []string{"--cli", "codex", "fix the bug"}, "", "", "codex", "fix the bug"},
		{"word after -- is forwarded", []string{"--cli", "codex", "--", "review"}, "", "", "codex", "-- review"},
		{"value of a forwarded flag is not a name", []string{"--cli", "claude", "-r", "abc"}, "", "", "claude", "-r abc"},
		{"word after args is forwarded", []string{"--args", "--model", "opus"}, "", "", "", "--model opus"},
	}
	if _, _, _, _, err := parseNewArgs([]string{"proj", "--cli"}); err == nil {
		t.Error("--cli without a value should be an error")
	}
	for _, tt := range tests {
		name, path, agent, ca, _ := parseNewArgs(tt.args)
		if name != tt.name || path != tt.path || agent != tt.agent || ca != tt.ca {
			t.Errorf("%s: parseNewArgs(%q) = (%q, %q, %q, %q), want (%q, %q, %q, %q)",
				tt.desc, tt.args, name, path, agent, ca, tt.name, tt.path, tt.agent, tt.ca)
		}
	}
}

func TestNotifyCommand(t *testing.T) {
	got := notifyCommand("darwin", `a"b\c`)
	want := `display notification "a\"b\\c is waiting for you" with title "claude-dashboard"`
	if len(got) != 3 || got[0] != "osascript" || got[2] != want {
		t.Errorf("darwin: got %q, want script %q", got, want)
	}
	if got := notifyCommand("linux", "s"); len(got) != 4 || got[1] != "--" || got[3] != "s is waiting for you" {
		t.Errorf("linux: got %q", got)
	}
	if got := notifyCommand("windows", "s"); got != nil {
		t.Errorf("windows: got %q, want nil", got)
	}
}

func TestDefaultSessionName(t *testing.T) {
	tests := []struct{ path, home, want string }{
		{"/home/me/project/foo", "/home/me", "project-foo"},
		{"/home/me/code/my.app", "/home/me", "code-my-app"},
		{"/home/me", "/home/me", "me"},
		{"/home/meow/x", "/home/me", "-home-meow-x"},
		{"/tmp/x y", "/home/me", "-tmp-x-y"},
		{"/tmp/x", "", "-tmp-x"},
	}
	for _, tt := range tests {
		if got := defaultSessionName(tt.path, tt.home); got != tt.want {
			t.Errorf("defaultSessionName(%q, %q) = %q, want %q", tt.path, tt.home, got, tt.want)
		}
	}
}
