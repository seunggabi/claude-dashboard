package session

import (
	"context"

	"github.com/seunggabi/claude-dashboard/internal/monitor"
	"github.com/seunggabi/claude-dashboard/internal/tmux"
)

// Linkable is a tmux session in which an agent is running now.
type Linkable struct {
	tmux.SessionRef
	Agent string
}

// ListLinkable returns the sessions that can be linked, oldest first. Unlike
// Detect it asks for a running agent process: a session whose agent has ended
// is left out, and so are agents outside tmux. It changes nothing.
func ListLinkable(ctx context.Context, client *tmux.Client) ([]Linkable, error) {
	refs, err := client.Sessions(ctx)
	if err != nil {
		return nil, err
	}
	table := monitor.GetProcessTable()
	children := buildProcChildren(table)

	var found []Linkable
	// Grouped sessions show the same panes: the oldest one stands for them.
	seen := make(map[string]bool)
	for _, ref := range refs {
		for _, pid := range client.SessionPanePIDs(ctx, ref.Name) {
			if seen[pid] {
				continue
			}
			seen[pid] = true
			if agent := paneAgent(pid, table, children); agent != "" {
				found = append(found, Linkable{SessionRef: ref, Agent: agent})
				break
			}
		}
	}
	return found, nil
}
