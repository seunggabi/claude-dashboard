package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"github.com/seunggabi/agent9s/internal/app"
	"github.com/seunggabi/agent9s/internal/handoffcli"
	"github.com/seunggabi/agent9s/internal/session"
)

// startTimeout is how long an agent may take to show up in its new session.
const startTimeout = 15 * time.Second

// pairEnd is one of the two sessions of a pair.
type pairEnd struct {
	role, cli string
	prompt    string // its first instruction
	opts      app.NewOptions
	plan      app.SessionPlan
}

// pairPrompts are the first instructions of the two sessions.
func pairPrompts(task string) (designer, implementer string) {
	designer = "Run `agent9s handoff guide designer` and follow it. Then "
	if task = strings.TrimSpace(task); task == "" {
		designer += "ask me what to design."
	} else {
		designer += "write a design for: " + task
	}
	return designer, "Run `agent9s handoff guide implementer` and follow it. Wait for a task."
}

// parsePairArgs reads what follows "pair". The task comes after "--" only, so that a
// mistyped option is not sent to an agent.
func parsePairArgs(args []string) (task string, dryRun, detach bool, err error) {
	for i, a := range args {
		switch {
		case a == "--":
			return strings.Join(args[i+1:], " "), dryRun, detach, nil
		case a == "--dry-run":
			dryRun = true
		case a == "--detach":
			detach = true
		case strings.HasPrefix(a, "-"):
			return "", false, false, fmt.Errorf("unknown option %q", a)
		default:
			return "", false, false, fmt.Errorf("pair takes no argument %q: put the task after --, as in: agent9s pair -- \"Add a --json option\"", a)
		}
	}
	return "", dryRun, detach, nil
}

// wrapAtSpaces breaks a line before the words that do not fit into width, and indents what
// follows. Nothing else of the text changes. With the width 0 it stays one line.
func wrapAtSpaces(line string, width int, indent string) string {
	if width <= 0 {
		return line
	}
	var b strings.Builder
	used := 0
	for i, word := range strings.Split(line, " ") {
		n := ansi.StringWidth(word)
		switch {
		case i == 0:
		case used+1+n > width:
			b.WriteString("\n" + indent)
			used = len(indent)
		default:
			b.WriteString(" ")
			used++
		}
		b.WriteString(word)
		used += n
	}
	return b.String()
}

