package ui

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/handoffcli"
	"github.com/seunggabi/claude-dashboard/internal/styles"
)

// Doc is a long text to scroll through.
type Doc struct {
	Name  string // for the status bar
	Title string // one safe line
	lines []docLine

	questions []handoff.Question // that it was made from, if any
}

type docLine struct {
	block string // the part it belongs to, which may move when the text changes
	text  string
	style lipgloss.Style
	code  bool // broken at the edge only, with all its spaces
	cmd   bool // a command, broken only between its words and so that a shell can read it
	hang  int  // how many bytes in front, all one cell wide, the next rows leave empty
}

// add appends text from outside to a block, line by line.
func (d *Doc) add(block, text string, style lipgloss.Style, code bool) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(handoffcli.Visible(text), "\t", "    ")
	for _, line := range strings.Split(text, "\n") {
		d.lines = append(d.lines, docLine{block: block, text: line, style: style, code: code})
	}
}

// addCommand adds a command to copy.
func (d *Doc) addCommand(block, text string) {
	d.add(block, text, styles.StatusVal, true)
	d.lines[len(d.lines)-1].cmd = true
}

// commandRows breaks a command between its words, with a backslash at the end of each
// row but the last. A part of a word would be copied as another word, so when there
// is no room for one the rows say that instead, and ok is false.
func commandRows(text string, width int) (rows []string, ok bool) {
	words := strings.Fields(text)
	for _, indent := range []string{"   ", ""} {
		rows, ok = []string{indent}, true
		for i, w := range words {
			end := " \\"
			if i == len(words)-1 {
				end = ""
			}
			row := &rows[len(rows)-1]
			switch joined := *row + " " + w; {
			case i == 0:
				*row += w
			case len(joined+end) <= width:
				*row = joined
			default:
				*row += " \\"
				next := ""
				if indent != "" {
					next = indent + "  "
				}
				rows = append(rows, next+w)
			}
			ok = ok && len(rows[len(rows)-1]+end) <= width
		}
		if ok {
			return rows, true
		}
	}
	return strings.Split(ansi.Wrap("(A wider terminal shows the command to copy here.)", width, ""), "\n"), false
}

// addMarkdown is add for a Markdown text: headings and code blocks stand out.
func (d *Doc) addMarkdown(block, text string) {
	fence := ""
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		trimmed := strings.TrimSpace(line)
		mark := trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, "`"))]
		if mark == "" {
			mark = trimmed[:len(trimmed)-len(strings.TrimLeft(trimmed, "~"))]
		}
		switch {
		case fence == "" && len(mark) >= 3:
			fence = mark
			d.add(block, line, styles.Muted, true)
		case fence != "" && strings.HasPrefix(mark, fence) && mark == trimmed:
			fence = ""
			d.add(block, line, styles.Muted, true)
		case fence != "":
			d.add(block, line, styles.StatusVal, true)
		case strings.HasPrefix(trimmed, "#"):
			d.add(block, line, lipgloss.NewStyle().Bold(true).Foreground(styles.ColorSecondary), false)
		default:
			d.add(block, line, lipgloss.NewStyle(), false)
		}
	}
}

// spot is a place in a text that does not depend on how its lines are broken: a
// line, counted within its block, and how many characters other than spaces come
// before it there. Breaking a line drops only spaces.
type spot struct {
	block        string
	line, offset int
}

// DocView shows a Doc. The text at the top stays there when the size changes, and
// when parts of the text move.
type DocView struct {
	Doc  Doc
	view viewport.Model
	rows []spot
	top  spot
}

// NewDocView shows doc from its start.
func NewDocView(doc Doc, width, height int) DocView {
	v := DocView{Doc: doc, view: viewport.New(0, 0)}
	v.SetSize(width, height)
	v.view.GotoTop()
	v.remember()
	return v
}

// SetSize breaks the lines again for a screen of this size.
func (v *DocView) SetSize(width, height int) {
	v.view.Width, v.view.Height = max(1, width), max(1, height-6) // two titles, rule, position, status, keys
	v.layout()
}

// SetDoc shows a newer state of the same text.
func (v *DocView) SetDoc(doc Doc) {
	v.Doc = doc
	v.layout()
}

func (v *DocView) layout() {
	width := max(4, v.view.Width-2)
	var out []string
	v.rows = v.rows[:0:0]
	at := map[string]int{}
	for _, l := range v.Doc.lines {
		if l.cmd {
			rows, _ := commandRows(l.text, v.view.Width)
			for _, row := range rows {
				out = append(out, l.style.Render(row))
				v.rows = append(v.rows, spot{block: l.block, line: at[l.block]})
			}
			at[l.block]++
			continue
		}
		hang := min(l.hang, width/4)
		broken := ansi.Hardwrap(l.text[hang:], width-hang, true)
		if !l.code {
			broken = ansi.Wrap(l.text[hang:], width-hang, "")
		}
		broken = l.text[:hang] + strings.ReplaceAll(broken, "\n", "\n"+strings.Repeat(" ", hang))
		offset := 0
		for _, part := range strings.Split(broken, "\n") {
			out = append(out, " "+l.style.Render(part))
			v.rows = append(v.rows, spot{l.block, at[l.block], offset})
			for _, r := range part {
				if !unicode.IsSpace(r) {
					offset++
				}
			}
		}
		at[l.block]++
	}
	v.view.SetContent(strings.Join(out, "\n"))

	row, found := 0, false
	for i, s := range v.rows {
		if s.block == v.top.block && s.line <= v.top.line && (s.line < v.top.line || s.offset <= v.top.offset) {
			row, found = i, true
		}
	}
	if !found { // the block is gone
		row = v.view.YOffset
	}
	v.view.SetYOffset(row)
}

func (v *DocView) remember() {
	if v.view.YOffset < len(v.rows) {
		v.top = v.rows[v.view.YOffset]
	}
}

// Update scrolls.
func (v *DocView) Update(msg tea.KeyMsg) {
	before := v.view.YOffset
	switch msg.String() {
	case "home":
		v.view.GotoTop()
	case "end":
		v.view.GotoBottom()
	default:
		v.view, _ = v.view.Update(msg)
	}
	// Only a move by the user changes the place to come back to: on a larger
	// screen the end of the text may hold it further up for a while.
	if v.view.YOffset != before {
		v.remember()
	}
}

// Render draws the text, its title and the position. The rows have no spaces at the
// end, which would be copied with a command and break it after a "\".
func (v DocView) Render(width int) string {
	rows := strings.Split(v.view.View(), "\n")
	for i := range rows {
		rows[i] = strings.TrimRight(rows[i], " ")
	}
	return styles.Title.Render(cut(" "+v.Doc.Title+" ", width-1)) + "\n" +
		strings.Repeat("─", width) + "\n" +
		strings.Join(rows, "\n") + "\n" +
		lipgloss.PlaceHorizontal(width, lipgloss.Right, styles.Muted.Render(fmt.Sprintf(" %3.f%% ", v.view.ScrollPercent()*100)))
}
