package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/tmux"
	"gopkg.in/yaml.v3"
)

// Config holds application configuration.
type Config struct {
	RefreshInterval time.Duration `yaml:"refresh_interval"`
	SessionPrefix   string        `yaml:"session_prefix"`
	DefaultDir      string        `yaml:"default_dir"`
	LogHistory      int           `yaml:"log_history"`
	Agent           string        `yaml:"cli"`
	Notify          bool          `yaml:"notify"`
	NotifyQuestions bool          `yaml:"notify_questions"` // with Notify: questions between linked sessions
	NotifyReviews   bool          `yaml:"notify_reviews"`   // with Notify: review requests between them
}

// configFile is the YAML representation.
type configFile struct {
	RefreshInterval string `yaml:"refresh_interval"`
	SessionPrefix   string `yaml:"session_prefix"`
	DefaultDir      string `yaml:"default_dir"`
	LogHistory      int    `yaml:"log_history"`
	Agent           string `yaml:"cli"`
	Notify          bool   `yaml:"notify"`
	NotifyQuestions *bool  `yaml:"notify_questions"`
	NotifyReviews   *bool  `yaml:"notify_reviews"`
}

// DefaultConfig returns the default configuration.
func DefaultConfig() *Config {
	return &Config{
		RefreshInterval: 2 * time.Second,
		SessionPrefix:   "cd-",
		DefaultDir:      "",
		LogHistory:      1000,
		Agent:           "claude",
		NotifyQuestions: true,
		NotifyReviews:   true,
	}
}

// ConfigDir returns the config directory path.
func ConfigDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not determine home directory: %v\n", err)
	}
	return filepath.Join(home, ".claude-dashboard")
}

// ConfigPath returns the config file path.
func ConfigPath() string {
	return filepath.Join(ConfigDir(), "config.yaml")
}

// Load reads configuration from file, falling back to defaults.
func Load() *Config {
	cfg := DefaultConfig()

	data, err := os.ReadFile(ConfigPath())
	if err != nil {
		return cfg
	}

	var cf configFile
	if err := yaml.Unmarshal(data, &cf); err != nil {
		return cfg
	}

	if cf.RefreshInterval != "" {
		if d, err := time.ParseDuration(cf.RefreshInterval); err == nil {
			cfg.RefreshInterval = d
		}
	}
	if cf.SessionPrefix != "" {
		cfg.SessionPrefix = cf.SessionPrefix
	}
	if cf.DefaultDir != "" {
		cfg.DefaultDir = cf.DefaultDir
	}
	if cf.LogHistory > 0 {
		cfg.LogHistory = cf.LogHistory
	}
	cfg.Notify = cf.Notify
	if cf.NotifyQuestions != nil {
		cfg.NotifyQuestions = *cf.NotifyQuestions
	}
	if cf.NotifyReviews != nil {
		cfg.NotifyReviews = *cf.NotifyReviews
	}
	// An unknown name would fail every new session; keep the default instead.
	if slices.Contains(tmux.AgentNames, cf.Agent) {
		cfg.Agent = cf.Agent
	}

	return cfg
}
