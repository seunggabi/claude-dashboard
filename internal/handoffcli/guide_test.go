package handoffcli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var guideCommand = regexp.MustCompile("agent9s ([^`\n]*)")

// wrongCommands returns the commands in a guide that this program does not have, and
// the options that its commands do not take. n is how many handoff commands it names.
func wrongCommands(text string) (wrong []string, n int) {
	for _, m := range guideCommand.FindAllStringSubmatch(text, -1) {
		line := m[0]
		words := strings.Fields(m[1])
		if len(words) > 0 && words[0] == "pair" {
			// It takes two options, and any text after "--".
			for _, w := range words[1:] {
				if w == "--" {
					break
				}
				if w != "--dry-run" && w != "--detach" {
					wrong = append(wrong, line)
				}
			}
			continue
		}
		if len(words) == 0 || words[0] != "handoff" {
			if len(words) == 0 || words[0] != "new" && words[0] != "attach" {
				wrong = append(wrong, line)
			}
			continue
		}
		n++
		cmd, args, ok := lookup(commands, words[1:])
		if !ok {
			wrong = append(wrong, line)
			continue
		}
		for _, a := range args {
			if strings.HasPrefix(a, "<<") || a == "<" || a == ">" {
				break // the shell reads the rest
			}
			if strings.HasPrefix(a, "-") && !strings.Contains(cmd.args, a) {
				wrong = append(wrong, line)
			} else if cmd.args == "" {
				wrong = append(wrong, line)
			}
		}
	}
	return wrong, n
}

func TestGuidesNameRealCommands(t *testing.T) {
	files, err := filepath.Glob("guides/*.md")
	if err != nil {
		t.Fatal(err)
	}
	docs, err := filepath.Glob("../../docs/handoff-*.md")
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, docs...)
	if len(files) == 0 {
		t.Fatal("no guides")
	}
	for _, file := range files {
		text, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		wrong, n := wrongCommands(string(text))
		if len(wrong) > 0 || n < 3 {
			t.Errorf("%s names %d handoff commands; these do not exist: %q", file, n, wrong)
		}
	}
	for _, bad := range []string{"handoff task nope x", "handoff nope", "handoff design show --nope", "handoff enable x", "nope", "pair x", "pair --nope"} {
		if wrong, _ := wrongCommands(fmt.Sprintf("`agent9s %s`", bad)); len(wrong) != 1 {
			t.Errorf("%q is not noticed", bad)
		}
	}
}

func TestGuide(t *testing.T) {
	newProject(t)
	for role, want := range map[string]string{"designer": "design save", "implementer": "task accept"} {
		text := plain(t, "guide", role)
		if data := must[map[string]string](t, "guide", role); data["guide"] != text || data["role"] != role || !strings.Contains(text, "agent9s handoff "+want) {
			t.Errorf("%s: got %s", role, text)
		}
	}
	for _, args := range [][]string{{"guide"}, {"guide", ""}, {"guide", "user"}, {"guide", "../guide"}, {"guide", "designer", "x"}} {
		refuse(t, 2, "designer or implementer", args...)
	}
	must[map[string]any](t, "disable")
	refuse(t, 4, "not enabled", "guide", "designer")
}

func TestRemovedDirectory(t *testing.T) {
	_, repo := newProject(t)
	gone := filepath.Join(filepath.Dir(repo), "gone\x1b[1m")
	if err := os.Mkdir(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(gone) // sets $PWD too, as a shell does
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"enable"}, {"task", "list"}, {"guide", "designer"}} {
		refuse(t, 5, `gone\x1b[1m): go to a checkout that exists`, args...)
	}
	t.Setenv("PWD", "")
	refuse(t, 5, "the current directory was removed (", "task", "list")
}
