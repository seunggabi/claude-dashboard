package brand

import (
	"os"
	"path/filepath"
	"testing"
)

// An item stays where it is, and a new one never makes an existing one invisible.
func TestDataPath(t *testing.T) {
	for name, tt := range map[string]struct {
		there []string // a trailing "/" makes a directory
		want  string
	}{
		"a new user":                           {nil, ".agent9s/handoff"},
		"the old directory":                    {[]string{".claude-dashboard/"}, ".claude-dashboard/handoff"},
		"old records":                          {[]string{".claude-dashboard/handoff/"}, ".claude-dashboard/handoff"},
		"old records, new settings":            {[]string{".claude-dashboard/handoff/", ".agent9s/config.yaml"}, ".claude-dashboard/handoff"},
		"old settings, new directory":          {[]string{".claude-dashboard/config.yaml", ".agent9s/"}, ".agent9s/handoff"},
		"new records, a directory made by old": {[]string{".agent9s/handoff/", ".claude-dashboard/"}, ".agent9s/handoff"},
	} {
		home := t.TempDir()
		for _, path := range tt.there {
			full := filepath.Join(home, path)
			if path[len(path)-1] == '/' {
				if err := os.MkdirAll(full, 0o700); err != nil {
					t.Fatal(err)
				}
				continue
			}
			if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(full, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if got, _ := filepath.Rel(home, DataPath(home, "handoff")); got != tt.want {
			t.Errorf("%s: %s, want %s", name, got, tt.want)
		}
	}
}

// A link that leads nowhere is not "nothing there": a second mailbox next to it would
// hide the first one when its disk is back.
func TestDataPathKeepsABrokenLink(t *testing.T) {
	home := t.TempDir()
	if err := os.Symlink(filepath.Join(home, "unmounted"), filepath.Join(home, ".claude-dashboard")); err != nil {
		t.Fatal(err)
	}
	if got, want := DataPath(home, "handoff"), filepath.Join(home, ".claude-dashboard", "handoff"); got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestEnv(t *testing.T) {
	t.Setenv("CLAUDE_DASHBOARD_NO_SETUP", "old")
	if got := Env("NO_SETUP"); got != "old" {
		t.Errorf("got %q", got)
	}
	t.Setenv("AGENT9S_NO_SETUP", "new")
	if got := Env("NO_SETUP"); got != "new" {
		t.Errorf("got %q", got)
	}
}
