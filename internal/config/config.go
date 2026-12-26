// Package config manages configuration loading, defaults, and validation.
package config

import (
	"fmt"
	"time"

	"github.com/caarlos0/env/v11"
)

// DefaultScraperUserAgents are tried in order; kpopofficial 403s UAs that end in Safari/537.36.
var DefaultScraperUserAgents = []string{
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0",
	"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0",
}

// Config holds application settings loaded from the environment and database.
type Config struct {
	DatabaseURL          string        `env:"DB_DSN"`
	BotToken             string        `env:"BOT_TOKEN"`
	AdminUsername        string        `env:"ADMIN_USERNAME"`
	WebPort              string        `env:"WEB_PORT" envDefault:"9090"`
	Timezone             string        `env:"TIMEZONE" envDefault:"Europe/Moscow"`
	AppDataDir           string        `env:"APP_DATA_DIR" envDefault:"./data"`
	ReleaseCheckInterval time.Duration `env:"RELEASE_CHECK_INTERVAL" envDefault:"24h"`
}

func Load() (*Config, error) {
	cfg := &Config{}
	if err := env.Parse(cfg); err != nil {
		return nil, fmt.Errorf("config parsing failed: %w", err)
	}

	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("config validation failed: %w", err)
	}

	return cfg, nil
}

func (c *Config) Validate() error {
	if c.DatabaseURL == "" {
		return fmt.Errorf("DB_DSN is required")
	}
	if c.AdminUsername == "" {
		return fmt.Errorf("ADMIN_USERNAME is required")
	}
	if _, err := time.LoadLocation(c.Timezone); err != nil {
		return fmt.Errorf("invalid TIMEZONE %q: %w", c.Timezone, err)
	}
	if c.ReleaseCheckInterval <= 0 {
		return fmt.Errorf("RELEASE_CHECK_INTERVAL must be positive, got %s", c.ReleaseCheckInterval)
	}
	return nil
}

// Location returns the configured time zone, or UTC when it is missing or invalid.
func (c *Config) Location() *time.Location {
	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return time.UTC
	}
	return loc
}
