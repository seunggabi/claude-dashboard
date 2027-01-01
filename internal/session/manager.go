package session

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/seunggabi/agent9s/internal/conversation"
	"github.com/seunggabi/agent9s/internal/monitor"
	"github.com/seunggabi/agent9s/internal/tmux"
)

// ResolvePath expands ~ and makes the path absolute and clean. It keeps symlinks.
func ResolvePath(path string) (string, error) {
	if path == "~" {
		return os.UserHomeDir()
	}
	if strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("cannot expand ~: %w", err)
		}
		path = filepath.Join(home, path[2:])
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("cannot resolve path: %w", err)
	}
	return abs, nil
}

// dangerousShellChars lists shell metacharacters that must not appear in claude arguments.
const dangerousShellChars = "`;|&(){}$<>\n\r"

// validateClaudeArgs returns an error if args contains dangerous shell metacharacters.
func validateClaudeArgs(args string) error {
	if strings.ContainsAny(args, dangerousShellChars) {
		return fmt.Errorf("claudeArgs contains dangerous shell characters")
	}
	return nil
}

// plainShellWord matches a word every shell reads as it is.
var plainShellWord = regexp.MustCompile(`^[a-zA-Z0-9_./,:@%+-]+$`)

// ShellQuote returns word quoted so that a shell reads it as one argument.
// A backslash stays outside the quotes, because fish, unlike sh, treats it as
// special inside them.
func ShellQuote(word string) string {
	if plainShellWord.MatchString(word) {
		return word
	}
	return "'" + strings.NewReplacer(`'`, `'\''`, `\`, `'\\'`).Replace(word) + "'"
}

// ErrSessionExists is returned by Create when the session name is already taken.
var ErrSessionExists = errors.New("session already exists")

// Manager handles session CRUD operations.
type Manager struct {
	client   *tmux.Client
	detector *Detector
}

// NewManager creates a new session manager.
func NewManager(client *tmux.Client) *Manager {
	return &Manager{
		client:   client,
		detector: NewDetector(client),
	}
}

// List returns all Claude sessions.
func (m *Manager) List(ctx context.Context) ([]Session, error) {
	return m.detector.Detect(ctx)
}

// ListBrief is List without what takes extra work and a count by status does not need:
// branches, CPU, memory and the directories of sessions outside tmux.
func (m *Manager) ListBrief(ctx context.Context) ([]Session, error) {
	return (&Detector{client: m.client, brief: true}).Detect(ctx)
}

// ListAnswered is List that also tells whether a tmux server answered. Without one the
// list has only sessions outside tmux, and a busy tmux can look like none.
func (m *Manager) ListAnswered(ctx context.Context) (sessions []Session, answered bool, err error) {
	return m.detector.detect(ctx)
}

// SessionPaths returns the directory of every tmux session, by session name.
// Unlike List it fails when tmux does: an empty result means no session exists.
func (m *Manager) SessionPaths(ctx context.Context) (map[string]string, error) {
	raws, err := m.client.RawSessions(ctx)
	if err != nil {
		return nil, err
	}
	paths := map[string]string{}
	for _, raw := range raws {
		paths[raw.Name] = raw.Path
	}
	return paths, nil
}

// SessionAgent names the agent a managed tmux session runs. Like in List, one
// without a known process counts as the default agent.
func (m *Manager) SessionAgent(ctx context.Context, name string) (string, error) {
	var panePIDs []string
	target, err := m.client.Target(ctx, name)
	if err == nil {
		panePIDs, err = m.client.PanePIDs(ctx, target)
	}
	if err != nil || len(panePIDs) == 0 {
		return "", fmt.Errorf("cannot read the panes of session %s", name)
	}
	procTable := monitor.GetProcessTable(ctx)
	if len(procTable) == 0 {
		return "", fmt.Errorf("cannot tell which CLI session %s runs: ps failed", name)
	}
	return cmp.Or(panesAgent(panePIDs, procTable, buildProcChildren(procTable)), tmux.AgentNames[0]), nil
}

// Prepare checks what Create is given and returns the directory and the shell
// command of the new session. claudeArgs goes into the command as it is; each
// word of rest reaches the agent as one argument.
func Prepare(projectDir, agent, claudeArgs string, rest ...string) (dir, command string, err error) {
	if agent == "" {
		agent = tmux.AgentNames[0]
	}
	// The agent becomes a shell command: accept known names only.
	if !slices.Contains(tmux.AgentNames, agent) {
		return "", "", fmt.Errorf("unknown agent %q (want one of: %s)", agent, strings.Join(tmux.AgentNames, ", "))
	}
	if claudeArgs != "" {
		if err := validateClaudeArgs(claudeArgs); err != nil {
			return "", "", err
		}
	}

	// Resolve and validate project directory
	if projectDir != "" {
		resolved, err := ResolvePath(projectDir)
		if err != nil {
			return "", "", err
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return "", "", fmt.Errorf("directory does not exist: %s", resolved)
		}
		if !info.IsDir() {
			return "", "", fmt.Errorf("path is not a directory: %s", resolved)
		}
		projectDir = resolved
	}

	command = agent
	if claudeArgs != "" {
		command = agent + " " + claudeArgs
	}
	for _, word := range rest {
		command += " " + ShellQuote(word)
	}
	return projectDir, command, nil
}

// codexHelp is what "codex --help" prints, "" when it does not answer. It is asked once,
// so that the command that is shown is the one that runs.
var codexHelp = sync.OnceValue(func() string {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "codex", "--help")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return string(out)
})

// WithoutDaemon returns the command that Prepare made from the other arguments, for a new
// session. Codex gets --no-daemon when it has that option: its shared background server
// runs the commands of every session with the $TMUX_PANE of the first one, see CurrentCaller.
func WithoutDaemon(command, agent, claudeArgs string, rest ...string) string {
	if agent != "codex" {
		return command
	}
	return withoutDaemon(command, codexHelp(), append(strings.Fields(claudeArgs), rest...))
}

var (
	noDaemonOption = regexp.MustCompile(`(?m)^\s+--no-daemon\b`)
	codexCommands  = regexp.MustCompile(`(?m)^Commands:\n((?: .*\n)+)`)
	codexCommand   = regexp.MustCompile(`(?m)^  ([a-z][a-z-]*)|\[aliases: ([^\]]+)\]`)
)

func withoutDaemon(command, help string, words []string) string {
	commands := codexCommands.FindStringSubmatch(help)
	if commands == nil || !noDaemonOption.MatchString(help) {
		return command
	}
	// Each of them says where Codex runs, or may not take the option.
	leave := []string{"--no-daemon", "--remote", "--cloud"}
	for _, m := range codexCommand.FindAllStringSubmatch(commands[1], -1) {
		leave = append(append(leave, m[1]), strings.Split(m[2], ", ")...)
	}
	for _, word := range words {
		if name, _, _ := strings.Cut(word, "="); word != "" && slices.Contains(leave, name) {
			return command
		}
	}
	return "codex --no-daemon" + strings.TrimPrefix(command, "codex")
}

// Create creates a new session running agent ("" is the default agent) with
// optional arguments for it, see Prepare.
func (m *Manager) Create(ctx context.Context, name, projectDir, agent, claudeArgs string, rest ...string) error {
	dir, command, err := Prepare(projectDir, agent, claudeArgs, rest...)
	if err != nil {
		return err
	}

	sessionName := SessionPrefix + name
	if m.client.HasSession(ctx, sessionName) {
		return fmt.Errorf("%w: %s", ErrSessionExists, sessionName)
	}

	err = m.client.NewSession(ctx, sessionName, dir, WithoutDaemon(command, agent, claudeArgs, rest...))
	if err != nil {
		return fmt.Errorf("failed to create session %s: %w", sessionName, err)
	}
	return nil
}

// Kill terminates a session of List, and never a later one with the same name. The name
// may be any: tmux only gets the ID.
func (m *Manager) Kill(ctx context.Context, s Session) error {
	if err := m.client.KillSession(ctx, s.ID, s.StartedAt, s.Server); err != nil {
		return fmt.Errorf("failed to kill session %s: %w", s.Name, err)
	}
	return nil
}

// GetLogs returns the captured pane content for a session.
func (m *Manager) GetLogs(ctx context.Context, name string, lines int) (string, error) {
	if lines <= 0 {
		lines = 1000
	}
	return m.client.CapturePaneContent(ctx, name, lines)
}

// GetConversation returns the formatted conversation log for a session.
func (m *Manager) GetConversation(path string, maxMessages int) (string, error) {
	if path == "" {
		return "", fmt.Errorf("no working directory for session")
	}
	messages, err := conversation.ReadConversation(path, maxMessages)
	if err != nil {
		return "", err
	}
	if len(messages) == 0 {
		return "No conversation messages found.", nil
	}
	return conversation.FormatConversation(messages), nil
}

// FilterSessions filters sessions by query string.
func FilterSessions(sessions []Session, query string) []Session {
	if query == "" {
		return sessions
	}
	query = strings.ToLower(query)
	filtered := make([]Session, 0)
	for _, s := range sessions {
		if strings.Contains(strings.ToLower(s.Name), query) ||
			strings.Contains(strings.ToLower(s.Project), query) ||
			strings.Contains(strings.ToLower(string(s.Status)), query) ||
			strings.Contains(strings.ToLower(s.Path), query) ||
			strings.Contains(strings.ToLower(s.Branch), query) ||
			strings.Contains(s.Agent, query) {
			filtered = append(filtered, s)
		}
	}
	return filtered
}
