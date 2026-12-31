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
	// Warning tells a session that lost its ID how to get it back.
	Warning string `json:"warning,omitempty"`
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

	warning := ""
	// Outside a repository there is no log to check the ID against.
	if store, e := openHere(); e == nil {
		st, err := store.State()
		if err != nil {
			return result{}, err
		}
		if err := genuine(in.ctx, st, caller); err != nil {
			return result{}, err
		}
		if err := lostID(st, caller); err != nil {
			warning = err.Error()
		}
	}

	info := callerInfo{External: caller.External, Name: caller.Name, CLIs: caller.Agents, Path: caller.Path,
		Instance: caller.Instance, Server: caller.Server, Warning: warning}
	return result{
		data: info,
		text: func(w io.Writer) {
			if info.External {
				fmt.Fprintln(w, "external")
				return
			}
			fmt.Fprintf(w, "session:  %s\ncli:      %s\npath:     %s\ninstance: %s\nserver:   %s\n",
				cell(info.Name), cell(strings.Join(info.CLIs, ",")), cell(info.Path), info.Instance, cell(info.Server))
			if info.Warning != "" {
				fmt.Fprintf(w, "Warning: %s\n", cell(info.Warning))
			}
		},
	}, nil
}
