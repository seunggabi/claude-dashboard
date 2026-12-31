// Command agent9s manages Claude Code and Codex sessions in tmux.
package main

import "github.com/seunggabi/claude-dashboard/internal/cli"

var version = "dev"

func main() { cli.Main(version) }
