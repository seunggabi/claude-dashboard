package handoff

import (
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"reflect"
	"strings"
	"testing"
)

// designBody returns a complete design with these paths and conditions.
func designBody(goal string, paths, conditions []string) string {
	return "# 제목\n\n## Goal\n\n" + goal + "\n\n## Out of scope\n\nNone\n\n## Files to change\n\n- `" + strings.Join(paths, "`\n- `") +
		"`\n\n## Done conditions\n\n- " + strings.Join(conditions, "\n- ") + "\n\n## Verification commands\n\n```sh\ngo test ./...\n```\n"
}

func problemsOf(t *testing.T, err error) []Problem {
	t.Helper()
	var de *DesignError
	if !errors.As(err, &de) || !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v, want a DesignError", err)
	}
	return de.Problems
}

func TestTemplateReportsEverySectionUntilFilledIn(t *testing.T) {
	var empty []string
	for _, p := range problemsOf(t, CheckDesign(DesignTemplate)) {
		if p.Reason != "empty" || p.Line == 0 {
			t.Errorf("got %v", p)
		}
		empty = append(empty, p.Section)
	}
	if !reflect.DeepEqual(empty, designSections) {
		t.Errorf("empty: %v, want %v", empty, designSections)
	}

	filled := DesignTemplate
	for old, new := range map[string]string{
		"## Goal\n":                   "## Goal\n\nFaster start.\n",
		"## Out of scope\n":           "## Out of scope\n\nNone\n",
		"directories. -->\n\n-":       "directories. -->\n\n- `internal/x/` - all of it",
		"possible to check. -->\n\n-": "possible to check. -->\n\n- [ ] starts in 1 s",
		"```sh\n\n":                   "```sh\ngo test ./...\n",
	} {
		if !strings.Contains(filled, old) {
			t.Fatalf("the template has no %q", old)
		}
		filled = strings.Replace(filled, old, new, 1)
	}
	if err := CheckDesign(filled); err != nil {
		t.Error(err)
	}
	d, _ := parseDesign(filled)
	want := designText{title: "Title", goal: "Faster start.", outOfScope: "None", commands: "```sh\ngo test ./...\n```",
		conditions: []string{"starts in 1 s"}, paths: []string{"internal/x"}, pathLines: d.pathLines}
	if !reflect.DeepEqual(d, want) {
		t.Errorf("got  %+v\nwant %+v", d, want)
	}
}

