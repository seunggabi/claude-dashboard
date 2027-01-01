package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Codex runs its commands in a server outside the pane, with the environment of the pane
// that started the server first (#265). Here the test is that server.
func TestCommandFromOutsideItsPane(t *testing.T) {
	p := newPair(t)
	server, err := p.tmux("display-message", "-p", "#{pid}")
	if err != nil {
		t.Fatal(err)
	}
	pane := func(session string) string {
		out, err := p.tmux("display-message", "-p", "-t", "="+session+":", "#{pane_id}")
		if err != nil || out == "" {
			t.Fatalf("%s: %q, %v", session, out, err)
		}
		return out
	}
	from := func(pid, pane string) seat {
		return func(c command) (reply, error) {
			cmd := exec.Command(filepath.Join(p.bin, "agent9s"), c.Args...)
			cmd.Env, cmd.Dir = append(p.env[:len(p.env):len(p.env)], "TMUX="+p.socket+","+pid+",0", "TMUX_PANE="+pane), p.work
			return c.run(cmd)
		}
	}
	refused := func(what string, s seat, code int, cause string) {
		t.Helper()
		for _, args := range [][]string{{"whoami"}, {"design", "save"}, {"disable"}} {
			r := s.handoff(pairDesign, args...)
			if r.Code != code || !strings.Contains(r.Stderr, cause) || !strings.Contains(r.Stderr, "shared background server") || !strings.Contains(r.Stderr, "codex --no-daemon") {
				t.Errorf("%s: %q: %+v", what, args, r)
			}
		}
	}

	open := pane("cd-design")
	refused("open, of another session", from(server, open), 4, "does not run in the pane")
	refused("an earlier tmux server", from("1", open), 1, "is running now")
	if out, err := p.tmux("new-session", "-d", "-s", "old", "/bin/sleep 600"); err != nil {
		t.Fatal(err, out)
	}
	closed := pane("old")
	if out, err := p.tmux("kill-session", "-t", "=old"); err != nil {
		t.Fatal(err, out)
	}
	refused("closed", from(server, closed), 5, "no such tmux pane")

	// The session itself goes on, and nothing was saved or turned off in its name.
	var next struct {
		Yours []any `json:"your_turn"`
	}
	p.designer.must(t, &next, "", "next")
	if len(next.Yours) != 0 {
		t.Errorf("saved: %v", next.Yours)
	}
	p.designer.must(t, nil, pairDesign, "design", "save")
}

const codexHelpText = `Codex CLI

Commands:
  exec    Run Codex non-interactively [aliases: e]
  resume  Resume a previous session (picker by default; use --last to continue
          the most recent)

Options:
      --no-daemon
          Run without the shared background server
`

func TestCodexStartsWithoutItsDaemon(t *testing.T) {
	s := pairSandbox(t)
	if err := os.WriteFile(filepath.Join(s.home, "codex-help"), []byte(codexHelpText), 0o600); err != nil {
		t.Fatal(err)
	}
	s.run("handoff", "enable")
	s.says(0, []string{"pair", "--dry-run"}, "  codex --no-daemon 'Run `agent9s", "  claude 'Run `")
	out := s.says(0, []string{"pair"}, "  codex --no-daemon 'Run `agent9s", "Open Codex with: agent9s attach cd-app-codex", "Open Claude with: agent9s attach cd-app\n", "Trust this folder?")
	if strings.Contains(out, "claude --no-daemon") {
		t.Errorf("claude got the option:\n%s", out)
	}
	prompt := strings.Replace(askPrompt, "[", `["--no-daemon" `, 1)
	s.waitForAgents(prompt, waitPrompt)
	s.says(0, []string{"new", "--cli", "codex", "k", "--dry-run", "--", "fix it"}, "Command: codex --no-daemon 'fix it'\n")
	s.run("new", "--cli", "codex", "k", "--", "resume", "--last")
	s.waitForAgents(prompt, waitPrompt, `codex ["resume" "--last"]`)

	s.says(0, []string{"handoff", "next"}, "Codex writes the first design", "Trust this folder?", "\n  agent9s attach cd-app-codex\n  agent9s attach cd-app\n")
	s.seat("cd-app-codex").must(t, nil, pairDesign, "design", "save")
	if out := s.says(0, []string{"handoff", "next"}, "YOUR TURN"); strings.Contains(out, "Trust") {
		t.Errorf("with a design:\n%s", out)
	}
}
