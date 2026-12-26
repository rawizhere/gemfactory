package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestConfigValidate(t *testing.T) {
	cfg := &Config{
		DatabaseURL:          "postgres://localhost:5432/test",
		AdminUsername:        "admin",
		Timezone:             "Europe/Moscow",
		ReleaseCheckInterval: time.Hour,
	}
	require.NoError(t, cfg.Validate(), "expected valid config")

	for _, interval := range []time.Duration{0, -time.Hour} {
		cfg.ReleaseCheckInterval = interval
		require.ErrorContains(t, cfg.Validate(), "RELEASE_CHECK_INTERVAL")
	}

	invalidCfg := &Config{
		DatabaseURL: "",
	}
	require.Error(t, invalidCfg.Validate(), "expected error for empty DB_DSN")

	invalidTzCfg := &Config{
		DatabaseURL:   "postgres://localhost:5432/test",
		AdminUsername: "admin",
		Timezone:      "Invalid/Zone_Name",
	}
	require.Error(t, invalidTzCfg.Validate(), "expected error for invalid TIMEZONE")
}

func TestLocation(t *testing.T) {
	require.Equal(t, "Europe/Moscow", (&Config{Timezone: "Europe/Moscow"}).Location().String())
	require.Equal(t, time.UTC, (&Config{Timezone: "Nowhere/City"}).Location())
	require.Equal(t, time.UTC, (&Config{}).Location())
}
