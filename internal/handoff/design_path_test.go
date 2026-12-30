package handoff

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestCleanPath(t *testing.T) {
	for in, want := range map[string]string{
		"a/b.go": "a/b.go", "./a//b/": "a/b", ".": "", "a/**/*.go": "a/**/*.go",
		"..a/b..": "..a/b..", "app/[id]/{x}.tsx": "app/[id]/{x}.tsx", "한글/문서.md": "한글/문서.md", ".github/x": ".github/x",
	} {
		if got, err := cleanPath(in); err != nil || got != want {
			t.Errorf("%q: %q, %v", in, got, err)
		}
	}
	for _, in := range []string{
		"", "/etc/passwd", "~/x", "..", "../x", "a/../b", "a/..", "**/../x", `a\b`, `..\x`, "a\x1bb", "a\nb",
		".git", ".git/config", "sub/.GIT/hooks", strings.Repeat("x", 1025),
	} {
		if got, err := cleanPath(in); err == nil {
			t.Errorf("%q is accepted as %q", in, got)
		}
	}
}

func TestOutsidePaths(t *testing.T) {
	files := []string{"a.go", "cmd/a.go", "cmd/x/a.go", "cmd/x/y/b.md", "cmdline", "app/[id].tsx", "app/i.tsx", "CMD/a.go", `we"ird\x` + "\n"}
	for pattern, want := range map[string][]string{
		"cmd":            {"cmd/a.go", "cmd/x/a.go", "cmd/x/y/b.md"},
		"cmd/a.go":       {"cmd/a.go"},
		"*.go":           {"a.go"},
		"**/*.go":        {"a.go", "cmd/a.go", "cmd/x/a.go", "CMD/a.go"},
		"cmd/**":         {"cmd/a.go", "cmd/x/a.go", "cmd/x/y/b.md"},
		"cmd/**/y/?.md":  {"cmd/x/y/b.md"},
		"cmd/*":          {"cmd/a.go", "cmd/x/a.go", "cmd/x/y/b.md"},
		"cmd/*/a.go":     {"cmd/x/a.go"},
		"cmd?":           nil,
		"app/[id].tsx":   {"app/[id].tsx"},
		"**":             files,
		"cmd/x/**/a.go":  {"cmd/x/a.go"},
		"cmd/**/**/b.md": {"cmd/x/y/b.md"},
	} {
		outside := OutsidePaths([]string{pattern}, files)
		var got []string
		for _, f := range files {
			if !slices.Contains(outside, f) {
				got = append(got, f)
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s allows %q, want %q", pattern, got, want)
		}
	}
	if got := OutsidePaths([]string{"**"}, []string{"../x", "/x", "a/../../x", ".", "ok"}); len(got) != 4 {
		t.Errorf("not in the repository: %q", got)
	}
	if got := OutsidePaths(nil, []string{"x"}); len(got) != 1 {
		t.Errorf("no paths allow %q", got)
	}
}
