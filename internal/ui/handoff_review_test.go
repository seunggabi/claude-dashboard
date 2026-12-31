package ui

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/styles"
)

func TestFileNameShowsTheExactBytes(t *testing.T) {
	if got := fileName("a?b", nil, &handoff.ResultFile{Raw: []byte("a\xff\x1b[2Jb")}); got != `a\xff\x1b[2Jb` {
		t.Errorf("%q", got)
	}
}

func TestFurtherRowsStartBelowTheText(t *testing.T) {
	var d review
	d.alert("", "! one two three four five")
	d.line("", "  six seven eight nine ten")
	v := NewDocView(d.Doc, 20, 20)
	got := strings.Split(ansi.Strip(v.view.View()), "\n")
	for i, want := range []string{" ! one two three", "   four five", "   six seven eight", "   nine ten"} {
		if strings.TrimRight(got[i], " ") != want {
			t.Errorf("row %d is %q, want %q", i, got[i], want)
		}
	}
}

func TestRowsOfADocEndWithTheirText(t *testing.T) {
	var d Doc
	d.add("", "run this \\\n  --head 1", styles.StatusVal, true)
	for _, line := range strings.Split(ansi.Strip(NewDocView(d, 40, 10).Render(40)), "\n")[2:4] {
		if strings.HasSuffix(line, " ") {
			t.Errorf("%q", line)
		}
	}
}

func TestCommandsAreBrokenBetweenWordsOnly(t *testing.T) {
	command := "claude-dashboard handoff task approve 3gqg3lpwfl2hqfiw --head 51179c2d66ee671002e1c62f532ce73f07ed07b3"
	for _, width := range []int{20, 39, 40, 41, 56, 80, 120} {
		var d Doc
		d.addCommand("", command)
		view := NewDocView(d, width, 40)
		text := strings.TrimSpace(ansi.Strip(view.view.View()))
		if width < 40 {
			if !strings.HasPrefix(text, "(A wider") || strings.Contains(text, "51179") {
				t.Errorf("at %d:\n%s", width, text)
			}
			continue
		}
		rows := strings.Split(text, "\n")
		for i := range rows {
			rows[i] = strings.TrimRight(rows[i], " ")
		}
		script := "claude-dashboard() { echo claude-dashboard \"$@\"; }\n" + strings.Join(rows, "\n")
		out, err := exec.Command("bash", "-c", script).CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != command {
			t.Errorf("at %d the shell gets %q, %v from\n%s", width, out, err, text)
		}
	}
}

func TestATimeoutIsSaidInWords(t *testing.T) {
	if got := reason(fmt.Errorf("git: %w", context.DeadlineExceeded)); !strings.Contains(got, "took too long") || !strings.Contains(got, "press r") {
		t.Error(got)
	}
}
