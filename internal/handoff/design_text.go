package handoff

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

// The sections of a design, in the order of the template. Every one is needed.
const (
	SectionGoal       = "Goal"
	SectionOutOfScope = "Out of scope"
	SectionFiles      = "Files to change"
	SectionConditions = "Done conditions"
	SectionCommands   = "Verification commands"
)

var designSections = []string{SectionGoal, SectionOutOfScope, SectionFiles, SectionConditions, SectionCommands}

const (
	maxConditions = 200
	maxPaths      = 500
)

// DesignTemplate is an empty design. Its hints are comments, which do not count
// as content: until it is filled in, every section is reported as empty.
const DesignTemplate = `# Title

<!-- Fill in all five sections and keep their headings as they are. -->

## Goal

<!-- What is true when this is done, and why it is wanted. -->

## Out of scope

<!-- What must stay as it is. Write "None" if there is nothing to say. -->

## Files to change

<!-- One path for each list item, in backticks, relative to the top of the
     repository. A note may follow after a dash. A directory covers everything
     below it. * and ? match inside one name, ** any number of directories. -->

-

## Done conditions

<!-- One condition for each list item, each of them possible to check. -->

-

## Verification commands

<!-- How to check the conditions. Write "None" if there is no command. -->

` + "```sh\n\n```\n"

// Problem is one thing to correct in a design. It names the place and never
// quotes the text.
type Problem struct {
	Line    int    `json:"line,omitempty"` // in the design, from 1; 0 for none
	Section string `json:"section,omitempty"`
	Reason  string `json:"reason"`
}

func (p Problem) String() string {
	out := p.Reason
	if p.Section != "" {
		out = p.Section + ": " + out
	}
	if p.Line > 0 {
		out = fmt.Sprintf("line %d: %s", p.Line, out)
	}
	return out
}

// DesignError lists everything that is wrong with a design, or with the text that
// what names. It is an ErrInvalid.
type DesignError struct {
	Problems []Problem

	what string // "" for a design
}

func (e *DesignError) Error() string {
	lines := make([]string, len(e.Problems))
	for i, p := range e.Problems {
		lines[i] = p.String()
	}
	return "the " + cmp.Or(e.what, "design") + " is not complete:\n  " + strings.Join(lines, "\n  ")
}

func (e *DesignError) Unwrap() error { return ErrInvalid }

// ReadDesign reads the text of a design and changes nothing in it. It stops
// reading just above the size limit, so an endless input is refused as well.
func ReadDesign(r io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxBody+1))
	if err != nil {
		return "", fmt.Errorf("read the design: %w", err)
	}
	return string(data), checkDesignBody(string(data))
}

func checkDesignBody(body string) error {
	if len(body) > MaxBody {
		return fmt.Errorf("%w: the design is larger than %d bytes", ErrTooLarge, MaxBody)
	}
	if !utf8.ValidString(body) {
		return fmt.Errorf("%w: the design is not UTF-8", ErrInvalid)
	}
	return nil
}

// CheckDesign reports everything that is missing or wrong in the text of a
// design, all at once, as a *DesignError. Whether its paths stay inside the
// repository through symbolic links is tested by SaveDesign.
func CheckDesign(body string) error {
	if err := checkDesignBody(body); err != nil {
		return err
	}
	if _, problems := parseDesign(body); len(problems) > 0 {
		return &DesignError{Problems: problems}
	}
	return nil
}

// designText is what the text of a design says.
type designText struct {
	title, goal, outOfScope, commands string

	conditions []string // white space collapsed
	paths      []string // cleaned
	pathLines  []int    // the line of each path
}

// line is one line of a design outside comments.
type line struct {
	n     int
	text  string
	code  bool // inside a fenced code block
	fence bool // opens or closes one
}

