package config

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/caarlos0/env/v11"
)

// ApplyEnv applies environment overrides to cfg. A variable that cannot be parsed
// is skipped and the rest still apply. The error wraps ErrInvalidEnv and names
// the bad variables, never their values.
func ApplyEnv(cfg *AppConfig) error {
	bad := badEnvKeys()
	environ := env.ToMap(os.Environ())
	for _, k := range bad {
		delete(environ, k)
	}
	err := env.ParseWithOptions(cfg, env.Options{Environment: environ})
	if cfg.Upstream != nil {
		for i, h := range cfg.Upstream.AllowHosts {
			cfg.Upstream.AllowHosts[i] = strings.TrimSpace(h)
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("%w: %s", ErrInvalidEnv, strings.Join(bad, ", "))
	}
	if err != nil {
		return ErrInvalidEnv
	}
	return nil
}

// badEnvKeys parses each set variable alone into a scratch config and returns the ones that fail.
func badEnvKeys() []string {
	probe := newEnvProbe()
	params, err := env.GetFieldParams(probe)
	if err != nil {
		return nil
	}
	bad := map[string]bool{}
	for _, p := range params {
		val, ok := os.LookupEnv(p.Key)
		if !ok {
			continue
		}
		opts := env.Options{Environment: map[string]string{p.Key: val}}
		if env.ParseWithOptions(newEnvProbe(), opts) != nil {
			bad[p.Key] = true
		}
	}
	return slices.Sorted(maps.Keys(bad))
}

func newEnvProbe() *AppConfig {
	cfg := NewDefaultAppConfig("")
	cfg.Storage.Redis = &RedisConfig{}
	return cfg
}
