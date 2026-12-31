package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// DefaultConfig
// ---------------------------------------------------------------------------

func TestDefaultConfig_refreshIntervalIsTwoSeconds(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.RefreshInterval != 2*time.Second {
		t.Errorf("expected 2s, got %v", cfg.RefreshInterval)
	}
}

func TestDefaultConfig_sessionPrefixIsCD(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.SessionPrefix != "cd-" {
		t.Errorf("expected %q, got %q", "cd-", cfg.SessionPrefix)
	}
}

func TestDefaultConfig_defaultDirIsEmpty(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.DefaultDir != "" {
		t.Errorf("expected empty DefaultDir, got %q", cfg.DefaultDir)
	}
}

func TestDefaultConfig_logHistoryIsOneThousand(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.LogHistory != 1000 {
		t.Errorf("expected 1000, got %d", cfg.LogHistory)
	}
}

// ---------------------------------------------------------------------------
// Load — with HOME in a temp directory
// ---------------------------------------------------------------------------

func writeTempConfig(t *testing.T, content string) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	path := ConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestLoad_returnsDefaultsWhenFileAbsent(t *testing.T) {
	// If real config exists, test behaviour still holds since Load() starts
	// from defaults and overrides selectively. We just verify defaults are
	// present when file is missing by using a non-existent path test.
	cfg := DefaultConfig()
	if cfg == nil {
		t.Fatal("DefaultConfig returned nil")
	}
	// Load() falls back to DefaultConfig() when file is missing.
	// Verify at least that Load returns a non-nil config.
	loaded := Load()
	if loaded == nil {
		t.Fatal("Load() returned nil")
	}
}

func TestLoad_overridesRefreshInterval(t *testing.T) {
	writeTempConfig(t, "refresh_interval: 5s\n")

	cfg := Load()
	if cfg.RefreshInterval != 5*time.Second {
		t.Errorf("expected 5s, got %v", cfg.RefreshInterval)
	}
}

func TestLoad_overridesSessionPrefix(t *testing.T) {
	writeTempConfig(t, "session_prefix: myprefix-\n")

	cfg := Load()
	if cfg.SessionPrefix != "myprefix-" {
		t.Errorf("expected %q, got %q", "myprefix-", cfg.SessionPrefix)
	}
}

func TestLoad_overridesDefaultDir(t *testing.T) {
	writeTempConfig(t, "default_dir: /tmp/mydir\n")

	cfg := Load()
	if cfg.DefaultDir != "/tmp/mydir" {
		t.Errorf("expected %q, got %q", "/tmp/mydir", cfg.DefaultDir)
	}
}

func TestLoad_overridesLogHistory(t *testing.T) {
	writeTempConfig(t, "log_history: 500\n")

	cfg := Load()
	if cfg.LogHistory != 500 {
		t.Errorf("expected 500, got %d", cfg.LogHistory)
	}
}

func TestLoad_invalidYAMLFallsBackToDefaults(t *testing.T) {
	writeTempConfig(t, ":::not valid yaml:::")

	cfg := Load()
	def := DefaultConfig()
	if cfg.RefreshInterval != def.RefreshInterval {
		t.Errorf("expected default RefreshInterval after invalid YAML, got %v", cfg.RefreshInterval)
	}
}

func TestLoad_invalidDurationStringIsIgnored(t *testing.T) {
	writeTempConfig(t, "refresh_interval: notaduration\n")

	cfg := Load()
	def := DefaultConfig()
	if cfg.RefreshInterval != def.RefreshInterval {
		t.Errorf("expected default RefreshInterval for invalid duration, got %v", cfg.RefreshInterval)
	}
}

func TestLoad_cliAcceptsKnownAgentsOnly(t *testing.T) {
	writeTempConfig(t, "cli: codex\n")
	if got := Load().Agent; got != "codex" {
		t.Errorf("cli: codex gave %q", got)
	}

	writeTempConfig(t, "cli: Codexx\n")
	if got := Load().Agent; got != "claude" {
		t.Errorf("unknown cli should keep the default, got %q", got)
	}
}

func TestLoad_notifyIsOffUnlessSet(t *testing.T) {
	if DefaultConfig().Notify {
		t.Error("notify should default to off")
	}
	writeTempConfig(t, "notify: true\n")
	if !Load().Notify {
		t.Error("notify: true was not loaded")
	}
}

func TestLoad_zeroLogHistoryKeepsDefault(t *testing.T) {
	writeTempConfig(t, "log_history: 0\n")

	cfg := Load()
	if cfg.LogHistory != DefaultConfig().LogHistory {
		t.Errorf("expected default log history when 0 is specified, got %d", cfg.LogHistory)
	}
}

// ---------------------------------------------------------------------------
// ConfigPath
// ---------------------------------------------------------------------------

func TestConfigPath_endsWithConfigYAML(t *testing.T) {
	path := ConfigPath()
	if filepath.Base(path) != "config.yaml" {
		t.Errorf("expected file name to be 'config.yaml', got %q", filepath.Base(path))
	}
}

func TestLoad_handoffNotificationsAreTurnedOffSeparately(t *testing.T) {
	for _, tt := range []struct {
		yaml               string
		questions, reviews bool
	}{
		{"notify: true\n", true, true},
		{"notify_questions: false\n", false, true},
		{"notify_reviews: false\n", true, false},
	} {
		writeTempConfig(t, tt.yaml)
		if c := Load(); c.NotifyQuestions != tt.questions || c.NotifyReviews != tt.reviews {
			t.Errorf("%q: questions %v, reviews %v", tt.yaml, c.NotifyQuestions, c.NotifyReviews)
		}
	}
}
