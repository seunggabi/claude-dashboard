package setup

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// AgentTabsURL is the JetBrains Marketplace page of the Agent Tabs plugin, which shows this dashboard's session state
// on IDE project tabs.
const AgentTabsURL = "https://plugins.jetbrains.com/plugin/37068-agent-tabs"

// jetBrainsConfigRoot is where JetBrains IDEs keep one config folder per IDE version (IntelliJIdea2026.3, PyCharm2025.3...).
func jetBrainsConfigRoot() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	switch runtime.GOOS {
	case "darwin":
		return filepath.Join(home, "Library", "Application Support", "JetBrains")
	case "windows":
		return filepath.Join(os.Getenv("APPDATA"), "JetBrains")
	default:
		if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
			return filepath.Join(xdg, "JetBrains")
		}
		return filepath.Join(home, ".config", "JetBrains")
	}
}

// AgentTabsHint returns a one-line suggestion to install Agent Tabs, or "" when no JetBrains IDE is installed or the
// plugin already is.
func AgentTabsHint() string {
	if !wantsAgentTabsHint(jetBrainsConfigRoot()) {
		return ""
	}
	return "JetBrains IDE found: the Agent Tabs plugin shows each session's state (⏳/❓/✓) on your project tabs: " + AgentTabsURL
}

// wantsAgentTabsHint is true when root holds at least one IDE config folder and none of them has the plugin installed.
func wantsAgentTabsHint(root string) bool {
	if root == "" {
		return false
	}
	ides, err := os.ReadDir(root)
	if err != nil {
		return false
	}
	found := false
	for _, ide := range ides {
		if !ide.IsDir() {
			continue
		}
		plugins, err := os.ReadDir(filepath.Join(root, ide.Name(), "plugins"))
		if err != nil {
			// an IDE folder without plugins yet still counts as an installed IDE when it has options
			if _, statErr := os.Stat(filepath.Join(root, ide.Name(), "options")); statErr == nil {
				found = true
			}
			continue
		}
		found = true
		for _, p := range plugins {
			if strings.HasPrefix(p.Name(), "agent-tabs") {
				return false
			}
		}
	}
	return found
}
