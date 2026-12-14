package middleware

import "errors"

// Upstream refusals. Neither matches fail-on, so a refused call falls back to the generator.
var (
	errUpstreamAddressNotAllowed = errors.New("upstream address not allowed")
	errUpstreamHostNotAllowed    = errors.New("upstream host not allowed")
)
