package main

import (
	"slices"
	"testing"
)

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
		{"path with =", []string{"--path=/tmp/x", "k2", "-c"}, "k2", "/tmp/x", "", "-c"},
		{"path with = and a dash", []string{"--path=-dir"}, "", "-dir", "", ""},
		{"cli with =", []string{"proj", "--cli=codex", "-c"}, "proj", "", "codex", "-c"},
		{"name before cli", []string{"k2", "--cli", "codex"}, "k2", "", "codex", ""},
		{"name after cli", []string{"--cli", "codex", "k2"}, "k2", "", "codex", ""},
		{"name after cli with =", []string{"--cli=codex", "k2"}, "k2", "", "codex", ""},
		{"name after path and cli", []string{"--path", "/tmp/x", "--cli", "codex", "k2", "-c"}, "k2", "/tmp/x", "codex", "-c"},
		{"name between flags", []string{"--cli", "codex", "k2", "--path", "/tmp/x"}, "k2", "/tmp/x", "codex", ""},
		{"only the first word is the name", []string{"--cli", "codex", "k2", "resume"}, "k2", "", "codex", "resume"},
		{"prompt with spaces after cli is forwarded", []string{"--cli", "codex", "fix the bug"}, "", "", "codex", "fix the bug"},
		{"value of a forwarded flag is not a name", []string{"--cli", "claude", "-r", "abc"}, "", "", "claude", "-r abc"},
		{"name flag after cli", []string{"--cli", "codex", "--name", "k2"}, "k2", "", "codex", ""},
		{"name flag first, with =", []string{"--name=k2", "--cli", "codex", "-c"}, "k2", "", "codex", "-c"},
		{"name flag after a forwarded flag", []string{"-r", "abc", "--name", "k2"}, "k2", "", "", "-r abc"},
		{"name flag equal to the name", []string{"k2", "--name", "k2"}, "k2", "", "", ""},
		{"name flag with a prompt", []string{"--name", "k2", "--cli", "codex", "fix the bug"}, "k2", "", "codex", "fix the bug"},
		{"word after args is forwarded", []string{"--args", "--model", "opus"}, "", "", "", "--model opus"},
	}
	for _, args := range [][]string{
		{"proj", "--cli"},
		{"--name"},
		{"--name="},
		{"--path="},
		{"--path", "-dir"},
		{"--name", ""},
		{"--name", "--cli", "codex"},
		{"--cli", "codex", "--name", "--", "k2"},
		{"k2", "--name", "k3"},
		{"--name", "k2", "--cli", "codex", "review"},
	} {
		if got, err := parseNewArgs(args); err == nil {
			t.Errorf("parseNewArgs(%q) = %+v, want an error", args, got)
		}
	}
	for _, tt := range tests {
		got, _ := parseNewArgs(tt.args)
		if got.Name != tt.name || got.Path != tt.path || got.Agent != tt.agent || got.Args != tt.ca {
			t.Errorf("%s: parseNewArgs(%q) = (%q, %q, %q, %q), want (%q, %q, %q, %q)",
				tt.desc, tt.args, got.Name, got.Path, got.Agent, got.Args, tt.name, tt.path, tt.agent, tt.ca)
		}
	}
}

func TestParseNewArgs_dryRun(t *testing.T) {
	got, err := parseNewArgs([]string{"--cli", "codex", "--dry-run", "k2"})
	if err != nil || !got.DryRun || got.Name != "k2" || got.Args != "" {
		t.Errorf("got %+v, %v; want a dry run of k2", got, err)
	}
	if got, _ := parseNewArgs([]string{"k2", "--", "--dry-run"}); got.DryRun {
		t.Error("--dry-run after -- belongs to the agent")
	}
}

func TestParseNewArgs_everythingAfterDashesIsForwarded(t *testing.T) {
	tests := []struct {
		args     []string
		name, ca string
		rest     []string
	}{
		{[]string{"--cli", "codex", "--", "k2"}, "", "", []string{"k2"}},
		{[]string{"--cli", "codex", "k2", "--", "--cli", "claude", "--path", "/x"}, "k2", "", []string{"--cli", "claude", "--path", "/x"}},
		{[]string{"--cli", "codex", "-c", "--", "fix the bug", ""}, "", "-c", []string{"fix the bug", ""}},
		{[]string{"--cli", "codex", "--", "--", "x"}, "", "", []string{"--", "x"}},
		{[]string{"--cli", "codex", "--"}, "", "", nil},
	}
	for _, tt := range tests {
		got, err := parseNewArgs(tt.args)
		if err != nil || got.Agent != "codex" || got.Path != "" || got.Name != tt.name || got.Args != tt.ca || !slices.Equal(got.Rest, tt.rest) {
			t.Errorf("parseNewArgs(%q) = %+v, %v; want name %q, args %q, rest %q", tt.args, got, err, tt.name, tt.ca, tt.rest)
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
