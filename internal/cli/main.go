// Package cli is the program behind the commands agent9s and claude-dashboard.
package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/seunggabi/agent9s/internal/app"
	"github.com/seunggabi/agent9s/internal/brand"
	"github.com/seunggabi/agent9s/internal/config"
	"github.com/seunggabi/agent9s/internal/handoffcli"
	"github.com/seunggabi/agent9s/internal/mcpserver"
	"github.com/seunggabi/agent9s/internal/session"
	"github.com/seunggabi/agent9s/internal/setup"
)

var version = "dev"

// Main runs the program with the arguments of the process.
func Main(v string) {
	version = v
	// Before anything that has an effect.
	help, err := checkArgs(os.Args[1:])
	if help {
		printHelp()
		os.Exit(0)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v (see agent9s --help)\n", err)
		if os.Args[1] == "hook" {
			os.Exit(1) // Claude Code takes 2 from a hook as an order to stop
		}
		os.Exit(2)
	}

	// Claude Code hooks call this on every tool use: do nothing else first.
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		if len(os.Args) > 2 {
			runHook(os.Args[2])
		}
		os.Exit(0)
	}

	noteMissingCommand()
	app.Version = version
	session.SessionPrefix = config.Load().SessionPrefix
	// Before the drain and first-run setup: handoff may read text on stdin.
	if len(os.Args) > 1 && os.Args[1] == "handoff" {
		os.Exit(handoffcli.Run(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	// It asks one question of its own, so not the one about the setup as well.
	if len(os.Args) > 1 && os.Args[1] == "pair" {
		if err := runPair(os.Args[2:]); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	// stdin and stdout belong to the protocol: no question, no version cache, no output.
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		if err := mcpserver.Run(version); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	app.DrainStdin()

	// A dry run changes nothing, so it skips the startup chores as well.
	dryRun := false
	if len(os.Args) > 1 && os.Args[1] == "new" {
		opts, _ := parseNewArgs(os.Args[2:])
		dryRun = opts.DryRun
	}

	// Always update version cache on startup (important for Homebrew upgrades)
	// This is silent and fast, so it won't impact user experience
	if version != "" && version != "dev" && !dryRun {
		_ = setup.UpdateVersionCache(version)
	}

	// Offer tmux setup on first run (asks first; never changes anything without consent)
	// Skip for --version, --help, and setup commands
	skipAutoSetup := dryRun || len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-v" ||
		os.Args[1] == "--help" || os.Args[1] == "-h" || os.Args[1] == "setup" ||
		os.Args[1] == "status") // status output goes to the tmux status bar
	if !skipAutoSetup {
		runAutoSetup()
	}

	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "--version", "-v":
			fmt.Printf("agent9s %s\n", version)
			os.Exit(0)
		case "--help", "-h":
			printHelp()
			os.Exit(0)
		case "setup":
			if len(os.Args) > 2 && os.Args[2] == "--dry-run" {
				fmt.Print(setup.Plan())
				os.Exit(0)
			}
			if err := setup.Setup(false, version); err != nil {
				fmt.Fprintf(os.Stderr, "Setup failed: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		case "status":
			fmt.Print(app.StatusSummary())
			os.Exit(0)
		case "attach":
			args := os.Args[2:]
			if len(args) > 0 && args[0] == "--" {
				args = args[1:]
			}
			if len(args) == 0 {
				fmt.Fprintln(os.Stderr, "Usage: agent9s attach <session-name>")
				os.Exit(1)
			}
			if err := app.ExecAttach(args[0]); err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		case "new":
			opts, err := parseNewArgs(os.Args[2:])
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			// "~/app/" and "../app" must lead to the same name as "~/app".
			path, err := session.ResolvePath(opts.Path)
			if err != nil {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			}
			homeDir, _ := os.UserHomeDir()
			opts.DefaultName = defaultSessionName(path, homeDir)

			plan, err := app.CreateSession(opts)
			if opts.DryRun && (err == nil || plan.Taken) {
				fmt.Print(plan)
			}
			switch {
			case err != nil:
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				os.Exit(1)
			case opts.DryRun:
				os.Exit(0)
			case plan.Exists:
				fmt.Printf("Attaching to existing session '%s'...\n", plan.SessionName())
			default:
				fmt.Printf("Session '%s' created in %s\n", plan.SessionName(), plan.Dir)
			}

			if err := app.ExecAttach(plan.SessionName()); err != nil {
				fmt.Fprintf(os.Stderr, "Error attaching: %v\n", err)
				os.Exit(1)
			}
			os.Exit(0)
		}
	}

	if err := app.Run(); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}

// noteMissingCommand tells a user or an agent who has only the old command that the
// commands in every message and guide are those of the new one. It says so on stderr,
// and not to the status bar.
func noteMissingCommand() {
	if filepath.Base(os.Args[0]) != brand.Old || len(os.Args) > 1 && (os.Args[1] == "status" || os.Args[1] == "mcp") {
		return
	}
	if brand.Installed() == brand.Old {
		fmt.Fprintf(os.Stderr, "Note: %s is called %s now, but there is no %s in PATH. Where a text says %s, use %s, or install both: https://github.com/seunggabi/agent9s#go\n",
			brand.Old, brand.Command, brand.Command, brand.Command, brand.Old)
	}
}

// checkArgs reports whether the arguments ask for help, and refuses options that
// their command does not have. After "--" nothing is an option. "new" gives the
// options it does not know to the agent, and "handoff" checks its own.
func checkArgs(args []string) (help bool, err error) {
	if len(args) == 0 || args[0] == "handoff" {
		return false, nil
	}
	command, unknown := args[0], ""
	for i := 0; i < len(args) && args[i] != "--"; i++ {
		switch a := args[i]; {
		case a == "--help" || a == "-h":
			return true, nil
		case command == "new" && a == "--args":
			if i+1 < len(args) && args[i+1] != "--" {
				i++ // its value is for the agent
			}
		case command == "new" || !strings.HasPrefix(a, "-"):
		case i == 0 && (a == "--version" || a == "-v"):
		case (command == "setup" || command == "pair") && a == "--dry-run" || command == "pair" && a == "--detach":
		case unknown == "":
			unknown = a
		}
	}
	if unknown != "" {
		return false, fmt.Errorf("unknown option %q", unknown)
	}
	if command == "hook" && (len(args) < 2 || !slices.Contains([]string{"active", "waiting", "idle"}, args[1])) {
		return false, errors.New("hook needs a state: active, waiting or idle")
	}
	if command == "mcp" && len(args) > 1 {
		return false, fmt.Errorf("mcp takes no argument %q", args[1])
	}
	if command == "pair" {
		_, _, _, err := parsePairArgs(args[1:])
		return false, err
	}
	if command == "setup" {
		for _, a := range args[1:] {
			if a != "--dry-run" {
				return false, fmt.Errorf("setup takes no argument %q", a)
			}
		}
	}
	return false, nil
}

// runHook records a Claude Code hook state on the tmux session running this
// Claude, as "STATE:UNIXTIME". It never fails, so a hook never disturbs Claude.
func runHook(state string) {
	// Read the hook's JSON input so Claude never writes into a closed pipe.
	if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice == 0 {
		_, _ = io.Copy(io.Discard, os.Stdin)
	}
	pane := os.Getenv("TMUX_PANE")
	if pane == "" {
		return
	}
	value := fmt.Sprintf("%s:%d", state, time.Now().Unix())
	_ = exec.Command("tmux", "set-option", "-q", "-t", pane, "@claude_state", value).Run()

	if state == "waiting" && config.Load().Notify {
		out, _ := exec.Command("tmux", "display-message", "-p", "-t", pane, "#{session_name}").Output()
		name := strings.TrimSuffix(string(out), "\n")
		if cmd := app.NotifyCommand(runtime.GOOS, name+" is waiting for you"); cmd != nil && name != "" {
			// Not waited for: the hook must return at once.
			_ = exec.Command(cmd[0], cmd[1:]...).Start()
		}
	}
}

// parseNewArgs parses the arguments that follow "new". --name, --path, --cli,
// --args and --dry-run are consumed here; every other argument is forwarded to the agent. "--" ends
// the dashboard's own arguments: it is dropped and the rest is left untouched.
//
// The session name is the first argument, or the first one after --path and
// --cli, so that an alias ending in "--cli codex" can be followed by a name.
// In that second position an argument with whitespace is a prompt, not a name.
// Once anything is forwarded, a bare word may be the value of a forwarded flag
// ("-r ID"), so it is forwarded too.
//
// --name names the session from any position. A word that would have been the
// name without it is an error then, not silently a prompt.
func parseNewArgs(args []string) (opts app.NewOptions, err error) {
	if i := slices.Index(args, "--"); i >= 0 {
		args, opts.Rest = args[:i], args[i+1:]
	}
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		opts.Name = args[0]
		args = args[1:]
	}

	var forwarded []string
	var flagName string
	nameFlag := false
	for i := 0; i < len(args); i++ {
		if v, ok := strings.CutPrefix(args[i], "--cli="); ok {
			opts.Agent = v
			continue
		}
		if v, ok := strings.CutPrefix(args[i], "--name="); ok {
			flagName, nameFlag = v, true
			continue
		}
		if v, ok := strings.CutPrefix(args[i], "--path="); ok {
			if v == "" {
				return opts, errors.New("--path= needs a directory")
			}
			opts.Path = v
			continue
		}
		switch args[i] {
		case "--path":
			if i+1 < len(args) {
				if strings.HasPrefix(args[i+1], "-") {
					return opts, fmt.Errorf("--path needs a directory, not %q (write ./%s for a directory with that name)", args[i+1], args[i+1])
				}
				opts.Path = args[i+1]
				i++
			}
		case "--cli":
			if i+1 >= len(args) {
				return opts, errors.New("--cli needs a value: claude or codex")
			}
			opts.Agent = args[i+1]
			i++
		case "--name":
			nameFlag = true
			if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				flagName = args[i+1]
				i++
			}
		case "--dry-run":
			opts.DryRun = true
		case "--args":
			if i+1 < len(args) {
				forwarded = append(forwarded, args[i+1])
				i++
			}
		default:
			if opts.Name == "" && len(forwarded) == 0 && !strings.HasPrefix(args[i], "-") && !strings.ContainsAny(args[i], " \t\r\n") {
				opts.Name = args[i]
				continue
			}
			forwarded = append(forwarded, args[i])
		}
	}
	if nameFlag {
		if flagName == "" {
			return opts, errors.New("--name needs a value")
		}
		if opts.Name != "" && opts.Name != flagName {
			return opts, fmt.Errorf("two session names given: %q and --name %q (put words for the agent after --)", opts.Name, flagName)
		}
		opts.Name = flagName
	}
	opts.Args = strings.Join(forwarded, " ")
	return opts, nil
}