// scanLines splits a design into lines, without comments. A code block or
// comment that is never closed is a problem, since it hides what follows. One in
// a list item ends with the item, at the first line that starts left of the
// item's text, so it does not hide the items after it.
func scanLines(body string) (lines []line, problems []Problem) {
	var fence string // the opening run, "" outside a code block
	var fenceIndent int
	comment := false
	var items openItems
	open, column := 0, 0 // of the block or comment: its line, and the text column of its item
	notClosed := func() {
		what := "code block"
		if comment {
			what = "comment"
		}
		problems = append(problems, Problem{Line: open, Reason: "the " + what + " is not closed"})
	}
	for i, text := range strings.Split(strings.TrimPrefix(body, "\ufeff"), "\n") {
		l := line{n: i + 1, text: strings.TrimSuffix(text, "\r")}
		indent, rest := indentation(l.text)
		if (fence != "" || comment) && rest != "" && indent < column {
			notClosed()
			fence, comment = "", false
		}
		if fence != "" {
			run := strings.TrimRight(rest, " \t")
			if len(run) >= len(fence) && strings.Trim(run, fence[:1]) == "" && indent <= fenceIndent+3 {
				l.fence, fence = true, ""
			} else {
				l.code = true
			}
			lines = append(lines, l)
			continue
		}
		var after openItems
		if !comment {
			if after, fence, fenceIndent = items.next(l.text); fence == "" && strings.Contains(l.text, "<!--") {
				open, column = l.n, after.column()
			}
		}
		if fence == "" {
			before, was := l.text, comment
			var nested bool
			if l.text, comment, nested = withoutComments(l.text, comment); nested {
				problems = append(problems, Problem{Line: open, Reason: "the comment is not closed before the next one"})
			}
			if was && comment && strings.Contains(before, "-->") {
				open = l.n // that one was closed, and another one starts
			}
			if strings.TrimSpace(l.text) == "" && (was || l.text != before) {
				continue
			}
			if after, fence, fenceIndent = items.next(l.text); comment {
				fence = ""
			}
		}
		items = after
		if fence != "" {
			l.fence, open, column = true, l.n, items.column()
			items.afterBlank = true // no paragraph goes on after it
		}
		lines = append(lines, l)
	}
	if fence != "" || comment {
		notClosed()
	}
	return lines, problems
}

// openItems holds the columns where the text of the list items around a line
// starts, from the outside in. A code block in an item is measured from there.
type openItems struct {
	columns    []int
	afterBlank bool
}

// column is where the text of the innermost item starts, 0 outside a list.
func (o openItems) column() int {
	if len(o.columns) == 0 {
		return 0
	}
	return o.columns[len(o.columns)-1]
}

// next returns the items around the text of this line and, if the line opens a
// code block, its run and column. The block may start on the line of an item.
func (o openItems) next(text string) (after openItems, fence string, column int) {
	indent, rest := indentation(text)
	if rest == "" {
		o.afterBlank = true
		return o, "", 0
	}
	n, _ := slices.BinarySearch(o.columns, indent+1)
	around := o.columns[:n]
	if indent > (openItems{columns: around}).column()+3 {
		return openItems{columns: around}, "", 0
	}
	w := marker(rest)
	// A line that only goes on with the paragraph leaves the item open.
	if w == 0 && !o.afterBlank && openingFence(rest) == "" && !isRule(rest) && !isHeading(text) && !strings.HasPrefix(rest, "<!--") {
		return openItems{columns: o.columns}, "", 0
	}
	around = slices.Clone(around)
	for ; w > 0; w = marker(rest) {
		indent, rest = indent+w, rest[min(w, len(rest)):]
		around = append(around, indent)
	}
	return openItems{columns: around}, openingFence(rest), indent
}

// withoutComments removes the comments from a line and keeps the text around
// them. A "<!--" between backticks is text. in tells whether the line starts, and
// the result whether it ends, inside a comment. nested reports a "<!--" inside a
// comment: the first one was most likely never closed.
func withoutComments(s string, in bool) (text string, open, nested bool) {
	var out strings.Builder
	for s != "" {
		if in {
			inside, after, closed := strings.Cut(s, "-->")
			nested = nested || strings.Contains(inside, "<!--")
			if !closed {
				return out.String(), true, nested
			}
			s, in = after, false
			if strings.TrimSpace(out.String()) == "" {
				s = strings.TrimLeft(s, " \t")
			}
			continue
		}
		at := strings.IndexAny(s, "`<")
		if at < 0 {
			break
		}
		out.WriteString(s[:at])
		s = s[at:]
		skip := 1
		if strings.HasPrefix(s, "<!--") {
			in, s = true, s[2:] // "<!-->" is a whole comment
			continue
		}
		if s[0] == '`' {
			skip = len(s) - len(strings.TrimLeft(s, "`"))
			if end := closingRun(s[skip:], skip); end >= 0 {
				skip += end
			}
		}
		out.WriteString(s[:skip])
		s = s[skip:]
	}
	return out.String() + s, in, nested
}

// closingRun returns the end of the first run of exactly n backticks, or -1.
func closingRun(s string, n int) int {
	for i := 0; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		start := i
		for i < len(s) && s[i] == '`' {
			i++
		}
		if i-start == n {
			return i
		}
	}
	return -1
}

// indentation returns the width of the leading white space and the rest.
func indentation(s string) (int, string) {
	width := 0
	for i := range len(s) {
		switch s[i] {
		case ' ':
			width++
		case '\t':
			width += 4 - width%4
		default:
			return width, s[i:]
		}
	}
	return width, ""
}

