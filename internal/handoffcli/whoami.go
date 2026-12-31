package handoffcli

import (
	"fmt"
	"io"
	"strings"
)

type callerInfo struct {
	External bool     `json:"external"`
	Name     string   `json:"name,omitempty"`
	CLIs     []string `json:"clis,omitempty"`
	Path     string   `json:"path,omitempty"`
	// Instance is left out until the session has been given an ID.
	Instance string `json:"instance,omitempty"`
	Server   string `json:"server,omitempty"`
}

// runWhoami shows the session this command is run from.
func runWhoami(in invocation) (result, error) {
	if err := noArgs(in); err != nil {
		return result{}, err
	}
	caller, err := currentCaller(in.ctx)
	if err != nil {
		return result{}, err
	}

	// Outside a repository there is no log to check the ID against.
	if store, e := openHere(); e == nil {
		st, err := store.State()
		if err != nil {
			return result{}, err
		}
		if err := genuine(in.ctx, st, caller); err != nil {
			return result{}, err
		}
	}

	info := callerInfo{External: caller.External, Name: caller.Name, CLIs: caller.Agents, Path: caller.Path,
		Instance: caller.Instance, Server: caller.Server}
	return result{
		data: info,
		text: func(w io.Writer) {
			if info.External {
				fmt.Fprintln(w, "external")
				return
			}
			fmt.Fprintf(w, "session:  %s\ncli:      %s\npath:     %s\ninstance: %s\nserver:   %s\n",
				cell(info.Name), cell(strings.Join(info.CLIs, ",")), cell(info.Path), info.Instance, cell(info.Server))
		},
	}, nil
}
