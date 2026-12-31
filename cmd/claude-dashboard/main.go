// Command claude-dashboard is agent9s under its old name. Hooks, key bindings, status
// bars and MCP registrations made before the rename call it.
package main

import "github.com/seunggabi/claude-dashboard/internal/cli"

var version = "dev"

func main() { cli.Main(version) }
