package session

import (
	"context"
	"os"

	"github.com/seunggabi/claude-dashboard/internal/tmux"
)

// Caller is who runs a command: a session, or someone outside tmux.
type Caller struct {
	External bool
	tmux.SessionRef
	Instance string
	Server   string
}

// CurrentCaller returns the session that owns $TMUX_PANE, giving it an
// instance ID if it has none. Without $TMUX and $TMUX_PANE the caller is
// external. A pane that cannot be resolved is an error and never external,
// which may be allowed to act as the user.
func CurrentCaller(ctx context.Context) (Caller, error) {
	// Without $TMUX a pane ID would be looked up on whatever server is default.
	pane := os.Getenv("TMUX_PANE")
	if os.Getenv("TMUX") == "" || pane == "" {
		return Caller{External: true}, nil
	}

	client, err := tmux.NewClient()
	if err != nil {
		return Caller{}, err
	}
	ref, err := client.PaneSession(ctx, pane)
	if err != nil {
		return Caller{}, err
	}
	instance, err := client.InstanceID(ctx, ref.ID)
	if err != nil {
		return Caller{}, err
	}
	server, err := client.ServerID(ctx)
	if err != nil {
		return Caller{}, err
	}
	return Caller{SessionRef: ref, Instance: instance, Server: server}, nil
}
