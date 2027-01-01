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

// ErrBadInstance is returned for a session whose instance ID has another form.
var ErrBadInstance = errors.New("session option " + instanceOption + " holds an invalid ID")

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
// non-ASCII names and paths into "_". It fails with ErrNoServer when no server
// answered, and with ErrHangs after the time limit.
func (c *Client) query(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := withTimeout(ctx)
	defer cancel()
	return whileEnding(ctx, func() (string, error) { return c.queryOnce(ctx, args...) })
}

func (c *Client) queryOnce(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, c.tmuxPath, append(c.serverArgs(), args...)...)
	cmd.WaitDelay = pipeDelay
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		err = fmt.Errorf("tmux %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("%w: %w", ErrHangs, err)
		} else if noSocket(err) {
			err = fmt.Errorf("%w: %w", ErrNoSocket, err)
		} else if noServer(err) {
			err = fmt.Errorf("%w: %w", ErrNoServer, err)
		}
		return "", err
	}
	return strings.TrimSuffix(string(out), "\n"), nil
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
	refs, err := c.AnsweredSessions(ctx)
	if errors.Is(err, ErrNoServer) {
		return nil, nil
	}
	return refs, err
}

// AnsweredSessions is Sessions for a caller that takes a missing session for ended:
// without an answer it fails with ErrNoServer. An empty list is a server that has no
// session.
func (c *Client) AnsweredSessions(ctx context.Context) ([]SessionRef, error) {
	raws, err := c.AnsweredRawSessions(ctx)
	if err != nil {
		return nil, err
	}
	var refs []SessionRef
	for _, raw := range raws {
		refs = append(refs, SessionRef{ID: raw.ID, Name: raw.Name, Path: raw.Path})
	}
	slices.SortFunc(refs, func(a, b SessionRef) int { return sessionNumber(a.ID) - sessionNumber(b.ID) })
	return refs, nil
}

func sessionNumber(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "$"))
	return n
}

// Groups returns the session group of every live session in one, by session ID. It
// fails with ErrNoServer without an answer.
func (c *Client) Groups(ctx context.Context) (map[string]string, error) {
	out, err := c.query(ctx, "list-sessions", "-F", "#{session_id}|#{session_group}")
	if err != nil {
		return nil, err
	}
	groups := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if id, group, _ := strings.Cut(line, "|"); group != "" {
			groups[id] = group
		}
	}
	return groups, nil
}

// PaneSession returns the session that owns a pane ("%12"). A pane shared by
// grouped sessions or a linked window belongs to the oldest of them. pid is that of
// the first process of the pane.
func (c *Client) PaneSession(ctx context.Context, paneID string) (ref SessionRef, pid string, err error) {
	if !paneIDRe.MatchString(paneID) {
		return SessionRef{}, "", fmt.Errorf("%w: %q", ErrNoPane, paneID)
	}
	out, err := c.query(ctx, "list-panes", "-a", "-F", "#{pane_id}|#{session_id}|#{pane_pid}|#{pane_dead}")
	if err != nil {
		return SessionRef{}, "", err
	}
	owner := ""
	for _, line := range strings.Split(out, "\n") {
		f := strings.Split(line, "|")
		if len(f) < 4 || f[0] != paneID {
			continue
		}
		if f[3] == "1" { // tmux 3.8b shows no pid for it, an older one may show one that is in use again
			return SessionRef{}, "", fmt.Errorf("%w: what ran in %s has ended", ErrNoPane, paneID)
		}
		if owner == "" || sessionNumber(f[1]) < sessionNumber(owner) {
			owner, pid = f[1], f[2]
		}
	}
	if owner != "" {
		refs, err := c.AnsweredSessions(ctx)
		if err != nil {
			return SessionRef{}, "", err
		}
		for _, ref := range refs {
			if ref.ID == owner {
				return ref, pid, nil
			}
		}
	}
	return SessionRef{}, "", fmt.Errorf("%w: %s", ErrNoPane, paneID)
}

// ServerPID returns the pid of the running server. It fails with ErrNoServer when none
// answered.
func (c *Client) ServerPID(ctx context.Context) (string, error) {
	return c.query(ctx, "display-message", "-p", "#{pid}")
}

// ServerID identifies the running tmux server by its pid and start time, so a
// restarted server differs from the one before it. It is "" when none answered.
func (c *Client) ServerID(ctx context.Context) (string, error) {
	out, err := c.query(ctx, "display-message", "-p", "#{pid}-#{start_time}")
	if err != nil {
		if errors.Is(err, ErrNoServer) {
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
		return "", ErrBadInstance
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
