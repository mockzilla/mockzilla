package config

import (
	"testing"
	"time"

	"github.com/caarlos0/env/v11"
	assert2 "github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppConfig_ClearDisabledURLs(t *testing.T) {
	off, on := false, true
	tests := []struct {
		name       string
		history    *AppHistoryConfig
		replay     *AppReplayConfig
		wantHist   string
		wantReplay string
	}{
		{"nothing switched off", &AppHistoryConfig{URL: "/h"}, &AppReplayConfig{URL: "/r"}, "/h", "/r"},
		{"history disableURL", &AppHistoryConfig{URL: "/h", DisableURL: true}, &AppReplayConfig{URL: "/r"}, "", "/r"},
		{"replay disableURL", &AppHistoryConfig{URL: "/h"}, &AppReplayConfig{URL: "/r", DisableURL: true}, "/h", ""},
		{"history enabled false", &AppHistoryConfig{URL: "/h", Enabled: &off}, &AppReplayConfig{URL: "/r"}, "", "/r"},
		{"replay enabled false", &AppHistoryConfig{URL: "/h"}, &AppReplayConfig{URL: "/r", Enabled: &off}, "/h", ""},
		{"disableURL wins over enabled true", &AppHistoryConfig{URL: "/h", Enabled: &on, DisableURL: true}, &AppReplayConfig{URL: "/r", Enabled: &on, DisableURL: true}, "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &AppConfig{History: tt.history, Replay: tt.replay}
			cfg.ClearDisabledURLs()
			assert2.Equal(t, tt.wantHist, cfg.History.URL)
			assert2.Equal(t, tt.wantReplay, cfg.Replay.URL)
		})
	}

	t.Run("no history or replay block", func(t *testing.T) {
		cfg := &AppConfig{}
		assert2.NotPanics(t, cfg.ClearDisabledURLs)
	})
}

func TestNewDefaultAppConfig(t *testing.T) {
	assert := assert2.New(t)

	t.Run("creates default config with correct values", func(t *testing.T) {
		baseDir := "/test/base"
		cfg := NewDefaultAppConfig(baseDir)

		assert.NotNil(cfg)
		assert.Equal("API Explorer", cfg.Title)
		assert.Equal(2200, cfg.Port)
		assert.Equal("/", cfg.HomeURL)
		assert.Equal("/.services", cfg.ServiceURL)
		assert.Equal("in-", cfg.ContextAreaPrefix)
		assert.NotNil(cfg.History)
		assert.Equal(DefaultHistoryDuration, cfg.History.Duration)
		assert.Equal("/.history", cfg.History.URL)
		assert.NotNil(cfg.Replay)
		assert.Equal(DefaultReplayDuration, cfg.Replay.Duration)
		assert.Equal("/.replay", cfg.Replay.URL)
		assert.False(cfg.DisableUI)

		// Check paths
		assert.NotNil(cfg.Paths)
		assert.Equal(baseDir, cfg.Paths.Base)

		// Check editor config
		assert.NotNil(cfg.Editor)
		assert.Equal("chrome", cfg.Editor.Theme)
		assert.Equal(14, cfg.Editor.FontSize)

		// Storage must be non-nil so env.Parse can bind STORAGE_TYPE when
		// no app.yml is present (sims without app.yml lose DDB otherwise).
		assert.NotNil(cfg.Storage)
		assert.Equal(StorageTypeMemory, cfg.Storage.Type)
	})

	t.Run("env vars bind without app.yml", func(t *testing.T) {
		t.Setenv("STORAGE_TYPE", "dynamodb")
		t.Setenv("STORAGE_STRICT", "true")
		t.Setenv("STORAGE_INSTALL", "false")
		t.Setenv("ROUTER_HISTORY_ENABLED", "true")
		t.Setenv("ROUTER_HISTORY_DURATION", "15m")
		t.Setenv("ROUTER_REPLAY_DURATION", "30m")

		cfg := NewDefaultAppConfig("/test")
		assert.NoError(env.Parse(cfg))

		assert.Equal(StorageType("dynamodb"), cfg.Storage.Type)
		assert.True(cfg.Storage.Strict)
		assert.False(cfg.Storage.InstallEnabled())
		assert.NotNil(cfg.History.Enabled)
		assert.True(*cfg.History.Enabled)
		assert.Equal(15*time.Minute, cfg.History.Duration)
		assert.Equal(30*time.Minute, cfg.Replay.Duration)
	})
}

