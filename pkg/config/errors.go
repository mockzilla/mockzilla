package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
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
// even when others fail. The error wraps ErrEnvOverrides and names the fields,
// never the values.
func ApplyEnv(cfg *AppConfig) error {
	var prevHistory, prevReplay *bool
	if cfg.History != nil {
		prevHistory = cfg.History.Enabled
	}
	if cfg.Replay != nil {
		prevReplay = cfg.Replay.Enabled
	}
	err := env.Parse(cfg)
	if err == nil {
		return nil
	}
	// env allocates a *bool before it fails to parse it, which would read as false.
	if cfg.History != nil && !isBool("ROUTER_HISTORY_ENABLED") {
		cfg.History.Enabled = prevHistory
	}
	if cfg.Replay != nil && !isBool("ROUTER_REPLAY_ENABLED") {
		cfg.Replay.Enabled = prevReplay
	}
	var names []string
	var agg env.AggregateError
	if errors.As(err, &agg) {
		for _, e := range agg.Errors {
			var pe env.ParseError
			if errors.As(e, &pe) {
				names = append(names, pe.Name)
			}
		}
	}
	if len(names) == 0 {
		return ErrEnvOverrides
	}
	return fmt.Errorf("%w for fields: %s", ErrEnvOverrides, strings.Join(names, ", "))
}

func isBool(name string) bool {
	_, err := strconv.ParseBool(os.Getenv(name))
	return err == nil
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