// invalidNameChars matches characters that are not allowed in a session name.
var invalidNameChars = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

// defaultSessionName derives a session name from a directory: the path
// relative to home, with every invalid character replaced by "-".
// ~/project/my.app becomes project-my-app.
func defaultSessionName(path, homeDir string) string {
	rel := path
	if path == homeDir {
		rel = filepath.Base(path)
	} else if homeDir != "" && strings.HasPrefix(path, homeDir+"/") {
		rel = strings.TrimPrefix(path, homeDir+"/")
	}
	return invalidNameChars.ReplaceAllString(rel, "-")
}

// isInteractive reports whether both stdin and stdout are terminals, i.e.
// whether there is a person who can answer a prompt.
func isInteractive() bool {
	return isTerminal(os.Stdin) && isTerminal(os.Stdout)
}

// isTerminal reports whether f is a terminal a person could be typing at.
// /dev/null is a character device too, but a script run with </dev/null has
// nobody to ask, so it does not count.
func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	if null, err := os.Stat(os.DevNull); err == nil && os.SameFile(info, null) {
		return false
	}
	return true
}

// runAutoSetup offers first-time tmux setup. It never changes anything
// without an explicit "y", and does nothing when setup is already done, the
// user declined before, AGENT9S_NO_SETUP is set, or there is no
// terminal to ask on (scripts, pipes, hooks).
func runAutoSetup() {
	if setup.CheckSetup() || setup.IsDeclined() || brand.Env("NO_SETUP") != "" {
		return
	}
	if !isInteractive() {
		return
	}

	fmt.Println("📦 First run: agent9s can integrate with tmux (optional).")
	fmt.Println()
	fmt.Print(setup.Plan())
	fmt.Println()
	fmt.Print("Apply these changes? [y/N] ")

	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		fmt.Println()
		if err := setup.Setup(false, version); err != nil {
			fmt.Fprintf(os.Stderr, "Setup failed: %v\n", err)
			fmt.Println()
			fmt.Println("You can run 'agent9s setup' manually later.")
			fmt.Println()
		}
	default:
		_ = setup.MarkDeclined()
		fmt.Println()
		fmt.Println("Skipped. Nothing was changed. Run 'agent9s setup' any time to enable it.")
		fmt.Println()
	}
}

