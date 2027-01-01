package handoffcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/seunggabi/agent9s/internal/handoff"
)

// designActor returns who writes or approves a design: the user, or a session
// that is the designer of an open link. A session has its instance ID and its
// role from the link, so nothing is written to tmux here.
func designActor(in invocation) (handoff.Party, error) {
	who, err := currentActor(in.ctx)
	if err != nil {
		return handoff.Party{}, err
	}
	if who.user {
		return handoff.Party{Role: handoff.RoleUser}, nil
	}
	st, err := in.store.State()
	if err != nil {
		return handoff.Party{}, err
	}
	for _, l := range st.Links() {
		if self, _, ok := l.Sides(who.caller.Instance); ok && !l.Closed && self.Role == handoff.RoleDesigner {
			return self, nil
		}
	}
	return handoff.Party{}, Refused("session %s is not the designer of an open link: link it first, or run this as the user outside tmux", who.caller.Name)
}

// noEmpty refuses an empty argument: it is most likely a shell variable that is
// not set, and must not pass for one that was left out.
func noEmpty(args []string) error {
	if slices.Contains(args, "") {
		return Invalid("an argument is empty: give it a value or leave it out")
	}
	return nil
}

// oneVersion reads the version ID that a command starts with.
func oneVersion(args []string, most int) (string, error) {
	if len(args) == 0 {
		return "", Invalid("name a design version by its ID: see \"handoff design show\"")
	}
	if len(args) > most {
		return "", Invalid("unexpected argument %q", args[most])
	}
	return args[0], noEmpty(args)
}

func runDesignTemplate(in invocation) (result, error) {
	if err := noArgs(in); err != nil {
		return result{}, err
	}
	return result{
		data: map[string]string{"template": handoff.DesignTemplate},
		text: func(w io.Writer) { fmt.Fprint(w, handoff.DesignTemplate) },
	}, nil
}

// saveArgs reads the arguments of "design save", the only command whose options
// take a value.
func saveArgs(args []string) (previous, key string, attach []string, err error) {
	if err := noEmpty(args); err != nil {
		return "", "", nil, err
	}
	var rest []string
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--":
			rest = append(rest, args[i+1:]...)
			i = len(args)
		case a == "--attach" || a == "--key":
			if i++; i == len(args) {
				return "", "", nil, Invalid("%s needs a value", a)
			}
			if a == "--key" {
				key = args[i]
			} else {
				attach = append(attach, args[i])
			}
		case strings.HasPrefix(a, "-"):
			return "", "", nil, Invalid("unknown option %q", a)
		default:
			rest = append(rest, a)
		}
	}
	if len(rest) > 1 {
		return "", "", nil, Invalid("unexpected argument %q", rest[1])
	}
	if len(rest) == 1 {
		previous = rest[0]
	}
	return previous, key, attach, nil
}

