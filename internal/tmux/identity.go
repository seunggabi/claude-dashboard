package tmux

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// instanceOption is the session option that holds a session's instance ID. A
// session made again under the same name does not have it.
const instanceOption = "@cd_instance"

var instanceIDRe = regexp.MustCompile(`^[a-z0-9]{16}$`)

var paneIDRe = regexp.MustCompile(`^%[0-9]+$`)

// ErrNoPane is returned for a pane that no session of this server has.
var ErrNoPane = errors.New("no such tmux pane")

// SessionRef identifies a live session. ID ("$3") is exact as a target and is
// not reused while the server runs.
type SessionRef struct {
	ID   string
	Name string
	Path string
}

// query runs tmux with UTF-8 output: without -u a non-UTF-8 locale turns
// non-ASCII names and paths into "_".
func (c *Client) query(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	full := []string{"-u"}
	if c.socket != "" {
		full = append(full, "-S", c.socket)
	}
	cmd := exec.CommandContext(ctx, c.tmuxPath, append(full, args...)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("tmux %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

// noServer reports whether a query failed only because no server is running.
func noServer(err error) bool {
	msg := err.Error()
	return strings.Contains(msg, "no server running") ||
		strings.Contains(msg, "error connecting to") && strings.Contains(msg, "No such file or directory")
}

// Target returns a "-t" value that reaches only the session called name. tmux
// matches a bare name by prefix too, so "cd-k2" would reach "cd-k22" once
// cd-k2 has ended.
func (c *Client) Target(ctx context.Context, name string) (string, error) {
	// "=name:" is exact and every command used here takes it ("=name" alone is
	// refused by set-option and capture-pane).
	if validSessionNameRe.MatchString(name) {
		return "=" + name + ":", nil
	}
	// A name the user made may read as something else, such as one with ":" or
	// "$0": look up its ID, which is always exact.
	refs, err := c.Sessions(ctx)
	if err != nil {
		return "", err
	}
	for _, ref := range refs {
		if ref.Name == name {
			return ref.ID, nil
		}
	}
	return "", fmt.Errorf("no session named %s", name)
}

// Sessions lists the live sessions, oldest first. No server means none.
func (c *Client) Sessions(ctx context.Context) ([]SessionRef, error) {
	// A name and a path may both hold "|", so each is listed on its own,
	// after the ID that cannot.
	names, err := c.query(ctx, "list-sessions", "-F", "#{session_id}|#{session_name}")
	if err != nil {
		if noServer(err) {
			return nil, nil
		}
		return nil, err
	}
	paths, err := c.query(ctx, "list-sessions", "-F", "#{session_id}|#{session_path}")
	if err != nil {
		// The last session may have ended between the two.
		if noServer(err) {
			return nil, nil
		}
		return nil, err
	}

	pathOf := make(map[string]string)
	for _, line := range strings.Split(paths, "\n") {
		if id, path, ok := strings.Cut(line, "|"); ok {
			pathOf[id] = path
		}
	}
	var refs []SessionRef
	for _, line := range strings.Split(names, "\n") {
		if id, name, ok := strings.Cut(line, "|"); ok {
			refs = append(refs, SessionRef{ID: id, Name: name, Path: pathOf[id]})
		}
	}
	slices.SortFunc(refs, func(a, b SessionRef) int { return sessionNumber(a.ID) - sessionNumber(b.ID) })
	return refs, nil
}

func sessionNumber(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "$"))
	return n
}

// PaneSession returns the session that owns a pane ("%12"). A pane shared by
// grouped sessions or a linked window belongs to the oldest of them.
func (c *Client) PaneSession(ctx context.Context, paneID string) (SessionRef, error) {
	if !paneIDRe.MatchString(paneID) {
		return SessionRef{}, fmt.Errorf("%w: %q", ErrNoPane, paneID)
	}
	out, err := c.query(ctx, "list-panes", "-a", "-F", "#{pane_id}|#{session_id}")
	if err != nil {
		return SessionRef{}, err
	}
	owner := ""
	for _, line := range strings.Split(out, "\n") {
		pane, id, ok := strings.Cut(line, "|")
		if ok && pane == paneID && (owner == "" || sessionNumber(id) < sessionNumber(owner)) {
			owner = id
		}
	}
	if owner != "" {
		refs, err := c.Sessions(ctx)
		if err != nil {
			return SessionRef{}, err
		}
		for _, ref := range refs {
			if ref.ID == owner {
				return ref, nil
			}
		}
	}
	return SessionRef{}, fmt.Errorf("%w: %s", ErrNoPane, paneID)
}

// ServerPID returns the pid of the running server.
func (c *Client) ServerPID(ctx context.Context) (string, error) {
	return c.query(ctx, "display-message", "-p", "#{pid}")
}

// ServerID identifies the running tmux server by its pid and start time, so a
// restarted server differs from the one before it. It is "" when none runs.
func (c *Client) ServerID(ctx context.Context) (string, error) {
	out, err := c.query(ctx, "display-message", "-p", "#{pid}-#{start_time}")
	if err != nil {
		if noServer(err) {
			return "", nil
		}
		return "", err
	}
	return out, nil
}

// ReadInstanceID returns the instance ID of the session at target (a session
// ID or what Target returns), "" when it has none. It changes nothing.
func (c *Client) ReadInstanceID(ctx context.Context, target string) (string, error) {
	out, err := c.query(ctx, "show-options", "-qv", "-t", target, instanceOption)
	if err != nil {
		return "", err
	}
	if out != "" && !instanceIDRe.MatchString(out) {
		return "", fmt.Errorf("session option %s holds an invalid ID", instanceOption)
	}
	return out, nil
}

// InstanceID returns the instance ID of the session at target, giving it one
// first if it has none. Callers that race all get the same ID.
func (c *Client) InstanceID(ctx context.Context, target string) (string, error) {
	id, err := c.ReadInstanceID(ctx, target)
	if err != nil || id != "" {
		return id, err
	}
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	// -o fails when another process set it first: its ID is read back below.
	_, setErr := c.query(ctx, "set-option", "-o", "-t", target, instanceOption, hex.EncodeToString(random))
	id, err = c.ReadInstanceID(ctx, target)
	if err == nil && id == "" {
		// show-options -q succeeds with no output for a missing session.
		err = fmt.Errorf("cannot set the instance ID: %w", errors.Join(setErr, errors.New("no such session")))
	}
	return id, err
}