func printHelp() {
	fmt.Println(`agent9s - k9s-style session manager for Claude Code and Codex

Usage:
  agent9s                                     Start the TUI dashboard
  agent9s setup [--dry-run]                   Install helper scripts, configure tmux and Claude hooks
                                              (--dry-run only shows what would change)
  agent9s new [NAME] [options]                Create a new session (name defaults to path, plus "-codex" for codex)
  agent9s pair [--dry-run] [-- TASK]          Open Codex and Claude for this directory, linked for a handoff
                                              (--detach starts them and stays in the terminal)
  agent9s attach NAME                         Attach to a session directly (full session name, e.g. cd-my-project)
  agent9s status                              Print waiting/active counts for the tmux status bar
  agent9s hook STATE                          Record active/waiting/idle from a Claude Code hook
  agent9s handoff COMMAND                     Pass designs and reviews between Codex and Claude (off by default)
  agent9s mcp                                 Tell an MCP client what the sessions do (stdio, read-only)
  agent9s --version                           Show version
  agent9s --help                              Show this help (also -h, and after any command)

New Session Options:
  --name <name>        Session name, in any position (same as NAME)
  --path <dir>         Working directory (default: current dir)
  --cli <name>         Agent CLI to run: claude or codex (default: "cli" in config.yaml, else claude)
  --args <agent-args>  Arguments to pass to the agent (e.g. "--model opus")
  --dry-run            Print the name, path, CLI, command and whether it would create or attach; change nothing
  -- <words>           Pass every word after -- to the agent unchanged
  NAME goes first or right after --path/--cli, before any agent option.
  Other options go to the agent; its own help: new -- --help

Names that start with a dash:
  new --name=-x        attach -- -x        new --path ./-dir

Keybindings:
  enter   Attach to session
  n       New session
  K       Kill session
  ctrl+k  Kill all idle sessions
  l       View logs
  g       Uncommitted git changes
  d       Session detail
  o       Overview (title, last prompt, todos)
  /       Filter
  r       Refresh
  ?       Help
  q       Quit
  Linked handoff sessions have more keys: ? shows those of the selected one.

Handoff (Codex designs and reviews, Claude does the work):
  Start both:    agent9s pair -- "what to build"
  All commands:  agent9s handoff --help
  How to start:
  https://github.com/seunggabi/agent9s/blob/main/docs/handoff-start.md

Requirements:
  - tmux must be installed

Config:
  ~/.agent9s/config.yaml (or ~/.claude-dashboard/config.yaml, from before the rename)`)
}
