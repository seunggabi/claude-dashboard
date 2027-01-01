# MCP server

`agent9s mcp` is an [MCP](https://modelcontextprotocol.io) server over stdio. With it, Claude Code, Codex or a desktop client can answer "which sessions wait for me?" or "what is cd-api working on?".

```bash
# Claude Code (--scope user: in every project)
claude mcp add --scope user agent9s -- agent9s mcp
```

```toml
# Codex: ~/.codex/config.toml
[mcp_servers.agent9s]
command = "agent9s"
args = ["mcp"]
```

| Tool | Answer |
|------|--------|
| `list_sessions` | Name, project, CLI, status, branch, path, uptime and attached of each session; filters: `status`, `cli`, `text` |
| `get_session` | The same for one session, with its title and unfinished todos (Claude Code only) |
| `session_counts` | How many sessions wait, work and are idle |

- **It only reads.** No tool starts, ends, attaches to or types into a session, or runs a handoff action. The output of a session and its last prompt are never shown, because they can hold secrets. The titles, todos, names and paths of your sessions do go to the client that asks, and to its model.
- **Text of other sessions.** Title and todos were written by another session. They are named so, shortened, and freed of control characters, but a model can still take them for instructions.
- **Unknown stays unknown.** A status that cannot be read is `unknown`, so is the CLI of a session in which no agent was found (it may have ended), a tmux that does not answer is an error, and `complete` is `false` when sessions may be missing. That includes the answer without a tmux server, since a very busy tmux can look like none; a note says so. It looks a second time, 1.5 seconds later, when a session stopped its output less than 30 seconds ago or tmux shows no session. An answer takes at most about 20 seconds.
- **Which tmux.** It reads the tmux server that the variable `TMUX` names, when the client was started inside tmux and passes it on, and otherwise the default one. A desktop client is outside tmux, and Codex does not pass `TMUX` on: both get the default one.
- **`tmux was not found in PATH`.** Desktop clients often start programs with a short `PATH`. Name the full path of agent9s and set `PATH` in the configuration of the client:

```json
{
  "mcpServers": {
    "agent9s": {
      "command": "/opt/homebrew/bin/agent9s",
      "args": ["mcp"],
      "env": { "PATH": "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin" }
    }
  }
}
```
