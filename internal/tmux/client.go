package tmux

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const defaultTimeout = 5 * time.Second

// validSessionNameRe matches only safe tmux session name characters.
var validSessionNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// validateSessionName returns an error if name contains unsafe characters.
func validateSessionName(name string) error {
	if !validSessionNameRe.MatchString(name) {
		return fmt.Errorf("invalid session name %q: only alphanumeric, underscore, and hyphen characters are allowed", name)
	}
	return nil
}

// withTimeout returns a context with the default 5-second timeout derived from
// the parent. Callers must call the returned cancel function.
func withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, defaultTimeout)
}

// Client wraps tmux commands.
type Client struct {
	tmuxPath string
	socket   string // server socket for queries, "" for tmux's own choice
}

// At returns a client whose queries go to the server listening on socket.
func (c *Client) At(socket string) *Client {
	return &Client{tmuxPath: c.tmuxPath, socket: socket}
}

// NewClient creates a new tmux client.
func NewClient() (*Client, error) {
	path, err := exec.LookPath("tmux")
	if err != nil {
		return nil, fmt.Errorf("tmux not found: %w", err)
	}
	return &Client{tmuxPath: path}, nil
}

// ListSessions returns raw tmux session list with format.
func (c *Client) ListSessions(ctx context.Context, format string) (string, error) {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, c.tmuxPath, "list-sessions", "-F", format)
	out, err := cmd.CombinedOutput()
	if err != nil {
		combined := string(out)
		if strings.Contains(combined, "no server running") ||
			strings.Contains(combined, "no current client") ||
			strings.Contains(err.Error(), "exit status") {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// NewSession creates a new tmux session.
func (c *Client) NewSession(ctx context.Context, name, startDir, command string) error {
	if err := validateSessionName(name); err != nil {
		return err
	}
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	args := []string{"new-session", "-d", "-s", name}
	if startDir != "" {
		args = append(args, "-c", startDir)
	}
	if command != "" {
		args = append(args, command)
	}
	cmd := exec.CommandContext(ctx, c.tmuxPath, args...)
	return cmd.Run()
}

// HasSession reports whether a session with exactly this name exists.
func (c *Client) HasSession(ctx context.Context, name string) bool {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	// "=" forces an exact match; a bare name also matches by prefix.
	return exec.CommandContext(ctx, c.tmuxPath, "has-session", "-t", "="+name).Run() == nil
}

// SetStatusInterval sets the global status-interval, in seconds.
func (c *Client) SetStatusInterval(ctx context.Context, seconds int) error {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	return exec.CommandContext(ctx, c.tmuxPath, "set-option", "-g", "status-interval", strconv.Itoa(seconds)).Run()
}

// KillSession kills a tmux session by name.
func (c *Client) KillSession(ctx context.Context, name string) error {
	if err := validateSessionName(name); err != nil {
		return err
	}
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	target, err := c.Target(ctx, name)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, c.tmuxPath, "kill-session", "-t", target)
	return cmd.Run()
}

// CapturePaneContent captures the visible pane content of a session.
func (c *Client) CapturePaneContent(ctx context.Context, name string, historyLines int) (string, error) {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	target, err := c.Target(ctx, name)
	if err != nil {
		return "", fmt.Errorf("capture-pane failed: %w", err)
	}
	args := []string{"capture-pane", "-t", target, "-p"}
	if historyLines > 0 {
		args = append(args, "-S", fmt.Sprintf("-%d", historyLines))
	}
	cmd := exec.CommandContext(ctx, c.tmuxPath, args...)
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("capture-pane failed: %w", err)
	}
	return string(out), nil
}

// GetSessionPID returns the PID of the first pane's process in a session.
func (c *Client) GetSessionPID(ctx context.Context, name string) (string, error) {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	target, err := c.Target(ctx, name)
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, c.tmuxPath, "list-panes", "-t", target, "-F", "#{pane_pid}")
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) > 0 {
		return lines[0], nil
	}
	return "", fmt.Errorf("no pane found for session %s", name)
}

// ProcEntry holds a child process PID and its command args.
type ProcEntry struct {
	PID  string
	Args string
}

// AgentNames are the agent CLIs whose sessions are tracked. The first is the default.
var AgentNames = []string{"claude", "codex"}

// SessionPanePIDs returns the PID of every pane process in a session, the
// active window's panes first, so the first one is what GetSessionPID returns.
func (c *Client) SessionPanePIDs(ctx context.Context, name string) []string {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	target, err := c.Target(ctx, name)
	if err != nil {
		return nil
	}
	pids, _ := c.PanePIDs(ctx, target)
	return pids
}

// PanePIDs is SessionPanePIDs for a session ID or what Target returns, and
// says why it found nothing.
func (c *Client) PanePIDs(ctx context.Context, target string) ([]string, error) {
	out, err := c.query(ctx, "list-panes", "-s", "-t", target, "-F", "#{window_active} #{pane_pid}")
	if err != nil {
		return nil, err
	}
	return orderPanePIDs(out), nil
}

// orderPanePIDs parses "WINDOW_ACTIVE PID" lines, active window first.
func orderPanePIDs(out string) []string {
	var active, rest []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		flag, pid, ok := strings.Cut(line, " ")
		if !ok || pid == "" {
			continue
		}
		if flag == "1" {
			active = append(active, pid)
		} else {
			rest = append(rest, pid)
		}
	}
	return append(active, rest...)
}

// HasClaudeProcess checks if a session has a claude process in its process tree.
// procChildren maps each PID to its children ProcEntry values.
func (c *Client) HasClaudeProcess(ctx context.Context, name string, procChildren map[string][]ProcEntry) bool {
	// Check pane current command first (fast path).
	tctx, cancel := withTimeout(ctx)
	defer cancel()
	target, err := c.Target(tctx, name)
	if err != nil {
		return false
	}
	cmd := exec.CommandContext(tctx, c.tmuxPath, "list-panes", "-t", target, "-F", "#{pane_current_command}")
	out, err := cmd.Output()
	if err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if strings.Contains(strings.ToLower(line), "claude") {
				return true
			}
		}
	}

	// Fall back to checking process tree of pane PID.
	pid, err := c.GetSessionPID(ctx, name)
	if err != nil {
		return false
	}

	return hasClaudeDescendant(pid, procChildren)
}

// BuildProcChildren converts a flat pid->ppid map into a children lookup.
// It accepts entries as (pid, ppid, args) triples represented by the caller.
// monitor.ProcessTable is not imported here to avoid cycles; callers pass the
// already-converted map.
func BuildProcChildren(entries []struct{ PID, PPID, Args string }) map[string][]ProcEntry {
	m := make(map[string][]ProcEntry)
	for _, e := range entries {
		m[e.PPID] = append(m[e.PPID], ProcEntry{PID: e.PID, Args: e.Args})
	}
	return m
}

// hasClaudeDescendant checks if any descendant process of the given PID has
// "claude" in its command.
func hasClaudeDescendant(rootPID string, procChildren map[string][]ProcEntry) bool {
	// BFS from rootPID
	queue := []string{rootPID}
	visited := make(map[string]bool)
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if visited[current] {
			continue
		}
		visited[current] = true

		for _, child := range procChildren[current] {
			if strings.Contains(strings.ToLower(child.Args), "claude") {
				return true
			}
			queue = append(queue, child.PID)
		}
	}

	return false
}
