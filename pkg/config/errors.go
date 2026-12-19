package config

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/caarlos0/env/v11"
)

// ErrInvalidAllowHosts marks a bad upstream.allowHosts entry.
var ErrInvalidAllowHosts = errors.New("invalid upstream.allowHosts entry")

// ErrEnvOverrides marks environment values that could not be parsed.
// The config returned with it is usable: the file's settings are kept and
// every value that did parse is applied.
var ErrEnvOverrides = errors.New("invalid environment variable")

// ApplyEnv applies environment overrides to cfg. Values that parse are applied
// even when others fail. The error wraps ErrEnvOverrides and names the bad
// variables, never their values.
func ApplyEnv(cfg *AppConfig) error {
	var prevHistory, prevReplay *bool
	if cfg.History != nil {
		prevHistory = cfg.History.Enabled
	}
	if cfg.Replay != nil {
		prevReplay = cfg.Replay.Enabled
	}
	if err := env.Parse(cfg); err == nil {
		return nil
	}
	bad := badEnvKeys()
	// env allocates a *bool before it fails to parse it, which would read as false.
	if cfg.History != nil && slices.Contains(bad, "ROUTER_HISTORY_ENABLED") {
		cfg.History.Enabled = prevHistory
	}
	if cfg.Replay != nil && slices.Contains(bad, "ROUTER_REPLAY_ENABLED") {
		cfg.Replay.Enabled = prevReplay
	}
	if len(bad) == 0 {
		return ErrEnvOverrides
	}
	return fmt.Errorf("%w: %s", ErrEnvOverrides, strings.Join(bad, ", "))
}

// badEnvKeys parses each set variable alone into a scratch config and returns the ones that fail.
func badEnvKeys() []string {
	probe := NewDefaultAppConfig("")
	probe.Storage.Redis = &RedisConfig{}
	params, err := env.GetFieldParams(probe)
	if err != nil {
		return nil
	}
	var bad []string
	for _, p := range params {
		val, ok := os.LookupEnv(p.OwnKey)
		if !ok {
			continue
		}
		scratch := NewDefaultAppConfig("")
		scratch.Storage.Redis = &RedisConfig{}
		opts := env.Options{Environment: map[string]string{p.OwnKey: val}}
		if env.ParseWithOptions(scratch, opts) != nil {
			bad = append(bad, p.OwnKey)
		}
	}
	slices.Sort(bad)
	return slices.Compact(bad)
}

// Reasons an allowHosts entry is refused, wrapped under ErrInvalidAllowHosts.
var (
	errEmptyEntry           = errors.New("empty entry")
	errNotBareHost          = errors.New("use a bare host or host:port, not a URL or path")
	errMissingBracket       = errors.New("missing ] in IPv6 address")
	errTextAfterBracket     = errors.New("unexpected text after ]")
	errEmptyPort            = errors.New("empty port")
	errNotIPv6InBrackets    = errors.New("not an IPv6 address inside []")
	errIPv6NeedsBrackets    = errors.New("IPv6 address with a port needs brackets, like [::1]:8080")
	errBadPort              = errors.New("bad port")
	errIPv6Zone             = errors.New("IPv6 zones are not supported")
	errWildcardIP           = errors.New("* cannot prefix an IP address")
	errEmptyHost            = errors.New("empty host")
	errWildcardPlacement    = errors.New("* is only allowed as a leading *. label")
	errEmptyLabel           = errors.New("empty label in host name")
	errBadHostNameCharacter = errors.New("character not allowed in a host name")
)
