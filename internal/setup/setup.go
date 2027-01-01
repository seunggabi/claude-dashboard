package setup

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/seunggabi/agent9s/internal/brand"
)

//go:embed scripts/tmux-mouse-toggle.sh
var mouseToggleScript []byte

//go:embed scripts/tmux-status-bar.sh
var statusBarScript []byte

//go:embed scripts/tmux-save-history.sh
var saveHistoryScript []byte

// scriptInfo holds information about a helper script
type scriptInfo struct {
	name    string
	content []byte
}

var helperScripts = []scriptInfo{
	{"agent9s-mouse-toggle", mouseToggleScript},
	{"agent9s-status-bar", statusBarScript},
	{"agent9s-save-history", saveHistoryScript},
}

// InstallScripts installs the helper scripts to ~/.local/bin
func InstallScripts() error {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("failed to get home directory: %w", err)
	}

	binDir := filepath.Join(homeDir, ".local", "bin")
	if err := os.MkdirAll(binDir, 0755); err != nil {
		return fmt.Errorf("failed to create bin directory: %w", err)
	}

	// Install all helper scripts
	for _, script := range helperScripts {
		scriptPath := filepath.Join(binDir, script.name)
		if err := os.WriteFile(scriptPath, script.content, 0755); err != nil {
			return fmt.Errorf("failed to write %s: %w", script.name, err)
		}
	}

	return nil
}

// tmuxConfigBlock is the configuration that is appended to ~/.tmux.conf. command is the
// name under which tmux finds this program.
func tmuxConfigBlock(command string) string {
	return strings.ReplaceAll(tmuxConfigTemplate, "COMMAND", command)
}

const tmuxConfigTemplate = `
# agent9s: Increase scrollback buffer for full history capture
set -g history-limit 50000

# agent9s: F12 key binding for mouse mode toggle
bind-key -n F12 run-shell "~/.local/bin/agent9s-mouse-toggle"

# agent9s: Ctrl+S key binding for saving pane history
bind-key -n C-s run-shell "~/.local/bin/agent9s-save-history"

# agent9s: Ctrl+B g opens the dashboard in a popup (tmux 3.2+)
bind-key g display-popup -E -w 90% -h 80% COMMAND

# agent9s: Status bar with session counts, version check and mouse status
set -g status-right-length 120
set -g status-right "#(COMMAND status)#(~/.local/bin/agent9s-status-bar) | [F12] #[fg=colour231,bg=#{?mouse,colour22,colour124}]Mouse:#{?mouse,ON,OFF}#[default] | %H:%M"
set -g status-interval 30

# agent9s: Enable mouse mode by default
set -g mouse on

# agent9s: Terminal overrides for better mouse support
set -g terminal-overrides 'xterm*:smcup@:rmcup@'
`

// ownLine finds the lines that call a helper script, under the old or the new name.
var ownLine = regexp.MustCompile(`(claude-dashboard|agent9s)-(version-check|mouse-toggle|status-bar|save-history)`)

// buildTmuxConfig returns existing with any earlier block removed, also one of
// claude-dashboard, and the block for command appended. It is pure so it can be tested
// without touching the real home directory.
func buildTmuxConfig(existing, command string) string {
	// Remove old/duplicate configurations
	lines := strings.Split(existing, "\n")
	var cleanedLines []string
	skipUntilBlank := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// Skip old comment blocks and their following lines
		if strings.HasPrefix(trimmed, "# Claude Dashboard -") ||
			strings.HasPrefix(trimmed, "# "+brand.Old+":") ||
			strings.HasPrefix(trimmed, "# "+brand.Command+":") {
			skipUntilBlank = true
			continue
		}

		// Skip lines that reference old scripts or duplicate bindings
		if ownLine.MatchString(line) {
			continue
		}

		// Stop skipping when we hit a blank line after a comment block
		if skipUntilBlank && trimmed == "" {
			skipUntilBlank = false
			continue
		}

		if !skipUntilBlank {
			cleanedLines = append(cleanedLines, line)
		}
	}

	// Remove trailing empty lines
	for len(cleanedLines) > 0 && strings.TrimSpace(cleanedLines[len(cleanedLines)-1]) == "" {
		cleanedLines = cleanedLines[:len(cleanedLines)-1]
	}

	return strings.Join(cleanedLines, "\n") + tmuxConfigBlock(command)
}

// SetupTmuxConfig adds the required tmux configuration.
func SetupTmuxConfig() error {
	_, err := SetupTmuxConfigWithBackup()
	return err
}

// SetupTmuxConfigWithBackup adds the tmux configuration and returns the path
// of the backup it made of the previous ~/.tmux.conf. The backup path is empty
// when there was no file to back up or nothing needed to change. The file is
// left untouched when it already holds the current configuration.
func SetupTmuxConfigWithBackup() (string, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("failed to get home directory: %w", err)
	}

	tmuxConfPath := filepath.Join(homeDir, ".tmux.conf")

	data, readErr := os.ReadFile(tmuxConfPath)
	existed := readErr == nil
	existingConfig := string(data)

	newConfig := buildTmuxConfig(existingConfig, brand.Installed())
	if existed && newConfig == existingConfig {
		return "", nil
	}

	backupPath := ""
	if existed {
		backupPath = tmuxConfPath + ".agent9s-bak-" + time.Now().Format("20060102-150405")
		if err := os.WriteFile(backupPath, data, 0644); err != nil {
			return "", fmt.Errorf("failed to back up tmux config: %w", err)
		}
	}

	if err := os.WriteFile(tmuxConfPath, []byte(newConfig), 0644); err != nil {
		return backupPath, fmt.Errorf("failed to write tmux config: %w", err)
	}

	return backupPath, nil
}