// openingFence returns the run of ` or ~ that starts a code block, or "".
func openingFence(s string) string {
	if s == "" || s[0] != '`' && s[0] != '~' {
		return ""
	}
	info := strings.TrimLeft(s, s[:1])
	run := s[:len(s)-len(info)]
	if len(run) < 3 || s[0] == '`' && strings.Contains(info, "`") {
		return ""
	}
	return run
}

// marker returns the width of the list marker at the start of s with the space
// after it, or 0.
func marker(s string) int {
	digits := len(s) - len(strings.TrimLeft(s, "0123456789"))
	switch {
	case digits == len(s) || digits > 9:
		return 0
	case digits > 0 && s[digits] != '.' && s[digits] != ')':
		return 0
	case digits == 0 && !strings.ContainsRune("-*+", rune(s[0])):
		return 0
	}
	after := s[digits+1:]
	if after != "" && after[0] != ' ' && after[0] != '\t' {
		return 0
	}
	return digits + 2
}

// heading returns the level and the text of a "# heading" line, or level 0.
func heading(text string) (int, string) {
	indent, rest := indentation(text)
	title := strings.TrimLeft(rest, "#")
	level := len(rest) - len(title)
	if indent > 3 || level > 6 || title != "" && title[0] != ' ' && title[0] != '\t' {
		return 0, ""
	}
	title = strings.TrimSpace(title)
	if cut := strings.TrimRight(title, "#"); cut == "" || strings.HasSuffix(cut, " ") {
		title = strings.TrimSpace(cut)
	}
	return level, title
}

func isHeading(text string) bool {
	level, _ := heading(text)
	return level > 0
}

// parseDesign reads the sections of a design.
func parseDesign(body string) (designText, []Problem) {
	var d designText
	title, sections, at, problems := splitSections(body, designSections)
	d.title = title
	for _, name := range designSections {
		if p, ok := emptySection(name, sections, at); ok {
			problems = append(problems, p)
			continue
		}
		switch name {
		case SectionFiles:
			problems = append(problems, d.readPaths(at[name], sections[name])...)
		case SectionConditions:
			problems = append(problems, d.readConditions(at[name], sections[name])...)
		}
	}
	d.goal = sectionText(sections[SectionGoal])
	d.outOfScope = sectionText(sections[SectionOutOfScope])
	d.commands = sectionText(sections[SectionCommands])
	return d, problems
}

// splitSections splits a text into the sections with these names. A section
// starts at its "##" heading and ends at the next heading of level one or two. at
// holds the line of each heading.
func splitSections(body string, names []string) (title string, sections map[string][]line, at map[string]int, problems []Problem) {
	lines, problems := scanLines(body)
	sections, at = map[string][]line{}, map[string]int{}
	current := ""
	for _, l := range lines {
		level, text := 0, ""
		if !l.code {
			level, text = heading(l.text)
		}
		if level != 1 && level != 2 {
			if current != "" {
				sections[current] = append(sections[current], l)
			}
			continue
		}
		current = ""
		if level == 1 {
			if title == "" {
				title = text
			}
			continue
		}
		name := strings.TrimSpace(strings.TrimSuffix(text, ":"))
		i := slices.IndexFunc(names, func(s string) bool { return strings.EqualFold(s, name) })
		if i < 0 {
			continue // a section of the author's own
		}
		current = names[i]
		if at[current] > 0 {
			problems = append(problems, Problem{l.n, current, "the heading is used twice"})
		} else {
			at[current] = l.n
		}
	}
	return title, sections, at, problems
}

// emptySection reports a section that is missing or says nothing.
func emptySection(name string, sections map[string][]line, at map[string]int) (Problem, bool) {
	switch {
	case at[name] == 0:
		return Problem{Section: name, Reason: `missing, add the heading "## ` + name + `"`}, true
	case blank(sections[name]):
		return Problem{at[name], name, "empty"}, true
	}
	return Problem{}, false
}

var noSpace = strings.NewReplacer(" ", "", "\t", "")

// isRule reports whether rest is a line across the page, such as "---" or
// "* * *".
func isRule(rest string) bool {
	run := noSpace.Replace(rest)
	return len(run) >= 3 && strings.ContainsRune("-*_", rune(run[0])) && strings.Trim(run, run[:1]) == ""
}

// blank reports whether lines hold nothing but white space, empty list items
// and empty code blocks.
func blank(lines []line) bool {
	for _, l := range lines {
		_, rest := indentation(l.text)
		if !l.code && !l.fence {
			for w := marker(rest); w > 0; w = marker(rest) {
				rest = strings.TrimSpace(rest[min(w, len(rest)):])
			}
			rest = withoutBox(rest)
		}
		if !l.fence && strings.TrimSpace(rest) != "" && (l.code || !isRule(rest)) {
			return false
		}
	}
	return true
}

