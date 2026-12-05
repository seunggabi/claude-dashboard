package setup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// hookMarker identifies a hook command that already calls claude-dashboard.
const hookMarker = "claude-dashboard hook"

// claudeHook is one Claude Code hook event and the command setup registers for it.
type claudeHook struct {
	event   string
	matcher string // empty for events that take no matcher
	command string
}

// claudeHooks are the hooks setup registers in ~/.claude/settings.json. The
// command is the bare executable name, as in tmuxConfigBlock: it stays valid
// across Homebrew upgrades and reinstalls, where an absolute path would not.
// The list matches the recipe in the README's "Exact status with Claude Code
// hooks" section.
var claudeHooks = []claudeHook{
	{"UserPromptSubmit", "", "claude-dashboard hook active"},
	{"PostToolUse", "*", "claude-dashboard hook active"},
	{"PermissionRequest", "*", "claude-dashboard hook waiting"},
	{"Notification", "elicitation_dialog", "claude-dashboard hook waiting"},
	{"Stop", "", "claude-dashboard hook idle"},
	{"SessionEnd", "", "claude-dashboard hook idle"},
}

// claudeSettingsPath returns ~/.claude/settings.json.
func claudeSettingsPath() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get home directory: %w", err)
	}
	return filepath.Join(homeDir, ".claude", "settings.json"), nil
}

// hasDashboardHook reports whether any hook in an event's matcher groups
// already runs claude-dashboard hook.
func hasDashboardHook(groups []json.RawMessage) bool {
	for _, g := range groups {
		var group struct {
			Hooks []struct {
				Command string `json:"command"`
			} `json:"hooks"`
		}
		if json.Unmarshal(g, &group) != nil {
			continue
		}
		for _, h := range group.Hooks {
			if strings.Contains(h.Command, hookMarker) {
				return true
			}
		}
	}
	return false
}

// marshalNoEscape encodes v as indented JSON without escaping &, < and >, so
// existing hook commands such as "a && b" round-trip unchanged.
func marshalNoEscape(v any, prefix string) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent(prefix, "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// buildClaudeSettings returns existing with the claude-dashboard hooks added
// to every event that does not already run one, and whether anything changed.
// Every other key and hook is kept. It is pure so it can be tested without
// touching the real home directory.
func buildClaudeSettings(existing []byte) ([]byte, bool, error) {
	settings := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(existing)) > 0 {
		if err := json.Unmarshal(existing, &settings); err != nil {
			return nil, false, fmt.Errorf("settings is not a JSON object: %w", err)
		}
		if settings == nil {
			settings = map[string]json.RawMessage{}
		}
	}

	hooks := map[string]json.RawMessage{}
	if raw, ok := settings["hooks"]; ok && string(bytes.TrimSpace(raw)) != "null" {
		if err := json.Unmarshal(raw, &hooks); err != nil {
			return nil, false, fmt.Errorf(`"hooks" is not a JSON object: %w`, err)
		}
	}

	changed := false
	for _, h := range claudeHooks {
		var groups []json.RawMessage
		if raw, ok := hooks[h.event]; ok && string(bytes.TrimSpace(raw)) != "null" {
			if err := json.Unmarshal(raw, &groups); err != nil {
				return nil, false, fmt.Errorf("hooks.%s is not a JSON array: %w", h.event, err)
			}
		}
		if hasDashboardHook(groups) {
			continue
		}
		type command struct {
			Type    string `json:"type"`
			Command string `json:"command"`
		}
		group, err := json.Marshal(struct {
			Matcher string    `json:"matcher,omitempty"`
			Hooks   []command `json:"hooks"`
		}{h.matcher, []command{{"command", h.command}}})
		if err != nil {
			return nil, false, err
		}
		groups = append(groups, group)
		encoded, err := marshalNoEscape(groups, "")
		if err != nil {
			return nil, false, err
		}
		hooks[h.event] = encoded
		changed = true
	}

	if !changed {
		return existing, false, nil
	}

	encodedHooks, err := marshalNoEscape(hooks, "")
	if err != nil {
		return nil, false, err
	}
	settings["hooks"] = encodedHooks

	out, err := marshalNoEscape(settings, "")
	if err != nil {
		return nil, false, err
	}
	return append(out, '\n'), true, nil
}

// SetupClaudeHooks registers the claude-dashboard hooks in
// ~/.claude/settings.json and returns the path of the backup it made of the
// previous file. The backup path is empty when there was no file to back up
// or nothing needed to change. An unreadable or malformed settings file is
// left untouched and reported as an error.
func SetupClaudeHooks() (string, error) {
	settingsPath, err := claudeSettingsPath()
	if err != nil {
		return "", err
	}

	data, readErr := os.ReadFile(settingsPath)
	if readErr != nil && !os.IsNotExist(readErr) {
		return "", fmt.Errorf("failed to read %s: %w", settingsPath, readErr)
	}
	existed := readErr == nil

	newData, changed, err := buildClaudeSettings(data)
	if err != nil {
		return "", fmt.Errorf("%s: %w", settingsPath, err)
	}
	if !changed {
		return "", nil
	}

	mode := os.FileMode(0644)
	backupPath := ""
	if existed {
		if info, err := os.Stat(settingsPath); err == nil {
			mode = info.Mode().Perm()
		}
		backupPath = settingsPath + ".claude-dashboard-bak-" + time.Now().Format("20060102-150405")
		if err := os.WriteFile(backupPath, data, mode); err != nil {
			return "", fmt.Errorf("failed to back up Claude settings: %w", err)
		}
	} else if err := os.MkdirAll(filepath.Dir(settingsPath), 0755); err != nil {
		return "", fmt.Errorf("failed to create Claude config directory: %w", err)
	}

	if err := os.WriteFile(settingsPath, newData, mode); err != nil {
		return backupPath, fmt.Errorf("failed to write Claude settings: %w", err)
	}
	return backupPath, nil
}