// runPair starts a Codex and a Claude session for the current directory, or takes the
// ones that run, links them and opens the one of Codex, unless it is to stay in the terminal. Every step looks at what is
// there already, so that a second run goes on where the first one failed. It types
// nothing into a session: a new one gets its instruction as the prompt it starts with.
func runPair(args []string) error {
	task, dryRun, detach, err := parsePairArgs(args)
	if err != nil {
		return err
	}
	if err := handoffcli.CheckUser(context.Background(), "open a pair"); err != nil {
		return err
	}
	project, on, err := handoffcli.Project()
	if err != nil {
		return err
	}
	dir, err := session.ResolvePath(".")
	if err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	name := defaultSessionName(dir, home)

	designer, implementer := pairPrompts(task)
	ends := []*pairEnd{{role: "designer", cli: "codex", prompt: designer}, {role: "implementer", cli: "claude", prompt: implementer}}
	for _, e := range ends { // both, before anything is changed
		e.opts = app.NewOptions{DefaultName: name, Agent: e.cli, Rest: []string{e.prompt}, DryRun: true}
		if e.plan, err = app.CreateSession(e.opts); err != nil {
			if e.plan.Taken { // the free name of the error is of no use here
				why, _, _ := strings.Cut(err.Error(), "; to start ")
				err = fmt.Errorf("%s, but pair needs that name for %s: end that session, or link two sessions with names of your choice, see \"agent9s handoff link create\"", why, e.cli)
			}
			return err
		}
	}

	fmt.Printf("Project:  %s\n", project)
	if on {
		fmt.Println("Handoff:  on")
	} else {
		fmt.Println("Handoff:  off, to be turned on for this project")
	}
	for _, e := range ends {
		what := "running already"
		if !e.plan.Exists {
			what = "new: " + e.plan.Command
		}
		line := fmt.Sprintf("%-9s %s (%s), %s", strings.ToUpper(e.cli[:1])+e.cli[1:]+":", e.plan.SessionName(), e.role, what)
		width, _, err := term.GetSize(os.Stdout.Fd())
		if err != nil {
			width = 0 // no terminal
		}
		fmt.Println(wrapAtSpaces(line, width, strings.Repeat(" ", 10)))
	}
	if dryRun {
		opens := ends[0].plan.SessionName() + " opens"
		if detach {
			opens = "this terminal stays as it is"
		}
		fmt.Printf("Then the two are linked and %s. Nothing was changed.\n", opens)
		return nil
	}

	if !on {
		if !isInteractive() {
			return errors.New("handoff is off for this project and there is no terminal to ask on: turn it on with \"agent9s handoff enable\"")
		}
		fmt.Print("\nHandoff lets the two sessions pass designs and reviews through files in your home directory.\nTurn it on for this project? [y/N] ")
		answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
			return errors.New("handoff stays off: nothing was changed")
		}
		if err := handoffJSON(nil, "enable"); err != nil {
			return err
		}
	}

	for _, e := range ends {
		if err := e.start(); err != nil {
			return fmt.Errorf("%w\n%s\nWhen that is solved, run the same command again: it goes on with what is there", err, whatRuns(ends))
		}
	}
	toRead, err := linkPair(ends[0].plan.SessionName(), ends[1].plan.SessionName())
	if err != nil {
		return fmt.Errorf("the sessions are not linked: %w\n%s\nWhen that is solved, run the same command again", err, whatRuns(ends))
	}

	for _, e := range ends {
		if e.plan.Exists {
			toRead = true
			fmt.Printf("\n%s was running already, and nothing is typed into it. Unless it knows its role, write this to it:\n\n  %s\n", e.plan.SessionName(), e.prompt)
		}
	}
	open := ends[0].plan.SessionName()
	fmt.Printf("\nClaude is in the other session: agent9s attach %s\n", ends[1].plan.SessionName())
	if detach || !isInteractive() {
		fmt.Printf("Open Codex with: agent9s attach %s\n", open)
		fmt.Println("This shows when the design is there, and all that follows: agent9s handoff next")
		return nil
	}
	if toRead { // the session would cover it
		fmt.Printf("Press Enter to open %s. ", open)
		_, _ = bufio.NewReader(os.Stdin).ReadString('\n')
	}
	return app.ExecAttach(open)
}

// start creates the session, unless it runs, and waits until its agent is there.
func (e *pairEnd) start() error {
	name := e.plan.SessionName()
	if !e.plan.Exists {
		opts := e.opts
		opts.DryRun = false
		if _, err := app.CreateSession(opts); err != nil {
			return err
		}
	}
	for deadline := time.Now().Add(startTimeout); ; time.Sleep(200 * time.Millisecond) {
		var found struct {
			Sessions []struct {
				Name string
				CLIs []string
			}
		}
		err := handoffJSON(&found, "sessions")
		if err != nil && time.Now().After(deadline) {
			return err
		}
		for _, s := range found.Sessions {
			if s.Name == name && slices.Contains(s.CLIs, e.cli) {
				if !e.plan.Exists {
					fmt.Printf("Started %s.\n", name)
				}
				return nil
			}
		}
		if e.plan.Exists && err == nil {
			return fmt.Errorf("session %s is there, but %s does not run in it: start it there, or end the session", name, e.cli)
		}
		if now, err := app.CreateSession(e.opts); err == nil && !now.Exists {
			return fmt.Errorf("session %s ended right after its start: check that %s is installed and starts here", name, e.cli)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not start in session %s: look at it with: agent9s attach %s", e.cli, name, name)
		}
	}
}

// whatRuns tells which sessions of the pair are there now.
func whatRuns(ends []*pairEnd) string {
	var there []string
	for _, e := range ends {
		if now, err := app.CreateSession(e.opts); err == nil && now.Exists {
			there = append(there, now.SessionName()+" ("+e.cli+")")
		}
	}
	if len(there) == 0 {
		return "Neither session is running."
	}
	return "Running: " + strings.Join(there, " and ") + "."
}

