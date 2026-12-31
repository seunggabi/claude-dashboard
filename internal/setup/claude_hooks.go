package setup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/brand"
)

// hookCall finds a hook command that already calls this program, by either name.
var hookCall = regexp.MustCompile(`(claude-dashboard|agent9s) hook`)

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
func claudeHooks(command string) []claudeHook {
	return []claudeHook{
		{"UserPromptSubmit", "", command + " hook active"},
		{"PostToolUse", "*", command + " hook active"},
		{"PermissionRequest", "*", command + " hook waiting"},
		{"Notification", "elicitation_dialog", command + " hook waiting"},
		{"Stop", "", command + " hook idle"},
		{"SessionEnd", "", command + " hook idle"},
	}
}

// renameHooks returns the matcher groups of an event with the bare commands that setup
// wrote under another name changed to command, and whether there were any. Everything
// else stays as it is, byte for byte: another hook of the group, and a command that the
// user wrote with a path or arguments. A group of its own that is there a second time
// then, since setup of an older version ran again, is left out.
func renameHooks(groups []json.RawMessage, command string) ([]json.RawMessage, bool) {
	changed := false
	var kept []json.RawMessage
	seen := map[string]bool{}
	for _, g := range groups {
		text := string(g)
		for _, state := range []string{"active", "waiting", "idle"} {
			for _, other := range []string{brand.Old, brand.Command} {
				text = strings.ReplaceAll(text, `"`+other+" hook "+state+`"`, `"`+command+" hook "+state+`"`)
			}
		}
		changed = changed || text != string(g)
		var plain bytes.Buffer
		if json.Compact(&plain, []byte(text)) == nil && hookCall.MatchString(text) {
			if seen[plain.String()] {
				changed = true
				continue
			}
			seen[plain.String()] = true
		}
		kept = append(kept, json.RawMessage(text))
	}
	return kept, changed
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
// already runs the hook command.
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
			if hookCall.MatchString(h.Command) {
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

// buildClaudeSettings returns existing with the hooks added to every event that does
// not already run one, those under another name renamed to command, and whether
// anything changed.
// Every other key and hook is kept. It is pure so it can be tested without
// touching the real home directory.
func buildClaudeSettings(existing []byte, command string) ([]byte, bool, error) {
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
	for _, h := range claudeHooks(command) {
		var groups []json.RawMessage
		if raw, ok := hooks[h.event]; ok && string(bytes.TrimSpace(raw)) != "null" {
			if err := json.Unmarshal(raw, &groups); err != nil {
				return nil, false, fmt.Errorf("hooks.%s is not a JSON array: %w", h.event, err)
			}
		}
		groups, renamed := renameHooks(groups, command)
		present := hasDashboardHook(groups)
		if present && !renamed {
			continue
		}
		type hook struct {
			Type    string `json:"type"`
			Command string `json:"command"`
		}
		if !present {
			group, err := json.Marshal(struct {
				Matcher string `json:"matcher,omitempty"`
				Hooks   []hook `json:"hooks"`
			}{h.matcher, []hook{{"command", h.command}}})
			if err != nil {
				return nil, false, err
			}
			groups = append(groups, group)
		}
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

// SetupClaudeHooks registers the hooks in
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

	newData, changed, err := buildClaudeSettings(data, brand.Installed())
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
		backupPath = settingsPath + ".agent9s-bak-" + time.Now().Format("20060102-150405")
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