func TestStorageType(t *testing.T) {
	assert := assert2.New(t)

	t.Run("storage type constants", func(t *testing.T) {
		assert.Equal(StorageType("memory"), StorageTypeMemory)
		assert.Equal(StorageType("redis"), StorageTypeRedis)
	})
}

func TestStorageConfig(t *testing.T) {
	assert := assert2.New(t)

	t.Run("empty storage config", func(t *testing.T) {
		cfg := &StorageConfig{}
		assert.Empty(cfg.Type)
		assert.Nil(cfg.Redis)
	})

	t.Run("memory storage config", func(t *testing.T) {
		cfg := &StorageConfig{
			Type: StorageTypeMemory,
		}
		assert.Equal(StorageTypeMemory, cfg.Type)
		assert.Nil(cfg.Redis)
	})

	t.Run("redis storage config", func(t *testing.T) {
		cfg := &StorageConfig{
			Type: StorageTypeRedis,
			Redis: &RedisConfig{
				Address:  "localhost:6379",
				Password: "secret",
				DB:       1,
			},
		}
		assert.Equal(StorageTypeRedis, cfg.Type)
		assert.NotNil(cfg.Redis)
		assert.Equal("localhost:6379", cfg.Redis.Address)
		assert.Equal("secret", cfg.Redis.Password)
		assert.Equal(1, cfg.Redis.DB)
	})
}

func TestStorageConfig_InstallEnabled(t *testing.T) {
	on, off := true, false

	tests := []struct {
		name    string
		install *bool
		want    bool
	}{
		{name: "unset is on", install: nil, want: true},
		{name: "true is on", install: &on, want: true},
		{name: "false is off", install: &off, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &StorageConfig{Install: tt.install}
			assert2.Equal(t, tt.want, cfg.InstallEnabled())
		})
	}
}

func TestStorageConfig_DriverOptions(t *testing.T) {
	assert := assert2.New(t)

	t.Run("returns DriverConfig when set", func(t *testing.T) {
		cfg := &StorageConfig{
			Type:         StorageTypeRedis,
			DriverConfig: map[string]any{"address": "myhost:6379"},
			Redis:        &RedisConfig{Address: "other:6379"},
		}
		opts := cfg.DriverOptions()
		assert.Equal("myhost:6379", opts["address"])
	})

	t.Run("falls back to redis typed config", func(t *testing.T) {
		cfg := &StorageConfig{
			Type: StorageTypeRedis,
			Redis: &RedisConfig{
				Address:  "localhost:6379",
				Password: "secret",
				DB:       2,
			},
		}
		opts := cfg.DriverOptions()
		assert.Equal("localhost:6379", opts["address"])
		assert.Equal("secret", opts["password"])
		assert.Equal(2, opts["db"])
	})

	t.Run("returns nil for redis without typed config", func(t *testing.T) {
		cfg := &StorageConfig{Type: StorageTypeRedis}
		opts := cfg.DriverOptions()
		assert.Nil(opts)
	})

	t.Run("returns nil for unknown type without DriverConfig", func(t *testing.T) {
		cfg := &StorageConfig{Type: "custom"}
		opts := cfg.DriverOptions()
		assert.Nil(opts)
	})

	t.Run("returns nil for memory type", func(t *testing.T) {
		cfg := &StorageConfig{Type: StorageTypeMemory}
		opts := cfg.DriverOptions()
		assert.Nil(opts)
	})
}

func TestRedisConfig(t *testing.T) {
	assert := assert2.New(t)

	t.Run("zero values", func(t *testing.T) {
		cfg := &RedisConfig{}
		assert.Empty(cfg.Address)
		assert.Empty(cfg.Password)
		assert.Zero(cfg.DB)
	})

	t.Run("all fields set", func(t *testing.T) {
		cfg := &RedisConfig{
			Address:  "redis.example.com:6379",
			Password: "mypassword",
			DB:       5,
		}
		assert.Equal("redis.example.com:6379", cfg.Address)
		assert.Equal("mypassword", cfg.Password)
		assert.Equal(5, cfg.DB)
	})
}