func TestAllProblemsAtOnce(t *testing.T) {
	body := "## goal\n\n  \n## Files to change\n- `../SECRET`\n- SECRET and more\n- `a`, `b`\n- `a\n" +
		"## Done conditions\nonly SECRET prose\n## Goal:\n"
	var got []string
	err := CheckDesign(body)
	for _, p := range problemsOf(t, err) {
		got = append(got, p.String())
	}
	want := []string{
		"line 11: Goal: the heading is used twice",
		"line 1: Goal: empty",
		`Out of scope: missing, add the heading "## Out of scope"`,
		"line 5: Files to change: the path leaves the repository",
		"line 6: Files to change: start the item with the path in backticks",
		"line 7: Files to change: one path for each item; put a dash before a note",
		"line 8: Files to change: the backtick is not closed",
		"line 9: Done conditions: write each condition as a list item",
		`Verification commands: missing, add the heading "## Verification commands"`,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if strings.Contains(err.Error(), "SECRET") {
		t.Errorf("the error quotes the design: %v", err)
	}
}

func TestHeadingsInsideCodeDoNotCount(t *testing.T) {
	for name, block := range map[string]string{
		"backticks":      "```\n## Goal\n```",
		"tildes":         "~~~ md\n## Goal\n```\n## Goal\n~~~",
		"longer fence":   "````md\n```\n## Goal\n```\n## Goal\n````",
		"in a list":      "- a:\n  ```\n  ## Goal\n  ```",
		"on a list item": "1. ```\n   ## Goal\n   ```",
		"comment":        "<!-- a\n## Goal\n-->",
		"indented":       "    ## Goal",
		"inline comment": "Remove `<!--` from it.",
		"not a fence":    "``` a ` b",
	} {
		t.Run(name, func(t *testing.T) {
			for _, eol := range []string{"\n", "\r\n"} {
				body := strings.ReplaceAll(designBody(block+"\n\ntext", []string{"a"}, []string{"x", "y"}), "\n", eol)
				if err := CheckDesign(body); err != nil {
					t.Error(err)
				}
				if d, _ := parseDesign(body); !strings.HasSuffix(d.goal, "text") || len(d.conditions) != 2 {
					t.Errorf("got %+v", d)
				}
			}
		})
	}
	body := designBody("```\ncode", []string{"a"}, []string{"x"})
	body = strings.TrimSuffix(body, "```\n")
	if p := problemsOf(t, CheckDesign(body)); p[0].Line != 5 || !strings.Contains(p[0].Reason, "not closed") {
		t.Errorf("open code block: %v", p)
	}
}

func TestListItems(t *testing.T) {
	lines, _ := scanLines(`These must hold:
- [x] one
  goes   on
lazy
  - nested

  still one
* ` + "`code`:" + `
  ~~~
  - in code
  ~~~

10) ten
-

-no item

not part of ten
    - code by indentation
- last`)
	var got []string
	for _, it := range listItems(lines) {
		got = append(got, it.text)
	}
	want := []string{"one goes on lazy - nested still one", "`code`: ~~~ - in code ~~~", "ten", "last"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestComments(t *testing.T) {
	body := `# T <!-- x -->
<!-- a
--> ## Goal
one <!-- hint --> two ` + "`<!--` and ``-->`` " + `
<!-- b --> three <!-- c
d --> four <!--> five

<!-- e
--> six <!-- f
-->
## Out of scope
None
## Files to change
- <!-- which --> ` + "`a.go`" + ` - note
- ` + "`b.go` <!-- here -->" + `
## Done conditions
- <!-- fill in -->
- [ ] <!-- fill in -->
- A <!-- not B -->
<!-- in between -->
  goes on
## Verification commands
` + "```\n<!-- code\n```\n"
	d, problems := parseDesign(body)
	want := designText{
		title: "T", goal: "one  two `<!--` and ``-->``\nthree\nfour  five\n\nsix", outOfScope: "None", commands: "```\n<!-- code\n```",
		conditions: []string{"A goes on"}, paths: []string{"a.go", "b.go"}, pathLines: []int{14, 15},
	}
	if len(problems) > 0 || !reflect.DeepEqual(d, want) {
		t.Errorf("got  %+v %v\nwant %+v", d, problems, want)
	}

	for text, line := range map[string]int{"<!-- open": 5, "x <!-- open": 5, "<!-- a\n--> b <!-- open": 6, "- <!-- open": 5} {
		p := problemsOf(t, CheckDesign(designBody(text, []string{"a"}, []string{"x"})))
		if p[0] != (Problem{Line: line, Reason: "the comment is not closed"}) {
			t.Errorf("%q: %v", text, p)
		}
	}
	empty := designBody("g", []string{"a"}, []string{"<!-- fill in -->"})
	if p := problemsOf(t, CheckDesign(empty)); len(p) != 1 || p[0].Reason != "empty" || p[0].Section != SectionConditions {
		t.Errorf("only a hint: %v", p)
	}
}

func TestCodeInsideListItems(t *testing.T) {
	const code = "<!-- keep\n## Goal\n- x"
	for name, tc := range map[string]struct{ before, indent string }{
		"dash":                 {"- a", "    "},
		"one":                  {"1. a", "    "},
		"one, most":            {"1. a", "      "},
		"ten":                  {"10. a", "    "},
		"after a blank line":   {"10. a\n", "    "},
		"nested":               {"- a\n  - b", "      "},
		"nested in a number":   {"1. a\n   - b", "     "},
		"deep":                 {"- a\n  - b\n    1. c", "         "},
		"back to the outer":    {"1. a\n   - b\n", "   "},
		"tab":                  {"-\ta", "\t"},
		"nested tabs":          {"- a\n\t- b", "\t\t"},
		"after a lazy line":    {"1. a\nlazy", "    "},
		"after a comment line": {"1. a\n<!-- c -->", "    "},
	} {
		t.Run(name, func(t *testing.T) {
			block := tc.indent + "```html\n" + tc.indent + strings.ReplaceAll(code, "\n", "\n"+tc.indent) + "\n" + tc.indent + "```"
			body := designBody("g\n\n"+tc.before+"\n"+block+"\n\nend", []string{"p"}, []string{"c"})
			d, problems := parseDesign(body)
			if len(problems) > 0 || !strings.HasSuffix(d.goal, block+"\n\nend") {
				t.Errorf("%v\n%s", problems, d.goal)
			}
			// As a condition it stays one item with its code.
			d, problems = parseDesign(designBody("g", []string{"p"}, []string{"first\n" + tc.before + "\n" + block, "last"}))
			if len(problems) > 0 || !strings.HasSuffix(d.conditions[len(d.conditions)-2], "```html <!-- keep ## Goal - x ```") {
				t.Errorf("%v %q", problems, d.conditions)
			}
		})
	}
	// Four spaces outside an item are code by indentation, and no fence.
	for _, before := range []string{"text\n", "- a\n\ntext\n", "- a\n### b\n"} {
		if _, problems := parseDesign(designBody(before+"\n    ```", []string{"p"}, []string{"c"})); len(problems) > 0 {
			t.Errorf("%q: %v", before, problems)
		}
	}
}

func TestBlockThatIsNotClosedEndsWithItsItem(t *testing.T) {
	const fence, comment = "the code block is not closed", "the comment is not closed"
	for name, tc := range map[string]struct {
		text  string // in place of the conditions, from line 17
		items int
		want  []Problem
	}{
		"number":          {"1. a\n   ```\n   x\n2. b\n3. c\n   ```sh\n   y\n   ```", 3, []Problem{{18, "", fence}}},
		"on item":         {"- ```\n  x\n- b", 2, []Problem{{17, "", fence}}},
		"nested":          {"- a\n  - b\n    ```\n    x\n  - c\n- d\n  ```\n  ```", 2, []Problem{{19, "", fence}}},
		"tabs":            {"-\ta\n\t```\n\tx\n-\tb\n\t```\n\ty\n\t```", 2, []Problem{{18, "", fence}}},
		"two":             {"- a\n  ```\n- b\n  ~~~\n- c", 3, []Problem{{18, "", fence}, {20, "", fence}}},
		"blank":           {"- a\n  ```\n\n  x\n\n- b", 2, []Problem{{18, "", fence}}},
		"comment":         {"- a <!-- x\n- b\n- c <!-- y -->", 3, []Problem{{17, "", comment}}},
		"comment below":   {"- a\n  <!-- x\n  y\n- b\n- c <!-- y -->", 3, []Problem{{18, "", comment}}},
		"comment outside": {"- a\n<!-- x\n- b\n<!-- y -->\n- c", 2, []Problem{{18, "", comment + " before the next one"}}},
		"both closed":     {"- a\n<!-- x\ny -->\n- b\n  <!-- x\n  y -->\n  ```\n  x\n\n  ```\n- c", 3, nil},
	} {
		// The section after it is found as well, and what is wrong there reported.
		body := strings.Replace(designBody("g", []string{"a"}, []string{"@"}), "- @", tc.text, 1)
		d, problems := parseDesign(body)
		if len(d.conditions) != tc.items || !reflect.DeepEqual(problems, tc.want) || !strings.Contains(d.commands, "go test") {
			t.Errorf("%s: %q %v", name, d.conditions, problems)
		}
	}
}

// An item that was written is found, or a problem is reported.
func TestNoListItemIsLostInSilence(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 20000 {
		var b strings.Builder
		closed, count := true, 0
		var list func(indent string, depth int)
		list = func(indent string, depth int) {
			for i := range 1 + r.IntN(4) {
				count++
				marker := []string{"- ", "* ", fmt.Sprint(i+1, ". "), fmt.Sprint(i+10, ") "), "-\t"}[r.IntN(5)]
				inner := indent + strings.Repeat(" ", len(marker))
				if marker == "-\t" {
					inner = indent + "\t"
				}
				fmt.Fprintf(&b, "%s%sitem %d", indent, marker, count)
				for range r.IntN(3) {
					open, end := "\n"+inner+[]string{"```", "```sh", "~~~", "````"}[r.IntN(4)], ""
					end = strings.TrimSuffix(open, "sh")
					switch r.IntN(5) {
					case 0:
						open, end = "\n"+inner+"z <!-- x", " -->"
					case 1:
						open, end = "\n"+inner+"<!-- x", "\n"+inner+"-->"
					case 2:
						b.WriteString("\n")
					}
					b.WriteString(open + "\n" + inner + "x\n" + inner + "- y")
					if r.IntN(4) > 0 {
						b.WriteString(end)
					} else {
						closed = false
					}
				}
				b.WriteString("\n")
				if depth < 2 && r.IntN(3) == 0 {
					list(inner, depth+1)
				}
			}
		}
		top := 1 + r.IntN(4)
		for range top {
			count++
			fmt.Fprintf(&b, "- top %d\n", count)
			if r.IntN(2) == 0 {
				list("  ", 1)
			}
		}
		body := strings.Replace(designBody("g", []string{"a"}, []string{"@"}), "- @\n", b.String(), 1)
		d, problems := parseDesign(body)
		if len(problems) == 0 && len(d.conditions) != top || closed && len(problems) > 0 || len(d.conditions) < top {
			t.Fatalf("%d of %d items, all closed: %v, %v\n%s", len(d.conditions), top, closed, problems, b.String())
		}
	}
}

func TestHeadingAndRuleEndAnItem(t *testing.T) {
	for _, end := range []string{"### Later", "* * *", "---", "- - -", "_____", "### Later\n\n* * *"} {
		d, problems := parseDesign(designBody("g", []string{"a"}, []string{"A\n" + end + "\nno condition", "B", "* * *", "C\n  ### inside"}))
		if want := []string{"A", "B", "C ### inside"}; len(problems) > 0 || !reflect.DeepEqual(d.conditions, want) {
			t.Errorf("%q: %q %v", end, d.conditions, problems)
		}
	}
	if p := problemsOf(t, CheckDesign(designBody("***", []string{"a"}, []string{"x"}))); len(p) != 1 || p[0].Reason != "empty" {
		t.Errorf("only a rule: %v", p)
	}
}

func TestDuplicateConditionAndLimits(t *testing.T) {
	body := designBody("g", []string{"a"}, []string{"same  text", "other", "same text"})
	if p := problemsOf(t, CheckDesign(body)); len(p) != 1 || !strings.Contains(p[0].Reason, "twice") || p[0].Line != 19 {
		t.Errorf("got %v", p)
	}
	var many []string
	for i := range maxPaths + 1 {
		many = append(many, strings.Repeat("x", i+1))
	}
	if p := problemsOf(t, CheckDesign(designBody("g", many, many[:maxConditions+1]))); len(p) != 2 {
		t.Errorf("got %v", p)
	}
	if err := CheckDesign(designBody("g", many[:maxPaths], many[:maxConditions])); err != nil {
		t.Error(err)
	}
}

type endless struct{ read int }

func (e *endless) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	e.read += len(p)
	return len(p), nil
}

func TestReadDesign(t *testing.T) {
	in := &endless{}
	if _, err := ReadDesign(in); !errors.Is(err, ErrTooLarge) {
		t.Errorf("endless input: %v", err)
	}
	if in.read > 4*MaxBody {
		t.Errorf("read %d bytes of an endless input", in.read)
	}
	for size, want := range map[int]error{MaxBody: nil, MaxBody + 1: ErrTooLarge} {
		if got, err := ReadDesign(strings.NewReader(strings.Repeat("x", size))); !errors.Is(err, want) || err == nil && len(got) != size {
			t.Errorf("%d bytes: %d, %v", size, len(got), err)
		}
	}
	if _, err := ReadDesign(strings.NewReader("a\xff")); !errors.Is(err, ErrInvalid) {
		t.Errorf("not UTF-8: %v", err)
	}
	if _, err := ReadDesign(io.MultiReader(strings.NewReader("a"), failing{})); !errors.Is(err, os.ErrClosed) {
		t.Errorf("a read error is lost: %v", err)
	}
}

type failing struct{}

func (failing) Read([]byte) (int, error) { return 0, os.ErrClosed }
