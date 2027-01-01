# Coming from claude-dashboard

agent9s is `claude-dashboard` under a new name, since it manages Codex sessions as well. After an upgrade everything goes on as before, also without a new setup:

- **The command `claude-dashboard`** is installed next to `agent9s` and does the same. Hooks, key bindings, the status bar, aliases and registered MCP servers that call it keep working.
- **Your files stay where they are.** Settings and handoff records in `~/.claude-dashboard` are used there; nothing is moved or copied. Users without that directory get `~/.agent9s`. To move it yourself, close all dashboards and agents first, then rename the whole directory.
- **Environment variables** work under both names: `AGENT9S_NO_SETUP` and `CLAUDE_DASHBOARD_NO_SETUP`, `AGENT9S_NO_STAR` and `CLAUDE_DASHBOARD_NO_STAR`.
- **`agent9s setup`** replaces the old block in `~/.tmux.conf` and renames the old hooks in `~/.claude/settings.json`; it adds no second set. Lines that call a helper script are replaced too; other lines, and hooks that call the command in another way, such as with a path, are left alone. The old helper scripts stay in `~/.local/bin/`. Delete those that start with `claude-dashboard-` only when no other file calls them.
- **The `cdn` and `cxn` aliases** keep calling `claude-dashboard` until you run the [alias setup](install.md#aliases) again.
- **Running sessions** are not touched. Their names still start with `cd-`.

The repository is `seunggabi/agent9s` now; GitHub redirects the old address. The status bar script of v0.27.1 and older does not follow that and no longer announces new versions: after an upgrade, run `agent9s setup` once. The Homebrew formula is `agent9s` now. Run `brew upgrade seunggabi/tap/agent9s` once, with the full name: a plain `brew upgrade` can skip it without a message, since Homebrew trusts a formula of a tap by its name. With Go, install from the new path; the old one works up to v0.28.0.