func TestAppConfig_WithStorage(t *testing.T) {
	assert := assert2.New(t)

	t.Run("app config default storage", func(t *testing.T) {
		cfg := NewDefaultAppConfig("/test")
		assert.NotNil(cfg.Storage)
		assert.Equal(StorageTypeMemory, cfg.Storage.Type)
	})

	t.Run("app config with storage", func(t *testing.T) {
		cfg := NewDefaultAppConfig("/test")
		cfg.Storage = &StorageConfig{
			Type: StorageTypeRedis,
			Redis: &RedisConfig{
				Address: "localhost:6379",
			},
		}
		assert.NotNil(cfg.Storage)
		assert.Equal(StorageTypeRedis, cfg.Storage.Type)
		assert.NotNil(cfg.Storage.Redis)
	})
}

func TestNewAppConfigFromBytes(t *testing.T) {
	assert := assert2.New(t)

	t.Run("parses valid yaml", func(t *testing.T) {
		yaml := []byte(`
title: My App
port: 3000
homeURL: /home
serviceURL: /api
contextAreaPrefix: ctx-
disableUI: true
upstream:
  allowPrivate: true
history:
  duration: 10m
replay:
  duration: 2h
editor:
  theme: monokai
  fontSize: 14
`)
		cfg, err := NewAppConfigFromBytes(yaml, "/base")
		assert.NoError(err)
		assert.Equal("My App", cfg.Title)
		assert.Equal(3000, cfg.Port)
		assert.Equal("/home", cfg.HomeURL)
		assert.Equal("/api", cfg.ServiceURL)
		assert.Equal("ctx-", cfg.ContextAreaPrefix)
		assert.True(cfg.DisableUI)
		assert.True(cfg.Upstream.AllowPrivate)
		assert.Equal(10*time.Minute, cfg.History.Duration)
		assert.Equal(2*time.Hour, cfg.Replay.Duration)
		assert.Equal("monokai", cfg.Editor.Theme)
		assert.Equal(14, cfg.Editor.FontSize)
		assert.Equal("/base", cfg.Paths.Base)
	})

	t.Run("upstream.allowPrivate and its env var", func(t *testing.T) {
		withBlock := []byte("upstream:\n  allowPrivate: true\n")
		tests := []struct {
			name string
			yml  []byte
			env  string
			want bool
		}{
			{"env true, no upstream block", []byte("title: x\n"), "true", true},
			{"file true, env false", withBlock, "false", false},
			{"file true, no env", withBlock, "", true},
			{"neither", []byte("title: x\n"), "", false},
			{"empty upstream block, env true", []byte("upstream: {}\n"), "true", true},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				if tt.env != "" {
					t.Setenv("APP_UPSTREAM_ALLOW_PRIVATE", tt.env)
				}
				cfg, err := NewAppConfigFromBytes(tt.yml, "/base")
				assert.NoError(err)
				assert.Equal(tt.want, cfg.Upstream.AllowPrivate)
			})
		}
	})

	t.Run("history and replay disableURL and their env vars", func(t *testing.T) {
		tests := []struct {
			name       string
			yml        []byte
			env        map[string]string
			wantHist   string
			wantReplay string
		}{
			{"neither", []byte("title: x\n"), nil, "/.history", "/.replay"},
			{"history env", []byte("title: x\n"), map[string]string{"ROUTER_HISTORY_DISABLE_URL": "true"}, "", "/.replay"},
			{"replay env", []byte("title: x\n"), map[string]string{"ROUTER_REPLAY_DISABLE_URL": "true"}, "/.history", ""},
			{"file with a custom url", []byte("history:\n  url: /h\n  disableURL: true\nreplay:\n  url: /r\n  disableURL: true\n"), nil, "", ""},
			{"env wins over file false", []byte("history:\n  disableURL: false\n"), map[string]string{"ROUTER_HISTORY_DISABLE_URL": "true"}, "", "/.replay"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				for k, v := range tt.env {
					t.Setenv(k, v)
				}
				cfg, err := NewAppConfigFromBytes(tt.yml, "/base")
				assert.NoError(err)
				assert.Equal(tt.wantHist, cfg.History.URL)
				assert.Equal(tt.wantReplay, cfg.Replay.URL)
				assert.Nil(cfg.History.Enabled)
				assert.Nil(cfg.Replay.Enabled)
			})
		}
	})

	t.Run("uses defaults for missing fields", func(t *testing.T) {
		yaml := []byte(`
title: Custom Title
`)
		cfg, err := NewAppConfigFromBytes(yaml, "/test")
		assert.NoError(err)
		assert.Equal("Custom Title", cfg.Title)
		assert.Equal(2200, cfg.Port)                               // default
		assert.Equal("/", cfg.HomeURL)                             // default
		assert.Equal(DefaultHistoryDuration, cfg.History.Duration) // default
		assert.Equal(DefaultReplayDuration, cfg.Replay.Duration)   // default
	})

	t.Run("parses storage config", func(t *testing.T) {
		yaml := []byte(`
storage:
  type: redis
  redis:
    address: localhost:6379
    password: secret
    db: 1
`)
		cfg, err := NewAppConfigFromBytes(yaml, "/test")
		assert.NoError(err)
		assert.NotNil(cfg.Storage)
		assert.Equal(StorageTypeRedis, cfg.Storage.Type)
		assert.Equal("localhost:6379", cfg.Storage.Redis.Address)
		assert.Equal("secret", cfg.Storage.Redis.Password)
		assert.Equal(1, cfg.Storage.Redis.DB)
	})

	t.Run("extracts driver config from type-named section", func(t *testing.T) {
		yaml := []byte(`
storage:
  type: dynamodb
  dynamodb:
    table: mockzilla
    region: us-east-1
`)
		cfg, err := NewAppConfigFromBytes(yaml, "/test")
		assert.NoError(err)
		assert.NotNil(cfg.Storage)
		assert.Equal(StorageType("dynamodb"), cfg.Storage.Type)
		assert.Equal("mockzilla", cfg.Storage.DriverConfig["table"])
		assert.Equal("us-east-1", cfg.Storage.DriverConfig["region"])
	})

	t.Run("extracts redis driver config", func(t *testing.T) {
		yaml := []byte(`
storage:
  type: redis
  redis:
    address: localhost:6379
    password: secret
`)
		cfg, err := NewAppConfigFromBytes(yaml, "/test")
		assert.NoError(err)
		assert.NotNil(cfg.Storage.DriverConfig)
		assert.Equal("localhost:6379", cfg.Storage.DriverConfig["address"])
		assert.Equal("secret", cfg.Storage.DriverConfig["password"])
	})

	t.Run("storage install is on unless turned off", func(t *testing.T) {
		cfg, err := NewAppConfigFromBytes([]byte("storage:\n  type: redis\n"), "/test")
		assert.NoError(err)
		assert.True(cfg.Storage.InstallEnabled())

		cfg, err = NewAppConfigFromBytes([]byte("storage:\n  type: redis\n  install: false\n"), "/test")
		assert.NoError(err)
		assert.False(cfg.Storage.InstallEnabled())
	})

	t.Run("parses baseURL and internalURL", func(t *testing.T) {
		yaml := []byte(`
baseURL: https://api.example.com
internalURL: http://localhost:2200
`)
		cfg, err := NewAppConfigFromBytes(yaml, "/test")
		assert.NoError(err)
		assert.Equal("https://api.example.com", cfg.BaseURL)
		assert.Equal("http://localhost:2200", cfg.InternalURL)
	})

	t.Run("parses extra config map", func(t *testing.T) {
		yaml := []byte(`
extra:
  apiKey: secret123
  maxRetries: 3
  nested:
    foo: bar
`)
		cfg, err := NewAppConfigFromBytes(yaml, "/test")
		assert.NoError(err)
		assert.NotNil(cfg.Extra)
		assert.Equal("secret123", cfg.Extra["apiKey"])
		assert.Equal(3, cfg.Extra["maxRetries"])
		nested, ok := cfg.Extra["nested"].(map[string]any)
		assert.True(ok)
		assert.Equal("bar", nested["foo"])
	})

	t.Run("returns error for invalid yaml", func(t *testing.T) {
		yaml := []byte(`
invalid: [yaml
`)
		_, err := NewAppConfigFromBytes(yaml, "/test")
		assert.Error(err)
		assert.Contains(err.Error(), "unmarshalling app config")
	})

	t.Run("sets paths from baseDir", func(t *testing.T) {
		yaml := []byte(`title: Test`)
		cfg, err := NewAppConfigFromBytes(yaml, "/my/base")
		assert.NoError(err)
		assert.Equal("/my/base", cfg.Paths.Base)
		assert.Equal("/my/base/resources/data", cfg.Paths.Data)
	})
}

