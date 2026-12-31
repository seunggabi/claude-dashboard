package ui

import (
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
