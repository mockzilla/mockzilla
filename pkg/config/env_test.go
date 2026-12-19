package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyEnv(t *testing.T) {
	newCfg := func() *AppConfig { return NewDefaultAppConfig("/base") }

	tests := []struct {
		name      string
		env       map[string]string
		wantNames string
		secrets   []string
		check     func(t *testing.T, cfg *AppConfig)
	}{
		{
			name: "good values apply",
			env:  map[string]string{"APP_TITLE": "T", "ROUTER_HISTORY_DURATION": "5m"},
			check: func(t *testing.T, cfg *AppConfig) {
				assert.Equal(t, "T", cfg.Title)
				assert.Equal(t, 5*time.Minute, cfg.History.Duration)
			},
		},
		{
			name:      "two bad keys are named in sorted order",
			env:       map[string]string{"STORAGE_INSTALL": "nope", "APP_PORT": "abc", "APP_TITLE": "ok"},
			wantNames: "APP_PORT, STORAGE_INSTALL",
			secrets:   []string{"nope", "abc"},
			check: func(t *testing.T, cfg *AppConfig) {
				assert.Equal(t, "ok", cfg.Title)
				assert.Equal(t, 2200, cfg.Port)
			},
		},
		{
			name:      "bad duration is skipped",
			env:       map[string]string{"ROUTER_HISTORY_DURATION": "5 minutes"},
			wantNames: "ROUTER_HISTORY_DURATION",
			secrets:   []string{"5 minutes"},
			check: func(t *testing.T, cfg *AppConfig) {
				assert.Equal(t, DefaultHistoryDuration, cfg.History.Duration)
			},
		},
		{
			name:      "bad pointer bools stay unset",
			env:       map[string]string{"ROUTER_HISTORY_ENABLED": "yes", "ROUTER_REPLAY_ENABLED": "yes", "STORAGE_INSTALL": "yes"},
			wantNames: "ROUTER_HISTORY_ENABLED, ROUTER_REPLAY_ENABLED, STORAGE_INSTALL",
			secrets:   []string{"yes"},
			check: func(t *testing.T, cfg *AppConfig) {
				assert.Nil(t, cfg.History.Enabled)
				assert.Nil(t, cfg.Replay.Enabled)
				assert.Nil(t, cfg.Storage.Install)
			},
		},
		{
			name:      "bad replay enabled keeps the replay url",
			env:       map[string]string{"ROUTER_REPLAY_ENABLED": "yes"},
			wantNames: "ROUTER_REPLAY_ENABLED",
			check: func(t *testing.T, cfg *AppConfig) {
				cfg.ClearDisabledURLs()
				assert.Equal(t, DefaultReplayURL, cfg.Replay.URL)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			cfg := newCfg()
			err := ApplyEnv(cfg)
			if tt.wantNames == "" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrInvalidEnv)
				assert.Contains(t, err.Error(), tt.wantNames)
				for _, s := range tt.secrets {
					assert.NotContains(t, err.Error(), s)
				}
			}
			tt.check(t, cfg)
		})
	}
}

func TestApplyEnvTo(t *testing.T) {
	t.Setenv("REDIS_DB", "abc")
	t.Setenv("REDIS_TLS", "maybe")
	t.Setenv("REDIS_HOST", "h")

	cfg := &RedisConfig{DB: 3}
	err := ApplyEnvTo(cfg)
	require.ErrorIs(t, err, ErrInvalidEnv)
	assert.Contains(t, err.Error(), "REDIS_DB, REDIS_TLS")
	assert.NotContains(t, err.Error(), "abc")
	assert.NotContains(t, err.Error(), "maybe")
	assert.Equal(t, 3, cfg.DB)
	assert.Equal(t, "h", cfg.Host)
}

func TestRedisAddressWithEnv(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		cfg  RedisConfig
		want string
	}{
		{name: "file port survives an unset variable", cfg: RedisConfig{Host: "h", Port: "6380"}, want: "h:6380"},
		{name: "default port when none is set", cfg: RedisConfig{Host: "h"}, want: "h:6379"},
		{name: "env port wins over the file", env: map[string]string{"REDIS_PORT": "7000"}, cfg: RedisConfig{Host: "h", Port: "6380"}, want: "h:7000"},
		{name: "address is used without a host", cfg: RedisConfig{Address: "a:1"}, want: "a:1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			cfg := tt.cfg
			require.NoError(t, ApplyEnvTo(&cfg))
			assert.Equal(t, tt.want, cfg.GetAddress())
		})
	}
}
