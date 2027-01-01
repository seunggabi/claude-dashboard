// Package handoffcli implements "agent9s handoff": parsing, output
// and exit codes. See docs/handoff.md.
package handoffcli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"

	"github.com/seunggabi/agent9s/internal/handoff"
)

// invocation is what a command receives.
type invocation struct {
	ctx   context.Context
	args  []string // what follows the noun and verb
	stdin io.Reader
	// stdout is for a command that asks; the others return their text.
	stdout io.Writer
	asJSON bool
	store  *handoff.Store // the project's mailbox; nil with withoutEnable
}

// command is one entry of the noun/verb table.
type command struct {
	args    string // arguments, as shown in the usage text
	summary string
	// withoutEnable lets the command run where handoff is not enabled. All
	// others are refused there before they start, so they write nothing.
	withoutEnable bool
	run           func(invocation) (result, error)
}

// Run runs "agent9s handoff" with the arguments that follow
// "handoff" and returns the exit code.
func Run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return dispatch(ctx, commands, args, stdin, stdout, stderr)
}

func dispatch(ctx context.Context, table map[string]command, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// --json and --help are accepted anywhere before "--".
	asJSON, help := false, false
	rest := make([]string, 0, len(args))
	for i, a := range args {
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if a == "--json" {
			asJSON = true
			continue
		}
		help = help || a == "--help" || a == "-h"
		rest = append(rest, a)
	}

	if help || len(rest) > 0 && rest[0] == "help" {
		text := usage(table)
		return emit(stdout, stderr, asJSON, result{
			data: map[string]string{"usage": text},
			text: func(w io.Writer) { fmt.Fprint(w, text) },
		}, nil)
	}

	cmd, cmdArgs, ok := lookup(table, rest)
	if !ok {
		err := Invalid("unknown handoff command %q", strings.Join(rest, " "))
		if len(rest) == 0 {
			err = Invalid("no handoff command given")
		}
		code := emit(stdout, stderr, asJSON, result{}, err)
		if !asJSON {
			fmt.Fprint(stderr, "\n"+usage(table))
		}
		return code
	}

	in := invocation{ctx: rememberCaller(ctx), args: cmdArgs, stdin: stdin, stdout: stdout, asJSON: asJSON}
	var res result
	var err error
	if !cmd.withoutEnable {
		in.store, err = openEnabled()
	}
	if err == nil {
		res, err = cmd.run(in)
	}
	if err != nil && in.store != nil {
		if e := asError(err); e.Exit == exitRefused || e.Exit == exitNotFound {
			err = explainLostID(in, e)
		}
	}
	// A command that failed because of Ctrl-C reports the interrupt.
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		err = located(err, rest[:len(rest)-len(cmdArgs)], cmdArgs)
	}
	return emit(stdout, stderr, asJSON, res, err)
}

// located puts the command that failed and the ID it was given in front of what the
// system or the store says. Nothing else is told about a failure: no text of a
// record, and there is no log.
func located(err error, name, args []string) error {
	e := asError(err)
	if e.Exit != exitFailure && e.Exit != exitStorage {
		return e
	}
	step := strings.Join(name, " ")
	if len(args) > 0 && handoff.ValidID(args[0]) {
		step += " " + args[0]
	}
	e.Message = step + ": " + e.Message
	return e
}

// lookup finds "noun verb" first, then "noun".
func lookup(table map[string]command, args []string) (command, []string, bool) {
	if len(args) >= 2 {
		if cmd, ok := table[args[0]+" "+args[1]]; ok {
			return cmd, args[2:], true
		}
	}
	if len(args) >= 1 {
		if cmd, ok := table[args[0]]; ok {
			return cmd, args[1:], true
		}
	}
	return command{}, nil, false
}

// noArgs rejects arguments given to a command that takes none.
func noArgs(in invocation) error {
	if len(in.args) > 0 {
		return Invalid("unexpected argument %q", in.args[0])
	}
	return nil
}

func usage(table map[string]command) string {
	names := make([]string, 0, len(table))
	for name := range table {
		names = append(names, name)
	}
	sort.Strings(names)

	var b strings.Builder
	b.WriteString("Usage: agent9s handoff <noun> [verb] [args] [--json]\n\nCommands:\n")
	for _, name := range names {
		c := table[name]
		fmt.Fprintf(&b, "  %-36s %s\n", strings.TrimSpace(name+" "+c.args), c.summary)
	}
	b.WriteString("\nExit codes: 0 success, 1 failure, 2 invalid input, 3 wait timed out, 4 refused,\n" +
		"5 not found, 6 conflict, 7 storage failure, 130 interrupted.\n")
	return b.String()
}