func sectionText(lines []line) string {
	var out []string
	for _, l := range lines {
		out = append(out, strings.TrimRight(l.text, " \t"))
	}
	return strings.Trim(strings.Join(out, "\n"), "\n")
}

// withoutBox removes the "[ ]" of a task list item.
func withoutBox(s string) string {
	for _, box := range []string{"[ ]", "[x]", "[X]"} {
		if rest, ok := strings.CutPrefix(s, box); ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
			return strings.TrimSpace(rest)
		}
	}
	return s
}

// item is one top-level list item.
type item struct {
	line  int
	first string // the text on its first line
	text  string // all of it, white space collapsed

	parts []string
}

// listItems returns the top-level list items that are not empty. Nested items
// and indented lines belong to the item above them; a heading or a rule ends it.
func listItems(lines []line) []item {
	var out []item
	in, afterBlank := false, false
	column := 0 // where the text of the current item starts
	for _, l := range lines {
		indent, rest := indentation(l.text)
		width := 0
		if !l.code {
			width = marker(rest)
		}
		switch {
		case l.code:
			if in {
				out[len(out)-1].parts = append(out[len(out)-1].parts, rest)
			}
			continue
		case rest == "":
			afterBlank = true
			continue
		case (!in || indent < column) && (isRule(rest) || isHeading(l.text)):
			in = false
		case width > 0 && (in && indent < column || !in && indent <= 3):
			first := withoutBox(strings.TrimSpace(rest[min(width, len(rest)):]))
			if isRule(first) {
				first = ""
			}
			out = append(out, item{line: l.n, first: first, parts: []string{first}})
			in, column = true, indent+width
		case in && (indent > 0 || !afterBlank && !l.fence):
			out[len(out)-1].parts = append(out[len(out)-1].parts, rest)
		default:
			in = false
		}
		afterBlank = false
	}
	for i := range out {
		out[i].text = strings.Join(strings.Fields(strings.Join(out[i].parts, " ")), " ")
	}
	return slices.DeleteFunc(out, func(i item) bool { return i.text == "" })
}

func (d *designText) readConditions(at int, lines []line) []Problem {
	var problems []Problem
	seen := map[string]bool{}
	for _, it := range listItems(lines) {
		if seen[it.text] {
			problems = append(problems, Problem{it.line, SectionConditions, "the same condition is there twice"})
			continue
		}
		seen[it.text] = true
		d.conditions = append(d.conditions, it.text)
	}
	if len(d.conditions) == 0 {
		problems = append(problems, Problem{at, SectionConditions, "write each condition as a list item"})
	}
	if len(d.conditions) > maxConditions {
		problems = append(problems, Problem{at, SectionConditions, fmt.Sprintf("more than %d conditions", maxConditions)})
	}
	return problems
}

func (d *designText) readPaths(at int, lines []line) []Problem {
	var problems []Problem
	items := listItems(lines)
	for _, it := range items {
		if len(d.paths) > maxPaths {
			break
		}
		path, err := itemPath(it.first)
		if err == nil {
			path, err = cleanPath(path)
		}
		if err != nil {
			problems = append(problems, Problem{it.line, SectionFiles, err.Error()})
			continue
		}
		if path == "" {
			path = "**" // "." is the whole repository
		}
		if !slices.Contains(d.paths, path) {
			d.paths = append(d.paths, path)
			d.pathLines = append(d.pathLines, it.line)
		}
	}
	if len(items) == 0 {
		problems = append(problems, Problem{at, SectionFiles, "write each path as a list item"})
	}
	if len(d.paths) > maxPaths {
		problems = append(problems, Problem{at, SectionFiles, fmt.Sprintf("more than %d paths; name directories", maxPaths)})
	}
	return problems
}

// itemPath returns the path of a list item: the text in backticks at its start,
// with an optional note behind it, or else the whole item.
func itemPath(first string) (string, error) {
	quoted, ok := strings.CutPrefix(first, "`")
	if !ok {
		if len(strings.Fields(first)) != 1 || strings.Contains(first, "`") {
			return "", errors.New("start the item with the path in backticks")
		}
		return first, nil
	}
	path, note, ok := strings.Cut(quoted, "`")
	if !ok {
		return "", errors.New("the backtick is not closed")
	}
	note = strings.TrimSpace(note)
	for _, start := range []string{"", "-", "–", "—", ":", "("} {
		if note == start || start != "" && strings.HasPrefix(note, start) {
			return path, nil
		}
	}
	return "", errors.New("one path for each item; put a dash before a note")
}
