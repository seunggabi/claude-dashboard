package app

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/seunggabi/claude-dashboard/internal/config"
	"github.com/seunggabi/claude-dashboard/internal/session"
)

// withColors makes styles part of the output that a test compares.
func withColors(t *testing.T) {
	t.Helper()
	before := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(0) // termenv.TrueColor
	t.Cleanup(func() { lipgloss.SetColorProfile(before) })
}

func goldenSessions() []session.Session {
	return []session.Session{
		{Name: "cd-design", Project: "app", Agent: "codex", Status: session.StatusActive, Path: "/work/app", Branch: "main", PID: "11", Managed: true},
		{Name: "cd-impl", Project: "app", Agent: "claude", Status: session.StatusWaiting, Path: "/work/app-wt", Branch: "feat/x", PID: "12", CPU: 1.5, Managed: true},
		{Name: "한글-세션", Project: "문서", Agent: "claude", Status: session.StatusIdle, Path: "/work/문서", PID: "13", Managed: true},
		{Name: "terminal/1", Project: "other", Agent: "claude", Status: session.StatusTerminal, Path: "/work/other", PID: "14"},
	}
}

// screens renders every view after the keys that lead to it.
func screens(t *testing.T, width int, prepare func(Model) Model) string {
	t.Helper()
	var b strings.Builder
	for _, keys := range [][]string{
		{}, {"j"}, {"d"}, {"j", "d"}, {"o"}, {"?"}, {"/"}, {"/", "i", "m"}, {"K"}, {"j", "j", "j", "K"},
		// These do nothing without a link.
		{"f"}, {"p"}, {"b"}, {"v"}, {"a"}, {"d", "p"}, {"d", "b"}, {"d", "v"}, {"d", "a"}, {"d", "j"}, {"d", "k"},
	} {
		m := Model{cfg: config.DefaultConfig(), filterText: newFilterInput()}
		var tm tea.Model = m
		tm, _ = tm.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		tm, _ = tm.Update(SessionsMsg{Sessions: goldenSessions()})
		if prepare != nil {
			tm = prepare(tm.(Model))
		}
		for _, k := range keys {
			tm, _ = tm.Update(key(k))
		}
		b.WriteString("=== " + strings.Join(keys, " ") + "\n" + tm.View() + "\n")
	}
	m := Model{cfg: config.DefaultConfig(), width: width, height: 24, err: errors.New("broken")}
	b.WriteString("=== empty list, error\n" + m.View() + "\n")
	return b.String()
}

func golden(t *testing.T, width int) string {
	t.Helper()
	want, err := os.ReadFile(filepath.Join("testdata", "off-"+strconv.Itoa(width)+".golden"))
	if err != nil {
		t.Fatal(err)
	}
	return string(want)
}

// The golden files were written by the version before collaboration was shown. Newer
// are the place of the error, and that no screen is higher than the terminal.
func TestScreensWithoutCollaborationAreUnchanged(t *testing.T) {
	withColors(t)
	for _, width := range []int{80, 120, 160} {
		if got := screens(t, width, nil); got != golden(t, width) {
			t.Errorf("width %d: the screens differ from before", width)
		}
	}
}
