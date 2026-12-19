package config

import (
	"strings"

	"github.com/mockzilla/mockzilla/v2/internal/envfilter"
)

// ApplyEnv applies environment overrides to cfg and trims its upstream.allowHosts
// entries, file entries included. A variable that cannot be parsed is skipped and
// the rest still apply. The error wraps ErrInvalidEnv and names the bad variables,
// never their values.
func ApplyEnv(cfg *AppConfig) error {
	err := envfilter.ApplyWith(cfg, func() any { return newEnvProbe() })
	if cfg.Upstream != nil {
		for i, h := range cfg.Upstream.AllowHosts {
			cfg.Upstream.AllowHosts[i] = strings.TrimSpace(h)
		}
	}
	return err
}

func newEnvProbe() *AppConfig {
	cfg := NewDefaultAppConfig("")
	cfg.Storage.Redis = &RedisConfig{}
	return cfg
}
