package session

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/seunggabi/claude-dashboard/internal/monitor"
	"github.com/seunggabi/claude-dashboard/internal/tmux"
)

// Caller is who runs a command: a session, or someone outside tmux.
type Caller struct {
	External bool
	tmux.SessionRef
	Agents   []string // as in Linkable
	Instance string   // "" when the session has not been given an ID
	Server   string
}

// CurrentCaller returns the session that owns $TMUX_PANE on the server named in
// $TMUX. Without both the caller is external. A pane that cannot be resolved is
// an error and never external, which may be allowed to act as the user. It
// changes nothing.
func CurrentCaller(ctx context.Context) (Caller, error) {
	// Without $TMUX a pane ID would be looked up on whatever server is default.
	env, pane := os.Getenv("TMUX"), os.Getenv("TMUX_PANE")
	if env == "" || pane == "" {
		return Caller{External: true}, nil
	}
	_, pid, err := parseTmuxEnv(env)
	if err != nil {
		return Caller{}, err
	}

	client, err := CallerClient()
	if err != nil {
		return Caller{}, err
	}
	// A restarted server gives out the same pane IDs again: a process that
	// outlived the old one must not be taken for a session of the new one.
	running, err := client.ServerPID(ctx)
	if err != nil {
		return Caller{}, err
	}
	if running != pid {
		return Caller{}, fmt.Errorf("$TMUX is from tmux server %s, but server %s is running now", pid, running)
	}

	ref, err := client.PaneSession(ctx, pane)
	if err != nil {
		return Caller{}, err
	}
	instance, err := client.ReadInstanceID(ctx, ref.ID)
	if err != nil {
		return Caller{}, err
	}
	server, err := client.ServerID(ctx)
	if err != nil {
		return Caller{}, err
	}
	caller := Caller{SessionRef: ref, Instance: instance, Server: server}

	linkable, err := ListLinkable(ctx, client)
	if err != nil {
		return Caller{}, err
	}
	if i := slices.IndexFunc(linkable, func(l Linkable) bool { return l.ID == ref.ID }); i >= 0 {
		caller.Agents = linkable[i].Agents
	}
	return caller, nil
}

// CallerClient returns a client for the server that CurrentCaller asks: the one
// in $TMUX, or the default one for a caller outside tmux.
func CallerClient() (*tmux.Client, error) {
	client, err := tmux.NewClient()
	env := os.Getenv("TMUX")
	if err != nil || env == "" || os.Getenv("TMUX_PANE") == "" {
		return client, err
	}
	socket, _, err := parseTmuxEnv(env)
	if err != nil {
		return nil, err
	}
	return client.At(socket), nil
}

// UnderAgent reports whether an agent CLI started this process, directly or
// not. It also finds an agent that runs outside tmux or has cleared $TMUX, but
// not a process that was detached from its agent.
func UnderAgent() (bool, error) {
	table, err := monitor.ReadProcessTable()
	if err != nil {
		return false, err
	}
	return hasAgentAncestor(strconv.Itoa(os.Getpid()), table), nil
}

// parseTmuxEnv splits $TMUX, "socket,pid,session". The socket path may itself
// hold ",".
func parseTmuxEnv(env string) (socket, pid string, err error) {
	parts := strings.Split(env, ",")
	if n := len(parts); n >= 3 {
		socket, pid = strings.Join(parts[:n-2], ","), parts[n-2]
		_, pidErr := strconv.Atoi(pid)
		_, sessionErr := strconv.Atoi(parts[n-1])
		if socket != "" && pidErr == nil && sessionErr == nil {
			return socket, pid, nil
		}
	}
	return "", "", fmt.Errorf("malformed $TMUX: %q", env)
}