func TestAppUpstreamAllowHosts(t *testing.T) {
	file := []byte("upstream:\n  allowHosts:\n    - api.stripe.com\n    - \"*.example.com\"\n")
	tests := []struct {
		name string
		yml  []byte
		env  string
		want []string
	}{
		{"File list is used when the env is unset", file, "", []string{"api.stripe.com", "*.example.com"}},
		{"Env list is used when the file has none", []byte("title: x\n"), "a.com,b.com:8080", []string{"a.com", "b.com:8080"}},
		{"Env list replaces the file list", file, "only.com", []string{"only.com"}},
		{"Spaces around env commas are trimmed", []byte("title: x\n"), " a.com , b.com ", []string{"a.com", "b.com"}},
		{"No list in either source leaves it empty", []byte("title: x\n"), "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.env != "" {
				t.Setenv("APP_UPSTREAM_ALLOW_HOSTS", tt.env)
			}
			cfg, err := NewAppConfigFromBytes(tt.yml, "/base")
			require.NoError(t, err)
			assert2.Equal(t, tt.want, cfg.Upstream.AllowHosts)
		})
	}

	t.Run("Bad file entry fails loading", func(t *testing.T) {
		_, err := NewAppConfigFromBytes([]byte("upstream:\n  allowHosts: [\"https://x.com\"]\n"), "/base")
		assert2.ErrorIs(t, err, ErrInvalidAllowHosts)
		assert2.ErrorIs(t, err, errNotBareHost)
	})

	t.Run("Bad env entry fails loading", func(t *testing.T) {
		t.Setenv("APP_UPSTREAM_ALLOW_HOSTS", "a.com,*")
		_, err := NewAppConfigFromBytes(file, "/base")
		assert2.ErrorIs(t, err, ErrInvalidAllowHosts)
		assert2.ErrorIs(t, err, errWildcardPlacement)
	})
}

