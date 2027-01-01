# Development

```bash
make build    # Build to bin/agent9s
make run      # Build and start it
make install  # Install to the bin directory of Go
make test     # Run tests (requires tmux)
make vet      # Run go vet
make fmt      # Format the code
make lint     # Run golangci-lint (must be installed)
make tidy     # Tidy go.mod
make clean    # Remove bin/
make demo     # Record the GIFs in demo/ again (requires vhs, tmux and jq; outside tmux)
```

The Makefile sets the compiler flag `-gcflags=all=-d=mergelocals=0` against the [bug of the Go compiler](https://github.com/golang/go/issues/84367). If you run `go build` or `go test` without make, pass it yourself.

## Project structure

```
agent9s/
├── cmd/           # The commands agent9s and claude-dashboard (old name), both start internal/cli
├── internal/
│   ├── cli/                # Argument parsing, tests of the whole program
│   ├── brand/              # The old and the new name, and where the data is
│   ├── app/                # Bubble Tea model: keys, refresh, attach, notifications
│   ├── ui/                 # Views: list, detail, overview, logs, form, help, handoff
│   ├── styles/             # Lipgloss styles and session colors
│   ├── session/            # Find, create, kill and filter sessions; git branch and changes
│   ├── tmux/               # tmux commands and their output
│   ├── monitor/            # Process table via ps, CPU and memory
│   ├── conversation/       # Reads the .jsonl files in ~/.claude/projects/
│   ├── config/             # YAML configuration
│   ├── setup/              # `setup` command and the helper scripts in the binary
│   ├── handoff/            # Handoff: storage, records and states of links, designs and tasks
│   ├── handoffcli/         # `handoff` commands and the guides for the agents
│   ├── mcpserver/          # `mcp` command: the read-only MCP server
│   └── gitfilter/          # Keeps git from running the filters of a repository
├── docs/                   # Reference, handoff guides and design notes
├── demo/                   # VHS tapes and stand-ins for recording the demos
├── .github/                # CI, release, and the check for the compiler bug
├── install.sh              # Install script
├── alias.sh                # Adds the aliases a9, a9c, a9x, a9p and a9h
├── Makefile                # Build, test and the compiler flag
└── .goreleaser.yml         # Release automation
```

## Tech stack

- [Bubble Tea](https://github.com/charmbracelet/bubbletea) - Elm architecture TUI framework
- [Bubbles](https://github.com/charmbracelet/bubbles) - TUI components (viewport, textinput)
- [Lipgloss](https://github.com/charmbracelet/lipgloss) - Style definitions
- [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) - Protocol of the MCP server
- [tmux](https://github.com/tmux/tmux) - Terminal multiplexer for session persistence
