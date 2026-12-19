package config

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/caarlos0/env/v11"
)

// ApplyEnv applies environment overrides to cfg and trims its upstream.allowHosts
// entries, file entries included. A variable that cannot be parsed is skipped and
// the rest still apply. The error wraps ErrInvalidEnv and names the bad variables,
// never their values.
func ApplyEnv(cfg *AppConfig) error {
	err := applyEnv(cfg, func() any { return newEnvProbe() })
	if cfg.Upstream != nil {
		for i, h := range cfg.Upstream.AllowHosts {
			cfg.Upstream.AllowHosts[i] = strings.TrimSpace(h)
		}
	}
	return err
}

// ApplyEnvTo is ApplyEnv for any struct with env tags, with the same skip-and-name rule.
func ApplyEnvTo[T any](cfg *T) error {
	return applyEnv(cfg, func() any { return new(T) })
}

func applyEnv(cfg any, fresh func() any) error {
	bad := badEnvKeys(fresh)
	environ := env.ToMap(os.Environ())
	for _, k := range bad {
		delete(environ, k)
	}
	err := env.ParseWithOptions(cfg, env.Options{Environment: environ})
	if len(bad) > 0 {
		return fmt.Errorf("%w: %s", ErrInvalidEnv, strings.Join(bad, ", "))
	}
	if err != nil {
		return ErrInvalidEnv
	}
	return nil
}

// badEnvKeys parses each set variable alone into a scratch struct and returns the ones that fail.
func badEnvKeys(fresh func() any) []string {
	params, err := env.GetFieldParams(fresh())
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
		if env.ParseWithOptions(fresh(), opts) != nil {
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
