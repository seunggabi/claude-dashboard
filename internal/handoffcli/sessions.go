package handoffcli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/tmux"
)

type sessionInfo struct {
	Name string   `json:"name"`
	CLIs []string `json:"clis"`
	Path string   `json:"path"`
	// Instance is left out until the session has been given an ID.
	Instance string `json:"instance,omitempty"`
}

// runSessions lists the sessions that can be linked. It reads instance IDs but
// never creates one: the project may not have handoff enabled.
func runSessions(in invocation) (result, error) {
	if err := noArgs(in); err != nil {
		return result{}, err
	}
	client, err := tmux.NewClient()
	if err != nil {
		return result{}, err
	}
	found, err := session.ListLinkable(in.ctx, client)
	silent := errors.Is(err, tmux.ErrNoServer) && os.Getenv("TMUX") == "" // as without tmux
	if err != nil && !silent {
		return result{}, err
	}

	list := make([]sessionInfo, 0, len(found))
	for _, s := range found {
		// A session that ended since it was listed has no ID to show.
		id, err := client.ReadInstanceID(in.ctx, s.ID)
		if err != nil {
			return result{}, fmt.Errorf("session %s: %w", s.Name, err)
		}
		list = append(list, sessionInfo{Name: s.Name, CLIs: s.Agents, Path: s.Path, Instance: id})
	}

	return result{
		data: map[string]any{"sessions": list},
		text: func(w io.Writer) {
			if silent {
				fmt.Fprintln(w, "No sessions to link: no tmux server answered.")
				return
			}
			if len(list) == 0 {
				fmt.Fprintln(w, "No sessions to link.")
				return
			}
			tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tCLI\tPROJECT PATH")
			for _, s := range list {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", cell(s.Name), cell(strings.Join(s.CLIs, ",")), cell(s.Path))
			}
			_ = tw.Flush()
		},
	}, nil
}
