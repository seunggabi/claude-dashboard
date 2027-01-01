package handoffcli

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/seunggabi/agent9s/internal/handoff"
)

// IsTerminal reports whether f is a terminal a person could be typing at.
// /dev/null is a character device too, but a script run with </dev/null has
// nobody to ask, so it does not count.
func IsTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	if null, err := os.Stat(os.DevNull); err == nil && os.SameFile(info, null) {
		return false
	}
	return true
}

// onTerminal is replaced in tests, which have none.
var onTerminal = hasTerminal

func hasTerminal(in invocation) bool {
	stdin, ok := in.stdin.(*os.File)
	stdout, ok2 := in.stdout.(*os.File)
	return ok && ok2 && IsTerminal(stdin) && IsTerminal(stdout)
}

// runDesignReview lets the user read a design and approve exactly the version that was
// shown. Everything but a typed yes leaves it as it is.
func runDesignReview(in invocation) (result, error) {
	if err := noArgs(in); err != nil {
		return result{}, err
	}
	if err := CheckUser(in.ctx, "review a design"); err != nil {
		return result{}, err
	}
	if in.asJSON {
		return result{}, Invalid("design review asks on a terminal and has no --json: use design show and design approve")
	}
	if !onTerminal(in) {
		return result{}, Refused("design review asks on a terminal, and there is none: nothing was approved")
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	found := unapproved(st)
	if len(found) == 0 {
		return result{text: func(w io.Writer) { fmt.Fprintln(w, "No design waits for your approval.") }}, nil
	}

	lines := bufio.NewReader(in.stdin)
	// ask shows a text and returns the line that was typed, "" at the end of the input.
	ask := func(text func(io.Writer)) (string, error) {
		var out bytes.Buffer
		text(&out)
		if _, err := in.stdout.Write(out.Bytes()); err != nil {
			return "", err
		}
		return readText(in.ctx, func() (string, error) {
			line, err := lines.ReadString('\n')
			if errors.Is(err, io.EOF) {
				return "", nil
			}
			return strings.ToLower(strings.TrimSpace(line)), err
		})
	}
	nothing := result{text: func(w io.Writer) { fmt.Fprintln(w, "Nothing was approved.") }}

	v := found[0]
	if len(found) > 1 {
		answer, err := ask(func(w io.Writer) {
			for i, v := range found {
				fmt.Fprintf(w, "  %d  version %d  %s\n", i+1, v.Version, cell(v.Title))
			}
			fmt.Fprintf(w, "\nSelect a design [1-%d, q]: ", len(found))
		})
		if err != nil {
			return result{}, err
		}
		n, err := strconv.Atoi(answer)
		if err != nil || n < 1 || n > len(found) {
			return nothing, nil
		}
		v = found[n-1]
	}
	answer, err := ask(func(w io.Writer) {
		writeWholeDesign(w, v)
		fmt.Fprintf(w, "\nApprove version %s? [y/N] ", v.ID)
	})
	if err != nil {
		return result{}, err
	}
	if answer != "y" && answer != "yes" {
		return nothing, nil
	}
	if _, err := in.store.ApproveDesign(v.ID, handoff.Party{Role: handoff.RoleUser}, false); errors.Is(err, handoff.ErrConflict) {
		return result{}, fmt.Errorf("%w; nothing was approved, review again: agent9s handoff design review", err)
	} else if err != nil {
		return result{}, err
	}
	if st, err = in.store.State(); err != nil {
		return result{}, err
	}
	if v, err = st.DesignVersion(v.ID); err != nil {
		return result{}, err
	}
	return result{text: func(w io.Writer) {
		fmt.Fprintf(w, "Approved: %s\n", v.ID)
		writeDesignStep(w, in, st, v)
	}}, nil
}
