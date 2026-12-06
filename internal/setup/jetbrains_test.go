package setup

import (
	"os"
	"path/filepath"
	"testing"
)

func mkdirs(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWantsAgentTabsHint(t *testing.T) {
	if wantsAgentTabsHint("") {
		t.Error("no root: no hint")
	}
	if wantsAgentTabsHint(filepath.Join(t.TempDir(), "missing")) {
		t.Error("no JetBrains folder: no hint")
	}

	empty := t.TempDir()
	mkdirs(t, filepath.Join(empty, "consentOptions"))
	if wantsAgentTabsHint(empty) {
		t.Error("a folder that is not an IDE config: no hint")
	}

	withIDE := t.TempDir()
	mkdirs(t, filepath.Join(withIDE, "IntelliJIdea2026.3", "plugins", "protoeditor"))
	if !wantsAgentTabsHint(withIDE) {
		t.Error("an IDE without the plugin: hint")
	}

	fresh := t.TempDir()
	mkdirs(t, filepath.Join(fresh, "PyCharm2025.3", "options"))
	if !wantsAgentTabsHint(fresh) {
		t.Error("an IDE with no plugins folder yet: hint")
	}

	installed := t.TempDir()
	mkdirs(t, filepath.Join(installed, "PyCharm2025.3", "options"),
		filepath.Join(installed, "IntelliJIdea2026.3", "plugins", "agent-tabs"))
	if wantsAgentTabsHint(installed) {
		t.Error("plugin installed in one IDE: no hint")
	}

	jar := t.TempDir()
	mkdirs(t, filepath.Join(jar, "IntelliJIdea2026.3", "plugins"))
	if err := os.WriteFile(filepath.Join(jar, "IntelliJIdea2026.3", "plugins", "agent-tabs-1.2.2.jar"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if wantsAgentTabsHint(jar) {
		t.Error("plugin installed as a jar: no hint")
	}
}