// ReloadTmuxConfig reloads the tmux configuration
func ReloadTmuxConfig() error {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("failed to get home directory: %w", err)
	}

	tmuxConfPath := filepath.Join(homeDir, ".tmux.conf")

	cmd := exec.Command("tmux", "source-file", tmuxConfPath)
	if err := cmd.Run(); err != nil {
		// Ignore error if tmux is not running
		return nil
	}

	return nil
}

// UpdateVersionCache updates the cached version information. The directory keeps the old
// name: status bar scripts from before the rename read it until setup runs again.
func UpdateVersionCache(version string) error {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("failed to get home directory: %w", err)
	}

	cacheDir := filepath.Join(homeDir, ".cache", brand.Old)
	if err := os.MkdirAll(cacheDir, 0755); err != nil {
		return fmt.Errorf("failed to create cache directory: %w", err)
	}

	// Normalize version format (ensure it starts with 'v')
	if !strings.HasPrefix(version, "v") && version != "dev" {
		version = "v" + version
	}

	// Update current version cache
	currentVersionFile := filepath.Join(cacheDir, "current-version")
	// Renamed into place: the status bar script may be reading it.
	tmp := fmt.Sprintf("%s.%d", currentVersionFile, os.Getpid())
	err = os.WriteFile(tmp, []byte(version), 0644)
	if err == nil {
		err = os.Rename(tmp, currentVersionFile)
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("failed to write current version cache: %w", err)
	}

	return nil
}

// Setup performs the complete setup
func Setup(silent bool, version string) error {
	if !silent {
		fmt.Println("🔧 Installing agent9s helper scripts...")
	}

	if err := InstallScripts(); err != nil {
		return fmt.Errorf("failed to install scripts: %w", err)
	}

	if !silent {
		fmt.Println("✅ Helper scripts installed to ~/.local/bin/")
		fmt.Println()
		fmt.Println("🔧 Configuring tmux...")
	}

	backupPath, err := SetupTmuxConfigWithBackup()
	if err != nil {
		return fmt.Errorf("failed to setup tmux config: %w", err)
	}
	_ = ClearDeclined()

	if !silent {
		fmt.Println("✅ Tmux configuration added to ~/.tmux.conf")
		if backupPath != "" {
			fmt.Printf("   Previous config backed up to %s\n", backupPath)
		}
		fmt.Println()
	}

	if !silent {
		fmt.Println("🔧 Registering Claude Code hooks...")
	}

	hooksBackup, err := SetupClaudeHooks()
	if !silent {
		if err != nil {
			fmt.Printf("⚠️  Warning: Could not register Claude Code hooks: %v\n", err)
			fmt.Println("   Add them by hand; see \"Exact status with Claude Code hooks\" in the README.")
		} else {
			fmt.Println("✅ Claude Code hooks registered in ~/.claude/settings.json")
			if hooksBackup != "" {
				fmt.Printf("   Previous settings backed up to %s\n", hooksBackup)
			}
		}
		fmt.Println()
		fmt.Println("🔄 Reloading tmux configuration...")
	}

	if err := ReloadTmuxConfig(); err != nil {
		if !silent {
			fmt.Println("⚠️  Could not reload tmux (not running). Configuration will apply on next tmux start.")
		}
	} else {
		if !silent {
			fmt.Println("✅ Tmux configuration reloaded")
		}
	}

	// Update version cache
	if version != "" && version != "dev" {
		if !silent {
			fmt.Println()
			fmt.Println("🔄 Updating version cache...")
		}

		if err := UpdateVersionCache(version); err != nil {
			if !silent {
				fmt.Printf("⚠️  Warning: Could not update version cache: %v\n", err)
			}
		} else {
			if !silent {
				fmt.Println("✅ Version cache updated")
			}
		}
	}

	if !silent {
		fmt.Println()
		fmt.Println("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━")
		fmt.Println("  🎉 Setup complete!")
		fmt.Println("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━")
		fmt.Println()
		fmt.Println("  Press Ctrl+B g in tmux to open the dashboard in a popup")
		fmt.Println("  Press F12 in tmux to toggle mouse mode")
		fmt.Println("  Press Ctrl+S in tmux to save entire pane history to file")
		fmt.Println("  Check the status bar for version and mouse status")
		fmt.Println()
		if hint := AgentTabsHint(); hint != "" {
			fmt.Println("  " + hint)
			fmt.Println()
		}
	}

	return nil
}

// CheckSetup checks if setup has been completed, now or before the rename: a user who
// upgrades is not asked again.
func CheckSetup() bool {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return false
	}

	installed := func(command string) bool {
		for _, script := range helperScripts {
			file := command + strings.TrimPrefix(script.name, brand.Command)
			if _, err := os.Stat(filepath.Join(homeDir, ".local", "bin", file)); err != nil {
				return false
			}
		}
		return true
	}
	return installed(brand.Command) || installed(brand.Old)
}