// pairLink is a link as "handoff link status" shows it.
type pairLink struct {
	ID, State, Reason     string
	Damaged               bool
	Designer, Implementer struct {
		Name string
		Gone bool
	}
	OpenTasks []struct {
		ID         string
		Unassigned []string
	} `json:"open_tasks"`
}

const stuckURL = "https://github.com/seunggabi/agent9s/blob/main/docs/handoff-start.md#when-a-task-is-stuck"

// linkPair links the two sessions, unless they are, and tells what older links and tasks
// still need. After a restart of tmux the newest link of the sessions with these names is
// confirmed: it may have tasks. notices says that there is something to read.
func linkPair(designer, implementer string) (notices bool, err error) {
	var status struct{ Links []pairLink }
	if err := handoffJSON(&status, "link", "status"); err != nil {
		return false, err
	}
	step := []string{"link", "create", designer, implementer} // finds the link they have
	damaged := false
	for _, l := range status.Links {
		if l.Designer.Name != designer || l.Implementer.Name != implementer {
			continue
		}
		if l.State != "suspended" {
			if l.Designer.Gone || l.Implementer.Gone {
				continue // of an earlier session with the name
			}
			step, damaged = []string{"link", "create", designer, implementer}, false
			break
		}
		step, damaged = []string{"link", "confirm", l.ID}, l.Damaged
	}
	if damaged {
		return false, fmt.Errorf("a record of link %s is damaged, and a pause may have been lost: confirm it yourself with \"agent9s handoff link confirm %s\", or close it with \"agent9s handoff link close %s\"", step[2], step[2], step[2])
	}
	var made struct{ Link pairLink }
	if err := handoffJSON(&made, step...); err != nil {
		return false, err
	}
	switch id := made.Link.ID; made.Link.State {
	case "active":
	case "paused":
		return false, fmt.Errorf("link %s delivers nothing: %s; who paused it ends that with \"agent9s handoff link resume %s\"", id, made.Link.Reason, id)
	default:
		return false, fmt.Errorf("link %s is %s: %s; see \"agent9s handoff link status\"", id, made.Link.State, made.Link.Reason)
	}
	fmt.Printf("Linked %s and %s.\n", designer, implementer)

	if err := handoffJSON(&status, "link", "status"); err != nil {
		return false, err
	}
	stuck := false
	for _, l := range status.Links {
		if l.ID != made.Link.ID {
			if l.Designer.Name != designer && l.Implementer.Name != implementer {
				continue
			}
			notices = true
			fmt.Printf("Another link is open, %s between %s and %s: with two links Codex may have to name a session when it sends a design. Close it with: agent9s handoff link close %s\n",
				l.ID, l.Designer.Name, l.Implementer.Name, l.ID)
		}
		for _, t := range l.OpenTasks {
			if l.ID != made.Link.ID || len(t.Unassigned) > 0 {
				stuck, notices = true, true
				fmt.Printf("Task %s of link %s is open and does not belong to these sessions yet: the new ones do not know it.\n", t.ID, l.ID)
			}
		}
	}
	if stuck {
		fmt.Printf("How to give a task to a new session: %s\n", stuckURL)
	}
	return notices, nil
}

// handoffJSON runs a handoff command, with all its checks, and reads its data into v.
func handoffJSON(v any, args ...string) error {
	var out bytes.Buffer
	code := handoffcli.Run(append([]string{"--json"}, args...), strings.NewReader(""), &out, io.Discard)
	var answer struct {
		Data  json.RawMessage
		Error struct{ Message string }
	}
	if err := json.Unmarshal(out.Bytes(), &answer); err != nil {
		return fmt.Errorf("handoff %s: exit code %d: %w", args[0], code, err)
	}
	if code != 0 {
		return errors.New(answer.Error.Message)
	}
	if v == nil {
		return nil
	}
	return json.Unmarshal(answer.Data, v)
}
