package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seunggabi/claude-dashboard/internal/app"
)

// requireTool skips a test that needs a missing program, except in CI, where
// a skip would hide that the test never runs.
func requireTool(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("%s is required in CI: %v", name, err)
		}
		t.Skipf("%s not found", name)
	}
	return path
}

// The aliases alias.sh writes must hand the words to "new" in an order that
// parses as the README examples promise.
func TestAliasesInZsh(t *testing.T) {
	zsh := requireTool(t, "zsh")
	home := t.TempDir()
	bin := filepath.Join(home, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	// Prints its arguments, one per line.
	stub := "#!/bin/sh\nprintf '%s\\n' \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "claude-dashboard"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "ZDOTDIR=" + home, "SHELL=" + zsh, "PATH=" + bin + ":" + os.Getenv("PATH")}

	setup := exec.Command("bash", "../../alias.sh")
	setup.Env = env
	if out, err := setup.CombinedOutput(); err != nil {
		t.Fatalf("alias.sh: %v\n%s", err, out)
	}

	tests := []struct {
		line, words string // words are joined with "|"
		want        app.NewOptions
	}{
		{"cdn k2", "new|k2", app.NewOptions{Name: "k2"}},
		{"cxn", "new|--cli|codex", app.NewOptions{Agent: "codex"}},
		{"cxn k2", "new|--cli|codex|k2", app.NewOptions{Agent: "codex", Name: "k2"}},
		{"cxn k2 --path /tmp/x --model o3", "new|--cli|codex|k2|--path|/tmp/x|--model|o3",
			app.NewOptions{Agent: "codex", Name: "k2", Path: "/tmp/x", Args: "--model o3"}},
		{"cxn --name k2 -- 'fix the bug'", "new|--cli|codex|--name|k2|--|fix the bug",
			app.NewOptions{Agent: "codex", Name: "k2", Rest: []string{"fix the bug"}}},
	}
	for _, tt := range tests {
		// eval: zsh expands aliases while it reads a line, so the line must be
		// read after .zshrc has run.
		cmd := exec.Command(zsh, "-c", `. "$HOME/.zshrc"; eval "$1"`, "zsh", tt.line)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		words := strings.Split(strings.TrimSpace(string(out)), "\n")
		if err != nil || strings.Join(words, "|") != tt.words {
			t.Errorf("%s: got %q, %v; want %q", tt.line, words, err, tt.words)
			continue
		}
		got, err := parseNewArgs(words[1:])
		if err != nil || got.Agent != tt.want.Agent || got.Name != tt.want.Name || got.Path != tt.want.Path ||
			got.Args != tt.want.Args || strings.Join(got.Rest, "|") != strings.Join(tt.want.Rest, "|") {
			t.Errorf("%s: parsed as %+v, %v; want %+v", tt.line, got, err, tt.want)
		}
	}
}
