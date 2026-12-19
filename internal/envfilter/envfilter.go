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

// Apply applies the environment to cfg. A variable that cannot be parsed is left
// unapplied and the rest still apply. The error wraps ErrInvalid and names the bad
// variables, never their values. T must have no nested struct pointers: env skips
// those when listing variables, so a bad value inside one would go unnamed. For such
// a struct use ApplyWith.
func Apply[T any](cfg *T) error {
	return ApplyWith(cfg, func() any { return new(T) })
}

// ApplyWith is Apply for a struct with nested struct pointers. fresh returns a new
// value of cfg's type with those pointers allocated.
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