func TestNewAppConfigFromBytesBadEnv(t *testing.T) {
	file := []byte("basicAuth:\n  user: admin\n  passwordHash: h\ntitle: From File\n")
	tests := []struct {
		name         string
		env          map[string]string
		wantTitle    string
		wantHistURL  string
		wantErrNames []string
	}{
		{
			name:         "bad bool keeps file and applies good env",
			env:          map[string]string{"ROUTER_HISTORY_ENABLED": "yes", "APP_TITLE": "From Env"},
			wantTitle:    "From Env",
			wantHistURL:  DefaultHistoryURL,
			wantErrNames: []string{"ROUTER_HISTORY_ENABLED"},
		},
		{
			name:         "disable url still clears the url",
			env:          map[string]string{"ROUTER_REPLAY_ENABLED": "yes", "ROUTER_HISTORY_DISABLE_URL": "true"},
			wantTitle:    "From File",
			wantHistURL:  "",
			wantErrNames: []string{"ROUTER_REPLAY_ENABLED"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			cfg, err := NewAppConfigFromBytes(file, "/base")
			require.ErrorIs(t, err, ErrEnvOverrides)
			require.NotNil(t, cfg)
			for _, n := range tt.wantErrNames {
				assert2.Contains(t, err.Error(), n)
			}
			assert2.NotContains(t, err.Error(), "yes")
			assert2.Equal(t, "admin", cfg.BasicAuth.User)
			assert2.Equal(t, "h", cfg.BasicAuth.PasswordHash)
			assert2.Equal(t, tt.wantTitle, cfg.Title)
			assert2.Equal(t, tt.wantHistURL, cfg.History.URL)
		})
	}
}
