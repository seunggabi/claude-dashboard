package session

import (
	"context"
	"slices"

	"github.com/seunggabi/agent9s/internal/monitor"
	"github.com/seunggabi/agent9s/internal/tmux"
)

// Linkable is a tmux session in which an agent is running now.
type Linkable struct {
	tmux.SessionRef
	Agents []string // the CLIs running in it, in the order of tmux.AgentNames
}

// ListLinkable returns the sessions that can be linked, oldest first. Unlike
// Detect it asks for a running agent process: a session whose agent has ended
// is left out, and so are agents outside tmux. It changes nothing, and fails with
// tmux.ErrNoServer when no server answered.
func ListLinkable(ctx context.Context, client *tmux.Client) ([]Linkable, error) {
	refs, err := client.AnsweredSessions(ctx)
	if err != nil {
		return nil, err
	}
	table, err := monitor.ReadProcessTable(ctx)
	if err != nil {
		return nil, err
	}
	return linkable(ctx, client, refs, table)
}

func linkable(ctx context.Context, client *tmux.Client, refs []tmux.SessionRef, table monitor.ProcessTable) ([]Linkable, error) {
	children := buildProcChildren(table)

	var found []Linkable
	// Grouped sessions show the same panes: the oldest one stands for them, so
	// every pane it has is marked, not only the ones up to the first agent.
	seen := make(map[string]bool)
	for _, ref := range refs {
		pids, err := client.PanePIDs(ctx, ref.ID)
		if err != nil {
			if ended(ctx, client, ref.ID) {
				continue
			}
			return nil, err
		}
		running := make(map[string]bool)
		for _, pid := range pids {
			if seen[pid] {
				continue
			}
			seen[pid] = true
			if agent := paneAgent(pid, table, children); agent != "" {
				running[agent] = true
			}
		}
		var agents []string
		for _, name := range tmux.AgentNames {
			if running[name] {
				agents = append(agents, name)
			}
		}
		if len(agents) > 0 {
			found = append(found, Linkable{SessionRef: ref, Agents: agents})
		}
	}
	return found, nil
}

// ended reports whether the session with this ID is known to be gone.
func ended(ctx context.Context, client *tmux.Client, id string) bool {
	refs, err := client.AnsweredSessions(ctx)
	return err == nil && !slices.ContainsFunc(refs, func(r tmux.SessionRef) bool { return r.ID == id })
}
