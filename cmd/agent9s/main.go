// Command agent9s manages Claude Code and Codex sessions in tmux.
package main

import "github.com/seunggabi/agent9s/internal/cli"

var version = "dev"

func main() { cli.Main(version) }
