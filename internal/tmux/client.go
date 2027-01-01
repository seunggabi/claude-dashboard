package tmux

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const defaultTimeout = 5 * time.Second

// pipeDelay ends the wait for output after tmux itself has ended: the tmux in PATH
// may be a wrapper, whose child would keep the pipe open.
const pipeDelay = time.Second

// validSessionNameRe matches only safe tmux session name characters.
var validSessionNameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// sessionIDRe matches a session ID.
var sessionIDRe = regexp.MustCompile(`^\$[0-9]+$`)

// validateSessionName returns an error if name contains unsafe characters.
func validateSessionName(name string) error {
	if !validSessionNameRe.MatchString(name) {
		return fmt.Errorf("invalid session name %q: only alphanumeric, underscore, and hyphen characters are allowed", name)
	}
	return nil
}

// ValidateSessionName returns an error if name is not a safe session name.
func ValidateSessionName(name string) error { return validateSessionName(name) }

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

// ListSessions returns raw tmux session list with format. more is added to the
// command line, so that further commands run in the same invocation. A server
// that is not running has no sessions; any other failure is an error.
func (c *Client) ListSessions(ctx context.Context, format string, more ...string) (string, error) {
	// Only stdout is the list: tmux may warn on stderr and still succeed.
	out, err := c.query(ctx, append([]string{"list-sessions", "-F", format}, more...)...)
	if errors.Is(err, ErrNoServer) {
		return "", nil
	}
	return out, err
}

// ErrNoServer is returned where no answer must not be taken for an empty one. tmux
// says that no server is running also when a busy one refuses the connection, as
// macOS does when too many clients wait.
var ErrNoServer = errors.New("no tmux server answered")

// ErrNoSocket is the ErrNoServer of a server that was never started here, or whose
// socket was removed, as a reboot does. A server that ended by itself leaves its socket,
// which looks like a busy one.
var ErrNoSocket = fmt.Errorf("%w: it has no socket", ErrNoServer)

// ErrHangs is returned when tmux did not end in time. It is no ErrNoServer: something is
// there, so nothing may take it for an empty server.
var ErrHangs = errors.New("tmux did not answer in time")

// A server that ends with its last session drops the commands that come too late for
// it. They had no effect, and the next one starts a new server or finds none.
const (
	endingTries = 10
	endingPause = 100 * time.Millisecond
)

// whileEnding runs a tmux command again as long as it meets a server that is ending.
// After the last try that is the error, and no ErrNoServer: nothing is known then.
func whileEnding(ctx context.Context, run func() (string, error)) (string, error) {
	for try := 1; ; try++ {
		out, err := run()
		if err == nil || try == endingTries || !serverEnding(err) {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, err
		case <-time.After(endingPause):
		}
	}
}

// serverEnding reports whether the connection was cut. tmux 2 has the second text.
func serverEnding(err error) bool {
	msg := err.Error() // holds what tmux wrote to stderr
	return strings.Contains(msg, "server exited unexpectedly") || strings.Contains(msg, "lost server")
}

// noServer reports whether a query failed only because no server is running.
func noServer(err error) bool {
	msg := err.Error() // holds what tmux wrote to stderr
	return strings.Contains(msg, "no server running") || noSocket(err) || strings.Contains(msg, "no current client")
}

func noSocket(err error) bool { return strings.Contains(err.Error(), "No such file or directory") }

// serverArgs are the arguments every query starts with.
func (c *Client) serverArgs() []string {
	if c.socket != "" {
		return []string{"-u", "-S", c.socket}
	}
	return []string{"-u"}
}

// RawSessions lists the sessions with their names and directories.
func (c *Client) RawSessions(ctx context.Context) ([]RawSession, error) {
	raws, err := c.AnsweredRawSessions(ctx)
	if errors.Is(err, ErrNoServer) {
		return nil, nil
	}
	return raws, err
}

// AnsweredRawSessions is RawSessions that fails with ErrNoServer when no server answered.
func (c *Client) AnsweredRawSessions(ctx context.Context) ([]RawSession, error) {
	// One invocation: the server runs both commands with nothing in between,
	// so it cannot restart and give an ID to another session in the middle.
	output, err := c.query(ctx, "list-sessions", "-F", NameFormat, ";", "list-sessions", "-F", SessionFormat)
	if err != nil {
		return nil, err
	}
	return ParseSessions(output), nil
}

// NewSession creates a new tmux session.
func (c *Client) NewSession(ctx context.Context, name, startDir, command string) error {
	if err := validateSessionName(name); err != nil {
		return err
	}
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	args := []string{"new-session", "-d", "-s", name}
	if command != "" {
		args = append(args, command)
	}
	_, err := whileEnding(ctx, func() (string, error) {
		cmd := exec.CommandContext(ctx, c.tmuxPath, args...)
		// Not "-c": tmux expands formats in it, so a directory named "x#S" or
		// "x#(command)" would not be taken literally. Without -c the session starts
		// in the directory tmux is run from.
		cmd.Dir = startDir
		cmd.WaitDelay = pipeDelay
		var stderr strings.Builder
		cmd.Stderr = &stderr
		err := cmd.Run()
		if errors.Is(err, exec.ErrWaitDelay) {
			err = nil // tmux itself succeeded, only the pipe stayed open
		}
		if err != nil {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
		}
		return "", err
	})
	return err
}

