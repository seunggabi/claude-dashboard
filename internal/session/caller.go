package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/seunggabi/agent9s/internal/monitor"
	"github.com/seunggabi/agent9s/internal/tmux"
)

// Caller is who runs a command: a session, or someone without a tmux pane, who
// is not the user for that reason alone: see StartedBy.
type Caller struct {
	External bool
	tmux.SessionRef
	Agents   []string // as in Linkable
	Instance string   // "" when the session has not been given an ID
	Server   string
}

// ErrOtherPane is returned for a process that has the $TMUX_PANE of a pane it does not run
// in.
var ErrOtherPane = errors.New("this command does not run in the pane that $TMUX_PANE names")

// wayOut follows an error about a $TMUX or $TMUX_PANE that belongs to something else.
const wayOut = "Codex runs its commands like that when it uses its shared background server, which keeps the pane it was first started in: end this Codex session and start it again with agent9s, or as: codex --no-daemon"

// CurrentCaller returns the session that owns $TMUX_PANE on the server named in
// $TMUX, when the process self runs below that pane. Without both the caller is
// external. A pane that cannot be resolved, or is not that of the process, is an error
// and never external, which may be allowed to act as the user. It changes nothing.
func CurrentCaller(ctx context.Context, self int) (Caller, error) {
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
		return Caller{}, fmt.Errorf("$TMUX is from tmux server %s, but server %s is running now; %s", pid, running, wayOut)
	}

	ref, panePID, err := client.PaneSession(ctx, pane)
	if errors.Is(err, tmux.ErrNoPane) {
		err = fmt.Errorf("%w; %s", err, wayOut)
	}
	if err != nil {
		return Caller{}, err
	}
	// Without ps, as in a macOS sandbox, this fails as it always did: the
	// agents below cannot be told either.
	table, err := monitor.ReadProcessTable(ctx)
	if err != nil {
		return Caller{}, err
	}
	// A table without the tmux server is that of a container: it cannot show the parents,
	// and $TMUX_PANE counts as before, so that a session in there can go on.
	// An unrelated process in there may have the pid of the server.
	whole := strings.Contains(table[pid].Args, "tmux")
	if whole && !hasAncestorIn(strconv.Itoa(self), table, map[string]bool{panePID: true}) {
		return Caller{}, fmt.Errorf("%w (%s); %s", ErrOtherPane, pane, wayOut)
	}
	instance, err := client.ReadInstanceID(ctx, ref.ID)
	if err != nil {
		return Caller{}, err
	}
	server, err := client.ServerID(ctx)
	if err == nil && server == "" {
		err = tmux.ErrNoServer // it answered before
	}
	if err != nil {
		return Caller{}, err
	}
	caller := Caller{SessionRef: ref, Instance: instance, Server: server}

	refs, err := client.AnsweredSessions(ctx)
	if err != nil {
		return Caller{}, err
	}
	found, err := linkable(ctx, client, refs, table)
	if err != nil {
		return Caller{}, err
	}
	if i := slices.IndexFunc(found, func(l Linkable) bool { return l.ID == ref.ID }); i >= 0 {
		caller.Agents = found[i].Agents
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

// StartedBy names what started this process, directly or not: an agent CLI,
// "tmux" for a tmux server (a pane, run-shell or a hook), or "" for neither. It
// works without $TMUX, but does not see a process that was detached from them.
func StartedBy() (string, error) {
	table, err := monitor.ReadProcessTable(context.Background())
	if err != nil {
		return "", err
	}
	return startedBy(strconv.Itoa(os.Getpid()), table), nil
}

func startedBy(pid string, table monitor.ProcessTable) string {
	// The depth cap guards against a PPID cycle in a malformed table.
	for depth := 0; depth < 64; depth++ {
		if pid = table[pid].PPID; pid == "" {
			return ""
		}
		args := table[pid].Args
		if agent := agentOf(args); agent != "" {
			return agent
		}
		// On Linux a server calls itself "tmux: server".
		if f := strings.Fields(args); len(f) > 0 && strings.TrimSuffix(path.Base(f[0]), ":") == "tmux" {
			return "tmux"
		}
	}
	return ""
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
