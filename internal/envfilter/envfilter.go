// Package envfilter applies environment overrides to a struct and skips the variables that do not parse.
package envfilter

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/caarlos0/env/v11"
)

// ErrInvalid marks environment values that could not be parsed.
var ErrInvalid = errors.New("invalid environment variable")

// Apply is ApplyWith for a struct with no nested struct pointers, which env would skip when naming bad variables.
func Apply[T any](cfg *T) error {
	return ApplyWith(cfg, func() any { return new(T) })
}

// ApplyWith sets cfg from the environment, skipping and naming, never showing, each variable that fails to parse into fresh(), a new cfg with its nested struct pointers allocated.
func ApplyWith(cfg any, fresh func() any) error {
	bad := badKeys(fresh)
	environ := env.ToMap(os.Environ())
	for _, k := range bad {
		delete(environ, k)
	}
	err := env.ParseWithOptions(cfg, env.Options{Environment: environ})
	if len(bad) > 0 {
		return fmt.Errorf("%w: %s", ErrInvalid, strings.Join(bad, ", "))
	}
	if err != nil {
		return ErrInvalid
	}
	return nil
}

func badKeys(fresh func() any) []string {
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