// HasSession reports whether a session with exactly this name exists.
func (c *Client) HasSession(ctx context.Context, name string) bool {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	target, err := c.Target(ctx, name)
	if err != nil {
		return false
	}
	return exec.CommandContext(ctx, c.tmuxPath, "has-session", "-t", target).Run() == nil
}

// SetStatusInterval sets the global status-interval, in seconds.
func (c *Client) SetStatusInterval(ctx context.Context, seconds int) error {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	return exec.CommandContext(ctx, c.tmuxPath, "set-option", "-g", "status-interval", strconv.Itoa(seconds)).Run()
}

// ErrSessionEnded is returned by KillSession when the session is no longer there.
var ErrSessionEnded = errors.New("that one has ended, any new one still runs")

// KillSession kills the session with this ID that was created at that time on the server
// with that PID, which may be 0 for not known. A name can belong to a new session by now,
// and so can an ID after a restart of the server.
func (c *Client) KillSession(ctx context.Context, id string, created time.Time, server int) error {
	if !sessionIDRe.MatchString(id) {
		return fmt.Errorf("invalid session ID %q", id)
	}
	// The server looks and kills in one step: with -F, if-shell runs no shell and does
	// not wait. has-session ends the call when the ID is not there: the server of tmux
	// 3.2 and 3.2a crashes, with all sessions, where #{session_created} has no session.
	same := fmt.Sprintf("#{==:#{session_id} #{session_created},%s %d}", id, created.Unix())
	if server != 0 {
		same = fmt.Sprintf("#{==:#{session_id} #{session_created} #{pid},%s %d %d}", id, created.Unix(), server)
	}
	out, err := c.query(ctx, "has-session", "-t", id, ";", "if-shell", "-F", "-t", id, same,
		fmt.Sprintf("display-message -p -t '%s' killed ; kill-session -t '%s'", id, id))
	if err == nil && out != "killed" || err != nil && strings.Contains(err.Error(), "can't find session") {
		err = ErrSessionEnded
	}
	return err
}

// CapturePaneContent captures the visible pane content of a session.
func (c *Client) CapturePaneContent(ctx context.Context, name string, historyLines int) (string, error) {
	target, err := c.Target(ctx, name)
	if err != nil {
		return "", fmt.Errorf("capture-pane failed: %w", err)
	}
	return c.CaptureTarget(ctx, target, historyLines)
}

// CaptureTarget is CapturePaneContent for a session ID or what Target returns.
func (c *Client) CaptureTarget(ctx context.Context, target string, historyLines int) (string, error) {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	args := []string{"capture-pane", "-t", target, "-p"}
	if historyLines > 0 {
		args = append(args, "-S", fmt.Sprintf("-%d", historyLines))
	}
	cmd := exec.CommandContext(ctx, c.tmuxPath, args...)
	cmd.WaitDelay = pipeDelay
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("%w: %w", ErrHangs, err)
		}
		return "", fmt.Errorf("capture-pane failed: %w", err)
	}
	return string(out), nil
}

// ProcEntry holds a child process PID and its command args.
type ProcEntry struct {
	PID  string
	Args string
}

// AgentNames are the agent CLIs whose sessions are tracked. The first is the default.
var AgentNames = []string{"claude", "codex"}

// PanePIDs returns the PID of every pane process in the session at target (a
// session ID or what Target returns), the active window's panes first.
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

// Pane is one pane of a session.
type Pane struct {
	PID     string
	Command string // the program in front
	Active  bool   // in the active window
}

// Panes returns the panes of the session with this ID, or of every session when it is "",
// by session ID. The active window's panes come first, as in PanePIDs.
func (c *Client) Panes(ctx context.Context, id string) (map[string][]Pane, error) {
	which := []string{"-a"}
	if id != "" {
		which = []string{"-s", "-t", id}
	}
	out, err := c.query(ctx, append(append([]string{"list-panes"}, which...), "-F", "#{session_id} #{window_active} #{pane_pid} #{pane_current_command}")...)
	if err != nil {
		return nil, err
	}
	panes := map[string][]Pane{}
	for _, flag := range []string{"1", "0"} {
		for _, line := range strings.Split(out, "\n") {
			f := strings.SplitN(line, " ", 4) // a command may have spaces
			if len(f) == 4 && f[1] == flag && f[2] != "" {
				panes[f[0]] = append(panes[f[0]], Pane{PID: f[2], Command: f[3], Active: flag == "1"})
			}
		}
	}
	return panes, nil
}

// HasClaudeProcess checks if the active window of a session with these panes has a
// claude process. procChildren maps each PID to its children ProcEntry values.
func HasClaudeProcess(panes []Pane, procChildren map[string][]ProcEntry) bool {
	// Check pane current command first (fast path), then the process tree of
	// the first pane.
	firstPID := ""
	for _, p := range panes {
		if !p.Active {
			continue
		}
		if firstPID == "" {
			firstPID = p.PID
		}
		if strings.Contains(strings.ToLower(p.Command), "claude") {
			return true
		}
	}
	return hasClaudeDescendant(firstPID, procChildren)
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