// readText runs read, which reads stdin, but gives up on Ctrl-C.
func readText(ctx context.Context, read func() (string, error)) (string, error) {
	type answer struct {
		text string
		err  error
	}
	done := make(chan answer, 1)
	go func() {
		text, err := read()
		done <- answer{text, err}
	}()
	select {
	case a := <-done:
		return a.text, a.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func runDesignSave(in invocation) (result, error) {
	previous, key, attach, err := saveArgs(in.args)
	if err != nil {
		return result{}, err
	}
	by, err := designActor(in)
	if err != nil {
		return result{}, err
	}
	dir, err := os.Getwd()
	if err != nil {
		return result{}, err
	}
	body, err := readText(in.ctx, func() (string, error) { return handoff.ReadDesign(in.stdin) })
	if err != nil {
		return result{}, err
	}
	v, err := in.store.SaveDesign(handoff.DesignInput{Key: key, Previous: previous, From: by, Dir: dir, Body: body, Attach: attach})
	if err != nil {
		return result{}, err
	}
	return result{
		data: map[string]any{"version": v, "condition_count": len(v.Conditions)},
		text: func(w io.Writer) {
			writeVersionHead(w, v)
			fmt.Fprintf(w, "Not sent and not approved. Look at it with: agent9s handoff design show %s\n", v.ID)
		},
	}, nil
}

// writeVersionHead shows everything about a version but its text. The number of
// conditions is there to be compared with what was written: a code block that is
// not closed can hide some.
func writeVersionHead(w io.Writer, v handoff.DesignVersion) {
	fmt.Fprintf(w, "Version %d of design %s: %s\n", v.Version, v.Design, cell(v.Title))
	fmt.Fprintf(w, "ID: %s, by the %s\n", v.ID, v.Author.Role)
	if v.Git != nil {
		fmt.Fprintf(w, "Written on: %s\n", cell(gitBase(*v.Git)))
	}
	if a := v.Approval; a == nil {
		fmt.Fprintln(w, "Approved: no")
	} else if a.Told {
		fmt.Fprintln(w, "Approved: by the designer, told by the user")
	} else {
		fmt.Fprintf(w, "Approved: by the %s\n", a.By.Role)
	}
	for _, a := range v.Attachments {
		fmt.Fprintf(w, "Attached: %s\n", cell(a.Path))
	}
	for _, p := range v.Excluded {
		fmt.Fprintf(w, "Not attached, may hold a secret: %s\n", cell(p))
	}
	fmt.Fprintf(w, "Files that may change: %d\n", len(v.Paths))
	for _, p := range v.Paths {
		fmt.Fprintf(w, "  %s\n", cell(p))
	}
	fmt.Fprintf(w, "Done conditions: %d\n", len(v.Conditions))
	for _, c := range v.Conditions {
		fmt.Fprintf(w, "  %s  %s\n", c.ID, cell(c.Text))
	}
}

func gitBase(g handoff.GitBase) string {
	switch {
	case g.Commit == "":
		return g.Branch + ", before the first commit"
	case g.Detached:
		return g.Commit + ", detached"
	}
	return g.Commit + " on " + g.Branch
}

// writeBody shows the text and the attached files, which are sent with it. No
// text can fake where a file starts or ends: each line of a file is marked, and
// the ID of the version did not exist when the text was written.
func writeBody(w io.Writer, v handoff.DesignVersion) {
	fmt.Fprintf(w, "\n%s\n", strings.TrimSuffix(Visible(v.Body), "\n"))
	for _, a := range v.Attachments {
		fmt.Fprintf(w, "\n--- %s: start of attached file %s\n", v.ID, cell(a.Path))
		for line := range strings.Lines(Visible(a.Content)) {
			fmt.Fprintf(w, "| %s\n", strings.TrimSuffix(line, "\n"))
		}
		fmt.Fprintf(w, "--- %s: end of attached file %s\n", v.ID, cell(a.Path))
	}
}

// writeWholeDesign ends with a line that the text cannot fake, so that what follows is
// known to come from this program.
func writeWholeDesign(w io.Writer, v handoff.DesignVersion) {
	writeVersionHead(w, v)
	writeBody(w, v)
	fmt.Fprintf(w, "\n--- %s: end of the design\n", v.ID)
}

func runDesignShow(in invocation) (result, error) {
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	if len(in.args) == 0 {
		designs := st.Designs()
		if designs == nil {
			designs = []handoff.Design{}
		}
		return result{
			data: map[string]any{"designs": designs},
			text: func(w io.Writer) {
				writeDesigns(w, designs)
				found := unapproved(st)
				if _, role := viewer(in, st); len(found) > 0 && role == handoff.RoleUser {
					fmt.Fprintln(w, "Read and approve one with: agent9s handoff design review")
					return
				}
				for _, v := range found {
					fmt.Fprintf(w, "Not approved yet, read version %d with: agent9s handoff design show %s\n", v.Version, v.ID)
				}
			},
		}, nil
	}
	args, _, err := options(in.args)
	if err != nil {
		return result{}, err
	}
	id, err := oneVersion(args, 1)
	if err != nil {
		return result{}, err
	}
	v, err := st.DesignVersion(id)
	if err != nil {
		return result{}, err
	}
	return result{
		data: map[string]any{"version": v, "condition_count": len(v.Conditions)},
		text: func(w io.Writer) {
			writeWholeDesign(w, v)
			writeDesignStep(w, in, st, v)
		},
	}, nil
}

func writeDesigns(w io.Writer, designs []handoff.Design) {
	if len(designs) == 0 {
		fmt.Fprintln(w, "No designs.")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "DESIGN\tVERSION\tID\tAPPROVED\tCONDITIONS\tTITLE")
	for _, d := range designs {
		for _, v := range d.Versions {
			approved := "no"
			if v.Approval != nil {
				approved = "yes"
			}
			fmt.Fprintf(tw, "%s\t%d\t%s\t%s\t%d\t%s\n", d.ID, v.Version, v.ID, approved, len(v.Conditions), cell(v.Title))
		}
		for _, v := range d.Unusable {
			fmt.Fprintf(tw, "%s\t%d\t%s\t-\t-\t(cannot be used)\n", d.ID, v.Version, v.ID)
		}
	}
	_ = tw.Flush()
}

func runDesignDiff(in invocation) (result, error) {
	args, _, err := options(in.args)
	if err != nil {
		return result{}, err
	}
	if len(args) != 2 {
		return result{}, Invalid("name two versions of a design: first the old one, then the new one")
	}
	if err := noEmpty(args); err != nil {
		return result{}, err
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	a, err := st.DesignVersion(args[0])
	if err != nil {
		return result{}, err
	}
	b, err := st.DesignVersion(args[1])
	if err != nil {
		return result{}, err
	}
	d, err := handoff.DiffDesigns(a, b)
	if err != nil {
		return result{}, err
	}
	return result{data: map[string]any{"diff": d}, text: func(w io.Writer) { writeDiff(w, d) }}, nil
}

func writeDiff(w io.Writer, d handoff.DesignDiff) {
	list := func(title string, removed, added []string) {
		if len(removed)+len(added) == 0 {
			return
		}
		fmt.Fprintln(w, title+":")
		for _, s := range removed {
			fmt.Fprintf(w, "  - %s\n", cell(s))
		}
		for _, s := range added {
			fmt.Fprintf(w, "  + %s\n", cell(s))
		}
	}
	texts := func(conditions []handoff.Condition) (out []string) {
		for _, c := range conditions {
			out = append(out, c.ID+"  "+c.Text)
		}
		return out
	}
	if d.Goal != nil {
		list(handoff.SectionGoal, strings.Split(d.Goal.Before, "\n"), strings.Split(d.Goal.After, "\n"))
	}
	list(handoff.SectionConditions, texts(d.ConditionsRemoved), texts(d.ConditionsAdded))
	list(handoff.SectionFiles, d.PathsRemoved, d.PathsAdded)
	if len(d.Other) > 0 {
		fmt.Fprintf(w, "Also changed: %s\n", strings.Join(d.Other, ", "))
	}
	if d.Goal == nil && len(d.ConditionsAdded)+len(d.ConditionsRemoved)+len(d.PathsAdded)+len(d.PathsRemoved)+len(d.Other) == 0 {
		fmt.Fprintln(w, "No difference.")
	}
}

func runDesignApprove(in invocation) (result, error) {
	const told = "--told-by-user"
	args, set, err := options(in.args, told)
	if err != nil {
		return result{}, err
	}
	id, err := oneVersion(args, 1)
	if err != nil {
		return result{}, err
	}
	by, err := designActor(in)
	if err != nil {
		return result{}, err
	}
	if by.Role == handoff.RoleDesigner && !set[told] {
		return result{}, Refused("a designer session approves only when the user told it to: then add %s", told)
	}
	if _, err := in.store.ApproveDesign(id, by, set[told]); err != nil {
		return result{}, err
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	v, err := st.DesignVersion(id)
	if err != nil {
		return result{}, err
	}
	return result{
		data: map[string]any{"version": v, "condition_count": len(v.Conditions)},
		text: func(w io.Writer) { writeVersionHead(w, v); writeDesignStep(w, in, st, v) },
	}, nil
}

// runDesignWait waits until a version is approved. It approves and sends nothing.
func runDesignWait(in invocation) (result, error) {
	if err := noEmpty(in.args); err != nil {
		return result{}, err
	}
	args, timeout, err := timeoutOption(in.args)
	if err != nil {
		return result{}, err
	}
	if args, _, err = options(args); err != nil {
		return result{}, err
	}
	id, err := oneVersion(args, 1)
	if err != nil {
		return result{}, err
	}
	who, err := claimedActor(in.ctx)
	if err != nil {
		return result{}, err
	}
	if who.user {
		return result{}, Refused("only a designer session can wait for an approval: the user approves")
	}
	self := who.caller.Instance
	mine := func(l handoff.Link) bool { return self != "" && l.Designer.ID == self }
	st, err := poll(in.ctx, in.store, timeout, func(st *handoff.State) (bool, error) {
		if err := genuine(in.ctx, st, who.caller); err != nil {
			return false, err
		}
		if !slices.ContainsFunc(st.Links(), func(l handoff.Link) bool { return !l.Closed && mine(l) }) {
			if err := lostID(st, who.caller); err != nil {
				return false, err
			}
			return false, Refused("session %s is not the designer of an open link: it could not send the design", who.caller.Name)
		}
		v, err := st.DesignVersion(id)
		if err != nil || v.Approval != nil {
			return err == nil, err
		}
		if d, err := st.MustBeNewest(id); errors.Is(err, handoff.ErrConflict) {
			return false, fmt.Errorf("%w; the user can only approve that one: agent9s handoff design wait %s", err, d.Newest().ID)
		} else if err != nil {
			return false, err
		}
		return false, nil
	}, func(st *handoff.State) string {
		return "; design version " + id + " is not approved yet" + whyNone(st, mine)
	})
	if err != nil {
		return result{}, err
	}
	v, err := st.DesignVersion(id)
	if err != nil {
		return result{}, err
	}
	return result{
		data: map[string]any{"version": v, "condition_count": len(v.Conditions)},
		text: func(w io.Writer) {
			fmt.Fprintf(w, "Approved: %s\n", id)
			writeDesignStep(w, in, st, v)
		},
	}, nil
}

// receiver finds the link that a design goes over. The user has no side of a
// link, so any open one of the project can be meant.
func receiver(st *handoff.State, now scene, who actor, target string) (handoff.Link, error) {
	if !who.user {
		return pickLink(st.Links(), now, who.caller.Instance, handoff.RoleDesigner, target)
	}
	var found []handoff.Link
	for _, l := range st.Links() {
		if !l.Closed && (target == "" || target == l.ID || target == l.Implementer.ID || target == now.name(l.Implementer)) {
			found = append(found, l)
		}
	}
	switch len(found) {
	case 0:
		return handoff.Link{}, NotFound("there is no such open link: see \"handoff link status\"")
	case 1:
		return found[0], nil
	}
	list := make([]string, len(found))
	for i, l := range found {
		list[i] = fmt.Sprintf("%s (link %s, %s)", now.name(l.Implementer), l.ID, l.State(now.server))
	}
	return handoff.Link{}, AmbiguousTarget("name one of these sessions or links: %s", strings.Join(list, "; "))
}

// sending reads what "design preview" and "design send" have in common.
func sending(in invocation) (who actor, now scene, id string, l handoff.Link, st *handoff.State, err error) {
	args, _, err := options(in.args)
	if err != nil {
		return
	}
	if id, err = oneVersion(args, 2); err != nil {
		return
	}
	if who, err = currentActor(in.ctx); err != nil {
		return
	}
	if now, err = look(in.ctx); err != nil {
		return
	}
	if st, err = in.store.State(); err != nil {
		return
	}
	target := ""
	if len(args) == 2 {
		target = args[1]
	}
	l, err = receiver(st, now, who, target)
	return
}

func runDesignPreview(in invocation) (result, error) {
	_, now, id, l, st, err := sending(in)
	if err != nil {
		return result{}, err
	}
	p, err := st.PreviewDesign(id, l.Implementer)
	if err != nil {
		return result{}, err
	}
	p.To.Name = now.name(p.To)
	reason := now.blocked(l, p.To)
	return result{
		data: map[string]any{"preview": p, "link": l.ID, "blocked": reason, "condition_count": len(p.Version.Conditions)},
		text: func(w io.Writer) {
			fmt.Fprintf(w, "To: %s, over link %s\n", cell(p.To.Name), l.ID)
			writeVersionHead(w, p.Version)
			if p.Newest != id {
				fmt.Fprintf(w, "There is a newer version: %s\n", p.Newest)
			}
			if reason != "" {
				fmt.Fprintf(w, "The link delivers nothing: %s\n", cell(reason))
			}
			writeBody(w, p.Version)
			fmt.Fprintln(w, "\nNothing was sent.")
		},
	}, nil
}

type sentInfo struct {
	ID       string            `json:"id"`
	State    handoff.TaskState `json:"state"`
	Link     string            `json:"link"`
	Version  string            `json:"version"` // of the design
	Assignee handoff.Party     `json:"assignee"`
}

func runDesignSend(in invocation) (result, error) {
	who, now, id, l, _, err := sending(in)
	if who.user {
		// Said first: naming a target would not help the user.
		return result{}, Refused("only the designer session can send a design: the user can preview and approve it")
	}
	if err != nil {
		return result{}, err
	}
	from, to, _ := l.Sides(who.caller.Instance)
	t, made, err := in.store.SendDesign(id, l.ID, now.server, from, to)
	if err != nil {
		return result{}, err
	}
	return result{
		data: map[string]any{"task": sentInfo{t.ID, t.State, t.Link, id, t.Assignee}, "created": made},
		text: func(w io.Writer) {
			if !made {
				fmt.Fprintf(w, "This version was sent already, as task %s, which is %s.\n", t.ID, t.State)
				return
			}
			fmt.Fprintf(w, "Sent to %s as task %s.\n", cell(now.name(to)), t.ID)
		},
	}, nil
}
